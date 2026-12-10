//go:build darwin || linux

package daemon

import (
	"bytes"
	"context"
	v1 "github.com/octacian/backlot/api/v1"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/octacian/backlot/internal/manifest"
	"github.com/octacian/backlot/internal/native"
	"github.com/octacian/backlot/internal/plan"
)

func testAuthorityStorage(t *testing.T) native.Storage {
	t.Helper()
	root, err := os.MkdirTemp("/tmp", "bls-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(root) })
	return native.Storage{Directory: root, Owner: t.Name()}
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

func testAuthorityReceiptRecovery(t *testing.T, binary string) {
	s, id := historyFixture(t)
	a := acceptHistory(t, s, id, v1.Starting, -1)
	storage := native.Storage{Directory: s.directory, Owner: id}
	log, err := os.Create(filepath.Join(s.directory, "fixture-output"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = log.Close() }()
	group, err := native.StartApplication(binary, log, log, "app", a.Result.Attempt, storage)
	if err != nil {
		t.Fatal(err)
	}
	stopped := false
	t.Cleanup(func() {
		if !stopped {
			if err := group.Stop(0); err != nil {
				t.Error("owned guardian cleanup", err)
			}
		}
	})
	if err := group.Activate(native.Spec{Executable: "/bin/sleep", Args: []string{"60"}, Directory: s.directory, Environment: os.Environ(), Component: "app", Attempt: a.Result.Attempt}); err != nil {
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
