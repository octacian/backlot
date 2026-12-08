//go:build darwin || linux

package daemon

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	v1 "github.com/octacian/backlot/api/v1"
	"github.com/octacian/backlot/internal/gateway/gatewaytest"
)

func testAttachedBrowserLease(t *testing.T, binary string) {
	f := gatewaytest.Start(t, "fixture.localhost")
	t.Setenv("SSL_CERT_FILE", f.Cert)
	h := newNativeHarness(t, binary, "2s")
	origin := fixtureRef("resource", "origin", "url")
	h.manifest.Resources["origin"] = v1.Resource{Kind: "origin"}
	scene := h.manifest.Scenes["dev"]
	scene.Resources = append(scene.Resources, "origin")
	scene.Publish = &v1.Publication{Resource: "origin", Routes: []v1.Route{{Path: "/", Service: "server", Port: "http", Prefix: "preserve"}}, Probe: v1.Probe{Kind: "http", Target: &origin, Timeout: "15s"}}
	h.manifest.Scenes["dev"] = scene
	h.write()
	raw, err := json.Marshal(v1.MachineConfig{Version: v1.ManifestVersion, Caddy: &v1.CaddyConfig{Mode: "external", Endpoint: f.Endpoint, Scope: "backlot", DomainSuffix: "fixture.localhost", HostAddress: "127.0.0.1", HTTPSPort: &f.Port}})
	if err != nil {
		t.Fatal(err)
	}
	config := filepath.Join(h.project, "machine.json")
	if err := os.WriteFile(config, raw, 0600); err != nil {
		t.Fatal(err)
	}
	launchDir := t.TempDir()
	record := filepath.Join(launchDir, "calls")
	t.Setenv("BROWSER_RECORD", record)
	t.Setenv("PATH", launchDir+":"+os.Getenv("PATH"))
	for _, name := range []string{"gio", "open"} {
		// exec keeps the delayed activation leader directly owned; cancellation need
		// not signal any transferred application descendants to settle this fixture.
		if err := os.WriteFile(filepath.Join(launchDir, name), []byte("#!/bin/sh\nprintf 'activation\\n' >> \"$BROWSER_RECORD\"\nexec /bin/sleep 3\n"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	command := exec.Command(binary, "scene", "start", "dev", "--attached", "--open", "--json", "--config", config, "--state-dir", h.dir, "--stop-grace", "50ms")
	command.Dir = h.project
	reader, err := command.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	diagnosticPath := filepath.Join(launchDir, "stderr")
	output, err := os.Create(diagnosticPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = output.Close() })
	command.Stderr = output
	diagnostics := func() string { data, _ := os.ReadFile(diagnosticPath); return string(data) }
	records := make(chan v1.AttachedRecord, 128)
	done := make(chan error, 1)
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		select {
		case <-done:
		default:
			_ = command.Process.Kill()
			<-done
		}
	})
	go func() {
		scanner := bufio.NewScanner(reader)
		scanner.Buffer(make([]byte, 4096), 1<<20)
		for scanner.Scan() {
			var record v1.AttachedRecord
			if json.Unmarshal(scanner.Bytes(), &record) == nil {
				records <- record
			}
		}
		done <- command.Wait()
		close(records)
	}()
	var ready v1.Instance
	deadline := time.NewTimer(30 * time.Second)
	defer deadline.Stop()
	for ready.ID == "" {
		select {
		case record, ok := <-records:
			if !ok {
				t.Fatal("attached activation exited before readiness", diagnostics())
			}
			if record.Type == "ready" && record.Result != nil {
				ready = record.Result.Instance
			}
		case <-deadline.C:
			t.Fatal("attached activation did not report readiness")
		}
	}
	// Outlive the deliberately short fixture lease. A successful readiness frame
	// alone would miss expiry during the preceding delayed activation request.
	witness := time.NewTimer(3 * time.Second)
	defer witness.Stop()
	for waiting := true; waiting; {
		select {
		case record, ok := <-records:
			if !ok || record.Type == "failure" || record.Type == "stopped" {
				t.Fatal("activation starved the 2s attachment lease", record.Type, diagnostics())
			}
		case <-witness.C:
			waiting = false
		}
	}
	current, err := h.cli.Inspect(context.Background(), ready.ID)
	if err != nil || current.Instance.Status != v1.RuntimeReady || current.Instance.Execution.Attempt != ready.Execution.Attempt {
		t.Fatal("activation starved the 2s attachment lease", err, current.Instance.Status)
	}
	client := &http.Client{Timeout: 5 * time.Second}
	response, err := client.Get(fmt.Sprintf("http://127.0.0.1:%d", current.Instance.Execution.Ports["port"]))
	if err != nil {
		t.Fatal("live application witness unavailable", err)
	}
	body, err := io.ReadAll(response.Body)
	_ = response.Body.Close()
	if err != nil || string(body) != "ok" {
		t.Fatal("live application witness failed", err, string(body))
	}
	if _, err := h.cli.StopExecutionWithRequest(context.Background(), v1.StopRequest{APIVersion: v1.Version, InstanceID: ready.ID, ExpectedAttempt: ready.Execution.Attempt}); err != nil {
		t.Fatal(err)
	}
	warnings := 0
	joinDeadline := time.NewTimer(15 * time.Second)
	defer joinDeadline.Stop()
drain:
	for {
		select {
		case record, ok := <-records:
			if !ok {
				break drain
			}
			if record.Type == "warning" && strings.Contains(record.Gap, "desktop acceptance may be unknown") {
				warnings++
			}
		case <-joinDeadline.C:
			t.Fatal("operator-stopped attached client did not drain and join")
		}
	}
	select {
	case err := <-done:
		done <- err
		if err != nil {
			t.Fatal("optional activation warning changed the attached outcome", err, diagnostics())
		}
	case <-joinDeadline.C:
		t.Fatal("operator-stopped attached client did not join")
	}
	calls, err := os.ReadFile(record)
	if err != nil || string(calls) != "activation\n" || warnings != 1 {
		t.Fatal("activation was retried or lost its optional warning", err, string(calls), warnings)
	}
}
