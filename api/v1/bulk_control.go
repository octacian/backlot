package v1

// BulkControlRequest reserves side-effect-free control, or addresses that exact reservation.
type BulkControlRequest struct {
	// APIVersion selects the shared API.
	APIVersion string `json:"api_version"`
	// Contract requires cooperative bulk cancellation support.
	Contract string `json:"contract"`
	// DaemonGeneration binds cancellation to one daemon lifetime; absent on reservation.
	DaemonGeneration string `json:"daemon_generation,omitempty"`
	// OperationID selects one single-use reservation; absent on reservation.
	OperationID string `json:"operation_id,omitempty"`
}

// Validate rejects incompatible or incomplete identities before effects.
func (q BulkControlRequest) Validate() error {
	if q.APIVersion != Version || q.Contract != StopAllContract || (q.OperationID == "") != (q.DaemonGeneration == "") || q.OperationID != "" && (!buildImageHex(q.OperationID) || !buildImageHex(q.DaemonGeneration)) {
		return &PlanError{Code: "invalid_request", Message: "bulk control requires matching binaries and an exact operation identity"}
	}
	return nil
}

// BulkControlResponse acknowledges a reservation or cancellation independently of settlement.
type BulkControlResponse struct {
	// APIVersion identifies the API.
	APIVersion string `json:"api_version"`
	// DaemonGeneration identifies the daemon lifetime.
	DaemonGeneration string `json:"daemon_generation"`
	// OperationID identifies the reservation and its single accepted operation.
	OperationID string `json:"operation_id"`
	// State is pending, cancelled, or too_late; cancellation acknowledgement is not settlement.
	State string `json:"state"`
}

// Validate rejects malformed control replies.
func (r BulkControlResponse) Validate() error {
	if r.APIVersion != Version || !buildImageHex(r.DaemonGeneration) || !buildImageHex(r.OperationID) || r.State != "pending" && r.State != "cancelled" && r.State != "too_late" {
		return &PlanError{Code: "invalid_response", Message: "invalid bulk control response"}
	}
	return nil
}
