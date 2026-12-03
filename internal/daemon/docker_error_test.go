package daemon

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/containerd/errdefs"
	"github.com/moby/moby/client"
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

func TestDockerProviderFailureClientConnectionFailed(t *testing.T) {
	const endpointSecret = "private-engine-endpoint"
	const bodySecret = "private-engine-body"
	transportCause := &net.OpError{Op: bodySecret, Net: "tcp", Err: os.ErrDeadlineExceeded}
	engine, err := client.New(client.WithHost("tcp://"+endpointSecret+":2375"), client.WithAPIVersion("1.53"), client.WithHTTPClient(&http.Client{
		Transport: dockerFailureTransport{cause: transportCause},
	}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := engine.Close(); err != nil {
			t.Error(err)
		}
	})
	_, cause := engine.ContainerStart(context.Background(), "container-id", client.ContainerStartOptions{})
	var timeout net.Error
	if !client.IsErrConnectionFailed(cause) || errors.As(cause, &timeout) || errors.Is(cause, transportCause) {
		t.Fatal("SDK did not convert the transport timeout to a connection failure with discarded detail")
	}
	err = providerFailure("start container", cause)
	if !errors.Is(err, cause) || !client.IsErrConnectionFailed(err) {
		t.Fatal("SDK cause lost")
	}
	message := err.Error()
	if !strings.Contains(message, "(connection_failed)") {
		t.Fatalf("expected connection_failed, got %q", message)
	}
	for _, secret := range []string{endpointSecret, bodySecret} {
		if strings.Contains(message, secret) {
			t.Fatal("private provider diagnostic disclosed")
		}
	}
}

type dockerFailureTransport struct{ cause error }

func (transport dockerFailureTransport) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, transport.cause
}
