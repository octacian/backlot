package daemon

import (
	"context"
	"crypto/subtle"
	v1 "github.com/octacian/backlot/api/v1"
	"time"
)

type attachment struct {
	owner    v1.AttachedOwner
	expires  time.Time
	ended    bool
	detached bool
}

func (s *service) attached(request v1.AttachedRequest, cancel bool) (v1.SceneResponse, error) {
	response := v1.SceneResponse{APIVersion: v1.Version, DaemonGeneration: s.generation, Outcome: v1.SceneFound}
	owner := request.Owner
	if !validID(request.InstanceID) || !validID(owner.Attempt) || !validID(owner.Token) || !validID(owner.DaemonGeneration) {
		return response, problem("invalid_request", "attached operation requires instance, attempt, daemon generation and private capability")
	}
	// Renewal/status must remain readable while an operator holds the mutation
	// lock joining cleanup. service.mu also serializes revocation and replacement.
	if cancel {
		_, finish, err := s.beginMutation(context.Background())
		if err != nil {
			return response, err
		}
		defer finish()
		unlock := s.lockMutation(request.InstanceID)
		defer unlock()
	}
	s.mu.Lock()
	entry := s.executions[request.InstanceID]
	if entry == nil || entry.attachment == nil || owner.DaemonGeneration != s.generation || owner.Attempt != entry.attachment.owner.Attempt || subtle.ConstantTimeCompare([]byte(owner.Token), []byte(entry.attachment.owner.Token)) != 1 {
		s.mu.Unlock()
		return response, problem("conflict", "attached execution authority changed or is unavailable")
	}
	instance, err := s.store.inspect(request.InstanceID)
	if err != nil {
		s.mu.Unlock()
		return response, err
	}
	if instance.Execution == nil || instance.Execution.Attempt != owner.Attempt {
		s.mu.Unlock()
		return response, problem("conflict", "attached execution was replaced")
	}
	a := entry.attachment
	if a.detached {
		s.mu.Unlock()
		return response, problem("conflict", "attachment authority was released")
	}
	running := instance.Status == v1.Starting || instance.Status == v1.RuntimeReady
	if running && !a.ended && !a.expires.After(time.Now()) {
		s.mu.Unlock()
		return response, problem("lease_expired", "attachment ended or expired; cancellation is pending cleanup")
	}
	if active(instance.Status) {
		select {
		case <-entry.done:
			s.mu.Unlock()
			return response, problem("cleanup_failed", "ended attachment has no settled runtime result")
		default:
		}
	}
	if running && !cancel && !a.ended {
		a.expires = time.Now().Add(s.lease)
	}
	s.mu.Unlock()
	if cancel && (running || instance.Status == v1.Stopping) {
		instance, err = s.stopExecution(request.InstanceID)
	}
	response.Result = &v1.InstanceResponse{APIVersion: v1.Version, Instance: instance}
	return response, err
}

func (s *service) detachAttached(request v1.AttachedRequest) (v1.AttachedDetachResponse, error) {
	response := v1.AttachedDetachResponse{APIVersion: v1.Version, DaemonGeneration: s.generation}
	owner := request.Owner
	if !validID(request.InstanceID) || !validID(owner.Attempt) || !validID(owner.Token) || !validID(owner.DaemonGeneration) {
		return response, problem("invalid_request", "detach requires instance, attempt, daemon generation and private capability")
	}
	_, finish, err := s.beginMutation(context.Background())
	if err != nil {
		return response, err
	}
	defer finish()
	unlock := s.lockMutation(request.InstanceID)
	defer unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lifecycleMu.Lock()
	defer s.lifecycleMu.Unlock()
	entry := s.executions[request.InstanceID]
	if entry == nil || entry.attachment == nil || owner.DaemonGeneration != s.generation || owner.Attempt != entry.attachment.owner.Attempt || subtle.ConstantTimeCompare([]byte(owner.Token), []byte(entry.attachment.owner.Token)) != 1 {
		return response, problem("conflict", "attached execution authority changed or is unavailable")
	}
	a := entry.attachment
	if a.ended || a.detached || !a.expires.After(time.Now()) {
		return response, problem("conflict", "attachment ended, expired or was released")
	}
	instance, err := s.store.inspect(request.InstanceID)
	if err != nil {
		return response, err
	}
	if instance.Execution == nil || instance.Execution.Attempt != owner.Attempt || instance.Status != v1.RuntimeReady {
		return response, problem("conflict", "detach requires the current ready attached attempt")
	}
	// invariant: lifecycle control can cancel entry directly, so attachment release
	// and retirement of that independent authority share its cancellation lock.
	for _, control := range s.lifecycleControls {
		if control.execution == entry && !control.observational && control.ctx.Err() != nil {
			return response, problem("conflict", "initiating command cancellation already accepted")
		}
	}
	for _, control := range s.lifecycleControls {
		if control.execution == entry && !control.observational {
			control.finished = true
			control.effectCancel = nil
		}
	}
	a.ended, a.detached = true, true
	response.Detached = true
	response.Result = v1.InstanceResponse{APIVersion: v1.Version, Instance: instance}
	return response, nil
}
