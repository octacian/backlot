package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	v1 "github.com/octacian/backlot/api/v1"
)

func testIntent(endpoint, host, token string) Intent {
	intent, err := NewIntent(v1.CaddyConfig{Endpoint: endpoint, Scope: "backlot", HostAddress: "127.0.0.1"}, host, token,
		v1.Publication{Routes: []v1.Route{{Path: "/", Service: "web", Port: "http", Prefix: "preserve"}}},
		[]v1.PlannedComponent{{Name: "web", Ports: map[string]v1.ServicePort{"http": {Resource: "port"}}}}, map[string]int{"port": 1234})
	if err != nil {
		panic(err)
	}
	return intent
}

func TestConcurrentPublicationAndOwnership(t *testing.T) {
	var mu sync.Mutex
	version, retries := 0, 0
	root := map[string]any{"routes": []any{map[string]any{"match": []any{map[string]any{"host": []any{"*.example.test"}}}, "handle": []any{map[string]any{"@id": "backlot", "handler": "subroute", "routes": []any{}}}}}, "unrelated": "sentinel"}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		etag := fmt.Sprintf(`"/config %d"`, version)
		switch {
		case r.Method == "GET" && r.URL.Path == "/config/":
			w.Header().Set("Etag", etag)
			_ = json.NewEncoder(w).Encode(root)
		case r.Method == "PATCH" && r.URL.Path == "/config/routes/0/handle/0/routes":
			// Inject one real concurrent edit. A rejected stale precondition is
			// otherwise read-only, as in Caddy: making every 412 another edit
			// can force two writers to invalidate each other indefinitely.
			if retries == 0 {
				retries++
				version++
				root["unrelated"] = "concurrent edit"
				w.WriteHeader(412)
				return
			}
			if r.Header.Get("If-Match") != etag {
				retries++
				w.WriteHeader(412)
				return
			}
			var routes []any
			if err := json.NewDecoder(r.Body).Decode(&routes); err != nil {
				t.Error(err)
			}
			root["routes"].([]any)[0].(map[string]any)["handle"].([]any)[0].(map[string]any)["routes"] = routes
			version++
		default:
			t.Errorf("mutation escaped child scope: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(400)
		}
	}))
	defer server.Close()
	a, b := testIntent(server.URL, "a.example.test", "a"), testIntent(server.URL, "b.example.test", "b")
	loading, err := NewLoadingIntent(v1.CaddyConfig{Endpoint: server.URL, Scope: "backlot"}, a.Host, "a")
	if err != nil {
		t.Fatal(err)
	}
	var joined sync.WaitGroup
	for _, intent := range []Intent{loading, b} {
		joined.Go(func() {
			if err := Publish(context.Background(), intent); err != nil {
				t.Error(err)
			}
		})
	}
	joined.Wait()
	a.PreviousRoute = loading.Route
	mu.Lock()
	children := root["routes"].([]any)[0].(map[string]any)["handle"].([]any)[0].(map[string]any)["routes"].([]any)
	var predecessor map[string]any
	for _, child := range children {
		object := child.(map[string]any)
		if object["@id"] == a.ID {
			predecessor = object
		}
	}
	predecessor["terminal"] = false
	mu.Unlock()
	if err := Publish(context.Background(), a); err == nil {
		t.Fatal("changed predecessor was replaced")
	}
	if err := Remove(context.Background(), a); err == nil {
		t.Fatal("changed predecessor was removed")
	}
	mu.Lock()
	predecessor["terminal"] = true
	retries = 0
	mu.Unlock()
	if err := Publish(context.Background(), a); err != nil {
		t.Fatal("loading replacement", err)
	}
	if err := Publish(context.Background(), a); err != nil {
		t.Fatal("idempotent publish", err)
	}
	foreign := testIntent(server.URL, a.Host, "foreign")
	if err := Publish(context.Background(), foreign); err == nil {
		t.Fatal("hostname takeover accepted")
	}
	for range 2 {
		if err := Remove(context.Background(), a); err != nil {
			t.Fatal(err)
		}
	}
	mu.Lock()
	children = root["routes"].([]any)[0].(map[string]any)["handle"].([]any)[0].(map[string]any)["routes"].([]any)
	if len(children) != 1 || !hasID(children[0], b.ID) || root["unrelated"] != "concurrent edit" {
		t.Fatal("lost unrelated or concurrent configuration", root)
	}
	children[0].(map[string]any)["terminal"] = false
	mu.Unlock()
	if err := Remove(context.Background(), b); err == nil {
		t.Fatal("modified owned effect was deleted")
	}
	mu.Lock()
	children[0].(map[string]any)["terminal"] = true
	children[0].(map[string]any)["@id"] = "foreign"
	mu.Unlock()
	if err := Remove(context.Background(), b); err == nil {
		t.Fatal("removed ownership marker falsely acknowledged cleanup")
	}
}

func TestGatewayRejectsUnsafeScopeAndConflicts(t *testing.T) {
	for _, config := range []string{
		`{"handler":"subroute","@id":"other","routes":[]}`,
		`{"handler":"reverse_proxy","@id":"backlot","routes":[]}`,
		`{"handler":"subroute","@id":"backlot"}`,
		`{"handler":"subroute","@id":"backlot","routes":[{"match":[{"host":["*.example.test"]}]}]}`,
		`{"one":{"handler":"subroute","@id":"backlot","routes":[]},"two":{"@id":"backlot"}}`,
	} {
		t.Run(config, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "GET" {
					t.Error("unsafe mutation")
				}
				w.Header().Set("Etag", `"/config test"`)
				_, _ = w.Write([]byte(config))
			}))
			defer server.Close()
			if err := Publish(context.Background(), testIntent(server.URL, "a.example.test", "a")); err == nil {
				t.Fatal("unsafe scope accepted")
			}
		})
	}
}

func TestPublicationRouteOrdering(t *testing.T) {
	p := v1.Publication{Routes: []v1.Route{{Path: "/", Service: "web", Port: "http", Prefix: "strip"}, {Path: "/api", Service: "web", Port: "http", Prefix: "strip"}, {Path: "/api/admin", Service: "web", Port: "http", Prefix: "preserve"}}}
	i, err := NewIntent(v1.CaddyConfig{HostAddress: "::1"}, "fixture.test", "token", p, []v1.PlannedComponent{{Name: "web", Ports: map[string]v1.ServicePort{"http": {Resource: "port"}}}}, map[string]int{"port": 1234})
	if err != nil {
		t.Fatal(err)
	}
	s := string(i.Route)
	if !strings.Contains(s, `"pattern":"^/api(?:/|$)"`) || strings.Contains(s, `"/api*"`) || strings.Index(s, "/api/admin") > strings.Index(s, "^/api(?:") || !strings.Contains(s, "[::1]:1234") {
		t.Fatal("route semantics", s)
	}
}

func TestUnrelatedNumericPrecisionPreserved(t *testing.T) {
	// Caddy durations can be integer nanoseconds above float64's exact range.
	// Unknown sibling handler configuration must survive a child-array patch.
	const config = `{"@id":"backlot","handler":"subroute","routes":[{"match":[{"host":["other.example.test"]}],"handle":[{"handler":"reverse_proxy","transport":{"protocol":"http","read_timeout":9007199254740993},"upstreams":[{"dial":"127.0.0.1:1234"}]}]}]}`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" {
			w.Header().Set("Etag", `"/config test"`)
			_, _ = io.WriteString(w, config)
			return
		}
		body, err := io.ReadAll(r.Body)
		if err != nil || !strings.Contains(string(body), `"read_timeout":9007199254740993`) {
			t.Error("unrelated numeric setting lost precision", string(body), err)
		}
	}))
	defer server.Close()
	if err := Publish(context.Background(), testIntent(server.URL, "a.example.test", "a")); err != nil {
		t.Fatal(err)
	}
}

func TestCaddyMutationCancellation(t *testing.T) {
	for _, phase := range []string{"read", "patch", "unavailable", "deadline"} {
		t.Run(phase, func(t *testing.T) {
			started, release := make(chan struct{}), make(chan struct{})
			var released sync.Once
			var patches atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodPatch {
					patches.Add(1)
				}
				if phase == "unavailable" {
					w.WriteHeader(http.StatusServiceUnavailable)
					return
				}
				if phase == "patch" && r.Method == http.MethodPatch {
					// Lose the mutation reply, then cancel its reconciliation GET. The
					// cancellation must not make a possibly applied effect look clean.
					conn, _, err := w.(http.Hijacker).Hijack()
					if err != nil {
						t.Error(err)
						return
					}
					_ = conn.Close()
					return
				}
				if phase == "read" || phase == "patch" && patches.Load() > 0 {
					close(started)
					<-release
					return
				}
				w.Header().Set("Etag", `"/config fixture"`)
				_, _ = io.WriteString(w, `{"handler":"subroute","@id":"backlot","routes":[]}`)
			}))
			t.Cleanup(server.Close)
			ctx, cancel := context.WithCancel(context.Background())
			if phase == "deadline" {
				cancel()
				ctx, cancel = context.WithDeadline(context.Background(), time.Unix(1, 0))
			}
			result := make(chan error, 1)
			joined := false
			t.Cleanup(func() {
				cancel()
				released.Do(func() { close(release) })
				if !joined {
					select {
					case <-result:
					case <-time.After(15 * time.Second):
						t.Error("gateway mutation owner did not join")
					}
				}
			})
			intent := testIntent(server.URL, "fixture.localhost", "cancelled")
			go func() { result <- Publish(ctx, intent) }()
			if phase == "read" || phase == "patch" {
				select {
				case <-started:
				case <-time.After(15 * time.Second):
					t.Fatal("request did not reach cancellation barrier")
				}
				cancel()
			}
			var err error
			select {
			case err = <-result:
				joined = true
			case <-time.After(15 * time.Second):
				t.Fatal("cancelled mutation did not return")
			}
			var detail *v1.PlanError
			code := ""
			if errors.As(err, &detail) {
				code = detail.Code
			}
			switch phase {
			case "read":
				if !errors.Is(err, context.Canceled) || patches.Load() != 0 {
					t.Fatal("pre-effect cancellation became a failure or mutation", err, patches.Load())
				}
			case "patch":
				if code != "gateway_uncertain" || errors.Is(err, context.Canceled) || patches.Load() != 1 {
					t.Fatal("cancelled mutation lost effect uncertainty", err, patches.Load())
				}
			default:
				if code != "gateway_unavailable" || errors.Is(err, context.Canceled) || patches.Load() != 0 {
					t.Fatal("gateway failure was relabelled as cancellation", err, patches.Load())
				}
			}
		})
	}
}
