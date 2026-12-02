//go:build darwin || linux

package daemon

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"syscall"
	"testing"
	"time"

	v1 "github.com/octacian/backlot/api/v1"
	"github.com/octacian/backlot/internal/client"
)

// TestDaemonStartupChild is an owned process with a pre-admission barrier.
func TestDaemonStartupChild(t *testing.T) {
	if os.Getenv("BACKLOT_STARTUP_CHILD") != "1" {
		return
	}
	if err := daemonStartupChild(); err != nil {
		t.Fatal(err)
	}
}

func daemonStartupChild() error {
	if os.Getenv("BACKLOT_STARTUP_EXIT") == "1" {
		os.Exit(23)
	}
	conn, err := net.Dial("unix", os.Getenv("BACKLOT_STARTUP_GATE"))
	if err != nil {
		return err
	}
	var release [1]byte
	_, err = io.ReadFull(conn, release[:])
	_ = conn.Close()
	if err != nil {
		return err
	}
	return Serve(context.Background(), Options{Directory: os.Getenv("BACKLOT_STARTUP_STATE")})
}

func startupChild(t *testing.T, dir string, exit bool) (*exec.Cmd, net.Conn) {
	t.Helper()
	listener, err := net.Listen("unix", filepath.Join(shortTemp(t), "gate"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = listener.Close() }()
	command := exec.Command(os.Args[0], "-test.run=^TestDaemonStartupChild$")
	command.Env = append(os.Environ(), "BACKLOT_STARTUP_CHILD=1", "BACKLOT_STARTUP_STATE="+dir, "BACKLOT_STARTUP_GATE="+listener.Addr().String())
	if exit {
		command.Env = append(command.Env, "BACKLOT_STARTUP_EXIT=1")
	}
	command.Stdout, command.Stderr = io.Discard, io.Discard
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	// Before waitStartup owns Wait, this cleanup retains the direct-child handle.
	owned := true
	t.Cleanup(func() {
		if owned {
			_ = command.Process.Kill()
			_ = command.Wait()
		}
	})
	if exit {
		owned = false
		return command, nil
	}
	if err := listener.(*net.UnixListener).SetDeadline(time.Now().Add(15 * time.Second)); err != nil {
		t.Fatal(err)
	}
	conn, err := listener.Accept()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	owned = false
	return command, conn
}

func TestDaemonStartupWait(t *testing.T) {
	t.Run("beyond former five seconds", func(t *testing.T) {
		dir := shortTemp(t)
		listener, err := net.Listen("unix", filepath.Join(shortTemp(t), "gate"))
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = listener.Close() }()
		t.Setenv("BACKLOT_STARTUP_CHILD", "1")
		t.Setenv("BACKLOT_STARTUP_STATE", dir)
		t.Setenv("BACKLOT_STARTUP_GATE", listener.Addr().String())
		cli := client.New(SocketPath(dir))
		defer cli.Close()
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		type result struct {
			response v1.DaemonStatusResponse
			err      error
		}
		done := make(chan result, 1)
		var gate net.Conn
		// Accept and release run in the callback, owned by Start's calling goroutine.
		released := false
		go func() {
			response, err := Start(ctx, Options{Directory: dir, StartupProgress: func(elapsed time.Duration) error {
				if !released && elapsed > 5*time.Second {
					if _, err := cli.Status(ctx); err == nil {
						return errors.New("API available before admission")
					}
					if err := listener.(*net.UnixListener).SetDeadline(time.Now().Add(15 * time.Second)); err != nil {
						return err
					}
					var err error
					gate, err = listener.Accept()
					if err != nil {
						return err
					}
					defer func() { _ = gate.Close() }()
					released = true
					_, err = gate.Write([]byte{1})
					return err
				}
				return nil
			}})
			done <- result{response, err}
		}()
		// Registered before observation: cancellation settles the launcher, then socket
		// control releases a child which completed the handshake before cancellation.
		t.Cleanup(func() {
			cancel()
			stopCtx, stopCancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer stopCancel()
			if err := InfraStop(stopCtx, dir, func(v1.InfraStopRecord) error { return nil }); err != nil {
				t.Error(err)
			}
		})
		select {
		case got := <-done:
			if got.err != nil || !released || got.response.Status != "running" {
				t.Fatal("late startup failed", released, got.response, got.err)
			}
		case <-time.After(15 * time.Second):
			cancel()
			<-done
			t.Fatal("late startup failed to complete")
		}
		cancel()
		if _, err := cli.Status(context.Background()); err != nil {
			t.Fatal("watchdog killed handed-off daemon", err)
		}
	})
	sentinel, stop := startFixture(t, shortTemp(t), time.Second)
	defer stop()
	for _, mode := range []string{"exit", "cancel", "timeout", "writer"} {
		t.Run(mode, func(t *testing.T) {
			dir := shortTemp(t)
			command, _ := startupChild(t, dir, mode == "exit")
			cli := client.New(SocketPath(dir))
			defer cli.Close()
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			options := Options{Directory: dir}
			want := "start_failed"
			switch mode {
			case "cancel":
				options.StartupProgress = func(time.Duration) error { cancel(); return nil }
				want = "start_cancelled"
			case "timeout":
				cancel()
				ctx, cancel = context.WithTimeout(context.Background(), 100*time.Millisecond)
				defer cancel()
			case "writer":
				options.StartupProgress = func(time.Duration) error { return io.ErrClosedPipe }
			}
			completed := make(chan error, 1)
			go func() { _, err := waitStartup(ctx, command, cli, options); completed <- err }()
			var err error
			select {
			case err = <-completed:
			case <-time.After(10 * time.Second):
				cancel()
				<-completed
				t.Fatal("startup did not detect child exit or settle cancellation promptly")
			}
			if mode == "writer" {
				if !errors.Is(err, io.ErrClosedPipe) {
					t.Fatal(err)
				}
			} else {
				code(t, err, want)
			}
			if _, err := sentinel.Status(context.Background()); err != nil {
				t.Fatal("unrelated daemon affected", err)
			}
			// Observation only: ECHILD proves the startup owner reaped its own child.
			var status syscall.WaitStatus
			if _, err := syscall.Wait4(command.Process.Pid, &status, syscall.WNOHANG, nil); !errors.Is(err, syscall.ECHILD) {
				t.Fatal("spawned child not reaped", err)
			}
		})
	}
}

func TestDaemonStartupExistingOwnership(t *testing.T) {
	dir := shortTemp(t)
	cli, stop := startFixture(t, dir, time.Second)
	defer stop()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := Start(ctx, Options{Directory: dir})
	if err == nil {
		t.Fatal("cancelled start succeeded")
	}
	if _, err := cli.Status(context.Background()); err != nil {
		t.Fatal("existing daemon affected", err)
	}
	if _, err := Start(context.Background(), Options{Directory: dir, StartupTimeout: -time.Second}); err == nil {
		t.Fatal("negative timeout accepted")
	}
}

func TestDaemonStartupBlockedProgress(t *testing.T) {
	for _, timeout := range []bool{false, true} {
		name := "cancel"
		if timeout {
			name = "timeout"
		}
		t.Run(name, func(t *testing.T) {
			dir := shortTemp(t)
			command, _ := startupChild(t, dir, false)
			cli := client.New(SocketPath(dir))
			defer cli.Close()
			ctx, cancel := context.WithCancel(context.Background())
			if timeout {
				cancel()
				ctx, cancel = context.WithTimeout(context.Background(), 2*time.Second)
			}
			defer cancel()
			entered, release := make(chan struct{}), make(chan struct{})
			var once sync.Once
			unblock := func() { once.Do(func() { close(release) }) }
			done := make(chan error, 1)
			go func() {
				_, err := waitStartup(ctx, command, cli, Options{Directory: dir, StartupProgress: func(time.Duration) error {
					close(entered)
					<-release
					return io.ErrClosedPipe
				}})
				done <- err
			}()
			joined := false
			t.Cleanup(func() {
				cancel()
				unblock()
				if !joined {
					<-done
				}
			})
			select {
			case <-entered:
			case <-time.After(15 * time.Second):
				t.Fatal("progress not entered")
			}
			if !timeout {
				cancel()
			}
			// Signal zero observes the retained child's process state without actuating it.
			// Wait4 is checked only after the Wait owner marks that handle done, so the
			// assertion cannot steal the child's reap from the startup owner.
			deadline := time.NewTimer(10 * time.Second)
			defer deadline.Stop()
			tick := time.NewTicker(10 * time.Millisecond)
			defer tick.Stop()
		reaped:
			for {
				select {
				case <-tick.C:
					if errors.Is(command.Process.Signal(syscall.Signal(0)), os.ErrProcessDone) {
						break reaped
					}
				case <-deadline.C:
					t.Fatal("blocked progress prevented owned child settlement")
				}
			}
			var status syscall.WaitStatus
			if _, err := syscall.Wait4(command.Process.Pid, &status, syscall.WNOHANG, nil); !errors.Is(err, syscall.ECHILD) {
				t.Fatal("child not reaped before progress release", err)
			}
			select {
			case <-done:
				joined = true
				t.Fatal("callback returned before release")
			default:
			}
			unblock()
			err := <-done
			joined = true
			want := "start_cancelled"
			if timeout {
				want = "start_failed"
			}
			code(t, err, want)
		})
	}
}
