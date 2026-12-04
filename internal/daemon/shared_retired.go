package daemon

import (
	"context"
	"errors"
	"reflect"
	"time"

	"github.com/containerd/errdefs"
	"github.com/moby/moby/client"
	v1 "github.com/octacian/backlot/api/v1"
	bolt "go.etcd.io/bbolt"
)

func (s *store) selectedShared(project, name string) (string, error) {
	var id string
	err := s.db.View(func(tx *bolt.Tx) error {
		id = string(tx.Bucket([]byte("shared_active")).Get([]byte(hash(project + "/" + name))))
		return nil
	})
	if err == nil && id == "" {
		err = problem("shared_missing", "active shared generation unavailable")
	}
	return id, err
}

// retireShared publishes detachment and deletion authority atomically. The caller
// holds both logical selection and exact generation locks after dependent checks.
func (s *store) retireShared(r *sharedServiceRecord, cause string) error {
	return s.db.Update(func(tx *bolt.Tx) error {
		key := []byte(hash(r.Project.ID + "/" + r.Name))
		active := tx.Bucket([]byte("shared_active"))
		if string(active.Get(key)) == r.ID {
			if err := active.Delete(key); err != nil {
				return err
			}
		}
		r.Retired, r.Destroying, r.Status = true, true, "destroying"
		r.RecoveryPending = false
		r.CreateUncertain = r.CreateUncertain || r.ServerCreateOutcome == ""
		// Retired authority has no SQL duty; keep the public configuration digest only.
		r.AdminPassword, r.ImageID, r.EffectiveArgs = "", "", nil
		r.Declaration = v1.SharedService{}
		r.Port, r.Failure = 0, ""
		return saveSharedTx(tx, r, cause)
	})
}

// cleanupRetiredShared never starts a server or reconstructs missing topology.
// Every pass reauthenticates names, including after a previously pinned effect was
// removed: removing one effect cannot settle earlier ambiguous requests.
func (s *store) cleanupRetiredShared(ctx context.Context, r *sharedServiceRecord, force bool, cause string) (resultErr error) {
	defer func() {
		if resultErr != nil {
			resultErr = s.sharedOperationResult(r, cause, resultErr)
		}
	}()
	if !r.Retired {
		return problem("state_corrupt", "cleanup requires a retired generation")
	}
	count, err := s.sharedDependents(r.ID, true)
	if err != nil {
		return err
	}
	if count != 0 {
		return problem("shared_in_use", "retired generation has retained consumers or allocations")
	}
	d, err := newDocker(r.Endpoint)
	if err != nil {
		return err
	}
	defer func() { _ = d.Close() }()
	var failures error
	// Always examine the pinned ID first. A name collision cannot hide that ID.
	if r.Server.ID != "" && !r.Server.Removed {
		failures = s.removeRetiredContainer(ctx, d, r, force, cause)
	}
	// Reconcile a late effect only with the original capability, never force/name.
	if failures == nil && (r.Server.ID == "" || r.Server.Removed) {
		probe := r.Server
		probe.ID = ""
		probe.Removed = false
		id, e := recoverResourceEffect(ctx, d, probe)
		if e == nil {
			r.Server.Removed = false
			if e = s.pinSharedID(r, id, cause); e == nil {
				e = s.removeRetiredContainer(ctx, d, r, false, cause)
			}
		} else if errdefs.IsNotFound(e) {
			r.Server.Removed = true
			e = s.saveShared(r, cause)
		}
		failures = errors.Join(failures, e)
	}
	// Network independence matters when a pending create refers to a removed
	// network: cleanup must not reserve it or reconstruct it to delete a container.
	for _, resource := range []*ownedResource{&r.Network, &r.Volume} {
		e := verifySharedResource(ctx, d, *resource, force)
		if errdefs.IsNotFound(e) {
			// An immutable network ID may be absent while its name has been reused.
			probe := *resource
			probe.ID = ""
			_, nameErr := recoverResourceEffect(ctx, d, probe)
			if !errdefs.IsNotFound(nameErr) {
				if nameErr == nil {
					nameErr = problem("cleanup_failed", "residual shared topology requires explicit maintenance")
				}
				failures = errors.Join(failures, nameErr)
				continue
			}
			resource.Removed = true
			e = nil
		} else if e == nil {
			// Removed is an observation, not authority to skip reauthentication.
			if resource.Removed {
				failures = errors.Join(failures, problem("cleanup_failed", "shared resource reappeared; preserved"))
				continue
			}
			if resource.ID == "" {
				resource.ID, e = recoverResourceEffect(ctx, d, *resource)
				if e == nil {
					e = s.saveShared(r, cause)
				}
			}
			if e == nil {
				e = removeForcedSharedResource(ctx, d, *resource)
			}
			if e == nil {
				if observed := verifySharedResource(ctx, d, *resource, force); !errdefs.IsNotFound(observed) {
					e = problem("cleanup_failed", "shared resource absence unverified")
				} else {
					resource.Removed = true
				}
			}
		}
		if e == nil {
			e = s.sharedPoint("remove-effect:" + resource.Kind)
		}
		if e == nil {
			e = s.saveShared(r, cause)
		}
		failures = errors.Join(failures, e)
	}
	if failures != nil {
		return sharedProviderError(failures)
	}
	r.Failure = ""
	if r.CreateUncertain || !r.Server.Removed || !r.Network.Removed || !r.Volume.Removed {
		return s.saveShared(r, cause)
	}
	if err = s.db.Update(func(tx *bolt.Tx) error { return tx.Bucket([]byte("shared_services")).Delete([]byte(r.ID)) }); err != nil {
		return err
	}
	r.LastTransition = &v1.SharedTransition{From: r.Status, To: "destroyed", Cause: cause, At: time.Now().UTC().Format(time.RFC3339Nano)}
	r.Status = "destroyed"
	r.Failure = ""
	return nil
}

func (s *store) removeRetiredContainer(ctx context.Context, d *dockerEngine, r *sharedServiceRecord, force bool, cause string) error {
	if err := verifySharedResource(ctx, d, r.Server, force); errdefs.IsNotFound(err) {
		r.Server.Removed = true
		return s.saveShared(r, cause)
	} else if err != nil {
		return sharedProviderError(err)
	}
	if err := s.sharedPoint("stop-server"); err != nil {
		return err
	}
	seconds := 10
	if _, err := d.ContainerStop(ctx, r.Server.ID, client.ContainerStopOptions{Timeout: &seconds}); err != nil && !errdefs.IsNotFound(err) {
		return sharedProviderError(err)
	}
	if err := removeForcedSharedResource(ctx, d, r.Server); err != nil {
		return sharedProviderError(err)
	}
	if err := s.sharedPoint("remove-effect:container"); err != nil {
		return err
	}
	if err := verifySharedResource(ctx, d, r.Server, force); !errdefs.IsNotFound(err) {
		return problem("cleanup_failed", "retired container absence unverified")
	}
	r.Server.Removed = true
	return s.saveShared(r, cause)
}

// runSharedCleanup is one daemon-owned, cancellable worker. Each generation has
// its own budget so an unavailable provider cannot delay listener startup.
func (s *store) runSharedCleanup(ctx context.Context) {
	timer := time.NewTicker(5 * time.Second)
	defer timer.Stop()
	for {
		ids, err := s.sharedIDs()
		if err == nil {
			for _, id := range ids {
				if ctx.Err() != nil {
					return
				}
				r, err := s.sharedService(id)
				if err != nil || (!r.Retired && !r.RecoveryPending) {
					continue
				}
				call, cancel := context.WithTimeout(ctx, 20*time.Second)
				unlock, err := s.lockShared(call, hash(r.Project.ID+"/"+r.Name))
				if err == nil {
					release := func() {}
					if id != hash(r.Project.ID+"/"+r.Name) {
						release, err = s.lockShared(call, id)
					}
					if err == nil {
						if r, err = s.sharedService(id); err == nil {
							if r.Retired {
								_ = s.cleanupRetiredShared(call, &r, false, "daemon_recovery")
							} else if r.RecoveryPending {
								// Recovery may run after runtime cleanup failed; the shared
								// locks protect the same consumer fence as foreground stop.
								dependents, checkErr := s.sharedDependents(id, false)
								if checkErr == nil && dependents == 0 {
									if err = s.stopShared(call, &r, "daemon_recovery"); err == nil {
										r.RecoveryPending = false
										_ = s.saveShared(&r, "daemon_recovery")
									}
								}
							}
						}
						release()
					}
					unlock()
				}
				cancel()
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
	}
}

func validateSharedSelection(tx *bolt.Tx) error {
	active := tx.Bucket([]byte("shared_active"))
	if err := active.ForEach(func(key, id []byte) error {
		r, err := decodeSharedService(tx.Bucket([]byte("shared_services")).Get(id), string(id))
		if err != nil {
			return err
		}
		if r.Retired || string(key) != hash(r.Project.ID+"/"+r.Name) {
			return problem("state_corrupt", "invalid active shared selection")
		}
		return nil
	}); err != nil {
		return err
	}
	return tx.Bucket([]byte("shared_services")).ForEach(func(key, raw []byte) error {
		r, err := decodeSharedService(raw, string(key))
		if err != nil {
			return err
		}
		selected := string(active.Get([]byte(hash(r.Project.ID + "/" + r.Name))))
		if r.Retired {
			if selected == r.ID || r.RecoveryPending || r.Port != 0 || !r.Destroying || r.Status != "destroying" || r.AdminPassword != "" || r.ImageID != "" || len(r.EffectiveArgs) != 0 || !reflect.DeepEqual(r.Declaration, v1.SharedService{}) {
				return problem("state_corrupt", "invalid retired shared authority")
			}
		} else if selected != r.ID {
			return problem("state_corrupt", "shared generation missing active selection")
		}
		return nil
	})
}

// prepareSharedRecovery publishes work before accepting requests, without provider
// calls. A foreground start under the same lock can reconcile it and clear it.
func (s *store) prepareSharedRecovery() error {
	return s.db.Update(func(tx *bolt.Tx) error {
		return tx.Bucket([]byte("shared_services")).ForEach(func(key, raw []byte) error {
			r, err := decodeSharedService(raw, string(key))
			if err != nil {
				return err
			}
			if r.Retired {
				return nil
			}
			r.RecoveryPending = true
			return put(tx, "shared_services", r.ID, r)
		})
	})
}
