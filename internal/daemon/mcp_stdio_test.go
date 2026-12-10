//go:build darwin || linux

package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	v1 "github.com/octacian/backlot/api/v1"
	"github.com/octacian/backlot/internal/native"
	"github.com/octacian/backlot/internal/plan"
)

func runMCPStdioFixture(t *testing.T) {
	if os.Getenv("BLOCK_INIT") == "1" {
		var data [4096]byte
		if _, err := os.Stdin.Read(data[:]); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(os.Getenv("WITNESS"), []byte("initializing"), 0600); err != nil {
			t.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, os.Stdin)
		return
	}
	var calls, lists int
	s := mcp.NewServer(&mcp.Implementation{Name: "stdio-fixture", Version: "1"}, nil)
	s.AddReceivingMiddleware(func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			if method == "tools/list" {
				lists++
			}
			return next(ctx, method, req)
		}
	})
	s.AddTool(&mcp.Tool{Name: "echo", InputSchema: json.RawMessage(`{"type":"object","properties":{"n":{"maximum":1}}}`)}, func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		calls++
		if strings.Contains(string(req.Params.Arguments), "pending") {
			if err := os.WriteFile(os.Getenv("WITNESS"), []byte("pending"), 0600); err != nil {
				return nil, err
			}
			<-ctx.Done()
			return nil, ctx.Err()
		}
		meta := mcp.Meta{"pid": os.Getpid(), "calls": calls, "lists": lists}
		if endpoint := os.Getenv("SHARED_ENDPOINT"); endpoint != "" {
			request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
			if err != nil {
				return nil, err
			}
			response, err := (&http.Client{Timeout: 10 * time.Second}).Do(request)
			if err != nil {
				return nil, err
			}
			defer func() { _ = response.Body.Close() }()
			body, err := io.ReadAll(response.Body)
			if err != nil || response.StatusCode != http.StatusOK {
				return nil, fmt.Errorf("shared service response %d: %v", response.StatusCode, err)
			}
			meta["shared"], meta["endpoint"] = string(body), endpoint
		}
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: string(req.Params.Arguments)}}, Meta: meta}, nil
	})
	if err := s.Run(context.Background(), &mcp.IOTransport{Reader: os.Stdin, Writer: os.Stdout}); err != nil {
		t.Fatal(err)
	}
}

// TestMCPStdioOwnership protects lazy launch, caller-private process/session
// state, raw forwarding, protocol privacy and cleanup at both owner boundaries.
func TestMCPStdioOwnership(t *testing.T) {
	binary := buildFixtureBinary(t, t.TempDir(), "../../cmd/backlot")
	h := newNativeHarness(t, binary)
	c := h.manifest.Components["server"]
	c.Kind = v1.MCPStdio
	c.Readiness = nil
	c.Ports = nil
	c.MCP = nil
	c.Command.Args = v1.StringArguments("-test.run=TestNativeFixtureProcess", "--", "mcp-stdio")
	witness := filepath.Join(h.project, "pending")
	c.Environment.Assign["WITNESS"] = v1.Value{Literal: &witness}
	h.manifest.Components = map[string]v1.Component{"server": c}
	h.manifest.Scenes = map[string]v1.Scene{"dev": h.manifest.Scenes["dev"]}
	h.write()
	first := h.run("dev")
	h.state(first.Instance.ID, v1.RuntimeReady)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	connect := func() *mcp.ClientSession {
		t.Helper()
		stream, err := h.cli.ConnectMCP(ctx, v1.MCPBinding{APIVersion: v1.Version, CWD: h.project})
		if err != nil {
			t.Fatal(err)
		}
		session, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil).Connect(ctx, &mcp.IOTransport{Reader: stream, Writer: stream}, nil)
		if err != nil {
			_ = stream.Close()
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = session.Close() })
		return session
	}
	a, b := connect(), connect()
	invoke := func(session *mcp.ClientSession) *mcp.CallToolResult {
		t.Helper()
		result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "call", Arguments: map[string]any{"server": "dev/server/stdio", "tool": "echo", "arguments": json.RawMessage(`{"n":9007199254740993,"value":"private-stdio-canary"}`)}})
		if err != nil || result.IsError {
			t.Fatalf("call: %+v %v", result, err)
		}
		return result
	}
	// An unstarted configured backend has no native output file or protocol child.
	discovery, err := a.CallTool(ctx, &mcp.CallToolParams{Name: "discover", Arguments: map[string]any{}})
	if err != nil || discovery.IsError {
		t.Fatalf("discover: %+v %v", discovery, err)
	}
	logs, err := filepath.Glob(filepath.Join(h.dir, "logs", "*output.ndjson"))
	if err != nil || len(logs) != 0 {
		t.Fatalf("discovery executed backend: %v %v", logs, err)
	}
	one, two := invoke(a), invoke(b)
	for _, result := range []*mcp.CallToolResult{one, two} {
		if fmt.Sprint(result.Meta["calls"]) != "1" || fmt.Sprint(result.Meta["lists"]) != "0" || result.Content[0].(*mcp.TextContent).Text != `{"n":9007199254740993,"value":"private-stdio-canary"}` {
			t.Fatalf("private/raw state: %+v", result)
		}
	}
	if fmt.Sprint(one.Meta["pid"]) == fmt.Sprint(two.Meta["pid"]) {
		t.Fatal("callers share a backend process")
	}
	pid := func(r *mcp.CallToolResult) int { return int(r.Meta["pid"].(float64)) }
	gone := func(pid int) {
		t.Helper()
		ticker := time.NewTicker(10 * time.Millisecond)
		defer ticker.Stop()
		for {
			if errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) {
				return
			}
			select {
			case <-ctx.Done():
				t.Fatal("protocol child survived cleanup", pid)
			case <-ticker.C:
			}
		}
	}
	authorities := h.guardianCapabilities(first.Instance.ID)
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	gone(pid(one))
	gone(authorities[0].PID)
	if next := invoke(b); fmt.Sprint(next.Meta["calls"]) != "2" {
		t.Fatal("disconnect disturbed other caller", next)
	}
	pending := make(chan error, 1)
	go func() {
		_, err := b.CallTool(ctx, &mcp.CallToolParams{Name: "call", Arguments: map[string]any{"server": "dev/server/stdio", "tool": "echo", "arguments": map[string]any{"value": "pending"}}})
		pending <- err
	}()
	ticker := time.NewTicker(10 * time.Millisecond)
	for {
		if _, err := os.Stat(witness); err == nil {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal("pending call never entered backend")
		case <-ticker.C:
		}
	}
	ticker.Stop()
	if _, err := h.cli.StopExecution(ctx, first.Instance.ID); err != nil {
		t.Fatal(err)
	}
	gone(pid(two))
	for _, authority := range authorities {
		gone(authority.PID)
	}
	select {
	case <-pending:
	case <-ctx.Done():
		t.Fatal("scene stop did not interrupt protocol call")
	}
	logs, err = filepath.Glob(filepath.Join(h.dir, "logs", "*output.ndjson"))
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range logs {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(data), "private-stdio-canary") {
			t.Fatal("protocol leaked to logs")
		}
	}
	final := h.state(first.Instance.ID, v1.Stopped)
	data, _ := json.Marshal(final)
	if strings.Contains(string(data), "private-stdio-canary") {
		t.Fatal("protocol leaked to snapshot")
	}
	// Retained guardian identities remain sufficient after daemon loss.
	restarted := h.run("dev")
	h.state(restarted.Instance.ID, v1.RuntimeReady)
	crashed := connect()
	child := invoke(crashed)
	if err := h.process.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = h.process.Wait()
	h.waited = true
	h.start()
	h.state(restarted.Instance.ID, v1.Interrupted)
	gone(pid(child))
	// A scene stop also owns a child still waiting for its initialization reply.
	if err := os.Remove(witness); err != nil {
		t.Fatal(err)
	}
	block := "1"
	c.Environment.Assign["BLOCK_INIT"] = v1.Value{Literal: &block}
	h.manifest.Components["server"] = c
	h.write()
	blockedScene := h.run("dev")
	h.state(blockedScene.Instance.ID, v1.RuntimeReady)
	blocked := connect()
	initializing := make(chan error, 1)
	go func() {
		_, err := blocked.CallTool(ctx, &mcp.CallToolParams{Name: "describe", Arguments: map[string]any{"server": "dev/server/stdio", "tool": "echo"}})
		initializing <- err
	}()
	ticker = time.NewTicker(10 * time.Millisecond)
	for {
		if _, err := os.Stat(witness); err == nil {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal("initialization never entered backend")
		case <-ticker.C:
		}
	}
	ticker.Stop()
	if _, err := h.cli.StopExecution(ctx, blockedScene.Instance.ID); err != nil {
		t.Fatal(err)
	}
	select {
	case <-initializing:
	case <-ctx.Done():
		t.Fatal("scene stop did not cancel initialization")
	}

}

// TestMCPStdioSharedService exercises consumer-owned request coordination through
// two caller-private adapters, without making the service itself an MCP backend.
func TestMCPStdioSharedService(t *testing.T) {
	binary := buildFixtureBinary(t, t.TempDir(), "../../cmd/backlot")
	h := newNativeHarness(t, binary)
	server := h.manifest.Components["server"]
	server.Command.Args = v1.StringArguments("-test.run=TestNativeFixtureProcess", "--", "mcp")
	port := v1.Value{Ref: &v1.Reference{Kind: "service", Name: "server", Field: "port", Port: "http"}}
	host := fixtureRef("service", "server", "host")
	readyURL := composeFormat("http://%s:%s/shared-ready", host, port)
	server.Readiness = &v1.Probe{Kind: "http", Target: &readyURL, Timeout: "30s"}
	h.manifest.Components["server"] = server
	adapter := v1.Component{Kind: v1.MCPStdio, Runtime: v1.Native,
		Command:   &v1.Command{Tool: "fixture", Args: v1.StringArguments("-test.run=TestNativeFixtureProcess", "--", "mcp-stdio")},
		DependsOn: []v1.Dependency{{Component: "server", Condition: v1.Ready}},
		Environment: v1.Environment{Assign: map[string]v1.Value{
			"BACKLOT_NATIVE_FIXTURE": fixtureLiteral("1"), "GORACE": fixtureLiteral("atexit_sleep_ms=0"),
			"SHARED_ENDPOINT": composeFormat("http://%s:%s/shared", host, port),
		}},
	}
	h.manifest.Components["adapter"] = adapter
	scene := h.manifest.Scenes["dev"]
	scene.Components = []string{"adapter", "server"} // Dependency ordering must override declaration order.
	h.manifest.Scenes = map[string]v1.Scene{"dev": scene}
	h.write()
	first := h.run("dev")
	ready := h.state(first.Instance.ID, v1.RuntimeReady)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	connect := func() *mcp.ClientSession {
		t.Helper()
		stream, err := h.cli.ConnectMCP(ctx, v1.MCPBinding{APIVersion: v1.Version, CWD: h.project})
		if err != nil {
			t.Fatal(err)
		}
		session, err := mcp.NewClient(&mcp.Implementation{Name: "shared-test", Version: "1"}, nil).Connect(ctx, &mcp.IOTransport{Reader: stream, Writer: stream}, nil)
		if err != nil {
			_ = stream.Close()
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = session.Close() })
		return session
	}
	invoke := func(session *mcp.ClientSession, localCalls, sharedCalls int) (int, int) {
		t.Helper()
		result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "call", Arguments: map[string]any{"server": "dev/adapter/stdio", "tool": "echo", "arguments": map[string]any{}}})
		if err != nil || result.IsError {
			t.Fatalf("adapter call: %+v %v", result, err)
		}
		endpoint := fmt.Sprintf("http://127.0.0.1:%d/shared", ready.Instance.Execution.Ports["port"])
		if result.Meta["endpoint"] != endpoint || fmt.Sprint(result.Meta["calls"]) != fmt.Sprint(localCalls) {
			t.Fatalf("injected endpoint/caller state: %+v", result.Meta)
		}
		var servicePID, calls int
		if _, err := fmt.Sscanf(fmt.Sprint(result.Meta["shared"]), "%d:%d", &servicePID, &calls); err != nil || servicePID <= 0 || calls != sharedCalls {
			t.Fatalf("shared service identity/state: %+v %v", result.Meta, err)
		}
		return int(result.Meta["pid"].(float64)), servicePID
	}
	a, b := connect(), connect()
	pidA, serviceA := invoke(a, 1, 1)
	pidB, serviceB := invoke(b, 1, 2)
	if pidA == pidB || serviceA != serviceB || pidA == serviceA || pidB == serviceA {
		t.Fatalf("caller-private adapters/shared service: %d %d %d %d", pidA, pidB, serviceA, serviceB)
	}
	gone := func(pid int) {
		t.Helper()
		ticker := time.NewTicker(10 * time.Millisecond)
		defer ticker.Stop()
		for {
			if errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) {
				return
			}
			select {
			case <-ctx.Done():
				t.Fatal("owned process survived cleanup", pid)
			case <-ticker.C:
			}
		}
	}
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	gone(pidA)
	if pid, service := invoke(b, 2, 3); pid != pidB || service != serviceA {
		t.Fatal("caller disconnect replaced another adapter or shared service")
	}
	if _, err := h.cli.StopExecution(ctx, first.Instance.ID); err != nil {
		t.Fatal(err)
	}
	h.state(first.Instance.ID, v1.Stopped)
	gone(pidB)
	gone(serviceA)
	result, err := b.CallTool(ctx, &mcp.CallToolParams{Name: "call", Arguments: map[string]any{"server": "dev/adapter/stdio", "tool": "echo", "arguments": map[string]any{}}})
	if err == nil && !result.IsError {
		t.Fatal("stopped scene accepted an adapter call")
	}
}

// Cancellation is held past durable guardian creation, so rollback cannot pass
// vacuously by cancelling before allocation or by waiting for scene teardown.
func TestMCPStdioCancelledActivationReleasesGuardian(t *testing.T) {
	project := filepath.Join(shortTemp(t), "project")
	if err := os.Symlink(shortTemp(t), project); err != nil {
		t.Fatal(err)
	}
	config := writeFixture(t, project)
	source, err := plan.Locate(project)
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := plan.Prepare(source, v1.PlanRequest{ProjectPath: project, ConfigPath: config, Scene: "dev"})
	if err != nil {
		t.Fatal(err)
	}
	identity, err := captureSource(source)
	if err != nil {
		t.Fatal(err)
	}
	state, err := openStore(shortTemp(t))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = state.db.Close() }()
	accepted, _, err := state.begin(snapshot, identity.checkout, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	id := accepted.Instance.ID
	if err := state.effect(id, snapshot); err != nil {
		t.Fatal(err)
	}
	if _, err := state.complete(id); err != nil {
		t.Fatal(err)
	}
	result := &v1.ExecutionResult{Attempt: newID(), Components: []v1.ComponentResult{{Name: "tools", Status: "available"}}}
	if err := state.saveRuntime(id, runtimeRecord{Attempt: result.Attempt}); err != nil {
		t.Fatal(err)
	}
	if _, err := state.execution(id, v1.Starting, result); err != nil {
		t.Fatal(err)
	}
	instance, err := state.execution(id, v1.RuntimeReady, result)
	if err != nil {
		t.Fatal(err)
	}
	entry := &execution{attempt: result.Attempt, source: identity, done: make(chan struct{}), grace: time.Second}
	svc := &service{directory: state.directory, store: state, executions: map[string]*execution{id: entry}}
	router := &mcpRouter{ctx: context.Background(), service: svc, backends: map[string]*mcpBackend{}}
	directory, err := plan.WorkingDirectory(source.ProjectPath, "")
	if err != nil {
		t.Fatal(err)
	}
	destination := mcpDestination{id: "dev/tools/stdio", instance: instance, entry: entry, component: v1.PlannedComponent{Name: "tools", Kind: v1.MCPStdio, Runtime: v1.Native, Executable: "/bin/sh", Command: &v1.Command{Tool: "sh"}, WorkingDirectory: directory}}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	entry.mu.Lock()
	release := sync.OnceFunc(entry.mu.Unlock)
	done := make(chan struct{})
	var launchErr error
	go func() { defer close(done); _, launchErr = router.stdioBackend(ctx, destination) }()
	defer func() {
		cancel()
		release()
		<-done
		for _, group := range entry.groups {
			if err := group.Stop(time.Second); err != nil {
				t.Error(err)
			}
		}
	}()
	budget, finish := context.WithTimeout(context.Background(), 15*time.Second)
	defer finish()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		journal, err := state.runtime(id)
		if err != nil {
			t.Fatal(err)
		}
		if len(journal.Groups) == 1 {
			break
		}
		select {
		case <-budget.Done():
			t.Fatal("guardian creation was not journaled")
		case <-ticker.C:
		}
	}
	cancel()
	release()
	select {
	case <-done:
	case <-budget.Done():
		t.Fatal("cancelled activation did not join")
	}
	if !errors.Is(launchErr, context.Canceled) {
		t.Fatalf("activation error: %v", launchErr)
	}
	if len(entry.groups) != 1 || entry.groups[0].Alive() {
		t.Fatal("cancelled lazy activation retained its guardian")
	}
	current, err := state.inspect(id)
	if err != nil || current.Status != v1.RuntimeReady {
		t.Fatalf("rollback changed scene lifetime: %+v %v", current, err)
	}
	journal, err := state.runtime(id)
	if err != nil || len(journal.Groups) != 1 {
		t.Fatalf("rollback discarded durable cleanup identity: %+v %v", journal, err)
	}
}

// TestMCPProtocolRootExitClosesOutput guards descriptor ownership: the live
// anchor must not keep an exited protocol root's output pipe open.
func TestMCPProtocolRootExitClosesOutput(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	log, err := os.CreateTemp(t.TempDir(), "protocol-log")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = log.Close() }()
	input, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = input.Close(); _ = writer.Close() }()
	reader, output, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = reader.Close(); _ = output.Close() }()
	storage, releaseStorage := testAuthorityStorage(t)
	group, err := native.StartProtocol(self, log, input, output, "protocol", strings.Repeat("a", 64), storage)
	if group != nil {
		t.Cleanup(func() {
			if err := group.Stop(0); err != nil {
				t.Error("protocol cleanup; authority preserved", err)
				return
			}
			releaseStorage()
		})
	}
	if err != nil {
		t.Fatal(err)
	}
	_ = input.Close()
	_ = output.Close()
	_ = writer.Close()
	if err := group.Activate(native.Spec{Protocol: true, Executable: "/usr/bin/true", Directory: t.TempDir(), Component: "protocol", Attempt: strings.Repeat("a", 64)}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	result, err := group.Wait(ctx)
	if err != nil || !result.Known || result.Code != 0 {
		t.Fatalf("protocol root exit: %+v %v", result, err)
	}
	if !group.Alive() || syscall.Kill(group.PGID(), 0) != nil {
		t.Fatal("protocol fixture lost its live anchor")
	}
	if err := reader.SetReadDeadline(time.Now().Add(15 * time.Second)); err != nil {
		t.Fatal(err)
	}
	var data [1]byte
	if n, err := reader.Read(data[:]); n != 0 || !errors.Is(err, io.EOF) {
		t.Fatalf("exited protocol root did not produce EOF with anchor alive: n=%d err=%v", n, err)
	}
	if !group.Alive() {
		t.Fatal("EOF depended on guardian shutdown")
	}
}
