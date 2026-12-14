//go:build linux

package daemon

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"math/big"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	v1 "github.com/octacian/backlot/api/v1"
)

// TestBrowserTrustPlaywright drives the real CLI, daemon, gateway and both pinned
// browsers. All NSS stores and Firefox profiles belong to this fixture.
func TestBrowserTrustPlaywright(t *testing.T) {
	browserTrustPlaywright(t, false)
}

func TestPerRunBrowserTrustPlaywright(t *testing.T) {
	browserTrustPlaywright(t, true)
}

func browserTrustPlaywright(t *testing.T, perRun bool) {
	project := os.Getenv("BACKLOT_RECIPE_PLAYWRIGHT_PROJECT")
	caddy := os.Getenv("BACKLOT_CADDY_TEST_BINARY")
	if project == "" && caddy == "" {
		t.Skip("set Playwright project and explicit stock Caddy for browser trust acceptance")
	}
	if !filepath.IsAbs(project) || !filepath.IsAbs(caddy) || !filepath.IsAbs(os.Getenv("PLAYWRIGHT_BROWSERS_PATH")) {
		t.Fatal("requires explicit absolute Playwright project, browser cache and Caddy paths")
	}
	certutil, err := exec.LookPath("certutil")
	if err != nil {
		t.Fatal(err)
	}
	binary := os.Getenv("BACKLOT_INSTALLED_TEST_BINARY")
	if binary == "" {
		binary = buildFixtureBinary(t, t.TempDir(), "../../cmd/backlot")
	} else if !filepath.IsAbs(binary) {
		t.Fatal("installed test CLI must be an explicit absolute path")
	}
	daemonRoots := filepath.Join(t.TempDir(), "daemon-root.pem")
	t.Setenv("SSL_CERT_FILE", daemonRoots)
	t.Setenv("SSL_CERT_DIR", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	h := newNativeHarness(t, binary, "30s")
	command := func(args ...string) []byte {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, binary, append(args, "--state-dir", h.dir, "--json")...)
		var diagnostic bytes.Buffer
		cmd.Stderr = &diagnostic
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("CLI %v: %v %s %s", args, err, out, diagnostic.String())
		}
		return out
	}
	admin, port := managedFixturePort(t), managedFixturePort(t)
	for admin == port {
		port = managedFixturePort(t)
	}
	config := v1.MachineConfig{Version: v1.ManifestVersion, Caddy: &v1.CaddyConfig{Mode: "managed", Executable: caddy, Endpoint: "http://127.0.0.1:" + strconv.Itoa(admin), HTTPSPort: &port}}
	data, _ := json.Marshal(config)
	configPath := filepath.Join(t.TempDir(), "machine.json")
	if err := os.WriteFile(configPath, data, 0600); err != nil {
		t.Fatal(err)
	}
	command("gateway", "start", "--config", configPath)
	var status v1.GatewayTrustResult
	if err := json.Unmarshal(command("gateway", "trust", "status"), &status); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(daemonRoots, []byte(status.CA.CertificatePEM), 0600); err != nil {
		t.Fatal(err)
	}
	originRef := fixtureRef("resource", "origin", "url")
	h.manifest.Resources["origin"] = v1.Resource{Kind: "origin"}
	scene := h.manifest.Scenes["dev"]
	scene.Resources = append(scene.Resources, "origin")
	scene.Publish = &v1.Publication{Resource: "origin", Routes: []v1.Route{{Path: "/", Service: "server", Port: "http", Prefix: "preserve"}}, Probe: v1.Probe{Kind: "http", Target: &originRef, Timeout: "15s"}}
	h.manifest.Scenes["dev"] = scene
	h.write()
	var started v1.InstanceResponse
	if err := json.Unmarshal(command("run", "--project", h.project, "--config", configPath, "dev"), &started); err != nil {
		t.Fatal(err)
	}
	origin := started.Instance.Execution.Origin
	if origin == "" {
		t.Fatal("missing real managed origin")
	}
	if perRun {
		ctx, cancel := context.WithTimeout(context.Background(), 150*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, "node", "testdata/recipes/per-run-trust.mjs")
		cmd.Env = append(os.Environ(), "TRUST_HELPER="+filepath.Join(project, "trust-context.mjs"), "BACKLOT="+binary, "BACKLOT_STATE="+h.dir, "EXPECTED_PIN="+status.CA.Fingerprint, "BROWSER_ORIGIN="+origin, "TMPDIR="+t.TempDir())
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("per-run browser trust: %v %s", err, out)
		} else {
			t.Log(string(out))
		}
		return
	}
	module := filepath.Join(project, "node_modules", "playwright", "index.mjs")
	script := `import { pathToFileURL } from 'node:url';
const { chromium, firefox } = await import(pathToFileURL(process.env.PLAYWRIGHT_MODULE));
const engine = process.env.BROWSER_ENGINE;
const env = { ...process.env, HOME: process.env.BROWSER_HOME, XDG_CONFIG_HOME: process.env.BROWSER_HOME + '/.config', XDG_DATA_HOME: process.env.BROWSER_HOME + '/.local/share' };
delete env.SSL_CERT_FILE; delete env.SSL_CERT_DIR; delete env.PLAYWRIGHT_FIREFOX_POLICIES_JSON;
const browser = engine === 'firefox' ? await firefox.launchPersistentContext(process.env.BROWSER_PROFILE, { env }) : await chromium.launch({ env });
try {
 const page = engine === 'firefox' ? await browser.newPage() : await (await browser.newContext()).newPage();
 let rejected = false;
 try { await page.goto(process.env.BROWSER_ORIGIN, { timeout: 30000 }); }
 catch (e) { if (!/ERR_CERT_AUTHORITY_INVALID|SEC_ERROR_UNKNOWN_ISSUER/.test(String(e))) throw e; rejected = true; }
 if (process.env.BROWSER_EXPECT === 'trusted') {
  if (rejected || await page.textContent('body') !== 'ok') throw new Error('trusted managed origin did not render fixture body');
 } else if (!rejected) throw new Error('untrusted managed root accepted');
 console.log(engine + ':' + process.env.BROWSER_EXPECT + ':verified');
} finally { await browser.close(); }
`
	scriptPath := filepath.Join(t.TempDir(), "visit.mjs")
	if err := os.WriteFile(scriptPath, []byte(script), 0600); err != nil {
		t.Fatal(err)
	}
	for _, engine := range []string{"chromium", "firefox"} {
		t.Run(engine, func(t *testing.T) {
			ownedHome := newBrowserTrustHome(t)
			home := ownedHome.path
			profile := filepath.Join(home, "profile")
			store := profile
			if engine == "chromium" {
				store = filepath.Join(home, ".local", "share", "pki", "nssdb")
			}
			visit := func(expect string) {
				t.Helper()
				ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
				defer cancel()
				cmd := exec.CommandContext(ctx, "node", scriptPath)
				cmd.Env = append(os.Environ(), "PLAYWRIGHT_MODULE="+module, "BROWSER_ENGINE="+engine, "BROWSER_HOME="+home, "BROWSER_PROFILE="+profile, "BROWSER_ORIGIN="+origin, "BROWSER_EXPECT="+expect, "TMPDIR="+filepath.Join(home, "tmp"))
				if out, err := runBrowserTrustVisit(ownedHome, cmd); err != nil {
					t.Fatalf("browser %s: %v %s", expect, err, out)
				} else {
					t.Log(string(out))
				}
			}
			visit("missing")
			var installed v1.GatewayTrustResult
			if err := json.Unmarshal(command("gateway", "trust", "install", "--browser", engine, "--store", store, "--certutil", certutil, "--fingerprint", status.CA.Fingerprint), &installed); err != nil || installed.Browser == nil || installed.Browser.Status != "trusted" {
				t.Fatal(installed, err)
			}
			visit("trusted")
			// Browser startup may legitimately change its profile DB. Retirement must
			// then preserve uncertain effects; unit coverage proves the exact drift fence.
			var retired v1.GatewayTrustResult
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, binary, "gateway", "trust", "retire", "--browser", engine, "--store", store, "--fingerprint", status.CA.Fingerprint, "--acknowledge-impact", "--json")
			out, err := cmd.Output()
			if json.Unmarshal(out, &retired) != nil {
				t.Fatal("lost retirement result", err, string(out))
			}
			if err == nil && retired.Outcome != "retired" {
				t.Fatal(retired)
			}
			if err != nil && retired.Error == nil {
				t.Fatal("drift refusal lost error", retired)
			}
			// A distinct owned HOME/profile with an unrelated public root proves that
			// ordinary browser TLS rejects wrong trust, independently of retained state.
			wrongOwnedHome := newBrowserTrustHome(t)
			wrongHome := wrongOwnedHome.path
			wrongStore := filepath.Join(wrongHome, "profile")
			if engine == "chromium" {
				wrongStore = filepath.Join(wrongHome, ".local", "share", "pki", "nssdb")
			}
			if err := os.MkdirAll(wrongStore, 0700); err != nil {
				t.Fatal(err)
			}
			if out, err := exec.Command(certutil, "-N", "--empty-password", "-d", "sql:"+wrongStore).CombinedOutput(); err != nil {
				t.Fatal(err, string(out))
			}
			wrongCA := filepath.Join(t.TempDir(), "wrong.crt")
			// The existing fixture CA generator supplies a distinct public root only.
			key, keyErr := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
			if keyErr != nil {
				t.Fatal(keyErr)
			}
			template := &x509.Certificate{SerialNumber: big.NewInt(1), IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour)}
			der, certErr := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
			if certErr != nil {
				t.Fatal(certErr)
			}
			wrongRoot := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
			if err := os.WriteFile(wrongCA, wrongRoot, 0600); err != nil {
				t.Fatal(err)
			}
			if out, err := exec.Command(certutil, "-A", "-d", "sql:"+wrongStore, "-n", "unrelated fixture root", "-t", "C,,", "-i", wrongCA).CombinedOutput(); err != nil {
				t.Fatal(err, string(out))
			}
			ownedHome = wrongOwnedHome
			home, profile = wrongHome, filepath.Join(wrongHome, "profile")
			visit("wrong")
		})
	}
}

// browserTrustHome survives failed observer termination because killing Node does
// not establish that Playwright's browser descendants have exited.
type browserTrustHome struct {
	path     string
	identity os.FileInfo
	settled  bool
}

func allocateBrowserTrustHome() (*browserTrustHome, error) {
	path, err := os.MkdirTemp("", "backlot-browser-trust-")
	if err != nil {
		return nil, err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if err := os.Mkdir(filepath.Join(path, "tmp"), 0700); err != nil {
		return nil, err
	}
	return &browserTrustHome{path: path, identity: info, settled: true}, nil
}

func newBrowserTrustHome(t *testing.T) *browserTrustHome {
	t.Helper()
	home, err := allocateBrowserTrustHome()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := home.cleanup(); err != nil {
			t.Errorf("browser fixture state retained at %s: %v", home.path, err)
		}
	})
	return home
}

func runBrowserTrustVisit(home *browserTrustHome, cmd *exec.Cmd) ([]byte, error) {
	home.settled = false
	cmd.WaitDelay = time.Second
	out, err := cmd.CombinedOutput()
	// Successful script completion follows its awaited browser.close(), including
	// Playwright's process owner. A failure never grants descendant-cleanup proof.
	home.settled = err == nil
	return out, err
}

func (home *browserTrustHome) cleanup() error {
	if !home.settled {
		return fmt.Errorf("Node/browser settlement is unproven; inspect and join retained processes before manual cleanup")
	}
	info, err := os.Lstat(home.path)
	if err != nil || !os.SameFile(info, home.identity) {
		return fmt.Errorf("owned browser directory identity changed; preserved")
	}
	return os.RemoveAll(home.path)
}

func TestBrowserTrustVisitRetainsUncertainState(t *testing.T) {
	if os.Getenv("BACKLOT_BROWSER_RETENTION_FIXTURE") == "1" {
		ready := os.NewFile(3, "ready")
		if _, err := ready.Write([]byte{1}); err != nil {
			t.Fatal(err)
		}
		if err := ready.Close(); err != nil {
			t.Fatal(err)
		}
		<-time.After(time.Minute)
		return
	}
	home, err := allocateBrowserTrustHome()
	if err != nil {
		t.Fatal(err)
	}
	// This fixture has no descendants. Its retained direct owner is joined by Run,
	// so the test itself can remove the retained directory after proving the fence.
	t.Cleanup(func() {
		if err := os.RemoveAll(home.path); err != nil {
			t.Error(err)
		}
	})
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = reader.Close(); _ = writer.Close() }()
	if err := reader.SetReadDeadline(time.Now().Add(15 * time.Second)); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(ctx, self, "-test.run=^TestBrowserTrustVisitRetainsUncertainState$")
	cmd.Env = append(os.Environ(), "BACKLOT_BROWSER_RETENTION_FIXTURE=1")
	cmd.ExtraFiles = []*os.File{writer}
	done := make(chan error, 1)
	go func() { _, err := runBrowserTrustVisit(home, cmd); done <- err }()
	var ready [1]byte
	if _, err := reader.Read(ready[:]); err != nil {
		cancel()
		<-done
		t.Fatal("fixture did not establish a running observer", err)
	}
	cancel()
	if err := <-done; err == nil {
		t.Fatal("cancelled observer unexpectedly completed")
	}
	if err := home.cleanup(); err == nil {
		t.Fatal("unproven settlement authorized directory removal")
	}
	if _, err := os.Stat(home.path); err != nil {
		t.Fatal("uncertain browser state deleted", err)
	}
	home.settled = true
	if err := home.cleanup(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(home.path); !os.IsNotExist(err) {
		t.Fatal("settled owned state not removed", err)
	}
}
