//go:build darwin || linux

package daemon

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	v1 "github.com/octacian/backlot/api/v1"
	"github.com/octacian/backlot/internal/gateway/gatewaytest"
)

func httpsHarness(t *testing.T, binary, app, image, endpoint, containerHost string, f gatewaytest.Fixture, containerGateway bool) *dockerHarness {
	t.Helper()
	// Root trust is scoped to this new fixture daemon process, never installed.
	t.Setenv("SSL_CERT_FILE", f.Cert)
	h := newDockerHarness(t, binary, endpoint)
	trust := filepath.Join(h.project, "trust")
	if err := os.Mkdir(trust, 0700); err != nil {
		t.Fatal(err)
	}
	cert, err := os.ReadFile(f.Cert)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(trust, "cert.pem"), cert, 0600); err != nil {
		t.Fatal(err)
	}
	upstream := "127.0.0.1"
	if containerGateway {
		upstream = "host.docker.internal"
	}
	config := v1.MachineConfig{Version: v1.ManifestVersion, Docker: &v1.DockerConfig{Endpoint: endpoint, HostAddress: containerHost, PublishAddress: "0.0.0.0"}, Caddy: &v1.CaddyConfig{Endpoint: f.Endpoint, Scope: "backlot", DomainSuffix: "fixture.localhost", HostAddress: upstream, HTTPSPort: &f.Port}}
	data, _ := json.Marshal(config)
	if err := os.WriteFile(h.config, data, 0600); err != nil {
		t.Fatal(err)
	}
	port := func(name string) v1.Value { return fixtureRef("resource", name, "port") }
	origin := fixtureRef("resource", "origin", "url")
	api := v1.Component{Kind: v1.Service, Runtime: v1.Native, Command: &v1.Command{Tool: "fixture"}, Resources: []string{"api"}, Ports: map[string]v1.ServicePort{"http": {Resource: "api"}}, Environment: v1.Environment{Assign: map[string]v1.Value{"PORT": port("api"), "BIND": fixtureLiteral("0.0.0.0"), "ROLE": fixtureLiteral("api")}}, Readiness: &v1.Probe{Kind: "tcp", Target: ptrValue(port("api")), Timeout: "10s"}}
	web := v1.Component{Kind: v1.Service, Runtime: v1.Container, Image: ptrValue(fixtureLiteral(image)), Resources: []string{"web", "origin"}, Outputs: []string{"trust"}, Mounts: []v1.Mount{{Output: "trust", Target: "/trust", ReadOnly: true}}, Ports: map[string]v1.ServicePort{"http": {Resource: "web", ContainerPort: 8080}}, DependsOn: []v1.Dependency{{Component: "api", Condition: v1.Ready}}, Environment: v1.Environment{Assign: map[string]v1.Value{"PORT": fixtureLiteral("8080"), "ROLE": fixtureLiteral("web"), "CERT": fixtureLiteral("/trust/cert.pem"), "ORIGIN": origin, "GATEWAY_ADDRESS": fixtureLiteral(containerHost + ":" + strconv.Itoa(f.Port))}}, Readiness: &v1.Probe{Kind: "tcp", Target: ptrValue(port("web")), Timeout: "10s"}}
	client := v1.Component{Kind: v1.Job, Runtime: v1.Container, Policy: v1.EachStart, Image: web.Image, Resources: []string{"origin", "api"}, Outputs: web.Outputs, Mounts: web.Mounts, DependsOn: []v1.Dependency{{Component: "web", Condition: v1.Ready}}, Environment: v1.Environment{Assign: map[string]v1.Value{"CLIENT": fixtureLiteral("1"), "CERT": fixtureLiteral("/trust/cert.pem"), "ORIGIN": origin, "GATEWAY_ADDRESS": fixtureLiteral(containerHost + ":" + strconv.Itoa(f.Port)), "BACKEND_HOST": {Ref: &v1.Reference{Kind: "service", Name: "api", Field: "host"}}, "BACKEND_PORT": {Ref: &v1.Reference{Kind: "service", Name: "api", Field: "port", Port: "http"}}}}}
	publicationTarget := v1.Value{URLPath: &v1.URLPathValue{Base: origin, Parts: []v1.Value{fixtureLiteral("/api/"), fixtureLiteral(""), fixtureLiteral("/value")}}}
	publication := &v1.Publication{Resource: "origin", Routes: []v1.Route{{Path: "/", Service: "web", Port: "http", Prefix: "preserve"}, {Path: "/api", Service: "api", Port: "http", Prefix: "strip"}}, Probe: v1.Probe{Kind: "http", Target: &publicationTarget, Timeout: "10s"}}
	resources := []string{"api", "web", "origin"}
	h.manifest = v1.Manifest{Version: v1.ManifestVersion, Project: "https-fixture", Tools: map[string]string{"fixture": app}, Resources: map[string]v1.Resource{"api": {Kind: "port"}, "web": {Kind: "port"}, "origin": {Kind: "origin"}}, Outputs: map[string]v1.Output{"trust": {Path: "trust", ConcurrencyGroup: "fixture-trust"}}, Components: map[string]v1.Component{"api": api, "web": web, "client": client}, Scenes: map[string]v1.Scene{"dev": {Lifetime: v1.Persistent, Components: []string{"api", "web"}, Resources: resources, Publish: publication}, "test": {Lifetime: v1.Disposable, Components: []string{"api", "web", "client"}, Resources: resources, TerminalJob: "client", Publish: publication}}}
	h.write()
	return h
}

func httpsBody(t *testing.T, f gatewaytest.Fixture, origin, path string) string {
	t.Helper()
	transport := &http.Transport{TLSClientConfig: &tls.Config{RootCAs: f.Pool, MinVersion: tls.VersionTLS12}}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport}
	response, err := client.Get(origin + path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = response.Body.Close() }()
	body, err := io.ReadAll(response.Body)
	if err != nil || response.StatusCode != 200 {
		t.Fatal(response.StatusCode, string(body), err)
	}
	return string(body)
}

// TestHTTPSRuntime uses the real daemon/guardian/Docker path and normal host DNS.
// .localhost DNS and explicit per-client fixture trust never alter machine trust.
func TestHTTPSRuntime(t *testing.T) {
	endpoint := os.Getenv("BACKLOT_DOCKER_TEST_ENDPOINT")
	if endpoint == "" || os.Getenv("BACKLOT_CADDY_TEST_BINARY") == "" {
		t.Skip("set BACKLOT_DOCKER_TEST_ENDPOINT and BACKLOT_CADDY_TEST_BINARY")
	}
	directory := t.TempDir()
	binary, app := filepath.Join(directory, "backlot"), filepath.Join(directory, "fixture")
	for _, build := range []struct{ path, source string }{{binary, "../../cmd/backlot"}, {app, "../gateway/testdata/fixture"}} {
		command := exec.Command("go", "build", "-race", "-o", build.path, build.source)
		if output, err := command.CombinedOutput(); err != nil {
			t.Fatal(err, string(output))
		}
	}
	image := gatewaytest.FixtureImage(t, endpoint, "../gateway/testdata/fixture")
	// This external fixture uses explicit dialing with URL-host TLS verification.
	// Observe Engine expansion instead of relying on Desktop-only DNS aliases.
	containerHost := gatewaytest.HostGatewayAddress(t, endpoint)
	for _, topology := range []string{"native-gateway", "container-gateway"} {
		t.Run(topology, func(t *testing.T) {
			var f gatewaytest.Fixture
			if topology == "container-gateway" {
				f = gatewaytest.StartContainer(t, "fixture.localhost")
			} else {
				f = gatewaytest.Start(t, "fixture.localhost")
			}
			h := httpsHarness(t, binary, app, image, endpoint, containerHost, f, topology == "container-gateway")
			ready := h.state(h.run("dev").Instance.ID, v1.RuntimeReady)
			id, origin := ready.Instance.ID, ready.Instance.Execution.Origin
			if !strings.HasPrefix(origin, "https://bl-") || httpsBody(t, f, origin, "/ssr") != "ssr:api:/value" {
				t.Fatal("canonical origin/SSR failed")
			}
			originalConfig, err := os.ReadFile(h.config)
			if err != nil {
				t.Fatal(err)
			}
			var changed v1.MachineConfig
			if err := json.Unmarshal(originalConfig, &changed); err != nil {
				t.Fatal(err)
			}
			changed.Caddy.DomainSuffix = "different.localhost"
			changedConfig, _ := json.Marshal(changed)
			if err := os.WriteFile(h.config, changedConfig, 0600); err != nil {
				t.Fatal(err)
			}
			reset := h.request("dev")
			reset.InstanceID = id
			if _, err := h.cli.Reset(context.Background(), reset); err == nil {
				t.Fatal("domain drift reset must fail before stopping or deleting data")
			}
			if httpsBody(t, f, origin, "/ssr") != "ssr:api:/value" {
				t.Fatal("domain drift disturbed the retained running instance")
			}
			if err := os.WriteFile(h.config, originalConfig, 0600); err != nil {
				t.Fatal(err)
			}
			if _, err := h.cli.StopExecution(context.Background(), id); err != nil {
				t.Fatal(err)
			}
			if httpsBody(t, f, origin, "/api/value") != "unrelated sentinel" {
				t.Fatal("stop did not remove route")
			}
			attached := h.request("dev")
			attached.Attached = true
			owned, err := h.cli.Run(context.Background(), attached)
			if err != nil {
				t.Fatal(err)
			}
			h.state(id, v1.RuntimeReady)
			if httpsBody(t, f, origin, "/ssr") != "ssr:api:/value" {
				t.Fatal("attached publication failed")
			}
			if _, err := h.cli.Attached(context.Background(), ownerRequest(owned), true); err != nil {
				t.Fatal(err)
			}
			if httpsBody(t, f, origin, "/api/value") != "unrelated sentinel" {
				t.Fatal("attached cancellation removed unrelated route or retained owned route")
			}
			for _, operation := range []string{"start", "restart", "reset"} {
				var response v1.InstanceResponse
				if operation == "start" {
					response = h.run("dev")
				} else {
					response = h.restart(id, operation == "reset")
				}
				current := h.state(response.Instance.ID, v1.RuntimeReady)
				if current.Instance.ID != id || current.Instance.Execution.Origin != origin {
					t.Fatal("logical identity/hostname changed on", operation)
				}
			}
			// Register cleanup through h before faulting the retained direct daemon.
			if err := h.process.Process.Kill(); err != nil {
				t.Fatal(err)
			}
			_ = h.process.Wait()
			h.waited = true
			state, err := openStore(h.dir)
			if err != nil {
				t.Fatal(err)
			}
			journal, err := state.runtime(id)
			if err != nil || journal.Gateway == nil {
				t.Fatal("durable gateway effect missing", err)
			}
			// Recreate the narrow crash window: external effect exists, completion
			// flag absent. The durable exact intent must still authorize cleanup.
			journal.Gateway.Applied = false
			if err := state.saveRuntime(id, journal); err != nil {
				t.Fatal(err)
			}
			if err := state.db.Close(); err != nil {
				t.Fatal(err)
			}
			h.start()
			interrupted := h.state(id, v1.Interrupted)
			if interrupted.Instance.Execution.CleanupFailure != "" || interrupted.Instance.Execution.CollectionFailure == "" || httpsBody(t, f, origin, "/api/value") != "unrelated sentinel" {
				t.Fatal("crash recovery did not remove only owned route", interrupted.Instance.Execution)
			}
			if _, err := h.cli.Destroy(context.Background(), id); err != nil {
				t.Fatal(err)
			}
			disposable := h.state(h.run("test").Instance.ID, v1.Succeeded)
			if disposable.Instance.Execution.CleanupFailure != "" || httpsBody(t, f, disposable.Instance.Execution.Origin, "/api/value") != "unrelated sentinel" {
				t.Fatal("disposable terminal job/route cleanup failed", disposable.Instance.Execution)
			}
			for _, mode := range []string{"job-failure", "cancellation"} {
				t.Run("kept-"+mode, func(t *testing.T) {
					original := h.manifest.Components["client"]
					job := original
					job.Image = ptrValue(fixtureLiteral("alpine:3.21"))
					script := "echo kept-artifact >/tmp/report; echo kept-output; exit 17"
					if mode == "cancellation" {
						script = "echo kept-artifact >/tmp/report; echo kept-output; exec sleep 90"
					}
					job.Args = v1.StringArguments("sh", "-c", script)
					job.Artifacts = map[string]v1.ArtifactSource{"report": {Path: "/tmp/report"}}
					h.manifest.Components["client"] = job
					h.write()
					request := h.request("test")
					request.Options.KeepOnFailure = true
					response, err := h.cli.Run(context.Background(), request)
					if err != nil {
						t.Fatal(err)
					}
					runID := response.Instance.ID
					h.ids = append(h.ids, runID)
					h.tokens[runID] = response.LeaseToken
					if mode == "cancellation" {
						h.waitTerminalRunning(runID)
						waitComponentLog(t, h.nativeHarness, runID, "client", "kept-output")
						if _, err := h.cli.StopExecution(context.Background(), runID); err != nil {
							t.Fatal(err)
						}
					}
					want := v1.Failed
					if mode == "cancellation" {
						want = v1.Cancelled
					}
					kept := h.state(runID, want).Instance.Execution
					if !kept.Kept || kept.CleanupFailure != "" || len(kept.Artifacts) != 1 {
						t.Fatal("kept result", kept)
					}
					if mode == "job-failure" && (kept.TerminalExitCode == nil || *kept.TerminalExitCode != 17 || kept.Failure != "") {
						t.Fatal("original job exit lost", kept)
					}
					if httpsBody(t, f, kept.Origin, "/ssr") != "ssr:api:/value" {
						t.Fatal("healthy mixed dependencies/routes removed")
					}
					logs, err := h.cli.Logs(context.Background(), v1.LogsRequest{APIVersion: v1.Version, InstanceID: runID, Component: "client"})
					if err != nil || len(logs.Records) == 0 {
						t.Fatal("kept output missing before destroy", logs, err)
					}
					for _, record := range logs.Records {
						if record.Attempt != kept.Attempt || record.Time == "" || record.Stream == "" {
							t.Fatal("kept output context missing", record)
						}
					}
					report := filepath.Join(kept.Artifacts[0].Path, "report")
					if data, err := os.ReadFile(report); err != nil || string(data) != "kept-artifact\n" {
						t.Fatal("kept artifact missing before destroy", err)
					}
					if _, err := h.cli.Destroy(context.Background(), runID); err != nil {
						t.Fatal(err)
					}
					if httpsBody(t, f, kept.Origin, "/api/value") != "unrelated sentinel" {
						t.Fatal("explicit destroy retained owned route or disturbed unrelated route")
					}
					logs, err = h.cli.Logs(context.Background(), v1.LogsRequest{APIVersion: v1.Version, InstanceID: runID, Component: "client"})
					if err != nil || len(logs.Records) != 0 {
						t.Fatal("destroy retained output", logs, err)
					}
					if _, err := os.Stat(report); !os.IsNotExist(err) {
						t.Fatal("destroy retained artifact", err)
					}
					h.manifest.Components["client"] = original
					h.write()
				})
			}
			fresh := h.state(h.run("dev").Instance.ID, v1.RuntimeReady)
			if fresh.Instance.ID == id || fresh.Instance.Execution.Origin == origin {
				t.Fatal("destroy reused logical identity")
			}
			if _, err := h.cli.Destroy(context.Background(), fresh.Instance.ID); err != nil {
				t.Fatal(err)
			}
			h.manifest.Scenes["dev"].Publish.Probe.Target.URLPath.Parts = []v1.Value{fixtureLiteral("/"), fixtureLiteral("ws")}
			h.manifest.Scenes["dev"].Publish.Probe.Timeout = "1s"
			h.write()
			failed := h.state(h.run("dev").Instance.ID, v1.Failed)
			if failed.Instance.Execution.CleanupFailure != "" || (failed.Instance.Execution.FailureDetail == nil || failed.Instance.Execution.FailureDetail.Code != "publication_unreachable") {
				t.Fatal("multipart HTTP probe to WebSocket endpoint did not fail cleanly", failed.Instance.Execution)
			}
			if httpsBody(t, f, failed.Instance.Execution.Origin, "/api/value") != "unrelated sentinel" {
				t.Fatal("failed publication left owned route")
			}
			t.Log("multipart publication succeeded at /api/value and HTTP probe at /ws failed with owned route cleanup")
			t.Log("real daemon TLS/SSR; stop/start/restart/reset invariant; crash intent-effect recovery; disposable container origin client; destroy replacement verified")
		})
	}
}

func TestPublicationReadinessSignals(t *testing.T) {
	if os.Getenv("BACKLOT_CADDY_TEST_BINARY") == "" {
		t.Skip("requires explicit owned Caddy fixture binary")
	}
	binary := buildFixtureBinary(t, t.TempDir(), "../../cmd/backlot")
	t.Run("attached-browser-lease", func(t *testing.T) { testAttachedBrowserLease(t, binary) })
	for _, sig := range []os.Signal{os.Interrupt, syscall.SIGTERM} {
		t.Run(sig.String(), func(t *testing.T) {
			f := gatewaytest.Start(t, "fixture.localhost")
			t.Setenv("SSL_CERT_FILE", f.Cert)
			h := newNativeHarness(t, binary, "20s")
			server := h.manifest.Components["server"]
			server.Environment.Assign["HTTP_STATUS"] = fixtureLiteral("503")
			h.manifest.Components["server"] = server
			origin := fixtureRef("resource", "origin", "url")
			h.manifest.Resources["origin"] = v1.Resource{Kind: "origin"}
			scene := h.manifest.Scenes["dev"]
			scene.Resources = append(scene.Resources, "origin")
			scene.Publish = &v1.Publication{Resource: "origin", Routes: []v1.Route{{Path: "/", Service: "server", Port: "http", Prefix: "preserve"}}, Probe: v1.Probe{Kind: "http", Target: &origin, Timeout: "20s"}}
			h.manifest.Scenes["dev"] = scene
			h.write()
			config := filepath.Join(h.project, "machine.json")
			raw, err := json.Marshal(v1.MachineConfig{Version: v1.ManifestVersion, Caddy: &v1.CaddyConfig{Endpoint: f.Endpoint, Scope: "backlot", DomainSuffix: "fixture.localhost", HostAddress: "127.0.0.1", HTTPSPort: &f.Port}})
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(config, raw, 0600); err != nil {
				t.Fatal(err)
			}
			prepared, err := h.cli.Prepare(context.Background(), v1.PrepareRequest{APIVersion: v1.Version, Plan: v1.PlanRequest{ProjectPath: h.project, Scene: "dev", ConfigPath: config}})
			if err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command(binary, "run", "dev", "--project", h.project, "--config", config, "--state-dir", h.dir, "--startup-timeout", "20s", "--stop-grace", "50ms", "--json")
			var output strings.Builder
			cmd.Stdout = &output
			cmd.Stderr = &strings.Builder{}
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			joined := false
			t.Cleanup(func() {
				if !joined {
					_ = cmd.Process.Kill()
					_ = cmd.Wait()
				}
			})
			transport := &http.Transport{TLSClientConfig: &tls.Config{RootCAs: f.Pool, MinVersion: tls.VersionTLS12}}
			defer transport.CloseIdleConnections()
			httpClient := &http.Client{Transport: transport, Timeout: time.Second}
			deadline := time.Now().Add(30 * time.Second)
			probing := false
			for time.Now().Before(deadline) {
				got, err := h.cli.Inspect(context.Background(), prepared.Instance.ID)
				if err != nil {
					t.Fatal(err)
				}
				if got.Instance.Execution != nil && got.Instance.Execution.Origin != "" {
					response, err := httpClient.Get(got.Instance.Execution.Origin)
					if err == nil {
						_ = response.Body.Close()
						if response.StatusCode == http.StatusServiceUnavailable && got.Instance.Status == v1.Starting && response.Header.Get("Backlot-Instance") == "bl-"+prepared.Instance.ID[:40]+".fixture.localhost" {
							probing = true
							break
						}
					}
				}
				time.Sleep(20 * time.Millisecond)
			}
			if !probing {
				t.Fatal("did not reach aggregate readiness")
			}
			if err := cmd.Process.Signal(sig); err != nil {
				t.Fatal(err)
			}
			err = cmd.Wait()
			joined = true
			want := 130
			if sig == syscall.SIGTERM {
				want = 143
			}
			exit, ok := err.(*exec.ExitError)
			if !ok || exit.ExitCode() != want {
				t.Fatalf("signal exit %v want %d", err, want)
			}
			var final v1.InstanceResponse
			if err := json.Unmarshal([]byte(output.String()), &final); err != nil {
				t.Fatal(err)
			}
			result := final.Instance.Execution
			if !result.Cancelled || result.Failure != "" || result.CleanupFailure != "" || result.CollectionFailure != "" {
				t.Fatal("publication cancellation misclassified")
			}
			if _, err := h.cli.Destroy(context.Background(), prepared.Instance.ID); err != nil {
				t.Fatal(err)
			}
			h.absent()
		})
	}
}

// TestLoadingPublicationCancellation holds only the initial Caddy HTTP read.
// It proves the real CLI signal exit and conservative cleanup without a workload,
// provider installation or global gateway; later reads inspect an empty scope.
func TestLoadingPublicationCancellation(t *testing.T) {
	binary := buildFixtureBinary(t, t.TempDir(), "../../cmd/backlot")
	for _, cleanupFailure := range []bool{false, true} {
		name := "clean"
		if cleanupFailure {
			name = "cleanup-failure"
		}
		t.Run(name, func(t *testing.T) {
			started, release := make(chan struct{}), make(chan struct{})
			var released sync.Once
			var reads, patches atomic.Int32
			var failCleanup atomic.Bool
			failCleanup.Store(cleanupFailure)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.URL.Path != "/config/" {
					patches.Add(1)
					w.WriteHeader(http.StatusInternalServerError)
					return
				}
				if reads.Add(1) == 1 {
					close(started)
					<-release
				} else if failCleanup.Load() {
					w.WriteHeader(http.StatusServiceUnavailable)
					return
				}
				w.Header().Set("Etag", `"/config fixture"`)
				_, _ = io.WriteString(w, `{"handler":"subroute","@id":"scope","routes":[]}`)
			}))
			t.Cleanup(server.Close)
			h := newNativeHarness(t, binary, "30s")
			// Heal only after observing the cancellation result, so harness shutdown can
			// reconcile the deliberately failed cleanup using the retained exact intent.
			defer func() { failCleanup.Store(false); released.Do(func() { close(release) }) }()
			h.manifest.Resources["origin"] = v1.Resource{Kind: "origin"}
			scene := h.manifest.Scenes["test"]
			scene.Resources = append(scene.Resources, "origin")
			origin := fixtureRef("resource", "origin", "url")
			scene.Publish = &v1.Publication{Resource: "origin", Routes: []v1.Route{{Path: "/", Service: "server", Port: "http", Prefix: "preserve"}}, Probe: v1.Probe{Kind: "http", Target: &origin, Timeout: "15s"}}
			h.manifest.Scenes["test"] = scene
			h.write()
			config := filepath.Join(h.project, "machine.json")
			raw, err := json.Marshal(v1.MachineConfig{Version: v1.ManifestVersion, Caddy: &v1.CaddyConfig{Mode: "external", Endpoint: server.URL, Scope: "scope", DomainSuffix: "fixture.localhost", HostAddress: "127.0.0.1"}})
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(config, raw, 0600); err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command(binary, "run", "test", "--project", h.project, "--config", config, "--state-dir", h.dir, "--stop-grace", "50ms", "--json")
			var out, diagnostic bytes.Buffer
			cmd.Stdout, cmd.Stderr = &out, &diagnostic
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() { done <- cmd.Wait() }()
			joined := false
			defer func() {
				if !joined {
					_ = cmd.Process.Kill()
					<-done
				}
			}()
			select {
			case <-started:
			case <-time.After(30 * time.Second):
				t.Fatal("loading config read did not reach barrier")
			}
			if err := cmd.Process.Signal(os.Interrupt); err != nil {
				t.Fatal(err)
			}
			select {
			case err = <-done:
				joined = true
			case <-time.After(30 * time.Second):
				t.Fatal("cancelled CLI did not join")
			}
			var exit *exec.ExitError
			want := 130
			if cleanupFailure {
				want = 1
			}
			if !errors.As(err, &exit) || exit.ExitCode() != want {
				t.Fatalf("CLI exit: %v; want %d; %s", err, want, diagnostic.String())
			}
			var result v1.InstanceResponse
			if err := json.Unmarshal(out.Bytes(), &result); err != nil {
				t.Fatal(err)
			}
			execution := result.Instance.Execution
			wantStatus := v1.Cancelled
			if cleanupFailure {
				wantStatus = v1.Failed
			}
			if execution == nil {
				t.Fatal("missing cancelled execution")
			}
			if result.Instance.Status != wantStatus || !execution.Cancelled || execution.Failure != "" || execution.CollectionFailure != "" || len(execution.Components) != 0 || execution.TerminalExitCode != nil || patches.Load() != 0 {
				t.Fatalf("cancellation status=%s cancelled=%t failure=%q collection=%q components=%d terminal=%v mutations=%d", result.Instance.Status, execution.Cancelled, execution.Failure, execution.CollectionFailure, len(execution.Components), execution.TerminalExitCode, patches.Load())
			}
			if cleanupFailure {
				if execution.CleanupFailure == "" || len(execution.CleanupDetails) == 0 || execution.CleanupDetails[0].Code != "gateway_unavailable" {
					t.Fatal("cleanup failure was hidden", execution)
				}
			} else if execution.CleanupFailure != "" || execution.Settlement == nil || execution.Settlement.State != v1.ConsumerSettled {
				t.Fatal("clean cancellation did not settle", execution)
			}
		})
	}
}
