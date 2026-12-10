package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"time"

	"github.com/containerd/errdefs"
	v1 "github.com/octacian/backlot/api/v1"
	"github.com/octacian/backlot/internal/native"
	bolt "go.etcd.io/bbolt"
)

const nativeWaiverWarning = "Native ownership was explicitly relinquished with --force; unknown survivors may still run or write. Cleanup and lost collection were not verified."

// nativeAbandonment stays outside replaced attempt journals. Capabilities and
// original results remain private; public summaries contain no process authority.
type nativeAbandonment struct {
	NativeResult *native.Exit        `json:"native_result,omitempty"`
	Failure      string              `json:"cleanup_failure,omitempty"`
	Attempt      string              `json:"attempt,omitempty"`
	RecordedAt   string              `json:"recorded_at"`
	Reason       string              `json:"reason"`
	Boot         string              `json:"acknowledgement_boot,omitempty"`
	Groups       []native.Identity   `json:"groups,omitempty"`
	Pending      bool                `json:"unidentified_intent,omitempty"`
	PendingBoot  string              `json:"intent_boot,omitempty"`
	Result       *v1.ExecutionResult `json:"original_result,omitempty"`
}

func (a nativeAbandonment) warning() v1.NativeOwnershipWarning {
	return v1.NativeOwnershipWarning{Attempt: a.Attempt, RecordedAt: a.RecordedAt, Message: nativeWaiverWarning}
}
func abandonmentWarnings(history []nativeAbandonment) []v1.NativeOwnershipWarning {
	var warnings []v1.NativeOwnershipWarning
	for _, a := range history {
		warnings = append(warnings, a.warning())
	}
	return warnings
}

// previousBoot is independent absence proof; it never contacts retained process authority.
func (a nativeAbandonment) previousBoot() bool {
	previous, err := native.PreviousBoot(a.Boot)
	return err == nil && previous
}

// guardAbandonedData requires independent resource proof without explicit deletion consent.
// Force-stop alone never authorizes data deletion. History is kept.
func (s *store) guardAbandonedData(id string) error {
	return s.guardAbandonedDataContext(context.Background(), id)
}

func (s *store) guardAbandonedDataContext(ctx context.Context, id string) error {
	var history []nativeAbandonment
	if err := s.db.View(func(tx *bolt.Tx) error { r, err := load(tx, id); history = r.NativeAbandonments; return err }); err != nil {
		return err
	}
	if ack, _ := ctx.Value(nativeDeletionKey{}).(*v1.NativeSurvivorAcknowledgement); ack != nil && ack.InstanceID == id {
		return matchNativeAcknowledgement(ack, id, history)
	}
	for _, a := range history {
		if a.previousBoot() {
			continue
		}
		if a.Pending || len(a.Groups) == 0 {
			return problem("native_ownership_relinquished", "unidentified relinquished native work may still consume data; preserve it until independent absence proof after a controlled reboot")
		}
		for _, group := range a.Groups {
			if err := native.Stop(group, 0); err != nil {
				return problem("native_ownership_relinquished", "relinquished native work may still consume data; restore authenticated cleanup or perform a controlled reboot before reset/destroy")
			}
		}
	}
	return nil
}

// nativeDeletionKey carries invocation authority only through explicit deletion paths.
type nativeDeletionKey struct{}

func matchNativeAcknowledgement(ack *v1.NativeSurvivorAcknowledgement, id string, history []nativeAbandonment) error {
	if err := ack.Validate(); err != nil {
		return err
	}
	if ack.InstanceID != id || !reflect.DeepEqual(ack.History, abandonmentWarnings(history)) {
		return problem("conflict", "native abandonment history changed; inspect and explicitly acknowledge again")
	}
	return nil
}

// acknowledgeNativeDeletion requires the selected instance's mutation lock.
func (s *store) acknowledgeNativeDeletion(ctx context.Context, id string, ack *v1.NativeSurvivorAcknowledgement) (context.Context, error) {
	if ack == nil {
		return ctx, nil
	}
	if err := ack.Validate(); err != nil {
		return ctx, err
	}
	err := s.db.View(func(tx *bolt.Tx) error {
		r, err := load(tx, id)
		if err != nil {
			return err
		}
		if executionAttempt(r.Instance) != ack.Attempt {
			return problem("conflict", "native acknowledgement target attempt changed; inspect and explicitly acknowledge again")
		}
		return matchNativeAcknowledgement(ack, id, r.NativeAbandonments)
	})
	if err != nil {
		return ctx, err
	}
	return context.WithValue(ctx, nativeDeletionKey{}, ack), nil
}

func nativeDeletionAcknowledged(ctx context.Context, id string) bool {
	ack, _ := ctx.Value(nativeDeletionKey{}).(*v1.NativeSurvivorAcknowledgement)
	return ack != nil && ack.InstanceID == id
}

// relinquishedAttempt recognizes only an explicitly abandoned, cleared launch journal.
func relinquishedAttempt(ctx context.Context, i v1.Instance, j runtimeRecord) bool {
	if !nativeDeletionAcknowledged(ctx, i.ID) || i.Execution == nil || j.Attempt != i.Execution.Attempt || len(j.Groups) != 0 || j.LaunchPending {
		return false
	}
	for _, warning := range i.NativeOwnershipWarnings {
		if warning.Attempt == j.Attempt {
			return true
		}
	}
	return false
}

func (s *service) stopRuntimeRequest(ctx context.Context, request v1.StopRequest) (v1.Instance, error) {
	ctx, finish, err := s.beginMutation(ctx)
	if err != nil {
		return v1.Instance{}, err
	}
	defer finish()
	unlock := s.lockMutation(request.InstanceID)
	defer unlock()
	before, err := s.store.inspect(request.InstanceID)
	if err != nil {
		return before, err
	}
	if (request.Force || request.ExpectedAttempt != "") && ((before.Execution != nil && request.ExpectedAttempt != before.Execution.Attempt) || (before.Execution == nil && request.ExpectedAttempt != "")) {
		return before, problem("conflict", "selected execution attempt changed; inspect before issuing a new stop")
	}
	if before.Task != nil && request.Force {
		return before, problem("invalid_arguments", "task cleanup cannot be waived; retain parent and output fences until authenticated cleanup succeeds")
	}
	if ctx.Err() != nil {
		return before, problem("cancelled", "stop cancelled before action")
	}
	instance, err := s.stopExecution(request.InstanceID, lifecycleStopCheckpoints(ctx)...)
	err = lifecycleCheckpointError(ctx, err)
	var detail *v1.PlanError
	if !request.Force || !errors.As(err, &detail) || detail.Code != "cleanup_failed" {
		return instance, err
	}
	// Joining the finite owner first prevents it from overwriting the waiver.
	s.mu.Lock()
	entry := s.executions[request.InstanceID]
	s.mu.Unlock()
	if entry != nil {
		select {
		case <-entry.done:
		default:
			return instance, err
		}
	}
	if before.Execution == nil {
		return instance, err
	}
	// A committed release can be followed by failed filesystem retirement. Force
	// cannot turn already-retired proof into unknown native work or clear its journal.
	released, releaseErr := s.store.hasConsumerRelease(request.InstanceID, before.Execution.Attempt)
	if releaseErr != nil || released {
		return instance, errors.Join(err, releaseErr)
	}
	instance, err = s.store.abandonNative(ctx, request.InstanceID, before.Execution.Attempt)
	if err == nil && entry != nil {
		entry.mu.Lock()
		entry.kept = false
		entry.mu.Unlock()
		if entry.docker != nil {
			_ = entry.docker.Close()
		}
		for _, group := range entry.groups {
			group.Relinquish()
		}
		entry.releaseOutputs()
	}
	return instance, err
}

// abandonNative requires the caller's per-target mutation lock and joined owner.
// Ordinary route/container cleanup must succeed; only native obligations can be
// waived. Commit history, public warning, result and released claims atomically.
func (s *store) abandonNative(ctx context.Context, id, attempt string) (v1.Instance, error) {
	if err := s.guardDependentTasks(id); err != nil {
		return v1.Instance{}, err
	}
	var instance v1.Instance
	journal, err := s.runtime(id)
	if err != nil {
		return instance, err
	}
	instance, err = s.inspect(id)
	if err != nil {
		return instance, err
	}
	if instance.Execution == nil || instance.Execution.Attempt != attempt || journal.Attempt != attempt {
		return instance, problem("conflict", "native waiver target attempt changed or journal mismatched; preserved")
	}
	if released, err := s.hasConsumerRelease(id, attempt); err != nil || released {
		if err != nil {
			return instance, err
		}
		return instance, problem("cleanup_failed", "native consumers already durably released; retry remaining filesystem cleanup")
	}
	var networkFailure *v1.PlanError
	for _, detail := range instance.Execution.CleanupDetails {
		if detail.Field == "resources.network" {
			networkFailure = &detail
		}
	}
	if err := ctx.Err(); err != nil {
		return instance, err
	}
	cleanupCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	if err := s.removeGateway(cleanupCtx, id, &journal); err != nil {
		return instance, err
	}
	resources, err := s.resources(id)
	if err != nil {
		return instance, err
	}
	collection, containerCleanup := s.recoverContainers(id, &resources)
	if collection != nil && instance.Execution.CollectionFailure == "" {
		result := *instance.Execution
		result.CollectionFailure = collection.Error()
		instance, err = s.execution(id, instance.Status, &result)
		if err != nil {
			return instance, err
		}
	}
	if containerCleanup != nil {
		return instance, containerCleanup
	}
	// A native waiver cannot erase an independent network cleanup failure.
	networks := resourceGeneration{Resources: map[string]ownedResource{}}
	for name, r := range resources.Resources {
		if r.Kind == "network" && !r.Removed {
			networks.Resources[name] = r
		}
	}
	if len(networks.Resources) > 0 {
		d, err := newDocker(resources.Endpoint)
		if err != nil {
			return instance, err
		}
		defer func() { _ = d.Close() }()
		for name, r := range networks.Resources {
			if r.ID == "" {
				r.ID, err = recoverResourceEffect(cleanupCtx, d, r)
			} else {
				err = verifyDockerResource(cleanupCtx, d, r)
			}
			if err != nil && !errdefs.IsNotFound(err) {
				return instance, err
			}
			r.Removed = errdefs.IsNotFound(err)
			networks.Resources[name] = r
		}
		if err := d.noConsumers(cleanupCtx, networks); err != nil {
			return instance, err
		}
		if networkFailure != nil {
			for name, r := range networks.Resources {
				// Only independent absence can settle this failure beneath uncertain native work.
				if !r.Removed {
					return instance, networkFailure
				}
				resources.Resources[name] = r
			}
			if err := s.saveResources(id, resources); err != nil {
				return instance, err
			}
		}
	}
	var unknown []native.Identity
	for _, group := range journal.Groups {
		if err := native.Stop(group, 0); err != nil {
			unknown = append(unknown, group)
		}
	}
	pending := journal.LaunchPending
	if pending {
		if previous, e := native.PreviousBoot(journal.PendingBoot); e == nil && previous {
			pending = false
		}
	}
	// Legacy ready/failed records may contain no identifiable native effect at all.
	if len(journal.Groups) == 0 && len(resources.Containers) == 0 {
		pending = true
	}
	// A sticky observation still requires an exact-attempt acknowledgement even
	// after every authority has recovered a successful receipt. Retain those
	// known authorities so data deletion can independently recheck their proof;
	// an empty unknown set is not an unidentified survivor.
	sticky := false
	for _, observed := range instance.Execution.NativeCleanup {
		sticky = sticky || observed.FencesResources(instance.NativeOwnershipWarnings)
	}
	auditGroups := unknown
	if sticky && len(unknown) == 0 && !pending {
		auditGroups = append([]native.Identity(nil), journal.Groups...)
	}
	boot, _ := native.CurrentBoot()
	audit := nativeAbandonment{Attempt: attempt, RecordedAt: time.Now().UTC().Format(time.RFC3339Nano), Reason: nativeWaiverWarning, Boot: boot, Groups: auditGroups, Pending: pending, PendingBoot: journal.PendingBoot, Result: instance.Execution}
	err = s.db.Update(func(tx *bolt.Tx) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		r, err := load(tx, id)
		if err != nil {
			return err
		}
		if r.Instance.Execution == nil || r.Instance.Execution.Attempt != attempt {
			return problem("conflict", "native waiver target attempt changed; preserved")
		}
		var current runtimeRecord
		if err := json.Unmarshal(tx.Bucket([]byte("runtime")).Get([]byte(id)), &current); err != nil {
			return err
		}
		if !reflect.DeepEqual(current, journal) {
			return problem("conflict", "native claims changed before waiver; preserved")
		}
		audit.Result = r.Instance.Execution
		if len(unknown) > 0 || pending || sticky {
			r.NativeAbandonments = append(r.NativeAbandonments, audit)
		}
		current.Groups = nil
		current.LaunchPending = false
		current.PendingBoot = ""
		result := *r.Instance.Execution
		result.Kept = false
		if result.CollectionFailure == "" {
			result.CollectionFailure = "native output/status collection could not be verified"
		}
		// Non-native fences succeeded above. Prior cleanup failure stays in the audit.
		result.CleanupFailure = ""
		result.CleanupDetails = nil
		if result.CompletedAt == "" {
			result.CompletedAt = audit.RecordedAt
		}
		r.Instance.Execution = &result
		r.Instance.NativeOwnershipWarnings = abandonmentWarnings(r.NativeAbandonments)
		terminal(&r, v1.Stopped, "explicit native ownership relinquishment; collection remains incomplete")
		if err := put(tx, "runtime", id, current); err != nil {
			return err
		}
		if err := put(tx, "instances", id, r); err != nil {
			return err
		}
		settlement, err := consumerEligibility(tx, r, boot)
		if err != nil {
			return err
		}
		result.Settlement = &settlement
		if err := put(tx, "instances", id, r); err != nil {
			return err
		}
		if s.waiverCheckpoint != nil {
			if err := s.waiverCheckpoint(); err != nil {
				return err
			}
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		instance = r.Instance
		return nil
	})
	return instance, err
}

func (s *store) abandonManaged(ctx context.Context, r *managedRecord, expected managedRecord, result *native.Exit, failure error) error {
	boot, _ := native.CurrentBoot()
	audit := nativeAbandonment{NativeResult: result, Failure: failure.Error(), RecordedAt: time.Now().UTC().Format(time.RFC3339Nano), Reason: nativeWaiverWarning, Boot: boot, Pending: r.Pending, PendingBoot: r.PendingBoot}
	if r.Identity != nil {
		audit.Groups = []native.Identity{*r.Identity}
	}
	next := *r
	next.NativeAbandonments = append(append([]nativeAbandonment(nil), r.NativeAbandonments...), audit)
	next.Identity = nil
	next.Pending = false
	next.PendingBoot = ""
	next.Status = "stopped"
	next.Failure = nativeWaiverWarning
	if err := s.db.Update(func(tx *bolt.Tx) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		current, err := decodeManagedRecord(tx.Bucket([]byte("meta")).Get([]byte("managed_gateway")))
		if err != nil {
			return err
		}
		if !reflect.DeepEqual(current, expected) {
			return problem("conflict", "managed native claims changed before waiver; preserved")
		}
		if err := put(tx, "meta", "managed_gateway", next); err != nil {
			return err
		}
		if s.waiverCheckpoint != nil {
			if err := s.waiverCheckpoint(); err != nil {
				return err
			}
		}
		return ctx.Err()
	}); err != nil {
		return err
	}
	*r = next
	return nil
}

// acknowledgedNativeStop permits only native uncertainty already covered by consent.
// Current, non-abandoned launches still require authenticated cleanup, never a census.
func (s *store) acknowledgedNativeStop(ctx context.Context, i v1.Instance) bool {
	if !nativeDeletionAcknowledged(ctx, i.ID) || i.Execution == nil || i.Execution.Settlement == nil {
		return false
	}
	if err := s.guardAbandonedDataContext(ctx, i.ID); err != nil {
		return false
	}
	for _, b := range i.Execution.Settlement.Blockers {
		if b.InstanceID != i.ID || b.Code != "native_abandoned" && b.Code != "no_release_evidence" && b.Code != "native_unproven" {
			return false
		}
	}
	j, err := s.runtime(i.ID)
	if err != nil {
		return false
	}
	return relinquishedAttempt(ctx, i, j) || verifyNativeRelease(j, i.Execution) == nil && (j.NativeNotStarted || j.GatewayOnlyCleanup || len(j.Groups) > 0)
}
