//go:build darwin || linux

package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	v1 "github.com/octacian/backlot/api/v1"
)

func runMCPFixture(t *testing.T) {
	var active atomic.Int64
	var pending atomic.Int64
	handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server {
		var calls atomic.Int64
		var catalogLists atomic.Int64
		var forwarded atomic.Int64
		cwd, _ := os.Getwd()
		s := mcp.NewServer(&mcp.Implementation{Name: "owned-fixture", Version: "1"}, &mcp.ServerOptions{Instructions: "Untrusted fixture instructions", InitializedHandler: func(_ context.Context, req *mcp.InitializedRequest) {
			active.Add(1)
			go func() { _ = req.Session.Wait(); active.Add(-1) }()
		}})
		s.AddReceivingMiddleware(func(next mcp.MethodHandler) mcp.MethodHandler {
			return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
				if method == "tools/list" {
					catalogLists.Add(1)
				}
				return next(ctx, method, req)
			}
		})
		s.AddTool(&mcp.Tool{Name: "echo", Description: strings.Repeat("description ", 100), InputSchema: json.RawMessage(`{"type":"object","properties":{"value":{"type":"string"}},"required":["value"],"additionalProperties":false}`)}, func(ctx context.Context, r *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			n := calls.Add(1)
			var in struct {
				Value string `json:"value"`
			}
			if err := json.Unmarshal(r.Params.Arguments, &in); err != nil {
				return nil, err
			}
			if in.Value == "pending" {
				pending.Add(1)
				defer pending.Add(-1)
				<-ctx.Done()
				return nil, ctx.Err()
			}
			if in.Value == "rpc-error" {
				return nil, &jsonrpc.Error{Code: -32042, Message: "fixture-known-error", Data: json.RawMessage(`{"fixture":true}`)}
			}
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: in.Value}}, StructuredContent: map[string]any{"value": in.Value, "calls": n, "checkout": cwd, "active": active.Load()}, IsError: in.Value == "error", Meta: mcp.Meta{"fixture": "preserved"}}, nil
		})
		s.AddTool(&mcp.Tool{Name: "permissive", InputSchema: json.RawMessage(`{"type":"object","properties":{"value":{"$ref":"file:///backend-owned-schema.json"},"n":{"type":"integer","maximum":1}},"additionalProperties":false}`)}, func(_ context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: string(req.Params.Arguments)}}, Meta: mcp.Meta{"catalog_lists": catalogLists.Load(), "forwarded": forwarded.Add(1)}}, nil
		})
		return s
	}, nil)
	listener, err := net.Listen("tcp", "127.0.0.1:"+os.Getenv("PORT"))
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	// The shared-service fixture rejects adapter calls until its readiness probe
	// has succeeded, independently of MCP initialization or caller-local state.
	var sharedReady atomic.Bool
	var sharedCalls atomic.Int64
	mux.HandleFunc("/shared-ready", func(http.ResponseWriter, *http.Request) { sharedReady.Store(true) })
	mux.HandleFunc("/shared", func(w http.ResponseWriter, _ *http.Request) {
		if !sharedReady.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		_, _ = fmt.Fprintf(w, "%d:%d", os.Getpid(), sharedCalls.Add(1))
	})
	mux.Handle("/mcp", handler)
	mux.HandleFunc("/pending-status", func(w http.ResponseWriter, _ *http.Request) { _, _ = fmt.Fprint(w, pending.Load()) })
	mux.HandleFunc("/release-listener", func(w http.ResponseWriter, _ *http.Request) {
		if err := listener.Close(); err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusOK)
	})
	server := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	stopped := make(chan error, 1)
	go func() { <-ctx.Done(); stopped <- server.Close() }()
	serveErr := server.Serve(listener)
	if serveErr != nil && !errors.Is(serveErr, net.ErrClosed) && !errors.Is(serveErr, http.ErrServerClosed) {
		stop()
	}
	// Releasing the listener deliberately leaves its service process alive. This
	// lets the router distinguish a foreign listener from a stopped scene.
	if err := <-stopped; err != nil {
		t.Error(err)
	}
	if serveErr != nil && !errors.Is(serveErr, net.ErrClosed) && !errors.Is(serveErr, http.ErrServerClosed) {
		t.Fatal(serveErr)
	}
}

// TestMCPDeferredBinding exercises the agent-facing CLI protocol, including the
// distinction between an empty project and an ambiguous project at admission.
func TestMCPDeferredBinding(t *testing.T) {
	binary := buildFixtureBinary(t, t.TempDir(), "../../cmd/backlot")
	h := newNativeHarness(t, binary)
	manifestPath := filepath.Join(h.project, "backlot.json")
	if err := os.Remove(manifestPath); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	var stderr bytes.Buffer
	command := exec.Command(binary, "mcp", "--state-dir", h.dir)
	command.Dir, command.Stderr = h.project, &stderr
	session, err := mcp.NewClient(&mcp.Implementation{Name: "agent-host", Version: "1"}, nil).Connect(ctx, &mcp.CommandTransport{Command: command}, nil)
	if err != nil {
		t.Fatal("manifest-free CLI handshake failed", err)
	}
	t.Cleanup(func() { _ = session.Close() })
	result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "discover", Arguments: map[string]any{}})
	if err != nil || result.IsError {
		t.Fatalf("empty discovery: %+v %v", result, err)
	}
	raw, err := json.Marshal(result.StructuredContent)
	if err != nil || string(raw) != `{"items":[]}` {
		t.Fatalf("empty backend report: %s %v", raw, err)
	}
	result, err = session.CallTool(ctx, &mcp.CallToolParams{Name: "describe", Arguments: mcpSelection{Server: "dev/server/primary", Tool: "echo"}})
	if err == nil && !result.IsError {
		t.Fatal("empty session accepted a backend selection")
	}
	component := h.manifest.Components["server"]
	component.Command.Args = v1.StringArguments("-test.run=TestNativeFixtureProcess", "--", "mcp")
	component.MCP = map[string]v1.MCPEndpoint{"primary": {Port: "http", Path: "/mcp"}}
	h.manifest.Components["server"] = component
	h.write()
	first := h.run("dev")
	h.state(first.Instance.ID, v1.RuntimeReady)
	result, err = session.CallTool(ctx, &mcp.CallToolParams{Name: "discover", Arguments: map[string]any{}})
	if err != nil || result.IsError {
		t.Fatalf("later discovery: %+v %v", result, err)
	}
	raw, _ = json.Marshal(result.StructuredContent)
	var page mcpDiscovery
	if err := json.Unmarshal(raw, &page); err != nil || len(page.Items) != 1 || page.Items[0].ID != "dev/server/primary" {
		t.Fatalf("new scene not discovered on original connection: %s %v", raw, err)
	}
	if err := os.Remove(manifestPath); err != nil {
		t.Fatal(err)
	}
	result, err = session.CallTool(ctx, &mcp.CallToolParams{Name: "call", Arguments: mcpInvocation{Server: "dev/server/primary", Tool: "echo", Arguments: json.RawMessage(`{"value":"bound-after-deletion"}`)}})
	if err != nil || result.IsError || result.Content[0].(*mcp.TextContent).Text != "bound-after-deletion" {
		t.Fatalf("manifest deletion lost permanent binding: %+v %v", result, err)
	}
	if err := session.Close(); err != nil {
		t.Fatal(err)
	}
	if stderr.Len() != 0 {
		t.Fatalf("empty session emitted diagnostic: %s", stderr.String())
	}
	h.write()
	if err := os.WriteFile(filepath.Join(h.project, "backlot.yaml"), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	_, err = h.cli.ConnectMCP(ctx, v1.MCPBinding{APIVersion: v1.Version, CWD: h.project})
	var failure *v1.PlanError
	if !errors.As(err, &failure) || failure.Code != "discovery" {
		t.Fatalf("ambiguous discovery was not rejected: %v", err)
	}
	rejected := exec.Command(binary, "mcp", "--state-dir", h.dir)
	rejected.Dir = h.project
	unexpected, err := mcp.NewClient(&mcp.Implementation{Name: "agent-host", Version: "1"}, nil).Connect(ctx, &mcp.CommandTransport{Command: rejected}, nil)
	if err == nil {
		_ = unexpected.Close()
		t.Fatal("ambiguous CLI handshake succeeded")
	}
}

func TestMCPBindingTransition(t *testing.T) {
	s, root, _ := sceneFixture(t)
	root, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "backlot.json")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(t.TempDir(), "launch")
	if err := os.Symlink(root, alias); err != nil {
		t.Fatal(err)
	}
	router, err := s.bindMCP(v1.MCPBinding{APIVersion: v1.Version, CWD: alias})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(alias); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(t.TempDir(), alias); err != nil {
		t.Fatal(err)
	}
	// A replacement at the same path cannot acquire the original session.
	anchor := filepath.Join(root, "anchor")
	if err := os.Mkdir(anchor, 0700); err != nil {
		t.Fatal(err)
	}
	other, err := s.bindMCP(v1.MCPBinding{APIVersion: v1.Version, CWD: anchor})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(anchor, anchor+"-original"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(anchor, 0700); err != nil {
		t.Fatal(err)
	}
	if _, _, err := other.binding(); err == nil {
		t.Fatal("replaced launch directory acquired binding")
	}
	if err := os.Remove(anchor); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(anchor+"-original", anchor); err != nil {
		t.Fatal(err)
	}
	if _, _, err := other.binding(); err == nil {
		t.Fatal("replacement symlink acquired binding through original inode")
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	ambiguous := filepath.Join(root, "backlot.yaml")
	if err := os.WriteFile(ambiguous, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := router.binding(); err == nil {
		t.Fatal("late ambiguity treated as absence")
	}
	if err := os.Remove(ambiguous); err != nil {
		t.Fatal(err)
	}
	var workers sync.WaitGroup
	for range 8 {
		workers.Go(func() {
			project, checkout, err := router.binding()
			if err != nil || project != root || checkout.Path != root || checkout.ID == "" {
				t.Errorf("inconsistent first binding: %q %+v %v", project, checkout, err)
			}
		})
	}
	workers.Wait()
}

// TestMCPStreamIsolation guards the private stream, selected schema/result contract,
// checkout isolation and scene lifecycle using the real daemon and owned services.
func TestMCPStreamIsolation(t *testing.T) {
	binary := buildFixtureBinary(t, t.TempDir(), "../../cmd/backlot")
	h := newNativeHarness(t, binary)
	component := h.manifest.Components["server"]
	component.Command.Args = v1.StringArguments("-test.run=TestNativeFixtureProcess", "--", "mcp")
	component.MCP = map[string]v1.MCPEndpoint{"primary": {Port: "http", Path: "/mcp"}, "secondary": {Port: "http", Path: "/mcp"}}
	h.manifest.Components["server"] = component
	h.write()
	first := h.run("dev")
	h.state(first.Instance.ID, v1.RuntimeReady)
	// A second recorded checkout uses the same scene/component identity. Its
	// existence must neither add ambiguity nor let the bound caller select it.
	other := filepath.Join(filepath.Dir(h.project), "other")
	otherDirectory := other + "-directory"
	if err := os.Mkdir(otherDirectory, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(otherDirectory, other); err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(h.manifest)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(other, "backlot.json"), data, 0600); err != nil {
		t.Fatal(err)
	}
	otherRequest := h.request("dev")
	otherRequest.Plan.ProjectPath = other
	second, err := h.cli.Run(context.Background(), otherRequest)
	if err != nil {
		t.Fatal(err)
	}
	h.state(second.Instance.ID, v1.RuntimeReady)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	connect := func(cwd string) *mcp.ClientSession {
		t.Helper()
		stream, err := h.cli.ConnectMCP(ctx, v1.MCPBinding{APIVersion: v1.Version, CWD: cwd})
		if err != nil {
			t.Fatal(err)
		}
		session, err := mcp.NewClient(&mcp.Implementation{Name: "contract-test", Version: "1"}, nil).Connect(ctx, &mcp.IOTransport{Reader: stream, Writer: stream}, &mcp.ClientSessionOptions{ProtocolVersion: "2025-11-25"})
		if err != nil {
			_ = stream.Close()
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = session.Close() })
		return session
	}
	a, b := connect(h.project), connect(h.project)
	peer := connect(other)
	call := func(session *mcp.ClientSession, name string, args any) *mcp.CallToolResult {
		t.Helper()
		result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	discovery := call(a, "discover", map[string]any{"limit": 1})
	raw, _ := json.Marshal(discovery.StructuredContent)
	var page mcpDiscovery
	if err := json.Unmarshal(raw, &page); err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 1 || page.Items[0].ID != "dev/server/primary" || page.NextAfter != "dev/server/primary" {
		t.Fatalf("server pagination: %s", raw)
	}
	discovery = call(a, "discover", map[string]any{"after": page.NextAfter})
	raw, _ = json.Marshal(discovery.StructuredContent)
	if err := json.Unmarshal(raw, &page); err != nil || len(page.Items) != 1 || page.Items[0].ID != "dev/server/secondary" {
		t.Fatalf("second endpoint: %s %v", raw, err)
	}
	discovery = call(a, "discover", map[string]any{"server": "dev/server/primary", "filter": "echo"})
	raw, _ = json.Marshal(discovery.StructuredContent)
	if strings.Contains(string(raw), "inputSchema") || len(raw) > 1024 || !strings.Contains(string(raw), "echo") {
		t.Fatalf("unbounded or eager discovery: %s", raw)
	}
	describe := call(a, "describe", mcpSelection{Server: "dev/server/primary", Tool: "echo"})
	raw, _ = json.Marshal(describe.StructuredContent)
	if !strings.Contains(string(raw), "inputSchema") || !strings.Contains(string(raw), "Untrusted fixture instructions") {
		t.Fatalf("missing selected contract: %s", raw)
	}
	invocation := func(session *mcp.ClientSession, value string) *mcp.CallToolResult {
		return call(session, "call", map[string]any{"server": "dev/server/primary", "tool": "echo", "arguments": map[string]any{"value": value}})
	}
	result := invocation(a, "private-mcp-canary")
	if result.IsError || result.Meta["fixture"] != "preserved" || fmt.Sprint(result.StructuredContent.(map[string]any)["calls"]) != "1" || result.Content[0].(*mcp.TextContent).Text != "private-mcp-canary" {
		t.Fatalf("backend result changed: %+v", result)
	}
	peerResult := invocation(peer, "peer-positive")
	// Checkout aliases, including macOS /tmp, can differ from the backend's
	// canonical cwd. Compare directory identity while retaining the peer boundary.
	assertCheckout := func(result *mcp.CallToolResult, expected string) {
		t.Helper()
		observed, ok := result.StructuredContent.(map[string]any)["checkout"].(string)
		if !ok {
			t.Fatal("backend omitted checkout witness")
		}
		observedInfo, err := os.Stat(observed)
		if err != nil {
			t.Fatal(err)
		}
		expectedInfo, err := os.Stat(expected)
		if err != nil {
			t.Fatal(err)
		}
		if !os.SameFile(observedInfo, expectedInfo) {
			t.Fatalf("caller crossed checkout boundary: observed %q, expected %q", observed, expected)
		}
	}
	assertCheckout(peerResult, other)
	assertCheckout(result, h.project)
	isolated := invocation(b, "error")
	if !isolated.IsError || fmt.Sprint(isolated.StructuredContent.(map[string]any)["calls"]) != "1" {
		t.Fatalf("sessions or error results changed: %+v", isolated)
	}
	// Calls need no catalog preflight: even a permissive/dynamic backend owns
	// tool availability and arguments that differ from its advertised schema.
	rawClient := connect(h.project)
	_, err = rawClient.CallTool(ctx, &mcp.CallToolParams{Name: "call", Arguments: map[string]any{"server": "dev/server/primary", "tool": "permissive", "arguments": json.RawMessage(`[]`)}})
	if err == nil {
		t.Fatal("router accepted a non-object arguments envelope")
	}
	rawArguments := json.RawMessage(`{"value":42,"n":9007199254740993}`)
	forwarded := call(rawClient, "call", map[string]any{"server": "dev/server/primary", "tool": "permissive", "arguments": rawArguments})
	if forwarded.IsError || forwarded.Content[0].(*mcp.TextContent).Text != string(rawArguments) || fmt.Sprint(forwarded.Meta["forwarded"]) != "1" || fmt.Sprint(forwarded.Meta["catalog_lists"]) != "0" {
		t.Fatalf("router changed or preflighted backend arguments: %+v", forwarded)
	}
	_, err = rawClient.CallTool(ctx, &mcp.CallToolParams{Name: "call", Arguments: map[string]any{"server": "dev/server/primary", "tool": "missing", "arguments": map[string]any{}}})
	var unknown *jsonrpc.Error
	if !errors.As(err, &unknown) || unknown.Code != jsonrpc.CodeInvalidParams {
		t.Fatalf("backend tool-availability error changed: %v", err)
	}
	if err := rawClient.Close(); err != nil {
		t.Fatal(err)
	}
	_, err = a.CallTool(ctx, &mcp.CallToolParams{Name: "call", Arguments: map[string]any{"server": "dev/server/primary", "tool": "echo", "arguments": map[string]any{"value": "rpc-error"}}})
	var reply *jsonrpc.Error
	if !errors.As(err, &reply) || reply.Code != -32042 || reply.Message != "fixture-known-error" || !bytes.Equal(reply.Data, json.RawMessage(`{"fixture":true}`)) {
		t.Fatalf("backend RPC reply changed: %v", err)
	}
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	deadline := time.NewTimer(15 * time.Second)
	defer deadline.Stop()
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	for {
		observed := invocation(b, "disconnect-observation")
		if fmt.Sprint(observed.StructuredContent.(map[string]any)["active"]) == "1" {
			break
		}
		select {
		case <-deadline.C:
			t.Fatal("disconnect did not close backend session")
		case <-tick.C:
		}
	}
	currentScene := h.state(first.Instance.ID, v1.RuntimeReady)
	pendingScene := startMCPPendingCall(t, ctx, b, currentScene.Instance.Execution.Ports["port"])
	if _, err := h.cli.StopScene(ctx, v1.SceneRequest{APIVersion: v1.Version, Target: v1.SceneTarget{InstanceID: first.Instance.ID}}); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-pendingScene:
		if err == nil {
			t.Fatal("scene stop reported pending call success")
		}
	case <-time.After(15 * time.Second):
		t.Fatal("scene stop did not interrupt pending backend call")
	}
	first = h.run("dev")
	h.state(first.Instance.ID, v1.RuntimeReady)
	if result := invocation(b, "owned-after-scene-cancellation"); result.IsError {
		t.Fatal("new owned attempt unavailable", result)
	}
	// The service remains alive and eligible, but its allocated port now belongs
	// to the test process rather than the selected native service session.
	current := h.state(first.Instance.ID, v1.RuntimeReady)
	address := net.JoinHostPort("127.0.0.1", fmt.Sprint(current.Instance.Execution.Ports["port"]))
	release, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+address+"/release-listener", nil)
	if err != nil {
		t.Fatal(err)
	}
	released, err := http.DefaultClient.Do(release)
	if err != nil {
		t.Fatal(err)
	}
	_, readErr := io.Copy(io.Discard, released.Body)
	closeErr := released.Body.Close()
	if released.StatusCode != http.StatusOK || readErr != nil || closeErr != nil {
		t.Fatal("release fixture listener", released.StatusCode, readErr, closeErr)
	}
	foreign, err := net.Listen("tcp", address)
	if err != nil {
		t.Fatal(err)
	}
	var receipts atomic.Int64
	foreignServer := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { receipts.Add(1); w.WriteHeader(http.StatusForbidden) }), ReadHeaderTimeout: 5 * time.Second}
	served := make(chan error, 1)
	go func() { served <- foreignServer.Serve(foreign) }()
	t.Cleanup(func() {
		_ = foreignServer.Close()
		if err := <-served; !errors.Is(err, http.ErrServerClosed) {
			t.Error(err)
		}
	})
	_, err = b.CallTool(ctx, &mcp.CallToolParams{Name: "call", Arguments: map[string]any{"server": "dev/server/primary", "tool": "echo", "arguments": map[string]any{"value": "must-not-reach-foreign-listener"}}})
	if err == nil {
		t.Error("foreign listener was not rejected")
	}
	if got := receipts.Load(); got != 0 {
		t.Errorf("foreign backend received %d requests", got)
	}
	h.state(first.Instance.ID, v1.RuntimeReady)
	if err := foreignServer.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := h.cli.StopScene(ctx, v1.SceneRequest{APIVersion: v1.Version, Target: v1.SceneTarget{InstanceID: first.Instance.ID}}); err != nil {
		t.Fatal(err)
	}
	unavailable := call(b, "describe", mcpSelection{Server: "dev/server/primary", Tool: "echo"})
	if !unavailable.IsError {
		t.Fatal("stopped checkout routed to sibling checkout")
	}
	h.state(second.Instance.ID, v1.RuntimeReady)
	// Arguments and results must not leak into ordinary snapshots or daemon logs.
	snapshot, err := h.cli.Inspect(ctx, first.Instance.ID)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ = json.Marshal(snapshot)
	if strings.Contains(string(raw), "private-mcp-canary") {
		t.Fatal("MCP payload leaked into snapshot")
	}
	peerState := h.state(second.Instance.ID, v1.RuntimeReady)
	checkMCPIdleShutdown(t, ctx, h, peer, peerState.Instance.Execution.Ports["port"])
}

// checkMCPIdleShutdown keeps stdin open while the daemon disconnects. Protocol
// framing here is a single owned SDK initialization, not a second protocol stack.
func checkMCPIdleShutdown(t *testing.T, ctx context.Context, h *nativeHarness, pendingSession *mcp.ClientSession, port int) {
	t.Helper()
	cmd := exec.CommandContext(ctx, h.binary, "mcp", "--state-dir", h.dir)
	cmd.Dir = h.project
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	input, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	output, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	owner := &fixtureOwnerJoin{done: waitFixtureChild(cmd)}
	t.Cleanup(func() {
		_ = input.Close()
		if err := owner.join(15*time.Second, 5*time.Second, cmd.Process.Kill); err != nil {
			t.Error(err)
		}
	})
	if _, err := io.WriteString(input, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"idle-stdio-test","version":"1"}}}`+"\n"); err != nil {
		t.Fatal(err)
	}
	var response map[string]json.RawMessage
	if err := json.NewDecoder(output).Decode(&response); err != nil {
		t.Fatal(err)
	}
	if response["result"] == nil {
		t.Fatalf("MCP initialization failed: %s", response["error"])
	}
	pendingDone := startMCPPendingCall(t, ctx, pendingSession, port)
	h.close()
	select {
	case err := <-pendingDone:
		if err == nil {
			t.Fatal("interrupted pending call reported success")
		}
	case <-time.After(15 * time.Second):
		t.Fatal("daemon shutdown did not join pending backend call")
	}
	if err := owner.join(15*time.Second, 5*time.Second, cmd.Process.Kill); err != nil {
		t.Fatal("MCP command did not exit with idle stdin", err)
	}
	var exit *exec.ExitError
	if owner.waitErr != nil && (!errors.As(owner.waitErr, &exit) || exit.ExitCode() != 1) {
		t.Fatal(owner.waitErr, stderr.String())
	}
	if strings.Contains(stderr.String(), "DATA RACE") || strings.Contains(stderr.String(), "panic:") {
		t.Fatal(stderr.String())
	}
}

func TestMCPOwnerCancelsPendingHandler(t *testing.T) {
	svc := &service{ownerJoinWait: 200 * time.Millisecond}
	owner, finish, err := svc.beginMutation(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	router := &mcpRouter{ctx: owner}
	server := router.server()
	entered := make(chan struct{})
	release := make(chan struct{})
	server.AddTool(&mcp.Tool{Name: "pending", InputSchema: json.RawMessage(`{"type":"object"}`)}, func(ctx context.Context, _ *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		close(entered)
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-release:
			return &mcp.CallToolResult{}, nil
		}
	})
	front, back := mcp.NewInMemoryTransports()
	served := make(chan error, 1)
	go func() { defer finish(); served <- server.Run(owner, back) }()
	client, err := mcp.NewClient(&mcp.Implementation{Name: "pending-test", Version: "1"}, nil).Connect(context.Background(), front, nil)
	if err != nil {
		close(release)
		t.Fatal(err)
	}
	called := make(chan error, 1)
	go func() {
		_, err := client.CallTool(context.Background(), &mcp.CallToolParams{Name: "pending", Arguments: map[string]any{}})
		called <- err
	}()
	<-entered
	stopErr := svc.stopMutations()
	close(release)
	_ = client.Close()
	<-called
	<-served
	if stopErr != nil {
		t.Fatal("owner cancellation did not join pending handler", stopErr)
	}
}

func TestMCPHTTPBodyFollowsOwnerAndSceneCancellation(t *testing.T) {
	for _, boundary := range []string{"owner", "scene"} {
		t.Run(boundary, func(t *testing.T) {
			received := make(chan struct{})
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				w.WriteHeader(http.StatusOK)
				w.(http.Flusher).Flush()
				close(received)
				<-req.Context().Done()
			}))
			defer server.Close()
			owner, cancelOwner := context.WithCancel(context.Background())
			defer cancelOwner()
			scene, cancelScene := context.WithCancel(context.Background())
			defer cancelScene()
			base := http.DefaultTransport.(*http.Transport).Clone()
			defer base.CloseIdleConnections()
			client := &http.Client{Transport: &mcpHTTPTransport{base: base, owner: owner, scene: scene}}
			response, err := client.Post(server.URL, "application/json", strings.NewReader("{}"))
			if err != nil {
				t.Fatal(err)
			}
			<-received
			done := make(chan error, 1)
			go func() { _, err := io.Copy(io.Discard, response.Body); _ = response.Body.Close(); done <- err }()
			if boundary == "owner" {
				cancelOwner()
			} else {
				cancelScene()
			}
			select {
			case err := <-done:
				if err == nil {
					t.Fatal("cancelled body completed successfully")
				}
			case <-time.After(15 * time.Second):
				server.CloseClientConnections()
				_ = response.Body.Close()
				<-done
				t.Fatal("owner cancellation did not interrupt response body")
			}
		})
	}
}

// startMCPPendingCall observes a backend receipt before lifecycle cancellation.
func startMCPPendingCall(t *testing.T, ctx context.Context, pendingSession *mcp.ClientSession, port int) <-chan error {
	t.Helper()
	pendingDone := make(chan error, 1)
	go func() {
		_, err := pendingSession.CallTool(ctx, &mcp.CallToolParams{Name: "call", Arguments: map[string]any{"server": "dev/server/primary", "tool": "echo", "arguments": map[string]any{"value": "pending"}}})
		pendingDone <- err
	}()
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	for {
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("http://127.0.0.1:%d/pending-status", port), nil)
		if err != nil {
			t.Fatal(err)
		}
		response, err := http.DefaultClient.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(response.Body)
		_ = response.Body.Close()
		if err != nil {
			t.Fatal(err)
		}
		if string(body) == "1" {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal("pending backend operation was not observed")
		case <-tick.C:
		}
	}
	return pendingDone
}

// A rejected stop checkpoint must not interrupt a caller's live MCP session.
func TestMCPRejectedStopPreservesSession(t *testing.T) {
	cancelled := false
	entry := &execution{mcpCancel: map[*mcpBackend]context.CancelFunc{new(mcpBackend): func() { cancelled = true }}}
	s := &service{executions: map[string]*execution{"selected": entry}}
	_, err := s.stopExecution("selected", func() bool { return false })
	if !errors.Is(err, context.Canceled) || cancelled {
		t.Fatalf("rejected stop interrupted MCP session: cancelled=%v err=%v", cancelled, err)
	}
}
