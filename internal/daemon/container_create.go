package daemon

import (
	"context"
	"errors"
	"time"

	"github.com/containerd/errdefs"
)

// pinContainer persists an authenticated effect before cleanup can act on it.
// A missing name cannot settle an unacknowledged create still executing in Docker.
func (s *store) pinContainer(ctx context.Context, id string, g *resourceGeneration, index int, d *dockerEngine, acknowledge bool) (ownedResource, error) {
	r := g.Containers[index]
	if r.ID != "" {
		return r, nil
	}
	effect, err := recoverResourceEffect(ctx, d, r)
	if err == nil {
		r.ID = effect
	} else if errdefs.IsNotFound(err) {
		if acknowledge {
			r.CreateOutcome = "operator_acknowledged"
		}
		if r.CreateOutcome != "rejected" && r.CreateOutcome != "operator_acknowledged" {
			return r, problem("cleanup_failed", "container create outcome unknown; obligation retained; quiesce original Engine requests before exact-ID destroy --acknowledge-unknown-container-creates (incorrect acknowledgement risks survivors and data loss)")
		}
	} else {
		return r, err
	}
	previous := g.Containers[index]
	g.Containers[index] = r
	if err := s.saveResources(id, *g); err != nil {
		// invariant: retries cannot use authority whose journal commit failed.
		g.Containers[index] = previous
		return previous, err
	}
	return r, nil
}

// acknowledgeContainerCreates records operator authority only for absent unknown
// instance creates. The caller holds destroy locks and has joined runtime owners.
func (s *store) acknowledgeContainerCreates(ctx context.Context, id string) error {
	ctx, cancel := cleanupCallContext(ctx, 30*time.Second)
	defer cancel()
	g, err := s.resources(id)
	if err != nil || g.ID == "" {
		return err
	}
	pending := false
	for _, r := range g.Containers {
		pending = pending || !r.Removed && r.ID == ""
	}
	if !pending {
		return nil
	}
	d, err := newDocker(g.Endpoint)
	if err != nil {
		return err
	}
	defer func() { _ = d.Close() }()
	var failures error
	for i, r := range g.Containers {
		if r.Removed || r.ID != "" {
			continue
		}
		pinned, err := s.pinContainer(ctx, id, &g, i, d, true)
		if err == nil && pinned.ID != "" {
			err = removeContainer(ctx, d, pinned)
		}
		if err == nil {
			err = s.containerRemoved(id, &g, i)
		}
		failures = errors.Join(failures, err)
	}
	return failures
}
