package client

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	v1 "github.com/octacian/backlot/api/v1"
)

func TestBulkReservationPrecedesEffects(t *testing.T) {
	id := strings.Repeat("a", 64)
	for _, mode := range []string{"supported", "unsupported", "wrong-generation", "lost-reservation"} {
		t.Run(mode, func(t *testing.T) {
			paths := []string{}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				paths = append(paths, r.URL.Path)
				w.Header().Set("X-Backlot-API-Version", v1.Version)
				w.Header().Set("Content-Type", "application/json")
				if r.URL.Path == "/v1/runtime/stop-all/control" {
					if mode == "unsupported" {
						w.WriteHeader(http.StatusNotFound)
						_ = json.NewEncoder(w).Encode(v1.ErrorResponse{APIVersion: v1.Version, Error: v1.PlanError{Code: "not_found", Message: "unknown endpoint"}})
						return
					}
					if mode == "lost-reservation" {
						_, _ = w.Write([]byte("broken"))
						return
					}
					_ = json.NewEncoder(w).Encode(v1.BulkControlResponse{APIVersion: v1.Version, DaemonGeneration: id, OperationID: id, State: "pending"})
					return
				}
				var q v1.StopAllRequest
				if json.NewDecoder(r.Body).Decode(&q) != nil || q.OperationID != id || q.DaemonGeneration != id {
					t.Error("execution did not use reserved authority")
				}
				w.Header().Set("Content-Type", "application/x-ndjson")
				event := v1.StopAllRecord{APIVersion: v1.Version, Type: "accepted", DaemonGeneration: id, OperationID: id}
				if mode == "wrong-generation" {
					event.DaemonGeneration = strings.Repeat("b", 64)
				}
				_ = json.NewEncoder(w).Encode(event)
				summary := (v1.StopAllResponse{SelectionComplete: true, AdmissionsJoined: true}).Summary()
				event.Type, event.Summary = "summary", &summary
				_ = json.NewEncoder(w).Encode(event)
			}))
			defer server.Close()
			c := &Client{http: server.Client()}
			c.http.Transport = activityTransport{base: server.Client().Transport, url: server.URL}
			_, err := c.StopAll(context.Background(), v1.StopAllRequest{APIVersion: v1.Version, All: true, Contract: v1.StopAllContract}, nil)
			if mode == "supported" && err != nil || mode != "supported" && err == nil {
				t.Fatal(err)
			}
			if mode == "unsupported" || mode == "lost-reservation" {
				if len(paths) != 1 {
					t.Fatal("setup failure submitted or retried work", paths)
				}
			} else if len(paths) != 2 {
				t.Fatal("unexpected retry", paths)
			}
		})
	}
}
