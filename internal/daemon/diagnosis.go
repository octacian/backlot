package daemon

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"

	v1 "github.com/octacian/backlot/api/v1"
	"github.com/octacian/backlot/internal/manifest"
	"github.com/octacian/backlot/internal/plan"
	"github.com/octacian/backlot/internal/projectconfig"
	bolt "go.etcd.io/bbolt"
)

// recoveryIssue is emitted beside the legacy preview message, before presentation or paging.
type recoveryIssue = v1.RecoveryReason

type diagnosisCursor struct {
	Revision string `json:"revision"`
	Offset   int    `json:"offset"`
}

func (s *service) diagnose(ctx context.Context, q v1.DiagnosisRequest) (v1.DiagnosisResponse, error) {
	out := v1.DiagnosisResponse{APIVersion: v1.Version, DaemonGeneration: s.generation, Entries: []v1.DiagnosisEntry{}}
	if err := q.Validate(); err != nil {
		return out, err
	}
	if q.Section == "" {
		q.Section = "all"
	}
	if q.Limit == 0 {
		q.Limit = 20
	}
	source, err := plan.Locate(q.Selection.ProjectPath)
	if err != nil {
		return out, err
	}
	q.Selection.ProjectPath = source.ProjectPath
	raw, err := projectconfig.Read(source.ManifestPath)
	if err != nil {
		return out, err
	}
	var m v1.Manifest
	if err = manifest.Decode(raw, filepath.Ext(source.ManifestPath), &m); err != nil {
		return out, err
	}
	if err = manifest.Validate(m); err != nil {
		return out, err
	}
	current, err := identifyShared(source, m.Project)
	if err != nil {
		return out, err
	}
	checkout, err := identify(source.CheckoutPath)
	if err != nil {
		return out, err
	}
	candidates, err := s.recoveryCandidates(ctx, q.Selection, current, checkout)
	if err != nil {
		return out, err
	}
	var blockers, primaryBlockers, consumers, history, notices []v1.DiagnosisEntry
	previews := []string{}
	seen := map[string]bool{}
	for n := range candidates {
		if err := ctx.Err(); err != nil {
			return out, err
		}
		candidate := candidates[n].Candidate
		selection := q.Selection
		selection.CheckoutID = candidate.CheckoutID
		selection.ProjectID = candidate.ProjectID
		issues := []recoveryIssue{}
		preview, e := s.projectPreviewDetails(selection, &issues)
		if e != nil {
			return out, e
		}
		previews = append(previews, preview.Preview)
		for _, conflict := range preview.Registration.Conflicts {
			issues = append(issues, recoveryIssue{Code: "registration_conflict", Message: "Registration " + conflict.Role + " conflicts with retained path " + conflict.ClaimedPath, CheckoutID: conflict.CheckoutID, ProjectID: selection.ProjectID, Conflict: &conflict})
		}
		for _, issue := range issues {
			issue.PreviewCheckoutID = selection.CheckoutID
			issue.PreviewProjectID = selection.ProjectID
			entry := v1.DiagnosisEntry{Kind: "blocker", Reason: &issue, Actions: []v1.RecoveryAction{}}
			if issue.InstanceID != "" {
				i, e := s.store.inspect(issue.InstanceID)
				if e != nil {
					return out, e
				}
				entry.Reason.Scene = i.Plan.Scene
				entry.Reason.CheckoutID = checkoutParent(i)
				entry.Actions = s.recoveryInstanceActions(selection, i, issue.Code == "protected_compatibility")
				if issue.Code == "private_provenance_unavailable" || issue.Code == "scene_unavailable" || issue.Code == "manifest_location_changed" || issue.Code == "shared_configuration_changed" {
					entry.Actions = append(s.recoveryScopeActions(selection, issue), entry.Actions...)
				}
			} else {
				entry.Actions = s.recoveryScopeActions(selection, issue)
			}
			blockers = append(blockers, entry)
			if candidate.DestinationMatch || q.Selection.CheckoutID != "" {
				primaryBlockers = append(primaryBlockers, entry)
			}
		}
		for _, i := range preview.Instances {
			if seen[i.ID] {
				continue
			}
			seen[i.ID] = true
			consumer := v1.RecoveryConsumer{InstanceID: i.ID, CheckoutID: i.Association.CheckoutParent, Scene: i.Scene, Status: i.Status, RecordedPath: i.Recorded.Path, CurrentPath: i.Association.Checkout.Path}
			entry := v1.DiagnosisEntry{Kind: "consumer", Consumer: &consumer, Actions: []v1.RecoveryAction{s.recoveryAction(selection, "Inspect retained consumer", "inspect", i.ID)}}
			unsettled := false
			for _, issue := range issues {
				if issue.InstanceID == i.ID {
					unsettled = true
					break
				}
			}
			if unsettled {
				consumers = append(consumers, entry)
			} else {
				history = append(history, entry)
			}
		}
		candidates[n].Actions = []v1.RecoveryAction{s.recoveryPreviewAction(selection)}
	}
	if len(candidates) == 0 {
		reason := &v1.RecoveryReason{Code: "no_candidate", Message: "No related retained checkout was found. For a new project no recovery is needed: inspect its declared scenes and use normal setup/start. If recovering existing work, restore its metadata/location or supply an exact retained --checkout-id from a prior public result; project names alone do not prove ownership.", CheckoutID: q.Selection.CheckoutID, ProjectID: q.Selection.ProjectID}
		entry := v1.DiagnosisEntry{Kind: "notice", Reason: reason, Actions: []v1.RecoveryAction{{Purpose: "Inspect declared scenes without private state; restore metadata or use a previously recorded public owner ID for recovery", Args: []string{"backlot", "scene", "list", "--project", source.ProjectPath, "--json"}}}}
		list := s.recoveryAction(q.Selection, "If recovering existing work without IDs: list the original recorded project location (it may be missing), then inspect the chosen instance for association.checkout_parent", "list", "--project", "RECORDED_PROJECT_PATH", "--limit", "20")
		list.CallerInputs = []string{"RECORDED_PROJECT_PATH"}
		inspect := s.recoveryAction(q.Selection, "Read the selected public instance association, then pass its exact checkout_parent to project diagnose --checkout-id; do not read private state files", "inspect", "RETAINED_INSTANCE_ID")
		inspect.CallerInputs = []string{"RETAINED_INSTANCE_ID"}
		entry.Actions = append(entry.Actions, list, inspect)
		if q.Selection.CheckoutID != "" || q.Selection.ProjectID != "" {
			entry.Kind = "blocker"
			blockers = append(blockers, entry)
			primaryBlockers = append(primaryBlockers, entry)
		} else {
			notices = append(notices, entry)
		}
	}
	// Stable ordering and exact deduplication keep repeated peer checks from multiplying advice.
	blockers = uniqueDiagnosisEntries(blockers)
	primaryBlockers = uniqueDiagnosisEntries(primaryBlockers)
	consumers = uniqueDiagnosisEntries(consumers)
	history = uniqueDiagnosisEntries(history)
	out.Candidates = len(candidates)
	out.Blockers = len(blockers)
	out.AlternativeBlockers = len(blockers) - len(primaryBlockers)
	out.Consumers = len(consumers)
	out.History = len(history)
	entries := []v1.DiagnosisEntry{}
	switch q.Section {
	case "all":
		entries = append(entries, notices...)
		entries = append(entries, primaryBlockers...)
		entries = append(entries, candidates...)
		entries = append(entries, consumers...)
	case "candidates":
		entries = candidates
	case "blockers":
		entries = blockers
	case "consumers":
		entries = consumers
	case "history":
		entries = history
	}
	// Bind to both state and private/source freshness without exposing private bytes.
	stamp := q
	stamp.Cursor = ""
	revisionRaw, _ := json.Marshal(struct {
		Query      v1.DiagnosisRequest
		Generation string
		Entries    []v1.DiagnosisEntry
		Previews   []string
	}{stamp, s.generation, entries, previews})
	out.Revision = hash(string(revisionRaw))
	out.Request = q
	out.Total = len(entries)
	offset := 0
	if q.Cursor != "" {
		raw, e := base64.RawURLEncoding.DecodeString(q.Cursor)
		var c diagnosisCursor
		if e != nil || json.Unmarshal(raw, &c) != nil || c.Offset < 0 || c.Offset > len(entries) {
			return out, problem("invalid_cursor", "invalid diagnosis continuation")
		}
		if c.Revision != out.Revision {
			return out, problem("stale_cursor", "diagnosis changed; restart the query without --cursor")
		}
		offset = c.Offset
	}
	size := 0
	next := offset
	for next < len(entries) && len(out.Entries) < q.Limit {
		raw, _ := json.Marshal(entries[next])
		if size+len(raw) > 128<<10 {
			break
		}
		size += len(raw)
		out.Entries = append(out.Entries, entries[next])
		next++
	}
	if next == offset && next < len(entries) {
		return out, problem("scope_too_large", "one diagnosis entry exceeds the page byte limit; inspect its exact retained owner")
	}
	if next < len(entries) {
		raw, _ := json.Marshal(diagnosisCursor{out.Revision, next})
		out.Next = base64.RawURLEncoding.EncodeToString(raw)
	}
	return out, nil
}

func uniqueDiagnosisEntries(entries []v1.DiagnosisEntry) []v1.DiagnosisEntry {
	key := func(e v1.DiagnosisEntry) string { raw, _ := json.Marshal(e); return string(raw) }
	slices.SortFunc(entries, func(a, b v1.DiagnosisEntry) int { return strings.Compare(key(a), key(b)) })
	return slices.CompactFunc(entries, func(a, b v1.DiagnosisEntry) bool { return key(a) == key(b) })
}

func (s *service) recoveryCandidates(ctx context.Context, q v1.ReassociationRequest, current v1.ProjectIdentity, checkout v1.CheckoutIdentity) ([]v1.DiagnosisEntry, error) {
	result := []v1.DiagnosisEntry{}
	err := s.store.db.View(func(tx *bolt.Tx) error {
		projects := map[string]bool{}
		projectFacts := map[string]string{}
		if err := tx.Bucket([]byte("project_bindings")).ForEach(func(k, _ []byte) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			b, e := readProjectBinding(tx, string(k))
			if e != nil {
				return e
			}
			var origin v1.ProjectIdentity
			if json.Unmarshal(tx.Bucket([]byte("shared_projects")).Get(k), &origin) != nil {
				return problem("state_corrupt", "shared origin unavailable")
			}
			related := func(p v1.ProjectIdentity) bool {
				return p.Project == current.Project && p.Relative == current.Relative && (p.Anchor == current.Anchor || p.Registration.CommonID != "" && p.Registration.CommonID == checkout.Registration.CommonID)
			}
			if string(k) == q.ProjectID || q.ProjectID == "" && (related(b.Current) || related(origin)) {
				projects[string(k)] = true
				oldDevice, oldInode, oldOK := strings.Cut(b.Current.Filesystem, ":")
				device, inode, ok := strings.Cut(current.Filesystem, ":")
				switch {
				case b.Current.Filesystem == current.Filesystem:
					projectFacts[string(k)] = "sharing-anchor filesystem identity unchanged"
				case oldOK && ok && oldInode == inode && oldDevice != device:
					projectFacts[string(k)] = "sharing anchor has the same inode but a changed device number; enrolled logical recognition does not require repair for this alone"
				default:
					projectFacts[string(k)] = "sharing-anchor filesystem identity differs; marker and location checks determine logical recognition"
				}
			}
			return nil
		}); err != nil {
			return err
		}
		return tx.Bucket([]byte("checkout_bindings")).ForEach(func(k, _ []byte) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			id := string(k)
			if q.CheckoutID != "" && id != q.CheckoutID {
				return nil
			}
			b, e := readCheckoutBinding(tx, id)
			if e != nil {
				return e
			}
			var origin v1.CheckoutIdentity
			if json.Unmarshal(tx.Bucket([]byte("checkouts")).Get(k), &origin) != nil {
				return problem("state_corrupt", "checkout origin unavailable")
			}
			common := b.Current.Registration.CommonID != "" && b.Current.Registration.CommonID == checkout.Registration.CommonID
			exact := b.Current.Path == checkout.Path || origin.Path == checkout.Path || b.Current.GitDirectory != "" && b.Current.GitDirectory == checkout.GitDirectory
			owners := map[string]bool{}
			for owner := range b.Shared {
				if projects[owner] {
					owners[owner] = true
				}
			}
			// Retained allocations can outlive a binding's current shared declaration.
			if err := tx.Bucket([]byte("instances")).ForEach(func(ik, raw []byte) error {
				if err := ctx.Err(); err != nil {
					return err
				}
				var r record
				if err := decodeRecord(raw, string(ik), &r); err != nil {
					return err
				}
				if checkoutParent(r.Instance) != id {
					return nil
				}
				retained, e := retainedSharedProjects(tx, r.Instance)
				if e != nil {
					return e
				}
				for owner := range retained {
					if projects[owner] {
						owners[owner] = true
					}
				}
				return nil
			}); err != nil {
				return err
			}
			if q.CheckoutID == "" && !common && !exact && len(owners) == 0 {
				return nil
			}
			if q.ProjectID != "" && !owners[q.ProjectID] && q.CheckoutID == "" {
				return nil
			}
			ids := []string{}
			for owner := range owners {
				ids = append(ids, owner)
			}
			slices.Sort(ids)
			if len(ids) == 0 {
				ids = []string{q.ProjectID}
			}
			for _, owner := range ids {
				facts := []string{}
				if projectFacts[owner] != "" {
					facts = append(facts, projectFacts[owner])
				}
				if b.Current.Path == checkout.Path {
					facts = append(facts, "current path matches destination")
				} else {
					facts = append(facts, "current path differs from destination")
				}
				if origin.Path == checkout.Path {
					facts = append(facts, "immutable origin path matches destination")
				}
				if checkout.GitDirectory == "" {
					facts = append(facts, "non-Git project; per-worktree Git identity does not apply")
				} else if b.Current.GitDirectory == checkout.GitDirectory {
					facts = append(facts, "per-worktree Git directory matches")
				} else {
					facts = append(facts, "per-worktree Git directory differs")
				}
				if common {
					facts = append(facts, "common registration matches; peer worktrees have distinct checkout owners")
				}
				if b.Current.Registration.CheckoutID != "" && b.Current.Registration == checkout.Registration && b.Current.Path == checkout.Path {
					facts = append(facts, "logical registration recognized; device-number changes need no repair")
				} else {
					facts = append(facts, "logical registration differs or is unavailable; explicit preview determines repair eligibility")
				}
				if b.PendingPath != "" {
					facts = append(facts, "registration publication staged at "+b.PendingPath)
				}
				facts = append(facts, "historical checkout/Git device and inode observations are unrecorded")
				result = append(result, v1.DiagnosisEntry{Kind: "candidate", Candidate: &v1.RecoveryCandidate{CheckoutID: id, ProjectID: owner, DestinationMatch: b.Current.Path == checkout.Path || b.Current.Registration.CheckoutID != "" && b.Current.Registration.CheckoutID == checkout.Registration.CheckoutID, Origin: origin, Current: b.Current, Facts: facts}, Actions: []v1.RecoveryAction{}})
			}
			return nil
		})
	})
	slices.SortStableFunc(result, func(a, b v1.DiagnosisEntry) int {
		if a.Candidate.DestinationMatch == b.Candidate.DestinationMatch {
			return 0
		}
		if a.Candidate.DestinationMatch {
			return -1
		}
		return 1
	})
	return result, err
}

func (s *service) recoveryAction(q v1.ReassociationRequest, purpose string, args ...string) v1.RecoveryAction {
	args = append([]string{"backlot"}, args...)
	args = append(args, "--state-dir", s.directory, "--json")
	return v1.RecoveryAction{Purpose: purpose, Args: args, RegistryRoot: q.RegistryRoot}
}
func (s *service) recoveryPreviewAction(q v1.ReassociationRequest) v1.RecoveryAction {
	args := []string{"project", "reassociate", "--project", q.ProjectPath}
	if q.CheckoutID != "" {
		args = append(args, "--checkout-id", q.CheckoutID)
	}
	if q.FreshIdentityAt != "" {
		args = append(args, "--fresh-identity-at", q.FreshIdentityAt)
	}
	if q.ProjectID != "" {
		args = append(args, "--project-id", q.ProjectID)
	}
	if q.ConfigPath != "" {
		args = append(args, "--config", q.ConfigPath)
	}
	return s.recoveryAction(q, "Obtain a complete read-only repair preview; this does not apply changes", args...)
}
func (s *service) recoveryScopeActions(q v1.ReassociationRequest, issue recoveryIssue) []v1.RecoveryAction {
	switch issue.Code {
	case "registration_conflict":
		if issue.Conflict == nil || issue.Conflict.Path == issue.Conflict.ClaimedPath {
			return []v1.RecoveryAction{s.recoveryPreviewAction(q)}
		}
		conflict := issue.Conflict
		copyChoice := q
		copyChoice.FreshIdentityAt = conflict.Path
		copyChoice.CheckoutID, copyChoice.ProjectID = "", ""
		copyAction := s.recoveryPreviewAction(copyChoice)
		copyAction.Purpose = "Preview fresh identity at the requesting path " + conflict.Path + "; the original keeps retained owners and private inputs. The copy needs explicit private setup. No change occurs until an explicit apply with this preview's digest."
		actions := []v1.RecoveryAction{copyAction}
		if conflict.ClaimedPath != conflict.Path {
			originalChoice := q
			originalChoice.FreshIdentityAt = conflict.ClaimedPath
			originalChoice.CheckoutID = conflict.CheckoutID
			originalAction := s.recoveryPreviewAction(originalChoice)
			originalAction.Purpose = "Alternatively preview fresh identity at the retained path " + conflict.ClaimedPath + "; retained owners stay there, affected consumers must stop/join, and private setup must be reconciled afterward. The copy gets fresh owners and explicit private setup. Restore unavailable original metadata first; apply still requires explicit preview consent."
			actions = append(actions, originalAction)
		}
		return actions
	case "scene_unavailable", "manifest_location_changed", "shared_configuration_changed", "machine_source_unavailable", "registry_unavailable", "runtime_registry_unavailable", "registry_permissions", "registry_mismatch":
		args := []string{"config", "show", "--project", q.ProjectPath}
		if q.ConfigPath != "" {
			args = append(args, "--config", q.ConfigPath)
		}
		a := s.recoveryAction(q, "Inspect safe configuration sources; restore missing prerequisites or align the selected registry/provider before repreviewing", args...)
		return []v1.RecoveryAction{a, s.recoveryPreviewAction(q)}
	case "private_setup_required", "private_source_unavailable", "private_provenance_unavailable":
		args := []string{"project", "setup", "--project", q.ProjectPath, "--reassociate", "--from", "PRIVATE_INPUT_FILE"}
		if q.ConfigPath != "" {
			args = append(args, "--config", q.ConfigPath)
		}
		// Setup is caller-local and does not accept daemon flags.
		a := v1.RecoveryAction{Purpose: "Supply explicit private values, then take a fresh preview; no implicit credential import", Args: append([]string{"backlot"}, args...), RegistryRoot: q.RegistryRoot, CallerInputs: []string{"PRIVATE_INPUT_FILE"}}
		return []v1.RecoveryAction{a, s.recoveryPreviewAction(q)}
	default:
		return []v1.RecoveryAction{s.recoveryPreviewAction(q)}
	}
}
func (s *service) recoveryInstanceActions(q v1.ReassociationRequest, i v1.Instance, destructive bool) []v1.RecoveryAction {
	actions := []v1.RecoveryAction{s.recoveryAction(q, "Inspect exact retained consumer and current cleanup state", "inspect", i.ID), s.recoveryAction(q, "Stop/join producers before export or repair; inspect unresolved cleanup before continuing", "stop", i.ID)}
	if i.Execution != nil && i.Execution.Attempt != "" && !i.Execution.EvidenceExpired {
		a := s.recoveryAction(q, "Preserve this exact attempt's available evidence; partial export cannot recover pruned data and is not a database backup", "export", i.ID, "--attempt", i.Execution.Attempt, "--output", "NEW_BUNDLE_PATH")
		if i.Status == v1.Interrupted || i.Execution.CollectionFailure != "" || i.Execution.CleanupFailure != "" {
			a.Args = append(a.Args, "--allow-partial")
		}
		a.CallerInputs = []string{"NEW_BUNDLE_PATH"}
		actions = append(actions, a)
	} else {
		actions[0].Purpose += "; no retained execution evidence is available to export; partial export cannot restore expired or absent evidence"
	}
	if destructive {
		restore := s.recoveryPreviewAction(q)
		restore.Purpose = "Preferred: restore the recorded compatible inputs, executable and working directory, then repreview. Do not erase data just to satisfy changed configuration."
		actions = append([]v1.RecoveryAction{restore}, actions...)
		a := s.recoveryAction(q, "Alternative only after preserving evidence and any required data backups: permanently erase owned data, shared allocations, results, logs and artifacts. Review this checkout-wide preview; applying requires its explicit confirmation digest.", "checkout", "destroy", "--checkout-id", checkoutParent(i))
		a.Destructive = true
		actions = append(actions, a)
	}
	return actions
}
