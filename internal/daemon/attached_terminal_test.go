//go:build darwin || linux

package daemon

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"reflect"
	"syscall"
	"testing"
	"time"

	v1 "github.com/octacian/backlot/api/v1"
	"golang.org/x/sys/unix"
	"golang.org/x/term"
)

func testAttachedSharedTerminal(t *testing.T, binary string) {
	h := newNativeHarness(t, binary, "2s")
	// No application output may race the intentionally saturated terminal before
	// d is consumed; this case isolates the post-ACK summary and main diagnostic.
	h.manifest.Tools["sh"] = "/bin/sh"
	server := h.manifest.Components["server"]
	server.Command = &v1.Command{Tool: "sh", Args: v1.StringArguments("-c", "exec \"$@\" >/dev/null 2>&1", "sh", h.manifest.Tools["fixture"], "-test.run=TestNativeFixtureProcess", "--", "server")}
	h.manifest.Components["server"] = server
	h.write()
	master, slave := attachedNativePTY(t)
	defer func() { _ = master.Close(); _ = slave.Close() }()
	if err := unix.IoctlSetWinsize(int(slave.Fd()), unix.TIOCSWINSZ, &unix.Winsize{Row: 30, Col: 160}); err != nil {
		t.Fatal(err)
	}
	before, err := term.GetState(int(slave.Fd()))
	if err != nil {
		t.Fatal(err)
	}
	fd := int(slave.Fd())
	// Prime Darwin's write-history flag before comparing the exact flags.
	if _, err := slave.Write([]byte("x")); err != nil {
		t.Fatal(err)
	}
	var prime [1]byte
	if _, err := master.Read(prime[:]); err != nil {
		t.Fatal(err)
	}
	flags, err := unix.FcntlInt(uintptr(fd), unix.F_GETFL, 0)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	command := exec.CommandContext(ctx, binary, "scene", "start", "dev", "--project", h.project, "--state-dir", h.dir, "--stop-grace", "50ms")
	command.Env = append(os.Environ(), "TERM=xterm", "NO_COLOR=1")
	command.Stdin, command.Stdout, command.Stderr = slave, slave, slave
	// A shell-launched CLI is not the controlling-session leader. On Darwin
	// such a leader drains its tty in kernel exit (XNU kern_exit.c ttywait),
	// even after SIGKILL; that would test kernel drain instead of main output.
	command.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	joined := make(chan error, 1)
	go func() { joined <- command.Wait() }()
	var result error
	waited := false
	defer func() {
		if !waited {
			cancel()
			_ = master.Close()
			select {
			case <-joined:
			case <-time.After(15 * time.Second):
				t.Error("terminal CLI did not join")
			}
		}
	}()
	deadline := time.Now().Add(20 * time.Second)
	var output bytes.Buffer
	for !bytes.Contains(output.Bytes(), []byte("d: detach | Ctrl+C: stop")) {
		if time.Now().After(deadline) {
			t.Fatal("terminal did not reach owned readiness", output.String())
		}
		poll := []unix.PollFd{{Fd: int32(master.Fd()), Events: unix.POLLIN}}
		if _, err := unix.Poll(poll, 50); err != nil && !errors.Is(err, unix.EINTR) {
			t.Fatal(err)
		}
		if poll[0].Revents&unix.POLLIN != 0 {
			var data [8192]byte
			n, err := unix.Read(int(master.Fd()), data[:])
			if err != nil {
				t.Fatal(err)
			}
			_, _ = output.Write(data[:n])
		}
	}
	scene, err := h.cli.SceneStatus(ctx, v1.SceneRequest{APIVersion: v1.Version, Target: v1.SceneTarget{Scene: "dev", ProjectPath: h.project, CWD: h.project}})
	if err != nil || scene.Result == nil {
		t.Fatal("ready scene unavailable", err)
	}
	instance := scene.Result.Instance
	group := h.fixtureAction("inspect")
	if _, err := unix.FcntlInt(uintptr(fd), unix.F_SETFL, flags|unix.O_NONBLOCK); err != nil {
		t.Fatal(err)
	}
	for {
		_, err := unix.Write(fd, []byte("x"))
		if errors.Is(err, unix.EAGAIN) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	if _, err := unix.FcntlInt(uintptr(fd), unix.F_SETFL, flags); err != nil {
		t.Fatal(err)
	}
	if _, err := master.Write([]byte("d")); err != nil {
		t.Fatal(err)
	}
	blocked := false
	select {
	case result = <-joined:
		waited = true
	case <-time.After(10 * time.Second):
		blocked = true
		// Join a broken executable without leaving its writer or native fixture.
		cancel()
		_ = master.Close()
		select {
		case result = <-joined:
			waited = true
		case <-time.After(15 * time.Second):
			t.Fatal("cancelled terminal CLI did not join after owned master close")
		}
	}
	// All sent keys have been consumed. A nonconsuming readiness check
	// settles Darwin's kernel PENDIN reinput after TIOCSETA restores ICANON
	// (XNU tty.c ttnread); compare the complete state without masking bits.
	for {
		n, err := unix.Poll([]unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}}, 0)
		if errors.Is(err, unix.EINTR) {
			if ctx.Err() != nil {
				t.Fatal("terminal observation interrupted until fixture deadline", ctx.Err())
			}
			continue
		}
		if err != nil || n != 0 {
			t.Fatal("input queue not empty after restoration", n, err)
		}
		break
	}
	after, stateErr := term.GetState(fd)
	afterFlags, flagErr := unix.FcntlInt(uintptr(fd), unix.F_GETFL, 0)
	if stateErr != nil || flagErr != nil || !reflect.DeepEqual(before, after) || flags != afterFlags {
		t.Fatal("shared terminal state not restored", stateErr, flagErr)
	}
	// Deliberately short fixture lease: a released attempt survives after the CLI
	// exits even when neither summary nor diagnostic could be delivered.
	<-time.After(2500 * time.Millisecond)
	current := h.state(instance.ID, v1.RuntimeReady)
	if current.Instance.Execution.Attempt != instance.Execution.Attempt || h.fixtureAction("inspect") != group {
		t.Fatal("released runtime changed")
	}
	response, err := (&http.Client{Timeout: 5 * time.Second}).Get(fmt.Sprintf("http://127.0.0.1:%d", instance.Execution.Ports["port"]))
	if err != nil {
		t.Fatal("released application unavailable", err)
	}
	_ = response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatal("released application failed", response.StatusCode)
	}
	cleanup, stopCleanup := context.WithTimeout(context.Background(), 30*time.Second)
	defer stopCleanup()
	if _, err := h.cli.StopExecution(cleanup, instance.ID); err != nil {
		t.Fatal(err)
	}
	h.absent()
	if blocked {
		t.Fatal("executable blocked on main diagnostic until terminal was drained or process cancelled")
	}
	var exit *exec.ExitError
	if !errors.As(result, &exit) || exit.ExitCode() != 1 {
		t.Fatal("full terminal did not retain nonzero exit", result)
	}
}
