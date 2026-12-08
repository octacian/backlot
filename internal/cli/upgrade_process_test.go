//go:build darwin || linux

package cli

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/octacian/backlot"
	v1 "github.com/octacian/backlot/api/v1"
	urfave "github.com/urfave/cli/v3"
	"golang.org/x/sys/unix"
)

func upgradeFixtureLive(pid int) bool {
	data, err := exec.Command("ps", "-o", "stat=", "-p", strconv.Itoa(pid)).Output()
	state := strings.TrimSpace(string(data))
	return err == nil && state != "" && !strings.HasPrefix(state, "Z")
}

func TestUpgradeChildSettlesDescendants(t *testing.T) {
	for _, kind := range []string{"script", "skills"} {
		t.Run(kind, func(t *testing.T) {
			root := t.TempDir()
			tools := filepath.Join(root, "tools")
			if err := os.Mkdir(tools, 0700); err != nil {
				t.Fatal(err)
			}
			fifo := filepath.Join(root, "release")
			if err := syscall.Mkfifo(fifo, 0600); err != nil {
				t.Fatal(err)
			}
			child := filepath.Join(root, "child")
			body := "#!/bin/sh\ntrap '' TERM\nprintf '%s' \"$$\" > \"$UPGRADE_FIXTURE/pid\"\nprintf 'upgrade-child-ready\\n' >&2\nread token < \"$UPGRADE_FIXTURE/release\"\nprintf effect > \"$UPGRADE_FIXTURE/effect\"\n"
			if err := os.WriteFile(child, []byte(body), 0700); err != nil {
				t.Fatal(err)
			}
			var args []string
			if kind == "script" {
				script := filepath.Join(root, "install.sh")
				if err := os.WriteFile(script, []byte(backlot.InstallerScript()), 0600); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(child, filepath.Join(tools, "curl")); err != nil {
					t.Fatal(err)
				}
				args = []string{"sh", script}
			} else {
				npx := filepath.Join(tools, "npx")
				if err := os.WriteFile(npx, []byte("#!/bin/sh\n\"$UPGRADE_FIXTURE/child\" &\nwait\n"), 0700); err != nil {
					t.Fatal(err)
				}
				args = []string{npx, "skills@1.7.4", "add", "https://github.com/octacian/backlot/tree/v0.4.0", "--skill", "backlot"}
				// Optional one-off evidence uses the actual reviewed package with
				// an owned Git backend. CI needs no Node or package download.
				if cli := os.Getenv("BACKLOT_UPGRADE_TEST_SKILLS_CLI"); cli != "" {
					if err := os.Symlink(child, filepath.Join(tools, "git")); err != nil {
						t.Fatal(err)
					}
					args = []string{"node", cli, "add", "https://example.invalid/backlot.git", "--skill", "backlot", "--agent", "codex", "--yes", "--copy", "--bypass-audit"}
				}
			}
			env := append(os.Environ(), "HOME="+root, "UPGRADE_FIXTURE="+root, "PATH="+tools+string(os.PathListSeparator)+os.Getenv("PATH"), "XDG_CONFIG_HOME="+root, "XDG_CACHE_HOME="+root, "DO_NOT_TRACK=1", "DISABLE_TELEMETRY=1")
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			writer := io.Discard
			done := make(chan error, 1)
			go func() { done <- upgradeChildWithGrace(ctx, args, env, writer, writer, 20*time.Millisecond) }()
			readyTick := time.NewTicker(10 * time.Millisecond)
			defer readyTick.Stop()
			for {
				data, err := os.ReadFile(filepath.Join(root, "pid"))
				if err == nil && len(data) > 0 {
					break
				}
				select {
				case <-readyTick.C:
				case <-ctx.Done():
					t.Fatal("fixture never reached live descendant", ctx.Err())
				}
			}
			data, err := os.ReadFile(filepath.Join(root, "pid"))
			if err != nil {
				t.Fatal(err)
			}
			pid, err := strconv.Atoi(string(data))
			if err != nil {
				t.Fatal(err)
			}
			// Cleanup releases only the fixture-owned barrier, never a PID/group inferred
			// from a process name. A pre-fix orphan can then exit without affecting peers.
			t.Cleanup(func() {
				if upgradeFixtureLive(pid) {
					f, err := os.OpenFile(fifo, os.O_RDWR|syscall.O_NONBLOCK, 0)
					if err != nil {
						t.Error(err)
						return
					}
					_, _ = fmt.Fprintln(f, "release")
					_ = f.Close()
					deadline := time.NewTimer(10 * time.Second)
					defer deadline.Stop()
					tick := time.NewTicker(10 * time.Millisecond)
					defer tick.Stop()
					for upgradeFixtureLive(pid) {
						select {
						case <-deadline.C:
							t.Error("fixture descendant did not settle after release")
							return
						case <-tick.C:
						}
					}
				}
			})
			cancel()
			select {
			case err := <-done:
				if err == nil {
					t.Fatal("cancelled upgrade succeeded")
				}
				t.Log("cancel result:", err)
			case <-time.After(15 * time.Second):
				t.Fatal("upgrade cancellation did not return")
			}
			if upgradeFixtureLive(pid) {
				t.Errorf("owned %s descendant %d still live after upgradeChild reported failure", kind, pid)
			}
			if _, err := os.Stat(filepath.Join(root, "effect")); !os.IsNotExist(err) {
				t.Fatal("descendant effect occurred during cancellation", err)
			}
		})
	}
}

// TestUpgradeTerminalFixture runs only in an owned session with a private tty.
func TestUpgradeTerminalFixture(t *testing.T) {
	mode := os.Getenv("BACKLOT_UPGRADE_TTY_FIXTURE")
	if mode == "" {
		return
	}
	if mode == "consent" {
		pages := []v1.ActivityResponse{{APIVersion: v1.Version, Complete: true, Entries: []v1.ActivityEntry{{Key: "workload/" + strings.Repeat("a", 64), ID: strings.Repeat("a", 64), Project: "fixture", Scene: "dev", Checkout: "consent-checkout-witness", Status: "ready", Owner: "joined"}}}}
		if err := installConsent(context.Background(), &urfave.Command{Name: "upgrade", Writer: os.Stdout, ErrWriter: os.Stderr})(pages); err != nil {
			t.Fatal(err)
		}
		fmt.Println("consent accepted")
		if os.Getenv("BACKLOT_UPGRADE_TTY_HOLD") == "1" {
			select {}
		}
		return
	}
	tty, err := os.OpenFile("/dev/tty", os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tty.Close() }()
	saved, err := unix.IoctlGetInt(int(tty.Fd()), unix.TIOCGPGRP)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if mode == "piped-stdin" {
		original := os.Stdin
		input, writer, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		defer func() { os.Stdin = original; _ = input.Close(); _ = writer.Close() }()
		os.Stdin = input
		if _, err := io.WriteString(writer, "caller input"); err != nil {
			t.Fatal(err)
		}
	}
	var output io.Writer = os.Stdout
	if mode == "cancel" {
		output = &upgradeCancelWriter{cancel: cancel}
	}
	if mode == "output-error" {
		output = upgradeFailWriter{}
	}
	args := []string{os.Args[0], "-test.run=^TestUpgradeTerminalFixture$", "-test.timeout=20s"}
	env := append(os.Environ(), "BACKLOT_UPGRADE_TTY_FIXTURE=consent", "GORACE=atexit_sleep_ms=0")
	if mode == "cancel" {
		env = append(env, "BACKLOT_UPGRADE_TTY_HOLD=1")
	}
	if mode == "start-failure" {
		args = []string{"/backlot-owned-fixture/missing"}
	}
	if mode == "pre-cancel" {
		cancel()
	}
	err = upgradeChildWithGrace(ctx, args, env, output, os.Stderr, 20*time.Millisecond)
	if (err == nil) != (mode == "normal" || mode == "piped-stdin") {
		t.Fatalf("mode %s result %v", mode, err)
	}
	current, err := unix.IoctlGetInt(int(tty.Fd()), unix.TIOCGPGRP)
	if err != nil || current != saved {
		t.Fatalf("foreground not restored: saved=%d current=%d err=%v", saved, current, err)
	}
	if mode == "piped-stdin" {
		if err := os.Stdin.SetReadDeadline(time.Now().Add(10 * time.Second)); err != nil {
			t.Fatal(err)
		}
		data := make([]byte, len("caller input"))
		if _, err := io.ReadFull(os.Stdin, data); err != nil || string(data) != "caller input" {
			t.Fatal("consent consumed caller stdin", err, string(data))
		}
	}
	fmt.Println("caller foreground restored")
}

type upgradeCancelWriter struct{ cancel context.CancelFunc }

func (w *upgradeCancelWriter) Write(p []byte) (int, error) {
	n, err := os.Stdout.Write(p)
	if bytes.Contains(p, []byte("consent accepted")) {
		w.cancel()
	}
	return n, err
}

type upgradeFailWriter struct{}

func (upgradeFailWriter) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

func TestUpgradeChildTerminalConsentAndRestoration(t *testing.T) {
	for _, mode := range []string{"normal", "cancel", "start-failure", "pre-cancel", "output-error", "piped-stdin"} {
		t.Run(mode, func(t *testing.T) {
			master, slave := upgradePTY(t)
			defer func() { _ = master.Close() }()
			defer func() { _ = slave.Close() }()
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestUpgradeTerminalFixture$", "-test.timeout=25s")
			cmd.Env = append(os.Environ(), "BACKLOT_UPGRADE_TTY_FIXTURE="+mode, "GORACE=atexit_sleep_ms=0")
			cmd.Stdin, cmd.Stdout, cmd.Stderr = slave, slave, slave
			cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true, Ctty: 0}
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			var all bytes.Buffer
			readDone := make(chan struct{})
			go func() {
				defer close(readDone)
				b := make([]byte, 4096)
				sent := false
				for {
					n, err := master.Read(b)
					if n > 0 {
						all.Write(b[:n])
						if !sent && strings.Contains(all.String(), "Stop daemon and install?") {
							_, _ = master.Write([]byte("l\ny\n"))
							sent = true
						}
					}
					if err != nil {
						return
					}
				}
			}()
			err := cmd.Wait()
			_ = slave.Close()
			_ = master.Close()
			<-readDone
			if err != nil || !strings.Contains(all.String(), "caller foreground restored") {
				t.Fatal(err, all.String())
			}
			if (mode == "normal" || mode == "cancel" || mode == "piped-stdin") && !strings.Contains(all.String(), "consent accepted") {
				t.Fatal("terminal consent did not complete", all.String())
			}
		})
	}
}

// TestUpgradeEscapedGroupFixture is controlled by one owned barrier. It exists
// to prove unknown settlement preserves inputs without signalling the caller.
func TestUpgradeEscapedGroupFixture(t *testing.T) {
	root := os.Getenv("UPGRADE_ESCAPE_ROOT")
	if root == "" {
		return
	}
	pgid, err := strconv.Atoi(os.Getenv("UPGRADE_CALLER_GROUP"))
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Setpgid(0, pgid); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "escape-pid"), []byte(strconv.Itoa(os.Getpid())), 0600); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(filepath.Join(root, "escape-release"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	var data [1]byte
	if _, err := f.Read(data[:]); err != nil {
		t.Fatal(err)
	}
}
