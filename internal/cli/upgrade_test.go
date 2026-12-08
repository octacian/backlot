//go:build darwin || linux

package cli

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	v1 "github.com/octacian/backlot/api/v1"
	"github.com/octacian/backlot/internal/update"
	urfave "github.com/urfave/cli/v3"
)

func TestUpgradeArgumentAndMachineBoundary(t *testing.T) {
	t.Setenv("BACKLOT_NO_UPDATE_CHECK", "1")
	for _, args := range [][]string{{"upgrade", "--json"}, {"upgrade", "--json", "--yes", "--skills"}, {"upgrade", "--json", "--yes", "extra"}} {
		var out, diagnostic bytes.Buffer
		err := NewCommand(v1.VersionResponse{Version: "v0.3.0"}, &out, &diagnostic).Run(context.Background(), append([]string{"backlot"}, args...))
		var result v1.ErrorResponse
		if err == nil || json.Unmarshal(out.Bytes(), &result) != nil || result.Error.Code != "invalid_arguments" {
			t.Fatalf("%v: %v %s", args, err, out.String())
		}
	}
}

func TestUpgradeRefusesDevelopmentBuildBeforeEffects(t *testing.T) {
	var out, diag bytes.Buffer
	state := filepath.Join(t.TempDir(), "absent-state")
	err := NewCommand(v1.VersionResponse{Version: "dev", APIVersion: v1.Version}, &out, &diag).Run(context.Background(), []string{"backlot", "upgrade", "--yes", "--json", "--state-dir", state})
	var result v1.ErrorResponse
	if err == nil || json.Unmarshal(out.Bytes(), &result) != nil || result.Error.Code != "unsupported_installation" || diag.Len() != 0 {
		t.Fatal(err, out.String(), diag.String())
	}
	if _, err := os.Stat(state); !os.IsNotExist(err) {
		t.Fatal("unknown build created maintenance state", err)
	}
}

// This owned file-proxy fixture supplies real Go module identities with a minimal
// external version responder. It tests the executable boundary, not daemon/provider
// runtime. The separate installer fixture exercises the full Backlot executables.
func TestGoUpgradeStaging(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	bin, proxy := filepath.Join(root, "bin"), filepath.Join(root, "proxy")
	if err := os.Mkdir(bin, 0700); err != nil {
		t.Fatal(err)
	}
	goRoot, err := exec.Command("go", "env", "GOROOT").Output()
	if err != nil {
		t.Fatal(err)
	}
	goTool := filepath.Join(strings.TrimSpace(string(goRoot)), "bin", "go")
	for _, version := range []string{"v0.3.0", "v0.4.0"} {
		writeGoProxy(t, proxy, version)
	}
	t.Setenv("GOTOOLCHAIN", "local")
	t.Setenv("GOPROXY", "file://"+proxy)
	t.Setenv("GOSUMDB", "off")
	t.Setenv("GOMODCACHE", filepath.Join(root, "modules"))
	t.Setenv("GOBIN", bin)
	t.Setenv("GOENV", "off")
	t.Setenv("GOWORK", "off")
	t.Setenv("GOFLAGS", "-modcacherw")
	t.Setenv("GO111MODULE", "on")
	t.Setenv("BACKLOT_NO_UPDATE_CHECK", "1")
	tools := filepath.Join(root, "tools")
	if err := os.Mkdir(tools, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(goTool, filepath.Join(tools, "go")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", tools+string(os.PathListSeparator)+os.Getenv("PATH"))
	installOld := func() {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		command := exec.CommandContext(ctx, goTool, "install", "github.com/octacian/backlot/cmd/backlot@v0.3.0")
		if output, err := command.CombinedOutput(); err != nil {
			t.Fatal(err, string(output))
		}
		if err := os.Chmod(filepath.Join(bin, "backlot"), 0755); err != nil {
			t.Fatal(err)
		}
	}
	var target atomic.Value
	target.Store("v0.4.0")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprintf(w, `{"tag_name":%q,"published_at":"2026-12-01T00:00:00Z"}`, target.Load())
	}))
	defer server.Close()
	upgradeContext := context.Background()
	invoke := func(args ...string) (string, error) {
		var out bytes.Buffer
		command := &urfave.Command{Name: "upgrade", Writer: &out, ErrWriter: &out, Flags: append(daemonFlags(false), &urfave.BoolFlag{Name: "json"}, &urfave.BoolFlag{Name: "yes"}, &urfave.BoolFlag{Name: "skills"}), Action: func(ctx context.Context, c *urfave.Command) error {
			return upgradeAt(ctx, c, v1.VersionResponse{Version: "v0.3.0"}, update.Checker{URL: server.URL}, filepath.Join(bin, "backlot"))
		}}
		ctx, cancel := context.WithTimeout(upgradeContext, time.Minute)
		defer cancel()
		err := command.Run(ctx, append([]string{"upgrade", "--yes", "--state-dir", filepath.Join(root, "state")}, args...))
		return out.String(), err
	}
	installOld()
	out, err := invoke("--json")
	if err != nil {
		t.Fatal(err, out)
	}
	decoder := json.NewDecoder(strings.NewReader(out))
	var plan, result v1.UpgradeRecord
	if decoder.Decode(&plan) != nil || decoder.Decode(&result) != nil || plan.Type != "plan" || result.Type != "result" || !result.Installed || result.Receipt != "not_required" || result.Failure != "" {
		t.Fatal(out)
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		t.Fatal("extra machine output", out)
	}
	if got := installedVersion(context.Background(), filepath.Join(bin, "backlot")); got != "v0.4.0" {
		t.Fatal(got)
	}
	installOld()
	before, err := os.ReadFile(filepath.Join(bin, "backlot"))
	if err != nil {
		t.Fatal(err)
	}
	target.Store("v0.5.0") // Published metadata alone cannot supply a missing module stage.
	out, err = invoke("--json")
	if err == nil {
		t.Fatal("missing module succeeded", out)
	}
	after, err := os.ReadFile(filepath.Join(bin, "backlot"))
	if err != nil || !bytes.Equal(before, after) {
		t.Fatal("failed staging changed installed bytes", err)
	}
	target.Store("v0.4.0")
	if err := os.WriteFile(filepath.Join(tools, "npx"), []byte("#!/bin/sh\nexit 17\n"), 0700); err != nil {
		t.Fatal(err)
	}
	out, err = invoke("--skills")
	if err == nil || !strings.Contains(out, "Binary installed: true; receipt: not_required; skills: failed") || installedVersion(context.Background(), filepath.Join(bin, "backlot")) != "v0.4.0" {
		t.Fatal("skill failure hid binary outcome", err, out)
	}
	stages, err := filepath.Glob(filepath.Join(bin, ".backlot-upgrade-*"))
	if err != nil || len(stages) != 0 {
		t.Fatal("stages retained", stages, err)
	}
	t.Run("script-unknown-settlement-retains-stage", func(t *testing.T) {
		previousBin := bin
		defer func() { bin = previousBin }()
		home := filepath.Join(root, "script-home")
		bin = filepath.Join(home, ".local", "bin")
		if err := os.MkdirAll(bin, 0700); err != nil {
			t.Fatal(err)
		}
		t.Setenv("HOME", home)
		t.Setenv("GOBIN", bin)
		installOld()
		binary := filepath.Join(bin, "backlot")
		data, err := os.ReadFile(binary)
		if err != nil {
			t.Fatal(err)
		}
		if err := update.WriteReceipt(binary, "v0.3.0", fmt.Sprintf("%x", sha256.Sum256(data))); err != nil {
			t.Fatal(err)
		}
		// The shell boundary's separate regression proves preservation of its two
		// stages. Here its reserved status must preserve the outer upgrade stage too.
		shim := filepath.Join(tools, "sh")
		if err := os.WriteFile(shim, []byte("#!/bin/sh\nexit 125\n"), 0700); err != nil {
			t.Fatal(err)
		}
		defer func() { _ = os.Remove(shim) }()
		out, err := invoke("--json")
		if err == nil || !strings.Contains(out, "settlement unknown") || !strings.Contains(out, "inputs retained at") {
			t.Fatal(err, out)
		}
		stages, err := filepath.Glob(filepath.Join(bin, ".backlot-upgrade-*"))
		if err != nil || len(stages) != 1 || !strings.Contains(out, stages[0]) {
			t.Fatal("installer unknown erased outer inputs", stages, err, out)
		}
		var records []v1.UpgradeRecord
		decoder := json.NewDecoder(strings.NewReader(out))
		for decoder.More() {
			var record v1.UpgradeRecord
			if err := decoder.Decode(&record); err != nil {
				t.Fatal(err, out)
			}
			records = append(records, record)
		}
		if len(records) != 2 || records[1].Installed || records[1].Failure == "" {
			t.Fatal("unknown reported successful installation", out)
		}
	})

	// A child that leaves its private group makes settlement unknown. Preserve
	// the actual upgrade stage rather than deleting potentially live inputs.
	installOld()
	goShim := filepath.Join(tools, "go")
	if err := os.Remove(goShim); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(goShim, []byte("#!/bin/sh\nif [ \"$1\" = env ]; then exec \"$UPGRADE_REAL_GO\" \"$@\"; fi\nexec \"$UPGRADE_TEST_EXECUTABLE\" -test.run=^TestUpgradeEscapedGroupFixture$ -test.timeout=30s\n"), 0700); err != nil {
		t.Fatal(err)
	}
	fifo := filepath.Join(root, "escape-release")
	if err := syscall.Mkfifo(fifo, 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("UPGRADE_REAL_GO", goTool)
	t.Setenv("UPGRADE_TEST_EXECUTABLE", os.Args[0])
	t.Setenv("UPGRADE_ESCAPE_ROOT", root)
	t.Setenv("UPGRADE_CALLER_GROUP", strconv.Itoa(syscall.Getpgrp()))
	observed, cancel := context.WithCancel(context.Background())
	defer cancel()
	upgradeContext = observed
	outcome := make(chan string, 1)
	go func() { out, err := invoke("--json"); outcome <- fmt.Sprint(err, "\n", out) }()
	pidFile := filepath.Join(root, "escape-pid")
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	deadline := time.NewTimer(15 * time.Second)
	defer deadline.Stop()
	var pid int
	for pid == 0 {
		data, _ := os.ReadFile(pidFile)
		pid, _ = strconv.Atoi(string(data))
		if pid != 0 {
			break
		}
		select {
		case <-tick.C:
		case <-deadline.C:
			t.Fatal("escape fixture never acquired its barrier")
		}
	}
	t.Cleanup(func() {
		f, err := os.OpenFile(fifo, os.O_RDWR|syscall.O_NONBLOCK, 0)
		if err != nil {
			t.Error(err)
			return
		}
		_, _ = fmt.Fprintln(f, "release")
		_ = f.Close()
		child, err := os.FindProcess(pid)
		if err == nil {
			_, _ = child.Wait()
		}
	})
	cancel()
	select {
	case out = <-outcome:
	case <-time.After(15 * time.Second):
		t.Fatal("unknown cleanup did not return")
	}
	if !strings.Contains(out, "settlement unknown") || !strings.Contains(out, "inputs retained at") {
		t.Fatal(out)
	}
	stages, err = filepath.Glob(filepath.Join(bin, ".backlot-upgrade-*"))
	if err != nil || len(stages) != 1 {
		t.Fatal("unconfirmed cleanup erased live upgrade inputs", stages, err)
	}

}

func writeGoProxy(t *testing.T, proxy, version string) {
	t.Helper()
	dir := filepath.Join(proxy, "github.com/octacian/backlot/@v")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "list"), []byte("v0.3.0\nv0.4.0\n"), 0600); err != nil {
		t.Fatal(err)
	}
	module := "module github.com/octacian/backlot\n\ngo 1.23\n"
	if err := os.WriteFile(filepath.Join(dir, version+".mod"), []byte(module), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, version+".info"), []byte(fmt.Sprintf(`{"Version":%q,"Time":"2026-12-01T00:00:00Z"}`, version)), 0600); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(filepath.Join(dir, version+".zip"))
	if err != nil {
		t.Fatal(err)
	}
	z := zip.NewWriter(f)
	files := map[string]string{"go.mod": module, "cmd/backlot/main.go": fmt.Sprintf("package main\nimport (\"fmt\";\"runtime/debug\")\nfunc main() { i,_:=debug.ReadBuildInfo(); fmt.Printf(`{\"version\":%%q,\"api_version\":\"v1\",\"state_version\":%d}`,i.Main.Version) }\n", v1.StateVersion)}
	for name, data := range files {
		w, err := z.Create("github.com/octacian/backlot@" + version + "/" + name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(w, data); err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestCachedNoticesRespectMachineAndOptOut(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", root)
	t.Setenv("XDG_CACHE_HOME", root)
	t.Setenv("CI", "")
	t.Setenv("BACKLOT_NO_UPDATE_CHECK", "")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, `{"tag_name":"v1.0.0","published_at":"2026-12-01T00:00:00Z"}`)
	}))
	defer server.Close()
	cache := update.Cache{Checker: update.Checker{URL: server.URL}}
	if got := cache.Observe(context.Background(), true, false); got.Latest != "v1.0.0" {
		t.Fatal(got)
	}
	invoke := func(args ...string) (string, string) {
		t.Helper()
		var out, diag bytes.Buffer
		if err := NewCommand(v1.VersionResponse{Version: "v0.3.0", APIVersion: v1.Version}, &out, &diag).Run(context.Background(), append([]string{"backlot"}, args...)); err != nil {
			t.Fatal(err, out.String())
		}
		return out.String(), diag.String()
	}
	for _, args := range [][]string{{"licenses"}, {"contracts", "--json"}, {"version", "--json"}} {
		out, diag := invoke(args...)
		if diag != "" {
			t.Fatal("incidental machine/raw notice", diag)
		}
		if args[0] == "version" {
			var identity v1.VersionResponse
			if json.Unmarshal([]byte(out), &identity) != nil || identity.Release == nil || identity.Release.Latest != "v1.0.0" {
				t.Fatal(out)
			}
		}
	}
	t.Setenv("CI", "true")
	if _, diag := invoke("contracts"); diag != "" {
		t.Fatal("CI notice", diag)
	}
	t.Setenv("CI", "")
	t.Setenv("BACKLOT_NO_UPDATE_CHECK", "1")
	if _, diag := invoke("contracts"); diag != "" {
		t.Fatal("opt-out notice", diag)
	}
	t.Setenv("BACKLOT_NO_UPDATE_CHECK", "")
	if _, diag := invoke("contracts"); !strings.Contains(diag, "v1.0.0") {
		t.Fatal("missing first human notice", diag)
	}
	if _, diag := invoke("contracts"); diag != "" {
		t.Fatal("repeated human notice", diag)
	}
}

func TestReleaseObservationsRespectVerbosity(t *testing.T) {
	identity := v1.VersionResponse{Release: &v1.ReleaseObservation{Latest: "v1.0.0", Status: "stale", CheckedAt: "2026-12-01T00:00:00Z"}, Installation: &v1.InstallationObservation{Method: "unknown", Path: "/safe/install/location", Reason: "rerun the official installer"}}
	for _, verbose := range []bool{false, true} {
		var out bytes.Buffer
		if err := versionDetails(&out, identity, verbose); err != nil {
			t.Fatal(err)
		}
		text := out.String()
		if !strings.Contains(text, "v1.0.0") || !strings.Contains(text, "stale") || !strings.Contains(text, "unknown") || !strings.Contains(text, identity.Installation.Reason) {
			t.Fatal("lost release/eligibility observations", text)
		}
		if strings.Contains(text, identity.Installation.Path) != verbose || strings.Contains(text, identity.Release.CheckedAt) != verbose {
			t.Fatal("installation provenance verbosity", verbose, text)
		}
	}
}

func TestVerboseVersionIncludesCallerObservations(t *testing.T) {
	t.Setenv("BACKLOT_NO_UPDATE_CHECK", "1")
	var out bytes.Buffer
	identity := v1.VersionResponse{Version: "v0.3.0", APIVersion: v1.Version, Commit: "full-source-commit", BuildTime: "source-build-time"}
	err := NewCommand(identity, &out, &out).Run(context.Background(), []string{"backlot", "version", "--verbose"})
	if err != nil {
		t.Fatal(err, out.String())
	}
	for _, fact := range []string{"Version: v0.3.0", "API: v1", "State version:", "full-source-commit", "source-build-time", "latest: unknown (disabled)", "installation: unknown"} {
		if !strings.Contains(out.String(), fact) {
			t.Fatal("verbose version lost caller fact", fact, out.String())
		}
	}
}

func TestDoctorReleaseLayoutsPreserveFactsAndMachineBytes(t *testing.T) {
	identity := v1.VersionResponse{Version: "v0.3.0", Release: &v1.ReleaseObservation{Latest: "v1.0.0", Status: "stale", CheckedAt: "2026-12-01T00:00:00Z"}, Installation: &v1.InstallationObservation{Method: "unknown", Path: "/safe/install/location", Reason: "manual\nmatching-binary upgrade"}}
	response := v1.DoctorResponse{APIVersion: v1.Version, Healthy: true, Executable: &identity, Paths: []v1.DoctorPath{{Name: "manifest", Path: "/complete/project/path", State: "missing"}}, Checks: []v1.DoctorCheck{{Name: "native_cleanup", Status: v1.DoctorOK, Context: "native", Message: "best effort; cleanup confidence unknown"}}}
	for _, verbose := range []bool{false, true} {
		for _, machine := range []bool{false, true} {
			var out bytes.Buffer
			command := &urfave.Command{Name: "doctor", Writer: &out, Flags: []urfave.Flag{&urfave.BoolFlag{Name: "json"}, &urfave.BoolFlag{Name: "verbose"}}, Action: func(_ context.Context, c *urfave.Command) error { return output(c, response, nil) }}
			args := []string{"doctor"}
			if verbose {
				args = append(args, "--verbose")
			}
			if machine {
				args = append(args, "--json")
			}
			if err := command.Run(context.Background(), args); err != nil {
				t.Fatal(err, out.String())
			}
			if machine {
				expected, err := json.Marshal(response)
				if err != nil || !bytes.Equal(out.Bytes(), append(expected, '\n')) {
					t.Fatal("doctor machine bytes changed", err, out.String())
				}
				continue
			}
			for _, fact := range []string{"caller: backlot v0.3.0", "latest: v1.0.0 (stale)", `manual\nmatching-binary upgrade`, "/complete/project/path", "missing", "native_cleanup", "best effort; cleanup confidence unknown"} {
				if !strings.Contains(out.String(), fact) {
					t.Fatal("doctor lost complete field", fact, out.String())
				}
			}
			if strings.Contains(out.String(), identity.Installation.Path) != verbose || strings.Contains(out.String(), identity.Release.CheckedAt) != verbose || strings.Contains(out.String(), "\nmatching-binary upgrade") {
				t.Fatal("doctor disclosure or field boundary changed", out.String())
			}
		}
	}
}
