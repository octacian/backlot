package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"time"

	"github.com/containerd/errdefs"
	"github.com/moby/moby/client"
	v1 "github.com/octacian/backlot/api/v1"
	"github.com/octacian/backlot/internal/localipc"
	"github.com/octacian/backlot/internal/manifest"
	"github.com/octacian/backlot/internal/plan"
	bolt "go.etcd.io/bbolt"
)

// Resource intents precede external mutation. An absent effect is reconciled by
// exact capability labels, never by names alone. Secret values stay private.
type ownedResource struct {
	// CreateOutcome distinguishes definitive rejection and operator authority from observed Engine absence. Empty means unknown until ID is pinned.
	CreateOutcome string `json:"create_outcome,omitempty"`
	Kind          string `json:"kind"`
	Name          string `json:"name"`
	Token         string `json:"token"`
	ID            string `json:"id,omitempty"`
	Value         string `json:"value,omitempty"`
	Component     string `json:"component,omitempty"`
	Attempt       string `json:"attempt,omitempty"`
	Removed       bool   `json:"removed,omitempty"`
}
type resourceGeneration struct {
	BuildImages map[string]v1.BuildImageResult `json:"build_images,omitempty"`
	ID          string                         `json:"id"`
	Endpoint    string                         `json:"endpoint,omitempty"`
	Resources   map[string]ownedResource       `json:"resources"`
	Containers  []ownedResource                `json:"containers,omitempty"`
	Initialized map[string]bool                `json:"initialized"`
}

func (s *store) resources(id string) (resourceGeneration, error) {
	var g resourceGeneration
	err := s.db.View(func(tx *bolt.Tx) error {
		if _, err := load(tx, id); err != nil {
			return err
		}
		data := tx.Bucket([]byte("resources")).Get([]byte(id))
		if data == nil {
			return nil
		}
		var decodeErr error
		g, decodeErr = decodeResources(data)
		return decodeErr
	})
	return g, err
}
func decodeResources(data []byte) (g resourceGeneration, err error) {
	if !jsonObject(data) {
		return g, problem("state_corrupt", "invalid resource record shape; preserved")
	}
	if err := json.Unmarshal(data, &g); err != nil {
		return g, problem("state_corrupt", "private resource generation cannot be decoded; preserved")
	}
	if g.ID == "" {
		if g.Endpoint != "" || len(g.Resources) > 0 || len(g.Containers) > 0 || len(g.Initialized) > 0 || len(g.BuildImages) > 0 {
			return g, problem("state_corrupt", "resource generation identity missing; resources preserved")
		}
		return g, nil
	}
	if !validID(g.ID) || g.Resources == nil || g.Initialized == nil {
		return g, problem("state_corrupt", "resource generation incomplete; resources preserved")
	}
	for _, r := range g.Resources {
		if !validID(r.Token) || r.Name == "" {
			return g, problem("state_corrupt", "resource ownership incomplete; resources preserved")
		}
	}
	for _, r := range g.Containers {
		if r.CreateOutcome != "" && r.CreateOutcome != "rejected" && r.CreateOutcome != "operator_acknowledged" {
			return g, problem("state_corrupt", "invalid container create outcome; preserved")
		}
		if r.Kind != "container" || !validID(r.Token) || r.Name == "" || !validID(r.Attempt) {
			return g, problem("state_corrupt", "container ownership incomplete; resources preserved")
		}
	}
	return g, nil
}

func (s *store) saveResources(id string, g resourceGeneration) error {
	return s.db.Update(func(tx *bolt.Tx) error { return put(tx, "resources", id, g) })
}
func hasDocker(p v1.PlanResponse) bool {
	if len(p.SharedServices) > 0 {
		return true
	}
	for _, c := range p.Components {
		if c.Runtime == v1.Container {
			return true
		}
	}
	for _, r := range p.Resources {
		if r.Kind == "volume" || r.Kind == "network" {
			return true
		}
	}
	return false
}
func retained(p v1.PlanResponse) bool {
	// Docker workloads retain their network contract even while allocations retire.
	if hasDocker(p) {
		return true
	}
	for _, r := range p.Resources {
		if r.Kind != "port" {
			return true
		}
	}
	return false
}
func safeRestart(old, next plan.Snapshot) error {
	unsafe := func() error {
		return problem("unsafe_drift", "retained resource, initialization or sensitive configuration changed; use explicit reset/destroy; runtime preserved")
	}
	// JSON omits empty resource maps; nil and allocated-empty mean the same
	// resource-free contract. Nonempty declarations still require exact equality.
	if !reflect.DeepEqual(old.Plan.SharedServices, next.Plan.SharedServices) && (len(old.Plan.SharedServices) > 0 || len(next.Plan.SharedServices) > 0) {
		return unsafe()
	}
	if (len(old.Plan.Resources) != 0 || len(next.Plan.Resources) != 0) && !reflect.DeepEqual(old.Plan.Resources, next.Plan.Resources) {
		return unsafe()
	}
	if old.Caddy != nil {
		value := manifest.CaddyDefaults(*old.Caddy)
		old.Caddy = &value
	}
	if next.Caddy != nil {
		value := manifest.CaddyDefaults(*next.Caddy)
		next.Caddy = &value
	}
	if (old.Plan.Publish != nil || next.Plan.Publish != nil) && !reflect.DeepEqual(old.Caddy, next.Caddy) {
		return unsafe()
	}
	if !retained(old.Plan) {
		return nil
	}
	if !reflect.DeepEqual(old.Docker, next.Docker) {
		return unsafe()
	}
	type contract struct {
		Name           string
		BuildProducer  string
		Runtime        v1.Runtime
		Image          *v1.PlannedValue
		Args           []v1.Argument
		Resources      []string
		HostMappings   []v1.HostMapping
		Mounts         []v1.Mount
		Initialization *v1.PlannedComponent
	}
	contracts := func(snap plan.Snapshot) []contract {
		var result []contract
		for _, c := range snap.Plan.Components {
			x := contract{Name: c.Name, Resources: c.Resources, Mounts: c.Mounts, HostMappings: c.HostMappings, Runtime: c.Runtime}
			if c.Runtime == v1.Container && len(c.Mounts) > 0 {
				x.Image = c.Image
				x.Args = canonicalArguments(c.Args)
			}
			if c.Image != nil && (len(c.Mounts) > 0 || c.Policy == v1.FreshOnly) {
				value := *c.Image
				if value.Redacted {
					value = snap.Secrets[c.Name+"/image"]
				}
				if r := value.Symbolic; r != nil && r.Kind == "build_image" {
					x.BuildProducer = snap.Plan.BuildImages[r.Name].Producer
				}
			}
			if c.Policy == v1.FreshOnly {
				copy := c
				copy.Args = canonicalArguments(c.Args)
				// Compare effective cwd, not equivalent declarations such as dot and omission.
				if c.Command != nil {
					command := *c.Command
					command.WorkingDirectory = ""
					command.Args = canonicalArguments(command.Args)
					copy.Command = &command
				}
				if c.Readiness != nil && c.Readiness.Command != nil {
					probe, command := *c.Readiness, *c.Readiness.Command
					command.WorkingDirectory = ""
					command.Args = canonicalArguments(command.Args)
					probe.Command = &command
					copy.Readiness = &probe
				}
				x.Initialization = &copy
			}
			if len(c.Resources) > 0 || len(c.Mounts) > 0 || x.Initialization != nil {
				result = append(result, x)
			}
		}
		sort.Slice(result, func(i, j int) bool { return result[i].Name < result[j].Name })
		return result
	}
	if !reflect.DeepEqual(contracts(old), contracts(next)) {
		return unsafe()
	}
	// All selected inherited/seed values are potentially credentials. Baseline
	// process locations are excluded; explicitly secret baseline overrides are not.
	sensitive := func(snap plan.Snapshot) map[string]v1.PlannedValue {
		values := map[string]v1.PlannedValue{}
		initializers := map[string]bool{}
		for _, c := range snap.Plan.Components {
			initializers[c.Name] = c.Policy == v1.FreshOnly
		}
		for key, value := range snap.Secrets {
			if strings.HasSuffix(key, "/resolved") {
				continue
			}
			component, _, _ := strings.Cut(key, "/")
			if snap.ImplicitBaseline[key] && !initializers[component] {
				continue
			}
			values[key] = value
		}
		return values
	}
	if !reflect.DeepEqual(sensitive(old), sensitive(next)) {
		return unsafe()
	}
	return nil
}
func (s *service) allocateResources(ctx context.Context, id string, snap plan.Snapshot, entry *execution) error {
	g, err := s.store.resources(id)
	if err != nil {
		return err
	}
	if g.ID == "" {
		g = resourceGeneration{ID: newID(), Resources: map[string]ownedResource{}, Initialized: map[string]bool{}}
		// Retain configured cleanup authority even for native-only directories.
		// Recording it does not contact Docker during prepare or native launch.
		if snap.Docker != nil {
			g.Endpoint = snap.Docker.Endpoint
		}
		if err = s.store.saveResources(id, g); err != nil {
			return err
		}
	}
	entry.resources = &g
	if hasDocker(snap.Plan) {
		expected := ""
		if snap.Docker != nil {
			expected = snap.Docker.Endpoint
		}
		if g.Endpoint != expected {
			if len(g.Resources) != 0 || len(g.Containers) != 0 {
				return problem("unsafe_drift", "retained Docker endpoint differs from accepted snapshot; explicit reset/destroy required")
			}
			g.Endpoint = expected
			if err = s.store.saveResources(id, g); err != nil {
				return err
			}
		}
		entry.docker, err = newDocker(g.Endpoint)
		if err != nil {
			return err
		}
	}
	if err := s.ensureSharedAllocations(ctx, id, snap, entry); err != nil {
		return err
	}
	declarations := map[string]v1.Resource{}
	for name, r := range snap.Plan.Resources {
		if r.Kind != "port" && r.Kind != "origin" && r.Kind != "allocation" {
			declarations[name] = r
		}
	}
	if hasDocker(snap.Plan) {
		declarations["@network"] = v1.Resource{Kind: "network"}
	}
	names := make([]string, 0, len(declarations))
	for name := range declarations {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		if err = ctx.Err(); err != nil {
			return err
		}
		r, exists := g.Resources[name]
		if exists && r.Kind == "network" {
			if !r.Removed {
				if r.ID == "" {
					r.ID, err = recoverResourceEffect(ctx, entry.docker, r)
				} else {
					err = verifyResource(ctx, entry.docker, r)
				}
				if err != nil && !errdefs.IsNotFound(err) {
					return err
				}
				if err == nil {
					g.Resources[name] = r
					if err = s.store.saveResources(id, g); err != nil {
						return err
					}
					continue
				}
			}
			// A new capability fences the retired effect; references keep its name.
			r.Token, r.ID, r.Removed = newID(), "", false
			exists = false
		}
		if !exists {
			if r.Name == "" {
				r = ownedResource{Kind: declarations[name].Kind, Token: newID()}
				r.Name = "backlot-" + r.Token
			}
			if r.Kind == "directory" {
				r.Name = filepath.Join(s.directory, "data", r.Token)
			}
			if r.Kind == "secret" {
				r.Value = newID()
			}
			g.Resources[name] = r
			if err = s.store.saveResources(id, g); err != nil {
				return err
			}
		}
		if !exists && s.checkpoint != nil {
			if err = s.checkpoint("resource-intent:" + name); err != nil {
				return err
			}
		}
		// Recover proven effects, but never silently recreate possibly lost storage
		// with its old credentials.
		if exists {
			if r.Removed {
				return problem("incomplete_allocation", "retained generation cleanup is incomplete; explicit reset/destroy required")
			}
			if r.ID == "" {
				effect, effectErr := recoverResourceEffect(ctx, entry.docker, r)
				if effectErr != nil {
					return problem("incomplete_allocation", "retained allocation intent cannot be verified; explicit reset/destroy required")
				}
				r.ID = effect
				g.Resources[name] = r
				if err = s.store.saveResources(id, g); err != nil {
					return err
				}
			}
			if err = verifyResource(ctx, entry.docker, r); err != nil {
				return err
			}
			continue
		}
		switch r.Kind {
		case "secret":
			r.ID = r.Token
		case "directory":
			if err = localipc.Directory(filepath.Join(s.directory, "data"), true); err != nil {
				return err
			}
			if err = os.Mkdir(r.Name, 0700); err != nil {
				return err
			}
			if err = os.WriteFile(filepath.Join(r.Name, ".backlot-owner"), []byte(r.Token), 0600); err != nil {
				return err
			}
			r.ID = r.Token
		default:
			r.ID, err = createDockerResource(ctx, entry.docker, r)
			if err != nil {
				return err
			}
		}
		g.Resources[name] = r
		if err = s.store.saveResources(id, g); err != nil {
			return err
		}
		if s.checkpoint != nil {
			if err = s.checkpoint("resource-effect:" + name); err != nil {
				return err
			}
		}
	}
	return nil
}
func verifyResource(ctx context.Context, d *dockerEngine, r ownedResource) error {
	switch r.Kind {
	case "secret":
		if r.ID != r.Token || r.Value == "" {
			return problem("state_corrupt", "secret generation missing")
		}
		return nil
	case "directory":
		if err := localipc.Directory(r.Name, false); err != nil {
			return err
		}
		path := filepath.Join(r.Name, ".backlot-owner")
		if err := localipc.File(path, false); err != nil {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if string(data) != r.Token {
			return problem("cleanup_failed", "directory ownership uncertain; preserved")
		}
		return nil
	default:
		return verifyDockerResource(ctx, d, r)
	}
}

// removeNetworks requires joined consumers and a durable cleanup obligation.
// It retires only instance networks; data and shared allocations stay retained.
func (s *store) removeNetworks(ctx context.Context, id string, g *resourceGeneration, d *dockerEngine) (failure error) {
	if err := s.guardDependentTasks(id); err != nil {
		return err
	}
	defer func() {
		if failure != nil {
			failure = errors.Join(&v1.PlanError{Code: "cleanup_failed", Field: "resources.network", Message: "instance network cleanup incomplete; restore provider/ownership or remove foreign consumers and retry stop"}, failure)
		}
	}()
	networks := resourceGeneration{Resources: map[string]ownedResource{}}
	for name, r := range g.Resources {
		if r.Kind == "network" && !r.Removed {
			networks.Resources[name] = r
		}
	}
	if len(networks.Resources) == 0 {
		return nil
	}
	if err := s.guardAbandonedDataContext(ctx, id); err != nil {
		return err
	}
	for _, r := range g.Containers {
		if !r.Removed {
			return problem("cleanup_failed", "container cleanup incomplete; instance networks preserved")
		}
	}
	if d == nil {
		var err error
		d, err = newDocker(g.Endpoint)
		if err != nil {
			return err
		}
		defer func() { _ = d.Close() }()
	}
	for name, r := range networks.Resources {
		if r.ID == "" {
			var err error
			r.ID, err = recoverResourceEffect(ctx, d, r)
			if err != nil && !errdefs.IsNotFound(err) {
				return err
			}
			r.Removed = errdefs.IsNotFound(err)
			g.Resources[name], networks.Resources[name] = r, r
			if err = s.saveResources(id, *g); err != nil {
				return err
			}
		}
	}
	if err := d.noConsumers(ctx, networks); err != nil {
		return err
	}
	for name, r := range networks.Resources {
		if r.Removed {
			continue
		}
		if err := cleanupBefore(ctx); err != nil {
			return err
		}
		if err := removeDockerResource(ctx, d, r); err != nil {
			return err
		}
		if err := s.sharedPoint("network-remove-effect:" + name); err != nil {
			return err
		}
		r.Removed = true
		g.Resources[name] = r
		if err := s.saveResources(id, *g); err != nil {
			return err
		}
	}
	return nil
}

func (s *store) removeResources(ctx context.Context, id string) error {
	return s.removeResourcesWithForce(ctx, id, false)
}
func (s *store) removeResourcesWithForce(ctx context.Context, id string, force bool) error {
	if err := s.guardDependentTasks(id); err != nil {
		return err
	}
	if err := s.guardAbandonedDataContext(ctx, id); err != nil {
		return err
	}
	g, err := s.resources(id)
	if err != nil {
		return err
	}
	if err = s.markSharedRelease(ctx, id); err != nil {
		return err
	}
	if g.ID == "" {
		return s.releaseSharedAllocationsWithForce(ctx, id, force)
	}
	var d *dockerEngine
	needsEngine := false
	for _, r := range g.Resources {
		if !r.Removed && (r.Kind == "directory" || r.Kind == "volume" || r.Kind == "network") {
			needsEngine = true
		}
	}
	for _, r := range g.Containers {
		if !r.Removed {
			needsEngine = true
		}
	}
	if g.Endpoint != "" && needsEngine {
		d, err = newDocker(g.Endpoint)
		if err != nil {
			return err
		}
		defer func() { _ = d.Close() }()
	}
	// Container intent/effect must be absent before releasing any retained data.
	if err = s.cleanupContainers(ctx, id, &g, d); err != nil {
		return err
	}
	// Inspect every container, including unrelated consumers. Docker protects its
	// volumes/networks too; bind directories need this explicit consumer check.
	if d != nil {
		if err = d.noConsumers(ctx, g); err != nil {
			return err
		}
	}
	if err = s.releaseSharedAllocationsWithForce(ctx, id, force); err != nil {
		return err
	}
	names := make([]string, 0, len(g.Resources))
	for name := range g.Resources {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		r := g.Resources[name]
		if r.Removed {
			continue
		}
		if err = cleanupBefore(ctx); err != nil {
			return err
		}
		switch r.Kind {
		case "secret":
		case "directory":
			err = s.removeOwnedDirectory(ctx, r)
		default:
			err = removeDockerResource(ctx, d, r)
		}
		if err != nil {
			cleanupResourceOutcome(ctx, name, r.Kind, "unresolved")
			return err
		}
		r.Removed = true
		g.Resources[name] = r
		if err = s.saveResources(id, g); err != nil {
			cleanupResourceOutcome(ctx, name, r.Kind, "unresolved")
			return err
		}
		cleanupRemoved(ctx, name, r.Kind)
	}
	return s.saveResources(id, resourceGeneration{})
}
func (s *service) destroy(ctx context.Context, id string) (v1.Instance, error) {
	return s.destroyWithForce(ctx, id, false)
}
func (s *service) destroyWithForce(ctx context.Context, id string, force bool) (v1.Instance, error) {
	return s.destroySelected(ctx, id, force, nil)
}

func (s *service) destroySelected(ctx context.Context, id string, force bool, target *v1.SceneTarget) (v1.Instance, error) {
	return s.destroyAcknowledged(ctx, id, force, target, false)
}

func (s *service) destroyAcknowledged(ctx context.Context, id string, force bool, target *v1.SceneTarget, acknowledge bool, nativeAck ...*v1.NativeSurvivorAcknowledgement) (v1.Instance, error) {
	if acknowledge && target != nil {
		return v1.Instance{}, problem("invalid_request", "unknown container create acknowledgement requires an exact instance ID")
	}
	ctx, finish, admissionErr := s.beginMutation(ctx)
	if admissionErr != nil {
		return v1.Instance{}, admissionErr
	}
	defer finish()
	var selected v1.SceneResponse
	if target != nil {
		var err error
		selected, err = s.selectMutation(*target)
		if err != nil {
			return v1.Instance{}, err
		}
		id = selected.Result.Instance.ID
		if s.beforeSceneMutation != nil {
			s.beforeSceneMutation(id)
		}
	}
	s.evidence.deletion.Lock()
	defer s.evidence.deletion.Unlock()
	s.evidence.mu.Lock()
	defer s.evidence.mu.Unlock()
	unlock := s.lockMutation(id)
	defer unlock()
	if target != nil {
		if err := s.revalidateMutation(selected); err != nil {
			return v1.Instance{}, err
		}
	}
	if len(nativeAck) > 0 {
		var err error
		ctx, err = s.store.acknowledgeNativeDeletion(ctx, id, nativeAck[0])
		if err != nil {
			return v1.Instance{}, err
		}
	}
	if ctx.Err() != nil {
		return v1.Instance{}, problem("cancelled", "destroy cancelled before action")
	}
	instance, err := s.destroyLockedAcknowledged(lifecycleCleanupContext(ctx), id, force, false, acknowledge)
	return instance, lifecycleCheckpointError(ctx, err)
}

// destroyLocked requires evidence deletion, evidence mutation and instance locks.
// Batch callers opt into step cancellation; existing ID semantics retain cleanup budgets.
func (s *service) destroyLocked(ctx context.Context, id string, force, cancellable bool) (v1.Instance, error) {
	return s.destroyLockedAcknowledged(ctx, id, force, cancellable, false)
}

func (s *service) destroyLockedAcknowledged(ctx context.Context, id string, force, cancellable, acknowledge bool) (v1.Instance, error) {
	if !cancellable {
		ctx = context.WithoutCancel(ctx)
	}
	if err := cleanupBefore(ctx); err != nil {
		return v1.Instance{}, err
	}
	instance, err := s.store.inspect(id)
	if err != nil {
		return instance, err
	}
	if instance.Status == v1.Destroyed && instance.Execution == nil {
		if err = cleanupBefore(ctx); err != nil {
			return instance, err
		}
		err = s.store.db.View(func(tx *bolt.Tx) error {
			r, e := load(tx, id)
			if e != nil {
				return e
			}
			_, e = consumerErasure(tx, r, true)
			return e
		})
		if err != nil {
			return instance, err
		}
		instance, err = s.eraseDestroyedContext(ctx, id)
		if err == nil {
			cleanupRemoved(ctx, "attempt results, logs and artifacts", "evidence")
		}
		return instance, err
	}
	instance, err = s.stopExecutionContext(ctx, id, stopContextCheckpoints(ctx)...)
	var keptStopErr error
	// Cancellation may create a kept owner while the finite executor joins.
	// Destroy must join that retained owner before removing its consumers' data.
	if instance.Execution != nil && instance.Execution.Kept {
		s.mu.Lock()
		entry := s.executions[id]
		s.mu.Unlock()
		if entry != nil {
			var stopErr error
			instance, stopErr = s.stopKept(id, entry, stopContextCheckpoints(ctx)...)
			keptStopErr = stopErr
		}
	}
	// Stop owners use their own bounded teardown contexts. Observe their durable
	// removal commits after joining, even when teardown or a later step fails.
	if step, _ := ctx.Value(cleanupStepsKey{}).(*cleanupSteps); step != nil {
		observeErr := s.store.observeStoppedResources(ctx, id, step.reviewed)
		if observeErr != nil {
			return instance, errors.Join(err, keptStopErr, observeErr)
		}
	}
	if keptStopErr != nil {
		var typed *v1.PlanError
		if !acknowledge || !errors.As(keptStopErr, &typed) || typed.Code != "cleanup_failed" {
			return instance, keptStopErr
		}
	}
	if acknowledge {
		// authz: assertion applies only after the selected execution and kept owner join.
		var typed *v1.PlanError
		if err != nil && (!errors.As(err, &typed) || typed.Code != "cleanup_failed") {
			return instance, err
		}
		s.mu.Lock()
		entry := s.executions[id]
		s.mu.Unlock()
		if entry != nil {
			select {
			case <-entry.done:
			default:
				return instance, problem("cleanup_failed", "runtime owner not joined; unknown container create acknowledgement rejected")
			}
		}
		if ackErr := s.store.acknowledgeContainerCreates(ctx, id); ackErr != nil {
			return instance, ackErr
		}
		if entry != nil {
			generation, readErr := s.store.resources(id)
			if readErr != nil {
				return instance, readErr
			}
			entry.mu.Lock()
			entry.resources = &generation
			entry.mu.Unlock()
		}
		instance, err = s.stopExecutionContext(ctx, id, stopContextCheckpoints(ctx)...)
		if instance.Execution != nil && instance.Execution.Kept && entry != nil {
			instance, err = s.stopKept(id, entry, stopContextCheckpoints(ctx)...)
		}
	}
	if err != nil {
		var typed *v1.PlanError
		if !errors.As(err, &typed) || typed.Code != "collection_failed" {
			return instance, err
		}
	}
	if err = cleanupBefore(ctx); err != nil {
		return instance, err
	}
	cleanup := ctx
	if !cancellable {
		var cancel context.CancelFunc
		cleanup, cancel = context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
	}
	if err = s.store.removeResourcesWithForce(cleanup, id, force); err != nil {
		// Protected cleanup keeps its context alive; explicit intent lives on its control.
		if control, _ := ctx.Value(lifecycleKey{}).(*lifecycleControl); err == context.Canceled && control != nil && control.kind == "destroy" && control.ctx.Err() == context.Canceled {
			return instance, err
		}
		err = s.store.recordCleanupFailure(id, err)
		if cancellable {
			return instance, err
		}
		return instance, problem("cleanup_failed", fmt.Sprintf("destroy preserved remaining resources: %v", err))
	}
	if err = cleanupBefore(ctx); err != nil {
		return instance, err
	}
	instance, err = s.eraseDestroyedContext(ctx, id)
	if err == nil {
		cleanupRemoved(ctx, "attempt results, logs and artifacts", "evidence")
	}
	if err == nil {
		s.mu.Lock()
		delete(s.executions, id)
		s.mu.Unlock()
	}
	return instance, err
}

// recoverResourceEffect records an already-existing effect only after exact
// ownership proof. It never creates or repairs missing retained storage.
func recoverResourceEffect(ctx context.Context, d *dockerEngine, r ownedResource) (string, error) {
	ctx, cancel := cleanupCallContext(ctx, 30*time.Second)
	defer cancel()
	if !validID(r.Token) {
		return "", problem("state_corrupt", "resource capability missing")
	}
	switch r.Kind {
	case "secret":
		if !validID(r.Value) {
			return "", problem("state_corrupt", "secret generation incomplete")
		}
		return r.Token, nil
	case "directory":
		if err := verifyResource(ctx, d, r); err != nil {
			return "", err
		}
		return r.Token, nil
	case "volume":
		if d == nil {
			return "", problem("missing_provider", "recorded Docker engine required")
		}
		out, err := d.VolumeInspect(ctx, r.Name, client.VolumeInspectOptions{})
		if err != nil {
			return "", err
		}
		if err = owned(out.Volume.Labels, r); err != nil {
			return "", err
		}
		return out.Volume.Name, nil
	case "container":
		if d == nil {
			return "", problem("missing_provider", "recorded Docker engine required")
		}
		out, err := d.ContainerInspect(ctx, r.Name, client.ContainerInspectOptions{})
		if err != nil {
			return "", err
		}
		if out.Container.Config == nil {
			return "", problem("cleanup_failed", "pending container configuration unavailable; preserved")
		}
		if err = owned(out.Container.Config.Labels, r); err != nil {
			return "", err
		}
		if !validID(out.Container.ID) {
			return "", problem("cleanup_failed", "pending container immutable identity unavailable; preserved")
		}
		return out.Container.ID, nil
	case "network":
		if d == nil {
			return "", problem("missing_provider", "recorded Docker engine required")
		}
		out, err := d.NetworkInspect(ctx, r.Name, client.NetworkInspectOptions{})
		if err != nil {
			return "", err
		}
		if err = owned(out.Network.Labels, r); err != nil {
			return "", err
		}
		if !validID(out.Network.ID) {
			return "", problem("cleanup_failed", "pending network immutable identity unavailable; preserved")
		}
		return out.Network.ID, nil
	}
	return "", problem("state_corrupt", "unknown retained allocation kind")
}

// Record explicit cleanup failures separately from the preserved execution
// outcome. Allocation release intent independently survives later consumer recovery.
func (s *store) recordCleanupFailure(id string, cause error) error {
	var detail *v1.PlanError
	if errors.As(cause, &detail) && detail.Code == "native_ownership_relinquished" {
		return cause // Independent deletion refusal does not change cleanup facts.
	}
	instance, err := s.inspect(id)
	if err != nil {
		return errors.Join(cause, err)
	}
	result := instance.Execution
	if result == nil {
		result = &v1.ExecutionResult{Attempt: newID(), Components: []v1.ComponentResult{}}
	}
	result.CleanupFailure = "resource cleanup incomplete; remaining ownership retained; restore provider and retry explicit reset/destroy"
	result.CleanupDetails = cleanupDetails(cause)
	_, err = s.execution(id, instance.Status, result)
	return errors.Join(cause, err)
}

// observeStoppedResources reports only durable removal of the same capabilities
// captured by the approved preview. In-memory teardown flags are not proof.
func (s *store) observeStoppedResources(ctx context.Context, id string, before resourceGeneration) error {
	after, err := s.resources(id)
	if err != nil {
		return err
	}
	if before.ID != after.ID {
		return problem("target_changed", "resource generation changed during stop; preserved")
	}
	removed := func(a, b ownedResource) bool {
		if a.Removed || !b.Removed {
			return false
		}
		b.Removed = false
		// A pending capability may acquire its provider ID during owned recovery.
		if a.ID == "" {
			b.ID = ""
		}
		return a == b
	}
	for name, a := range before.Resources {
		if removed(a, after.Resources[name]) {
			cleanupRemoved(ctx, name, a.Kind)
		}
	}
	for _, a := range before.Containers {
		for _, b := range after.Containers {
			if removed(a, b) {
				cleanupRemoved(ctx, a.Component, "container")
				break
			}
		}
	}
	return nil
}
