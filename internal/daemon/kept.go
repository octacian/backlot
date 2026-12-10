package daemon

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	v1 "github.com/octacian/backlot/api/v1"
	"github.com/octacian/backlot/internal/native"
	"github.com/octacian/backlot/internal/plan"
	bolt "go.etcd.io/bbolt"
)

func healthyService(entry *execution, work workload) bool {
	for _, component := range entry.services {
		if component == work {
			return work.Result() == nil && work.Alive()
		}
	}
	return false
}

// stopKept joins collectors and verified ownership before releasing output locks.
// Explicit stop and shutdown retain data; destroy removes it separately.
func (s *service) stopKept(id string, entry *execution, checkpoints ...func() bool) (v1.Instance, error) {
	entry.mu.Lock()
	defer entry.mu.Unlock()
	instance, err := s.store.inspect(id)
	if err != nil {
		return instance, err
	}
	if !entry.kept {
		return instance, nil
	}
	journal, err := s.store.runtime(id)
	if err != nil {
		return instance, err
	}
	if instance.Execution == nil || entry.attempt != instance.Execution.Attempt || journal.Attempt != entry.attempt {
		return instance, problem("conflict", "retained execution attempt changed; owners preserved")
	}
	var cleanup error
	fail := func(cause error) (v1.Instance, error) {
		instance.Execution.CleanupFailure = "retained runtime cleanup failed"
		instance.Execution.CleanupDetails = cleanupDetails(cause)
		_, saveErr := s.store.execution(id, v1.Failed, instance.Execution)
		return instance, errors.Join(problem("cleanup_failed", instance.Execution.CleanupFailure), saveErr)
	}
	interrupted := func() (v1.Instance, error) {
		// Preserve proof and collection gaps already observed by completed steps. Kept
		// and the execution owner continue fencing resources until explicit settlement.
		_, saveErr := s.store.execution(id, instance.Status, instance.Execution)
		return instance, errors.Join(context.Canceled, saveErr)
	}
	if !stopCheckpoint(checkpoints) {
		return interrupted()
	}
	var released bool
	if err := s.store.db.View(func(tx *bolt.Tx) error {
		current, err := load(tx, id)
		if err != nil {
			return err
		}
		facts, err := consumerRecords(tx, current)
		if err == nil {
			released = executionAttempt(facts.record.Instance) == entry.attempt && facts.runtime.Attempt == journal.Attempt && slices.Equal(facts.runtime.Groups, journal.Groups) && consumerReleaseMatches(tx, facts)
		}
		return err
	}); err != nil {
		return instance, err
	}
	// A committed exact release already attests joined native owners. Retirement
	// can fail partway through deleting their receipts; never request those again.
	// Containers, publication and provider absence are still rechecked below.
	if released {
		identities := make([]native.Identity, len(entry.groups))
		for i, group := range entry.groups {
			identities[i] = group.Identity
		}
		if !slices.Equal(identities, journal.Groups) {
			return fail(problem("cleanup_failed", "retained native owners differ from durable release; preserved"))
		}
	}

	for _, group := range entry.groups {
		if released {
			break
		}
		if !stopCheckpoint(checkpoints) {
			if cleanup != nil {
				return fail(cleanup)
			}
			return interrupted()
		}
		cleanup = errors.Join(cleanup, group.Stop(entry.grace))
		mergeNativeCleanup(instance.Execution, group.CleanupResult())
		if exit := group.Result(); exit != nil && exit.CollectionFailure != "" && instance.Execution.CollectionFailure == "" {
			instance.Execution.CollectionFailure = "retained native output/status collection could not be verified"
		}
	}
	for _, work := range entry.containers {
		if !stopCheckpoint(checkpoints) {
			if cleanup != nil {
				return fail(cleanup)
			}
			return interrupted()
		}
		cleanup = errors.Join(cleanup, work.Stop(entry.grace))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	ctx = bulkStopContext(ctx, checkpoints)
	if !stopCheckpoint(checkpoints) {
		if cleanup != nil {
			return fail(cleanup)
		}
		return interrupted()
	}
	cleanup = errors.Join(cleanup, s.store.removeGateway(ctx, id, &journal))
	if !released {
		cleanup = errors.Join(cleanup, verifyNativeRelease(journal, instance.Execution))
	}
	if cleanup == nil && entry.resources != nil {
		if !stopCheckpoint(checkpoints) {
			if cleanup != nil {
				return fail(cleanup)
			}
			return interrupted()
		}
		cleanup = s.store.cleanupContainers(ctx, id, entry.resources, entry.docker)
		if cleanup == nil {
			if !stopCheckpoint(checkpoints) {
				return interrupted()
			}
			cleanup = s.store.removeNetworks(ctx, id, entry.resources, entry.docker)
		}
	}
	if cleanup == nil {
		cleanup = s.store.recordConsumerRelease(ctx, id, journal, v1.SettlementExplicitStop, true)
	}
	if cleanup != nil {
		return fail(cleanup)
	}
	if entry.docker != nil {
		_ = entry.docker.Close()
	}
	entry.kept = false
	instance.Execution.Kept = false
	instance.Execution.CleanupFailure, instance.Execution.CleanupDetails = "", nil
	for i := range instance.Execution.Components {
		if instance.Execution.Components[i].Status == "ready" {
			instance.Execution.Components[i].Status = "stopped"
		}
	}
	release := entry.outputRelease
	entry.outputRelease = nil
	if release != nil {
		release()
	}
	status := v1.Stopped
	if instance.Execution.Outcome == v1.Cancelled {
		status = v1.Cancelled
	}
	return s.store.execution(id, status, instance.Execution)
}

// sanitizeResult applies only to Backlot diagnostics, never application streams.
func sanitizeResult(result *v1.ExecutionResult, snapshot plan.Snapshot, entry *execution) {
	redact := func(text string) string {
		for _, value := range snapshot.Secrets {
			_ = walkPlanned(value, func(v v1.Value) error {
				if v.Literal != nil && *v.Literal != "" {
					text = strings.ReplaceAll(text, *v.Literal, "[redacted]")
				}
				return nil
			})
		}
		if entry.resources != nil {
			for _, resource := range entry.resources.Resources {
				if resource.Kind == "secret" && resource.Value != "" {
					text = strings.ReplaceAll(text, resource.Value, "[redacted]")
				}
			}
		}
		for _, connection := range entry.shared {
			if connection.Request.Password != "" {
				text = strings.ReplaceAll(text, connection.Request.Password, "[redacted]")
			}
		}
		return text
	}
	result.Failure = redact(result.Failure)
	result.CleanupFailure = redact(result.CleanupFailure)
	result.CollectionFailure = redact(result.CollectionFailure)
	if result.FailureDetail != nil {
		detail := *result.FailureDetail
		detail.Message = redact(detail.Message)
		detail.Field = redact(detail.Field)
		result.FailureDetail = &detail
	}
	for i := range result.CleanupDetails {
		result.CleanupDetails[i].Message = redact(result.CleanupDetails[i].Message)
		result.CleanupDetails[i].Field = redact(result.CleanupDetails[i].Field)
	}
}

// Successful readiness-attempt cleanup is private until the component's live
// service is also stopped. Failed attempts remain visible and fenced while kept.
func omitActiveNativeSuccess(result *v1.ExecutionResult, entry *execution) {
	if !result.Kept {
		return
	}
	kept := result.NativeCleanup[:0]
	for _, r := range result.NativeCleanup {
		work := entry.services[r.Component]
		if r.Confidence == v1.ObservedEmpty && work != nil && work.Alive() {
			continue
		}
		kept = append(kept, r)
	}
	result.NativeCleanup = kept
}
