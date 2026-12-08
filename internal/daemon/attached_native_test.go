//go:build darwin || linux

package daemon

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	v1 "github.com/octacian/backlot/api/v1"
)

func TestAttachedNativeCLI(t *testing.T) {
	binary := filepath.Join(t.TempDir(), "backlot")
	if out, err := exec.Command("go", "build", "-race", "-o", binary, "../../cmd/backlot").CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
	t.Setenv("BACKLOT_PROJECT_CONFIG_DIR", filepath.Join(shortTemp(t), "registry"))
	t.Run("detach-shared-terminal", func(t *testing.T) { testAttachedSharedTerminal(t, binary) })
	t.Run("api-detach", func(t *testing.T) {
		h := newNativeHarness(t, binary)
		gatePath := filepath.Join(h.project, "bind-gate.sock")
		gate, err := net.ListenUnix("unix", &net.UnixAddr{Name: gatePath, Net: "unix"})
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = gate.Close() }()
		server := h.manifest.Components["server"]
		server.Environment.Assign["FIXTURE_BIND_GATE"] = v1.Value{Literal: ptr(gatePath)}
		h.manifest.Components["server"] = server
		h.write()
		ctx := context.Background()
		control, err := h.cli.LifecycleControl(ctx, v1.LifecycleControlRequest{APIVersion: v1.Version, Contract: v1.LifecycleContract, Kind: "run"})
		if err != nil {
			t.Fatal(err)
		}
		q := h.request("dev")
		q.Attached, q.Control = true, &control.Identity
		accepted, err := h.cli.Run(ctx, q)
		if err != nil {
			t.Fatal(err)
		}
		owner := ownerRequest(accepted)
		if err := gate.SetDeadline(time.Now().Add(20 * time.Second)); err != nil {
			t.Fatal(err)
		}
		connection, err := gate.AcceptUnix()
		if err != nil {
			t.Fatal("native root did not reach readiness gate", err)
		}
		defer func() { _ = connection.Close() }()
		if _, err := h.cli.DetachAttached(ctx, owner); err == nil {
			t.Fatal("non-ready native attempt detached")
		}
		if err := connection.Close(); err != nil {
			t.Fatal(err)
		}
		ready := h.state(accepted.Instance.ID, v1.RuntimeReady)
		detached, err := h.cli.DetachAttached(ctx, owner)
		if err != nil || !detached.Detached || detached.Result.Instance.Execution.Attempt != ready.Instance.Execution.Attempt {
			t.Fatal("native release failed", err)
		}
		if _, err := h.cli.DetachAttached(ctx, owner); err == nil {
			t.Fatal("duplicate native release accepted")
		}
		cancelled, err := h.cli.LifecycleControl(ctx, v1.LifecycleControlRequest{APIVersion: v1.Version, Contract: v1.LifecycleContract, Kind: "run", Identity: &control.Identity})
		if err != nil {
			// Ordinary expiry may already have retired the settled transient handle.
			code(t, err, "not_found")
		} else if cancelled.State != "too_late" {
			t.Fatal("released initiating authority survived", cancelled.State, err)
		}
		if _, err := h.cli.Attached(ctx, owner, true); err == nil {
			t.Fatal("released native attachment could cancel")
		}
		// Independent application response proves release preserved the live native
		// consumer; the coordinator test separately advances its former lease.
		httpClient := &http.Client{Timeout: 5 * time.Second}
		response, err := httpClient.Get(fmt.Sprintf("http://127.0.0.1:%d", ready.Instance.Execution.Ports["port"]))
		if err != nil {
			t.Fatal("released native application unavailable", err)
		}
		body, readErr := io.ReadAll(response.Body)
		_ = response.Body.Close()
		if readErr != nil || response.StatusCode != http.StatusOK || string(body) != "ok" {
			t.Fatal("released native application response", response.StatusCode, string(body), readErr)
		}
		if _, err := h.cli.StopExecution(ctx, owner.InstanceID); err != nil {
			t.Fatal(err)
		}
		h.absent()
	})
	for _, scenario := range []struct {
		name   string
		signal os.Signal
		exit   int
	}{
		{"scene", os.Interrupt, 130}, {"run", syscall.SIGTERM, 143}, {"failure", nil, 1}, {"loss", os.Kill, -1}, {"external-stop", nil, 0},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			h := newNativeHarness(t, binary, "2s")
			delete(h.manifest.Scenes, "test")
			h.manifest.Tools["sh"] = "sh"
			h.manifest.Resources["data"] = v1.Resource{Kind: "directory"}
			h.manifest.Resources["password"] = v1.Resource{Kind: "secret"}
			env := v1.Environment{Assign: map[string]v1.Value{"DATA": {Ref: &v1.Reference{Kind: "resource", Name: "data", Field: "path"}}, "SECRET": {Ref: &v1.Reference{Kind: "resource", Name: "password", Field: "value"}}}}
			h.manifest.Components["prep"] = v1.Component{Kind: v1.Job, Runtime: v1.Native, Policy: v1.FreshOnly, Initializes: []string{"data"}, Resources: []string{"data", "password"}, Environment: env, Command: &v1.Command{Tool: "sh", Args: v1.StringArguments("-c", "printf '%s' \"$SECRET\" > \"$DATA/init\"")}}
			h.manifest.Components["verify"] = v1.Component{Kind: v1.Job, Runtime: v1.Native, Policy: v1.EachStart, Resources: []string{"data", "password"}, Environment: env, Command: &v1.Command{Tool: "sh", Args: v1.StringArguments("-c", `test "$(cat "$DATA/init")" = "$SECRET"`)}, DependsOn: []v1.Dependency{{Component: "server", Condition: v1.Ready}}}
			server := h.manifest.Components["server"]
			server.Fixtures = map[string]v1.Fixture{"password": {Value: v1.Value{Ref: &v1.Reference{Kind: "resource", Name: "password", Field: "value"}}}}
			server.Resources = append(server.Resources, "password")
			server.DependsOn = []v1.Dependency{{Component: "prep", Condition: v1.Completed}}
			h.manifest.Components["server"] = server
			h.manifest.Components["peer"] = v1.Component{Kind: v1.Service, Runtime: v1.Native, Command: &v1.Command{Tool: "sh", Args: v1.StringArguments("-c", "exec sleep 120")}, Readiness: &v1.Probe{Kind: "command", Command: &v1.Command{Tool: "sh", Args: v1.StringArguments("-c", "true")}, Timeout: "30s"}}
			h.manifest.Scenes["peer"] = v1.Scene{Lifetime: v1.Persistent, Components: []string{"peer"}}
			scene := h.manifest.Scenes["dev"]
			scene.StartupDetails = []v1.StartupDetailSelection{{Component: "server", Fixture: "password", Label: "Password"}}
			scene.Components = append(scene.Components, "prep", "job", "verify")
			scene.Resources = append(scene.Resources, "data", "password")
			h.manifest.Scenes["dev"] = scene
			h.write()
			peer := h.run("peer").Instance.ID
			h.state(peer, v1.RuntimeReady)
			args := []string{"scene", "start"}
			if scenario.name == "run" {
				args = []string{"run"}
			}
			args = append(args, "--attached", "--json", "--state-dir", h.dir, "--stop-grace", "50ms", "dev")
			cmd := exec.Command(binary, args...)
			cmd.Dir = h.project
			reader, writer, err := os.Pipe()
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = reader.Close() }()
			var stderr bytes.Buffer
			cmd.Stdout, cmd.Stderr = writer, &stderr
			records := make(chan v1.AttachedRecord, 128)
			done := make(chan struct{})
			var waitErr error
			t.Cleanup(func() {
				select {
				case <-done:
				default:
					_ = cmd.Process.Kill()
					<-done
				}
			})
			if err := cmd.Start(); err != nil {
				_ = writer.Close()
				close(done)
				t.Fatal(err)
			}
			if err := writer.Close(); err != nil {
				t.Fatal(err)
			}
			go func() {
				scanner := bufio.NewScanner(reader)
				scanner.Buffer(make([]byte, 4096), 1<<20)
				for scanner.Scan() {
					var record v1.AttachedRecord
					if err := json.Unmarshal(scanner.Bytes(), &record); err != nil {
						continue
					}
					records <- record
				}
				waitErr = cmd.Wait()
				close(records)
				close(done)
			}()
			var id, startupPassword string
			logs := map[string]bool{}
			ready := false
			deadline := time.After(25 * time.Second)
			for !ready || !logs["server"] || !logs["job"] {
				select {
				case record, ok := <-records:
					if !ok {
						t.Fatal("attached exited before readiness/logs", waitErr, stderr.String())
					}
					if record.Result != nil {
						if record.Result.Attachment != nil || record.Result.LeaseToken != "" {
							t.Fatal("private authority emitted")
						}
						id = record.Result.Instance.ID
					}
					if record.Type == "ready" {
						summary := record.Result.StartupDetails
						if ready || summary == nil || summary.Warning != nil || len(summary.Details) != 1 || summary.Attempt != record.Result.Instance.Execution.Attempt || summary.Details[0].Value == "" {
							t.Fatal("missing or repeated startup details")
						}
						startupPassword = summary.Details[0].Value
						ready = true
					}
					if record.Type != "ready" && record.Result != nil && record.Result.StartupDetails != nil {
						t.Fatal("summary escaped ready record")
					}
					if record.Log != nil {
						logs[record.Log.Component] = true
					}
				case <-deadline:
					t.Fatal("attached readiness/log timeout", stderr.String())
				}
			}
			select {
			case <-done:
				t.Fatal("ready attached client exited")
			default:
			}
			paths, err := filepath.Glob(filepath.Join(h.dir, "data", "*", "init"))
			if err != nil || len(paths) != 1 {
				t.Fatal("retained data missing", err)
			}
			before, err := os.ReadFile(paths[0])
			if err != nil || len(before) == 0 || string(before) != startupPassword {
				t.Fatal("paired credential not initialized", err)
			}
			if scenario.name == "external-stop" {
				if _, err := h.cli.StopExecution(context.Background(), id); err != nil {
					t.Fatal(err)
				}
			} else if scenario.signal != nil {
				if err := cmd.Process.Signal(scenario.signal); err != nil {
					t.Fatal(err)
				}
			} else {
				h.fixtureAction("root-crash")
			}
			select {
			case <-done:
			case <-time.After(25 * time.Second):
				t.Fatal("attached cleanup timed out")
			}
			exit, ok := waitErr.(*exec.ExitError)
			if scenario.exit == 0 && waitErr != nil || scenario.exit > 0 && (!ok || exit.ExitCode() != scenario.exit) || scenario.exit < 0 && (!ok || !exit.ProcessState.Sys().(syscall.WaitStatus).Signaled()) {
				t.Fatal("attached exit", waitErr, stderr.String())
			}
			terminal := ""
			for record := range records {
				if record.Type == "ready" || record.Result != nil && record.Result.StartupDetails != nil {
					t.Fatal("startup details repeated after readiness")
				}
				if record.Type == "failure" || record.Type == "stopped" {
					terminal = record.Type
				}
			}
			want := "stopped"
			if scenario.name == "failure" {
				want = "failure"
			}
			if scenario.name != "loss" && terminal != want {
				t.Fatal("missing terminal record", terminal, want, stderr.String())
			}
			if scenario.name == "loss" {
				h.state(id, v1.Stopped)
			}
			h.absent()
			after, err := os.ReadFile(paths[0])
			if err != nil || !bytes.Equal(before, after) {
				t.Fatal("retained data/credential changed", err)
			}
			h.state(peer, v1.RuntimeReady)
			if scenario.name == "scene" || scenario.name == "loss" {
				h.run("dev")
				h.state(id, v1.RuntimeReady) // each-start verify proves retained data matches the paired credential
				if _, err := h.cli.StopExecution(context.Background(), id); err != nil {
					t.Fatal(err)
				}
				h.absent()
			}
			historical, err := h.cli.Logs(context.Background(), v1.LogsRequest{APIVersion: v1.Version, InstanceID: id})
			if err != nil || len(historical.Records) == 0 {
				t.Fatal("historical logs missing", err)
			}
		})
	}
	t.Run("startup-readiness-failure", func(t *testing.T) {
		h := newNativeHarness(t, binary)
		server := h.manifest.Components["server"]
		server.Environment.Assign["DELAY_BIND"] = fixtureLiteral("1")
		server.Readiness.Timeout = "100ms"
		server.Fixtures = map[string]v1.Fixture{"password": {Value: v1.Value{Literal: ptr("failed-start-private-canary"), Secret: true}}}
		scene := h.manifest.Scenes["dev"]
		scene.StartupDetails = []v1.StartupDetailSelection{{Component: "server", Fixture: "password", Label: "Password"}}
		h.manifest.Scenes["dev"] = scene
		h.manifest.Components["server"] = server
		h.write()
		config := filepath.Join(h.project, "machine.json")
		if err := os.WriteFile(config, []byte(`{"version":"backlot/v1"}`), 0600); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command(binary, "run", "--config", config, "--attached", "--json", "--state-dir", h.dir, "--stop-grace", "50ms", "dev")
		cmd.Dir = h.project
		out, err := cmd.Output()
		if exit, ok := err.(*exec.ExitError); !ok || exit.ExitCode() != 1 {
			t.Fatal("startup failure exit", err)
		}
		if bytes.Contains(out, []byte("failed-start-private-canary")) {
			t.Fatal("failed readiness disclosed secret")
		}
		var failed bool
		for _, line := range bytes.Split(bytes.TrimSpace(out), []byte("\n")) {
			var record v1.AttachedRecord
			if err := json.Unmarshal(line, &record); err != nil {
				t.Fatal(err)
			}
			if record.Type == "ready" || record.Result != nil && record.Result.StartupDetails != nil {
				t.Fatal("alive process was reported ready")
			}
			if record.Type == "failure" {
				failed = true
			}
		}
		if !failed {
			t.Fatal("startup failure record missing")
		}
		h.absent()
	})

}
