//go:build !windows

package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
)

func TestSharedCreateObligation(t *testing.T) {
	for _, scenario := range []string{"unknown", "never_submitted", "rejected", "acknowledge", "foreign", "unavailable", "late", "failed-pin"} {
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
			err = state.pinSharedServer(context.Background(), d, &record, "explicit_shared_destroy", scenario == "acknowledge" || scenario == "foreign" || scenario == "unavailable")
			blocked := scenario == "unknown" || scenario == "foreign" || scenario == "unavailable" || scenario == "failed-pin"
			if (err != nil) != blocked {
				t.Fatalf("settlement error %v; blocked %v", err, blocked)
			}
			if scenario == "failed-pin" && record.Server.ID != "" {
				t.Fatal("failed commit granted in-memory authority")
			}
			if scenario == "late" || scenario == "acknowledge" {
				saved, err := state.sharedService(record.ID)
				if err != nil {
					t.Fatal(err)
				}
				if scenario == "late" && saved.Server.ID != id {
					t.Fatal("late effect not pinned")
				}
				if scenario == "acknowledge" && (saved.Server.ID != "" || saved.ServerCreateOutcome != "operator_acknowledged") {
					t.Fatal("operator authority confused with observed identity")
				}
			}
		})
	}
}
