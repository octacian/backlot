//go:build darwin || linux

package daemon

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	v1 "github.com/octacian/backlot/api/v1"
	"github.com/octacian/backlot/internal/native"
)

func TestNativeSurvivorAcknowledgementRuntime(t *testing.T) {
	binary := buildFixtureBinary(t, t.TempDir(), "../../cmd/backlot")
	h := newNativeFaultHarness(t, binary)
	h.manifest.Resources["data"] = v1.Resource{Kind: "directory"}
	scene := h.manifest.Scenes["dev"]
	scene.Resources = append(scene.Resources, "data")
	h.manifest.Scenes["dev"] = scene
	h.write()
	id := h.run("dev").Instance.ID
	h.state(id, v1.RuntimeReady)
	paths, err := filepath.Glob(filepath.Join(h.dir, "data", "*"))
	if err != nil || len(paths) != 1 {
		t.Fatal("data generation", paths, err)
	}
	witness := filepath.Join(paths[0], "witness")
	if err := os.WriteFile(witness, []byte("retain"), 0600); err != nil {
		t.Fatal(err)
	}
	identity := h.guardianCapability(id)
	h.retainFixtureCleanup()
	if err := native.CrashForTest(identity); err != nil {
		t.Fatal(err)
	}
	h.state(id, v1.Failed)
	h.absent()
	run := func(args ...string) ([]byte, error) {
		return exec.Command(binary, append(args, "--state-dir", h.dir, "--json", id)...).CombinedOutput()
	}
	if out, err := run("stop", "--force"); err != nil {
		t.Fatal(err, string(out))
	}
	if out, err := run("destroy"); err == nil {
		t.Fatal("ordinary destroy bypassed abandonment", string(out))
	}
	if data, err := os.ReadFile(witness); err != nil || string(data) != "retain" {
		t.Fatal("refusal lost data", err)
	}
	prior, err := h.cli.Inspect(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	stale := &v1.NativeSurvivorAcknowledgement{InstanceID: id, Attempt: prior.Instance.Execution.Attempt, History: prior.Instance.NativeOwnershipWarnings}
	if out, err := run("reset"); err == nil {
		t.Fatal("ordinary reset bypassed abandonment", string(out))
	}
	out, err := exec.Command(binary, "scene", "reset", "--project", h.project, "--acknowledge-native-survivors", "--state-dir", h.dir, "--json", "dev").CombinedOutput()
	if err != nil {
		t.Fatal(err, string(out))
	}
	var replacement v1.InstanceResponse
	if err := json.Unmarshal(out, &replacement); err != nil || replacement.Instance.Status != v1.RuntimeReady || !replacement.NativeSurvivorsAcknowledged || len(replacement.Instance.NativeOwnershipWarnings) != 1 {
		t.Fatal("reset acknowledgement/result", err, string(out))
	}
	if _, err := os.Stat(witness); !os.IsNotExist(err) {
		t.Fatal("reset retained old generation", err)
	}
	if _, err := h.cli.DestroyWithRequest(context.Background(), v1.DestroyRequest{APIVersion: v1.Version, InstanceID: id, AcknowledgeNativeSurvivors: stale}); err == nil {
		t.Fatal("stale consent authorized replacement")
	} else {
		code(t, err, "conflict")
	}
	if out, err := run("destroy"); err == nil {
		t.Fatal("reset consent leaked to replacement deletion", string(out))
	}
	out, err = run("destroy", "--acknowledge-native-survivors")
	if err != nil {
		t.Fatal(err, string(out))
	}
	var destroyed v1.InstanceResponse
	if err := json.Unmarshal(out, &destroyed); err != nil || destroyed.Instance.Status != v1.Destroyed || !destroyed.NativeSurvivorsAcknowledged {
		t.Fatal("destroy result", err, string(out))
	}
	if _, err := os.Stat(witness); !os.IsNotExist(err) {
		t.Fatal("acknowledged destroy retained data", err)
	}
}
