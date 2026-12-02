package client

import (
	"context"
	"errors"
	"net/http"

	v1 "github.com/octacian/backlot/api/v1"
)

// ShutdownControl reserves pre-effect authority or requests cancellation of that exact operation.
func (c *Client) ShutdownControl(ctx context.Context, q v1.ShutdownControlRequest) (v1.ShutdownControlResponse, error) {
	var out v1.ShutdownControlResponse
	if err := q.Validate(); err != nil {
		return out, err
	}
	if err := c.call(ctx, http.MethodPost, "/v1/infra/stop/control", q, &out); err != nil {
		var detail *v1.PlanError
		if q.OperationID == "" && errors.As(err, &detail) && (detail.Code == "not_found" || detail.Code == "invalid_request" || detail.Code == "invalid_document") {
			return out, &v1.PlanError{Code: "unsupported_feature", Message: "daemon does not support cooperative shutdown; use matching binaries; no shutdown was submitted"}
		}
		return out, err
	}
	if out.Validate() != nil || q.OperationID != "" && (q.OperationID != out.OperationID || q.DaemonGeneration != out.DaemonGeneration || out.State == "pending") || q.OperationID == "" && out.State != "pending" {
		return v1.ShutdownControlResponse{}, responseError()
	}
	return out, nil
}
