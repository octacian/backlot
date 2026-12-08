//go:build darwin || linux

package daemon

import (
	"context"
	"os"
	"sync"
	"testing"
	"time"

	v1 "github.com/octacian/backlot/api/v1"
	"github.com/octacian/backlot/internal/plan"
)

func reserveLifecycle(t *testing.T, s *service, kind string) v1.LifecycleIdentity {
	t.Helper()
	response, err := s.lifecycleControl(v1.LifecycleControlRequest{APIVersion: v1.Version, Contract: v1.LifecycleContract, Kind: kind})
	if err != nil {
		t.Fatal(err)
	}
	return response.Identity
}
func cancelLifecycle(t *testing.T, s *service, kind string, id v1.LifecycleIdentity) string {
	t.Helper()
	response, err := s.lifecycleControl(v1.LifecycleControlRequest{APIVersion: v1.Version, Contract: v1.LifecycleContract, Kind: kind, Identity: &id})
	if err != nil {
		t.Fatal(err)
	}
	return response.State
}

func TestAttachedDetachRetiresInitiatingCancellation(t *testing.T) {
	for _, cancelFirst := range []bool{true, false} {
		t.Run(map[bool]string{true: "cancel-wins", false: "release-wins"}[cancelFirst], func(t *testing.T) {
			s, q := attachedCoordinator(t)
			identity := reserveLifecycle(t, s, "run")
			ctx, finish, err := s.lifecycleContext(context.Background(), &identity, "run")
			if err != nil {
				t.Fatal(err)
			}
			defer finish(true)
			accepted, err := s.run(ctx, q)
			finish()
			if err != nil {
				t.Fatal(err)
			}
			entry := readyAttached(t, s, accepted)
			owner := ownerRequest(accepted)
			if cancelFirst {
				// Hold instance mutation so release remains queued while initiating
				// cancellation takes its independent lifecycle lock.
				unlock := s.lockMutation(owner.InstanceID)
				result := make(chan error, 1)
				go func() { _, err := s.detachAttached(owner); result <- err }()
				state := cancelLifecycle(t, s, "run", identity)
				unlock()
				if state != "cancelled" {
					t.Fatal("initiating cancellation not accepted", state)
				}
				select {
				case err := <-result:
					if err == nil {
						t.Fatal("release succeeded after cancellation")
					}
				case <-time.After(15 * time.Second):
					t.Fatal("queued release did not settle")
				}
				awaitControlled(t, entry.done, "cancelled owner did not settle")
				return
			}
			if _, err := s.detachAttached(owner); err != nil {
				t.Fatal(err)
			}
			if state := cancelLifecycle(t, s, "run", identity); state != "too_late" {
				t.Fatal("release retained initiating cancellation authority", state)
			}
			s.mu.Lock()
			entry.attachment.expires = time.Now().Add(-time.Second)
			s.mu.Unlock()
			if err := s.expireRuntime(owner.InstanceID, entry); err != nil {
				t.Fatal(err)
			}
			select {
			case <-entry.done:
				t.Fatal("late initiating cancellation stopped released runtime")
			default:
			}
			if _, err := s.stopRuntimeRequest(context.Background(), v1.StopRequest{InstanceID: owner.InstanceID}); err != nil {
				t.Fatal(err)
			}
			awaitControlled(t, entry.done, "operator stop did not join released runtime")
		})
	}
}
func TestLifecyclePreacceptanceAndObservation(t *testing.T) {
	for _, explicit := range []bool{false, true} {
		t.Run(map[bool]string{false: "disconnect", true: "signal"}[explicit], func(t *testing.T) {
			s, q := attachedCoordinator(t)
			q.Attached = false
			reached, release := make(chan struct{}), make(chan struct{})
			var once sync.Once
			defer once.Do(func() { close(release) })
			s.beforeExecution = func(string) { close(reached); <-release }
			identity := reserveLifecycle(t, s, "run")
			observer, cancelObserver := context.WithCancel(context.Background())
			defer cancelObserver()
			ctx, finish, err := s.lifecycleContext(observer, &identity, "run")
			if err != nil {
				t.Fatal(err)
			}
			result := make(chan error, 1)
			go func() { defer finish(); _, err := s.run(ctx, q); result <- err }()
			awaitControlled(t, reached, "start did not reach acceptance boundary")
			cancelObserver()
			if explicit {
				if got := cancelLifecycle(t, s, "run", identity); got != "cancelled" {
					t.Fatal(got)
				}
			}
			once.Do(func() { close(release) })
			select {
			case err := <-result:
				if explicit {
					code(t, err, "cancelled")
				} else if err != nil {
					t.Fatal("disconnect cancelled initiation", err)
				}
			case <-time.After(15 * time.Second):
				t.Fatal("initiation owner did not settle")
			}
			if explicit {
				s.mu.Lock()
				owners := len(s.executions)
				s.mu.Unlock()
				if owners != 0 {
					t.Fatal("runtime began after acknowledged cancellation")
				}
			}
		})
	}
}
func TestLifecycleJoinedStartCannotCancelInitiator(t *testing.T) {
	s, root, config := sceneFixture(t)
	s.resolve = func(source plan.Source, request v1.PlanRequest) (plan.Snapshot, error) {
		snapshot, err := plan.Prepare(source, request)
		enabled := "1"
		snapshot.Plan.Components = []v1.PlannedComponent{{Name: "check", Kind: v1.Job, Runtime: v1.Native, Policy: v1.EachStart, Executable: os.Args[0], Command: &v1.Command{Tool: "go", Args: v1.StringArguments("-test.run=^TestNativeFixtureProcess$", "--", "never")}, Args: v1.StringArguments("-test.run=^TestNativeFixtureProcess$", "--", "never"), Environment: map[string]v1.PlannedValue{"BACKLOT_NATIVE_FIXTURE": {Literal: &enabled}}}}
		return snapshot, err
	}
	t.Cleanup(func() {
		if err := s.stop(); err != nil {
			t.Error(err)
		}
	})
	first := reserveLifecycle(t, s, "run")
	ctx, finish, err := s.lifecycleContext(context.Background(), &first, "run")
	if err != nil {
		t.Fatal(err)
	}
	q := v1.RunRequest{APIVersion: v1.Version, Plan: request(root, config, "dev").Plan, Options: v1.ExecutionOptions{JobTimeout: "0s", StopGrace: "50ms"}}
	original, err := s.run(ctx, q)
	finish()
	if err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	entry := s.executions[original.Instance.ID]
	s.mu.Unlock()
	joined := reserveLifecycle(t, s, "run")
	join, finishJoin, err := s.lifecycleContext(context.Background(), &joined, "run")
	if err != nil {
		t.Fatal(err)
	}
	response, err := s.run(join, q)
	finishJoin()
	if err != nil {
		t.Fatal(err)
	}
	if response.Instance.Execution.Attempt != original.Instance.Execution.Attempt {
		t.Fatal("join replaced initiator")
	}
	if state := cancelLifecycle(t, s, "run", joined); state != "observation_only" {
		t.Fatal("joined caller gained mutation authority", state)
	}
	select {
	case <-entry.done:
		t.Fatal("joined cancellation stopped initiated owner")
	default:
	}
	if state := cancelLifecycle(t, s, "run", first); state != "cancelled" {
		t.Fatal("initiator lost cancellation authority", state)
	}
	awaitControlled(t, entry.done, "initiated owner did not join")
	current, err := s.store.inspect(original.Instance.ID)
	if err != nil || current.Execution == nil || !current.Execution.Cancelled || current.Execution.Attempt != original.Instance.Execution.Attempt {
		t.Fatal("original cancellation outcome lost", current.Status, err)
	}
}
func TestLifecycleReservationIdentityAndExpiry(t *testing.T) {
	s, _, _ := sceneFixture(t)
	identity := reserveLifecycle(t, s, "gateway/start")
	wrong := identity
	wrong.DaemonGeneration = newID()
	if _, _, err := s.lifecycleContext(context.Background(), &wrong, "gateway/start"); err == nil {
		t.Fatal("replacement control admitted")
	}
	if _, _, err := s.lifecycleContext(context.Background(), &identity, "shared/start"); err == nil {
		t.Fatal("wrong family admitted")
	}
	s.lifecycleMu.Lock()
	s.lifecycleControls[identity.OperationID].expires = time.Now().Add(-time.Second)
	s.lifecycleMu.Unlock()
	if _, _, err := s.lifecycleContext(context.Background(), &identity, "gateway/start"); err == nil {
		t.Fatal("expired reservation admitted")
	}
	s.expireLifecycleControls()
	if cancel := s.lifecycleControls[identity.OperationID]; cancel != nil {
		t.Fatal("abandoned control retained")
	}
}

func TestLifecycleCompletedObserverRetainsTooLateResult(t *testing.T) {
	s, _, _ := sceneFixture(t)
	identity := reserveLifecycle(t, s, "gateway/stop")
	ctx, finish, err := s.lifecycleContext(context.Background(), &identity, "gateway/stop")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.gatewayControl(ctx, "stop", v1.GatewayRequest{APIVersion: v1.Version}); err != nil {
		t.Fatal(err)
	}
	finish()
	s.expireLifecycleControls()
	if state := cancelLifecycle(t, s, "gateway/stop", identity); state != "too_late" {
		t.Fatal("completed observer lost terminal identity", state)
	}
	finish(true)
	s.expireLifecycleControls()
	if _, err := s.lifecycleControl(v1.LifecycleControlRequest{APIVersion: v1.Version, Contract: v1.LifecycleContract, Kind: "gateway/stop", Identity: &identity}); err == nil {
		t.Fatal("retired observer retained authority")
	}
}
