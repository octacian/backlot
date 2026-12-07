//go:build darwin || linux

package daemon

import (
	"context"
	"github.com/octacian/backlot/internal/native"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"testing"

	v1 "github.com/octacian/backlot/api/v1"
	bolt "go.etcd.io/bbolt"
)

func relinquishedNativeFixture(t *testing.T) (*service, v1.Instance, *v1.NativeSurvivorAcknowledgement) {
	t.Helper()
	s, instance, _ := exportFixture(t)
	original := *instance.Execution
	original.CollectionFailure = "original missing output"
	original.TerminalExitCode = new(17)
	original.NativeCleanup = []v1.NativeCleanupResult{{Component: "test", Attempt: original.Attempt, Confidence: v1.CleanupAuthorityLost, Reason: "guardian_authority_lost", Detail: "Original authority lost."}}
	if _, err := s.store.execution(instance.ID, v1.Failed, &original); err != nil {
		t.Fatal(err)
	}
	j, err := s.store.runtime(instance.ID)
	if err != nil {
		t.Fatal(err)
	}
	j.Attempt = original.Attempt
	j.LaunchPending = true
	if err := s.store.saveRuntime(instance.ID, j); err != nil {
		t.Fatal(err)
	}
	forced, err := s.stopRuntimeRequest(context.Background(), v1.StopRequest{InstanceID: instance.ID, ExpectedAttempt: original.Attempt, Force: true})
	if err != nil {
		t.Fatal(err)
	}
	ack := &v1.NativeSurvivorAcknowledgement{InstanceID: instance.ID, Attempt: original.Attempt, History: forced.NativeOwnershipWarnings}
	return s, forced, ack
}

func TestNativeSurvivorAcknowledgementScope(t *testing.T) {
	for _, mode := range []string{"history", "attempt", "instance", "empty", "unrelinquished-launch"} {
		t.Run(mode, func(t *testing.T) {
			s, instance, ack := relinquishedNativeFixture(t)
			switch mode {
			case "history":
				if err := s.store.db.Update(func(tx *bolt.Tx) error {
					r, err := load(tx, instance.ID)
					if err != nil {
						return err
					}
					a := r.NativeAbandonments[0]
					a.RecordedAt += "changed"
					r.NativeAbandonments = append(r.NativeAbandonments, a)
					return put(tx, "instances", instance.ID, r)
				}); err != nil {
					t.Fatal(err)
				}
			case "attempt":
				ack.Attempt = newID()
			case "instance":
				ack.InstanceID = newID()
			case "empty":
				ack.History = nil
			case "unrelinquished-launch":
				j, err := s.store.runtime(instance.ID)
				if err != nil {
					t.Fatal(err)
				}
				j.LaunchPending = true
				if err := s.store.saveRuntime(instance.ID, j); err != nil {
					t.Fatal(err)
				}
			}
			expected := "conflict"
			if mode == "empty" {
				expected = "invalid_request"
			}
			if mode == "unrelinquished-launch" {
				expected = "cleanup_failed"
			}
			_, err := s.destroyAcknowledged(context.Background(), instance.ID, false, nil, false, ack)
			code(t, err, expected)
			got, err := s.store.inspect(instance.ID)
			if err != nil || got.Status == v1.Destroyed {
				t.Fatal("rejected consent destroyed target", err)
			}
		})
	}
}

func TestNativeSurvivorAcknowledgementInvocationOnly(t *testing.T) {
	s, instance, ack := relinquishedNativeFixture(t)
	before := historyRecord(t, s.store, instance.ID)
	beforeRuntime, err := s.store.runtime(instance.ID)
	if err != nil {
		t.Fatal(err)
	}
	ctx, err := s.store.acknowledgeNativeDeletion(context.Background(), instance.ID, ack)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.store.guardAbandonedDataContext(ctx, instance.ID); err != nil {
		t.Fatal(err)
	}
	code(t, s.store.guardAbandonedData(instance.ID), "native_ownership_relinquished")
	after := historyRecord(t, s.store, instance.ID)
	if !reflect.DeepEqual(before, after) {
		t.Fatal("consent persisted or rewrote history")
	}
	// An independent resource ownership failure still blocks acknowledged deletion.
	g, err := s.store.resources(instance.ID)
	if err != nil {
		t.Fatal(err)
	}
	g.ID = newID()
	g.Initialized = map[string]bool{}
	g.Resources = map[string]ownedResource{"data": {Kind: "directory", Name: t.TempDir(), Token: newID()}}
	if err := s.store.saveResources(instance.ID, g); err != nil {
		t.Fatal(err)
	}
	_, err = s.destroyAcknowledged(context.Background(), instance.ID, false, nil, false, ack)
	code(t, err, "cleanup_failed")
	after = historyRecord(t, s.store, instance.ID)
	if !reflect.DeepEqual(before.NativeAbandonments, after.NativeAbandonments) || after.Instance.Execution.TerminalExitCode == nil || *after.Instance.Execution.TerminalExitCode != 17 || after.Instance.Execution.CollectionFailure != "original missing output" {
		t.Fatal("partial cleanup rewrote original history")
	}
	j, err := s.store.runtime(instance.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(j.Release, beforeRuntime.Release) {
		t.Fatal("consent fabricated verified consumer release")
	}
	code(t, s.store.guardAbandonedData(instance.ID), "native_ownership_relinquished")
}

func TestNativeSurvivorAcknowledgementDoesNotSignalSurvivor(t *testing.T) {
	s, instance, ack := relinquishedNativeFixture(t)
	child := exec.Command("sh", "-c", "printf ready; exec sleep 60")
	ready, err := child.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- child.Wait() }()
	t.Cleanup(func() { _ = child.Process.Kill(); <-done })
	if _, err := io.ReadFull(ready, make([]byte, 5)); err != nil {
		t.Fatal(err)
	}
	// The child is directly retained by this test; its observed PID in an abandoned
	// record grants Backlot no authority to signal it during destructive recovery.
	if err := s.store.db.Update(func(tx *bolt.Tx) error {
		r, err := load(tx, instance.ID)
		if err != nil {
			return err
		}
		r.NativeAbandonments[0].Groups = []native.Identity{{PID: child.Process.Pid, Birth: "unavailable-original-authority"}}
		return put(tx, "instances", instance.ID, r)
	}); err != nil {
		t.Fatal(err)
	}
	g, err := s.store.resources(instance.ID)
	if err != nil {
		t.Fatal(err)
	}
	token := newID()
	data := filepath.Join(s.directory, "data", token)
	if err := os.MkdirAll(data, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(data, ".backlot-owner"), []byte(token), 0600); err != nil {
		t.Fatal(err)
	}
	g.ID = newID()
	g.Initialized = map[string]bool{}
	g.Resources = map[string]ownedResource{"data": {Kind: "directory", Name: data, Token: token}}
	if err := s.store.saveResources(instance.ID, g); err != nil {
		t.Fatal(err)
	}
	got, err := s.destroyAcknowledged(context.Background(), instance.ID, false, nil, false, ack)
	if err != nil || got.Status != v1.Destroyed {
		t.Fatal("explicit survivor deletion", err)
	}
	if _, err := os.Stat(data); !os.IsNotExist(err) {
		t.Fatal("owned data survived acknowledged deletion", err)
	}
	select {
	case err := <-done:
		done <- err
		t.Fatal("deletion signalled abandoned child", err)
	default:
	}
}
