package v1

// ShutdownControlRequest reserves side-effect-free control, or addresses that exact reservation.
type ShutdownControlRequest struct {
	// APIVersion selects the shared API.
	APIVersion string `json:"api_version"`
	// Contract requires cooperative shutdown cancellation support.
	Contract string `json:"contract"`
	// DaemonGeneration binds cancellation to one daemon lifetime; absent on reservation.
	DaemonGeneration string `json:"daemon_generation,omitempty"`
	// OperationID selects one single-use reservation; absent on reservation.
	OperationID string `json:"operation_id,omitempty"`
}

// Validate rejects incompatible or incomplete identities before effects.
func (q ShutdownControlRequest) Validate() error {
	if q.APIVersion != Version || q.Contract != InfraStopContract || (q.OperationID == "") != (q.DaemonGeneration == "") || q.OperationID != "" && (!buildImageHex(q.OperationID) || !buildImageHex(q.DaemonGeneration)) {
		return &PlanError{Code: "invalid_request", Message: "shutdown control requires matching binaries and an exact operation identity"}
	}
	return nil
}

// ShutdownControlResponse acknowledges a reservation or cancellation independently of settlement.
type ShutdownControlResponse struct {
	// APIVersion identifies the API.
	APIVersion string `json:"api_version"`
	// DaemonGeneration identifies the daemon lifetime.
	DaemonGeneration string `json:"daemon_generation"`
	// OperationID identifies the reservation and its single accepted operation.
	OperationID string `json:"operation_id"`
	// State is pending, cancelled, too_late, or observation_only for a joining caller; cancellation acknowledgement is not settlement.
	State string `json:"state"`
}

// Validate rejects malformed control replies.
func (r ShutdownControlResponse) Validate() error {
	if r.APIVersion != Version || !buildImageHex(r.DaemonGeneration) || !buildImageHex(r.OperationID) || r.State != "pending" && r.State != "cancelled" && r.State != "too_late" && r.State != "observation_only" {
		return &PlanError{Code: "invalid_response", Message: "invalid shutdown control response"}
	}
	return nil
}
