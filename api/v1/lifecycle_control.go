package v1

import "strings"

// LifecycleContract negotiates explicit intent independently of observation.
const LifecycleContract = "lifecycle-control/v1"

// LifecycleIdentity addresses one family-bound, single-use transient reservation.
type LifecycleIdentity struct {
	// DaemonGeneration selects one daemon lifetime.
	DaemonGeneration string `json:"daemon_generation"`
	// OperationID selects the exact initiated command.
	OperationID string `json:"operation_id"`
}

// Validate requires an exact private operation identity.
func (q LifecycleIdentity) Validate() error {
	if !buildImageHex(q.DaemonGeneration) || !buildImageHex(q.OperationID) {
		return &PlanError{Code: "invalid_request", Message: "exact lifecycle identity required"}
	}
	return nil
}

// LifecycleControlRequest reserves side-effect-free control or cancels that reservation.
type LifecycleControlRequest struct {
	// APIVersion identifies the shared API.
	APIVersion string `json:"api_version"`
	// Contract requires explicit lifecycle cancellation support.
	Contract string `json:"contract"`
	// Kind binds execution to one named command action.
	Kind string `json:"kind"`
	// Identity is absent on reservation and exact on cancellation.
	Identity *LifecycleIdentity `json:"identity,omitempty"`
}

// Validate rejects unsupported commands before any effect.
func (q LifecycleControlRequest) Validate() error {
	supported := false
	switch q.Kind {
	case "run", "restart", "reset", "scene/start", "scene/stop", "task/run", "stop", "destroy", "cleanup", "infra/start", "export", "doctor":
		supported = true
	default:
		if strings.HasPrefix(q.Kind, "gateway/") || strings.HasPrefix(q.Kind, "shared/") {
			family, action, _ := strings.Cut(q.Kind, "/")
			supported = action == "start" || action == "stop" || action == "restart" || family == "shared" && action == "destroy"
		}
	}
	if q.APIVersion != Version || q.Contract != LifecycleContract || !supported || q.Identity != nil && q.Identity.Validate() != nil {
		return &PlanError{Code: "invalid_request", Message: "compatible lifecycle command and exact control identity required"}
	}
	return nil
}

// LifecycleControlResponse distinguishes acknowledgement from safe settlement.
type LifecycleControlResponse struct {
	// APIVersion identifies the API.
	APIVersion string `json:"api_version"`
	// Identity is the exact reserved command.
	Identity LifecycleIdentity `json:"identity"`
	// State is pending, cancelled, too_late, or observation_only for a joined start.
	State string `json:"state"`
}

// Validate rejects invalid control replies.
func (q LifecycleControlResponse) Validate() error {
	if q.APIVersion != Version || q.Identity.Validate() != nil || q.State != "pending" && q.State != "cancelled" && q.State != "too_late" && q.State != "observation_only" {
		return &PlanError{Code: "invalid_response", Message: "invalid lifecycle control response"}
	}
	return nil
}

// LifecycleObservation reports a foreground observer escape without resource authority.
type LifecycleObservation struct {
	// APIVersion identifies the API.
	APIVersion string `json:"api_version"`
	// Type is observation.
	Type string `json:"type"`
	// Identity identifies the original command reservation.
	Identity LifecycleIdentity `json:"identity"`
	// Observation distinguishes delivery and known completion.
	Observation BulkObservation `json:"observation"`
}
