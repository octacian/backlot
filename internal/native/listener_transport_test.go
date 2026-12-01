//go:build darwin || linux

package native

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestSessionListenerTransportPrivacy(t *testing.T) {
	for _, mode := range []string{"deadline", "cancel", "read-close", "write-reset"} {
		t.Run(mode, func(t *testing.T) {
			root, err := os.MkdirTemp("/tmp", "bl-native-")
			if err != nil {
				t.Fatal(err)
			}
			joined := true
			t.Cleanup(func() {
				if !joined {
					t.Log("preserved unjoined socket fixture", root)
					return
				}
				if err := os.RemoveAll(root); err != nil {
					t.Error(err)
				}
			})
			socket := filepath.Join(root, "private.sock")
			listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: socket, Net: "unix"})
			if err != nil {
				t.Fatal(err)
			}
			id := Identity{Protocol: 1, PID: 42, Purpose: "application", Control: socket, Token: strings.Repeat("a", 64), Birth: "private-birth", Component: "api", Attempt: strings.Repeat("b", 64)}
			if mode == "write-reset" {
				// Exceed the socket buffers, but prepare the payload before the
				// request budget starts so setup cannot masquerade as a reset.
				id.Birth = strings.Repeat("private-birth", 1<<16)
			}
			group := &Group{Identity: id}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			done := make(chan error, 1)
			received := make(chan struct{})
			serverReady := make(chan struct{})
			joined = false
			go func() {
				close(serverReady)
				conn, err := listener.AcceptUnix()
				if err != nil {
					done <- err
					return
				}
				defer func() { _ = conn.Close(); done <- err }()
				_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
				if mode == "write-reset" {
					err = conn.SetReadBuffer(1024)
					if err == nil {
						var b [1]byte
						_, err = conn.Read(b[:])
					}
				} else {
					var request cleanupRequest
					err = json.NewDecoder(conn).Decode(&request)
				}
				close(received)
				if err == nil && (mode == "deadline" || mode == "cancel") {
					if mode == "cancel" {
						cancel()
					}
					var b [1]byte
					_, err = conn.Read(b[:])
					if errors.Is(err, io.EOF) {
						err = nil
					}
				}
			}()
			t.Cleanup(func() {
				cancel()
				_ = listener.Close()
				select {
				case err := <-done:
					joined = true
					if err != nil {
						t.Error("socket fixture", err)
					}
				case <-time.After(3 * time.Second):
					t.Error("socket fixture not joined")
				}
			})
			select {
			case <-serverReady:
			case <-time.After(time.Second):
				t.Fatal("socket fixture not ready")
			}
			budget := time.Second
			if mode == "deadline" {
				budget = 100 * time.Millisecond
			}
			requestCtx, requestCancel := context.WithTimeout(ctx, budget)
			defer requestCancel()
			owned, conflict, err := group.ListenerEndpoint(requestCtx, "127.0.0.1:12345")
			if err == nil || owned || conflict {
				t.Fatal("transport failure accepted", owned, conflict, err)
			}
			select {
			case <-received:
			default:
				t.Fatal("request did not reach fixture")
			}
			for _, secret := range []string{socket, root, "private-birth", id.Token, id.Attempt} {
				if strings.Contains(err.Error(), secret) {
					t.Fatal("private transport information escaped")
				}
			}
			var transport *net.OpError
			if mode == "read-close" {
				if !errors.Is(err, io.EOF) {
					t.Fatal("private EOF cause lost", err)
				}
			} else if !errors.As(err, &transport) {
				t.Fatal("private transport cause lost", err)
			}
			if mode == "write-reset" && !errors.Is(err, syscall.EPIPE) && !errors.Is(err, syscall.ECONNRESET) {
				t.Fatal("private reset cause lost", err)
			}
			if mode == "deadline" && !transport.Timeout() {
				t.Fatal("deadline classification lost", err)
			}
			if mode == "cancel" && !errors.Is(err, context.Canceled) {
				t.Fatal("cancellation classification lost", err)
			}
			expected := "session listener observation unavailable"
			if mode == "write-reset" {
				expected = "session listener authority unavailable"
			}
			if err.Error() != expected {
				t.Fatal("wrong bounded transport branch", err)
			}
		})
	}
}

func TestSessionListenerDialPrivacy(t *testing.T) {
	root, err := os.MkdirTemp("/tmp", "bl-listener-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(root); err != nil {
			t.Error(err)
		}
	})
	socket := filepath.Join(root, "private-canary.sock")
	group := &Group{Identity: Identity{Purpose: "application", Control: socket}}
	for _, mode := range []string{"cancel", "deadline", "missing"} {
		t.Run(mode, func(t *testing.T) {
			ctx := context.Background()
			want := error(os.ErrNotExist)
			switch mode {
			case "cancel":
				canceled, cancel := context.WithCancel(ctx)
				cancel()
				ctx = canceled
				want = context.Canceled
			case "deadline":
				expired, cancel := context.WithDeadline(ctx, time.Now().Add(-time.Second))
				defer cancel()
				ctx = expired
				want = context.DeadlineExceeded
			}
			owned, conflict, err := group.ListenerEndpoint(ctx, "127.0.0.1:12345")
			if owned || conflict || err == nil || !errors.Is(err, want) {
				t.Fatalf("dial classification: owned=%v conflict=%v err=%v", owned, conflict, err)
			}
			if err.Error() != "session listener authority unavailable" || strings.Contains(err.Error(), root) {
				t.Fatal("private dial details escaped", err)
			}
		})
	}
}

func TestSessionListenerObservationClassification(t *testing.T) {
	for _, mode := range []string{"retry", "terminal", "mismatch", "absent"} {
		t.Run(mode, func(t *testing.T) {
			root, err := os.MkdirTemp("/tmp", "bl-listener-")
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = os.RemoveAll(root) }()
			socket := filepath.Join(root, "control")
			listener, err := net.Listen("unix", socket)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = listener.Close() }()
			id := Identity{Protocol: 1, PID: 42, Purpose: "application", Control: socket, Token: strings.Repeat("a", 64), Birth: "fixture-birth", Component: "api", Attempt: strings.Repeat("b", 64)}
			done := make(chan error, 1)
			go func() {
				conn, err := listener.Accept()
				if err != nil {
					done <- err
					return
				}
				defer func() { _ = conn.Close() }()
				_ = conn.SetDeadline(time.Now().Add(15 * time.Second))
				var request cleanupRequest
				if err := json.NewDecoder(conn).Decode(&request); err != nil {
					done <- err
					return
				}
				proof := cleanupProof{Identity: id, Error: "query failed", ObservationUnavailable: mode == "retry" || mode == "mismatch"}
				if mode == "mismatch" {
					proof.Identity.Token = "different"
				}
				if mode == "absent" {
					proof.Error = ""
					proof.ObservationUnavailable = true
					proof.Owned = true
				}
				done <- json.NewEncoder(conn).Encode(proof)
			}()
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			owned, _, err := (&Group{Identity: id}).ListenerEndpoint(ctx, "127.0.0.1:12345")
			if errors.Is(err, ErrListenerObservationUnavailable) != (mode == "retry") {
				t.Fatal("incorrect retry classification", err)
			}
			if mode == "absent" {
				if err != nil || !owned {
					t.Fatal("successful observation rejected", err)
				}
			} else if err == nil || owned {
				t.Fatal("failed observation accepted", err)
			}
			select {
			case err := <-done:
				if err != nil {
					t.Fatal(err)
				}
			case <-ctx.Done():
				t.Fatal("fixture did not join")
			}
		})
	}
}

func TestListenerQueryUnavailable(t *testing.T) {
	root := t.TempDir()
	t.Setenv("PATH", root)
	if _, err := listenerOutput(context.Background(), 12345); err == nil || errors.Is(err, ErrListenerObservationUnavailable) {
		t.Fatal("missing lsof must be terminal", err)
	}
	if err := os.WriteFile(filepath.Join(root, "lsof"), []byte("#!/bin/sh\nexit 2\n"), 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := listenerOutput(context.Background(), 12345); !errors.Is(err, ErrListenerObservationUnavailable) {
		t.Fatal("failed query not retryable", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := listenerOutput(ctx, 12345); !errors.Is(err, context.Canceled) {
		t.Fatal("cancellation cause lost", err)
	}
}

func TestListenerObservationMembershipDeadline(t *testing.T) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = listener.Close() }()
	inspected := false
	owned, conflict, err := listenerStateWith(context.Background(), 15*time.Second, syscall.Getpgrp(), listener.Addr().(*net.TCPAddr).Port, "127.0.0.1", func(int) (int, error) {
		// Reaching membership proves lsof already returned a listener. Expire the
		// membership operation here rather than racing a short lsof deadline.
		inspected = true
		expired, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
		defer cancel()
		return 0, expired.Err()
	})
	if !inspected || owned || conflict || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal("membership deadline not exercised", inspected, owned, conflict, err)
	}
	if !retryableListenerObservation(err) {
		t.Fatal("guardian query deadline was terminal", err)
	}
	if retryableListenerObservation(errors.New("missing prerequisite")) || retryableListenerObservation(context.Canceled) {
		t.Fatal("terminal observation became retryable")
	}
}
