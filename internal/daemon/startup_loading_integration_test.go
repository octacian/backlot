//go:build linux

package daemon

import (
	"bufio"
	"context"
	"encoding/json"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/cdproto/runtime"
	"github.com/chromedp/chromedp"
	v1 "github.com/octacian/backlot/api/v1"
	"github.com/octacian/backlot/internal/gateway/gatewaytest"
)

// TestStartupLoadingRuntime uses real daemon/native/Caddy/browser owners. Unix
// barriers hold listener startup and application navigation independently.
func TestStartupLoadingRuntime(t *testing.T) {
	browser, certutil := os.Getenv("BACKLOT_BROWSER_TEST_BINARY"), os.Getenv("BACKLOT_CERTUTIL_TEST_BINARY")
	if browser == "" && certutil == "" {
		t.Skip("set browser/certutil and stock Caddy for startup browser acceptance")
	}
	if browser == "" || certutil == "" {
		t.Fatal("browser and certutil must both be configured")
	}
	f := gatewaytest.Start(t, "backlot.localhost")
	t.Setenv("SSL_CERT_FILE", f.Cert)
	t.Setenv("SSL_CERT_DIR", t.TempDir())
	binary := os.Getenv("BACKLOT_INSTALLED_TEST_BINARY")
	if binary == "" {
		binary = buildFixtureBinary(t, t.TempDir(), "../../cmd/backlot")
	}
	for _, kind := range []string{"original-url", "opaque-redirect", "kept-failure"} {
		t.Run(kind, func(t *testing.T) {
			h := newNativeHarness(t, binary, "30s")
			bind := loadingBarrier(t, filepath.Join(h.project, "bind.sock"))
			navigation := loadingBarrier(t, filepath.Join(h.project, "navigate.sock"))
			server := h.manifest.Components["server"]
			server.Environment.Assign["FIXTURE_BIND_GATE"] = fixtureLiteral(bind.Addr().String())
			server.Environment.Assign["FIXTURE_NAVIGATION_GATE"] = fixtureLiteral(navigation.Addr().String())
			h.manifest.Components["server"] = server
			h.manifest.Resources["origin"] = v1.Resource{Kind: "origin"}
			scene := h.manifest.Scenes["dev"]
			scene.Resources = append(scene.Resources, "origin")
			target := fixtureRef("resource", "origin", "url")
			scene.Publish = &v1.Publication{Resource: "origin", Routes: []v1.Route{{Path: "/", Service: "server", Port: "http", Prefix: "preserve"}}, Probe: v1.Probe{Kind: "http", Target: &target, Timeout: "15s"}}
			if kind == "kept-failure" {
				scene.Lifetime = v1.Disposable
				scene.Components = append(scene.Components, "job")
				scene.TerminalJob = "job"
			}
			h.manifest.Scenes["dev"] = scene
			h.write()
			port := f.Port
			config := v1.MachineConfig{Version: v1.ManifestVersion, Caddy: &v1.CaddyConfig{Mode: "external", Endpoint: f.Endpoint, Scope: "backlot", DomainSuffix: "backlot.localhost", HostAddress: "127.0.0.1", HTTPSPort: &port}}
			data, err := json.Marshal(config)
			if err != nil {
				t.Fatal(err)
			}
			configPath := filepath.Join(h.project, "machine.json")
			if err = os.WriteFile(configPath, data, 0600); err != nil {
				t.Fatal(err)
			}
			req := h.request("dev")
			req.Plan.ConfigPath = configPath
			req.Options.KeepOnFailure = kind == "kept-failure"
			response, err := h.cli.Run(context.Background(), req)
			if err != nil {
				t.Fatal(err)
			}
			id := response.Instance.ID
			if response.LeaseToken != "" {
				h.tokens = map[string]string{id: response.LeaseToken}
			}
			gate := acceptLoadingBarrier(t, bind)
			origin := response.Instance.Execution.Origin
			if !strings.HasSuffix(origin, ":"+strconv.Itoa(f.Port)) {
				t.Fatal("missing origin", origin)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
			defer cancel()
			home := t.TempDir()
			nss := filepath.Join(home, ".pki", "nssdb")
			if err = os.MkdirAll(nss, 0700); err != nil {
				t.Fatal(err)
			}
			for _, args := range [][]string{{"-N", "--empty-password", "-d", "sql:" + nss}, {"-A", "-d", "sql:" + nss, "-n", "owned startup fixture", "-t", "C,,", "-i", f.Cert}} {
				if out, err := exec.CommandContext(ctx, certutil, args...).CombinedOutput(); err != nil {
					t.Fatal(err, string(out))
				}
			}
			opts := append([]chromedp.ExecAllocatorOption{}, chromedp.DefaultExecAllocatorOptions[:]...)
			opts = append(opts, chromedp.ExecPath(browser), chromedp.UserDataDir(filepath.Join(home, "profile")), chromedp.Env("HOME="+home, "XDG_CONFIG_HOME="+home+"/.config", "XDG_DATA_HOME="+home+"/.local/share"), chromedp.WSURLReadTimeout(60*time.Second))
			alloc, closeAlloc := chromedp.NewExecAllocator(ctx, opts...)
			defer closeAlloc()
			chrome, closeChrome := chromedp.NewContext(alloc)
			defer closeChrome()
			defer func() {
				shutdown, stop := context.WithTimeout(chrome, 15*time.Second)
				defer stop()
				if err := chromedp.Cancel(shutdown); err != nil {
					t.Error("browser shutdown", err)
				}
			}()
			path := "/slow?original=1#retained"
			if kind == "opaque-redirect" {
				path = "/redirect?original=1#retained"
			}
			url := origin + path
			var text string
			if err = chromedp.Run(chrome, chromedp.Navigate(url), chromedp.Text("#status", &text, chromedp.ByQuery)); err != nil || text != "Service is starting" {
				t.Fatal("loading document", text, err)
			}
			if kind == "kept-failure" {
				// A byte fails the fixture's EOF-only bind handshake, before listening.
				if _, err = gate.Write([]byte{1}); err != nil {
					t.Fatal(err)
				}
				_ = gate.Close()
				if err = chromedp.Run(chrome, chromedp.Poll(`document.getElementById('status')?.textContent === 'Service is unavailable'`, nil)); err != nil {
					t.Fatal(err)
				}
				failed := h.state(id, v1.Failed)
				if !failed.Instance.Execution.Kept || failed.Instance.Execution.CleanupFailure != "" {
					t.Fatal("kept failure cleanup", failed.Instance.Execution)
				}
				return
			}
			ready := make(chan string, 1)
			opaque := make(chan struct{}, 1)
			loaded := make(chan struct{}, 1)
			chromedp.ListenTarget(chrome, func(event any) {
				if _, ok := event.(*page.EventLoadEventFired); ok {
					select {
					case loaded <- struct{}{}:
					default:
					}
				}
				if event, ok := event.(*runtime.EventConsoleAPICalled); ok {
					for _, arg := range event.Args {
						var value string
						if json.Unmarshal(arg.Value, &value) == nil && value == "opaque-observed" {
							select {
							case opaque <- struct{}{}:
							default:
							}
						}
						if strings.HasPrefix(value, "ready:") {
							select {
							case ready <- value:
							default:
							}
						}
					}
				}
			})
			if err = chromedp.Run(chrome, chromedp.Evaluate(`const observeFetch = window.fetch; window.fetch = async (...args) => {const response = await observeFetch(...args); if(response.type === "opaqueredirect") console.log("opaque-observed"); return response;}; new MutationObserver(() => {if(document.getElementById('status').textContent.includes('Service is ready')) requestAnimationFrame(() => console.log('ready:' + document.getElementById('status').textContent));}).observe(document.getElementById('status'), {childList:true});`, nil)); err != nil {
				t.Fatal(err)
			}
			if err = gate.Close(); err != nil {
				t.Fatal(err)
			}
			loading := acceptLoadingBarrier(t, navigation)
			line, err := bufio.NewReader(loading).ReadString('\n')
			if err != nil {
				t.Fatal(err)
			}
			if strings.TrimSpace(line) != strings.Split(path, "#")[0] {
				t.Fatal("navigation lost original path/query", line)
			}
			select {
			case text = <-ready:
			case <-ctx.Done():
				t.Fatal("ready feedback did not precede navigation", ctx.Err())
			}
			if kind == "opaque-redirect" {
				select {
				case <-opaque:
				default:
					t.Fatal("automatic handoff did not observe an opaque redirect")
				}
			}
			if !strings.Contains(text, "Service is ready. Backlot is reloading") {
				t.Fatal("missing immediate feedback", text)
			}
			// Capture the still-painted document while the real GET is held. Direct
			// CDP avoids waiting for the pending navigation's new execution context.
			shot, err := page.CaptureScreenshot().Do(cdp.WithExecutor(chrome, chromedp.FromContext(chrome).Target))
			if err != nil {
				t.Fatal(err)
			}
			if err = os.WriteFile(filepath.Join(home, "ready.png"), shot, 0600); err != nil {
				t.Fatal(err)
			}
			if err = loading.Close(); err != nil {
				t.Fatal(err)
			}
			select {
			case <-loaded:
			case <-ctx.Done():
				t.Fatal("application navigation did not load", ctx.Err())
			}
			if err = chromedp.Run(chrome, chromedp.Poll(`document.body.innerText === 'ok'`, nil), chromedp.Location(&text)); err != nil {
				t.Fatal(err)
			}
			want := url
			if kind == "opaque-redirect" {
				want = origin + "/landed#retained"
			}
			if text != want {
				t.Fatal("native navigation URL", text, want)
			}
			h.state(id, v1.RuntimeReady)
		})
	}
}

func loadingBarrier(t *testing.T, path string) *net.UnixListener {
	t.Helper()
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	return listener
}

func acceptLoadingBarrier(t *testing.T, listener *net.UnixListener) *net.UnixConn {
	t.Helper()
	if err := listener.SetDeadline(time.Now().Add(30 * time.Second)); err != nil {
		t.Fatal(err)
	}
	conn, err := listener.AcceptUnix()
	if err != nil {
		t.Fatal("startup/navigation barrier was not reached", err)
	}
	if err := conn.SetDeadline(time.Now().Add(90 * time.Second)); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}
