//go:build !windows

package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	v1 "github.com/octacian/backlot/api/v1"
	"github.com/octacian/backlot/internal/client"
)

func cancelBulk(t *testing.T, s *service, q v1.StopAllRequest) v1.BulkControlResponse {
	t.Helper()
	out, err := s.bulkControl(v1.BulkControlRequest{APIVersion: v1.Version, Contract: v1.StopAllContract, DaemonGeneration: q.DaemonGeneration, OperationID: q.OperationID})
	if err != nil || out.Validate() != nil {
		t.Fatal(out, err)
	}
	return out
}

func TestBulkControlPreEffectAuthority(t *testing.T) {
	for _, mode := range []string{"cancelled", "expired", "wrong-generation", "used", "old-contract"} {
		t.Run(mode, func(t *testing.T) {
			s, _, _ := sceneFixture(t)
			q := bulkRequest(s)
			switch mode {
			case "cancelled":
				first, second := cancelBulk(t, s, q), cancelBulk(t, s, q)
				if first.State != "cancelled" || second.State != "cancelled" {
					t.Fatal("cancellation not idempotent")
				}
			case "expired":
				s.bulkControls[q.OperationID].expires = time.Now().Add(-time.Second)
				s.expireBulkControls()
			case "wrong-generation":
				q.DaemonGeneration = newID()
			case "used":
				s.bulkControls[q.OperationID].accepted = true
			case "old-contract":
				q.Contract = "stop-all-stream/v1"
			}
			before := s.admissionGeneration
			if _, err := s.startBulk(q); err == nil {
				t.Fatal("unavailable authority accepted")
			}
			if s.admissionGeneration != before || s.bulkStopping || len(s.mutationOwners) != 0 {
				t.Fatal("rejected request caused admission effects")
			}
		})
	}
}

func TestBulkControlAcceptanceCancellationRace(t *testing.T) {
	for range 30 {
		s, _, _ := sceneFixture(t)
		q := bulkRequest(s)
		start := make(chan struct{})
		var wg sync.WaitGroup
		var operation *bulkOperation
		var acceptedErr error
		var response v1.BulkControlResponse
		var cancelErr error
		wg.Go(func() { <-start; operation, acceptedErr = s.startBulk(q) })
		wg.Go(func() {
			<-start
			response, cancelErr = s.bulkControl(v1.BulkControlRequest{APIVersion: v1.Version, Contract: v1.StopAllContract, DaemonGeneration: q.DaemonGeneration, OperationID: q.OperationID})
		})
		close(start)
		wg.Wait()
		if cancelErr != nil {
			t.Fatal(cancelErr)
		}
		if operation == nil {
			if acceptedErr == nil || response.State != "cancelled" || s.admissionGeneration != 0 {
				t.Fatal("cancel-before-acceptance caused effects", response, acceptedErr)
			}
		} else {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			for i := 0; ; i++ {
				r, err := operation.next(ctx, i)
				if err != nil {
					t.Fatal(err)
				}
				if r.Summary != nil {
					if r.Summary.Cancelled != (response.State == "cancelled") {
						t.Fatal("terminal race relabelled cancellation", r, response)
					}
					break
				}
			}
			cancel()
			if _, err := s.startBulk(q); err == nil {
				t.Fatal("single-use handle replayed")
			}
			s.releaseBulk(q.OperationID, true)
			if _, err := s.bulkControl(v1.BulkControlRequest{APIVersion: v1.Version, Contract: v1.StopAllContract, DaemonGeneration: q.DaemonGeneration, OperationID: q.OperationID}); err == nil {
				t.Fatal("retired control acknowledged")
			}
		}
	}
}

func TestBulkCancellationSkipsLockedTarget(t *testing.T) {
	s, q := attachedCoordinator(t)
	q.Attached = false
	runtime, err := s.run(context.Background(), q)
	if err != nil {
		t.Fatal(err)
	}
	taskAdmissionReady(t, s, runtime.Instance.ID)
	lock := s.mutationLock(runtime.Instance.ID)
	lock.Lock()
	var unlock sync.Once
	defer unlock.Do(lock.Unlock)
	selected := make(chan struct{})
	s.beforeBulkTarget = func() { close(selected) }
	request := bulkRequest(s)
	operation, err := s.startBulk(request)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if r, err := operation.next(ctx, 0); err != nil || r.Type != "accepted" {
		t.Fatal(r, err)
	}
	<-selected
	if cancelBulk(t, s, request).State != "cancelled" {
		t.Fatal("cancellation not acknowledged")
	}
	// The lock stays held: cancellation must end waiting without reaching target effects.
	target, err := operation.next(ctx, 1)
	if err != nil || target.Target == nil || target.Target.Outcome != "unattempted" {
		t.Fatal(target, err)
	}
	final, err := operation.next(ctx, 2)
	if err != nil || final.Summary == nil || !final.Summary.Cancelled || final.Summary.Unattempted != 1 || final.Summary.Error != nil {
		t.Fatal(final, err)
	}
	current, err := s.store.inspect(runtime.Instance.ID)
	if err != nil || current.Status != v1.RuntimeReady {
		t.Fatal("cancelled wait changed target", current.Status, err)
	}
	if cancelBulk(t, s, request).State != "too_late" {
		t.Fatal("terminal outcome did not win")
	}
	s.releaseBulk(request.OperationID, true)
	unlock.Do(lock.Unlock)
}

func TestBulkAcceptedControlDoesNotExpire(t *testing.T) {
	s, _, _ := sceneFixture(t)
	q := bulkRequest(s)
	admission, finish, err := s.beginWorkload(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	operation, err := s.startBulk(q)
	if err != nil {
		t.Fatal(err)
	}
	<-admission.Done()
	s.mu.Lock()
	s.bulkControls[q.OperationID].expires = time.Now().Add(-time.Hour)
	s.mu.Unlock()
	s.expireBulkControls()
	if cancelBulk(t, s, q).State != "cancelled" {
		t.Fatal("accepted control expired")
	}
	finish()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	for i := 0; ; i++ {
		r, err := operation.next(ctx, i)
		if err != nil {
			t.Fatal(err)
		}
		if r.Summary != nil {
			if !r.Summary.Cancelled || r.Summary.SelectionComplete || r.Summary.SelectionFailure != "cancelled" || !r.Summary.AdmissionsJoined || r.Summary.Error != nil {
				t.Fatal("cancel during admission join invented selection or lost settlement", r)
			}
			break
		}
	}
	s.releaseBulk(q.OperationID, true)
}

func TestBulkRecoveryCancellationRetainsResourceEffects(t *testing.T) {
	testRecoveryCancellationRetainsResourceEffects(t, "bulk")
}
func TestLifecycleRecoveryCancellationRetainsResourceEffects(t *testing.T) {
	for _, action := range []string{"stop", "destroy", "restart", "reset", "reset-resources", "destroy-resources"} {
		t.Run(action, func(t *testing.T) { testRecoveryCancellationRetainsResourceEffects(t, action) })
	}
}
func testRecoveryCancellationRetainsResourceEffects(t *testing.T, action string) {
	s, root, config := sceneFixture(t)
	instance := cleanupPrepared(t, s, root, config, false)
	resourcePhase := strings.HasSuffix(action, "-resources")
	resourceAction := strings.TrimSuffix(action, "-resources")
	networks := map[string]ownedResource{}
	present := map[string]bool{}
	for _, name := range []string{"one", "two"} {
		resource := ownedResource{Kind: "network", Name: "backlot-" + newID(), ID: newID(), Token: newID()}
		if resourcePhase {
			resource.Kind, resource.ID = "volume", resource.Name
		}
		networks[name] = resource
		present[resource.ID] = true
	}
	var providerMu sync.Mutex
	deletes := 0
	effect, release := make(chan struct{}), make(chan struct{})
	var released, paused sync.Once
	unblock := func() { released.Do(func() { close(release) }) }
	defer unblock()
	provider := forceEngine(t, func(w http.ResponseWriter, r *http.Request) {
		providerMu.Lock()
		defer providerMu.Unlock()
		if r.URL.Path == "/containers/json" {
			_, _ = w.Write([]byte("[]"))
			return
		}
		for _, network := range networks {
			if r.URL.Path != "/"+network.Kind+"s/"+network.ID {
				continue
			}
			if !present[network.ID] {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			if r.Method == http.MethodDelete {
				deletes++
				if resourcePhase && deletes == 1 {
					close(effect)
					<-release
				}
				present[network.ID] = false
				w.WriteHeader(http.StatusNoContent)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"Id": network.ID, "Name": network.Name, "Labels": resourceLabels(network)})
			return
		}
		t.Error("unexpected provider action", r.Method, r.URL.Path)
		w.WriteHeader(http.StatusInternalServerError)
	})
	token := newID()
	directory := filepath.Join(s.store.directory, "data", token)
	if err := os.MkdirAll(directory, 0700); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(directory, "marker")
	if err := os.WriteFile(marker, []byte("retained"), 0600); err != nil {
		t.Fatal(err)
	}
	data := ownedResource{Kind: "directory", Name: directory, Token: token}
	data.ID = data.Token
	if err := os.WriteFile(filepath.Join(directory, ".backlot-owner"), []byte(data.Token), 0600); err != nil {
		t.Fatal(err)
	}
	secret := ownedResource{Kind: "secret", Name: "password", Token: newID(), Value: "paired"}
	secret.ID = secret.Token
	dataName := "data"
	if resourcePhase {
		dataName = "zz-data"
	}
	resources := resourceGeneration{ID: newID(), Endpoint: provider.DaemonHost(), Initialized: map[string]bool{}, Resources: map[string]ownedResource{"one": networks["one"], "two": networks["two"], dataName: data, "password": secret}}
	if err := s.store.saveResources(instance.ID, resources); err != nil {
		t.Fatal(err)
	}
	attempt := newID()
	result := &v1.ExecutionResult{Attempt: attempt, Components: []v1.ComponentResult{}}
	if _, err := s.store.acceptExecution(instance.ID, runtimeRecord{Attempt: attempt, NativeNotStarted: true}, result, false); err != nil {
		t.Fatal(err)
	}
	result.Outcome, result.CompletedAt = v1.Stopped, time.Now().UTC().Format(time.RFC3339Nano)
	if _, err := s.store.execution(instance.ID, v1.Stopped, result); err != nil {
		t.Fatal(err)
	}
	if resourcePhase {
		journal, err := s.store.runtime(instance.ID)
		if err != nil {
			t.Fatal(err)
		}
		// This exact attempt durably records that no native launch occurred.
		if err := s.store.recordConsumerRelease(context.Background(), instance.ID, journal, v1.SettlementExplicitStop, false); err != nil {
			t.Fatal(err)
		}
	}
	defer func() { unblock(); s.waitOwners() }()
	s.store.sharedCheckpoint = func(point string) error {
		if strings.HasPrefix(point, "network-remove-effect:") {
			paused.Do(func() { close(effect); <-release })
		}
		return nil
	}
	var operation *bulkOperation
	var err error
	var request v1.StopAllRequest
	var identity v1.LifecycleIdentity
	done := make(chan error, 1)
	if action == "bulk" {
		request = bulkRequest(s)
		operation, err = s.startBulk(request)
		if err != nil {
			t.Fatal(err)
		}
	} else if resourcePhase {
		identity = reserveLifecycle(t, s, resourceAction)
		lifecycleHandler(t, s)
		go func() {
			cli := client.New(SocketPath(s.directory))
			defer cli.Close()
			var err error
			if resourceAction == "destroy" {
				_, err = cli.DestroyWithRequest(context.Background(), v1.DestroyRequest{APIVersion: v1.Version, Control: &identity, InstanceID: instance.ID})
			} else {
				_, err = cli.Reset(context.Background(), v1.RunRequest{APIVersion: v1.Version, Control: &identity, InstanceID: instance.ID, Plan: v1.PlanRequest{ProjectPath: root, ConfigPath: config, Scene: "dev"}})
			}
			done <- err
		}()
	} else {
		identity = reserveLifecycle(t, s, action)
		ctx, finish, err := s.lifecycleContext(context.Background(), &identity, action)
		if err != nil {
			t.Fatal(err)
		}
		go func() {
			defer finish(true)
			var err error
			switch action {
			case "stop":
				_, err = s.stopRuntimeRequest(ctx, v1.StopRequest{APIVersion: v1.Version, InstanceID: instance.ID})
			case "restart", "reset":
				_, err = s.runMode(ctx, v1.RunRequest{APIVersion: v1.Version, InstanceID: instance.ID, Plan: v1.PlanRequest{ProjectPath: root, ConfigPath: config, Scene: "dev"}}, action == "reset")
			default:
				_, err = s.destroyAcknowledged(ctx, instance.ID, false, nil, false)
			}
			done <- err
		}()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	select {
	case <-effect:
	case err := <-done:
		t.Fatal("lifecycle returned before first authenticated resource effect", err)
	case <-ctx.Done():
		t.Fatal("first authenticated resource effect not reached")
	}
	if action == "bulk" {
		if cancelBulk(t, s, request).State != "cancelled" {
			t.Fatal("cancellation not acknowledged")
		}
	} else if resourcePhase {
		if state := cancelLifecycle(t, s, resourceAction, identity); state != "cancelled" {
			t.Fatal(state)
		}
	} else if state := cancelLifecycle(t, s, action, identity); state != "cancelled" {
		t.Fatal(state)
	}
	unblock()
	if action == "bulk" {
		for i := 0; ; i++ {
			r, err := operation.next(ctx, i)
			if err != nil {
				t.Fatal(err)
			}
			if r.Summary != nil {
				if !r.Summary.Cancelled {
					t.Fatal(r)
				}
				break
			}
		}
		s.releaseBulk(request.OperationID, true)
	} else {
		select {
		case err := <-done:
			if err == nil {
				t.Fatal("interrupted resource cleanup claimed completion")
			}
			if resourcePhase {
				code(t, err, "cancelled")
			}
		case <-ctx.Done():
			t.Fatal("cancelled owner did not settle")
		}
	}
	current, err := s.store.resources(instance.ID)
	if err != nil {
		t.Fatal(err)
	}
	removed := 0
	for _, name := range []string{"one", "two"} {
		if current.Resources[name].Removed {
			removed++
		}
	}
	providerMu.Lock()
	count := deletes
	providerMu.Unlock()
	if removed != 1 || count != 1 {
		t.Fatal("acknowledged cancellation lost first journal witness or started later removal", removed, count)
	}
	if action == "restart" || action == "reset" || resourcePhase {
		retained, err := s.store.inspect(instance.ID)
		if err != nil || retained.Execution == nil || retained.Execution.Attempt != attempt {
			t.Fatal("cancelled lifecycle replaced original attempt", retained, err)
		}
	}
	s.store.sharedCheckpoint = nil
	if resourcePhase {
		retained, err := s.store.inspect(instance.ID)
		content, readErr := os.ReadFile(marker)
		if err != nil || retained.Execution.CleanupFailure != "" || readErr != nil || string(content) != "retained" || current.Resources["password"].Value != "paired" {
			t.Fatal("pure resource cancellation invented failure or lost residual data", err, readErr)
		}
		if resourceAction == "destroy" {
			cli := client.New(SocketPath(s.directory))
			defer cli.Close()
			retry, err := cli.Destroy(ctx, instance.ID)
			if err != nil || retry.Instance.Status != v1.Destroyed {
				t.Fatal("explicit destroy residual retry did not complete", err)
			}
		} else {
			retry, err := s.runMode(context.Background(), v1.RunRequest{APIVersion: v1.Version, InstanceID: instance.ID, Plan: v1.PlanRequest{ProjectPath: root, ConfigPath: config, Scene: "dev"}}, true)
			if err != nil || retry.Instance.Execution == nil || retry.Instance.Execution.Attempt == attempt {
				t.Fatal("explicit reset residual retry did not replace settled attempt", err)
			}
			if _, err := s.stopRuntimeRequest(context.Background(), v1.StopRequest{APIVersion: v1.Version, InstanceID: instance.ID}); err != nil {
				t.Fatal(err)
			}
		}
		providerMu.Lock()
		count = deletes
		providerMu.Unlock()
		if _, err := os.Lstat(marker); !os.IsNotExist(err) || count != 2 {
			t.Fatal("resource retry duplicated deletion or retained authorized data", count, err)
		}
		return
	}
	retry, err := s.stopAll(ctx, bulkRequest(s))
	if err != nil || len(retry.Targets) != 1 || retry.Targets[0].Settlement != v1.ConsumerSettled {
		t.Fatal("explicit retained-journal retry failed", retry, err)
	}
	providerMu.Lock()
	count = deletes
	providerMu.Unlock()
	after, err := s.store.resources(instance.ID)
	content, readErr := os.ReadFile(marker)
	if err != nil || count != 2 || !after.Resources["one"].Removed || !after.Resources["two"].Removed || after.Resources["password"].Value != "paired" || readErr != nil || string(content) != "retained" {
		t.Fatal("retry duplicated completed effects or changed retained data", count, err, readErr)
	}
	if action == "destroy" {
		final, err := s.destroyAcknowledged(ctx, instance.ID, false, nil, false)
		if err != nil || final.Status != v1.Destroyed {
			t.Fatal("explicit destroy retry failed", err)
		}
		if _, err := os.Lstat(marker); !os.IsNotExist(err) {
			t.Fatal("authorized final destroy retained data", err)
		}
	}
}
