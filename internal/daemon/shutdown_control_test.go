//go:build darwin || linux

package daemon

import (
	"context"
	"errors"
	v1 "github.com/octacian/backlot/api/v1"
	"sync"
	"testing"
	"time"
)

func reserveShutdown(t *testing.T, s *service) v1.InfraRequest {
	t.Helper()
	r, err := s.shutdownControl(v1.ShutdownControlRequest{APIVersion: v1.Version, Contract: v1.InfraStopContract})
	if err != nil {
		t.Fatal(err)
	}
	return v1.InfraRequest{APIVersion: v1.Version, Contract: v1.InfraStopContract, DaemonGeneration: r.DaemonGeneration, OperationID: r.OperationID}
}
func cancelShutdown(t *testing.T, s *service, q v1.InfraRequest) string {
	t.Helper()
	r, err := s.shutdownControl(v1.ShutdownControlRequest{APIVersion: v1.Version, Contract: v1.InfraStopContract, DaemonGeneration: q.DaemonGeneration, OperationID: q.OperationID})
	if err != nil {
		t.Fatal(err)
	}
	return r.State
}
func shutdownDone(t *testing.T, o *shutdownOperation) {
	t.Helper()
	select {
	case <-o.done:
	case <-time.After(15 * time.Second):
		t.Fatal("shutdown owner not settled")
	}
}
func shutdownTerminal(o *shutdownOperation) v1.InfraStopRecord {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.records[len(o.records)-1]
}
func TestShutdownControlCommitAndJoin(t *testing.T) {
	for _, phase := range []string{"owners", "gateway"} {
		t.Run(phase, func(t *testing.T) {
			s, _, _ := sceneFixture(t)
			s.generation = newID()
			old, finish, err := s.beginWorkload(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			finish()
			reached, release := make(chan struct{}), make(chan struct{})
			var once sync.Once
			defer once.Do(func() { close(release) })
			s.beforeShutdownPhase = func(name string) error {
				if name == phase {
					close(reached)
					<-release
				}
				return nil
			}
			q := reserveShutdown(t, s)
			o, err := s.beginShutdown(q, func() {})
			if err != nil {
				t.Fatal(err)
			}
			awaitControlled(t, reached, "shutdown phase not reached")
			joined := reserveShutdown(t, s)
			same, err := s.beginShutdown(joined, func() {})
			if err != nil || same != o {
				t.Fatal("duplicate shutdown owner", err)
			}
			if got := cancelShutdown(t, s, joined); got != "observation_only" {
				t.Fatal("joiner acquired cancellation authority", got)
			}
			// Cancellation must remain reachable while another lifecycle holds service.mu.
			s.mu.Lock()
			state := cancelShutdown(t, s, q)
			s.mu.Unlock()
			want := "cancelled"
			if phase == "gateway" {
				want = "too_late"
			}
			if state != want {
				t.Fatal(state, want)
			}
			once.Do(func() { close(release) })
			shutdownDone(t, o)
			terminal := shutdownTerminal(o)
			if terminal.Cancelled != (phase == "owners") || terminal.Error != nil {
				t.Fatal(terminal)
			}
			if phase == "owners" {
				code(t, s.checkWorkload(context.WithoutCancel(old)), "admission_closed")
				_, done, err := s.beginMutation(context.Background())
				if err != nil {
					t.Fatal("admission did not reopen", err)
				}
				done()
			} else if _, _, err := s.beginMutation(context.Background()); err == nil {
				t.Fatal("committed shutdown reopened admission")
			}
		})
	}
}
func TestShutdownCancelThenLegacyFreshIdentity(t *testing.T) {
	s, _, _ := sceneFixture(t)
	s.generation = newID()
	q := reserveShutdown(t, s)
	if cancelShutdown(t, s, q) != "cancelled" {
		t.Fatal("pending cancellation rejected")
	}
	o, err := s.beginShutdown(q, func() {})
	if err != nil {
		t.Fatal(err)
	}
	shutdownDone(t, o)
	terminal := shutdownTerminal(o)
	if !terminal.Cancelled {
		t.Fatal(terminal)
	}
	s.beforeShutdownPhase = nil
	next := s.startShutdown()
	shutdownDone(t, next)
	if next == o || next.accepted.OperationID == o.accepted.OperationID || shutdownTerminal(o) != terminal {
		t.Fatal("cancelled identity resumed or relabeled")
	}
	if next.err != nil {
		t.Fatal(next.err)
	}
}
func TestShutdownLegacyWinsAndCancellationRetainsFailure(t *testing.T) {
	for _, legacy := range []bool{false, true} {
		t.Run(map[bool]string{false: "cancel", true: "legacy"}[legacy], func(t *testing.T) {
			s, _, _ := sceneFixture(t)
			s.generation = newID()
			reached, release := make(chan struct{}), make(chan struct{})
			var once sync.Once
			defer once.Do(func() { close(release) })
			s.beforeShutdownPhase = func(name string) error {
				if name == "owners" {
					close(reached)
					<-release
					return errors.New("owned cleanup failed")
				}
				return nil
			}
			q := reserveShutdown(t, s)
			o, err := s.beginShutdown(q, func() {})
			if err != nil {
				t.Fatal(err)
			}
			awaitControlled(t, reached, "owner phase not reached")
			if legacy && s.startShutdown() != o {
				t.Fatal("legacy duplicated live shutdown")
			}
			want := "cancelled"
			if legacy {
				want = "too_late"
			}
			if got := cancelShutdown(t, s, q); got != want {
				t.Fatal(got, want)
			}
			once.Do(func() { close(release) })
			shutdownDone(t, o)
			terminal := shutdownTerminal(o)
			if terminal.Error == nil || terminal.Cancelled == legacy {
				t.Fatal("failure or cancellation identity lost", terminal)
			}
		})
	}
}
func TestShutdownReservationsExpireAndFenceGeneration(t *testing.T) {
	s, _, _ := sceneFixture(t)
	s.generation = newID()
	q := reserveShutdown(t, s)
	wrong := q
	wrong.DaemonGeneration = newID()
	if _, err := s.beginShutdown(wrong, func() {}); err == nil {
		t.Fatal("replacement accepted")
	}
	s.shutdownMu.Lock()
	s.shutdownControls[q.OperationID].expires = time.Now().Add(-time.Second)
	s.shutdownMu.Unlock()
	if _, err := s.beginShutdown(q, func() {}); err == nil {
		t.Fatal("expired reservation executed")
	}
	s.expireShutdownControls()
	s.shutdownMu.Lock()
	remaining := len(s.shutdownControls)
	s.shutdownMu.Unlock()
	if remaining != 0 || s.shutdown != nil || s.closing {
		t.Fatal("expired setup retained authority or effected shutdown")
	}
}
