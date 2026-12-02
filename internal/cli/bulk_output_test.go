//go:build darwin || linux

package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	v1 "github.com/octacian/backlot/api/v1"
	"github.com/octacian/backlot/internal/daemon"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestBulkEscapeOutputPreservesDescriptorFlags(t *testing.T) {
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = reader.Close(); _ = writer.Close() }()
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
	flags, err := unix.FcntlInt(uintptr(fd), unix.F_GETFL, 0)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { defer close(done); bestEffortBulkWarning(writer, "cleanup may continue\n") }()
	select {
	case <-done:
	case <-time.After(15 * time.Second):
		t.Fatal("observer escape waited for full output pipe")
	}
	after, err := unix.FcntlInt(uintptr(fd), unix.F_GETFL, 0)
	if err != nil || flags != after {
		t.Fatal("escape changed shared output descriptor flags", flags, after, err)
	}
}

// bulkObservedWriter exposes the actual accepted output boundary to the caller.
type bulkObservedWriter struct {
	bytes.Buffer
	accepted chan struct{}
	once     sync.Once
}

func (w *bulkObservedWriter) Write(data []byte) (int, error) {
	n, err := w.Buffer.Write(data)
	var record v1.StopAllRecord
	if json.Unmarshal(data, &record) == nil && record.Type == "accepted" {
		w.once.Do(func() { close(w.accepted) })
	}
	return n, err
}

func TestBulkCallerContextEndsObservation(t *testing.T) {
	directory, err := os.MkdirTemp("/tmp", "bl-bulk-observe-")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.RemoveAll(directory) }()
	listener, err := net.Listen("unix", daemon.SocketPath(directory))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(daemon.SocketPath(directory), 0600); err != nil {
		t.Fatal(err)
	}
	generation, operation := strings.Repeat("a", 64), strings.Repeat("b", 64)
	var cancellationRequests atomic.Int32
	disconnected := make(chan struct{})
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Backlot-API-Version", v1.Version)
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/runtime/stop-all/control":
			var q v1.BulkControlRequest
			if json.NewDecoder(r.Body).Decode(&q) != nil || q.Validate() != nil {
				t.Error("invalid control setup")
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			state := "pending"
			if q.OperationID != "" {
				cancellationRequests.Add(1)
				state = "cancelled"
			}
			_ = json.NewEncoder(w).Encode(v1.BulkControlResponse{APIVersion: v1.Version, DaemonGeneration: generation, OperationID: operation, State: state})
		case "/v1/runtime/stop-all":
			w.Header().Set("Content-Type", "application/x-ndjson")
			_ = json.NewEncoder(w).Encode(v1.StopAllRecord{APIVersion: v1.Version, Type: "accepted", DaemonGeneration: generation, OperationID: operation})
			_ = http.NewResponseController(w).Flush()
			<-r.Context().Done()
			close(disconnected)
		default:
			t.Error("unexpected endpoint", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	})}
	served := make(chan error, 1)
	go func() { served <- server.Serve(listener) }()
	ctx, cancel := context.WithCancel(context.Background())
	outputWriter := &bulkObservedWriter{accepted: make(chan struct{})}
	var diagnostic bytes.Buffer
	command := NewCommand(v1.VersionResponse{}, outputWriter, &diagnostic)
	done := make(chan error, 1)
	go func() {
		done <- command.Run(ctx, []string{"backlot", "stop", "--all", "--state-dir", directory, "--json"})
	}()
	joined := false
	defer func() {
		cancel()
		_ = server.Close()
		<-served
		if !joined {
			select {
			case <-done:
			case <-time.After(15 * time.Second):
				t.Error("observation owner did not join after server close")
			}
		}
	}()
	select {
	case <-outputWriter.accepted:
	case <-time.After(15 * time.Second):
		t.Fatal("accepted operation not observed")
	}
	cancel()
	select {
	case err := <-done:
		joined = true
		var detail *v1.PlanError
		if !errors.As(err, &detail) || detail.Code != "invalid_response" {
			t.Fatal("caller cancellation did not preserve unknown completion", err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("caller cancellation left observation waiting")
	}
	decoder := json.NewDecoder(bytes.NewReader(outputWriter.Bytes()))
	var accepted v1.StopAllRecord
	var terminal v1.ErrorResponse
	if decoder.Decode(&accepted) != nil || accepted.Type != "accepted" || accepted.OperationID != operation || decoder.Decode(&terminal) != nil || terminal.APIVersion != v1.Version || terminal.Error.Code != "invalid_response" {
		t.Fatal("observation loss invented a final result", outputWriter.String())
	}
	var extra v1.StopAllRecord
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		t.Fatal("unexpected terminal mutation result", extra, err)
	}
	select {
	case <-disconnected:
	case <-time.After(15 * time.Second):
		t.Fatal("caller cancellation left HTTP observation connected")
	}
	if cancellationRequests.Load() != 0 {
		t.Fatal("caller cancellation mutated the accepted operation", cancellationRequests.Load())
	}
}
