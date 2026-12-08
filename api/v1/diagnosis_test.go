package v1

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestDiagnosisReadOnlyContract(t *testing.T) {
	id := strings.Repeat("a", 64)
	q := DiagnosisRequest{Selection: ReassociationRequest{APIVersion: Version, ProjectPath: "/fixture/project", RegistryRoot: "/fixture/registry"}}
	r := DiagnosisResponse{APIVersion: Version, DaemonGeneration: id, Revision: id, Request: q, Entries: []DiagnosisEntry{{Kind: "notice", Reason: &RecoveryReason{Code: "no_candidate", Message: "No related registration"}, Actions: []RecoveryAction{{Purpose: "Inspect scenes", Args: []string{"backlot", "scene", "list", "--project", "/fixture/project", "--json"}}}}}, Total: 1}
	raw, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	var decoded DiagnosisResponse
	if json.Unmarshal(raw, &decoded) != nil || decoded.Validate() != nil {
		t.Fatal("diagnosis response cannot roundtrip")
	}
	for _, change := range []func(*DiagnosisRequest){func(q *DiagnosisRequest) { q.Selection.Apply = true }, func(q *DiagnosisRequest) { q.Selection.FreshIdentityAt = "/fixture/project" }, func(q *DiagnosisRequest) { q.Limit = 101 }, func(q *DiagnosisRequest) { q.Section = "unknown" }, func(q *DiagnosisRequest) { q.Selection.RegistryRoot = "relative" }} {
		invalid := q
		change(&invalid)
		if invalid.Validate() == nil {
			t.Fatal("invalid or mutating query accepted", invalid)
		}
	}
	for _, change := range []func(*DiagnosisResponse){func(r *DiagnosisResponse) { r.Revision = "bad" }, func(r *DiagnosisResponse) { r.Total = 0 }, func(r *DiagnosisResponse) { r.Entries[0].Reason.InstanceID = "bad" }, func(r *DiagnosisResponse) { r.Entries[0].Consumer = &RecoveryConsumer{} }, func(r *DiagnosisResponse) { r.Entries[0].Actions[0].Args[0] = "unexpected" }} {
		var invalid DiagnosisResponse
		if err := json.Unmarshal(raw, &invalid); err != nil {
			t.Fatal(err)
		}
		change(&invalid)
		if invalid.Validate() == nil {
			t.Fatal("malformed diagnosis accepted")
		}
	}
}
