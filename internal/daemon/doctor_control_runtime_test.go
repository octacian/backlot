//go:build darwin || linux

package daemon

import (
	"context"
	"errors"
	"os"
	"reflect"
	"testing"
	"time"

	v1 "github.com/octacian/backlot/api/v1"
	"github.com/octacian/backlot/internal/plan"
)

func TestDoctorControlledProbeRuntime(t *testing.T) {
	endpoint := os.Getenv("BACKLOT_DOCKER_TEST_ENDPOINT")
	if endpoint == "" {
		t.Skip("requires explicitly granted Docker; skip is not provider evidence")
	}
	root, err := os.MkdirTemp("/tmp", "bl-doctor-control-")
	if err != nil {
		t.Fatal(err)
	}
	state, err := openStore(root)
	if err != nil {
		t.Fatal(err)
	}
	s := &service{store: state, directory: state.directory, generation: newID()}
	defer func() {
		if !s.ownersJoined() {
			t.Error("unjoined diagnostic owner; private fixture retained", root)
			return
		}
		if err := errors.Join(state.recoverDiagnosticProbes(), state.db.Close()); err != nil {
			t.Error("diagnostic cleanup uncertain; private fixture retained", root, err)
		} else if err := os.RemoveAll(root); err != nil {
			t.Error(err)
		}
	}()
	identity := reserveLifecycle(t, s, "doctor")
	ctx, finish, err := s.lifecycleContext(context.Background(), &identity, "doctor")
	if err != nil {
		t.Fatal(err)
	}
	reached, release := make(chan struct{}), make(chan struct{})
	s.checkpoint = func(at string) error {
		if at == "doctor-effect" {
			close(reached)
			<-release
			return ctx.Err()
		}
		return nil
	}
	// The preexisting CI image is never run: cancellation occurs after durable
	// creation and before start, independent of the image's diagnostic-tool contract.
	snapshot := plan.Snapshot{Docker: &v1.DockerConfig{Endpoint: endpoint}, Plan: v1.PlanResponse{Publish: &v1.Publication{Resource: "origin"}}}
	source := v1.Instance{Execution: &v1.ExecutionResult{Attempt: newID(), Origin: "https://unused.example.invalid:443"}}
	before := *source.Execution
	response := v1.DoctorResponse{APIVersion: v1.Version, Healthy: true, Checks: []v1.DoctorCheck{}}
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer finish()
		s.doctorContainer(ctx, &response, v1.DoctorRequest{ContainerProbeImage: "alpine:3.21"}, snapshot, source)
	}()
	released := false
	defer func() {
		if !released {
			close(release)
		}
		select {
		case <-done:
		case <-time.After(30 * time.Second):
			t.Error("probe owner did not join; private fixture retained")
		}
	}()
	awaitControlled(t, reached, "probe did not reach durable owned container effect")
	if state := cancelLifecycle(t, s, "doctor", identity); state != "cancelled" {
		t.Fatal(state)
	}
	close(release)
	released = true
	awaitControlled(t, done, "cancelled probe did not join cleanup")
	if !response.Interrupted || !response.Healthy || !s.ownersJoined() || !reflect.DeepEqual(before, *source.Execution) {
		t.Fatal("probe cancellation lost source isolation or clean settlement", response)
	}
	assertDoctorCheck(t, response, "container_probe_cleanup", v1.DoctorOK)
	pending, err := state.diagnosticPending(map[string]bool{})
	if err != nil || pending {
		t.Fatal("cancelled probe retained unresolved resource journal", pending, err)
	}
}
