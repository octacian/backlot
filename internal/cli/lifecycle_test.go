//go:build darwin || linux

package cli

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	v1 "github.com/octacian/backlot/api/v1"
	"github.com/octacian/backlot/internal/client"
	urfave "github.com/urfave/cli/v3"
)

func lifecycleSignalClient(t *testing.T, onCancel func(), routes ...http.HandlerFunc) (*client.Client, *atomic.Int32) {
	t.Helper()
	directory, err := os.MkdirTemp("/tmp", "bl-lifecycle-cli-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(directory) })
	socket := filepath.Join(directory, "daemon.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(socket, 0600); err != nil {
		t.Fatal(err)
	}
	identity := v1.LifecycleIdentity{DaemonGeneration: strings.Repeat("a", 64), OperationID: strings.Repeat("b", 64)}
	var cancellations atomic.Int32
	server := &http.Server{ReadHeaderTimeout: time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/lifecycle/control" && len(routes) != 0 {
			routes[0](w, r)
			return
		}
		var q v1.LifecycleControlRequest
		if r.URL.Path != "/v1/lifecycle/control" || json.NewDecoder(r.Body).Decode(&q) != nil || q.Validate() != nil {
			t.Error("invalid lifecycle control request")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		state := "pending"
		if q.Identity != nil {
			cancellations.Add(1)
			onCancel()
			state = "cancelled"
		}
		w.Header().Set("X-Backlot-API-Version", v1.Version)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(v1.LifecycleControlResponse{APIVersion: v1.Version, Identity: identity, State: state})
	})}
	served := make(chan error, 1)
	go func() { served <- server.Serve(listener) }()
	t.Cleanup(func() { _ = server.Close(); <-served })
	cli := client.New(socket)
	t.Cleanup(cli.Close)
	return cli, &cancellations
}
func lifecycleResult(t *testing.T, result <-chan error) error {
	t.Helper()
	select {
	case err := <-result:
		return err
	case <-time.After(15 * time.Second):
		t.Fatal("lifecycle observation did not return")
		return nil
	}
}
func TestLifecycleAcknowledgementDoesNotInventSettlement(t *testing.T) {
	for _, unknown := range []bool{false, true} {
		t.Run(map[bool]string{false: "confirmed-export", true: "missing-result"}[unknown], func(t *testing.T) {
			cancelled := make(chan struct{})
			cli, _ := lifecycleSignalClient(t, func() { close(cancelled) })
			signals := make(chan os.Signal, 2)
			started := make(chan struct{})
			result := make(chan error, 1)
			command := &urfave.Command{Name: "fixture", Writer: io.Discard, ErrWriter: io.Discard}
			go func() {
				result <- observeLifecycle(context.Background(), command, cli, "export", func(ctx context.Context, c *urfave.Command, _ *v1.LifecycleIdentity) error {
					close(started)
					<-cancelled
					code := "export_interrupted"
					if unknown {
						code = "result_unknown"
					}
					return lifecycleOutput(ctx, c, nil, &v1.PlanError{Code: code, Message: "owned fixture outcome"})
				}, signals)
			}()
			select {
			case <-started:
			case <-time.After(15 * time.Second):
				t.Fatal("lifecycle worker did not start")
			}
			signals <- syscall.SIGTERM
			err := lifecycleResult(t, result)
			if unknown {
				var detail *v1.PlanError
				if !errors.As(err, &detail) || detail.Code != "result_unknown" {
					t.Fatal("unknown completion became a clean signal exit", err)
				}
			} else {
				var exit *ExitError
				if !errors.As(err, &exit) || exit.Code != 143 {
					t.Fatal("confirmed cancellation lost signal identity", err)
				}
			}
		})
	}
}

type lifecycleBlockedWriter struct {
	entered, release chan struct{}
	once             sync.Once
	skip             int32
	writes           atomic.Int32
}

func (w *lifecycleBlockedWriter) Write(data []byte) (int, error) {
	if w.writes.Add(1) <= w.skip {
		return len(data), nil
	}
	w.once.Do(func() { close(w.entered) })
	<-w.release
	return len(data), nil
}
func TestLifecycleSecondInterruptEscapesBlockedExchangeAndOutput(t *testing.T) {
	for _, failed := range []bool{false, true} {
		t.Run(map[bool]string{false: "unknown", true: "known-failure"}[failed], func(t *testing.T) {
			cancelEntered, cancelRelease := make(chan struct{}), make(chan struct{})
			var cancelOnce sync.Once
			cli, calls := lifecycleSignalClient(t, func() { close(cancelEntered); <-cancelRelease })
			writer := &lifecycleBlockedWriter{entered: make(chan struct{}), release: make(chan struct{})}
			var outputOnce sync.Once
			t.Cleanup(func() {
				cancelOnce.Do(func() { close(cancelRelease) })
				outputOnce.Do(func() { close(writer.release) })
			})
			signals := make(chan os.Signal, 2)
			result := make(chan error, 1)
			workerDone := make(chan struct{})
			command := &urfave.Command{Name: "fixture", Writer: writer, ErrWriter: io.Discard}
			go func() {
				result <- observeLifecycle(context.Background(), command, cli, "gateway/restart", func(ctx context.Context, c *urfave.Command, _ *v1.LifecycleIdentity) error {
					defer close(workerDone)
					if failed {
						recordLifecycleOutcome(ctx, nil, &v1.PlanError{Code: "cleanup_failed", Message: "earlier owned step failed"})
					}
					_, err := io.WriteString(c.Writer, "owned operation progress\n")
					return err
				}, signals)
			}()
			select {
			case <-writer.entered:
			case <-time.After(15 * time.Second):
				t.Fatal("output boundary not reached")
			}
			signals <- os.Interrupt
			select {
			case <-cancelEntered:
			case <-time.After(15 * time.Second):
				t.Fatal("cancellation not attempted")
			}
			signals <- os.Interrupt
			err := lifecycleResult(t, result)
			var exit *ExitError
			want := 130
			if failed {
				want = 1
			}
			if !errors.As(err, &exit) || exit.Code != want || calls.Load() != 1 {
				t.Fatal("escape repeated cancellation or masked failure", err, calls.Load())
			}
			cancelOnce.Do(func() { close(cancelRelease) })
			outputOnce.Do(func() { close(writer.release) })
			select {
			case <-workerDone:
			case <-time.After(15 * time.Second):
				t.Fatal("released output owner did not join")
			}
		})
	}
}
func TestLifecycleCallerContextEndsOnlyObservation(t *testing.T) {
	cli, cancellations := lifecycleSignalClient(t, func() { t.Error("caller cancellation invoked explicit intent") })
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	started := make(chan struct{})
	result := make(chan error, 1)
	command := &urfave.Command{Name: "fixture", Writer: io.Discard, ErrWriter: io.Discard}
	go func() {
		result <- observeLifecycle(ctx, command, cli, "run", func(ctx context.Context, _ *urfave.Command, _ *v1.LifecycleIdentity) error {
			close(started)
			<-ctx.Done()
			return ctx.Err()
		}, make(chan os.Signal, 2))
	}()
	select {
	case <-started:
	case <-time.After(15 * time.Second):
		t.Fatal("lifecycle worker did not start")
	}
	cancel()
	if err := lifecycleResult(t, result); !errors.Is(err, context.Canceled) || cancellations.Load() != 0 {
		t.Fatal("caller context acquired cancellation authority", err, cancellations.Load())
	}
}

func TestLifecycleEscapeRetainsIntermediateFailure(t *testing.T) {
	for _, family := range []string{"run", "scene", "run-stderr", "scene-stderr", "cleanup-failed", "cleanup-unresolved"} {
		t.Run(family, func(t *testing.T) {
			blockedStderr := strings.HasSuffix(family, "-stderr")
			family := strings.TrimSuffix(family, "-stderr")
			id := strings.Repeat("a", 64)
			attempt := strings.Repeat("c", 64)
			root := t.TempDir()
			response := v1.InstanceResponse{APIVersion: v1.Version, Instance: v1.Instance{ID: id, Checkout: v1.CheckoutIdentity{ID: id, Path: root}, CreatedAt: time.Now().UTC().Format(time.RFC3339Nano), Status: v1.Stopping, Operation: v1.Operation{ID: id, Status: v1.Stopping, Allocations: []v1.AllocationRecord{{ID: id, Kind: "private_snapshot", Phase: "effect"}}}, Plan: v1.PlanResponse{APIVersion: v1.Version, Project: "fixture", Scene: "dev", Checkout: root, ManifestPath: filepath.Join(root, "backlot.json"), Lifetime: v1.Persistent, Components: []v1.PlannedComponent{}}, Execution: &v1.ExecutionResult{Attempt: attempt, Failure: "owned job failed", Components: []v1.ComponentResult{}}}}
			starting := response
			starting.Instance.Status, starting.Instance.Operation.Status = v1.Starting, v1.Starting
			initial := *response.Instance.Execution
			initial.Failure = ""
			starting.Instance.Execution = &initial
			var polls atomic.Int32
			cancelEntered, held, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
			var released sync.Once
			t.Cleanup(func() { released.Do(func() { close(release) }) })
			writer := &lifecycleBlockedWriter{entered: make(chan struct{}), release: release, skip: 1}
			cli, calls := lifecycleSignalClient(t, func() { close(cancelEntered) }, func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("X-Backlot-API-Version", v1.Version)
				w.Header().Set("Content-Type", "application/json")
				switch r.URL.Path {
				case "/v1/status":
					_ = json.NewEncoder(w).Encode(v1.DaemonStatusResponse{APIVersion: v1.Version, StateVersion: v1.StateVersion, Status: "running", PID: os.Getpid(), LeaseDuration: "30s"})
				case "/v1/inspect":
					if polls.Add(1) == 1 {
						_ = json.NewEncoder(w).Encode(response)
						return
					}
					close(held)
					<-r.Context().Done()
				case "/v1/scenes/start":
					_ = json.NewEncoder(w).Encode(v1.SceneResponse{APIVersion: v1.Version, DaemonGeneration: id, Outcome: v1.SceneFound, Checkout: &response.Instance.Checkout, CanonicalTarget: &v1.SceneTarget{Scene: "dev", CWD: root, ProjectPath: root}, Result: &starting})
				case "/v1/scenes/status":
					if polls.Add(1) == 1 {
						_ = json.NewEncoder(w).Encode(v1.SceneResponse{APIVersion: v1.Version, DaemonGeneration: id, Outcome: v1.SceneFound, Result: &response})
						return
					}
					close(held)
					<-r.Context().Done()
				case "/v1/cleanup":
					w.Header().Set("Content-Type", "application/x-ndjson")
					for _, record := range []v1.CleanupRecord{{APIVersion: v1.Version, Type: "accepted", DaemonGeneration: id, OperationID: id}, {APIVersion: v1.Version, Type: "target", DaemonGeneration: id, OperationID: id, InstanceID: id, Outcome: strings.TrimPrefix(family, "cleanup-"), Reason: "cleanup_failed"}} {
						_ = json.NewEncoder(w).Encode(record)
					}
					w.(http.Flusher).Flush()
					<-r.Context().Done()
				default:
					t.Error("unexpected failure observation route", r.URL.Path)
				}
			})
			signals := make(chan os.Signal, 2)
			result, joined := make(chan error, 1), make(chan struct{})
			command := &urfave.Command{Name: "fixture", Writer: io.Discard, ErrWriter: io.Discard}
			if blockedStderr {
				command.ErrWriter = writer
			}
			kind := "run"
			if family == "scene" {
				kind = "scene/start"
			}
			if strings.HasPrefix(family, "cleanup") {
				kind, command.Writer = "cleanup", writer
			}
			go func() {
				result <- observeLifecycle(context.Background(), command, cli, kind, func(ctx context.Context, c *urfave.Command, identity *v1.LifecycleIdentity) error {
					defer close(joined)
					if kind == "cleanup" {
						c.Flags = []urfave.Flag{&urfave.BoolFlag{Name: "json", Value: true}}
						return applyCleanup(ctx, c, cli, v1.CleanupRequest{APIVersion: v1.Version, Contract: v1.CleanupContract, Control: identity, CheckoutID: id, ApplyPreview: id})
					}
					if family == "scene" {
						return startScene(ctx, c, cli, v1.SceneTarget{Scene: "dev", CWD: root, ProjectPath: root}, nil, nil, identity)
					}
					return waitExecution(ctx, c, cli, v1.ExecutionOptions{}, starting, func() int { return 130 })
				}, signals)
			}()
			boundary := held
			if kind == "cleanup" || blockedStderr {
				boundary = writer.entered
			}
			select {
			case <-boundary:
			case <-time.After(15 * time.Second):
				t.Fatal("validated intermediate failure not observed")
			}
			signals <- os.Interrupt
			select {
			case <-cancelEntered:
			case <-time.After(15 * time.Second):
				t.Fatal("cancellation not attempted")
			}
			signals <- os.Interrupt
			var exit *ExitError
			if err := lifecycleResult(t, result); !errors.As(err, &exit) || exit.Code != 1 || calls.Load() != 1 {
				t.Fatal("escape masked validated failure", err, calls.Load())
			}
			released.Do(func() { close(release) })
			select {
			case <-joined:
			case <-time.After(15 * time.Second):
				t.Fatal("released observer did not join")
			}
		})
	}
}

func TestLifecycleCancelledTerminalPreservesSignalAndEarlierFailures(t *testing.T) {
	for _, tc := range []struct {
		name           string
		terminal       int
		earlierFailure bool
		cleanupFailure string
		signal         os.Signal
		want           int
	}{
		{"native-signal", -1, false, "", os.Interrupt, 130},
		{"cancelled-terminal-exit", 23, false, "", syscall.SIGTERM, 143},
		{"earlier-terminal-failure", -1, true, "", os.Interrupt, 1},
		{"independent-cleanup-failure", -1, false, "cleanup failed", syscall.SIGTERM, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cancelled := make(chan struct{})
			cli, requests := lifecycleSignalClient(t, func() { close(cancelled) })
			signals := make(chan os.Signal, 2)
			started := make(chan struct{})
			result := make(chan error, 1)
			command := &urfave.Command{Name: "fixture", Writer: io.Discard, ErrWriter: io.Discard}
			go func() {
				result <- observeLifecycle(context.Background(), command, cli, "run", func(ctx context.Context, c *urfave.Command, _ *v1.LifecycleIdentity) error {
					if tc.earlierFailure {
						exit := 23
						recordLifecycleOutcome(ctx, v1.InstanceResponse{Instance: v1.Instance{Status: v1.Stopping, Execution: &v1.ExecutionResult{TerminalExitCode: &exit}}}, nil)
					}
					close(started)
					<-cancelled
					instance := v1.Instance{Status: v1.Cancelled, Execution: &v1.ExecutionResult{Cancelled: true, TerminalExitCode: &tc.terminal, CleanupFailure: tc.cleanupFailure}}
					if err := lifecycleOutput(ctx, c, v1.InstanceResponse{Instance: instance}, nil); err != nil {
						return err
					}
					return executionExit(instance)
				}, signals)
			}()
			select {
			case <-started:
			case <-time.After(15 * time.Second):
				t.Fatal("lifecycle worker did not start")
			}
			signals <- tc.signal
			var exit *ExitError
			if err := lifecycleResult(t, result); !errors.As(err, &exit) || exit.Code != tc.want {
				t.Fatalf("cancelled terminal result %v (exit %+v), want %d", err, exit, tc.want)
			}
			if requests.Load() != 1 {
				t.Fatalf("cancellation requests %d, want 1", requests.Load())
			}
		})
	}
}
