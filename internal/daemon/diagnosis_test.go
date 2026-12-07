//go:build darwin || linux

package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	v1 "github.com/octacian/backlot/api/v1"
	bolt "go.etcd.io/bbolt"
)

func diagnosisQuery(f *repairFixture) v1.DiagnosisRequest {
	selection := f.request
	selection.CheckoutID = ""
	selection.ProjectID = ""
	return v1.DiagnosisRequest{Selection: selection}
}
func diagnosisPage(t *testing.T, f *repairFixture, q v1.DiagnosisRequest) v1.DiagnosisResponse {
	t.Helper()
	r, err := f.s.diagnose(context.Background(), q)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Validate(); err != nil {
		t.Fatal(err)
	}
	return r
}

func TestDiagnosisCandidatesAndPublicPreview(t *testing.T) {
	f := newRepairFixture(t)
	peer := f.preparePeer(t)
	before := stateContents(t, f.s.store)
	q := diagnosisQuery(f)
	q.Section = "candidates"
	q.Limit = 1
	first := diagnosisPage(t, f, q)
	if first.Candidates != 2 || len(first.Entries) != 1 || first.Next == "" {
		t.Fatalf("missing bounded candidates: %+v", first)
	}
	q.Cursor = first.Next
	second := diagnosisPage(t, f, q)
	if second.Next != "" || second.Entries[0].Candidate.CheckoutID == first.Entries[0].Candidate.CheckoutID {
		t.Fatal("candidate continuation lost or repeated owner")
	}
	found := false
	for _, e := range append(first.Entries, second.Entries...) {
		c := e.Candidate
		if c.CheckoutID == checkoutParent(f.instance) {
			found = true
			if c.Current.Path != f.project {
				t.Fatal(c)
			}
		}
		if c.CheckoutID != checkoutParent(f.instance) && c.CheckoutID != checkoutParent(peer) {
			t.Fatal("unrelated candidate")
		}
		args := e.Actions[0].Args
		selection := q.Selection
		for n, arg := range args {
			if arg == "--checkout-id" {
				selection.CheckoutID = args[n+1]
			}
			if arg == "--project-id" {
				selection.ProjectID = args[n+1]
			}
		}
		p, err := f.s.reassociate(context.Background(), selection)
		if err != nil {
			t.Fatal(err)
		}
		if p.Request.CheckoutID != c.CheckoutID {
			t.Fatal("public preview selector differs")
		}
	}
	if !found || !reflect.DeepEqual(before, stateContents(t, f.s.store)) {
		t.Fatal("diagnosis mutated state or lost current owner")
	}
	overviewQ := diagnosisQuery(f)
	overviewQ.Limit = 100
	overview := diagnosisPage(t, f, overviewQ)
	if overview.AlternativeBlockers == 0 {
		t.Fatal("peer alternative conflicts not counted")
	}
	for _, entry := range overview.Entries {
		if entry.Reason != nil && entry.Kind == "blocker" && entry.Reason.PreviewCheckoutID != checkoutParent(f.instance) {
			t.Fatal("alternative repair made current checkout look blocked")
		}
	}
	overviewQ.Section = "blockers"
	details := diagnosisPage(t, f, overviewQ)
	alternative := false
	for _, entry := range details.Entries {
		if entry.Reason.PreviewCheckoutID == checkoutParent(peer) {
			alternative = true
		}
	}
	if !alternative {
		t.Fatal("alternative blocker detail inaccessible")
	}
	// A stale query cannot silently continue into a new selection.
	q.Cursor = first.Next
	q.Selection.CheckoutID = checkoutParent(f.instance)
	_, err := f.s.diagnose(context.Background(), q)
	code(t, err, "stale_cursor")
}

func TestDiagnosisCopiedMarkerResolutionPreviews(t *testing.T) {
	f := newRepairFixture(t)
	copyPath := filepath.Join(filepath.Dir(f.project), "copy")
	if out, err := exec.Command("cp", "-R", f.project, copyPath).CombinedOutput(); err != nil {
		t.Fatalf("copy: %v %s", err, out)
	}
	q := diagnosisQuery(f)
	q.Selection.ProjectPath = copyPath
	q.Section = "blockers"
	q.Limit = 100
	before := stateContents(t, f.s.store)
	r := diagnosisPage(t, f, q)
	choices := map[string]bool{}
	for _, entry := range r.Entries {
		if entry.Reason.Code != "registration_conflict" {
			continue
		}
		if entry.Reason.Conflict == nil {
			t.Fatal("registration path choices lost")
		}
		for _, action := range entry.Actions {
			selection := q.Selection
			for n, arg := range action.Args {
				switch arg {
				case "--fresh-identity-at":
					selection.FreshIdentityAt = action.Args[n+1]
				case "--checkout-id":
					selection.CheckoutID = action.Args[n+1]
				case "--project-id":
					selection.ProjectID = action.Args[n+1]
				case "--apply":
					t.Fatal("diagnosis supplied mutation consent")
				}
			}
			if selection.FreshIdentityAt == "" {
				t.Fatal("conflict action repeats unresolved ordinary preview")
			}
			if selection.FreshIdentityAt == f.project && selection.CheckoutID != checkoutParent(f.instance) {
				t.Fatal("original choice lost retained owner")
			}
			p, err := f.s.reassociate(context.Background(), selection)
			if err != nil {
				t.Fatal("returned resolution preview unusable", err)
			}
			if p.Applied || p.Request.FreshIdentityAt != selection.FreshIdentityAt {
				t.Fatal("resolution preview changed selection or applied changes")
			}
			choices[selection.FreshIdentityAt] = true
		}
	}
	if !choices[copyPath] || !choices[f.project] {
		t.Fatal("both identity choices must be discoverable", choices)
	}
	if !reflect.DeepEqual(before, stateContents(t, f.s.store)) {
		t.Fatal("resolution previews mutated retained state")
	}
}

func TestDiagnosisNoCandidateAndCrossProjectPrivacy(t *testing.T) {
	f := newRepairFixture(t)
	unrelated := filepath.Join(filepath.Dir(f.project), "unrelated")
	if err := os.Mkdir(unrelated, 0700); err != nil {
		t.Fatal(err)
	}
	m := f.manifest
	m.Project = "different-project"
	raw, _ := json.Marshal(m)
	if err := os.WriteFile(filepath.Join(unrelated, "backlot.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	q := diagnosisQuery(f)
	q.Selection.ProjectPath = unrelated
	r := diagnosisPage(t, f, q)
	if r.Candidates != 0 || r.Entries[0].Reason.Code != "no_candidate" {
		t.Fatal("name/location must not guess ownership", r)
	}
	raw, _ = json.Marshal(r)
	if strings.Contains(string(raw), f.instance.ID) || strings.Contains(string(raw), f.request.ProjectID) || strings.Contains(string(raw), f.project+`"`) {
		t.Fatal("unrelated retained records exposed")
	}
	// A foreign project's hydrated private values exist in this store but are not diagnostic data.
	m.Inputs = map[string]v1.Input{"foreign": {Secret: true}}
	foreignJob := m.Components["job"]
	foreignJob.Environment.Assign = map[string]v1.Value{"FOREIGN_PRIVATE": {Ref: &v1.Reference{Kind: "input", Name: "foreign"}}}
	m.Components["job"] = foreignJob
	raw, _ = json.Marshal(m)
	if err := os.WriteFile(filepath.Join(unrelated, "backlot.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	fixtureInputs(t, unrelated, f.config, map[string]string{"foreign": "foreign-private-value-must-not-appear"})
	foreign, err := f.s.prepare(context.Background(), request(unrelated, f.config, "dev"))
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := f.s.store.snapshot(foreign.Instance.ID)
	if err != nil {
		t.Fatal(err)
	}
	privateRaw, _ := json.Marshal(snapshot.Secrets)
	if !strings.Contains(string(privateRaw), "foreign-private-value-must-not-appear") {
		t.Fatal("privacy fixture lacks hydrated secret")
	}
	own := diagnosisPage(t, f, diagnosisQuery(f))
	raw, _ = json.Marshal(own)
	if strings.Contains(string(raw), "foreign-private-value-must-not-appear") || strings.Contains(string(raw), foreign.Instance.ID) {
		t.Fatal("foreign private state exposed")
	}
	// A project sharing a name still needs an identity/location witness.
	m.Project = f.manifest.Project
	nameOnly := filepath.Join(filepath.Dir(f.project), "same-name-only")
	if err := os.Mkdir(nameOnly, 0700); err != nil {
		t.Fatal(err)
	}
	unrelated = nameOnly
	q.Selection.ProjectPath = nameOnly
	raw, _ = json.Marshal(m)
	if err := os.WriteFile(filepath.Join(unrelated, "backlot.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	r = diagnosisPage(t, f, q)
	if r.Candidates != 0 {
		t.Fatal("project-name-only adoption")
	}
}

func TestDiagnosisProtectedInputsAndInterruptedExport(t *testing.T) {
	f := newRepairFixture(t)
	if err := os.Mkdir(filepath.Join(f.project, "bin"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f.project, "bin", "setup"), []byte("#!/bin/sh\nexit 0\n"), 0700); err != nil {
		t.Fatal(err)
	}
	f.manifest.Tools["shell"] = "./bin/setup"
	c := f.manifest.Components["job"]
	c.Policy = v1.FreshOnly
	c.Initializes = []string{"db"}
	f.manifest.Components["job"] = c
	f.write(t)
	f.captureSnapshot(t)
	f.move(t, "moved")
	attempt := newID()
	if err := f.s.store.db.Update(func(tx *bolt.Tx) error {
		r, err := load(tx, f.instance.ID)
		if err != nil {
			return err
		}
		r.Instance.Status, r.Instance.Operation.Status = v1.Interrupted, v1.Interrupted
		r.Instance.Execution = &v1.ExecutionResult{Attempt: attempt, Outcome: v1.Interrupted, CollectionFailure: "private marker must not be disclosed"}
		return put(tx, "instances", f.instance.ID, r)
	}); err != nil {
		t.Fatal(err)
	}
	q := diagnosisQuery(f)
	q.Selection.CheckoutID = f.request.CheckoutID
	q.Selection.ProjectID = f.request.ProjectID
	q.Section = "blockers"
	r := diagnosisPage(t, f, q)
	found := false
	for _, e := range r.Entries {
		if e.Reason.Code == "protected_compatibility" {
			found = true
			if e.Reason.InstanceID != f.instance.ID || e.Reason.Scene != "dev" || e.Reason.CheckoutID != f.request.CheckoutID {
				t.Fatal("blocker lacks exact identity")
			}
			export := false
			destroy := false
			for _, a := range e.Actions {
				args := strings.Join(a.Args, " ")
				if strings.Contains(args, " export ") {
					export = true
					if !strings.Contains(args, attempt) || !strings.Contains(args, "--allow-partial") || len(a.CallerInputs) != 1 {
						t.Fatal("incomplete exact-attempt guidance", a)
					}
				}
				if a.Destructive {
					destroy = true
					if !strings.Contains(args, "checkout destroy") || strings.Contains(args, "--apply-preview") {
						t.Fatal("destruction must only offer preview", a)
					}
				}
			}
			if !export || !destroy {
				t.Fatal("missing evidence-first alternative")
			}
		}
	}
	if !found {
		t.Fatal("missing protected compatibility reason", r)
	}
	raw, _ := json.Marshal(r)
	if strings.Contains(string(raw), "private marker must not be disclosed") {
		t.Fatal("raw private failure disclosed")
	}
}

func TestDiagnosisPagesAllSettlementReasons(t *testing.T) {
	f, r, j, g := settledConsumerFixture(t)
	j.Groups[0].Boot = settlementOldBoot
	for n := range 105 {
		g.Containers = append(g.Containers, ownedResource{Kind: "container", Name: fmt.Sprintf("fixture-%d", n), Component: fmt.Sprintf("component%d", n), Token: newID(), Attempt: r.Instance.Execution.Attempt})
	}
	saveConsumerFixture(t, f, r, j, g)
	q := diagnosisQuery(f)
	q.Section = "blockers"
	q.Limit = 20
	seen := map[string]bool{}
	for {
		page := diagnosisPage(t, f, q)
		for _, e := range page.Entries {
			if e.Reason.Code == "container_not_removed" {
				seen[e.Reason.Component] = true
			}
		}
		if page.Next == "" {
			break
		}
		if page.Next == q.Cursor {
			t.Fatal("continuation did not advance")
		}
		q.Cursor = page.Next
	}
	if len(seen) != 105 {
		t.Fatalf("full independent component reasons not retrievable: %d", len(seen))
	}
}

func TestDiagnosisRetainsOriginAndLaunchHistory(t *testing.T) {
	f := newRepairFixture(t)
	original := f.project
	f.move(t, "moved")
	p := f.preview(t)
	if err := f.apply(t, p); err != nil {
		t.Fatal(err)
	}
	q := diagnosisQuery(f)
	q.Section = "candidates"
	r := diagnosisPage(t, f, q)
	c := r.Entries[0].Candidate
	if c.Origin.Path != original || c.Current.Path != f.project {
		t.Fatal("reused registration erased origin", c)
	}
	q.Section = "history"
	r = diagnosisPage(t, f, q)
	if len(r.Entries) != 1 || r.Entries[0].Consumer.RecordedPath != original || r.Entries[0].Consumer.CurrentPath != f.project {
		t.Fatal("history conflated with current binding", r)
	}
}
