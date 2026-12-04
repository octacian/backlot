//go:build !windows

package daemon

import (
	"context"
	"encoding/json"
	v1 "github.com/octacian/backlot/api/v1"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestSharedRecoveryWorkerPreservesConsumerFence(t *testing.T) {
	svc, instance, _ := exportFixture(t)
	state := svc.store
	unsettled := *instance.Execution
	unsettled.CleanupFailure = "consumer cleanup remains unresolved"
	if _, err := state.execution(instance.ID, instance.Status, &unsettled); err != nil {
		t.Fatal(err)
	}
	// Sorted generation IDs make the witness prove that the blocked generation
	// has been considered, without waiting out the worker's retry interval.
	blocked := sharedLockRecord(strings.Repeat("1", 64))
	witness := sharedLockRecord(strings.Repeat("e", 64))
	blocked.Server.Name, witness.Server.Name = "blocked-server", "witness-server"
	var blockedInspections atomic.Int32
	var phase atomic.Int32
	var observed [2]sync.Once
	seen := [2]chan struct{}{make(chan struct{}), make(chan struct{})}
	engine := forceEngine(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Error("unexpected provider mutation")
		}
		if strings.Contains(r.URL.Path, blocked.Server.Name) {
			blockedInspections.Add(1)
		} else if strings.Contains(r.URL.Path, witness.Server.Name) {
			index := phase.Load()
			observed[index].Do(func() { close(seen[index]) })
		}
		http.Error(w, "absent", http.StatusNotFound)
	})
	for _, r := range []*sharedServiceRecord{&blocked, &witness} {
		r.Endpoint = engine.DaemonHost()
		r.Configuration = sharedDigest(r.Declaration, r.Endpoint)
		r.Server.Removed = false
		r.ServerCreateOutcome = "never_submitted"
		if err := state.saveSharedFixture(*r); err != nil {
			t.Fatal(err)
		}
	}
	allocation := sharedAllocation{ServiceID: blocked.ID, Request: v1.ManagerRequest{Version: v1.ManagerProtocolVersion, Operation: "allocate", AllocationID: newID(), Ownership: newID(), Database: "bl" + newID()[:32], Username: "bl" + newID()[:32], Password: newID()}}
	if err := state.saveSharedAllocations(instance.ID, map[string]sharedAllocation{"db": allocation}); err != nil {
		t.Fatal(err)
	}
	runPass := func(index int32) {
		t.Helper()
		phase.Store(index)
		if err := state.prepareSharedRecovery(); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() { defer close(done); state.runSharedCleanup(ctx) }()
		select {
		case <-seen[index]:
			cancel()
			<-done
		case <-time.After(20 * time.Second):
			cancel()
			<-done
			t.Fatal("recovery worker did not reach independent witness")
		}
	}
	runPass(0)
	saved, err := state.sharedService(blocked.ID)
	if err != nil || !saved.RecoveryPending || blockedInspections.Load() != 0 {
		t.Fatal("recovery bypassed retained consumer fence", err, saved.RecoveryPending, blockedInspections.Load())
	}
	if _, err := state.execution(instance.ID, instance.Status, instance.Execution); err != nil {
		t.Fatal(err)
	}
	runPass(1)
	saved, err = state.sharedService(blocked.ID)
	if err != nil || saved.RecoveryPending || blockedInspections.Load() == 0 {
		t.Fatal("settled consumer still blocked recovery", err, saved.RecoveryPending, blockedInspections.Load())
	}
}

func TestSharedCreateObligation(t *testing.T) {
	for _, scenario := range []string{"unknown", "never_submitted", "rejected", "foreign", "unavailable", "late", "failed-pin"} {
		t.Run(scenario, func(t *testing.T) {
			state, err := openStore(shortTemp(t))
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = state.db.Close() }()
			record := sharedLockRecord(newID())
			record.Server = ownedResource{Kind: "container", Name: "pending", Token: newID()}
			if scenario == "never_submitted" || scenario == "rejected" {
				record.ServerCreateOutcome = scenario
			}
			if err := state.saveSharedFixture(record); err != nil {
				t.Fatal(err)
			}
			id := newID()
			d := forceEngine(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet {
					t.Error("unexpected provider mutation")
				}
				switch scenario {
				case "late", "failed-pin", "foreign":
					owner := record.Server.Token
					if scenario == "foreign" {
						owner = newID()
					}
					_ = json.NewEncoder(w).Encode(map[string]any{"Id": id, "Config": map[string]any{"Labels": map[string]string{"io.backlot.owner": owner}}})
				case "unavailable":
					http.Error(w, "unavailable", http.StatusServiceUnavailable)
				default:
					http.Error(w, "absent", http.StatusNotFound)
				}
			})
			if scenario == "failed-pin" {
				_ = state.db.Close()
			}
			err = state.pinSharedServer(context.Background(), d, &record, "explicit_shared_destroy")
			blocked := scenario == "unknown" || scenario == "foreign" || scenario == "unavailable" || scenario == "failed-pin"
			if (err != nil) != blocked {
				t.Fatalf("settlement error %v; blocked %v", err, blocked)
			}
			if scenario == "failed-pin" && record.Server.ID != "" {
				t.Fatal("failed commit granted in-memory authority")
			}
			if scenario == "late" {
				saved, err := state.sharedService(record.ID)
				if err != nil {
					t.Fatal(err)
				}
				if scenario == "late" && saved.Server.ID != id {
					t.Fatal("late effect not pinned")
				}

			}
		})
	}
}

func TestRetiredCleanupDoesNotInheritForce(t *testing.T) {
	state, err := openStore(shortTemp(t))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = state.db.Close() }()
	r := sharedLockRecord(newID())
	r.Server.ID, r.Server.Removed = newID(), false
	r.ServerCreateOutcome, r.CreateUncertain = "acknowledged", true
	var mutations atomic.Int32
	var removed atomic.Bool
	var foreign atomic.Bool
	seen := make(chan struct{}, 1)
	engine := forceEngine(t, func(w http.ResponseWriter, q *http.Request) {
		if q.Method != http.MethodGet {
			mutations.Add(1)
			if q.Method == http.MethodDelete {
				removed.Store(true)
			}
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if !strings.HasPrefix(q.URL.Path, "/containers/") {
			http.Error(w, "absent", http.StatusNotFound)
			return
		}
		if strings.Contains(q.URL.Path, r.Server.ID) && removed.Load() {
			http.Error(w, "absent", http.StatusNotFound)
			return
		}
		if removed.Load() && !foreign.Load() {
			http.Error(w, "absent", http.StatusNotFound)
			return
		}
		id := r.Server.ID
		if foreign.Load() {
			id = newID()
			select {
			case seen <- struct{}{}:
			default:
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"Id": id, "Config": map[string]any{"Labels": map[string]string{"io.backlot.owner": "foreign"}}, "State": map[string]bool{"Running": false}})
	})
	r.Endpoint = engine.DaemonHost()
	r.Configuration = sharedDigest(r.Declaration, r.Endpoint)
	if err = state.saveSharedFixture(r); err != nil {
		t.Fatal(err)
	}
	svc := &service{store: state}
	result, err := svc.sharedDestroy(context.Background(), v1.SharedDestroyRequest{APIVersion: v1.Version, ServiceID: r.ID, Force: true})
	if err != nil || !result.Services[0].CleanupPending || mutations.Load() != 2 {
		t.Fatal("explicit force did not retire exact pinned target", err, mutations.Load())
	}
	foreign.Store(true)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); state.runSharedCleanup(ctx) }()
	select {
	case <-seen:
	case <-time.After(20 * time.Second):
		cancel()
		<-done
		t.Fatal("worker did not reconcile retired name")
	}
	cancel()
	<-done
	if mutations.Load() != 2 {
		t.Fatal("background inherited force or removed foreign name")
	}
	saved, err := state.sharedService(r.ID)
	if err != nil || !saved.Retired || !saved.CreateUncertain {
		t.Fatal("foreign collision erased unresolved authority", err)
	}
}
