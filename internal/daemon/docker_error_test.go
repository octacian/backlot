package daemon

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"strings"
	"testing"

	"github.com/containerd/errdefs"
)

func TestDockerProviderFailureRedaction(t *testing.T) {
	const secret = "private-image-credential-and-engine-body"
	for _, tc := range []struct {
		name  string
		cause error
	}{
		{"cancelled", context.Canceled},
		{"deadline_exceeded", context.DeadlineExceeded},
		{"timeout", &net.OpError{Op: "read", Net: "unix", Err: os.ErrDeadlineExceeded}},
		{"not_found", errdefs.ErrNotFound},
		{"conflict", errdefs.ErrConflict},
		{"invalid_argument", errdefs.ErrInvalidArgument},
		{"unauthorized", errdefs.ErrUnauthenticated},
		{"permission_denied", errdefs.ErrPermissionDenied},
		{"unavailable", errdefs.ErrUnavailable},
		{"internal", errdefs.ErrInternal},
		{"unknown", errors.New(secret)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cause := fmt.Errorf("%s: %w", secret, tc.cause)
			err := providerFailure("start container", cause)
			var provider *providerError
			if !errors.Is(err, cause) || !errors.As(err, &provider) {
				t.Fatal("provider cause/type lost")
			}
			message := err.Error()
			if strings.Contains(message, secret) || !strings.Contains(message, "("+tc.name+")") {
				t.Fatal("safe classification missing or private provider diagnostic disclosed")
			}
		})
	}
}
