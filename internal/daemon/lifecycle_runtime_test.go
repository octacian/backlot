//go:build darwin || linux

package daemon

import (
	"context"
	v1 "github.com/octacian/backlot/api/v1"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// cancelLiveLifecycle reuses the existing owned daemon/provider fixture. The
// independently queried SQL witness or native gateway after it returns is the proof.
func cancelLiveLifecycle(t *testing.T, h *nativeHarness, point, kind string, start func() error, run func(*v1.LifecycleIdentity) error) {
	t.Helper()
	arm := filepath.Join(shortTemp(t), "armed")
	t.Setenv("BACKLOT_SHARED_TEST_ARM", arm)
	startSharedCheckpointDaemon(t, h, point)
	if err := start(); err != nil {
		t.Fatal(err)
	}
	control, err := h.cli.LifecycleControl(context.Background(), v1.LifecycleControlRequest{APIVersion: v1.Version, Contract: v1.LifecycleContract, Kind: kind})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(arm, nil, 0600); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- run(&control.Identity) }()
	gate := waitSharedCheckpoint(t, h, point)
	released := false
	defer func() {
		if !released {
			_, _ = gate.Write([]byte{1})
			_ = gate.Close()
		}
	}()
	response, err := h.cli.LifecycleControl(context.Background(), v1.LifecycleControlRequest{APIVersion: v1.Version, Contract: v1.LifecycleContract, Kind: kind, Identity: &control.Identity})
	if err != nil || response.State != "cancelled" {
		t.Fatal("live operation cancellation not acknowledged", response.State, err)
	}
	if _, err := gate.Write([]byte{1}); err != nil {
		t.Fatal(err)
	}
	_ = gate.Close()
	released = true
	select {
	case err := <-done:
		code(t, err, "cancelled")
	case <-time.After(30 * time.Second):
		t.Fatal("cancelled live lifecycle owner did not settle")
	}
	if err := os.Remove(arm); err != nil {
		t.Fatal(err)
	}
}
