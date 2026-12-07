package v1

import (
	"encoding/json"
	"strings"
)

// DiagnosisRequest selects read-only recovery advice, never repair consent.
type DiagnosisRequest struct {
	// Selection supplies destination and optional exact retained owners.
	Selection ReassociationRequest `json:"selection"`
	// Section is all, candidates, blockers, consumers or history; all omits settled history and alternative candidate blockers.
	Section string `json:"section,omitempty"`
	// Limit bounds entries per page; zero selects 20, with a maximum of 100.
	Limit int `json:"limit,omitempty"`
	// Cursor continues an unchanged query in the same daemon generation.
	Cursor string `json:"cursor,omitempty"`
}

// Validate rejects mutation selectors and unbounded or unsupported queries.
func (q DiagnosisRequest) Validate() error {
	if err := q.Selection.Validate(); err != nil {
		return err
	}
	if q.Selection.Apply || q.Selection.Preview != "" || q.Selection.FreshIdentityAt != "" || q.Limit < 0 || q.Limit > 100 || len(q.Cursor) > 512 {
		return &PlanError{Code: "invalid_request", Message: "diagnosis requires read-only selectors and a limit from 1 to 100"}
	}
	switch q.Section {
	case "", "all", "candidates", "blockers", "consumers", "history":
	default:
		return &PlanError{Code: "invalid_request", Message: "invalid diagnosis section"}
	}
	return nil
}

// RecoveryAction supplies an argument vector, not shell code or mutation consent.
type RecoveryAction struct {
	// Purpose describes the next step and its preconditions.
	Purpose string `json:"purpose"`
	// Args is the exact backlot argument vector, including command and state selection.
	Args []string `json:"args"`
	// RegistryRoot preserves the requesting registry through BACKLOT_PROJECT_CONFIG_DIR.
	RegistryRoot string `json:"registry_root,omitempty"`
	// CallerInputs names placeholders the caller must replace before execution.
	CallerInputs []string `json:"caller_inputs,omitempty"`
	// Destructive marks a command requiring deliberate confirmation, never automatic execution.
	Destructive bool `json:"destructive,omitempty"`
}

// RecoveryCandidate distinguishes retained ownership from current and launch locations.
type RecoveryCandidate struct {
	// CheckoutID is the immutable retained checkout owner.
	CheckoutID string `json:"checkout_id"`
	// ProjectID is the retained shared owner, absent for checkout-only repair.
	ProjectID string `json:"project_id,omitempty"`
	// DestinationMatch reports a matching current path or checkout marker, not repair authority.
	DestinationMatch bool `json:"destination_match"`
	// Origin is the immutable registered checkout provenance.
	Origin CheckoutIdentity `json:"origin"`
	// Current is the retained active checkout binding.
	Current CheckoutIdentity `json:"current"`
	// Facts explains matches, differences and recognition without asserting adoption.
	Facts []string `json:"facts"`
}

// RecoveryConsumer identifies a consumer without private plans or resource capabilities.
type RecoveryConsumer struct {
	// InstanceID is the retained instance.
	InstanceID string `json:"instance_id"`
	// CheckoutID is the immutable ownership parent.
	CheckoutID string `json:"checkout_id"`
	// Scene is the recorded scene.
	Scene string `json:"scene"`
	// Status is its recorded lifecycle state.
	Status InstanceStatus `json:"status"`
	// RecordedPath is historical launch provenance, not current ownership selection.
	RecordedPath string `json:"recorded_path"`
	// CurrentPath is the current binding location.
	CurrentPath string `json:"current_path"`
}

// RecoveryReason is a controlled explanation from the repair checks.
type RecoveryReason struct {
	// Conflict preserves the exact registration role and path choices when applicable.
	Conflict *RegistrationConflict `json:"conflict,omitempty"`
	// PreviewCheckoutID identifies the candidate whose hypothetical repair produced this reason.
	PreviewCheckoutID string `json:"preview_checkout_id,omitempty"`
	// PreviewProjectID identifies that preview's shared owner when applicable.
	PreviewProjectID string `json:"preview_project_id,omitempty"`
	// Code identifies the failed prerequisite.
	Code string `json:"code"`
	// Message explains safe public facts without raw provider or composition errors.
	Message string `json:"message"`
	// InstanceID identifies an affected instance when applicable.
	InstanceID string `json:"instance_id,omitempty"`
	// CheckoutID identifies the repair's retained checkout.
	CheckoutID string `json:"checkout_id,omitempty"`
	// ProjectID identifies the retained shared owner when applicable.
	ProjectID string `json:"project_id,omitempty"`
	// Component identifies the exact independently blocked workload component.
	Component string `json:"component,omitempty"`
	// Scene identifies the affected recorded scene when applicable.
	Scene string `json:"scene,omitempty"`
}

// DiagnosisEntry is one bounded candidate, blocker, notice or consumer with its next steps.
type DiagnosisEntry struct {
	// Kind is candidate, blocker, notice or consumer.
	Kind string `json:"kind"`
	// Candidate supplies one checkout/shared-owner combination.
	Candidate *RecoveryCandidate `json:"candidate,omitempty"`
	// Reason supplies one failed repair prerequisite.
	Reason *RecoveryReason `json:"reason,omitempty"`
	// Consumer supplies one affected or historical consumer.
	Consumer *RecoveryConsumer `json:"consumer,omitempty"`
	// Actions lists ordered safe next steps, with explicit destructive warnings.
	Actions []RecoveryAction `json:"actions"`
}

// DiagnosisResponse pages safe recovery detail independently of complete repair previews.
type DiagnosisResponse struct {
	// APIVersion identifies the wire contract.
	APIVersion string `json:"api_version"`
	// DaemonGeneration binds this observation to one daemon.
	DaemonGeneration string `json:"daemon_generation"`
	// Revision binds continuation to the observed state and source configuration.
	Revision string `json:"revision"`
	// Request echoes the normalized query.
	Request DiagnosisRequest `json:"request"`
	// Entries contains at most the requested limit and 128 KiB of encoded entry detail.
	Entries []DiagnosisEntry `json:"entries"`
	// Total is the complete selected section's entry count.
	Total int `json:"total"`
	// Candidates counts project-scoped candidate combinations.
	Candidates int `json:"candidates"`
	// Blockers counts failed prerequisites across candidate previews.
	Blockers int `json:"blockers"`
	// AlternativeBlockers counts reasons from other candidates, omitted by section all.
	AlternativeBlockers int `json:"alternative_blockers"`
	// Consumers counts relevant unsettled consumers.
	Consumers int `json:"consumers"`
	// History counts settled consumers, available through the history section.
	History int `json:"history"`
	// Next continues this query; absent when the section is exhausted.
	Next string `json:"next,omitempty"`
}

// Validate checks shape, page bounds and identity fields before rendering advice.
func (r DiagnosisResponse) Validate() error {
	bad := func() error { return &PlanError{Code: "invalid_response", Message: "invalid recovery diagnosis"} }
	if r.Request.Validate() != nil || r.APIVersion != Version || !buildImageHex(r.DaemonGeneration) || !buildImageHex(r.Revision) || r.Entries == nil || len(r.Entries) > 100 || r.Total < len(r.Entries) || r.Candidates < 0 || r.Blockers < 0 || r.AlternativeBlockers < 0 || r.AlternativeBlockers > r.Blockers || r.Consumers < 0 || r.History < 0 || len(r.Next) > 512 {
		return bad()
	}
	limit := r.Request.Limit
	if limit == 0 {
		limit = 20
	}
	if len(r.Entries) > limit {
		return bad()
	}
	size := 0
	for _, e := range r.Entries {
		raw, err := json.Marshal(e)
		if err != nil {
			return bad()
		}
		size += len(raw)
		if size > 128<<10 {
			return bad()
		}
		if e.Actions == nil {
			return bad()
		}
		switch e.Kind {
		case "candidate":
			c := e.Candidate
			if c == nil || e.Reason != nil || e.Consumer != nil || !buildImageHex(c.CheckoutID) || c.ProjectID != "" && !buildImageHex(c.ProjectID) || !scenePath(c.Origin.Path) || !scenePath(c.Current.Path) || c.Facts == nil {
				return bad()
			}
		case "blocker", "notice":
			b := e.Reason
			if b == nil || e.Candidate != nil || e.Consumer != nil || !sceneIdentifier.MatchString(b.Code) || b.Message == "" {
				return bad()
			}
			for _, id := range []string{b.InstanceID, b.CheckoutID, b.ProjectID, b.PreviewCheckoutID, b.PreviewProjectID} {
				if id != "" && !buildImageHex(id) {
					return bad()
				}
			}
			if b.Conflict != nil {
				registration := RegistrationResult{State: "conflict", Conflicts: []RegistrationConflict{*b.Conflict}}
				if b.Code != "registration_conflict" || registration.Validate() != nil {
					return bad()
				}
			}
		case "consumer":
			c := e.Consumer
			if c == nil || e.Candidate != nil || e.Reason != nil || !buildImageHex(c.InstanceID) || !buildImageHex(c.CheckoutID) || !scenePath(c.RecordedPath) || !scenePath(c.CurrentPath) || !reassociationStatus(c.Status) || !sceneIdentifier.MatchString(c.Scene) {
				return bad()
			}
		default:
			return bad()
		}
		for _, a := range e.Actions {
			if a.Purpose == "" || len(a.Args) < 2 || a.Args[0] != "backlot" || a.RegistryRoot != "" && !scenePath(a.RegistryRoot) {
				return bad()
			}
			for _, arg := range a.Args {
				if strings.ContainsRune(arg, 0) {
					return bad()
				}
			}
		}
	}
	return nil
}
