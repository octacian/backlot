package daemon

import (
	"context"
	v1 "github.com/octacian/backlot/api/v1"
	"net/http"
	"time"
)

// lifecycleControl carries only cancellation authority; existing domain owners
// retain all resource effects and joins. lifecycleMu never surrounds provider work.
type lifecycleControl struct {
	observing                       bool
	observational                   bool
	kind                            string
	expires                         time.Time
	ctx                             context.Context
	cancel                          context.CancelFunc
	accepted, requestDone, finished bool
	execution                       *execution
	persistent                      bool
	cleanup                         *cleanupOperation
	effectCancel                    context.CancelFunc
}
type lifecycleKey struct{}

func (c *lifecycleControl) settled() bool {
	if c.finished {
		return true
	}
	if !c.requestDone {
		return false
	}
	if c.execution != nil {
		select {
		case <-c.execution.done:
			return true
		default:
		}
		return c.persistent && c.execution.startupReady.Load()
	}
	if c.cleanup != nil {
		c.cleanup.mu.Lock()
		defer c.cleanup.mu.Unlock()
		return c.cleanup.finished
	}
	return true
}
func (s *service) lifecycleControl(q v1.LifecycleControlRequest) (v1.LifecycleControlResponse, error) {
	if err := q.Validate(); err != nil {
		return v1.LifecycleControlResponse{}, err
	}
	s.lifecycleMu.Lock()
	defer s.lifecycleMu.Unlock()
	out := v1.LifecycleControlResponse{APIVersion: v1.Version}
	if q.Identity == nil {
		if s.lifecycleControls == nil {
			s.lifecycleControls = map[string]*lifecycleControl{}
		}
		if len(s.lifecycleControls) >= 1024 {
			return out, problem("busy", "lifecycle control capacity exhausted")
		}
		out.Identity = v1.LifecycleIdentity{DaemonGeneration: s.generation, OperationID: newID()}
		out.State = "pending"
		ctx, cancel := context.WithCancel(context.Background())
		s.lifecycleControls[out.Identity.OperationID] = &lifecycleControl{kind: q.Kind, expires: time.Now().Add(time.Minute), ctx: ctx, cancel: cancel}
		return out, nil
	}
	out.Identity = *q.Identity
	c := s.lifecycleControls[q.Identity.OperationID]
	if q.Identity.DaemonGeneration != s.generation || c == nil || c.kind != q.Kind || !c.accepted && !time.Now().Before(c.expires) {
		return out, problem("not_found", "lifecycle control unavailable; cancellation not acknowledged")
	}
	out.State = "cancelled"
	if c.observational && !c.settled() {
		out.State = "observation_only"
		c.cancel()
	} else if c.settled() {
		out.State = "too_late"
	} else {
		c.cancel()
		if c.effectCancel != nil {
			c.effectCancel()
		}
	}
	return out, nil
}
func (s *service) lifecycleContext(ctx context.Context, identity *v1.LifecycleIdentity, kind string) (context.Context, func(...bool), error) {
	if identity == nil {
		return ctx, func(...bool) {}, nil
	}
	if err := identity.Validate(); err != nil {
		return nil, nil, err
	}
	s.lifecycleMu.Lock()
	defer s.lifecycleMu.Unlock()
	c := s.lifecycleControls[identity.OperationID]
	if identity.DaemonGeneration != s.generation || c == nil || c.kind != kind || c.accepted || !time.Now().Before(c.expires) {
		return nil, nil, problem("not_found", "lifecycle reservation expired, incompatible or already used")
	}
	c.accepted = true
	if c.ctx.Err() != nil {
		c.finished = true
		return nil, nil, problem("cancelled", "command cancelled before acceptance")
	}
	c.observing = true
	return context.WithValue(c.ctx, lifecycleKey{}, c), func(observerEnded ...bool) {
		s.lifecycleMu.Lock()
		defer s.lifecycleMu.Unlock()
		c.requestDone = true
		if len(observerEnded) > 0 && observerEnded[0] {
			c.observing = false
		}
		if c.execution == nil && c.cleanup == nil {
			c.finished = true
			c.cancel()
		}
	}, nil
}

// lifecycleAcceptance serializes a final effect admission with explicit intent.
// Call under the existing domain lock; release before provider work.
func (s *service) lifecycleAcceptance(ctx context.Context) (func(), error) {
	c, _ := ctx.Value(lifecycleKey{}).(*lifecycleControl)
	if c == nil {
		return func() {}, nil
	}
	s.lifecycleMu.Lock()
	if err := c.ctx.Err(); err != nil {
		s.lifecycleMu.Unlock()
		return nil, problem("cancelled", "command cancelled before the next action")
	}
	return s.lifecycleMu.Unlock, nil
}

// bindLifecycleExecution runs under both acceptance locks. Joined starts never call it.
func bindLifecycleExecution(ctx context.Context, entry *execution, persistent bool) {
	c, _ := ctx.Value(lifecycleKey{}).(*lifecycleControl)
	if c != nil {
		c.execution = entry
		c.persistent = persistent
		c.effectCancel = entry.cancel
	}
}
func (s *service) expireLifecycleControls() {
	s.lifecycleMu.Lock()
	defer s.lifecycleMu.Unlock()
	for id, c := range s.lifecycleControls {
		if !c.accepted && !time.Now().Before(c.expires) || c.settled() && !c.observing {
			c.cancel()
			delete(s.lifecycleControls, id)
		}
	}
}
func (s *service) handleLifecycleControl(w http.ResponseWriter, r *http.Request) {
	var q v1.LifecycleControlRequest
	if !decode(w, r, &q) || !compatible(w, q.APIVersion) {
		return
	}
	out, err := s.lifecycleControl(q)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, out)
}

// bindLifecycleJoin retains only observation of the existing attempt. It cannot
// cancel that execution, including when its startup is still pending.
func (s *service) bindLifecycleJoin(ctx context.Context, id string) {
	c, _ := ctx.Value(lifecycleKey{}).(*lifecycleControl)
	if c == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lifecycleMu.Lock()
	defer s.lifecycleMu.Unlock()
	c.observational = true
	c.execution = s.executions[id]
	c.persistent = true
}

// lifecycleStopCheckpoints reuse existing stop/resource admission boundaries while
// current owned cleanup keeps its protected contexts and joins.
func lifecycleStopCheckpoints(ctx context.Context) []func() bool {
	if _, ok := ctx.Value(lifecycleKey{}).(*lifecycleControl); !ok {
		return nil
	}
	return []func() bool{func() bool { return ctx.Err() == nil }}
}
func lifecycleCleanupContext(ctx context.Context) context.Context {
	checkpoints := lifecycleStopCheckpoints(ctx)
	if len(checkpoints) == 0 {
		return ctx
	}
	return bulkStopContext(context.WithoutCancel(ctx), checkpoints)
}

func stopContextCheckpoints(ctx context.Context) []func() bool {
	checkpoints, _ := ctx.Value(bulkStopStepsKey{}).([]func() bool)
	return checkpoints
}

// lifecycleCheckpointError gives only a pure explicit checkpoint cancellation its
// wire meaning. Joined failures and ordinary caller cancellation retain theirs.
func lifecycleCheckpointError(ctx context.Context, err error) error {
	if _, controlled := ctx.Value(lifecycleKey{}).(*lifecycleControl); controlled && err == context.Canceled && ctx.Err() == context.Canceled {
		return problem("cancelled", "command cancelled before the next action")
	}
	return err
}
