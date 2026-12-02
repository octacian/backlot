package client

import (
	"context"
	v1 "github.com/octacian/backlot/api/v1"
	"net/http"
)

// LifecycleControl reserves or cancels one command without retrying a mutation.
func (c *Client) LifecycleControl(ctx context.Context, q v1.LifecycleControlRequest) (v1.LifecycleControlResponse, error) {
	var out v1.LifecycleControlResponse
	if err := q.Validate(); err != nil {
		return out, err
	}
	if err := c.call(ctx, http.MethodPost, "/v1/lifecycle/control", q, &out); err != nil {
		return out, err
	}
	if out.Validate() != nil || q.Identity == nil && out.State != "pending" || q.Identity != nil && (out.Identity != *q.Identity || out.State == "pending") {
		return v1.LifecycleControlResponse{}, responseError()
	}
	return out, nil
}
