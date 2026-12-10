//go:build darwin || linux

package daemon

import (
	"bytes"
	"context"
	v1 "github.com/octacian/backlot/api/v1"
	bolt "go.etcd.io/bbolt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/octacian/backlot/internal/manifest"
	"github.com/octacian/backlot/internal/native"
	"github.com/octacian/backlot/internal/plan"
)

// The returned callback discharges the root only after joined cleanup or owned-fixture absence.
func testAuthorityStorage(t *testing.T) (native.Storage, func()) {
	t.Helper()
	root, err := os.MkdirTemp("/tmp", "bls-")
	if err != nil {
		t.Fatal(err)
	}
	owner := &nativeHarness{t: t, dir: root, waited: true, cleanupUnverified: true}
	owner.registerStateCleanup(root, false)
	return native.Storage{Directory: root, Owner: t.Name()}, func() { owner.cleanupUnverified = false }
}

// seedAuthority is a private filesystem residue, not a fabricated cleanup proof.
func seedAuthority(t *testing.T, s *service, id string) (string, string) {
	t.Helper()
	storage := native.Storage{Directory: s.directory, Owner: id}
	if err := storage.Prepare(); err != nil {
		t.Fatal(err)
	}
	bucket := filepath.Join(s.directory, "n", hash(id)[:24])
	child := filepath.Join(bucket, "123")
	if err := os.Mkdir(child, 0700); err != nil {
		t.Fatal(err)
	}
	receipt := filepath.Join(child, "receipt.json")
	if err := os.WriteFile(receipt, []byte("private prior-attempt capability witness"), 0600); err != nil {
		t.Fatal(err)
	}
	return bucket, receipt
}

func TestAuthorityDestroyRetryAndPruning(t *testing.T) {
	s, id := historyFixture(t)
	old := acceptHistory(t, s, id, v1.Stopped, time.Hour)
	writeAttemptLog(t, s, old, false)
	bucket, receipt := seedAuthority(t, s, id)
	acceptHistory(t, s, id, v1.Stopped, 0) // Replacement journal no longer lists old authorities.
	keep := 0
	if _, err := s.pruneHistory(context.Background(), v1.HistoryPruneRequest{APIVersion: v1.Version, InstanceID: id, Keep: &keep}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(receipt); err != nil {
		t.Fatal("ordinary prune removed authority", err)
	}
	marker := filepath.Join(bucket, "owner")
	if err := os.WriteFile(marker, []byte("another instance"), 0600); err != nil {
		t.Fatal(err)
	}
	// Exercise the existing post-runtime/data erasure intent, as the history tests do.
	if _, err := s.eraseDestroyed(id); err == nil {
		t.Fatal("destroy accepted a mismatched authority owner")
	}
	if _, err := os.Stat(receipt); err != nil {
		t.Fatal("mismatched authority erased", err)
	}
	if len(storedBytes(t, s.store, "evidence_deletions", id+"/")) == 0 {
		t.Fatal("erasure failure lost retry intent")
	}
	if err := os.WriteFile(marker, []byte(id), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.destroyWithForce(context.Background(), id, false); err != nil {
		t.Fatal("destroy retry", err)
	}
	if _, err := os.Stat(bucket); !os.IsNotExist(err) {
		t.Fatal("successful destroy retained capability residue", err)
	}
	if len(storedBytes(t, s.store, "evidence_deletions", id+"/")) != 0 {
		t.Fatal("successful retry retained deletion intent")
	}
}

// authorityRuntimeFixture preserves authority paths when a native join is uncertain.
func authorityRuntimeFixture(t *testing.T) (*service, string, *nativeHarness) {
	t.Helper()
	directory, err := os.MkdirTemp("/tmp", "bl-authority-")
	if err != nil {
		t.Fatal(err)
	}
	owner := &nativeHarness{t: t, dir: directory, waited: true}
	owner.registerStateCleanup(directory, false)
	s, id := historyFixture(t, directory)
	return s, id, owner
}

func testAuthorityReceiptRecovery(t *testing.T, binary string) {
	s, id, owner := authorityRuntimeFixture(t)
	a := acceptHistory(t, s, id, v1.Starting, -1)
	storage := native.Storage{Directory: s.directory, Owner: id}
	log, err := os.Create(filepath.Join(s.directory, "fixture-output"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = log.Close() }()
	group, err := native.StartApplication(binary, log, log, "app", a.Result.Attempt, storage)
	stopped := false
	if group != nil {
		t.Cleanup(func() {
			if !stopped {
				if err := group.Stop(0); err != nil {
					owner.cleanupUnverified = true
					t.Error("owned guardian cleanup uncertain; preserving private authority state", err)
					return
				}
				if group.Alive() {
					owner.cleanupUnverified = true
					t.Error("owned guardian join uncertain; preserving private authority state")
				}
			}
		})
	}
	if err != nil {
		t.Fatal(err)
	}
	journal, err := s.store.runtime(id)
	if err != nil {
		t.Fatal(err)
	}
	journal.Groups = []native.Identity{group.Identity}
	if err := s.store.saveRuntime(id, journal); err != nil {
		t.Fatal(err)
	}
	if err := group.Activate(native.Spec{Executable: "/bin/sleep", Args: []string{"60"}, Directory: s.directory, Environment: os.Environ(), Component: "app", Attempt: a.Result.Attempt}); err != nil {
		t.Fatal(err)
	}
	if err := group.Stop(0); err != nil {
		t.Fatal(err)
	}
	stopped = true
	receipt := filepath.Join(filepath.Dir(group.Identity.Control), "receipt.json")
	original, err := os.ReadFile(receipt)
	if err != nil {
		t.Fatal(err)
	}
	// Wrong capability remains a failure even when a receipt exists.
	mismatch := group.Identity
	mismatch.Token = strings.Repeat("f", 64)
	if _, err := native.StopResult(mismatch, 0); err == nil {
		t.Fatal("receipt accepted mismatched identity")
	}
	if cleaner, err := exec.LookPath("systemd-tmpfiles"); runtime.GOOS == "linux" && err == nil {
		scratch := shortTemp(t)
		witness := filepath.Join(scratch, "receipt.json")
		if err := os.WriteFile(witness, original, 0600); err != nil {
			t.Fatal(err)
		}
		config := filepath.Join(shortTemp(t), "tmpfiles.conf")
		if err := os.WriteFile(config, []byte("d "+scratch+" 0700 - - 0\n"), 0600); err != nil {
			t.Fatal(err)
		}
		if out, err := exec.Command(cleaner, "--clean", "--prefix="+scratch, config).CombinedOutput(); err != nil {
			t.Fatalf("owned cleaner: %v %s", err, out)
		}
		if _, err := os.Stat(witness); !os.IsNotExist(err) {
			t.Fatal("cleaner did not remove temporary witness", err)
		}
		if after, err := os.ReadFile(receipt); err != nil || !bytes.Equal(original, after) {
			t.Fatal("cleaner lost persistent proof", err)
		}
	} else {
		t.Log("systemd age-cleaner unavailable; authenticated recovery still exercised")
	}
	// Reopen before any release commit: recovery must use the retained exact receipt.
	reopenHistoryStore(t, s)
	if err := s.store.recoverExecution(id); err != nil {
		t.Fatal("receipt recovery after reopen", err)
	}
	if _, err := os.Stat(receipt); !os.IsNotExist(err) {
		t.Fatal("durably released receipt retained", err)
	}
	if err := s.store.recoverExecution(id); err != nil {
		t.Fatal("retired receipt invalidated durable release", err)
	}
}

func TestManagedAuthorityRetirement(t *testing.T) {
	s, _ := historyFixture(t)
	storage := native.Storage{Directory: s.directory, Owner: native.ManagedOwner}
	if err := storage.Prepare(); err != nil {
		t.Fatal(err)
	}
	bucket := filepath.Join(s.directory, "n", "g")
	child := filepath.Join(bucket, "123")
	if err := os.Mkdir(child, 0700); err != nil {
		t.Fatal(err)
	}
	receipt := filepath.Join(child, "receipt.json")
	if err := os.WriteFile(receipt, []byte("private stopped guardian"), 0600); err != nil {
		t.Fatal(err)
	}
	r := managedRecord{Scope: newID(), Config: manifest.CaddyDefaults(v1.CaddyConfig{Mode: "managed", Executable: "/explicit/caddy"}), Status: "stopped"}
	marker := filepath.Join(bucket, "owner")
	if err := os.WriteFile(marker, []byte("another owner"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := s.store.stopManaged(&r, nil); err == nil {
		t.Fatal("managed removal failure suppressed")
	}
	persisted, err := s.store.managed()
	if err != nil || persisted.Identity != nil || persisted.Pending || persisted.Status != "stopped" {
		t.Fatal("retirement preceded stopped commit", err)
	}
	if err := os.WriteFile(marker, []byte(native.ManagedOwner), 0600); err != nil {
		t.Fatal(err)
	}
	// Existing relinquishment is not authority to erase a possibly live guardian.
	r.NativeAbandonments = []nativeAbandonment{{Groups: []native.Identity{{Control: filepath.Join(child, "s")}}}}
	if err := s.store.retireManagedStorage(r); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(receipt); err != nil {
		t.Fatal("relinquished authority erased", err)
	}
	r.NativeAbandonments = nil
	if err := s.store.stopManaged(&r, nil); err != nil {
		t.Fatal("managed stopped retry", err)
	}
	if _, err := os.Stat(bucket); !os.IsNotExist(err) {
		t.Fatal("stopped gateway retained authority", err)
	}
}

func TestAuthorityPathRejectsBeforeLaunchIntent(t *testing.T) {
	project := shortTemp(t)
	config := writeFixture(t, project)
	source, err := plan.Locate(project)
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := plan.Prepare(source, v1.PlanRequest{ProjectPath: project, ConfigPath: config, Scene: "dev"})
	if err != nil {
		t.Fatal(err)
	}
	captured, err := captureSource(source)
	if err != nil {
		t.Fatal(err)
	}
	directory := filepath.Join(shortTemp(t), strings.Repeat("x", 80))
	if err := os.Mkdir(directory, 0700); err != nil {
		t.Fatal(err)
	}
	s := &service{directory: directory}
	journal := runtimeRecord{Attempt: newID(), NativeNotStarted: true}
	entry := &execution{source: captured}
	result := &v1.ExecutionResult{Attempt: journal.Attempt}
	group, err := s.launch(context.Background(), newID(), "app", "/never-executed", v1.Command{}, "", nil, snapshot, result, entry, &journal)
	if err == nil || !strings.Contains(err.Error(), "shorter persistent --state-dir") {
		t.Fatal("missing actionable path rejection", err)
	}
	if group != nil || journal.LaunchPending || !journal.NativeNotStarted || len(entry.groups) != 0 {
		t.Fatal("path overflow consumed the prelaunch boundary")
	}
}

func testKeptAuthorityRetirementRetry(t *testing.T, binary string) {
	for _, drift := range []string{"none", "generation", "effect", "local-owner", "attempt", "cancelled", "recovery", "force"} {
		t.Run(drift, func(t *testing.T) {
			s, id, owner := authorityRuntimeFixture(t)
			a := acceptHistory(t, s, id, v1.Failed, 0)
			result := a.Result
			result.Kept = true
			result.CollectionFailure = "original fixture collection gap"
			if _, err := s.store.execution(id, v1.Failed, &result); err != nil {
				t.Fatal(err)
			}
			storage := native.Storage{Directory: s.directory, Owner: id}
			log, err := os.Create(filepath.Join(s.directory, "fixture-output"))
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = log.Close() }()
			entry := &execution{attempt: a.Result.Attempt, kept: true}
			joined := false
			// Every returned owner is retained, including a partial launch error.
			t.Cleanup(func() {
				if joined {
					return
				}
				for _, group := range entry.groups {
					if err := group.Stop(0); err != nil {
						owner.cleanupUnverified = true
						t.Error("owned kept guardian cleanup uncertain; preserving authority", err)
					}
				}
			})
			journal, err := s.store.runtime(id)
			if err != nil {
				t.Fatal(err)
			}
			for range 2 {
				group, err := native.StartApplication(binary, log, log, "app", a.Result.Attempt, storage)
				if group != nil {
					entry.groups = append(entry.groups, group)
					journal.Groups = append(journal.Groups, group.Identity)
				}
				if err != nil {
					t.Fatal(err)
				}
			}
			if err := s.store.saveRuntime(id, journal); err != nil {
				t.Fatal(err)
			}
			releasedOutputs := 0
			entry.outputRelease = func() { releasedOutputs++ }
			blocked := filepath.Dir(journal.Groups[1].Control)
			if err := os.Chmod(blocked, 0755); err != nil {
				t.Fatal(err)
			}
			if _, err := s.stopKept(id, entry); err == nil {
				t.Fatal("partial retirement unexpectedly succeeded")
			}
			saved, err := s.store.runtime(id)
			if err != nil || saved.Release == nil {
				t.Fatal("retirement failure preceded durable release", err)
			}
			// The actual producer committed release after joining both exact guardians.
			for _, group := range entry.groups {
				if group.Alive() {
					t.Fatal("release preceded guardian join")
				}
			}
			joined = true
			firstReceipt := filepath.Join(filepath.Dir(journal.Groups[0].Control), "receipt.json")
			if _, err := os.Stat(firstReceipt); !os.IsNotExist(err) {
				t.Fatal("partial retirement did not erase the first proof", err)
			}
			if !entry.kept || releasedOutputs != 0 {
				t.Fatal("failed retirement released kept/output ownership")
			}
			if drift == "force" {
				entry.done = make(chan struct{})
				close(entry.done)
				s.executions = map[string]*execution{id: entry}
				forced, forceErr := s.stopRuntimeRequest(context.Background(), v1.StopRequest{APIVersion: v1.Version, InstanceID: id, ExpectedAttempt: a.Result.Attempt, Force: true})
				retained, readErr := s.store.runtime(id)
				matches := false
				if readErr == nil {
					readErr = s.store.db.View(func(tx *bolt.Tx) error {
						r, err := load(tx, id)
						if err != nil {
							return err
						}
						facts, err := consumerRecords(tx, r)
						if err == nil {
							matches = consumerReleaseMatches(tx, facts)
						}
						return err
					})
				}
				if forceErr == nil || readErr != nil || len(forced.NativeOwnershipWarnings) != 0 || !reflect.DeepEqual(retained.Groups, saved.Groups) || !matches || !entry.kept || releasedOutputs != 0 {
					t.Fatalf("force converted committed retirement into abandonment: err=%v read=%v warnings=%d groups=%d matches=%v", forceErr, readErr, len(forced.NativeOwnershipWarnings), len(retained.Groups), matches)
				}
				if _, err := s.store.abandonNative(context.Background(), id, a.Result.Attempt); err == nil {
					t.Fatal("direct waiver discarded an exact committed release")
				}
				retained, err = s.store.runtime(id)
				if err != nil || !reflect.DeepEqual(retained.Groups, saved.Groups) {
					t.Fatal("direct waiver changed released native groups", err)
				}

			}
			if err := os.Chmod(blocked, 0700); err != nil {
				t.Fatal(err)
			}
			resources, err := s.store.resources(id)
			if err != nil {
				t.Fatal(err)
			}
			switch drift {
			case "local-owner":
				entry.groups[0].Identity.Birth = "changed local owner"
			case "generation":
				changed := resources
				changed.ID, changed.Resources, changed.Initialized = newID(), map[string]ownedResource{}, map[string]bool{}
				if err := s.store.saveResources(id, changed); err != nil {
					t.Fatal(err)
				}
			case "effect":
				changed := saved
				changed.Groups = append([]native.Identity(nil), saved.Groups...)
				changed.Groups[0].Birth = "changed"
				if err := s.store.saveRuntime(id, changed); err != nil {
					t.Fatal(err)
				}
			case "attempt":
				changed := result
				changed.Attempt = newID()
				if _, err := s.store.replaceTestExecution(id, v1.Failed, &changed); err != nil {
					t.Fatal(err)
				}
			}
			if drift != "none" && drift != "recovery" && drift != "force" {
				checkpoints := []func() bool{}
				if drift == "cancelled" {
					checkpoints = append(checkpoints, func() bool { return false })
				}
				if _, err := s.stopKept(id, entry, checkpoints...); err == nil {
					t.Fatal("changed or cancelled release bypassed native proof")
				}
				if !entry.kept || releasedOutputs != 0 {
					t.Fatal("mismatched release relinquished owners")
				}
				if drift == "attempt" {
					// Accepting a successor advances the durable sequence. Restoring an
					// old result must not revive its release or discharge this stale owner.
					return
				}
				entry.groups[0].Identity = journal.Groups[0]
				if err := s.store.saveResources(id, resources); err != nil {
					t.Fatal(err)
				}
				if err := s.store.saveRuntime(id, saved); err != nil {
					t.Fatal(err)
				}
				if _, err := s.store.replaceTestExecution(id, v1.Failed, &result); err != nil {
					t.Fatal(err)
				}
			}
			if drift == "recovery" {
				if err := s.store.recoverExecution(id); err != nil {
					t.Fatal("released recovery retry failed", err)
				}
				current, err := s.store.inspect(id)
				if err != nil || current.Execution.Kept || current.Execution.CleanupFailure != "" {
					t.Fatal("recovery failed to settle retired proof", err)
				}
			} else {
				var final v1.Instance
				var err error
				if drift == "force" {
					final, err = s.stopRuntimeRequest(context.Background(), v1.StopRequest{APIVersion: v1.Version, InstanceID: id})
				} else {
					final, err = s.stopKept(id, entry)
				}
				if err != nil || entry.kept || final.Execution.Kept || releasedOutputs != 1 || final.Execution.CollectionFailure != result.CollectionFailure {
					t.Fatal("repaired retirement retry failed to settle kept/output owners", err)
				}
			}
			if _, err := os.Stat(blocked); !os.IsNotExist(err) {
				t.Fatal("successful retry left pending authority retirement", err)
			}
		})
	}
}

func TestAuthorityPartialLaunchFailureChild(t *testing.T) {
	binary := os.Getenv("BACKLOT_AUTHORITY_PARTIAL_LAUNCH")
	if binary == "" {
		return
	}
	testAuthorityReceiptRecovery(t, binary)
}

func TestAuthorityPartialLaunchPreservesPrivateState(t *testing.T) {
	directory := shortTemp(t)
	binary := filepath.Join(directory, "inactive-guardian")
	// Reading the initialization frame synchronizes exit after native identity
	// capture. This owned helper never activates or launches application work.
	if err := os.WriteFile(binary, []byte("#!/bin/sh\nIFS= read -r initialization\nexit 17\n"), 0700); err != nil {
		t.Fatal(err)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	command := exec.Command(self, "-test.run=^TestAuthorityPartialLaunchFailureChild$", "-test.v")
	command.Env = append(os.Environ(), "BACKLOT_AUTHORITY_PARTIAL_LAUNCH="+binary)
	output, err := command.CombinedOutput()
	if err == nil || !bytes.Contains(output, []byte("native application guardian could not start")) || !bytes.Contains(output, []byte("owned guardian cleanup uncertain; preserving private authority state")) {
		t.Fatalf("partial launch did not run retained cleanup: %v %s", err, output)
	}
	retained := ""
	for _, line := range strings.Split(string(output), "\n") {
		if _, tail, ok := strings.Cut(line, "preserved owned fixture state "); ok {
			fields := strings.Fields(tail)
			if len(fields) > 0 {
				retained = fields[0]
			}
		}
	}
	if !strings.HasPrefix(retained, "/tmp/bl-authority-") {
		t.Fatalf("partial launch lost its private diagnostic root: %s", output)
	}
	// Start returned only after this no-workload helper exited and joined. The
	// failed child retained state despite missing proof; the owning parent can now
	// remove this exact diagnostic fixture without inferring workload absence.
	t.Cleanup(func() {
		if err := os.RemoveAll(retained); err != nil {
			t.Error(err)
		}
	})
	if info, err := os.Lstat(retained); err != nil || !info.IsDir() {
		t.Fatal("uncertain cleanup erased private state", err)
	}
	if _, err := os.Stat(filepath.Join(retained, "n")); err != nil {
		t.Fatal("partial launch erased its authority boundary", err)
	}
}

func TestAuthorityStorageCleanupOwnership(t *testing.T) {
	for _, verified := range []bool{false, true} {
		var root string
		t.Run(map[bool]string{false: "unverified", true: "verified"}[verified], func(t *testing.T) {
			storage, releaseStorage := testAuthorityStorage(t)
			root = storage.Directory
			if err := os.WriteFile(filepath.Join(root, "witness"), []byte("owned fixture"), 0600); err != nil {
				t.Fatal(err)
			}
			if verified {
				releaseStorage()
			} // Independent zero-launch fixture ownership.
		})
		// This parent created files only; no process owner exists in either branch.
		t.Cleanup(func() {
			if err := os.RemoveAll(root); err != nil {
				t.Error(err)
			}
		})
		_, err := os.Stat(filepath.Join(root, "witness"))
		if verified && !os.IsNotExist(err) || !verified && err != nil {
			t.Fatal("authority root cleanup ignored ownership", verified, err)
		}
	}
}
