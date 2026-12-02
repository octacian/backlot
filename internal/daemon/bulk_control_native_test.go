//go:build darwin || linux

package daemon

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	v1 "github.com/octacian/backlot/api/v1"
	bolt "go.etcd.io/bbolt"
	"golang.org/x/sys/unix"
)

func TestBulkCLISignalControl(t *testing.T) {
	binary := buildFixtureBinary(t, t.TempDir(), "../../cmd/backlot")
	for _, mode := range []string{"before-acceptance", "sigterm", "lost-ack", "escape-blocked-cancel-output", "escape-known-failure", "escape-final-error-output"} {
		t.Run(mode, func(t *testing.T) {
			blockedOutput := mode == "escape-blocked-cancel-output" || mode == "escape-final-error-output"
			s, root, config := sceneFixture(t)
			instance := cleanupPrepared(t, s, root, config, true)
			// A preparing metadata record is an eligible bulk target; completed preparation is settled.
			instance.Status, instance.Operation.Status = v1.Preparing, v1.Preparing
			if err := s.store.db.Update(func(tx *bolt.Tx) error {
				r, err := load(tx, instance.ID)
				if err != nil {
					return err
				}
				r.Instance = instance
				return put(tx, "instances", instance.ID, r)
			}); err != nil {
				t.Fatal(err)
			}
			selected := make(chan struct{})
			release := make(chan struct{})
			var once sync.Once
			unblock := func() { once.Do(func() { close(release) }) }
			defer unblock()
			if mode != "before-acceptance" && mode != "escape-final-error-output" {
				count := 0
				s.beforeBulkTarget = func() {
					count++
					if mode != "escape-known-failure" || count == 2 {
						close(selected)
						<-release
					}
				}
				if mode == "escape-known-failure" {
					if err := s.store.db.Update(func(tx *bolt.Tx) error {
						return tx.Bucket([]byte("instances")).Put([]byte(strings.Repeat("0", 64)), []byte("broken"))
					}); err != nil {
						t.Fatal(err)
					}
				}
			}
			controlEntered := make(chan struct{})
			controlRelease := make(chan struct{})
			controlReturned := make(chan struct{})
			var controlOnce sync.Once
			unblockControl := func() { controlOnce.Do(func() { close(controlRelease) }) }
			defer unblockControl()
			base := handler(s, v1.DaemonStatusResponse{}, func() {})
			listener, err := net.Listen("unix", SocketPath(s.directory))
			if err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(SocketPath(s.directory), 0600); err != nil {
				t.Fatal(err)
			}
			var cancelCalls int
			var callsMu sync.Mutex
			server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/v1/runtime/stop-all" && mode == "escape-final-error-output" {
					w.Header().Set("X-Backlot-API-Version", v1.Version)
					w.Header().Set("Content-Type", "application/x-ndjson")
					_, _ = w.Write([]byte("broken\n"))
					close(selected)
					return
				}
				if r.URL.Path == "/v1/runtime/stop-all" && mode == "before-acceptance" {
					close(selected)
					<-release
				}
				if r.URL.Path == "/v1/runtime/stop-all/control" {
					var q v1.BulkControlRequest
					data := new(bytes.Buffer)
					_, _ = data.ReadFrom(r.Body)
					_ = r.Body.Close()
					r.Body = io.NopCloser(bytes.NewReader(data.Bytes()))
					if json.Unmarshal(data.Bytes(), &q) == nil && q.OperationID != "" {
						callsMu.Lock()
						cancelCalls++
						callsMu.Unlock()
						if blockedOutput {
							defer close(controlReturned)
							close(controlEntered)
							<-controlRelease
						}
						if mode == "lost-ack" {
							if _, err := s.bulkControl(q); err != nil {
								t.Error(err)
							}
							conn, _, err := w.(http.Hijacker).Hijack()
							if err != nil {
								t.Error(err)
								return
							}
							_ = conn.Close()
							unblock()
							return
						}
					}
				}
				base.ServeHTTP(w, r)
			})}
			serveDone := make(chan error, 1)
			go func() { serveDone <- server.Serve(listener) }()
			defer func() { unblockControl(); unblock(); _ = server.Close(); <-serveDone; s.waitOwners() }()
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, binary, "stop", "--all", "--state-dir", s.directory, "--json")
			var diagnostic bytes.Buffer
			cmd.Stderr = &diagnostic
			var reader io.ReadCloser
			var writer *os.File
			if blockedOutput {
				pipeReader, pipeWriter, pipeErr := os.Pipe()
				if pipeErr != nil {
					t.Fatal(pipeErr)
				}
				reader, writer = pipeReader, pipeWriter
				defer func() { _ = reader.Close() }()
				defer func() { _ = writer.Close() }()
				// Fill the owned pipe before passing it to the child: no reader can unblock stdout.
				fd := int(writer.Fd())
				if err := unix.SetNonblock(fd, true); err != nil {
					t.Fatal(err)
				}
				for {
					if _, err := unix.Write(fd, bytes.Repeat([]byte{'x'}, 4096)); err != nil {
						break
					}
				}
				if err := unix.SetNonblock(fd, false); err != nil {
					t.Fatal(err)
				}
				cmd.Stdout = writer
			} else {
				reader, err = cmd.StdoutPipe()
				if err != nil {
					t.Fatal(err)
				}
			}
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			joined := false
			defer func() {
				if !joined {
					_ = cmd.Process.Kill()
					_ = cmd.Wait()
				}
			}()
			select {
			case <-selected:
			case <-ctx.Done():
				t.Fatal("submission did not reach controlled boundary")
			}
			signal := syscall.SIGINT
			if mode == "sigterm" {
				signal = syscall.SIGTERM
			}
			if err := cmd.Process.Signal(signal); err != nil {
				t.Fatal(err)
			}
			if blockedOutput {
				select {
				case <-controlEntered:
				case <-ctx.Done():
					t.Fatal("first cancellation exchange not dispatched")
				}
				if err := cmd.Process.Signal(syscall.SIGINT); err != nil {
					t.Fatal(err)
				}
			}
			records := []v1.StopAllRecord{}
			if !blockedOutput {
				scanner := bufio.NewScanner(reader)
				for scanner.Scan() {
					var r v1.StopAllRecord
					if err := json.Unmarshal(scanner.Bytes(), &r); err != nil {
						t.Fatal(err, string(scanner.Bytes()))
					}
					if r.Validate() != nil {
						var envelope v1.ErrorResponse
						if mode == "lost-ack" && json.Unmarshal(scanner.Bytes(), &envelope) == nil && envelope.Error.Code == "result_unknown" {
							continue
						}
						t.Fatal("invalid typed CLI event", r, string(scanner.Bytes()))
					}
					records = append(records, r)
					if r.Type == "control" {
						if mode == "escape-known-failure" {
							if err := cmd.Process.Signal(syscall.SIGINT); err != nil {
								t.Fatal(err)
							}
						} else {
							unblock()
						}
					}
				}
				if err := scanner.Err(); err != nil {
					t.Fatal(err)
				}
			}
			err = cmd.Wait()
			joined = true
			want := 130
			if mode == "sigterm" {
				want = 143
			}
			if mode == "lost-ack" || mode == "escape-known-failure" {
				want = 1
			}
			if cmd.ProcessState.ExitCode() != want || ctx.Err() != nil {
				t.Fatal("wrong interruption result", err, cmd.ProcessState.ExitCode(), ctx.Err(), diagnostic.String())
			}
			if blockedOutput {
				if !strings.Contains(diagnostic.String(), "cancellation unknown") || !strings.Contains(diagnostic.String(), "cleanup may continue") {
					t.Fatal(diagnostic.String())
				}
			} else if mode != "lost-ack" && !strings.Contains(diagnostic.String(), "Cancellation acknowledged") {
				t.Fatal(diagnostic.String())
			}
			if blockedOutput {
				current, err := s.store.inspect(instance.ID)
				if err != nil || current.Status != instance.Status {
					t.Fatal("observer escape released held target", current.Status, instance.Status, err)
				}
				// Unknown acknowledgement permits ongoing work. Deliver the held intent
				// before admitting the target so the cancellation assertion has an owner.
				unblockControl()
				select {
				case <-controlReturned:
				case <-time.After(15 * time.Second):
					t.Fatal("held cancellation did not finish")
				}
			}
			unblock()
			s.waitOwners()
			if mode == "escape-known-failure" {
				if err := s.store.db.Update(func(tx *bolt.Tx) error { return tx.Bucket([]byte("instances")).Delete([]byte(strings.Repeat("0", 64))) }); err != nil {
					t.Fatal(err)
				}
			}
			callsMu.Lock()
			count := cancelCalls
			callsMu.Unlock()
			if count != 1 {
				t.Fatal("signal repeated cancellation mutation", count)
			}
			current, err := s.store.inspect(instance.ID)
			if err != nil || current.Status != instance.Status {
				t.Fatal("cancelled target was mutated", current.Status, instance.Status, err)
			}
			if mode == "escape-known-failure" {
				last := records[len(records)-1]
				if last.Observation == nil || !last.Observation.Escaped || last.Observation.Cancellation != "acknowledged" || last.Observation.Completion != "unknown" {
					t.Fatal("escape lost known acknowledgement", last)
				}
			}
			if mode == "sigterm" {
				last := records[len(records)-1]
				if last.Summary == nil || !last.Summary.Cancelled || last.Summary.Unattempted != 1 {
					t.Fatal(last)
				}
			}
		})
	}
}
