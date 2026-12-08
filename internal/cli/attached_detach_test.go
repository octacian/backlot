//go:build darwin || linux

package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"reflect"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	v1 "github.com/octacian/backlot/api/v1"
	"github.com/octacian/backlot/internal/client"
	"github.com/octacian/backlot/internal/daemon"
	urfave "github.com/urfave/cli/v3"
	"golang.org/x/sys/unix"
	"golang.org/x/term"
)

type detachFaultWriter struct {
	buffer bytes.Buffer
	failed atomic.Bool
}

func (w *detachFaultWriter) Write(data []byte) (int, error) {
	if w.failed.Load() {
		return 0, io.ErrClosedPipe
	}
	return w.buffer.Write(data)
}

func TestAttachedDetachFaultsDoNotCancelReleasedOrUnknownWork(t *testing.T) {
	for _, fault := range []string{"lost-reply", "summary-output", "input-eof", "broken-output", "late-cancel", "known-failure", "split-stderr-backpressure"} {
		t.Run(fault, func(t *testing.T) {
			root, err := os.MkdirTemp("/tmp", "bl-detach-")
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = os.RemoveAll(root) }()
			fixtureCtx, cancelFixture := context.WithCancel(context.Background())
			defer cancelFixture()
			master, slave := upgradePTY(t)
			handlersSettled := true
			defer func() {
				// Never reuse descriptors while an unsettled handler can touch them.
				if handlersSettled {
					_ = master.Close()
					_ = slave.Close()
				}
			}()
			masterFD := int(master.Fd())
			original := os.Stdin
			before, err := term.GetState(int(slave.Fd()))
			if err != nil {
				t.Fatal(err)
			}
			fd := int(slave.Fd())
			// Darwin latches FWASWRITTEN on successful writes; prime it before
			// the exact flag baseline rather than masking kernel status bits.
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
			var input *attachedInput
			if fault != "split-stderr-backpressure" {
				os.Stdin = slave
				input, err = newAttachedInput()
				os.Stdin = original
				if err != nil {
					t.Fatal(err)
				}
				defer func() { _ = input.Close() }()
			}
			instance := attachedFaultInstance(root)
			if fault == "known-failure" {
				instance.Execution.CollectionFailure = "retained collection failure"
			}
			id, attempt := instance.ID, instance.Execution.Attempt
			accepted := v1.InstanceResponse{APIVersion: v1.Version, Instance: instance, Attachment: &v1.Attachment{Owner: v1.AttachedOwner{Attempt: attempt, DaemonGeneration: id, Token: strings.Repeat("c", 64)}, LeaseDuration: "30s"}}
			var stops, releases, logs, releaseStage atomic.Int32
			signals := make(chan os.Signal, 2)
			cancelReplied := make(chan struct{})
			readyLogs, startupReaderStopped := make(chan struct{}), make(chan struct{})
			var out detachFaultWriter
			listener, err := net.Listen("unix", daemon.SocketPath(root))
			if err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(daemon.SocketPath(root), 0600); err != nil {
				_ = listener.Close()
				t.Fatal(err)
			}
			server := &http.Server{ReadHeaderTimeout: time.Second, BaseContext: func(net.Listener) context.Context { return fixtureCtx }, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.Header().Set("X-Backlot-API-Version", v1.Version)
				next := instance
				next.Status, next.Operation.Status = v1.RuntimeReady, v1.RuntimeReady
				switch r.URL.Path {
				case "/v1/lifecycle/control":
					var query v1.LifecycleControlRequest
					if err := json.NewDecoder(r.Body).Decode(&query); err != nil {
						t.Error(err)
						return
					}
					if query.Identity != nil {
						w.WriteHeader(http.StatusNotFound)
						_ = json.NewEncoder(w).Encode(v1.ErrorResponse{APIVersion: v1.Version, Error: v1.PlanError{Code: "not_found", Message: "settled control expired"}})
						close(cancelReplied)
						return
					}
					_ = json.NewEncoder(w).Encode(v1.LifecycleControlResponse{APIVersion: v1.Version, Identity: v1.LifecycleIdentity{DaemonGeneration: id, OperationID: id}, State: "pending"})
				case "/v1/attached/detach":
					releases.Add(1)
					releaseStage.Store(1)
					if fault == "split-stderr-backpressure" {
						select {
						case <-startupReaderStopped:
						default:
							t.Error("saturation raced the startup reader")
							return
						}
						// A separate open file description isolates fixture filling from
						// command File.Fd calls and its descriptor flag restoration.
						fill, err := os.OpenFile(slave.Name(), os.O_WRONLY|unix.O_NONBLOCK|unix.O_NOCTTY, 0)
						if err != nil {
							t.Error(err)
							return
						}
						err = saturateAttachedOutput(r.Context(), fill)
						err = errors.Join(err, fill.Close())
						if err != nil {
							t.Error("saturate owned terminal", err)
							return
						}
						releaseStage.Store(2)
					}
					releaseStage.Store(3)
					if fault == "late-cancel" {
						signals <- os.Interrupt
						select {
						case <-cancelReplied:
						case <-r.Context().Done():
							return
						}
					}
					if fault == "lost-reply" {
						_, _ = io.WriteString(w, "unusable")
						return
					}
					_ = json.NewEncoder(w).Encode(v1.AttachedDetachResponse{APIVersion: v1.Version, DaemonGeneration: id, Detached: true, Result: v1.InstanceResponse{APIVersion: v1.Version, Instance: next}})
					releaseStage.Store(4)
					if fault == "summary-output" {
						out.failed.Store(true)
					}
				case "/v1/attached/renew", "/v1/attached/cancel":
					if r.URL.Path == "/v1/attached/cancel" {
						stops.Add(1)
						next.Status, next.Operation.Status = v1.Stopped, v1.Stopped
					}
					_ = json.NewEncoder(w).Encode(v1.SceneResponse{APIVersion: v1.Version, DaemonGeneration: id, Outcome: v1.SceneFound, Result: &v1.InstanceResponse{APIVersion: v1.Version, Instance: next}})
				case "/v1/logs":
					var query v1.LogsRequest
					if err := json.NewDecoder(r.Body).Decode(&query); err != nil {
						t.Error(err)
						return
					}
					n := logs.Add(1)
					if n == 2 {
						if fault == "split-stderr-backpressure" {
							// This request follows validated ready publication. Do not
							// inject d until the sole startup reader has finished.
							close(readyLogs)
							select {
							case <-startupReaderStopped:
							case <-r.Context().Done():
								return
							}
						}
						key := "d"
						if fault == "input-eof" {
							key = "\x04"
						}
						_, _ = master.Write([]byte(key))
						if fault == "broken-output" {
							out.failed.Store(true)
						}
					}
					page := v1.LogsResponse{APIVersion: v1.Version, NextOffset: query.Offset, Records: []v1.LogRecord{}}
					if n <= 2 && (fault != "split-stderr-backpressure" || n != 2) {
						page.NextOffset++
						page.Records = []v1.LogRecord{{InstanceID: id, Attempt: attempt, Component: "server", Stream: "stdout", Time: time.Now().UTC().Format(time.RFC3339Nano), Message: "owned log"}}
					}
					_ = json.NewEncoder(w).Encode(page)
				default:
					t.Error("unexpected operation", r.URL.Path)
				}
			})}
			done := make(chan struct{})
			handlersSettled = false
			go func() { defer close(done); _ = server.Serve(listener) }()
			defer func() {
				cancelFixture()
				shutdown, stop := context.WithTimeout(context.Background(), 15*time.Second)
				defer stop()
				// Shutdown stops new handlers and joins active ones before PTY close;
				// Close plus joining Serve alone does not settle request handlers.
				if err := server.Shutdown(shutdown); err != nil {
					t.Error("fixture handlers did not settle; preserve PTY descriptors", err)
					return
				}
				select {
				case <-done:
					handlersSettled = true
				case <-shutdown.Done():
					t.Error("fixture server did not join", shutdown.Err())
				}
			}()
			api := client.New(daemon.SocketPath(root))
			defer api.Close()
			command := &urfave.Command{Writer: &out, ErrWriter: io.Discard, Flags: []urfave.Flag{&urfave.BoolFlag{Name: "attached"}}, Action: func(ctx context.Context, c *urfave.Command) error {
				ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
				defer cancel()
				if input != nil {
					ctx = context.WithValue(ctx, attachedInputKey{}, input)
				}
				return observeLifecycle(ctx, c, api, "run", func(ctx context.Context, c *urfave.Command, _ *v1.LifecycleIdentity) error {
					return runAttached(ctx, c, api, "0s", func(context.Context) (v1.InstanceResponse, error) { return accepted, nil })
				}, signals)
			}}
			if fault == "split-stderr-backpressure" {
				t.Setenv("TERM", "xterm")
				t.Setenv("NO_COLOR", "1")
				os.Stdin = slave
				defer func() { os.Stdin = original }()
				command.Writer = slave
				command.Flags = append(command.Flags, &urfave.StringFlag{Name: "state-dir", Value: root})
				result := make(chan error, 1)
				guard := time.NewTimer(10 * time.Second)
				defer guard.Stop()
				go func() { result <- command.Run(fixtureCtx, []string{"attached", "--attached"}) }()
				finished := false
				// Startup output may exceed Darwin's PTY queue. The second Logs
				// handler waits at a ready boundary while this synchronous reader
				// empties startup output, then permanently relinquishes the master.
				startupErr := func() error {
					var startup bytes.Buffer
					ready := false
					for {
						select {
						case <-guard.C:
							return errors.New("startup did not reach validated ready boundary")
						case err = <-result:
							finished = true
							return errors.New("command ended before validated ready boundary")
						default:
						}
						select {
						case <-readyLogs:
							ready = true
						default:
						}
						poll := []unix.PollFd{{Fd: int32(masterFD), Events: unix.POLLIN}}
						if _, pollErr := unix.Poll(poll, 50); pollErr != nil {
							if errors.Is(pollErr, unix.EINTR) {
								continue
							}
							return pollErr
						}
						if poll[0].Revents&(unix.POLLHUP|unix.POLLERR|unix.POLLNVAL) != 0 {
							return io.EOF
						}
						if poll[0].Revents&unix.POLLIN != 0 {
							var data [8192]byte
							n, readErr := unix.Read(masterFD, data[:])
							if readErr != nil {
								return readErr
							}
							_, _ = startup.Write(data[:n])
						} else if ready {
							if !strings.Contains(strings.ReplaceAll(startup.String(), "\r", ""), "Instance "+id+": ready\n") {
								return errors.New("validated ready output omitted accepted instance")
							}
							return nil
						}
					}
				}()
				if startupErr == nil {
					close(startupReaderStopped)
				} else {
					// Failed startup cannot authorize d or saturation during cleanup.
					cancelFixture()
				}
				blocked := startupErr != nil && !finished
				if !blocked && !finished {
					select {
					case err = <-result:
					case <-guard.C:
						blocked = true
					}
				}
				if blocked {
					// Capture the blocked path before draining can hide it. Stage:
					// 1 entered release, 2 saturated, 3 fill closed, 4 encoded reply.
					var stacks [64 << 10]byte
					n := runtime.Stack(stacks[:], true)
					stages := [...]string{"not-entered", "release-entered", "output-saturated", "fill-closed", "reply-encoded"}
					t.Logf("split output blocked: release stage=%s releases=%d stops=%d log pages=%d; stacks (bounded to %d bytes):\n%s", stages[releaseStage.Load()], releases.Load(), stops.Load(), logs.Load(), len(stacks), stacks[:n])
					// Unblock and join the old implementation before failing the guard.
					if err := unix.SetNonblock(masterFD, true); err != nil {
						t.Fatal(err)
					}
					deadline := time.After(15 * time.Second)
				drain:
					for {
						select {
						case err = <-result:
							break drain
						case <-deadline:
							t.Fatal("blocked summary did not join after draining")
						default:
						}
						var data [65536]byte
						_, _ = unix.Poll([]unix.PollFd{{Fd: int32(masterFD), Events: unix.POLLIN}}, 50)
						_, _ = unix.Read(masterFD, data[:])
					}
				}
				// All sent keys have been consumed. A nonconsuming readiness check
				// settles Darwin's kernel PENDIN reinput after TIOCSETA restores ICANON
				// (XNU tty.c ttnread); compare the complete state without masking bits.
				if n, err := unix.Poll([]unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}}, 0); err != nil || n != 0 {
					t.Fatal("input queue not empty after restoration", n, err)
				}
				after, stateErr := term.GetState(fd)
				afterFlags, flagErr := unix.FcntlInt(uintptr(fd), unix.F_GETFL, 0)
				if stateErr != nil || flagErr != nil || !reflect.DeepEqual(before, after) || afterFlags != flags {
					t.Fatal("split terminal input/descriptor state not restored", stateErr, flagErr, flags, afterFlags)
				}
				if startupErr != nil {
					t.Fatal("split terminal startup failed before release", startupErr)
				}
				if blocked {
					t.Fatal("acknowledged detach blocked on split terminal summary until output was drained")
				}
				if err == nil {
					// A prior PTY EAGAIN does not reserve later queue capacity. Only
					// after command completion may this reader prove full delivery.
					mode, modeErr := unix.IoctlGetTermios(fd, attachedGetTermios)
					if modeErr != nil {
						t.Fatal(modeErr)
					}
					want := "Detached " + id + "; scene remains running.\r\nStop: backlot stop --state-dir '" + root + "' " + id + "\r\n"
					// The presenter emits CRLF; restored OPOST/ONLCR adds a CR for LF.
					if mode.Oflag&unix.OPOST != 0 && mode.Oflag&unix.ONLCR != 0 {
						want = strings.ReplaceAll(want, "\n", "\r\n")
					}
					captureFlags, flagErr := unix.FcntlInt(uintptr(masterFD), unix.F_GETFL, 0)
					if flagErr != nil {
						t.Fatal(flagErr)
					}
					if err := unix.SetNonblock(masterFD, true); err != nil {
						t.Fatal(err)
					}
					defer func() {
						if _, err := unix.FcntlInt(uintptr(masterFD), unix.F_SETFL, captureFlags); err != nil {
							t.Error("restore post-exit capture flags", err)
						}
					}()
					var captured bytes.Buffer
					for !bytes.HasSuffix(captured.Bytes(), []byte(want)) {
						select {
						case <-guard.C:
							t.Fatal("completed detach omitted the complete exact summary")
						default:
						}
						var data [8192]byte
						n, readErr := unix.Read(masterFD, data[:])
						if n > 0 {
							_, _ = captured.Write(data[:n])
						}
						if errors.Is(readErr, unix.EINTR) {
							continue
						}
						if errors.Is(readErr, unix.EAGAIN) {
							_, _ = unix.Poll([]unix.PollFd{{Fd: int32(masterFD), Events: unix.POLLIN}}, 50)
						} else if readErr != nil || n == 0 {
							t.Fatal("read completed detach output", n, readErr)
						}
					}
					// Only the fixture's literal x padding may precede the exact bytes.
					for _, value := range captured.Bytes()[:captured.Len()-len(want)] {
						if value != 'x' {
							t.Fatal("unexpected output before detached summary")
						}
					}
				}
			} else {
				err = command.Run(context.Background(), []string{"attached", "--attached"})
			}
			if fault == "late-cancel" && err != nil {
				t.Fatal("known release became unknown", err)
			}
			if fault != "late-cancel" && fault != "split-stderr-backpressure" && err == nil {
				t.Fatal("fault became success")
			}
			wantRelease := fault == "lost-reply" || fault == "summary-output" || fault == "late-cancel" || fault == "known-failure" || fault == "split-stderr-backpressure"
			if wantRelease && (releases.Load() != 1 || stops.Load() != 0) || !wantRelease && (releases.Load() != 0 || stops.Load() != 1) {
				t.Fatal("release retried or cleanup authority changed", releases.Load(), stops.Load(), err)
			}
			if fault == "lost-reply" && !strings.Contains(err.Error(), "unknown") {
				t.Fatal("lost reply not unknown", err)
			}
			if fault == "summary-output" && !errors.Is(err, io.ErrClosedPipe) {
				t.Fatal("lost output failure", err)
			}
			if fault == "split-stderr-backpressure" {
				var released *releasedOutputError
				if releaseStage.Load() != 4 || err != nil && (!errors.As(err, &released) || !errors.Is(err, unix.EAGAIN)) {
					t.Fatal("full terminal did not report acknowledged bounded output failure", releaseStage.Load(), err)
				}
			}
			if fault == "known-failure" {
				var exit *ExitError
				if !errors.As(err, &exit) || exit.Code != 1 {
					t.Fatal("known failure became clean detach", err)
				}
			}
		})
	}
}
