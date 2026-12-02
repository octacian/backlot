//go:build darwin || linux

package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	v1 "github.com/octacian/backlot/api/v1"
)

func lifecycleHandler(t *testing.T, s *service) {
	t.Helper()
	listener, err := net.Listen("unix", SocketPath(s.directory))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(SocketPath(s.directory), 0600); err != nil {
		t.Fatal(err)
	}
	server := &http.Server{ReadHeaderTimeout: time.Second, Handler: handler(s, v1.DaemonStatusResponse{APIVersion: v1.Version, StateVersion: v1.StateVersion, Status: "running", PID: os.Getpid(), LeaseDuration: "30s"}, func() {})}
	done := make(chan error, 1)
	go func() { done <- server.Serve(listener) }()
	t.Cleanup(func() {
		_ = server.Close()
		<-done
		if err := s.stop(); err != nil {
			t.Error(err)
		}
	})
}
func lifecycleCLI(t *testing.T, binary, dir string, want int, args ...string) []byte {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, binary, append(args, "--state-dir", dir, "--json")...)
	command.WaitDelay = 15 * time.Second
	var diagnostic bytes.Buffer
	command.Stderr = &diagnostic
	data, err := command.Output()
	code := 0
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		code = exit.ExitCode()
	} else if err != nil {
		t.Fatal(err)
	}
	if code != want {
		t.Fatalf("CLI %v exit %d want %d: %s %s", args, code, want, data, diagnostic.String())
	}
	return data
}

// This checks real CLI/API/journal flow against an owned Engine protocol fixture.
// Live Docker/SQL behavior is covered separately by the opt-in runtime regression.
func testLifecycleSharedCLIProtocol(t *testing.T, binary string) {
	s, _, _ := sceneFixture(t)
	record := sharedLockRecord(newID())
	record.Server = ownedResource{Kind: "container", Name: "owned-shared", ID: newID(), Token: newID()}
	record.Status = "running"
	record.ImageID = "sha256:" + newID()
	record.Volume = ownedResource{Kind: "volume", Name: "owned-volume", ID: "owned-volume", Token: newID()}
	record.Network = ownedResource{Kind: "network", Name: "owned-network", ID: newID(), Token: newID()}
	running, fail := atomic.Bool{}, atomic.Bool{}
	running.Store(true)
	stopped, release := make(chan struct{}), make(chan struct{})
	var once, releaseOnce sync.Once
	defer releaseOnce.Do(func() { close(release) })
	starts := atomic.Int32{}
	removeEntered, removeRelease := make(chan struct{}), make(chan struct{})
	var removalRelease sync.Once
	defer removalRelease.Do(func() { close(removeRelease) })
	engine := forceEngine(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/containers/"+record.Server.ID+"/json":
			environment, storage := sharedServerSettings(record)
			_ = json.NewEncoder(w).Encode(map[string]any{"Id": record.Server.ID, "Image": record.ImageID, "Config": map[string]any{"Labels": map[string]string{"io.backlot.owner": record.Server.Token}, "Env": environment, "Cmd": record.EffectiveArgs}, "HostConfig": map[string]any{"RestartPolicy": map[string]string{"Name": "no"}}, "Mounts": []map[string]any{{"Destination": storage, "Name": record.Volume.Name, "RW": true}}, "NetworkSettings": map[string]any{"Networks": map[string]any{record.Network.Name: map[string]string{"NetworkID": record.Network.ID}}}, "State": map[string]bool{"Running": running.Load()}})
		case r.Method == http.MethodPost && r.URL.Path == "/containers/"+record.Server.ID+"/stop":
			if fail.Load() {
				w.WriteHeader(http.StatusInternalServerError)
				_ = json.NewEncoder(w).Encode(map[string]string{"message": "owned failure"})
				return
			}
			once.Do(func() { close(stopped); <-release })
			running.Store(false)
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodDelete && r.URL.Path == "/containers/"+record.Server.ID:
			close(removeEntered)
			<-removeRelease
			w.WriteHeader(http.StatusInternalServerError)
			_ = json.NewEncoder(w).Encode(map[string]string{"message": "independent owned removal failure"})
		case r.Method == http.MethodPost && r.URL.Path == "/containers/"+record.Server.ID+"/start":
			starts.Add(1)
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Error("unexpected provider action", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusBadRequest)
		}
	})
	record.Endpoint = engine.DaemonHost()
	record.Configuration = sharedDigest(record.Declaration, record.Endpoint)
	if err := s.store.saveSharedFixture(record); err != nil {
		t.Fatal(err)
	}
	lifecycleHandler(t, s)
	command := exec.Command(binary, "shared", "restart", record.ID, "--state-dir", s.directory, "--json")
	var output, diagnostic bytes.Buffer
	command.Stdout = &output
	command.Stderr = &diagnostic
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	done := waitFixtureChild(command)
	waited := false
	defer func() {
		if !waited {
			cleanupFixtureChild(t, command, done)
		}
	}()
	awaitControlled(t, stopped, "shared stop did not reach provider")
	s.lifecycleMu.Lock()
	var intent context.Context
	for _, c := range s.lifecycleControls {
		if c.kind == "shared/restart" && c.accepted {
			intent = c.ctx
		}
	}
	s.lifecycleMu.Unlock()
	if intent == nil {
		t.Fatal("accepted command intent absent")
	}
	if err := command.Process.Signal(os.Interrupt); err != nil {
		t.Fatal(err)
	}
	awaitLifecycleCancellation(t, s, intent, "explicit intent not delivered while stop held provider")
	releaseOnce.Do(func() { close(release) })
	select {
	case err := <-done:
		waited = true
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != 130 {
			t.Fatal(err, output.String(), diagnostic.String())
		}
	case <-time.After(15 * time.Second):
		t.Fatal("cancelled CLI did not settle")
	}
	retained, err := s.store.sharedService(record.ID)
	if err != nil || retained.Status != "stopped" || starts.Load() != 0 || running.Load() {
		t.Fatal("restart continued or stop was unacknowledged", retained.Status, starts.Load(), err)
	}
	lifecycleCLI(t, binary, s.directory, 0, "shared", "stop", record.ID)
	fail.Store(true)
	lifecycleCLI(t, binary, s.directory, 1, "shared", "stop", record.ID)
	fail.Store(false)
	removal := exec.Command(binary, "shared", "destroy", record.ID, "--state-dir", s.directory, "--json")
	var removalOutput, removalDiagnostic bytes.Buffer
	removal.Stdout, removal.Stderr = &removalOutput, &removalDiagnostic
	if err := removal.Start(); err != nil {
		t.Fatal(err)
	}
	removalDone := waitFixtureChild(removal)
	removalWaited := false
	defer func() {
		if !removalWaited {
			cleanupFixtureChild(t, removal, removalDone)
		}
	}()
	awaitControlled(t, removeEntered, "shared removal did not reach provider")
	intent = nil
	s.lifecycleMu.Lock()
	for _, c := range s.lifecycleControls {
		if c.kind == "shared/destroy" && c.accepted {
			intent = c.ctx
		}
	}
	s.lifecycleMu.Unlock()
	if intent == nil {
		t.Fatal("accepted destruction intent absent")
	}
	if err := removal.Process.Signal(os.Interrupt); err != nil {
		t.Fatal(err)
	}
	awaitLifecycleCancellation(t, s, intent, "removal cancellation not acknowledged")
	removalRelease.Do(func() { close(removeRelease) })
	select {
	case err := <-removalDone:
		removalWaited = true
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != 1 || !bytes.Contains(removalOutput.Bytes(), []byte(`"code":"internal"`)) {
			t.Fatal("cancellation replaced independent removal failure", err, removalOutput.String(), removalDiagnostic.String())
		}
	case <-time.After(15 * time.Second):
		t.Fatal("failed removal did not settle")
	}
	retained, err = s.store.sharedService(record.ID)
	if err != nil || retained.Server.Removed || retained.Volume.Removed || retained.Network.Removed {
		t.Fatal("failed shared removal lost obligations", retained, err)
	}
	t.Log("actual CLI cancelled between completed shared stop and replacement start; original provider failure remains nonzero")
}

// Parent Done closes before cancellation propagates to every child context.
// The control mutex is released only after that propagation has completed.
func awaitLifecycleCancellation(t *testing.T, s *service, intent context.Context, message string) {
	t.Helper()
	awaitControlled(t, intent.Done(), message)
	s.lifecycleMu.Lock()
	cancelled := intent.Err() == context.Canceled
	s.lifecycleMu.Unlock()
	if !cancelled {
		t.Fatal("lifecycle intent ended without explicit cancellation", intent.Err())
	}
}

func testLifecycleStopCheckpointCLI(t *testing.T, binary string) {
	for _, family := range []string{"stop", "scene-stop", "restart", "reset", "destroy", "stop-independent-failure"} {
		t.Run(family, func(t *testing.T) {
			s, q := attachedCoordinator(t)
			q.Attached = false
			original, err := s.run(context.Background(), q)
			if err != nil {
				t.Fatal(err)
			}
			s.mu.Lock()
			entry := s.executions[original.Instance.ID]
			s.mu.Unlock()
			deadline, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			for !entry.startupReady.Load() {
				if deadline.Err() != nil {
					t.Fatal("initiated runtime did not become ready")
				}
				runtime.Gosched()
			}
			lifecycleHandler(t, s)
			entry.mu.Lock()
			var unlock sync.Once
			releaseStop := entry.mu.Unlock
			issued := make(chan struct{})
			independent := family == "stop-independent-failure"
			if independent {
				originalCancel, release := entry.cancel, make(chan struct{})
				var cancellation sync.Once
				entry.cancel = func() { cancellation.Do(func() { originalCancel(); close(issued); <-release }) }
				entry.mu.Unlock()
				releaseStop = func() { close(release) }
				s.store.sharedCheckpoint = func(point string) error {
					if point == "cancel-effect" {
						return errors.Join(context.Canceled, errors.New("independent stop settlement failure"))
					}
					return nil
				}
			}
			defer func() {
				unlock.Do(releaseStop)
				if independent {
					entry.mu.Lock()
					entry.cancel()
					entry.mu.Unlock()
					awaitControlled(t, entry.done, "issued fixture owner did not join")
					s.store.sharedCheckpoint = nil
				}
			}()
			args := []string{family, original.Instance.ID}
			kind := family
			if independent {
				kind, args[0] = "stop", "stop"
			}
			if family == "scene-stop" {
				kind = "scene/stop"
				args = []string{"scene", "stop", "dev", "--project", q.Plan.ProjectPath}
			}
			args = append(args, "--state-dir", s.directory, "--json")
			command := exec.Command(binary, args...)
			var output, diagnostic bytes.Buffer
			command.Stdout, command.Stderr = &output, &diagnostic
			if err := command.Start(); err != nil {
				t.Fatal(err)
			}
			done, waited := waitFixtureChild(command), false
			defer func() {
				if !waited {
					cleanupFixtureChild(t, command, done)
				}
			}()
			for {
				s.mu.Lock()
				atStop := entry.taskAdmissionClosed
				s.mu.Unlock()
				if atStop {
					break
				}
				if deadline.Err() != nil {
					t.Fatal("stop did not reach live owner before checkpoint")
				}
				runtime.Gosched()
			}
			if independent {
				awaitControlled(t, issued, "independent stop effect was not issued")
			}
			s.lifecycleMu.Lock()
			var intent context.Context
			for _, control := range s.lifecycleControls {
				if control.kind == kind && control.accepted {
					intent = control.ctx
				}
			}
			s.lifecycleMu.Unlock()
			if intent == nil {
				t.Fatal("accepted stop control absent")
			}
			signal := os.Interrupt
			want := 130
			if family == "scene-stop" || family == "reset" {
				signal, want = syscall.SIGTERM, 143
			}
			if err := command.Process.Signal(signal); err != nil {
				t.Fatal(err)
			}
			awaitLifecycleCancellation(t, s, intent, "explicit stop cancellation not acknowledged")
			unlock.Do(releaseStop)
			errorCode := "cancelled"
			if independent {
				want, errorCode = 1, "internal"
			}
			select {
			case err := <-done:
				waited = true
				var exit *exec.ExitError
				if !errors.As(err, &exit) || exit.ExitCode() != want || !bytes.Contains(output.Bytes(), []byte(`"code":"`+errorCode+`"`)) {
					t.Fatal("pure checkpoint cancellation became independent failure", err, output.String(), diagnostic.String())
				}
			case <-time.After(15 * time.Second):
				t.Fatal("checkpoint cancellation did not settle")
			}
			if !independent {
				select {
				case <-entry.done:
					t.Fatal("cancelled checkpoint issued stop to original owner")
				default:
				}
			}
			current, err := s.store.inspect(original.Instance.ID)
			if err != nil || current.Execution == nil || current.Execution.Attempt != original.Instance.Execution.Attempt || !independent && (current.Status != v1.Stopping || current.Execution.Cancelled) {
				t.Fatal("cancelled checkpoint replaced original runtime", current, err)
			}
			if independent {
				awaitControlled(t, entry.done, "issued stop owner did not settle")
			}
			s.store.sharedCheckpoint = nil
			if _, err := s.stopRuntimeRequest(context.Background(), v1.StopRequest{APIVersion: v1.Version, InstanceID: current.ID}); err != nil {
				t.Fatal("explicit retained-owner retry failed", err)
			}
		})
	}
}
