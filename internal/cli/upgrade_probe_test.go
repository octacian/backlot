//go:build darwin || linux

package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	v1 "github.com/octacian/backlot/api/v1"
	"github.com/octacian/backlot/internal/update"
)

// This uses real stable Go module metadata; the owned shim exercises Detect's
// actual external boundary, not a historical release compatibility claim.
func TestGoEnvironmentProbeSettlesDescendants(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	bin, proxy, tools := filepath.Join(root, "bin"), filepath.Join(root, "proxy"), filepath.Join(root, "tools")
	for _, dir := range []string{bin, tools} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	data, err := exec.Command("go", "env", "GOROOT").Output()
	if err != nil {
		t.Fatal(err)
	}
	realGo := filepath.Join(strings.TrimSpace(string(data)), "bin", "go")
	writeGoProxy(t, proxy, "v0.3.0")
	writeGoProxy(t, proxy, "v0.4.0")
	for key, value := range map[string]string{"GOTOOLCHAIN": "local", "GOPROXY": "file://" + proxy, "GOSUMDB": "off", "GOMODCACHE": filepath.Join(root, "modules"), "GOBIN": bin, "GOFLAGS": "-modcacherw", "GOWORK": "off", "GOENV": "off"} {
		t.Setenv(key, value)
	}
	command := exec.Command(realGo, "install", "github.com/octacian/backlot/cmd/backlot@v0.3.0")
	if data, err := command.CombinedOutput(); err != nil {
		t.Fatal(err, string(data))
	}
	binary := filepath.Join(bin, "backlot")
	if err := os.Chmod(binary, 0755); err != nil {
		t.Fatal(err)
	}
	fifo := filepath.Join(root, "release")
	if err := syscall.Mkfifo(fifo, 0600); err != nil {
		t.Fatal(err)
	}
	child := filepath.Join(root, "probe-child")
	if err := os.WriteFile(child, []byte("#!/bin/sh\ntrap '' TERM\nprintf '%s ' \"$$\" > \"$PROBE_FIXTURE/pid\"\nps -o pgid= -p \"$$\" >> \"$PROBE_FIXTURE/pid\"\nread token < \"$PROBE_FIXTURE/release\"\nprintf late > \"$PROBE_FIXTURE/effect\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tools, "go"), []byte("#!/bin/sh\n\"$PROBE_FIXTURE/probe-child\" &\nwait\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PROBE_FIXTURE", root)
	t.Setenv("PATH", tools+string(os.PathListSeparator)+os.Getenv("PATH"))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan v1.InstallationObservation, 1)
	go func() { done <- update.Detect(ctx, binary, "v0.3.0") }()
	deadline := time.NewTimer(15 * time.Second)
	defer deadline.Stop()
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	var pid, pgid int
	for pgid == 0 {
		data, _ := os.ReadFile(filepath.Join(root, "pid"))
		fields := strings.Fields(string(data))
		if len(fields) == 2 {
			pid, _ = strconv.Atoi(fields[0])
			pgid, _ = strconv.Atoi(fields[1])
		}
		if pgid != 0 {
			break
		}
		select {
		case <-tick.C:
		case <-deadline.C:
			t.Fatal("Go env did not reach owned barrier")
		}
	}
	t.Cleanup(func() {
		if !upgradeFixtureLive(pid) {
			return
		}
		f, err := os.OpenFile(fifo, os.O_RDWR|syscall.O_NONBLOCK, 0)
		if err != nil {
			t.Error(err)
			return
		}
		_, _ = fmt.Fprintln(f, "release")
		_ = f.Close()
		timeout := time.NewTimer(10 * time.Second)
		defer timeout.Stop()
		for upgradeFixtureLive(pid) {
			select {
			case <-tick.C:
			case <-timeout.C:
				t.Error("probe fixture did not exit after release")
				return
			}
		}
	})
	cancel()
	select {
	case result := <-done:
		if result.Method != "unknown" {
			t.Fatal(result)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("Go env cancellation did not return")
	}
	if upgradeFixtureLive(pid) {
		t.Errorf("Go env descendant %d remains live after Detect returned", pid)
	}
	if pgid == syscall.Getpgrp() {
		t.Errorf("Go env descendant inherited caller process group %d", pgid)
	}
	if _, err := os.Stat(filepath.Join(root, "effect")); !os.IsNotExist(err) {
		t.Fatal("probe wrote after cancellation", err)
	}
	t.Logf("settled Go env descendant %d, private group %d, caller group %d; no late effect", pid, pgid, syscall.Getpgrp())
}

func TestIdentityOnlyVersionLeavesOrdinaryDoctorObservations(t *testing.T) {
	t.Setenv(update.IdentityOnlyEnvironment, "1")
	t.Setenv("BACKLOT_NO_UPDATE_CHECK", "1")
	version := v1.VersionResponse{Version: "v0.3.0", APIVersion: v1.Version, Commit: "source-identity"}
	var out bytes.Buffer
	err := NewCommand(version, &out, &out).Run(context.Background(), []string{"backlot", "version", "--json"})
	var identity v1.VersionResponse
	if err != nil || json.Unmarshal(out.Bytes(), &identity) != nil || identity.Version != version.Version || identity.Commit != version.Commit || identity.Release != nil || identity.Installation != nil {
		t.Fatal(err, out.String())
	}
	out.Reset()
	err = NewCommand(version, &out, &out).Run(context.Background(), []string{"backlot", "doctor", "--json", "--state-dir", t.TempDir()})
	var doctor v1.DoctorResponse
	if err == nil || json.Unmarshal(out.Bytes(), &doctor) != nil || doctor.Executable == nil || doctor.Executable.Release == nil || doctor.Executable.Installation == nil {
		t.Fatal("identity request leaked outside version command", err, out.String())
	}
}

// A nested diagnostic would invoke Go tooling. Only the known version probe may
// request the bounded identity path, and its stdin must remain noninteractive.
func TestInstalledVersionRequestsOnlyIdentity(t *testing.T) {
	t.Setenv(update.IdentityOnlyEnvironment, "inherited")
	binary := filepath.Join(t.TempDir(), "backlot")
	script := `#!/bin/sh
[ "$1" = version ] && [ "$BACKLOT_VERSION_IDENTITY_ONLY" = 1 ] || exit 2
if read line; then exit 3; fi
printf '{"version":"v0.3.0"}'
`
	if err := os.WriteFile(binary, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	if got := installedVersion(context.Background(), binary); got != "v0.3.0" {
		t.Fatal(got)
	}
	if os.Getenv(update.IdentityOnlyEnvironment) != "inherited" {
		t.Fatal("parent environment changed")
	}
}
