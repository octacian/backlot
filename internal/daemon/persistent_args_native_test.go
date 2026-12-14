//go:build darwin || linux

package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	v1 "github.com/octacian/backlot/api/v1"
)

func TestPersistentArgsNativeCLI(t *testing.T) {
	binary := buildFixtureBinary(t, t.TempDir(), "../../cmd/backlot")
	t.Setenv("BACKLOT_PROJECT_CONFIG_DIR", filepath.Join(shortTemp(t), "registry"))
	h := newNativeHarness(t, binary)
	config := filepath.Join(h.project, "machine.json")
	if err := os.WriteFile(config, []byte(`{"version":"backlot/v1"}`), 0600); err != nil {
		t.Fatal(err)
	}
	delete(h.manifest.Scenes, "test")
	h.manifest.Tools["sh"] = "sh"
	h.manifest.Components["capture"] = v1.Component{Kind: v1.Job, Runtime: v1.Native, Policy: v1.EachStart, Command: &v1.Command{Tool: "sh", Args: v1.StringArguments("-c", `: > argv.bin; for arg do printf '%s\000' "$arg" >> argv.bin; done`, "capture", "declared")}}
	server := h.manifest.Components["server"]
	server.DependsOn = []v1.Dependency{{Component: "capture", Condition: v1.Completed}}
	h.manifest.Components["server"] = server
	scene := h.manifest.Scenes["dev"]
	scene.Components = []string{"capture", "server"}
	scene.ArgsComponent = "capture"
	scene.Tasks = []string{"capture"}
	h.manifest.Scenes["dev"] = scene
	h.write()
	execute := func(action []string, target string, tail []string, want int) []byte {
		t.Helper()
		args := append([]string{}, action...)
		args = append(args, "--config", config, "--state-dir", h.dir, "--stop-grace", "50ms", "--json")
		if action[0] == "run" || action[0] == "scene" {
			args = append(args, "--project", h.project)
		}
		args = append(args, target)
		if len(tail) > 0 {
			args = append(args, "--")
			args = append(args, tail...)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		command := exec.CommandContext(ctx, binary, args...)
		var diagnostic bytes.Buffer
		command.Stderr = &diagnostic
		out, err := command.Output()
		exit := 0
		if err != nil {
			if e, ok := err.(*exec.ExitError); ok {
				exit = e.ExitCode()
			} else {
				t.Fatal(err)
			}
		}
		if exit != want {
			t.Fatalf("%v exit %d want %d: %s %s", action, exit, want, out, &diagnostic)
		}
		return out
	}
	checkWitness := func(tail []string) {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(h.project, "argv.bin"))
		want := []byte("declared\x00")
		for _, arg := range tail {
			want = append(want, []byte(arg)...)
			want = append(want, 0)
		}
		if err != nil || !bytes.Equal(data, want) {
			t.Fatalf("executed argv %q want %q: %v", data, want, err)
		}
	}
	tail := []string{"a b", "", "--json", "$(literal)"}
	out := execute([]string{"scene", "start", "--detached"}, "dev", tail, 0)
	var started v1.SceneResponse
	if err := json.Unmarshal(out, &started); err != nil || started.Result == nil {
		t.Fatal(string(out), err)
	}
	checkWitness(tail)
	out = execute([]string{"run"}, "dev", tail, 1)
	var failure v1.ErrorResponse
	if err := json.Unmarshal(out, &failure); err != nil || failure.Error.Code != "conflict" {
		t.Fatal(string(out), err)
	}
	current, err := h.cli.Inspect(context.Background(), started.Result.Instance.ID)
	if err != nil || current.Instance.Execution.Attempt != started.Result.Instance.Execution.Attempt || current.Instance.Status != v1.RuntimeReady {
		t.Fatal("rejected arguments changed active attempt", err)
	}
	checkWitness(tail)
	t.Log("real CLI/daemon/native flow preserved spaces, empty argv, flags and shell syntax; active arguments refused without replacing the ready attempt")
	id := started.Result.Instance.ID
	taskTail := []string{"task-only", ""}
	task, err := h.cli.RunTask(context.Background(), v1.TaskRunRequest{APIVersion: v1.Version, Target: v1.SceneTarget{InstanceID: id}, Task: "capture", Args: taskTail, Options: v1.ExecutionOptions{JobTimeout: "30s", StopGrace: "50ms"}})
	if err != nil {
		t.Fatal("scene arguments changed explicit task defaults", err)
	}
	h.tokens = map[string]string{task.Instance.ID: task.LeaseToken}
	h.state(task.Instance.ID, v1.Succeeded)
	checkWitness(taskTail)

	for _, step := range []struct {
		action []string
		target string
		tail   []string
	}{
		{[]string{"scene", "restart"}, "dev", []string{"restart"}},
		{[]string{"restart"}, id, nil},
		{[]string{"scene", "reset"}, "dev", []string{"reset", ""}},
		{[]string{"reset"}, id, nil},
	} {
		previous := h.state(id, v1.RuntimeReady).Instance.Execution.Attempt
		execute(step.action, step.target, step.tail, 0)
		next := h.state(id, v1.RuntimeReady).Instance.Execution.Attempt
		if next == previous {
			t.Fatal("explicit replacement reused the old attempt", step.action)
		}
		checkWitness(step.tail)
	}
	if _, err := h.cli.StopExecution(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	execute([]string{"run"}, "dev", tail, 0)
	checkWitness(tail)
	if _, err := h.cli.StopExecution(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	// Omission starts a new attempt with manifest defaults, even after a tailed run.
	execute([]string{"scene", "start", "--detached"}, "dev", nil, 0)
	checkWitness(nil)
	if _, err := h.cli.StopExecution(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	for _, action := range [][]string{{"scene", "start"}, {"run"}} {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		args := append([]string{}, action...)
		args = append(args, "--attached", "--config", config, "--project", h.project, "--state-dir", h.dir, "--stop-grace", "50ms", "--json", "dev", "--")
		args = append(args, tail...)
		command := exec.CommandContext(ctx, binary, args...)
		reader, writer, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = reader.Close() }()
		var diagnostic bytes.Buffer
		command.Stdout, command.Stderr = writer, &diagnostic
		if err := command.Start(); err != nil {
			_ = writer.Close()
			t.Fatal(err)
		}
		done := waitFixtureChild(command)
		owner := &fixtureOwnerJoin{done: done}
		t.Cleanup(func() {
			if err := owner.join(15*time.Second, 15*time.Second, command.Process.Kill); err != nil {
				t.Error(err)
			}
		})
		if err := writer.Close(); err != nil {
			t.Fatal(err)
		}
		decoder := json.NewDecoder(reader)
		for {
			var record v1.AttachedRecord
			if err := decoder.Decode(&record); err != nil {
				t.Fatal("attached start did not reach readiness", action, err)
			}
			if record.Type == "ready" {
				if record.Result == nil || record.Result.Instance.ID != id {
					t.Fatal("attached result lost selected instance")
				}
				break
			}
		}
		checkWitness(tail)
		if _, err := h.cli.StopExecution(context.Background(), id); err != nil {
			t.Fatal(err)
		}
		for {
			var record v1.AttachedRecord
			if err := decoder.Decode(&record); err == io.EOF {
				break
			} else if err != nil {
				t.Fatal("invalid attached completion", err)
			}
		}
		if err := owner.join(15*time.Second, 15*time.Second, command.Process.Kill); err != nil {
			t.Fatal("attached observer did not join", action, err, &diagnostic)
		}
		if owner.waitErr != nil {
			t.Fatal("attached observer failed", action, owner.waitErr, &diagnostic)
		}
	}
	t.Log("named and exact-ID restart/reset, omitted tails, explicit tasks and both attached CLI entry points verified")
}
