package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"github.com/octacian/backlot/internal/client"
	"github.com/octacian/backlot/internal/daemon"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	v1 "github.com/octacian/backlot/api/v1"
	urfave "github.com/urfave/cli/v3"
)

func TestBrowserFlagsRejectBeforeDaemonAccess(t *testing.T) {
	for _, action := range [][]string{{"scene", "start"}, {"run"}, {"restart"}, {"reset"}, {"scene", "restart"}, {"scene", "reset"}} {
		for _, flags := range [][]string{{"--browser", "firefox"}, {"--open", "--browser", "t3"}, {"--open", "--browser", ""}, {"--open", "--browser", "-bad"}} {
			var stdout, stderr bytes.Buffer
			c := NewCommand(v1.VersionResponse{APIVersion: v1.Version}, &stdout, &stderr)
			args := append([]string{"backlot", "--json"}, action...)
			args = append(args, "target", "--state-dir", "/nonexistent-browser-fixture")
			args = append(args, flags...)
			err := c.Run(context.Background(), args)
			var detail *v1.PlanError
			if !errors.As(err, &detail) || detail.Code != "invalid_arguments" {
				t.Fatalf("%v reached daemon instead of rejecting options: %v", args, err)
			}
		}
	}
}

func TestBrowserPublicationApplicability(t *testing.T) {
	for _, p := range []v1.PlanResponse{{Lifetime: v1.Disposable, Publish: &v1.Publication{}}, {Lifetime: v1.Persistent}, {Lifetime: v1.Persistent, Publish: &v1.Publication{}}} {
		c := &urfave.Command{Name: "check", Flags: browserFlags(), Action: func(_ context.Context, c *urfave.Command) error {
			return validateBrowserPublication(c, p.Lifetime, p.Publish != nil)
		}}
		err := c.Run(context.Background(), []string{"check", "--open"})
		if (err == nil) != (p.Lifetime == v1.Persistent && p.Publish != nil) {
			t.Fatalf("incorrect applicability for %+v: %v", p, err)
		}
	}
}

func TestBrowserActivationArguments(t *testing.T) {
	for _, tc := range []struct {
		platform, browser string
		want              []string
	}{
		{"linux", "", []string{"gio", "open", "https://scene.invalid"}},
		{"linux", "/apps/browser.desktop", []string{"gio", "launch", "/apps/browser.desktop", "https://scene.invalid"}},
		{"darwin", "", []string{"open", "https://scene.invalid"}},
		{"darwin", "Google Chrome", []string{"open", "-a", "Google Chrome", "https://scene.invalid"}},
	} {
		if got := browserActivation(tc.platform, tc.browser, "https://scene.invalid"); !reflect.DeepEqual(got, tc.want) {
			t.Fatal(got, tc.want)
		}
	}
}

// The private socket exercises CLI readiness/authority boundaries; real desktop
// activation and fresh browser lifetime are separate runtime evidence.
func TestBrowserReadinessAndAttachedWarnings(t *testing.T) {
	for _, mode := range []string{"run-ready", "run-poll", "run-replaced", "run-failed", "scene-ready", "scene-poll", "scene-replaced", "attached", "attached-warning", "attached-warning-write", "attached-refusal", "id-reset-removed-publication", "run-unpublished-origin", "id-reset-added-publication", "named-reset-added-publication"} {
		t.Run(mode, func(t *testing.T) {
			root, err := os.MkdirTemp("/tmp", "bl-browser-")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.RemoveAll(root) })
			if mode == "id-reset-removed-publication" {
				manifest := `{"version":"backlot/v1","project":"adapter","tools":{"sh":"/bin/sh"},"components":{"seed":{"kind":"job","runtime":"native","policy":"each-start","command":{"tool":"sh","args":["-c","true"]}}},"scenes":{"dev":{"lifetime":"persistent","components":["seed"]}}}`
				if err := os.WriteFile(filepath.Join(root, "backlot.json"), []byte(manifest), 0600); err != nil {
					t.Fatal(err)
				}
			}
			addingPublication := strings.HasSuffix(mode, "reset-added-publication")
			if addingPublication {
				manifest := `{"version":"backlot/v1","project":"adapter","tools":{"sh":"/bin/sh"},"resources":{"port":{"kind":"port"},"origin":{"kind":"origin"}},"components":{"server":{"kind":"service","runtime":"native","command":{"tool":"sh","args":["-c","true"]},"resources":["port"],"ports":{"http":{"resource":"port"}},"readiness":{"kind":"tcp","target":{"ref":{"kind":"resource","name":"port","field":"port"}},"timeout":"15s"}}},"scenes":{"dev":{"lifetime":"persistent","components":["server"],"resources":["port","origin"],"publish":{"resource":"origin","routes":[{"path":"/","service":"server","port":"http","prefix":"preserve"}],"probe":{"kind":"http","target":{"ref":{"kind":"resource","name":"origin","field":"url"}},"timeout":"15s"}}}}}`
				if err := os.WriteFile(filepath.Join(root, "backlot.json"), []byte(manifest), 0600); err != nil {
					t.Fatal(err)
				}
			}
			record := filepath.Join(root, "argv")
			t.Setenv("BROWSER_RECORD", record)
			t.Setenv("PATH", root)
			launcher := "#!/bin/sh\nprintf '%s\\n' \"$@\" >> \"$BROWSER_RECORD\"\n"
			if strings.Contains(mode, "warning") {
				launcher += "exit 7\n"
			}
			for _, name := range []string{"gio", "open"} {
				if err := os.WriteFile(filepath.Join(root, name), []byte(launcher), 0700); err != nil {
					t.Fatal(err)
				}
			}
			listener, err := net.Listen("unix", daemon.SocketPath(root))
			if err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(daemon.SocketPath(root), 0600); err != nil {
				t.Fatal(err)
			}
			instance := attachedFaultInstance(root)
			instance.Status, instance.Operation.Status = v1.RuntimeReady, v1.RuntimeReady
			origin := "https://bl-" + instance.ID[:40] + ".fixture.invalid"
			instance.Plan.Publish = &v1.Publication{Resource: "origin", Routes: []v1.Route{{Path: "/", Service: "server", Port: "http", Prefix: "preserve"}}, Probe: v1.Probe{Kind: "http", Target: &v1.Value{Literal: &origin}, Timeout: "15s"}}
			if mode == "run-unpublished-origin" {
				instance.Plan.Publish = nil
			}
			instance.Execution.Origin = "https://bl-" + instance.ID[:40] + ".fixture.invalid"
			if strings.HasSuffix(mode, "poll") || strings.HasSuffix(mode, "replaced") {
				instance.Status, instance.Operation.Status = v1.Starting, v1.Starting
			}
			if mode == "run-failed" {
				instance.Status, instance.Operation.Status = v1.Failed, v1.Failed
				instance.Execution.Failure = "startup failed"
			}
			response := v1.InstanceResponse{APIVersion: v1.Version, Instance: instance}
			var stops, polls, optionalWrites, mutations atomic.Int32
			settled := make(chan struct{})
			scene := func(result v1.InstanceResponse) v1.SceneResponse {
				return v1.SceneResponse{APIVersion: v1.Version, Outcome: v1.SceneFound, DaemonGeneration: instance.ID, Checkout: &instance.Checkout, CanonicalTarget: &v1.SceneTarget{Scene: "dev", CWD: root}, Result: &result}
			}
			server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.Header().Set("X-Backlot-API-Version", v1.Version)
				next := response
				switch r.URL.Path {
				case "/v1/lifecycle/control":
					_ = json.NewEncoder(w).Encode(v1.LifecycleControlResponse{APIVersion: v1.Version, Identity: v1.LifecycleIdentity{DaemonGeneration: instance.ID, OperationID: strings.Repeat("e", 64)}, State: "pending"})
				case "/v1/reset":
					mutations.Add(1)
					execution := *next.Instance.Execution
					execution.Attempt = strings.Repeat("d", 64)
					next.Instance.Execution = &execution
					_ = json.NewEncoder(w).Encode(next)
				case "/v1/status":
					_ = json.NewEncoder(w).Encode(v1.DaemonStatusResponse{APIVersion: v1.Version, StateVersion: v1.StateVersion, Status: "running", PID: os.Getpid(), LeaseDuration: "1m"})
				case "/v1/scenes/start":
					_ = json.NewEncoder(w).Encode(scene(next))
				case "/v1/inspect", "/v1/scenes/status":
					polls.Add(1)
					if addingPublication {
						next.Instance.Plan.Publish = nil
					}
					next.Instance.Status, next.Instance.Operation.Status = v1.RuntimeReady, v1.RuntimeReady
					execution := *next.Instance.Execution
					if strings.HasSuffix(mode, "replaced") {
						execution.Attempt = strings.Repeat("c", 64)
					}
					next.Instance.Execution = &execution
					if r.URL.Path == "/v1/inspect" {
						_ = json.NewEncoder(w).Encode(next)
					} else {
						sc := scene(next)
						sc.Checkout, sc.CanonicalTarget = nil, nil
						if addingPublication {
							sc = scene(next)
							sc.CanonicalTarget.ProjectPath = root
						}
						_ = json.NewEncoder(w).Encode(sc)
					}
				case "/v1/logs":
					_ = json.NewEncoder(w).Encode(v1.LogsResponse{APIVersion: v1.Version, Records: []v1.LogRecord{}})
				case "/v1/attached/renew":
					if polls.Add(1) >= 2 {
						next.Instance.Status, next.Instance.Operation.Status = v1.Stopped, v1.Stopped
						close(settled)
					}
					sc := scene(next)
					sc.Checkout, sc.CanonicalTarget = nil, nil
					_ = json.NewEncoder(w).Encode(sc)
				case "/v1/attached/cancel":
					stops.Add(1)
					t.Error("browser failure acquired cleanup authority")
					w.WriteHeader(500)
				default:
					t.Errorf("unexpected request %s", r.URL.Path)
					w.WriteHeader(500)
				}
			})}
			done := make(chan struct{})
			go func() { defer close(done); _ = server.Serve(listener) }()
			t.Cleanup(func() { _ = server.Close(); <-done })
			peer := client.New(daemon.SocketPath(root))
			t.Cleanup(peer.Close)
			var out, diag bytes.Buffer
			var outputWriter io.Writer = &out
			if mode == "attached-warning-write" {
				outputWriter = browserWarningSink{t: t, writer: &out, settled: settled, calls: &optionalWrites}
			}
			c := &urfave.Command{Name: "test", Writer: outputWriter, ErrWriter: &diag, Flags: append(browserFlags(), &urfave.BoolFlag{Name: "json"}), Action: func(ctx context.Context, c *urfave.Command) error {
				if strings.HasPrefix(mode, "attached") {
					accepted := response
					accepted.Attachment = &v1.Attachment{Owner: v1.AttachedOwner{Attempt: instance.Execution.Attempt, DaemonGeneration: instance.ID, Token: "private"}, LeaseDuration: "30s"}
					return runAttached(ctx, c, peer, "50ms", func(context.Context) (v1.InstanceResponse, error) {
						if mode == "attached-refusal" {
							return v1.InstanceResponse{}, &v1.PlanError{Code: "conflict", Message: "existing attempt"}
						}
						return accepted, nil
					})
				}
				if strings.HasPrefix(mode, "scene") {
					return startScene(ctx, c, peer, v1.SceneTarget{Scene: "dev", CWD: root}, nil, nil)
				}
				return waitExecution(ctx, c, peer, v1.ExecutionOptions{}, response, func() int { return 130 })
			}}
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			if mode == "id-reset-removed-publication" || addingPublication {
				c = NewCommand(v1.VersionResponse{APIVersion: v1.Version}, &out, &diag)
				args := []string{"backlot", "reset", instance.ID, "--open", "--json", "--state-dir", root}
				if mode == "named-reset-added-publication" {
					args = []string{"backlot", "scene", "reset", "dev", "--project", root, "--open", "--json", "--state-dir", root}
				}
				err = c.Run(ctx, args)
			} else {
				err = c.Run(ctx, []string{"test", "--open", "--json"})
			}
			reject := strings.HasSuffix(mode, "replaced") || mode == "run-failed" || mode == "attached-refusal" || mode == "id-reset-removed-publication"
			if mode == "id-reset-removed-publication" {
				var detail *v1.PlanError
				if !errors.As(err, &detail) || detail.Code != "invalid_arguments" {
					t.Fatal("removed publication did not reject before mutation", err)
				}
			}
			if (err != nil) != reject {
				t.Fatalf("unexpected readiness result: %v %s", err, out.String())
			}
			if addingPublication {
				var result v1.InstanceResponse
				if mutations.Load() != 1 || json.Unmarshal(out.Bytes(), &result) != nil || result.Instance.Execution == nil || result.Instance.Execution.Attempt != strings.Repeat("d", 64) {
					t.Fatal("publication addition did not reset/open the newly accepted attempt", mutations.Load(), out.String())
				}
			} else if mutations.Load() != 0 {
				t.Fatal("invalid selection caused mutation")
			}
			argv, readErr := os.ReadFile(record)
			if reject || mode == "run-unpublished-origin" {
				if !os.IsNotExist(readErr) {
					t.Fatalf("opened failed/replaced attempt: %s", argv)
				}
			} else if readErr != nil || strings.Count(string(argv), instance.Execution.Origin) != 1 {
				t.Fatalf("did not open accepted origin exactly once: %q %v", argv, readErr)
			}
			if stops.Load() != 0 {
				t.Fatal("launcher/warning error stopped attached runtime")
			}
			if mode == "attached-warning-write" && (optionalWrites.Load() != 1 || polls.Load() < 2) {
				t.Fatal("optional warning bypassed renewal/settled output", optionalWrites.Load(), polls.Load())
			}
			if mode == "attached-warning" && !strings.Contains(out.String(), "desktop acceptance may be unknown") {
				t.Fatal("missing caller warning")
			}
			if strings.HasSuffix(mode, "poll") && polls.Load() == 0 {
				t.Fatal("readiness was not observed")
			}
		})
	}
}

func TestBrowserLinuxSelectorAndMissingActivationTool(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux desktop selection")
	}
	root := t.TempDir()
	for _, name := range []string{"missing.desktop", "directory.desktop", "regular.txt"} {
		path := filepath.Join(root, name)
		switch name {
		case "directory.desktop":
			if err := os.Mkdir(path, 0700); err != nil {
				t.Fatal(err)
			}
		case "regular.txt":
			if err := os.WriteFile(path, nil, 0600); err != nil {
				t.Fatal(err)
			}
		}
		var out bytes.Buffer
		c := NewCommand(v1.VersionResponse{APIVersion: v1.Version}, &out, &out)
		err := c.Run(context.Background(), []string{"backlot", "run", "dev", "--open", "--browser", path, "--state-dir", "/nonexistent-browser-fixture"})
		var detail *v1.PlanError
		if !errors.As(err, &detail) || detail.Code != "invalid_arguments" {
			t.Fatal("invalid selector reached daemon", err)
		}
	}
	t.Setenv("PATH", root)
	var out bytes.Buffer
	c := NewCommand(v1.VersionResponse{APIVersion: v1.Version}, &out, &out)
	err := c.Run(context.Background(), []string{"backlot", "run", "dev", "--open", "--state-dir", "/nonexistent-browser-fixture"})
	var detail *v1.PlanError
	if !errors.As(err, &detail) || detail.Code != "invalid_arguments" {
		t.Fatal("missing activation tool reached daemon", err)
	}
}

func TestBrowserActivationCancellationTransfersApplicationLifetime(t *testing.T) {
	root := t.TempDir()
	started, stop, ended := filepath.Join(root, "started"), filepath.Join(root, "stop"), filepath.Join(root, "ended")
	waitFor := func(path string) {
		t.Helper()
		timer := time.NewTimer(15 * time.Second)
		defer timer.Stop()
		tick := time.NewTicker(10 * time.Millisecond)
		defer tick.Stop()
		for {
			if _, err := os.Stat(path); err == nil {
				return
			}
			select {
			case <-timer.C:
				t.Fatalf("fixture did not publish %s", filepath.Base(path))
			case <-tick.C:
			}
		}
	}
	// The application owns its cooperative exit; no observed PID is used as
	// cleanup authority after its desktop activation leader has been joined.
	t.Cleanup(func() {
		if err := os.WriteFile(stop, nil, 0600); err != nil {
			t.Error(err)
		}
		waitFor(ended)
	})
	app := filepath.Join(root, "app")
	script := "#!/bin/sh\n: > " + started + "\nwhile test ! -f " + stop + "; do /bin/sleep 0.01; done\n: > " + ended + "\n"
	if err := os.WriteFile(app, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- activateBrowser(ctx, []string{"/bin/sh", "-c", app + " & wait"}, time.Second) }()
	waitFor(started)
	cancel()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("canceled activation reported success")
		}
	case <-time.After(15 * time.Second):
		t.Fatal("activation leader was not joined")
	}
	if _, err := os.Stat(ended); !os.IsNotExist(err) {
		t.Fatal("activation cancellation ended the transferred application", err)
	}
}

// This destination cannot accept optional warnings while the attachment is live.
// The readiness/log stream remains usable; no background writer is abandoned.
type browserWarningSink struct {
	t       *testing.T
	writer  io.Writer
	settled <-chan struct{}
	calls   *atomic.Int32
}

func (w browserWarningSink) Write(p []byte) (int, error) {
	if strings.Contains(string(p), "Browser activation failed") {
		w.calls.Add(1)
		select {
		case <-w.settled:
		case <-time.After(15 * time.Second):
			w.t.Error("optional warning blocked live lease renewal")
		}
		return 0, io.ErrClosedPipe
	}
	return w.writer.Write(p)
}
