package v1

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestLifecycleControlContract(t *testing.T) {
	identity := LifecycleIdentity{DaemonGeneration: strings.Repeat("a", 64), OperationID: strings.Repeat("b", 64)}
	for _, state := range []string{"pending", "cancelled", "too_late", "observation_only"} {
		original := LifecycleControlResponse{APIVersion: Version, Identity: identity, State: state}
		raw, err := json.Marshal(original)
		if err != nil {
			t.Fatal(err)
		}
		var decoded LifecycleControlResponse
		if json.Unmarshal(raw, &decoded) != nil || decoded.Validate() != nil || decoded != original {
			t.Fatal("control reply lost identity/state", string(raw))
		}
	}
	for _, q := range []LifecycleControlRequest{
		{APIVersion: Version, Contract: LifecycleContract, Kind: "run"},
		{APIVersion: Version, Contract: LifecycleContract, Kind: "gateway/restart", Identity: &identity},
		{APIVersion: Version, Contract: LifecycleContract, Kind: "shared/destroy", Identity: &identity},
	} {
		raw, err := json.Marshal(q)
		if err != nil {
			t.Fatal(err)
		}
		var decoded LifecycleControlRequest
		if json.Unmarshal(raw, &decoded) != nil || decoded.Validate() != nil || decoded.Kind != q.Kind {
			t.Fatal(string(raw))
		}
	}
	for _, q := range []LifecycleControlRequest{
		{APIVersion: Version, Contract: LifecycleContract, Kind: "shared/list"},
		{APIVersion: Version, Contract: LifecycleContract, Kind: "gateway/destroy"},
		{APIVersion: Version, Contract: "old", Kind: "run"},
		{APIVersion: Version, Contract: LifecycleContract, Kind: "run", Identity: &LifecycleIdentity{DaemonGeneration: identity.DaemonGeneration}},
	} {
		if q.Validate() == nil {
			t.Fatal("unsupported control accepted", q.Kind)
		}
	}
	invalid := LifecycleControlResponse{APIVersion: Version, Identity: identity, State: "acknowledged"}
	if invalid.Validate() == nil {
		t.Fatal("invented control state accepted")
	}
}
