//go:build darwin || linux

package daemon

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"sync"
	"testing"
	"time"

	v1 "github.com/octacian/backlot/api/v1"
	"github.com/octacian/backlot/internal/client"
)

func testShutdownCLICommitBoundary(t *testing.T, binary string) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	for _, mode := range []string{"precommit", "postcommit", "failure", "joined"} {
		t.Run(mode, func(t *testing.T) {
			directory, err := os.MkdirTemp("/tmp", "bl-shutdown-")
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			release := make(chan struct{})
			var once sync.Once
			ready := make(chan *service, 1)
			served := make(chan error, 1)
			serveJoined := false
			phase := "owners"
			if mode != "precommit" && mode != "joined" {
				phase = "gateway"
			}
			go func() {
				served <- Serve(ctx, Options{Directory: directory, serviceReady: func(s *service) {
					s.beforeShutdownPhase = func(name string) error {
						if name == phase {
							<-release
							if mode == "failure" {
								return errors.New("owned phase cleanup failure")
							}
						}
						return nil
					}
					ready <- s
				}})
			}()
			defer func() {
				once.Do(func() { close(release) })
				cancel()
				if serveJoined {
					_ = os.RemoveAll(directory)
					return
				}
				select {
				case <-served:
					_ = os.RemoveAll(directory)
				case <-time.After(30 * time.Second):
					t.Error("retained daemon owner did not join; fixture preserved", directory)
				}
			}()
			var svc *service
			select {
			case svc = <-ready:
			case err := <-served:
				serveJoined = true
				t.Fatal("daemon exited before readiness", err)
			case <-time.After(15 * time.Second):
				t.Fatal("daemon did not become ready")
			}
			var original *shutdownOperation
			if mode == "joined" {
				q := reserveShutdown(t, svc)
				original, err = svc.beginShutdown(q, func() {})
				if err != nil {
					t.Fatal(err)
				}
			}
			cli := client.New(SocketPath(directory))
			defer cli.Close()
			startup, stop := context.WithTimeout(context.Background(), 15*time.Second)
			defer stop()
			for {
				if _, err := cli.Status(startup); err == nil {
					break
				}
				select {
				case <-startup.Done():
					t.Fatal(startup.Err())
				case <-time.After(10 * time.Millisecond):
				}
			}
			command := exec.Command(binary, "infra", "stop", "--state-dir", directory, "--json")
			var diagnostic bytes.Buffer
			command.Stderr = &diagnostic
			stdout, err := command.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			if err := command.Start(); err != nil {
				t.Fatal(err)
			}
			var child chan error
			waited := false
			defer func() {
				if waited {
					return
				}
				// Close the reader before Wait so a failed assertion cannot strand the scanner.
				_ = stdout.Close()
				if child == nil {
					child = waitFixtureChild(command)
				}
				cleanupFixtureChild(t, command, child)
			}()
			records := make(chan v1.InfraStopRecord, 32)
			readDone := make(chan error, 1)
			go func() {
				scanner := bufio.NewScanner(stdout)
				for scanner.Scan() {
					var event v1.InfraStopRecord
					if err := json.Unmarshal(scanner.Bytes(), &event); err != nil {
						readDone <- err
						close(records)
						return
					}
					records <- event
				}
				readDone <- scanner.Err()
				close(records)
			}()
			signalled, acknowledged, completed := false, false, false
			var terminal v1.InfraStopRecord
			observation, stopObservation := context.WithTimeout(context.Background(), 30*time.Second)
			defer stopObservation()
		observe:
			for {
				select {
				case event, ok := <-records:
					if !ok {
						break observe
					}
					if event.Type == "phase" && event.Phase == phase && event.State == "running" && !signalled {
						if mode == "joined" {
							// Observation must survive loss of its redundant control handle.
							svc.shutdownMu.Lock()
							for id, control := range svc.shutdownControls {
								if control.operation == original && control != original.control {
									delete(svc.shutdownControls, id)
								}
							}
							svc.shutdownMu.Unlock()
						}
						if err := command.Process.Signal(os.Interrupt); err != nil {
							t.Fatal(err)
						}
						signalled = true
					}
					if event.Type == "control" {
						want := "acknowledged"
						if mode == "joined" {
							want = "observation_only"
						} else if mode != "precommit" {
							want = "too_late"
						}
						if event.Observation == nil || event.Observation.Cancellation != want {
							t.Fatal(event)
						}
						acknowledged = true
						if mode != "joined" {
							once.Do(func() { close(release) })
						}
					}
					if event.Type == "cleanup" {
						terminal = event
					}
					if event.Type == "completion" {
						completed = true
					}
				case <-observation.Done():
					t.Fatal("CLI did not settle", observation.Err())
				}
			}
			if err := <-readDone; err != nil {
				t.Fatal(err)
			}
			// StdoutPipe must be drained before Wait closes its read side.
			child = waitFixtureChild(command)
			select {
			case err = <-child:
				waited = true
			case <-time.After(15 * time.Second):
				t.Fatal("CLI closed output without exiting")
			}
			code := 0
			var exit *exec.ExitError
			if errors.As(err, &exit) {
				code = exit.ExitCode()
			} else if err != nil {
				t.Fatal(err)
			}
			want := 0
			if mode == "precommit" || mode == "joined" {
				want = 130
			}
			if mode == "failure" {
				want = 1
			}
			if code != want || !signalled || !acknowledged || !completed || terminal.Cancelled != (mode == "precommit") || (terminal.Error != nil) != (mode == "failure") {
				t.Fatal("shutdown outcome", code, want, terminal, diagnostic.String())
			}
			if mode == "joined" {
				select {
				case <-original.done:
					t.Fatal("joiner cancelled or unblocked initiating owner")
				default:
				}
				once.Do(func() { close(release) })
				shutdownDone(t, original)
				if shutdownTerminal(original).Cancelled {
					t.Fatal("joiner acquired cancellation authority")
				}
			}
			if mode == "precommit" {
				if _, err := cli.Status(context.Background()); err != nil {
					t.Fatal("administration lost", err)
				}
			}
			t.Logf("actual CLI %s: exit %d, cancellation observed, cleanup error %t", mode, code, terminal.Error != nil)
		})
	}
}
