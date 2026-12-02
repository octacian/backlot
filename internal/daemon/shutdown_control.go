package daemon

import (
	v1 "github.com/octacian/backlot/api/v1"
	"net/http"
	"time"
)

// shutdownControl reserves initiation before effects. The service mutex serializes
// cancellation with commitment; joined observers never acquire initiator authority.
type shutdownControl struct {
	expires   time.Time
	operation *shutdownOperation
	cancelled bool
}

func (s *service) shutdownControl(q v1.ShutdownControlRequest) (v1.ShutdownControlResponse, error) {
	if err := q.Validate(); err != nil {
		return v1.ShutdownControlResponse{}, err
	}
	s.shutdownMu.Lock()
	defer s.shutdownMu.Unlock()
	out := v1.ShutdownControlResponse{APIVersion: v1.Version, DaemonGeneration: s.generation, OperationID: q.OperationID}
	if q.OperationID == "" {
		if s.shutdownControls == nil {
			s.shutdownControls = map[string]*shutdownControl{}
		}
		if len(s.shutdownControls) >= 1024 {
			return out, problem("busy", "shutdown control capacity exhausted")
		}
		out.OperationID, out.State = newID(), "pending"
		s.shutdownControls[out.OperationID] = &shutdownControl{expires: time.Now().Add(time.Minute)}
		return out, nil
	}
	c := s.shutdownControls[q.OperationID]
	if q.DaemonGeneration != s.generation || c == nil || c.operation == nil && !time.Now().Before(c.expires) {
		return out, problem("not_found", "shutdown control unavailable; cancellation not acknowledged")
	}
	out.State = "cancelled"
	if c.operation != nil && c.operation.control != c {
		out.State = "observation_only"
	} else if c.operation != nil && (c.operation.committed || c.operation.finished) {
		out.State = "too_late"
	} else {
		c.cancelled = true
	}
	return out, nil
}
func (s *service) expireShutdownControls() {
	s.shutdownMu.Lock()
	defer s.shutdownMu.Unlock()
	for id, c := range s.shutdownControls {
		if c.operation == nil && !time.Now().Before(c.expires) || c.operation != nil && c.operation.finished && c.operation.observers == 0 {
			delete(s.shutdownControls, id)
		}
	}
}
func (s *service) handleShutdownControl(w http.ResponseWriter, r *http.Request) {
	var q v1.ShutdownControlRequest
	if !decode(w, r, &q) || !compatible(w, q.APIVersion) {
		return
	}
	out, err := s.shutdownControl(q)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, out)
}

// shutdownCheckpoint admits only an independent next action, never abandons an
// already issued stop or cleanup. It shares the commitment/cancellation lock.
func (s *service) shutdownCheckpoint(o *shutdownOperation) bool {
	s.shutdownMu.Lock()
	defer s.shutdownMu.Unlock()
	return o.committed || o.control == nil || !o.control.cancelled
}
func (s *service) commitShutdown(o *shutdownOperation) bool {
	s.shutdownMu.Lock()
	defer s.shutdownMu.Unlock()
	if o.control != nil && o.control.cancelled && !o.committed {
		return false
	}
	o.committed = true
	if o.stop != nil {
		o.stop()
	}
	return true
}
