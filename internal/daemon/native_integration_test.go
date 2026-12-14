//go:build darwin || linux

package daemon

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	v1 "github.com/octacian/backlot/api/v1"
	"github.com/octacian/backlot/internal/client"
	"github.com/octacian/backlot/internal/native"
)

// TestNativeFixtureProcess is an owned generic subprocess fixture, not a mock runtime.
func TestNativeFixtureProcess(t *testing.T) {
	if os.Getenv("BACKLOT_NATIVE_FIXTURE") != "1" {
		return
	}
	mode := ""
	for i, arg := range os.Args {
		if arg == "--" && i+1 < len(os.Args) {
			mode = os.Args[i+1]
			break
		}
	}
	if mode == "mcp-stdio" {
		runMCPStdioFixture(t)
		return
	}
	if path := os.Getenv("JOBPIDFILE"); path != "" {
		if err := os.WriteFile(path, []byte(fmt.Sprintf("%d %d", os.Getpid(), syscall.Getpgrp())), 0600); err != nil {
			os.Exit(25)
		}
	}
	if value := os.Getenv("BACKEND_PORT"); value != "" {
		fmt.Println("BACKEND_PORT=" + value)
	}
	fmt.Println("fixture", mode, "stdout")
	fmt.Fprintln(os.Stderr, "fixture stderr")
	switch mode {
	case "mcp":
		runMCPFixture(t)
		return
	case "child":
		signal.Ignore(syscall.SIGTERM)
		ready := os.NewFile(3, "child-ready")
		if _, err := ready.Write([]byte{1}); err != nil {
			t.Fatal(err)
		}
		_ = ready.Close()
		for {
			time.Sleep(time.Hour)
		}
	case "task-auth":
		marker := slices.Index(os.Args, "--")
		cwd, err := os.Getwd()
		if err != nil || cwd != os.Getenv("EXPECTED_CWD") || marker < 0 || len(os.Args) < marker+3 || os.Args[marker+2] != os.Getenv("PARENT") {
			os.Exit(31)
		}
		request, err := http.NewRequest(http.MethodGet, os.Getenv("URL"), nil)
		if err != nil {
			os.Exit(32)
		}
		request.Header.Set("Authorization", os.Getenv("TOKEN"))
		response, err := http.DefaultClient.Do(request)
		if err != nil {
			os.Exit(33)
		}
		_ = response.Body.Close()
		if response.StatusCode != http.StatusOK {
			os.Exit(34)
		}
		fmt.Println("authenticated task boundary", os.Args[marker+3:])
		if slices.Contains(os.Args[marker+3:], "fail") {
			os.Exit(23)
		}
		os.Exit(0)
	case "prep":
		os.Exit(0)
	case "fail":
		os.Exit(23)
	case "job-fail":
		os.Exit(17)
	case "never":
		for {
			time.Sleep(time.Hour)
		}
	case "job", "probe":
		connection, err := net.DialTimeout("tcp", "127.0.0.1:"+os.Getenv("PORT"), time.Second)
		if err != nil {
			os.Exit(19)
		}
		_ = connection.Close()
		os.Exit(0)
	}
	child := exec.Command(os.Args[0], "-test.run=TestNativeFixtureProcess", "--", "child")
	// Starting the process does not mean it has installed its TERM disposition.
	// Wait for that witness before publishing PIDs or serving readiness probes.
	ready, notify, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	child.ExtraFiles = []*os.File{notify}
	child.Env = os.Environ()
	child.Stdout = os.Stdout
	child.Stderr = os.Stderr
	if err := child.Start(); err != nil {
		os.Exit(20)
	}
	_ = notify.Close()
	if err := ready.SetReadDeadline(time.Now().Add(10 * time.Second)); err != nil {
		t.Fatal(err)
	}
	var witness [1]byte
	if _, err := io.ReadFull(ready, witness[:]); err != nil {
		t.Fatal(err)
	}
	_ = ready.Close()
	if err := os.WriteFile(os.Getenv("PIDFILE"), []byte(fmt.Sprintf("%d %d %d", os.Getpid(), child.Process.Pid, syscall.Getpgrp())), 0600); err != nil {
		os.Exit(21)
	}
	if mode == "parent-exit" {
		os.Exit(0)
	}
	if os.Getenv("DELAY_BIND") == "1" {
		time.Sleep(300 * time.Millisecond)
	}
	// Private fixture authority survives a deliberate guardian crash. Cleanup asks
	// this live member to kill its own group; the test never signals an observed PGID.
	if control := os.Getenv("FIXTURE_CONTROL"); control != "" {
		_ = os.Remove(control)
		socket, err := net.Listen("unix", control)
		if err != nil {
			os.Exit(24)
		}
		go func() {
			for {
				conn, err := socket.Accept()
				if err != nil {
					return
				}
				var request fixtureControl
				_ = json.NewDecoder(conn).Decode(&request)
				if request.Token == os.Getenv("FIXTURE_TOKEN") {
					switch request.Action {
					case "kill":
						_ = syscall.Kill(-syscall.Getpgrp(), syscall.SIGKILL)
					case "root-crash":
						if err := json.NewEncoder(conn).Encode(syscall.Getpgrp()); err != nil {
							_ = conn.Close()
							continue
						}
						_ = conn.Close()
						_ = syscall.Kill(os.Getpid(), syscall.SIGKILL)
						continue
					case "child-crash":
						if err := child.Process.Kill(); err != nil {
							_ = json.NewEncoder(conn).Encode(-1)
							_ = conn.Close()
							continue
						}
						if _, ok := child.Wait().(*exec.ExitError); !ok {
							_ = json.NewEncoder(conn).Encode(-1)
							_ = conn.Close()
							continue
						}
					}
					_ = json.NewEncoder(conn).Encode(syscall.Getpgrp())
				}
				_ = conn.Close()
			}
		}()
	}
	// The test owns the listener and releases binding by closing the accepted
	// connection. Startup output and the PID witness precede this handshake;
	// cancellation still terminates this blocked root through its guardian.
	if path := os.Getenv("FIXTURE_BIND_GATE"); path != "" {
		connection, err := net.DialTimeout("unix", path, time.Second)
		if err != nil {
			os.Exit(26)
		}
		var release [1]byte
		_, err = connection.Read(release[:])
		_ = connection.Close()
		if err != io.EOF {
			os.Exit(27)
		}
	}
	host := os.Getenv("BIND_HOST")
	if host == "" {
		host = "127.0.0.1"
	}
	listener, err := net.Listen("tcp", net.JoinHostPort(host, os.Getenv("PORT")))
	if err != nil {
		fmt.Fprintln(os.Stderr, "fixture TCP listener:", err)
		os.Exit(22)
	}
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		if token := os.Getenv("TOKEN"); token != "" && request.Header.Get("Authorization") != token {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		if path := os.Getenv("FIXTURE_NAVIGATION_GATE"); path != "" && request.Method == "GET" && (request.URL.Path == "/slow" || request.URL.Path == "/redirect") {
			conn, err := net.DialTimeout("unix", path, time.Second)
			if err != nil {
				w.WriteHeader(500)
				return
			}
			defer func() { _ = conn.Close() }()
			_, _ = io.WriteString(conn, request.URL.RequestURI()+"\n")
			var release [1]byte
			if _, err := conn.Read(release[:]); err != io.EOF {
				w.WriteHeader(500)
				return
			}
		}
		if os.Getenv("FIXTURE_NAVIGATION_GATE") != "" && request.URL.Path == "/redirect" {
			http.Redirect(w, request, "/landed", http.StatusFound)
			return
		}
		if os.Getenv("HTTP_STATUS") == "503" {
			w.WriteHeader(http.StatusServiceUnavailable)
		}
		_, _ = io.WriteString(w, "ok")
	}), ReadHeaderTimeout: time.Second}
	_ = server.Serve(listener)
	os.Exit(0)
}

type fixtureControl struct{ Token, Action string }

type nativeHarness struct {
	t                          *testing.T
	binary, dir, project, pids string
	lease                      string
	stopGrace                  time.Duration
	cli                        *client.Client
	process                    *exec.Cmd
	waited                     bool
	ownerDone                  chan error
	shutdownFailureProof       func() error
	shutdownFailureCode        string
	cleanupUnverified          bool
	preserveFailureEvidence    bool // Keep diagnostic files after verified cleanup.
	control, controlToken      string
	extraPIDFiles              []string
	faultMode                  bool
	manifest                   v1.Manifest
	tokens                     map[string]string
	daemonLog                  bytes.Buffer
	daemonResult               bytes.Buffer
}

func (h *nativeHarness) start() {
	h.t.Helper()
	if h.process != nil && !h.waited {
		h.cleanupUnverified = true
		h.t.Fatal("previous daemon owner not joined; preserve handle and state", h.dir)
	}
	h.process = exec.Command(h.binary, "daemon", "serve", "--state-dir", h.dir, "--lease-duration", h.lease, "--json")
	h.process.Env = append(os.Environ(), "BACKLOT_NATIVE_TEST_FAULTS=0")
	if h.faultMode {
		h.process.Env = append(h.process.Env, "BACKLOT_NATIVE_TEST_FAULTS=1")
	}
	h.daemonResult.Reset()
	h.process.Stdout = &h.daemonResult
	if strings.Contains(h.daemonLog.String(), "DATA RACE") {
		h.t.Fatal("race-instrumented daemon reported a data race", h.daemonLog.String())
	}
	h.logNativeDiagnostics()
	h.daemonLog.Reset()
	h.process.Stderr = &h.daemonLog
	if err := h.process.Start(); err != nil {
		h.t.Fatal(err)
	}
	h.waited = false
	h.ownerDone = nil
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := h.cli.Status(context.Background()); err == nil {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	h.t.Fatal("daemon did not start")
}
func (h *nativeHarness) write() {
	h.t.Helper()
	data, err := json.Marshal(h.manifest)
	if err != nil {
		h.t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(h.project, "backlot.json"), data, 0600); err != nil {
		h.t.Fatal(err)
	}
}
func (h *nativeHarness) request(scene string) v1.RunRequest {
	grace := h.stopGrace
	if grace == 0 {
		grace = 50 * time.Millisecond
	}
	return v1.RunRequest{APIVersion: v1.Version, Plan: v1.PlanRequest{ProjectPath: h.project, Scene: scene}, Options: v1.ExecutionOptions{StartupTimeout: "30s", JobTimeout: "30s", StopGrace: grace.String()}}
}
func (h *nativeHarness) run(scene string) v1.InstanceResponse {
	h.t.Helper()
	response, err := h.cli.Run(context.Background(), h.request(scene))
	if err != nil {
		h.t.Fatal(err)
	}
	if response.LeaseToken != "" {
		if h.tokens == nil {
			h.tokens = map[string]string{}
		}
		h.tokens[response.Instance.ID] = response.LeaseToken
	}
	return response
}
func (h *nativeHarness) state(id string, want ...v1.InstanceStatus) v1.InstanceResponse {
	h.t.Helper()
	last, err := h.cli.Inspect(context.Background(), id)
	if err != nil {
		h.t.Fatal(err)
	}
	budget := 30 * time.Second
	for _, status := range want {
		if status == v1.Starting || status == v1.RuntimeReady {
			continue
		}
		options := h.request(last.Instance.Plan.Scene).Options
		startup, _ := time.ParseDuration(options.StartupTimeout)
		job, _ := time.ParseDuration(options.JobTimeout)
		grace, _ := time.ParseDuration(options.StopGrace)
		// Jobs clean up sequentially, each within one owner join, before the
		// final service cleanup's owner join.
		cleanup := OwnerJoin(grace)
		budget = startup + cleanup
		for _, component := range last.Instance.Plan.Components {
			if component.Kind == v1.Job {
				budget += job + cleanup
			}
		}
		break
	}
	deadline := time.Now().Add(budget)
	for time.Now().Before(deadline) {
		last, err = h.cli.Inspect(context.Background(), id)
		if err != nil {
			h.t.Fatal(err)
		}
		for _, status := range want {
			if last.Instance.Status == status {
				return last
			}
		}
		switch last.Instance.Status {
		case v1.Succeeded, v1.Failed, v1.Cancelled, v1.Stopped, v1.Interrupted:
			h.t.Fatalf("wanted %v, unexpected terminal status %s execution=%+v", want, last.Instance.Status, last.Instance.Execution)
		}
		if token := h.tokens[id]; token != "" && (last.Instance.Status == v1.Starting || last.Instance.Status == v1.RuntimeReady) {
			if _, err := h.cli.Renew(context.Background(), id, token); err != nil {
				current, inspectErr := h.cli.Inspect(context.Background(), id)
				if inspectErr != nil || (current.Instance.Status == v1.Starting || current.Instance.Status == v1.RuntimeReady) {
					h.t.Fatal(err)
				}
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	h.t.Fatalf("wanted %v within %s, got %s execution=%+v", want, budget, last.Instance.Status, last.Instance.Execution)
	return last
}
func (h *nativeHarness) absent() {
	h.t.Helper()
	for _, path := range append([]string{h.pids}, h.extraPIDFiles...) {
		data, err := os.ReadFile(path)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			h.cleanupUnverified = true
			h.t.Error(err)
			continue
		}
		fields := strings.Fields(string(data))
		for _, text := range fields {
			pid, err := strconv.Atoi(text)
			if err != nil {
				h.cleanupUnverified = true
				h.t.Error(err)
				continue
			}
			deadline := time.Now().Add(20 * time.Second)
			for syscall.Kill(pid, 0) != syscall.ESRCH && time.Now().Before(deadline) {
				time.Sleep(20 * time.Millisecond)
			}
			if syscall.Kill(pid, 0) != syscall.ESRCH {
				h.cleanupUnverified = true
				h.t.Errorf("fixture PID %d survives acknowledged cleanup; preserving %s", pid, h.dir)
			}
		}
		if len(fields) > 0 {
			pgid, err := strconv.Atoi(fields[len(fields)-1])
			if err != nil || pgid <= 1 {
				h.cleanupUnverified = true
				h.t.Error("invalid fixture group witness", path)
				continue
			}
			if syscall.Kill(-pgid, 0) != syscall.ESRCH {
				h.cleanupUnverified = true
				h.t.Error("fixture group absence unverified", pgid, "preserving", h.dir)
			}
		}
	}
}

// harnessShutdownBudget outlasts daemon shutdown joining owners at the largest
// grace these fixtures request (16s), whatever the harness default.
var harnessShutdownBudget = OwnerJoin(16*time.Second) + 10*time.Second

// logNativeDiagnostics reports native diagnostic lines from a joined daemon's
// stderr; the rest of the private log can carry fixture state. These causes can
// name fixture PIDs and temporary paths (never capability tokens) in test output.
func (h *nativeHarness) logNativeDiagnostics() {
	h.t.Helper()
	for _, line := range strings.Split(h.daemonLog.String(), "\n") {
		if strings.HasPrefix(line, "native diagnostic: ") {
			h.t.Log(line)
		}
	}
}

// A shutdown error is never an absence witness. Intentional fault tests may
// supply a separate authenticated cleanup proof for their exact original owners.
func (h *nativeHarness) close() {
	h.t.Helper()
	if !h.waited && h.process != nil && h.process.Process != nil {
		if h.ownerDone == nil {
			h.ownerDone = waitFixtureChild(h.process)
		}
		result := finishNativeHarnessOwner(func(ctx context.Context) error { _, err := h.cli.Stop(ctx); return err }, h.ownerDone, h.process.Process.Kill, harnessShutdownBudget, harnessShutdownBudget, 2*time.Second)
		h.waited = result.joined
		if result.stopErr != nil || result.ownerErr != nil || !result.joined || h.shutdownFailureProof != nil {
			var detail *v1.PlanError
			expected := errors.As(result.stopErr, &detail) && detail.Code == h.shutdownFailureCode && result.joined && !result.killed
			if exit, ok := result.ownerErr.(*exec.ExitError); !ok || exit.ExitCode() != 1 {
				expected = false
			}
			if expected && h.shutdownFailureProof != nil {
				if err := h.shutdownFailureProof(); err != nil {
					h.cleanupUnverified = true
					h.t.Error("independent fixture cleanup proof failed", err)
				} else {
					h.t.Log("expected injected shutdown failure; exact fixture cleanup independently proved", result.stopErr, result.ownerErr)
				}
			} else {
				h.cleanupUnverified = true
				h.t.Error("unverified daemon shutdown; preserving", h.dir, result.stopErr, result.ownerErr)
				if result.joined {
					// Only joined output is stable; messages and context may contain private fixture state.
					code := "unavailable; inspect preserved private state"
					var response v1.ErrorResponse
					if err := json.NewDecoder(io.LimitReader(bytes.NewReader(h.daemonResult.Bytes()), 4096)).Decode(&response); err == nil && response.APIVersion == v1.Version {
						switch response.Error.Code {
						case "daemon_failed", "evidence_retention_failed", "cleanup_failed":
							code = response.Error.Code
						}
					}
					h.t.Log("daemon fatal code:", code)
				}
			}
		}
		if result.joined {
			h.shutdownFailureProof = nil
			h.shutdownFailureCode = ""
		}
	}
	if h.waited && strings.Contains(h.daemonLog.String(), "DATA RACE") {
		h.cleanupUnverified = true
		h.t.Error("race-instrumented daemon reported a data race", h.daemonLog.String())
	}
	if h.waited {
		h.logNativeDiagnostics()
	}
	if h.cli != nil {
		h.cli.Close()
	}
	h.absent()
}

// This exception is selected only by intentional authority-corruption fixtures,
// after their policy assertions. Every retained original authority must prove
// authenticated cleanup again; absence of a PID file cannot satisfy it.
func (h *nativeHarness) expectShutdownFailureAfterCleanup(code string, identities []native.Identity) {
	if len(identities) == 0 {
		h.t.Fatal("independent cleanup requires retained exact authorities")
	}
	h.shutdownFailureCode = code
	h.shutdownFailureProof = func() error {
		var failure error
		for _, id := range identities {
			failure = errors.Join(failure, native.Stop(id, 0))
		}
		return failure
	}
}
func newNativeHarness(t *testing.T, binary string, lease ...string) *nativeHarness {
	t.Helper()
	budget := "2s"
	if len(lease) > 0 {
		budget = lease[0]
	}
	return newNativeHarnessConfigured(t, binary, budget, false)
}
func newNativeFaultHarness(t *testing.T, binary string) *nativeHarness {
	t.Helper()
	return newNativeHarnessConfigured(t, binary, "2s", true)
}
func newNativeHarnessConfigured(t *testing.T, binary, budget string, faults bool) *nativeHarness {
	t.Helper()
	root, err := os.MkdirTemp("/tmp", "bl-native-")
	if err != nil {
		t.Fatal(err)
	}
	h := &nativeHarness{t: t, binary: binary, lease: budget, faultMode: faults, dir: filepath.Join(root, "state"), project: filepath.Join(root, "project"), pids: filepath.Join(root, "pids")}
	h.registerStateCleanup(root, false)
	if err := os.Mkdir(h.project, 0700); err != nil {
		t.Fatal(err)
	}
	h.control = filepath.Join(root, "fixture.sock")
	h.controlToken = fmt.Sprintf("%x", mustFixtureToken(t))
	literal := func(s string) v1.Value { return v1.Value{Literal: &s} }
	port := v1.Value{Ref: &v1.Reference{Kind: "resource", Name: "port", Field: "port"}}
	command := func(mode string) *v1.Command {
		return &v1.Command{Tool: "fixture", Args: v1.StringArguments("-test.run=TestNativeFixtureProcess", "--", mode)}
	}
	fixtureToken := literal(h.controlToken)
	fixtureToken.Secret = true
	// Scrubbed workload environments do not inherit TestMain's GORACE.
	env := v1.Environment{Assign: map[string]v1.Value{"BACKLOT_NATIVE_FIXTURE": literal("1"), "PORT": port, "PIDFILE": literal(h.pids), "FIXTURE_CONTROL": literal(h.control), "FIXTURE_TOKEN": fixtureToken, "GORACE": literal("atexit_sleep_ms=0")}}
	server := v1.Component{Kind: v1.Service, Runtime: v1.Native, Command: command("server"), Resources: []string{"port"}, Ports: map[string]v1.ServicePort{"http": {Resource: "port"}}, Environment: env, Readiness: &v1.Probe{Kind: "tcp", Target: &port, Timeout: "30s"}}
	job := v1.Component{Kind: v1.Job, Runtime: v1.Native, Policy: v1.EachStart, Command: command("job"), Resources: []string{"port"}, Environment: env, DependsOn: []v1.Dependency{{Component: "server", Condition: v1.Ready}}}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	h.manifest = v1.Manifest{Version: v1.ManifestVersion, Project: "native-fixture", Tools: map[string]string{"fixture": self}, Resources: map[string]v1.Resource{"port": {Kind: "port"}}, Components: map[string]v1.Component{"server": server, "job": job}, Scenes: map[string]v1.Scene{"dev": {Lifetime: v1.Persistent, Components: []string{"server"}, Resources: []string{"port"}}, "test": {Lifetime: v1.Disposable, Components: []string{"server", "job"}, Resources: []string{"port"}, TerminalJob: "job"}}}
	h.write()
	h.cli = client.New(SocketPath(h.dir))
	// Retain cleanup before startup can fail after creating the daemon child.
	t.Cleanup(h.close)
	h.start()
	return h
}

func TestNativeRuntime(t *testing.T) {
	binary := buildFixtureBinary(t, t.TempDir(), "../../cmd/backlot")
	t.Run("kept-authority-retirement-retry", func(t *testing.T) { testKeptAuthorityRetirementRetry(t, binary) })
	t.Run("authority-receipt-recovery", func(t *testing.T) { testAuthorityReceiptRecovery(t, binary) })
	t.Run("uncertainty-cleanup-after-fatal", func(t *testing.T) {
		record := filepath.Join(t.TempDir(), "record")
		self, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		command := exec.Command(self, "-test.run=^TestNativeUncertaintyCleanupFailurePath$", "-test.v")
		command.Env = append(os.Environ(), "BACKLOT_FAILURE_BINARY="+binary, "BACKLOT_FAILURE_RECORD="+record)
		output, err := command.CombinedOutput()
		if err == nil || !strings.Contains(string(output), "intentional assertion after guardian fault") {
			t.Fatalf("expected intentional subprocess failure: %v %s", err, output)
		}
		if strings.Contains(string(output), "DATA RACE") || strings.Contains(string(output), "unverified") || strings.Contains(string(output), "survives acknowledged") {
			t.Fatalf("fixture cleanup failed: %s", output)
		}
		data, err := os.ReadFile(record)
		if err != nil {
			t.Fatal(err)
		}
		lines := strings.SplitN(string(data), "\n", 2)
		if _, err := os.Stat(lines[0]); !os.IsNotExist(err) {
			t.Fatal("verified fixture state not removed", err, string(output))
		}
		numbers := strings.Fields(lines[1])
		pgid, _ := strconv.Atoi(numbers[0])
		if syscall.Kill(-pgid, 0) != syscall.ESRCH {
			t.Fatal("failure path left group", pgid)
		}
		for _, text := range numbers[1:] {
			pid, _ := strconv.Atoi(text)
			if syscall.Kill(pid, 0) != syscall.ESRCH {
				t.Fatal("failure path left process", pid)
			}
		}
	})
	for _, action := range []string{"stop", "restart", "shutdown"} {
		t.Run("accepted-16s-grace-"+action, func(t *testing.T) {
			// Each harness owns its daemon and workload. Overlap the full
			// grace periods while retaining independent shutdown witnesses.
			t.Parallel()
			h := newNativeHarness(t, binary)
			request := h.request("dev")
			request.Options.StopGrace = "16s"
			r, err := h.cli.Run(context.Background(), request)
			if err != nil {
				t.Fatal(err)
			}
			h.state(r.Instance.ID, v1.RuntimeReady)
			oldPIDs, err := os.ReadFile(h.pids)
			if err != nil {
				t.Fatal(err)
			}
			started := time.Now()
			switch action {
			case "stop":
				_, err = h.cli.StopExecution(context.Background(), r.Instance.ID)
			case "restart":
				request.InstanceID = r.Instance.ID
				request.Options.StopGrace = "0s"
				_, err = h.cli.Restart(context.Background(), request)
			case "shutdown":
				_, err = h.cli.Stop(context.Background())
				if err == nil {
					err = h.process.Wait()
					h.waited = true
				}
			}
			elapsed := time.Since(started)
			if err != nil {
				t.Fatal(action, elapsed, err)
			}
			if elapsed < 16*time.Second || elapsed > OwnerJoin(16*time.Second) {
				t.Fatal("accepted grace not honored", elapsed)
			}
			for _, text := range strings.Fields(string(oldPIDs)) {
				pid, _ := strconv.Atoi(text)
				if syscall.Kill(pid, 0) != syscall.ESRCH {
					t.Fatal("old owned process remains", pid)
				}
			}
			if action == "restart" {
				h.state(r.Instance.ID, v1.RuntimeReady)
			}
		})
	}
	for _, kind := range []string{"tcp", "http"} {
		t.Run("dual-stack-wildcard-"+kind, func(t *testing.T) {
			h := newNativeHarness(t, binary)
			t.Cleanup(func() {
				// Keep listener stderr after normal owner cleanup for socket-failure diagnosis.
				if t.Failed() {
					h.preserveFailureEvidence = true
				}
			})
			c := h.manifest.Components["server"]
			c.Environment.Assign["BIND_HOST"] = v1.Value{Literal: ptr("::")}
			if kind == "http" {
				listener, err := net.Listen("tcp4", "127.0.0.1:0")
				if err != nil {
					t.Fatal(err)
				}
				port := strconv.Itoa(listener.Addr().(*net.TCPAddr).Port)
				if err := listener.Close(); err != nil {
					t.Fatal(err)
				}
				c.Environment.Assign["PORT"] = v1.Value{Literal: ptr(port)}
				c.Readiness = &v1.Probe{Kind: "http", Target: &v1.Value{Literal: ptr("http://127.0.0.1:" + port + "/")}, Timeout: "2s"}
			}
			h.manifest.Components["server"] = c
			h.write()
			r := h.run("dev")
			h.state(r.Instance.ID, v1.RuntimeReady)
			if _, err := h.cli.StopExecution(context.Background(), r.Instance.ID); err != nil {
				t.Fatal(err)
			}
			h.absent()
		})
	}
	for _, kind := range []string{"service", "job"} {
		for _, reference := range []string{"resource", "service", "composed-service"} {
			t.Run("consumed-port-conflict-"+kind+"-"+reference, func(t *testing.T) { testConsumedPortConflict(t, binary, kind, reference) })
		}
	}
	for _, action := range []string{"expiry", "shutdown"} {
		t.Run("independent-expiry-"+action, func(t *testing.T) { testIndependentNativeExpiry(t, binary, action) })
	}
	t.Run("self-fault-rejects-disabled-and-mismatched-authority", func(t *testing.T) {
		disabled := newNativeHarness(t, binary)
		c := disabled.manifest.Components["server"]
		c.Environment.Assign["BACKLOT_NATIVE_TEST_FAULTS"] = v1.Value{Literal: ptr("1")}
		disabled.manifest.Components["server"] = c
		disabled.write()
		a := disabled.run("dev")
		disabled.state(a.Instance.ID, v1.RuntimeReady)
		enabled := newNativeFaultHarness(t, binary)
		b := enabled.run("dev")
		enabled.state(b.Instance.ID, v1.RuntimeReady)
		disabled.retainFixtureCleanup()
		enabled.retainFixtureCleanup()
		first := disabled.guardianCapability(a.Instance.ID)
		second := enabled.guardianCapability(b.Instance.ID)
		if err := native.CrashForTest(first); err == nil {
			t.Fatal("workload activation enabled default-disabled guardian fault")
		}
		attempts := []native.Identity{second, second, second, first}
		attempts[0].Token = first.Token
		attempts[1].Birth = "stale"
		attempts[2].PID = first.PID
		attempts[3].Control = second.Control
		for _, identity := range attempts {
			if err := native.CrashForTest(identity); err == nil {
				t.Fatal("mismatched fault authority accepted")
			}
		}
		for _, pair := range []struct {
			h  *nativeHarness
			id string
		}{{disabled, a.Instance.ID}, {enabled, b.Instance.ID}} {
			pair.h.state(pair.id, v1.RuntimeReady)
			pair.h.fixtureAction("inspect")
			if _, err := pair.h.cli.StopExecution(context.Background(), pair.id); err != nil {
				t.Fatal(err)
			}
			pair.h.absent()
		}
	})
	t.Run("persistent-concurrent-logs-stop-restart", func(t *testing.T) {
		h := newNativeHarness(t, binary)
		var wg sync.WaitGroup
		ids := make(chan string, 6)
		for range 6 {
			wg.Go(func() {
				r, err := h.cli.Run(context.Background(), h.request("dev"))
				if err != nil {
					t.Error(err)
					return
				}
				ids <- r.Instance.ID
			})
		}
		wg.Wait()
		close(ids)
		id := ""
		for next := range ids {
			if id != "" && next != id {
				t.Fatal("persistent duplicate")
			}
			id = next
		}
		h.state(id, v1.RuntimeReady)
		logs, err := h.cli.Logs(context.Background(), v1.LogsRequest{APIVersion: v1.Version, InstanceID: id})
		if err != nil || len(logs.Records) < 2 {
			t.Fatalf("logs %+v %v", logs, err)
		}
		if _, err := h.cli.StopExecution(context.Background(), id); err != nil {
			t.Fatal(err)
		}
		h.absent()
		historical, err := h.cli.Logs(context.Background(), v1.LogsRequest{APIVersion: v1.Version, InstanceID: id})
		if err != nil || len(historical.Records) < len(logs.Records) {
			t.Fatal("historical logs lost", err)
		}
		c := h.manifest.Components["server"]
		c.Environment.Assign["EXTRA"] = v1.Value{Literal: ptr("changed")}
		h.manifest.Components["server"] = c
		h.write()
		request := h.request("dev")
		request.InstanceID = id
		r, err := h.cli.Restart(context.Background(), request)
		if err != nil || r.Instance.ID != id {
			t.Fatal(r, err)
		}
		h.state(id, v1.RuntimeReady)
		page, err := h.cli.Logs(context.Background(), v1.LogsRequest{APIVersion: v1.Version, InstanceID: id, Offset: historical.NextOffset})
		if err != nil || len(page.Records) == 0 {
			t.Fatal("restart log cursor lost output", err)
		}
		for _, record := range page.Records {
			if record.Attempt == logs.Records[0].Attempt {
				t.Fatal("restart log cursor replayed old attempt")
			}
		}
		h.manifest.Resources["extra"] = v1.Resource{Kind: "port"}
		scene := h.manifest.Scenes["dev"]
		scene.Resources = append(scene.Resources, "extra")
		h.manifest.Scenes["dev"] = scene
		h.write()
		if _, err := h.cli.Restart(context.Background(), request); err == nil {
			t.Fatal("unsafe resource drift accepted")
		}
		h.state(id, v1.RuntimeReady)
	})
	t.Run("finite-original-status", func(t *testing.T) {
		h := newNativeHarness(t, binary)
		assertJobExit := func(final v1.InstanceResponse, want int) {
			t.Helper()
			if result := final.Instance.Execution; result != nil {
				for _, component := range result.Components {
					if component.Name == "job" && component.ExitCode != nil && *component.ExitCode == want {
						return
					}
				}
			}
			diagnostic, err := json.Marshal(final.Instance.Execution)
			t.Fatalf("wanted job exit %d, status=%s execution=%s (marshal error=%v)", want, final.Instance.Status, diagnostic, err)
		}
		r := h.run("test")
		final := h.state(r.Instance.ID, v1.Succeeded)
		assertJobExit(final, 0)
		h.absent()
		job := h.manifest.Components["job"]
		job.Command.Args[len(job.Command.Args)-1] = v1.StringArguments("job-fail")[0]
		h.manifest.Components["job"] = job
		h.write()
		r = h.run("test")
		final = h.state(r.Instance.ID, v1.Failed)
		assertJobExit(final, 17)
		h.absent()
	})
	t.Run("startup-interruption-unlimited-command-probe", func(t *testing.T) {
		h := newNativeHarness(t, binary)
		c := h.manifest.Components["server"]
		c.Readiness = &v1.Probe{Kind: "command", Timeout: "0s", Command: &v1.Command{Tool: "fixture", Args: v1.StringArguments("-test.run=TestNativeFixtureProcess", "--", "never")}}
		h.manifest.Components["server"] = c
		h.write()
		request := h.request("dev")
		request.Options.StartupTimeout = "0s"
		r, err := h.cli.Run(context.Background(), request)
		if err != nil {
			t.Fatal(err)
		}
		time.Sleep(150 * time.Millisecond)
		if _, err := h.cli.StopExecution(context.Background(), r.Instance.ID); err != nil {
			t.Fatal(err)
		}
		h.state(r.Instance.ID, v1.Stopped)
		h.absent()
	})
	t.Run("lease-expiry-and-unlimited-job", func(t *testing.T) {
		h := newNativeHarness(t, binary, "400ms")
		job := h.manifest.Components["job"]
		job.Command.Args[len(job.Command.Args)-1] = v1.StringArguments("never")[0]
		h.manifest.Components["job"] = job
		h.write()
		request := h.request("test")
		request.Options.JobTimeout = "0s"
		r, err := h.cli.Run(context.Background(), request)
		if err != nil {
			t.Fatal(err)
		}
		h.state(r.Instance.ID, v1.Cancelled)
		h.absent()
		r, err = h.cli.Run(context.Background(), request)
		if err != nil {
			t.Fatal(err)
		}
		for range 8 {
			time.Sleep(100 * time.Millisecond)
			if _, err := h.cli.Renew(context.Background(), r.Instance.ID, r.LeaseToken); err != nil {
				t.Fatal(err)
			}
		}
		h.state(r.Instance.ID, v1.Starting)
		if _, err := h.cli.StopExecution(context.Background(), r.Instance.ID); err != nil {
			t.Fatal(err)
		}
		h.absent()
	})
	t.Run("deadline-and-startup-failure", func(t *testing.T) {
		h := newNativeHarness(t, binary)
		c := h.manifest.Components["server"]
		c.Command.Args[len(c.Command.Args)-1] = v1.StringArguments("fail")[0]
		h.manifest.Components["server"] = c
		h.write()
		r := h.run("dev")
		h.state(r.Instance.ID, v1.Failed)
		h.absent()
		h.manifest.Components["server"] = newNativeComponent(h)
		job := h.manifest.Components["job"]
		job.Command.Args[len(job.Command.Args)-1] = v1.StringArguments("never")[0]
		h.manifest.Components["job"] = job
		h.write()
		request := h.request("test")
		request.Options.JobTimeout = "50ms"
		r, err := h.cli.Run(context.Background(), request)
		if err != nil {
			t.Fatal(err)
		}
		h.state(r.Instance.ID, v1.Failed)
		h.absent()
	})
	t.Run("daemon-crash-recovery", func(t *testing.T) {
		h := newNativeHarness(t, binary)
		r := h.run("dev")
		h.state(r.Instance.ID, v1.RuntimeReady)
		if err := h.process.Process.Kill(); err != nil {
			t.Fatal(err)
		}
		_ = h.process.Wait()
		h.waited = true
		h.start()
		final := h.state(r.Instance.ID, v1.Interrupted)
		if final.Instance.Execution.CollectionFailure == "" {
			t.Fatal("crash collection gap hidden")
		}
		h.absent()
	})
	t.Run("parent-exit-descendant-collection", func(t *testing.T) {
		h := newNativeHarness(t, binary)
		c := h.manifest.Components["server"]
		c.Command.Args[len(c.Command.Args)-1] = v1.StringArguments("parent-exit")[0]
		h.manifest.Components["server"] = c
		h.write()
		r := h.run("dev")
		final := h.state(r.Instance.ID, v1.Failed)
		if final.Instance.Execution.Failure == "" {
			t.Fatal("parent exit hidden")
		}
		h.absent()
	})
	t.Run("http-and-command-readiness", func(t *testing.T) {
		for _, kind := range []string{"http", "command"} {
			t.Run(kind, func(t *testing.T) {
				h := newNativeHarness(t, binary)
				c := h.manifest.Components["server"]
				if kind == "command" {
					c.Readiness = &v1.Probe{Kind: "command", Timeout: "2s", Command: &v1.Command{Tool: "fixture", Args: v1.StringArguments("-test.run=TestNativeFixtureProcess", "--", "probe")}}
				} else {
					listener, err := net.Listen("tcp", "127.0.0.1:0")
					if err != nil {
						t.Fatal(err)
					}
					port := listener.Addr().(*net.TCPAddr).Port
					_ = listener.Close()
					text := strconv.Itoa(port)
					c.Environment.Assign["PORT"] = v1.Value{Literal: &text}
					target := v1.Value{Literal: ptr("http://127.0.0.1:" + text + "/")}
					c.Readiness = &v1.Probe{Kind: "http", Target: &target, Timeout: "2s"}
				}
				h.manifest.Components["server"] = c
				h.write()
				r := h.run("dev")
				ready := h.state(r.Instance.ID, v1.RuntimeReady)
				if kind == "command" && len(ready.Instance.Execution.NativeCleanup) != 0 {
					t.Fatal("probe session cleanup mislabeled live component as cleaned", ready.Instance.Execution.NativeCleanup)
				}
				stopped, err := h.cli.StopExecution(context.Background(), r.Instance.ID)
				if err != nil {
					t.Fatal(err)
				}
				if len(stopped.Instance.Execution.NativeCleanup) != 1 || stopped.Instance.Execution.NativeCleanup[0].Confidence != v1.ObservedEmpty {
					t.Fatal("component lifecycle cleanup aggregation", stopped.Instance.Execution)
				}
			})
		}
	})
	t.Run("mixed-valid-and-mismatched-recovery-fences", func(t *testing.T) {
		h := newNativeHarness(t, binary)
		h.manifest.Outputs = map[string]v1.Output{"build": {Path: "build", ConcurrencyGroup: "build"}}
		server := h.manifest.Components["server"]
		server.Outputs = []string{"build"}
		h.manifest.Components["server"] = server
		h.write()
		r := h.run("dev")
		h.state(r.Instance.ID, v1.RuntimeReady)
		releaseGuardian := h.retainGuardianCleanup(r.Instance.ID)
		if err := h.process.Process.Kill(); err != nil {
			t.Fatal(err)
		}
		_ = h.process.Wait()
		h.waited = true
		state, err := openStore(h.dir)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = state.db.Close() }()
		journal, err := state.runtime(r.Instance.ID)
		if err != nil {
			t.Fatal(err)
		}
		original := append([]native.Identity(nil), journal.Groups...)

		// Successful sibling cleanup must never overwrite any binding refusal.
		for range 32 {
			mismatch := original[0]
			mismatch.Attempt = strings.Repeat("f", 64)
			journal.Groups = append(journal.Groups, mismatch)
		}
		if err := state.saveRuntime(r.Instance.ID, journal); err != nil {
			t.Fatal(err)
		}
		if err := state.recoverExecution(r.Instance.ID); err != nil {
			t.Fatal(err)
		}
		final, err := state.inspect(r.Instance.ID)
		if err != nil {
			t.Fatal(err)
		}
		if final.Execution.CleanupFailure == "" || !strings.Contains(final.Execution.CleanupFailure, "purpose/attempt/component mismatch") {
			t.Fatal("mismatched authority refusal lost", final.Execution)
		}
		if len(final.Execution.NativeCleanup) != 1 || final.Execution.NativeCleanup[0].Confidence != v1.ObservedEmpty {
			t.Fatal("successful sibling cleanup not exercised", final.Execution)
		}
		if err := state.outputConflict(final.Plan); err == nil {
			t.Fatal("mismatch failed to fence output reuse")
		}
		// Restore only the retained original authority after verifying the fence;
		// ordinary authenticated cleanup can then discharge the owned fixture.
		journal.Groups = original
		if err := state.saveRuntime(r.Instance.ID, journal); err != nil {
			t.Fatal(err)
		}
		if err := state.recoverExecution(r.Instance.ID); err != nil {
			t.Fatal(err)
		}
		_ = state.db.Close()
		h.start()
		releaseGuardian()
		h.absent()
	})
	t.Run("uncertain-recovery-preserves-group", func(t *testing.T) {
		h := newNativeHarness(t, binary)
		r := h.run("dev")
		h.state(r.Instance.ID, v1.RuntimeReady)
		_ = h.process.Process.Kill()
		_ = h.process.Wait()
		h.waited = true
		store, err := openStore(h.dir)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = store.db.Close() }()
		journal, err := store.runtime(r.Instance.ID)
		if err != nil {
			t.Fatal(err)
		}
		original := journal.Groups[0]
		t.Cleanup(func() {
			if err := native.Stop(original, 0); err != nil {
				h.cleanupUnverified = true
				t.Error("retained fixture authority cleanup", err)
			}
			h.absent()
		})
		journal.Groups[0].Birth = "mismatch"
		if err := store.saveRuntime(r.Instance.ID, journal); err != nil {
			t.Fatal(err)
		}
		_ = store.db.Close()
		h.start()
		final := h.state(r.Instance.ID, v1.Interrupted)
		if final.Instance.Execution.CleanupFailure == "" {
			t.Fatal("ownership mismatch hidden")
		}
		if _, err := h.cli.StopExecution(context.Background(), r.Instance.ID); err == nil {
			t.Fatal("uncertain ownership stop returned success")
		}
		if syscall.Kill(original.PID, 0) != nil {
			t.Fatal("uncertain guardian was killed")
		}
		if err := native.Stop(original, 0); err != nil {
			t.Fatal(err)
		}
		h.absent()
		h.expectShutdownFailureAfterCleanup("cleanup_failed", []native.Identity{original})
	})
	t.Run("allocation-race-preserves-unrelated-listener", func(t *testing.T) {
		h := newNativeHarness(t, binary)
		c := h.manifest.Components["server"]
		c.Environment.Assign["DELAY_BIND"] = v1.Value{Literal: ptr("1")}
		c.Fixtures = map[string]v1.Fixture{
			"port":         {Value: v1.Value{Ref: &v1.Reference{Kind: "resource", Name: "port", Field: "port"}}},
			"private-port": {Value: v1.Value{Secret: true, Ref: &v1.Reference{Kind: "service", Name: "server", Field: "port", Port: "http"}}},
		}
		h.manifest.Components["server"] = c
		scene := h.manifest.Scenes["dev"]
		scene.StartupDetails = []v1.StartupDetailSelection{{Component: "server", Fixture: "port", Label: "Port"}, {Component: "server", Fixture: "private-port", Label: "Private port"}}
		h.manifest.Scenes["dev"] = scene
		h.write()
		r := h.run("dev")
		var port int
		deadline := time.Now().Add(20 * time.Second)
		for port == 0 && time.Now().Before(deadline) {
			current, err := h.cli.Inspect(context.Background(), r.Instance.ID)
			if err != nil {
				t.Fatal(err)
			}
			port = current.Instance.Execution.Ports["port"]
			time.Sleep(5 * time.Millisecond)
		}
		// Without an observed allocation the listener below would bind an arbitrary port and prove nothing.
		if port == 0 {
			t.Fatal("port allocation not observed before readiness")
		}
		sentinel, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = sentinel.Close() }()
		final := h.state(r.Instance.ID, v1.RuntimeReady)
		if final.Instance.Execution.Ports["port"] == port {
			t.Fatal("unrelated listener accepted as readiness")
		}
		if len(final.Instance.Execution.Fixtures) != 2 {
			t.Fatal("refresh duplicated fixture records")
		}
		finalPort := strconv.Itoa(final.Instance.Execution.Ports["port"])
		for _, fixture := range final.Instance.Execution.Fixtures {
			if fixture.Name == "port" && fixture.Value != finalPort {
				t.Fatal("ordinary fixture retained abandoned port")
			}
		}
		private, err := h.cli.FixtureSecret(context.Background(), v1.FixturesRequest{APIVersion: v1.Version, InstanceID: r.Instance.ID, ExpectedAttempt: final.Instance.Execution.Attempt, Component: "server", SecretName: "private-port"})
		if err != nil || len(private.Fixtures) != 1 || private.Fixtures[0].Value != finalPort {
			t.Fatal("sensitive fixture retained abandoned port", err)
		}
		connection, err := net.DialTimeout("tcp", sentinel.Addr().String(), time.Second)
		if err != nil {
			t.Fatal("unrelated listener lost", err)
		}
		_ = connection.Close()
	})
	t.Run("checkout-output-group-serialization", func(t *testing.T) {
		h := newNativeHarness(t, binary)
		h.manifest.Outputs = map[string]v1.Output{"build": {Path: "dist", ConcurrencyGroup: "build"}}
		c := h.manifest.Components["server"]
		c.Outputs = []string{"build"}
		h.manifest.Components["server"] = c
		h.manifest.Scenes["other"] = h.manifest.Scenes["dev"]
		h.write()
		first := h.run("dev")
		h.state(first.Instance.ID, v1.RuntimeReady)
		second := h.run("other")
		time.Sleep(150 * time.Millisecond)
		pending, err := h.cli.Inspect(context.Background(), second.Instance.ID)
		if err != nil || pending.Instance.Status != v1.Starting || len(pending.Instance.Execution.Ports) != 0 {
			t.Fatal("shared output group launched concurrently", pending, err)
		}
		if _, err := h.cli.StopExecution(context.Background(), first.Instance.ID); err != nil {
			t.Fatal(err)
		}
		h.state(second.Instance.ID, v1.RuntimeReady)
	})
	t.Run("completed-job-gate", func(t *testing.T) {
		h := newNativeHarness(t, binary)
		prep := h.manifest.Components["job"]
		prep.Command = &v1.Command{Tool: "fixture", Args: v1.StringArguments("-test.run=TestNativeFixtureProcess", "--", "prep")}
		h.manifest.Components["prep"] = prep
		job := h.manifest.Components["job"]
		job.DependsOn = []v1.Dependency{{Component: "prep", Condition: v1.Completed}}
		h.manifest.Components["job"] = job
		scene := h.manifest.Scenes["test"]
		scene.Components = []string{"server", "prep", "job"}
		h.manifest.Scenes["test"] = scene
		h.write()
		r := h.run("test")
		final := h.state(r.Instance.ID, v1.Succeeded)
		if len(final.Instance.Execution.Components) != 3 {
			t.Fatal("completed dependency missing")
		}
		h.absent()
	})
	t.Run("terminal-state-includes-cleanup-grace", func(t *testing.T) {
		h := newNativeHarness(t, binary)
		// The owned service descendant ignores TERM. Its valid cleanup grace
		// exceeds the old six-second state observation window.
		h.stopGrace = 7 * time.Second
		r := h.run("test")
		started := time.Now()
		final := h.state(r.Instance.ID, v1.Succeeded)
		if time.Since(started) < h.stopGrace {
			t.Fatal("terminal state preceded required descendant cleanup grace")
		}
		if final.Instance.Execution.CleanupFailure != "" {
			t.Fatal("cleanup failed", final.Instance.Execution.CleanupFailure)
		}
		h.absent()
	})
	t.Run("service-loss-cancels-terminal", func(t *testing.T) {
		h := newNativeHarness(t, binary)
		job := h.manifest.Components["job"]
		job.Command.Args[len(job.Command.Args)-1] = v1.StringArguments("never")[0]
		h.manifest.Components["job"] = job
		h.write()
		r := h.run("test")
		deadline := time.Now().Add(20 * time.Second)
		jobRunning := false
		for !jobRunning && time.Now().Before(deadline) {
			current, err := h.cli.Inspect(context.Background(), r.Instance.ID)
			if err != nil {
				t.Fatal(err)
			}
			jobRunning = len(current.Instance.Execution.Components) == 2 && current.Instance.Execution.Components[1].Status == "running"
			if !jobRunning {
				time.Sleep(10 * time.Millisecond)
			}
		}
		// Crashing the service before the job runs would not exercise cancellation of a running terminal.
		if !jobRunning {
			t.Fatal("job never observed running before root-crash")
		}
		releaseGuardian := h.retainGuardianCleanup(r.Instance.ID)
		h.fixtureAction("root-crash")
		final := h.state(r.Instance.ID, v1.Failed)
		if final.Instance.Execution.Components[1].ExitCode == nil {
			t.Fatal("cancelled job original status missing")
		}
		releaseGuardian()
		h.absent()
	})
	t.Run("guardian-crash-terminates-descendants-and-allows-restart", func(t *testing.T) {
		h := newNativeFaultHarness(t, binary)
		r := h.run("dev")
		h.state(r.Instance.ID, v1.RuntimeReady)
		data, err := os.ReadFile(h.pids)
		if err != nil {
			t.Fatal(err)
		}
		root, _ := strconv.Atoi(strings.Fields(string(data))[0])
		pgid, err := syscall.Getpgid(root)
		if err != nil {
			t.Fatal(err)
		}
		identity := h.guardianCapability(r.Instance.ID)
		h.retainFixtureCleanup()
		if err := native.CrashForTest(identity); err != nil {
			t.Fatal(err)
		}
		final := h.state(r.Instance.ID, v1.Failed)
		if final.Instance.Execution.CollectionFailure == "" {
			t.Fatal("guardian loss must retain collection gaps")
		}
		for _, component := range final.Instance.Execution.Components {
			if component.ExitCode != nil {
				t.Fatal("lost native status invented an original exit")
			}
		}
		logs, err := h.cli.Logs(context.Background(), v1.LogsRequest{APIVersion: v1.Version, InstanceID: r.Instance.ID})
		if err != nil || logs.Gap == "" {
			t.Fatal("historical collection gap omitted", err)
		}
		following, err := h.cli.Logs(context.Background(), v1.LogsRequest{APIVersion: v1.Version, InstanceID: r.Instance.ID, Offset: logs.NextOffset})
		if err != nil || following.Gap != logs.Gap {
			t.Fatal("following collection gap omitted", err)
		}
		h.absent()
		if syscall.Kill(-pgid, 0) != syscall.ESRCH {
			t.Fatal("anchor did not terminate its pinned group after guardian loss")
		}
		if _, err := h.cli.StopExecution(context.Background(), r.Instance.ID); err == nil {
			t.Fatal("unknown authority silently released")
		}
		command := exec.Command(binary, "stop", "--force", "--state-dir", h.dir, "--json", r.Instance.ID)
		output, err := command.CombinedOutput()
		if err != nil {
			t.Fatal("explicit force stop failed", err, string(output))
		}
		var forced v1.InstanceResponse
		if err := json.Unmarshal(output, &forced); err != nil || len(forced.Instance.NativeOwnershipWarnings) != 1 || forced.Instance.Execution.CollectionFailure == "" {
			t.Fatal("waiver warning/gap missing", err, string(output))
		}
		if _, err := h.cli.Destroy(context.Background(), r.Instance.ID); err == nil {
			t.Fatal("waiver authorized later data destruction")
		}

		request := h.request("dev")
		request.InstanceID = r.Instance.ID
		if _, err := h.cli.Restart(context.Background(), request); err != nil {
			t.Fatal("explicit restart after guardian loss failed", err)
		}
		replacement := h.state(r.Instance.ID, v1.RuntimeReady)
		if len(replacement.Instance.NativeOwnershipWarnings) != 1 || replacement.Instance.Execution.CollectionFailure != "" {
			t.Fatal("replacement lost warning or inherited old gap", replacement.Instance.Execution)
		}

		currentAuthorities := h.guardianCapabilities(r.Instance.ID)
		h.expectShutdownFailureAfterFixtureExit("cleanup_failed", pgid, identity, currentAuthorities...)
		// Restart does not prove the abandoned same-boot launch absent. Joining
		// the replacement must retain that separate data/repair fence.
		_, err = h.cli.StopExecution(context.Background(), r.Instance.ID)
		code(t, err, "cleanup_failed")
		stopped, err := h.cli.Inspect(context.Background(), r.Instance.ID)
		if err != nil || stopped.Instance.Execution.Settlement.State == v1.ConsumerSettled || len(stopped.Instance.NativeOwnershipWarnings) != 1 {
			t.Fatal("replacement stop waived historical native authority", err)
		}
		for _, authority := range currentAuthorities {
			if _, err := native.StopResult(authority, 0); err != nil {
				t.Fatal("replacement exact launch cleanup", err)
			}
		}
	})

	t.Run("anchor-only-and-combined-loss", func(t *testing.T) {
		for _, combined := range []bool{false, true} {
			t.Run(strconv.FormatBool(combined), func(t *testing.T) {
				h := newNativeFaultHarness(t, binary)
				r := h.run("dev")
				h.state(r.Instance.ID, v1.RuntimeReady)
				pgid := h.retainFixtureCleanup()
				identity := h.guardianCapability(r.Instance.ID)
				if err := native.CrashAnchorForTest(identity); err != nil {
					t.Fatal(err)
				}
				if !combined {
					if _, err := h.cli.StopExecution(context.Background(), r.Instance.ID); err != nil {
						t.Fatal("guardian could not clean anchor-only fault", err)
					}
					h.absent()
					return
				}
				if err := native.CrashForTest(identity); err != nil {
					t.Fatal(err)
				}
				h.state(r.Instance.ID, v1.Failed)
				if _, err := h.cli.StopExecutionWithRequest(context.Background(), v1.StopRequest{APIVersion: v1.Version, InstanceID: r.Instance.ID, Force: true, ExpectedAttempt: r.Instance.Execution.Attempt}); err != nil {
					t.Fatal(err)
				}
				// A living authenticated fixture proves force did not kill the unknown survivor.
				h.fixtureAction("inspect")
				h.fixtureAction("kill") // fixture self-kill with retained full capability
				h.expectShutdownFailureAfterFixtureExit("collection_failed", pgid, identity)
				h.absent()
			})
		}
	})

	t.Run("force-live-guardian-detaches-local-reader", func(t *testing.T) {
		h := newNativeFaultHarness(t, binary)
		r := h.run("dev")
		h.state(r.Instance.ID, v1.RuntimeReady)
		h.retainFixtureCleanup()

		identity := h.guardianCapability(r.Instance.ID)
		moved := identity.Control + ".retained"
		cleaned := false
		t.Cleanup(func() {
			if cleaned {
				return
			}
			if _, err := os.Lstat(moved); err == nil {
				if err := os.Rename(moved, identity.Control); err != nil {
					t.Error(err)
					return
				}
			}
			if err := native.Stop(identity, 0); err != nil {
				h.cleanupUnverified = true
				t.Error("restored authority cleanup", err)
			}
		})
		if err := os.Rename(identity.Control, moved); err != nil {
			t.Fatal(err)
		}
		forced, err := h.cli.StopExecutionWithRequest(context.Background(), v1.StopRequest{APIVersion: v1.Version, InstanceID: r.Instance.ID, Force: true, ExpectedAttempt: r.Instance.Execution.Attempt})
		if err != nil || len(forced.Instance.NativeOwnershipWarnings) != 1 {
			t.Fatal("live guardian waiver failed", err)
		}
		h.fixtureAction("inspect")
		if err := os.Rename(moved, identity.Control); err != nil {
			t.Fatal(err)
		}
		if err := native.Stop(identity, 0); err != nil {
			t.Fatal("restored authenticated cleanup failed", err)
		}
		cleaned = true
		h.absent()
		// Independent receipt proof, unlike waiver, now permits destructive cleanup.
		if _, err := h.cli.Destroy(context.Background(), r.Instance.ID); err != nil {
			t.Fatal("restored proof failed deletion guard", err)
		}
	})
	t.Run("known-root-exit-before-guardian-loss", func(t *testing.T) {
		t.Setenv("BACKLOT_NATIVE_TEST_FAULTS", "1")
		output, err := os.Create(filepath.Join(t.TempDir(), "output"))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = output.Close() })
		storage, releaseStorage := testAuthorityStorage(t)
		group, err := native.Start(binary, output, output, storage)
		if group != nil {
			t.Cleanup(func() {
				if err := group.Stop(0); err == nil {
					releaseStorage()
					return
				}
				group.Relinquish()
				deadline := time.Now().Add(3 * time.Second)
				for !strictFixtureGroupAbsent(group) && time.Now().Before(deadline) {
					time.Sleep(20 * time.Millisecond)
				}
				if !strictFixtureGroupAbsent(group) {
					t.Error("fixture absence unverified; control preserved")
					return
				}
				if err := os.RemoveAll(filepath.Dir(group.Identity.Control)); err != nil {
					t.Error(err)
					return
				}
				releaseStorage()
			})
		}
		if err != nil {
			t.Fatal(err)
		}
		if err := group.Activate(native.Spec{Executable: "/bin/sh", Args: []string{"-c", "sleep 30 & exit 17"}, Environment: os.Environ(), Directory: t.TempDir()}); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		result, err := group.Wait(ctx)
		if err != nil || !result.Known || result.Code != 17 {
			t.Fatal("original exit unavailable", result, err)
		}
		if err := native.CrashForTest(group.Identity); err != nil {
			t.Fatal(err)
		}
		if err := group.Stop(0); err == nil {
			t.Fatal("missing receipt invented cleanup proof")
		}
		group.Relinquish()
		for range 2 {
			result = group.Result()
			if result == nil || !result.Known || result.Code != 17 || result.CollectionFailure == "" {
				t.Fatal("known exit/gap lost", result)
			}
			_ = group.Stop(0)
		}
		if _, err := os.Stat(filepath.Join(filepath.Dir(group.Identity.Control), "receipt.json")); !os.IsNotExist(err) {
			t.Fatal("receipt fabricated", err)
		}
	})
	t.Run("daemon-crash-during-startup", func(t *testing.T) {
		h := newNativeHarness(t, binary)
		marker := filepath.Join(h.project, "probe-started")
		h.manifest.Tools["sh"] = "/bin/sh"
		c := h.manifest.Components["server"]
		c.Readiness = &v1.Probe{Kind: "command", Timeout: "0s", Command: &v1.Command{Tool: "sh", Args: v1.StringArguments("-c", `: > "$1"; exec "$2" -test.run=TestNativeFixtureProcess -- never`, "probe", marker, h.manifest.Tools["fixture"])}}
		h.manifest.Components["server"] = c
		h.write()
		request := h.request("dev")
		request.Options.StartupTimeout = "0s"
		r, err := h.cli.Run(context.Background(), request)
		if err != nil {
			t.Fatal(err)
		}
		deadline := time.Now().Add(5 * time.Second)
		for {
			if _, err := os.Stat(marker); err == nil {
				break
			} else if !os.IsNotExist(err) || time.Now().After(deadline) {
				t.Fatal("blocked readiness probe did not start", err)
			}
			time.Sleep(20 * time.Millisecond)
		}
		// Activation follows the saved ownership effect; the blocked probe cannot relaunch before the fault.
		releaseGuardian := h.retainGuardianCleanup(r.Instance.ID)
		if err := h.process.Process.Kill(); err != nil {
			t.Fatal(err)
		}
		_ = h.process.Wait()
		h.waited = true
		h.start()
		h.state(r.Instance.ID, v1.Interrupted)
		releaseGuardian()
		h.absent()
	})
	t.Run("probe-timeout-with-unlimited-startup", func(t *testing.T) {
		h := newNativeHarness(t, binary)
		c := h.manifest.Components["server"]
		c.Readiness = &v1.Probe{Kind: "command", Timeout: "50ms", Command: &v1.Command{Tool: "fixture", Args: v1.StringArguments("-test.run=TestNativeFixtureProcess", "--", "never")}}
		h.manifest.Components["server"] = c
		h.write()
		request := h.request("dev")
		request.Options.StartupTimeout = "0s"
		r, err := h.cli.Run(context.Background(), request)
		if err != nil {
			t.Fatal(err)
		}
		h.state(r.Instance.ID, v1.Failed)
		h.absent()
	})

	t.Run("startup-budget-bounds-unlimited-probe", func(t *testing.T) {
		h := newNativeHarness(t, binary)
		c := h.manifest.Components["server"]
		c.Readiness = &v1.Probe{Kind: "command", Timeout: "0s", Command: &v1.Command{Tool: "fixture", Args: v1.StringArguments("-test.run=TestNativeFixtureProcess", "--", "never")}}
		h.manifest.Components["server"] = c
		h.write()
		request := h.request("dev")
		request.Options.StartupTimeout = "80ms"
		r, err := h.cli.Run(context.Background(), request)
		if err != nil {
			t.Fatal(err)
		}
		h.state(r.Instance.ID, v1.Failed)
		h.absent()
	})
	t.Run("cli-sigint-sigterm-cancel-unlimited-terminal", func(t *testing.T) {
		for _, sig := range []syscall.Signal{syscall.SIGINT, syscall.SIGTERM} {
			t.Run(sig.String(), func(t *testing.T) {
				h := newNativeHarness(t, binary)
				job := h.manifest.Components["job"]
				started := filepath.Join(h.project, "terminal-started")
				job.Environment = cloneFixtureEnvironment(job.Environment)
				job.Environment.Assign["JOBPIDFILE"] = v1.Value{Literal: ptr(started)}
				job.Command.Args[len(job.Command.Args)-1] = v1.StringArguments("never")[0]
				h.manifest.Components["job"] = job
				h.write()
				command := exec.Command(binary, "run", "test", "--state-dir", h.dir, "--project", h.project, "--json", "--job-timeout", "0s", "--stop-grace", "0s")
				var stdout strings.Builder
				command.Stdout = &stdout
				command.Stderr = io.Discard
				if err := command.Start(); err != nil {
					t.Fatal(err)
				}
				done := waitFixtureChild(command)
				joined := false
				t.Cleanup(func() {
					if !joined {
						if !cleanupFixtureChild(t, command, done) {
							h.cleanupUnverified = true
						}
					}
				})
				deadline := time.NewTimer(15 * time.Second)
				defer deadline.Stop()
				poll := time.NewTicker(10 * time.Millisecond)
				defer poll.Stop()
				for {
					if _, err := os.Stat(started); err == nil {
						break
					} else if !os.IsNotExist(err) {
						t.Fatal(err)
					}
					select {
					case err := <-done:
						joined = true
						t.Fatal("CLI exited before terminal job started", err, stdout.String())
					case <-deadline.C:
						t.Fatal("terminal job did not start")
					case <-poll.C:
					}
				}
				deadline.Reset(15 * time.Second)
				if err := command.Process.Signal(sig); err != nil {
					t.Fatal(err)
				}
				select {
				case err := <-done:
					joined = true
					var exit *exec.ExitError
					want := 128 + int(sig)
					if !errors.As(err, &exit) || exit.ExitCode() != want {
						t.Fatalf("cancelled CLI exit %v, want %d: %s", err, want, stdout.String())
					}
				case <-deadline.C:
					t.Fatal("cancelled CLI did not settle")
				}
				var final v1.InstanceResponse
				if err := json.Unmarshal([]byte(stdout.String()), &final); err != nil {
					t.Fatal(stdout.String(), err)
				}
				if final.Instance.Status != v1.Cancelled || !final.Instance.Execution.Cancelled {
					t.Fatal("cancellation state missing", stdout.String())
				}
				h.absent()
			})
		}
	})
	t.Run("native-private-generation-and-job-policies", func(t *testing.T) {
		h := newNativeHarness(t, binary)
		delete(h.manifest.Scenes, "test")
		h.manifest.Tools["sh"] = "sh"
		h.manifest.Resources["data"] = v1.Resource{Kind: "directory"}
		h.manifest.Resources["password"] = v1.Resource{Kind: "secret"}
		env := v1.Environment{Assign: map[string]v1.Value{"DATA": {Ref: &v1.Reference{Kind: "resource", Name: "data", Field: "path"}}, "SECRET": {Ref: &v1.Reference{Kind: "resource", Name: "password", Field: "value"}}}}
		prep := v1.Component{Kind: v1.Job, Runtime: v1.Native, Policy: v1.FreshOnly, Initializes: []string{"data"}, Resources: []string{"data", "password"}, Environment: env, Command: &v1.Command{Tool: "sh", Args: v1.StringArguments("-c", "printf '%s\n' \"$SECRET\" >> \"$DATA/init\"")}}
		each := v1.Component{Kind: v1.Job, Runtime: v1.Native, Policy: v1.EachStart, Resources: []string{"data", "password"}, Environment: env, Command: &v1.Command{Tool: "sh", Args: v1.StringArguments("-c", "echo start >> \"$DATA/starts\"")}, DependsOn: []v1.Dependency{{Component: "server", Condition: v1.Ready}}}
		server := h.manifest.Components["server"]
		server.DependsOn = []v1.Dependency{{Component: "prep", Condition: v1.Completed}}
		h.manifest.Components["server"] = server
		h.manifest.Components["prep"] = prep
		h.manifest.Components["each"] = each
		h.manifest.Scenes["dev"] = v1.Scene{Lifetime: v1.Persistent, Resources: []string{"port", "data", "password"}, Components: []string{"prep", "server", "each"}}
		h.write()
		id := h.run("dev").Instance.ID
		t.Cleanup(func() {
			if _, err := h.cli.Destroy(context.Background(), id); err != nil {
				h.cleanupUnverified = true
				t.Error(err)
			}
		})
		h.state(id, v1.RuntimeReady)
		contents := func() (string, string, string) {
			t.Helper()
			paths, err := filepath.Glob(filepath.Join(h.dir, "data", "*", "init"))
			if err != nil || len(paths) != 1 {
				t.Fatal("owned directory generation missing", err)
			}
			init, err := os.ReadFile(paths[0])
			if err != nil {
				t.Fatal(err)
			}
			starts, err := os.ReadFile(filepath.Join(filepath.Dir(paths[0]), "starts"))
			if err != nil {
				t.Fatal(err)
			}
			return paths[0], string(init), string(starts)
		}
		path, secret, starts := contents()
		if strings.Count(secret, "\n") != 1 || starts != "start\n" {
			t.Fatal("initial job policy failed")
		}
		req := h.request("dev")
		req.InstanceID = id
		if _, err := h.cli.Restart(context.Background(), req); err != nil {
			t.Fatal(err)
		}
		ready := h.state(id, v1.RuntimeReady)
		if ready.Instance.Execution.Components[0].Status != "skipped" {
			t.Fatal("native fresh-only not skipped")
		}
		_, retained, starts := contents()
		if retained != secret || starts != "start\nstart\n" {
			t.Fatal("native retained generation lost")
		}
		if _, err := h.cli.Reset(context.Background(), req); err != nil {
			t.Fatal(err)
		}
		h.state(id, v1.RuntimeReady)
		nextPath, nextSecret, starts := contents()
		if nextPath == path || nextSecret == secret || starts != "start\n" {
			t.Fatal("native reset did not replace generation")
		}
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatal("old owned directory survived reset", err)
		}
	})

	t.Run("selected-unsupported-rejected-before-launch", func(t *testing.T) {
		h := newNativeHarness(t, binary)
		h.manifest.Resources["data"] = v1.Resource{Kind: "origin"}
		scene := h.manifest.Scenes["dev"]
		scene.Resources = append(scene.Resources, "data")
		h.manifest.Scenes["dev"] = scene
		h.write()
		if _, err := h.cli.Run(context.Background(), h.request("dev")); err == nil {
			t.Fatal("publication resource executed")
		}
		if _, err := os.Stat(h.pids); !os.IsNotExist(err) {
			t.Fatal("preflight rejection launched fixture", err)
		}
	})

	t.Run("guardian-activation-cancellation-boundary", func(t *testing.T) {
		file, err := os.OpenFile(filepath.Join(t.TempDir(), "guardian.ndjson"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = file.Close() }()
		self, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		for range 3 {
			storage, releaseStorage := testAuthorityStorage(t)
			group, err := native.Start(binary, file, file, storage)
			if group != nil {
				t.Cleanup(func() {
					if err := group.Stop(0); err != nil {
						t.Error("activation cleanup; authority preserved", err)
						return
					}
					releaseStorage()
				})
			}
			if err != nil {
				t.Fatal(err)
			}
			if err := group.Activate(native.Spec{Executable: self, Args: []string{"-test.run=TestNativeFixtureProcess", "--", "never"}, Environment: []string{"BACKLOT_NATIVE_FIXTURE=1"}, InstanceID: newID(), Component: "boundary", Attempt: newID()}); err != nil {
				t.Fatal(err)
			}
			if err := group.Stop(0); err != nil {
				t.Fatal("activation cancellation failed verified stop", err)
			}
		}
	})

	t.Run("descendant-exit-keeps-declared-root-health", func(t *testing.T) {
		h := newNativeHarness(t, binary)
		r := h.run("dev")
		h.state(r.Instance.ID, v1.RuntimeReady)
		releaseGuardian := h.retainGuardianCleanup(r.Instance.ID)
		h.fixtureAction("child-crash") // root owns and joins its unreaped direct child
		time.Sleep(100 * time.Millisecond)
		h.state(r.Instance.ID, v1.RuntimeReady)
		if _, err := h.cli.StopExecution(context.Background(), r.Instance.ID); err != nil {
			t.Fatal(err)
		}
		releaseGuardian()
		h.absent()
	})

	t.Run("absent-ownership-effect-preserved", func(t *testing.T) {
		h := newNativeHarness(t, binary)
		r := h.run("dev")
		h.state(r.Instance.ID, v1.RuntimeReady)
		_ = h.process.Process.Kill()
		_ = h.process.Wait()
		h.waited = true
		store, err := openStore(h.dir)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = store.db.Close() }()
		journal, err := store.runtime(r.Instance.ID)
		if err != nil {
			t.Fatal(err)
		}
		original := append([]native.Identity(nil), journal.Groups...)
		h.expectShutdownFailureAfterCleanup("cleanup_failed", original)
		// This synthetic journal loss checks recovery diagnostics and no signaling
		// without authority. Retained fixture authorities independently stop the
		// originals below; daemon shutdown need not repeat the recovered error.
		t.Cleanup(func() {
			for _, id := range original {
				if err := native.Stop(id, 0); err != nil {
					h.cleanupUnverified = true
					t.Error("retained fixture authority cleanup", err)
				}
			}
			h.absent()
		})
		journal.Groups = nil
		if err := store.saveRuntime(r.Instance.ID, journal); err != nil {
			t.Fatal(err)
		}
		_ = store.db.Close()
		h.start()
		final := h.state(r.Instance.ID, v1.Interrupted)
		if final.Instance.Execution.CleanupFailure == "" {
			t.Fatal("absent ownership effect hidden")
		}
		for _, id := range original {
			if syscall.Kill(id.PID, 0) != nil {
				t.Fatal("process with absent ownership proof was killed")
			}
			if err := native.Stop(id, 0); err != nil {
				t.Fatal(err)
			}
		}
		h.absent()
	})

	t.Run("default-stop-grace-retains-logs-and-joins", func(t *testing.T) {
		h := newNativeHarness(t, binary)
		request := h.request("dev")
		request.Options.StopGrace = ""
		r, err := h.cli.Run(context.Background(), request)
		if err != nil {
			t.Fatal(err)
		}
		h.state(r.Instance.ID, v1.RuntimeReady)
		time.Sleep(100 * time.Millisecond)
		start := time.Now()
		final, err := h.cli.StopExecution(context.Background(), r.Instance.ID)
		if err != nil {
			t.Fatal(err)
		}
		if time.Since(start) > OwnerJoin(10*time.Second) {
			t.Fatal("default stop exceeded bounded grace/verification")
		}
		if final.Instance.Execution.CollectionFailure != "" || final.Instance.Execution.CleanupFailure != "" {
			t.Fatal("graceful stop lost collection", final.Instance.Execution)
		}
		h.absent()
	})

	t.Run("inactive-guardian-stop", func(t *testing.T) {
		for _, mode := range []string{"local", "recovered"} {
			t.Run(mode, func(t *testing.T) {
				file, err := os.CreateTemp(t.TempDir(), "guardian-output")
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = file.Close() })
				storage, releaseStorage := testAuthorityStorage(t)
				group, err := native.Start(binary, file, file, storage)
				if group != nil {
					t.Cleanup(func() {
						if err := group.Stop(0); err != nil {
							t.Error("inactive guardian cleanup; authority preserved", err)
							return
						}
						releaseStorage()
					})
				}
				if err != nil {
					t.Fatal(err)
				}
				start := time.Now()
				if mode == "recovered" {
					err = native.Stop(group.Identity, 0)
				} else {
					err = group.Stop(0)
					result := group.Result()
					if result == nil || result.CollectionFailure != "" || result.Code != -1 {
						t.Fatal("inactive cancellation lost status", result)
					}
				}
				if err != nil || group.PGID() != 0 {
					t.Fatal("never-activated stop failed or launched work", err)
				}
				// Alive reads a channel closed by a goroutine after cmd.Wait, so it can trail Stop's return.
				for aliveDeadline := time.Now().Add(10 * time.Second); group.Alive(); time.Sleep(10 * time.Millisecond) {
					if time.Now().After(aliveDeadline) {
						t.Fatal("never-activated guardian still joined after stop")
					}
				}
				if strictFixtureGroupAbsent(group) {
					t.Fatal("zero group binding established independent fixture absence")
				}
				if time.Since(start) > 10*time.Second {
					t.Fatal("inactive cancellation did not join promptly")
				}
			})
		}
	})

}
func ptr(text string) *string { return &text }
func newNativeComponent(h *nativeHarness) v1.Component {
	c := h.manifest.Components["server"]
	c.Command.Args[len(c.Command.Args)-1] = v1.StringArguments("server")[0]
	return c
}

func mustFixtureToken(t *testing.T) []byte {
	t.Helper()
	token := make([]byte, 32)
	if _, err := rand.Read(token); err != nil {
		t.Fatal(err)
	}
	return token
}

// Retain before injecting a fault, so Fatal and early returns still join cleanup.
func (h *nativeHarness) retainFixtureCleanup() int {
	h.t.Helper()
	request := func(action string) (int, error) {
		conn, err := net.DialTimeout("unix", h.control, time.Second)
		if err != nil {
			return 0, err
		}
		defer func() { _ = conn.Close() }()
		_ = conn.SetDeadline(time.Now().Add(time.Second))
		if err := json.NewEncoder(conn).Encode(fixtureControl{h.controlToken, action}); err != nil {
			return 0, err
		}
		var group int
		err = json.NewDecoder(conn).Decode(&group)
		return group, err
	}
	pgid, err := request("inspect")
	if err != nil || pgid <= 1 {
		h.t.Fatal("fixture cleanup authority unavailable", pgid, err)
	}
	h.t.Cleanup(func() {
		if syscall.Kill(-pgid, 0) != syscall.ESRCH {
			_, _ = request("kill")
		}
		deadline := time.Now().Add(3 * time.Second)
		for syscall.Kill(-pgid, 0) != syscall.ESRCH && time.Now().Before(deadline) {
			time.Sleep(20 * time.Millisecond)
		}
		if syscall.Kill(-pgid, 0) != syscall.ESRCH {
			h.cleanupUnverified = true
			h.t.Error("fixture group absence unverified; preserving", h.dir)
		}
		h.absent()
	})
	return pgid
}

// This subprocess deliberately fails after fault injection. Its parent verifies
// that testing cleanup still runs and removes state only after process absence.
func TestNativeUncertaintyCleanupFailurePath(t *testing.T) {
	binary := os.Getenv("BACKLOT_FAILURE_BINARY")
	if binary == "" {
		return
	}
	h := newNativeFaultHarness(t, binary)
	r := h.run("dev")
	h.state(r.Instance.ID, v1.RuntimeReady)
	pgid := h.retainFixtureCleanup()
	data, err := os.ReadFile(h.pids)
	if err != nil {
		t.Fatal(err)
	}
	identity := h.guardianCapability(r.Instance.ID)
	h.expectShutdownFailureAfterFixtureExit("cleanup_failed", pgid, identity)
	guardian := identity.PID // absence witness only, never a signal target
	record := fmt.Sprintf("%s\n%d %d %s", filepath.Dir(h.dir), pgid, guardian, data)
	if err := os.WriteFile(os.Getenv("BACKLOT_FAILURE_RECORD"), []byte(record), 0600); err != nil {
		t.Fatal(err)
	}
	if err := native.CrashForTest(identity); err != nil {
		t.Fatal(err)
	}
	t.Fatal("intentional assertion after guardian fault")
}

func (h *nativeHarness) fixtureAction(action string) int {
	h.t.Helper()
	conn, err := net.DialTimeout("unix", h.control, time.Second)
	if err != nil {
		h.t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
	if err := json.NewEncoder(conn).Encode(fixtureControl{h.controlToken, action}); err != nil {
		h.t.Fatal(err)
	}
	var group int
	if err := json.NewDecoder(conn).Decode(&group); err != nil || group <= 1 {
		if action == "kill" && err == io.EOF {
			return 0
		} // Self-kill may precede its reply; caller must prove absence.
		h.t.Fatal("fixture action rejected", action, err)
	}
	return group
}

// Tests settle the graph before copying private owner state. The copy may be
// stale or inconsistent and is never signal authority by itself: the live receiver
// must authenticate its full identity/capability before self-fault. A failed
// copy/read refuses injection; no observed process is a signal target.
func (h *nativeHarness) guardianCapabilities(id string) []native.Identity {
	h.t.Helper()
	data, err := os.ReadFile(filepath.Join(h.dir, "state.db"))
	if err != nil {
		h.t.Fatal(err)
	}
	directory := h.t.TempDir()
	if err := os.WriteFile(filepath.Join(directory, "state.db"), data, 0600); err != nil {
		h.t.Fatal(err)
	}
	snapshot, err := openStore(directory)
	if err != nil {
		h.t.Fatal(err)
	}
	defer func() { _ = snapshot.db.Close() }()
	journal, err := snapshot.runtime(id)
	if err != nil || len(journal.Groups) < 1 {
		h.t.Fatal("private fixture guardian capability unavailable", err)
	}
	return journal.Groups
}

func (h *nativeHarness) guardianCapability(id string) native.Identity {
	h.t.Helper()
	return h.guardianCapabilities(id)[0]
}

// strictFixtureGroupAbsent is only for fixed fixtures that keep every child in
// their original strict group. Join status ownership before using this observation
// for fixture erasure. Missing binding is unknown; this never authorizes signals.
func strictFixtureGroupAbsent(group *native.Group) bool {
	pgid := group.PGID()
	return pgid > 0 && !group.Alive() && syscall.Kill(-pgid, 0) == syscall.ESRCH
}

// The returned closure discharges retained fallback cleanup only after the caller
// has verified durable release; retired receipts are no longer reusable proof.
func (h *nativeHarness) retainGuardianCleanup(id string) func() {
	h.t.Helper()
	identities := h.guardianCapabilities(id)
	released := false
	h.t.Cleanup(func() {
		if released {
			return
		}
		for _, identity := range identities {
			if err := native.Stop(identity, 0); err != nil {
				h.cleanupUnverified = true
				h.t.Error("retained fixture guardian cleanup", err)
			}
		}
		h.absent()
	})
	return func() {
		h.t.Helper()
		current, err := h.cli.Inspect(context.Background(), id)
		if err != nil || current.Instance.Execution == nil || current.Instance.Execution.Attempt != identities[0].Attempt || current.Instance.Execution.Settlement == nil || current.Instance.Execution.Settlement.State != v1.ConsumerSettled {
			h.t.Fatal("retained guardian cleanup requires exact durable consumer release", err)
		}
		released = true
	}
}

// The generic fault fixture has one authenticated group containing its root and
// direct child, with no group-changing work. This exception also requires the
// original guardian to be gone and keeps the existing per-process absence checks.
func (h *nativeHarness) expectShutdownFailureAfterFixtureExit(code string, pgid int, guardian native.Identity, others ...native.Identity) {
	h.shutdownFailureCode = code
	h.shutdownFailureProof = func() error {
		if syscall.Kill(-pgid, 0) != syscall.ESRCH || syscall.Kill(guardian.PID, 0) != syscall.ESRCH {
			return errors.New("original fixture group or guardian remains")
		}
		if _, err := os.Stat(h.pids); err != nil {
			return fmt.Errorf("fixture PID witnesses unavailable: %w", err)
		}
		for _, id := range others {
			if id != guardian {
				if err := native.Stop(id, 0); err != nil {
					return err
				}
			}
		}
		h.absent()
		if h.cleanupUnverified {
			return errors.New("fixture absence proof incomplete")
		}
		return nil
	}
}

func TestDestroyActiveKeptNative(t *testing.T) {
	binary := buildFixtureBinary(t, t.TempDir(), "../../cmd/backlot")
	for _, complete := range []bool{false, true} {
		t.Run(fmt.Sprintf("completion-race-%v", complete), func(t *testing.T) {
			h := newNativeHarness(t, binary, "20s")
			h.manifest.Tools["sh"] = "/bin/sh"
			h.manifest.Resources["data"] = v1.Resource{Kind: "directory"}
			dev := h.manifest.Scenes["dev"]
			dev.Resources = append(dev.Resources, "data")
			h.manifest.Scenes["dev"] = dev
			scene := h.manifest.Scenes["test"]
			scene.Resources = append(scene.Resources, "data")
			h.manifest.Scenes["test"] = scene
			server := h.manifest.Components["server"]
			server.Resources = append(server.Resources, "data")
			h.manifest.Components["server"] = server
			job := h.manifest.Components["job"]
			job.Resources = append(job.Resources, "data")
			job.Fixtures = map[string]v1.Fixture{"data": {Value: fixtureRef("resource", "data", "path")}}
			job.Command = &v1.Command{Tool: "sh", Args: v1.StringArguments("-c", "echo waiting; while [ ! -f release ]; do sleep 0.01; done; exit 23")}
			h.manifest.Components["job"] = job
			h.write()
			request := h.request("test")
			request.Options.KeepOnFailure = true
			request.Options.JobTimeout = "0"
			response, err := h.cli.Run(context.Background(), request)
			if err != nil {
				t.Fatal(err)
			}
			id := response.Instance.ID
			waitComponentLog(t, h, id, "job", "waiting")
			fixtures, err := h.cli.Fixtures(context.Background(), v1.FixturesRequest{APIVersion: v1.Version, InstanceID: id})
			if err != nil || len(fixtures.Fixtures) != 1 {
				t.Fatal("fixture data", err)
			}
			data := fixtures.Fixtures[0].Value
			released := make(chan error, 1)
			if complete {
				go func() { released <- os.WriteFile(filepath.Join(h.project, "release"), nil, 0600) }()
			}
			beforeDestroy, err := h.cli.Inspect(context.Background(), id)
			if err != nil {
				t.Fatal(err)
			}
			destroyed, err := h.cli.Destroy(context.Background(), id)
			if err != nil {
				t.Fatal(err)
			}
			if complete {
				if err := <-released; err != nil {
					t.Fatal(err)
				}
			}
			result := beforeDestroy.Instance.Execution
			if destroyed.Instance.Status != v1.Destroyed || destroyed.Instance.Execution != nil {
				t.Fatal("destroy did not join retained owner")
			}
			conn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", result.Ports["port"]), time.Second)
			if conn != nil {
				_ = conn.Close()
			}
			if err == nil {
				t.Fatal("service live after destroy")
			}
			if _, err := os.Stat(data); !os.IsNotExist(err) {
				t.Fatal("data retained after verified destroy", err)
			}
			h.absent()
			logs, err := h.cli.Logs(context.Background(), v1.LogsRequest{APIVersion: v1.Version, InstanceID: id})
			if err != nil || len(logs.Records) != 0 {
				t.Fatal("destroy retained evidence", err)
			}
		})
	}
}

func TestKeptGuardianLossReportsEvidenceGap(t *testing.T) {
	binary := buildFixtureBinary(t, t.TempDir(), "../../cmd/backlot")
	h := newNativeFaultHarness(t, binary)
	job := h.manifest.Components["job"]
	job.Command.Args[len(job.Command.Args)-1] = v1.StringArguments("job-fail")[0]
	h.manifest.Components["job"] = job
	h.write()
	request := h.request("test")
	request.Options.KeepOnFailure = true
	r, err := h.cli.Run(context.Background(), request)
	if err != nil {
		t.Fatal(err)
	}
	final := h.state(r.Instance.ID, v1.Failed).Instance.Execution
	if !final.Kept || final.TerminalExitCode == nil || *final.TerminalExitCode != 17 {
		data, _ := json.Marshal(final)
		t.Fatalf("kept job result missing: %s", data)
	}
	authorities := h.guardianCapabilities(r.Instance.ID)
	identity := authorities[0]
	pgid := h.retainFixtureCleanup()
	h.expectShutdownFailureAfterFixtureExit("collection_failed", pgid, identity, authorities...)
	if err := native.CrashForTest(identity); err != nil {
		t.Fatal(err)
	}
	h.absent()
	if _, err := h.cli.Destroy(context.Background(), r.Instance.ID); err == nil {
		t.Fatal("unknown native authority authorized destroy")
	}
	forced, err := h.cli.StopExecutionWithRequest(context.Background(), v1.StopRequest{APIVersion: v1.Version, InstanceID: r.Instance.ID, Force: true, ExpectedAttempt: r.Instance.Execution.Attempt})
	if err != nil || len(forced.Instance.NativeOwnershipWarnings) != 1 {
		t.Fatal("kept force waiver failed", err)
	}
	if _, err := h.cli.Destroy(context.Background(), r.Instance.ID); err == nil {
		t.Fatal("kept waiver authorized later destruction")
	}
	got, err := h.cli.Inspect(context.Background(), r.Instance.ID)
	if err != nil {
		t.Fatal(err)
	}
	result := got.Instance.Execution
	if result.CollectionFailure == "" || result.CleanupFailure != "" || result.TerminalExitCode == nil || *result.TerminalExitCode != 17 {
		t.Fatal("kept collection gap or original job result lost")
	}
	logs, err := h.cli.Logs(context.Background(), v1.LogsRequest{APIVersion: v1.Version, InstanceID: r.Instance.ID})
	if err != nil || logs.Gap == "" {
		t.Fatal("kept historical gap omitted", err)
	}
}

func testConsumedPortConflict(t *testing.T, binary, kind, reference string) {
	h := newNativeHarness(t, binary)
	first := h.manifest.Components["server"]
	first.Environment = cloneFixtureEnvironment(first.Environment)
	delete(first.Environment.Assign, "FIXTURE_CONTROL")
	firstPIDs := filepath.Join(h.project, "ahead-pids")
	h.extraPIDFiles = append(h.extraPIDFiles, firstPIDs)
	first.Resources = []string{"port"}
	ref := &v1.Reference{Kind: "resource", Name: "port", Field: "port"}
	if strings.TrimPrefix(reference, "composed-") == "service" {
		ref = &v1.Reference{Kind: "service", Name: "server", Field: "port", Port: "http"}
	}
	value := v1.Value{Ref: ref}
	if strings.HasPrefix(reference, "composed-") {
		value = composeFormat("%s", value)
	}
	value.Secret = kind == "job"
	first.Environment.Assign["BACKEND_PORT"] = value
	resources := []string{"port"}
	condition := v1.Completed
	if kind == "service" {
		first.Resources = append(first.Resources, "first")
		first.Ports = map[string]v1.ServicePort{"http": {Resource: "first"}}
		first.Environment.Assign["PORT"] = v1.Value{Ref: &v1.Reference{Kind: "resource", Name: "first", Field: "port"}}
		first.Environment.Assign["PIDFILE"] = v1.Value{Literal: ptr(firstPIDs)}
		first.Readiness = &v1.Probe{Kind: "tcp", Target: &v1.Value{Ref: &v1.Reference{Kind: "resource", Name: "first", Field: "port"}}, Timeout: "30s"}
		h.manifest.Resources["first"] = v1.Resource{Kind: "port"}
		resources = append(resources, "first")
		condition = v1.Ready
	} else {
		first.Kind = v1.Job
		first.Policy = v1.EachStart
		first.Ports = nil
		first.Readiness = nil
		first.Command = &v1.Command{Tool: "fixture", Args: v1.StringArguments("-test.run=^TestNativeFixtureProcess$", "--", "prep")}
		first.Environment.Assign["JOBPIDFILE"] = v1.Value{Literal: ptr(firstPIDs)}
	}
	h.manifest.Components["ahead"] = first
	server := h.manifest.Components["server"]
	server.Environment = cloneFixtureEnvironment(server.Environment)
	gatePath := filepath.Join(h.project, "bind-gate.sock")
	gate, err := net.ListenUnix("unix", &net.UnixAddr{Name: gatePath, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = gate.Close() })
	server.Environment.Assign["FIXTURE_BIND_GATE"] = v1.Value{Literal: ptr(gatePath)}
	server.DependsOn = []v1.Dependency{{Component: "ahead", Condition: condition}}
	h.manifest.Components["server"] = server
	h.manifest.Scenes["dev"] = v1.Scene{Lifetime: v1.Persistent, Components: []string{"ahead", "server"}, Resources: resources}
	delete(h.manifest.Scenes, "test")
	h.write()
	request := h.request("dev")
	request.Options.StartupTimeout = "30s"
	response, err := h.cli.Run(context.Background(), request)
	if err != nil {
		t.Fatal(err)
	}
	originalPort := 0
	deadline := time.Now().Add(20 * time.Second)
	for originalPort == 0 && time.Now().Before(deadline) {
		current, err := h.cli.Inspect(context.Background(), response.Instance.ID)
		if err != nil {
			t.Fatal(err)
		}
		originalPort = current.Instance.Execution.Ports["port"]
		time.Sleep(time.Millisecond)
	}
	if originalPort == 0 {
		t.Fatal("allocation not observed")
	}
	// Hold the real root before bind, rather than assuming that activation has
	// emitted output when allocation first becomes visible. An early conflict
	// may legitimately cancel a root before its first application instruction.
	if err := gate.SetDeadline(time.Now().Add(20 * time.Second)); err != nil {
		t.Fatal(err)
	}
	connection, err := gate.AcceptUnix()
	if err != nil {
		t.Fatal("late server did not reach its bind gate", err)
	}
	t.Cleanup(func() { _ = connection.Close() })
	fixtureNumbers(t, h.pids)
	witnessDeadline := time.NewTimer(20 * time.Second)
	defer witnessDeadline.Stop()
	witnessPoll := time.NewTicker(10 * time.Millisecond)
	defer witnessPoll.Stop()
	for {
		logs, err := h.cli.Logs(context.Background(), v1.LogsRequest{APIVersion: v1.Version, InstanceID: response.Instance.ID, Component: "server"})
		if err != nil {
			t.Fatal(err)
		}
		var text strings.Builder
		for _, record := range logs.Records {
			text.WriteString(record.Message)
		}
		if strings.Contains(text.String(), "fixture server stdout") {
			break
		}
		select {
		case <-witnessDeadline.C:
			t.Fatal("late server startup output not collected before conflict")
		case <-witnessPoll.C:
		}
	}
	sentinel, err := net.Listen("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(originalPort)))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = sentinel.Close() }()
	// EOF explicitly releases the private bind gate after the sentinel owns the
	// port. Readiness may already cancel the root; closing our retained connection
	// is safe in either ordering and never signals an observed process identity.
	if err := connection.Close(); err != nil {
		t.Fatal(err)
	}
	final := h.state(response.Instance.ID, v1.Failed)
	result := final.Instance.Execution
	if result.Ports["port"] != originalPort || !strings.Contains(result.Failure, "already consumed") || result.CleanupFailure != "" || result.CollectionFailure != "" {
		t.Fatalf("allocation failure not truthful/clean: %+v", result)
	}
	for _, component := range []string{"ahead", "server"} {
		logs, err := h.cli.Logs(context.Background(), v1.LogsRequest{APIVersion: v1.Version, InstanceID: response.Instance.ID, Component: component})
		if err != nil {
			t.Fatal(err)
		}
		var text strings.Builder
		for _, record := range logs.Records {
			text.WriteString(record.Message)
		}
		if component == "ahead" && !strings.Contains(text.String(), fmt.Sprintf("BACKEND_PORT=%d", originalPort)) {
			t.Fatal("earlier consumer did not use the original allocation", text.String())
		}
		mode := "server"
		if component == "ahead" && kind == "job" {
			mode = "prep"
		}
		if count := strings.Count(text.String(), "fixture "+mode+" stdout"); count != 1 {
			t.Fatal("application was retried", component, count, text.String())
		}
	}
	h.absent()
	conn, err := net.DialTimeout("tcp4", sentinel.Addr().String(), time.Second)
	if err != nil {
		t.Fatal("sentinel lost", err)
	}
	_ = conn.Close()
	t.Logf("%s consumed %s port=%d; late bind failed without mutation/retry; sentinel preserved, owned PIDs/groups absent", kind, reference, originalPort)
}

func fixtureNumbers(t *testing.T, path string) []int {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(strings.Fields(string(data))) < 2 {
		t.Fatal("incomplete fixture witness", path)
	}
	var numbers []int
	for _, field := range strings.Fields(string(data)) {
		number, err := strconv.Atoi(field)
		if err != nil || number <= 1 {
			t.Fatal("invalid fixture witness", field, err)
		}
		numbers = append(numbers, number)
	}
	return numbers
}

func testIndependentNativeExpiry(t *testing.T, binary, action string) {
	h := newNativeHarness(t, binary, "500ms")
	job := h.manifest.Components["job"]
	job.Command = &v1.Command{Tool: "fixture", Args: v1.StringArguments("-test.run=^TestNativeFixtureProcess$", "--", "never")}
	h.manifest.Components["job"] = job
	start := func(name, grace string) v1.InstanceResponse {
		serverPIDs := filepath.Join(h.project, name+"-server-pids")
		jobPIDs := filepath.Join(h.project, name+"-job-pids")
		h.extraPIDFiles = append(h.extraPIDFiles, serverPIDs, jobPIDs)
		server := h.manifest.Components["server"]
		server.Environment = cloneFixtureEnvironment(server.Environment)
		server.Environment.Assign["PIDFILE"] = v1.Value{Literal: ptr(serverPIDs)}
		// Each live root retains its own private fixture control endpoint.
		server.Environment.Assign["FIXTURE_CONTROL"] = v1.Value{Literal: ptr(filepath.Join(h.project, name+".sock"))}
		h.manifest.Components["server"] = server
		job := h.manifest.Components["job"]
		job.Environment = cloneFixtureEnvironment(job.Environment)
		job.Environment.Assign["JOBPIDFILE"] = v1.Value{Literal: ptr(jobPIDs)}
		h.manifest.Components["job"] = job
		h.write()
		request := h.request("test")
		request.Options.StartupTimeout = "0s"
		request.Options.JobTimeout = "0s"
		request.Options.StopGrace = grace
		response, err := h.cli.Run(context.Background(), request)
		if err != nil {
			t.Fatal(err)
		}
		deadline := time.Now().Add(30 * time.Second)
		for time.Now().Before(deadline) {
			serverData, serverErr := os.ReadFile(serverPIDs)
			jobData, jobErr := os.ReadFile(jobPIDs)
			if serverErr == nil && jobErr == nil && len(strings.Fields(string(serverData))) == 3 && len(strings.Fields(string(jobData))) == 2 {
				return response
			}
			if _, err := h.cli.Renew(context.Background(), response.Instance.ID, response.LeaseToken); err != nil {
				t.Fatal(err)
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatal("unlimited job did not start", name)
		return response
	}
	long := start("long", "4s")
	longServer := fixtureNumbers(t, filepath.Join(h.project, "long-server-pids"))
	h.state(long.Instance.ID, v1.Stopping)
	if syscall.Kill(longServer[1], 0) != nil {
		t.Fatal("long-grace descendant not live")
	}
	short := start("short", "0s")
	shortServer := fixtureNumbers(t, filepath.Join(h.project, "short-server-pids"))
	shortJob := fixtureNumbers(t, filepath.Join(h.project, "short-job-pids"))
	var stopped chan error
	if action == "shutdown" {
		stopped = make(chan error, 1)
		go func() { _, err := h.cli.Stop(context.Background()); stopped <- err }()
	} else {
		h.state(short.Instance.ID, v1.Stopping, v1.Cancelled)
	}
	started := time.Now()
	deadline := started.Add(time.Second)
	serverErr, jobErr := syscall.Kill(shortServer[1], 0), syscall.Kill(shortJob[0], 0)
	// The two component owners stop independently; observing one exit does not
	// imply the other has exited within this same observation budget.
	for time.Now().Before(deadline) && (serverErr != syscall.ESRCH || jobErr != syscall.ESRCH) {
		time.Sleep(20 * time.Millisecond)
		serverErr, jobErr = syscall.Kill(shortServer[1], 0), syscall.Kill(shortJob[0], 0)
	}
	if serverErr != syscall.ESRCH || jobErr != syscall.ESRCH {
		h.preserveFailureEvidence = true
		t.Fatalf("independent short owner still running behind long cleanup: server=%v job=%v elapsed=%s deadline=%s remaining=%s", serverErr, jobErr, time.Since(started), deadline.UTC().Format(time.RFC3339Nano), time.Until(deadline))
	}
	if syscall.Kill(longServer[1], 0) != nil {
		t.Fatal("long grace finished before independence assertion")
	}
	if action == "shutdown" {
		if err := <-stopped; err != nil {
			t.Fatal(err)
		}
		if err := h.process.Wait(); err != nil {
			t.Fatal(err)
		}
		h.waited = true
	} else {
		h.state(short.Instance.ID, v1.Cancelled)
		h.state(long.Instance.ID, v1.Cancelled)
	}
	h.absent()
	t.Log("long grace4s and unlimited jobs; short owner independently cancelled during long cleanup via", action, "all recorded process/groups absent")
}
