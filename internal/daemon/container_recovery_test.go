//go:build !windows

package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	v1 "github.com/octacian/backlot/api/v1"
	bolt "go.etcd.io/bbolt"
	berrors "go.etcd.io/bbolt/errors"
)

func TestContainerReleaseRequiresExactAbsence(t *testing.T) {
	for _, mode := range []string{"removed", "already-absent", "pending-name", "still-present", "inspection-unavailable", "foreign-token", "wrong-id", "collection-only", "collection-and-cleanup"} {
		t.Run(mode, func(t *testing.T) {
			id, token := newID(), newID()
			r := ownedResource{Kind: "container", ID: id, Name: "backlot-pending", Token: token, Component: "server", Attempt: newID()}
			if mode == "pending-name" {
				r.ID = ""
			}
			removed, deletes, finalInspections := false, 0, 0
			d := forceEngine(t, func(w http.ResponseWriter, req *http.Request) {
				switch {
				case strings.HasSuffix(req.URL.Path, "/json"):
					if removed {
						finalInspections++
					}
					if mode == "already-absent" || removed && mode != "still-present" && mode != "inspection-unavailable" && mode != "collection-and-cleanup" {
						w.WriteHeader(404)
						_, _ = w.Write([]byte(`{"message":"absent"}`))
						return
					}
					if removed && (mode == "inspection-unavailable" || mode == "collection-and-cleanup") {
						w.WriteHeader(503)
						_, _ = w.Write([]byte(`{"message":"private-provider-detail"}`))
						return
					}
					observedID, observedToken := id, token
					if mode == "wrong-id" {
						observedID = newID()
					}
					if mode == "foreign-token" {
						observedToken = newID()
					}
					_ = json.NewEncoder(w).Encode(map[string]any{"Id": observedID, "Config": map[string]any{"Labels": map[string]string{"io.backlot.owner": observedToken}}, "State": map[string]any{"Running": false}})
				case strings.HasSuffix(req.URL.Path, "/logs"):
					w.WriteHeader(503)
					_, _ = w.Write([]byte(`{"message":"private-log-detail"}`))
				case strings.HasSuffix(req.URL.Path, "/stop"):
					if req.URL.Path != "/containers/"+id+"/stop" {
						t.Error("stop targeted an unpinned name")
					}
					w.WriteHeader(204)
				case req.Method == http.MethodDelete:
					if req.URL.Path != "/containers/"+id || req.URL.Query().Get("force") == "1" {
						t.Error("removal broadened target/authority")
					}
					removed = true
					deletes++
					w.WriteHeader(204)
				default:
					t.Error("unexpected request", req.Method, req.URL.Path)
					w.WriteHeader(500)
				}
			})
			var collection, cleanup error
			if strings.HasPrefix(mode, "collection-") {
				state := &store{directory: shortTemp(t)}
				collection, cleanup = state.recoverContainer(context.Background(), newID(), d, r)
				if collection == nil || collection.Error() != "recovery container logs could not be retained" {
					t.Fatal("collection gap missing or exposed raw detail")
				}
			} else {
				cleanup = removeContainer(context.Background(), d, r)
			}
			wantFailure := mode == "still-present" || mode == "inspection-unavailable" || mode == "foreign-token" || mode == "wrong-id" || mode == "collection-and-cleanup"
			if (cleanup != nil) != wantFailure {
				t.Fatal("incorrect cleanup result", cleanup)
			}
			noDelete := mode == "foreign-token" || mode == "wrong-id" || mode == "already-absent"
			if noDelete && deletes != 0 || !noDelete && (deletes != 1 || finalInspections == 0) {
				t.Fatal("ownership/removal/absence checks missing", deletes, finalInspections)
			}
		})
	}
}

func TestInterruptedRecoverySelectsOnlyDurableObligations(t *testing.T) {
	state, err := openStore(shortTemp(t))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = state.db.Close() }()
	id, attempt := newID(), newID()
	for _, mode := range []string{"empty-legacy", "pending-launch", "pending-container", "removed-container", "pending-network", "retained-volume", "ordinary-stopped", "no-execution"} {
		t.Run(mode, func(t *testing.T) {
			r := record{Instance: v1.Instance{ID: id, Status: v1.Interrupted, Execution: &v1.ExecutionResult{Attempt: attempt}}}
			journal := runtimeRecord{Attempt: attempt}
			generation := resourceGeneration{ID: newID(), Resources: map[string]ownedResource{}, Initialized: map[string]bool{}}
			switch mode {
			case "pending-launch":
				journal.LaunchPending = true
			case "pending-container", "removed-container":
				generation.Containers = []ownedResource{{Kind: "container", Name: "owned", Token: newID(), Attempt: attempt, Removed: mode == "removed-container"}}
			case "pending-network", "ordinary-stopped":
				generation.Resources["network"] = ownedResource{Kind: "network", Name: "owned", Token: newID()}
				if mode == "ordinary-stopped" {
					r.Instance.Status = v1.Stopped
				}
			case "retained-volume":
				generation.Resources["data"] = ownedResource{Kind: "volume", Name: "owned", Token: newID()}
			case "no-execution":
				r.Instance.Execution = nil
			}
			var needed bool
			if err := state.db.Update(func(tx *bolt.Tx) error {
				if err := put(tx, "runtime", id, journal); err != nil {
					return err
				}
				if err := put(tx, "resources", id, generation); err != nil {
					return err
				}
				var err error
				needed, err = runtimeRecoveryRequired(tx, r)
				return err
			}); err != nil {
				t.Fatal(err)
			}
			want := mode == "pending-launch" || mode == "pending-container" || mode == "pending-network"
			if needed != want {
				t.Fatal("wrong recovery selection", needed, want)
			}
		})
	}
}

func TestUnknownContainerCreateSettlement(t *testing.T) {
	for _, mode := range []string{"unknown", "rejected", "acknowledged", "foreign", "provider", "late-effect", "failed-pin"} {
		t.Run(mode, func(t *testing.T) {
			root := shortTemp(t)
			config := writeFixture(t, root)
			state, err := openStore(shortTemp(t))
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = state.db.Close() }()
			svc := &service{store: state, lease: time.Minute}
			prepared, err := svc.prepare(context.Background(), request(root, config, "dev"))
			if err != nil {
				t.Fatal(err)
			}
			id, token, effect := prepared.Instance.ID, newID(), newID()
			removed, seenPin := false, false
			g := resourceGeneration{ID: newID(), Resources: map[string]ownedResource{}, Initialized: map[string]bool{}, Containers: []ownedResource{{Kind: "container", Name: "pending", Token: token, Attempt: newID()}}}
			d := forceEngine(t, func(w http.ResponseWriter, r *http.Request) {
				if mode == "provider" {
					w.WriteHeader(503)
					return
				}
				if strings.HasSuffix(r.URL.Path, "/json") {
					if removed || mode != "late-effect" && mode != "failed-pin" && mode != "foreign" {
						w.WriteHeader(404)
						return
					}
					observed := token
					if mode == "foreign" {
						observed = newID()
					}
					_ = json.NewEncoder(w).Encode(map[string]any{"Id": effect, "Config": map[string]any{"Labels": map[string]string{"io.backlot.owner": observed}}, "State": map[string]any{"Running": false}})
					return
				}
				if strings.HasSuffix(r.URL.Path, "/stop") {
					persisted, readErr := state.resources(id)
					if readErr != nil || persisted.Containers[0].ID != effect {
						t.Error("effect not durably pinned before mutation", readErr)
					} else {
						seenPin = true
					}
					w.WriteHeader(204)
					return
				}
				if r.Method == http.MethodDelete {
					removed = true
					w.WriteHeader(204)
					return
				}
				t.Error("unexpected mutation", r.Method, r.URL.Path)
				w.WriteHeader(500)
			})
			g.Endpoint = d.DaemonHost()
			if mode == "rejected" {
				g.Containers[0].CreateOutcome = "rejected"
			}
			if err = state.saveResources(id, g); err != nil {
				t.Fatal(err)
			}
			if mode == "failed-pin" {
				path := state.db.Path()
				if err = state.db.Close(); err != nil {
					t.Fatal(err)
				}
				state.db, err = bolt.Open(path, 0600, &bolt.Options{ReadOnly: true})
				if err != nil {
					t.Fatal(err)
				}
				if err = state.cleanupContainers(context.Background(), id, &g, d); !errors.Is(err, berrors.ErrDatabaseReadOnly) || removed {
					t.Fatal("failed pin allowed cleanup", err, removed)
				}
				if g.Containers[0].ID != "" {
					t.Error("failed pin published removal authority in memory")
				}
				if err = state.db.Close(); err != nil {
					t.Fatal(err)
				}
				state.db, err = bolt.Open(path, 0600, nil)
				if err != nil {
					t.Fatal(err)
				}
			}
			if mode == "acknowledged" || mode == "foreign" || mode == "provider" {
				err = state.acknowledgeContainerCreates(context.Background(), id)
			} else {
				err = state.cleanupContainers(context.Background(), id, &g, d)
			}
			wantError := mode == "unknown" || mode == "foreign" || mode == "provider"
			if (err != nil) != wantError {
				t.Fatal("incorrect settlement", err)
			}
			stored, err := state.resources(id)
			if err != nil {
				t.Fatal(err)
			}
			if stored.Containers[0].Removed == wantError {
				t.Fatal("incorrect durable obligation")
			}
			if mode == "acknowledged" && stored.Containers[0].CreateOutcome != "operator_acknowledged" {
				t.Fatal("operator authority missing")
			}
			if wantError && (stored.Containers[0].CreateOutcome != "" || removed) {
				t.Fatal("uncertain/foreign effect was waived")
			}
			if (mode == "late-effect" || mode == "failed-pin") && (!removed || !seenPin || stored.Containers[0].ID != effect) {
				t.Fatal("late effect was not pinned and removed")
			}
		})
	}
}

func TestDestroyUnknownContainerCreateAuthority(t *testing.T) {
	for _, mode := range []string{"ordinary", "force", "named", "acknowledged"} {
		t.Run(mode, func(t *testing.T) {
			svc, id := historyFixture(t)
			d := forceEngine(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet {
					t.Error("unexpected provider mutation", r.Method)
				}
				w.WriteHeader(404)
			})
			g := resourceGeneration{ID: newID(), Endpoint: d.DaemonHost(), Resources: map[string]ownedResource{}, Initialized: map[string]bool{}, Containers: []ownedResource{{Kind: "container", Name: "pending", Token: newID(), Attempt: newID()}}}
			if err := svc.store.saveResources(id, g); err != nil {
				t.Fatal(err)
			}
			q := v1.DestroyRequest{APIVersion: v1.Version, Contract: v1.DestroyContract, InstanceID: id, Force: mode == "force", AcknowledgeUnknownContainerCreates: mode == "acknowledged" || mode == "named"}
			if mode == "named" {
				i, _ := svc.store.inspect(id)
				q.InstanceID = ""
				q.Target = &v1.SceneTarget{CWD: i.Checkout.Path, Scene: i.Plan.Scene}
			}
			body, _ := json.Marshal(q)
			req := httptest.NewRequest(http.MethodPost, "/v1/destroy", bytes.NewReader(body))
			req.Header.Set("X-Backlot-API-Version", v1.Version)
			req.Header.Set("Content-Type", "application/json")
			out := httptest.NewRecorder()
			handler(svc, v1.DaemonStatusResponse{}, func() {}).ServeHTTP(out, req)
			if mode == "acknowledged" {
				if out.Code != 200 {
					t.Fatal("explicit authority failed", out.Code, out.Body.String())
				}
				i, err := svc.store.inspect(id)
				if err != nil || i.Status != v1.Destroyed {
					t.Fatal("destroy not completed", err)
				}
				return
			}
			if out.Code == 200 {
				t.Fatal("implicit/wrong-target authority accepted")
			}
			stored, err := svc.store.resources(id)
			if err != nil || stored.Containers[0].Removed || stored.Containers[0].CreateOutcome != "" {
				t.Fatal("rejected request changed authority", err)
			}
		})
	}
}
