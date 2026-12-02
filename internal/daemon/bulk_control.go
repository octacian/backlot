package daemon

import (
	"context"
	"net/http"
	"sync/atomic"
	"time"

	v1 "github.com/octacian/backlot/api/v1"
)

// bulkControl uses service.mu for acceptance, cancellation and checkpoint admission.
// Provider calls never hold that mutex. Accepted controls have no expiry deadline.
type bulkControl struct {
	expires                       time.Time
	accepted, finished, observing bool
	cancelled                     atomic.Bool
}

func (s *service) bulkControl(q v1.BulkControlRequest) (v1.BulkControlResponse, error) {
	if err := q.Validate(); err != nil {
		return v1.BulkControlResponse{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := v1.BulkControlResponse{APIVersion: v1.Version, DaemonGeneration: s.generation, OperationID: q.OperationID}
	if q.OperationID == "" {
		if s.closing {
			return out, problem("shutting_down", "daemon is shutting down")
		}
		if s.bulkControls == nil {
			s.bulkControls = map[string]*bulkControl{}
		}
		// Bound abandoned setup memory independently of accepted operation duration.
		if len(s.bulkControls) >= 1024 {
			return out, problem("busy", "bulk control capacity exhausted; inspect activity")
		}
		out.OperationID, out.State = newID(), "pending"
		s.bulkControls[out.OperationID] = &bulkControl{expires: time.Now().Add(time.Minute)}
		return out, nil
	}
	c := s.bulkControls[q.OperationID]
	if q.DaemonGeneration != s.generation || c == nil || !c.accepted && !time.Now().Before(c.expires) {
		return out, problem("not_found", "bulk operation unavailable; cancellation not acknowledged")
	}
	out.State = "cancelled"
	if c.finished {
		out.State = "too_late"
	} else {
		c.cancelled.Store(true)
	}
	return out, nil
}

// bulkCheckpoint linearizes admission of the next independent action with cancellation.
func (s *service) bulkCheckpoint(c *bulkControl) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return c == nil || !c.cancelled.Load()
}

func (s *service) releaseBulk(id string, observerEnded bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if c := s.bulkControls[id]; c != nil {
		if observerEnded {
			c.observing = false
		} else {
			c.finished = true
		}
		if c.finished && !c.observing {
			delete(s.bulkControls, id)
		}
	}
}

func (s *service) expireBulkControls() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, c := range s.bulkControls {
		if !c.accepted && !time.Now().Before(c.expires) {
			delete(s.bulkControls, id)
		}
	}
}

func (s *service) handleBulkControl(w http.ResponseWriter, r *http.Request) {
	var q v1.BulkControlRequest
	if !decode(w, r, &q) || !compatible(w, q.APIVersion) {
		return
	}
	out, err := s.bulkControl(q)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, out)
}

// stopCheckpoint admits independent stop steps; omitted callbacks preserve exact-ID behavior.
func stopCheckpoint(checkpoints []func() bool) bool {
	for _, checkpoint := range checkpoints {
		if !checkpoint() {
			return false
		}
	}
	return true
}

// bulkStopStepsKey adds only bulk stop admission to existing resource checkpoints.
type bulkStopStepsKey struct{}

func bulkStopContext(ctx context.Context, checkpoints []func() bool) context.Context {
	if len(checkpoints) == 0 {
		return ctx
	}
	return context.WithValue(ctx, bulkStopStepsKey{}, checkpoints)
}
