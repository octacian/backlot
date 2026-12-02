package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sync"
	"time"

	v1 "github.com/octacian/backlot/api/v1"
)

// shutdownOperation belongs to the server, outside the mutation set it joins.
// Like bulk stop, compact buffering separates cleanup from observer backpressure.
type shutdownOperation struct {
	beforePhase         func(string) error
	mu                  sync.Mutex
	records             []v1.InfraStopRecord
	changed             chan struct{}
	done                chan struct{}
	err                 error
	accepted            v1.InfraStopRecord
	control             *shutdownControl
	committed, finished bool
	observers           int // guarded by service.shutdownMu
	stop                func()
}

func (o *shutdownOperation) emit(r v1.InfraStopRecord) {
	o.mu.Lock()
	defer o.mu.Unlock()
	r.APIVersion, r.DaemonGeneration, r.OperationID = o.accepted.APIVersion, o.accepted.DaemonGeneration, o.accepted.OperationID
	o.records = append(o.records, r)
	close(o.changed)
	o.changed = make(chan struct{})
}
func (o *shutdownOperation) next(ctx context.Context, index int) (v1.InfraStopRecord, error) {
	for {
		o.mu.Lock()
		if index < len(o.records) {
			r := o.records[index]
			o.mu.Unlock()
			return r, nil
		}
		changed := o.changed
		o.mu.Unlock()
		select {
		case <-changed:
		case <-ctx.Done():
			return v1.InfraStopRecord{}, ctx.Err()
		}
	}
}
func shutdownError(err error) *v1.PlanError {
	if err == nil {
		return nil
	}
	// Keep progress compact; detailed ownership and collection diagnostics remain in inspect.
	code := "cleanup_failed"
	var detail *v1.PlanError
	if errors.As(err, &detail) {
		code = detail.Code
	}
	return &v1.PlanError{Code: code, Message: "cleanup incomplete; inspect activity and recorded workloads in the same state directory before explicit recovery"}
}
func (o *shutdownOperation) phase(name string, run func() error) error {
	o.emit(v1.InfraStopRecord{Type: "phase", Phase: name, State: "running"})
	var err error
	if o.beforePhase != nil {
		err = o.beforePhase(name)
	}
	if err == nil {
		err = run()
	}
	state := "succeeded"
	if err != nil {
		state = "failed"
	}
	o.emit(v1.InfraStopRecord{Type: "phase", Phase: name, State: state, Error: shutdownError(err)})
	return err
}

// startShutdown retains the historical committed entry point for foreground
// termination, faults and legacy callers. A cancelled operation keeps its identity.
func (s *service) startShutdown() *shutdownOperation {
	for {
		s.mu.Lock()
		s.shutdownMu.Lock()
		o := s.shutdown
		if o != nil && o.control != nil && o.control.cancelled && !o.committed {
			s.shutdownMu.Unlock()
			s.mu.Unlock()
			<-o.done
			s.mu.Lock()
			if s.shutdown == o {
				s.shutdown = nil
			}
			s.mu.Unlock()
			continue
		}
		if o == nil {
			o = s.newShutdownLocked(nil, nil)
		}
		o.committed = true
		if o.stop != nil {
			o.stop()
		}
		s.shutdownMu.Unlock()
		s.mu.Unlock()
		return o
	}
}
func (s *service) newShutdownLocked(c *shutdownControl, stop func()) *shutdownOperation {
	s.closing = true
	s.admissionGeneration++ // revoked tickets stay revoked when admission reopens
	o := &shutdownOperation{beforePhase: s.beforeShutdownPhase, control: c, stop: stop, changed: make(chan struct{}), done: make(chan struct{}), accepted: v1.InfraStopRecord{APIVersion: v1.Version, Type: "accepted", DaemonGeneration: s.generation, OperationID: newID()}}
	if c != nil {
		o.accepted.OperationID = s.shutdownControlID(c)
		c.operation = o
	}
	s.shutdown = o
	o.emit(o.accepted)
	go func() {
		err := s.shutdownCleanup(o)
		s.mu.Lock()
		s.shutdownMu.Lock()
		cancelled := !o.committed && c != nil && c.cancelled
		// Individually unjoined owners keep their existing instance fences. Revoked
		// tickets cannot revive when administration accepts new work again.
		if cancelled {
			s.closing = false
		}
		o.finished = true
		o.err = err
		s.shutdownMu.Unlock()
		s.mu.Unlock()
		o.emit(v1.InfraStopRecord{Type: "cleanup", Cancelled: cancelled, Error: shutdownError(err)})
		close(o.done)
	}()
	return o
}

// shutdownControlID is called only while service.shutdownMu protects the registry.
func (s *service) shutdownControlID(c *shutdownControl) string {
	for id, entry := range s.shutdownControls {
		if entry == c {
			return id
		}
	}
	return ""
}
func (s *service) beginShutdown(q v1.InfraRequest, stop func()) (*shutdownOperation, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.shutdownMu.Lock()
	defer s.shutdownMu.Unlock()
	c := s.shutdownControls[q.OperationID]
	if q.DaemonGeneration != s.generation || c == nil || c.operation != nil || !time.Now().Before(c.expires) {
		return nil, problem("not_found", "shutdown reservation unavailable or already used")
	}
	o := s.shutdown
	if o != nil && o.finished && !o.committed {
		o = nil
	}
	if o == nil {
		o = s.newShutdownLocked(c, stop)
	} else {
		if c.cancelled {
			return nil, problem("cancelled", "shutdown observation cancelled before joining")
		}
		c.operation = o
	}
	o.observers++
	return o, nil
}
func (s *service) stop() error {
	o := s.startShutdown()
	<-o.done
	return o.err
}
func (s *service) writeShutdown(w http.ResponseWriter, r *http.Request, o *shutdownOperation) {
	defer func() { s.shutdownMu.Lock(); o.observers--; s.shutdownMu.Unlock() }()
	w.Header().Set("Content-Type", "application/x-ndjson")
	controller := http.NewResponseController(w)
	for index := 0; ; index++ {
		event, err := o.next(r.Context(), index)
		if err != nil {
			return
		}
		if err := controller.SetWriteDeadline(time.Now().Add(5 * time.Second)); err != nil && !errors.Is(err, http.ErrNotSupported) {
			return
		}
		if json.NewEncoder(w).Encode(event) != nil || controller.Flush() != nil {
			return
		}
		if err := controller.SetWriteDeadline(time.Time{}); err != nil && !errors.Is(err, http.ErrNotSupported) {
			return
		}
		if event.Type == "cleanup" {
			return
		}
	}
}

func (s *service) shutdownTarget(id string, err error) {
	s.mu.Lock()
	o := s.shutdown
	s.mu.Unlock()
	if o == nil {
		return
	}
	outcome := "stopped"
	if err == context.Canceled {
		outcome = "unattempted"
		err = nil
	} else if err != nil {
		outcome = "failed"
	}
	o.emit(v1.InfraStopRecord{Type: "target", Target: &v1.InfraTarget{ID: id, Outcome: outcome, Error: shutdownError(err)}})
}
