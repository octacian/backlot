//go:build darwin || linux

package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/containerd/errdefs"
	"github.com/moby/moby/client"
	v1 "github.com/octacian/backlot/api/v1"
	"github.com/octacian/backlot/internal/plan"
	bolt "go.etcd.io/bbolt"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestSharedCreateRecoveryEarly(t *testing.T) {
	endpoint := os.Getenv("BACKLOT_DOCKER_TEST_ENDPOINT")
	if endpoint == "" {
		t.Skip("requires explicit local Docker endpoint and cached alpine:3.21")
	}
	binary := recipeBinary(t, "BACKLOT_INSTALLED_TEST_BINARY", "../../cmd/backlot")
	for _, forward := range []bool{true, false} {
		t.Run(fmt.Sprint(forward), func(t *testing.T) { testSharedDelayedCreate(t, binary, endpoint, forward) })
	}
}
func testSharedDelayedCreate(t *testing.T, binary, endpoint string, forward bool) {
	target, _ := url.Parse(endpoint)
	listener, err := net.Listen("unix", filepath.Join(shortTemp(t), "engine.sock"))
	if err != nil {
		t.Fatal(err)
	}
	transport := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", target.Path)
	}}
	release := make(chan struct{})
	requestDone := make(chan error, 1)
	var once sync.Once
	var intercepted atomic.Bool
	var creates atomic.Int32
	proxy := &httputil.ReverseProxy{Rewrite: func(r *httputil.ProxyRequest) { r.Out.URL.Scheme = "http"; r.Out.URL.Host = "docker" }, Transport: transport}
	server := &http.Server{ReadHeaderTimeout: time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/containers/create") {
			creates.Add(1)
		}
		if strings.HasSuffix(r.URL.Path, "/containers/create") && intercepted.CompareAndSwap(false, true) {
			body, err := io.ReadAll(r.Body)
			if err != nil {
				t.Error(err)
				w.WriteHeader(500)
				return
			}
			delayed := r.Clone(context.Background())
			delayed.RequestURI = ""
			delayed.URL.Scheme = "http"
			delayed.URL.Host = "docker"
			delayed.Body = io.NopCloser(bytes.NewReader(body))
			go func() {
				<-release
				if !forward {
					requestDone <- nil
					return
				}
				ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
				defer cancel()
				response, err := transport.RoundTrip(delayed.WithContext(ctx))
				if err == nil {
					_, _ = io.Copy(io.Discard, response.Body)
					_ = response.Body.Close()
					if response.StatusCode != 201 {
						err = fmt.Errorf("delayed create status %d", response.StatusCode)
					}
				}
				requestDone <- err
			}()
			http.Error(w, "fixture lost create reply", http.StatusServiceUnavailable)
			return
		}
		proxy.ServeHTTP(w, r)
	})}
	done := make(chan error, 1)
	go func() { done <- server.Serve(listener) }()
	t.Cleanup(func() { _ = server.Close(); <-done; transport.CloseIdleConnections() })

	h := newDockerHarness(t, binary, endpoint)
	h.alpine()
	h.close()
	state, err := openStore(h.dir)
	if err != nil {
		t.Fatal(err)
	}
	project, err := identifyShared(plan.Source{ProjectPath: h.project, CheckoutPath: h.project}, "fixture")
	if err != nil {
		t.Fatal(err)
	}
	if err := state.db.Update(func(tx *bolt.Tx) error { return registerSharedProject(tx, project) }); err != nil {
		t.Fatal(err)
	}
	record := sharedLockRecord(hash(project.ID + "/sql"))
	record.Project = project
	record.Endpoint = "unix://" + listener.Addr().String()
	// Alpine suffices: this fault occurs before SQL readiness or any allocation.
	record.Declaration.Image = "alpine:3.21"
	record.Declaration.ReadinessTimeout = "1m"
	// End after verified create/pin without waiting for an Alpine SQL server.
	// A deterministic missing executable fails start; ordinary provider steps
	// retain their full budget even on a loaded CI host.
	record.Declaration.Args = []string{"/backlot-fixture-missing-executable"}
	record.Configuration = sharedDigest(record.Declaration, record.Endpoint)
	newResource := func(kind string) ownedResource {
		token := newID()
		return ownedResource{Kind: kind, Token: token, Name: "backlot-" + token}
	}
	record.Server = newResource("container")
	record.Network = newResource("network")
	record.Volume = newResource("volume")
	record.ServerCreateOutcome = "never_submitted"
	record.Status = "intent"
	if err := state.saveSharedFixture(record); err != nil {
		t.Fatal(err)
	}
	_ = state.db.Close()
	h.start()
	t.Cleanup(func() {
		once.Do(func() { close(release) })
		if intercepted.Load() {
			select {
			case err := <-requestDone:
				if err != nil {
					t.Error(err)
				}
			case <-time.After(45 * time.Second):
				t.Error("original request unjoined")
				return
			}
		}
		_, err := h.cli.DestroyShared(context.Background(), v1.SharedDestroyRequest{APIVersion: v1.Version, ServiceID: record.ID})
		var detail *v1.PlanError
		if err != nil && (!errors.As(err, &detail) || detail.Code != "not_found") {
			t.Error("owned shared cleanup failed", err)
		}
	})
	output, err := exec.Command(binary, "shared", "start", "--state-dir", h.dir, "--json", record.ID).CombinedOutput()
	if err == nil || !intercepted.Load() {
		t.Fatal("create fault not reached", err, string(output))
	}
	if creates.Load() < 2 {
		t.Fatal("no-effect create was not retried", creates.Load())
	}
	h.crash()
	h.start()
	retired, err := h.cli.DestroyShared(context.Background(), v1.SharedDestroyRequest{APIVersion: v1.Version, ServiceID: record.ID})
	if err != nil || len(retired.Services) != 1 || !retired.Services[0].Retired || !retired.Services[0].CleanupPending {
		t.Fatal("retirement did not retain ambiguous authority", err)
	}
	once.Do(func() { close(release) })
	select {
	case err := <-requestDone:
		if err != nil {
			t.Fatal(err)
		}
		requestDone <- nil
	case <-time.After(45 * time.Second):
		t.Fatal("original request unjoined")
	}
	args := []string{"shared", "destroy", "--state-dir", h.dir, "--json"}
	args = append(args, record.ID)
	// The daemon worker must discover and remove the late effect, even without
	// the original network and after removing the newer successful retry's ID.
	wait, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	for {
		_, observed := h.engine.ContainerInspect(wait, record.Server.Name, client.ContainerInspectOptions{})
		if errdefs.IsNotFound(observed) {
			break
		}
		select {
		case <-wait.Done():
			t.Fatal("late container not removed", observed)
		case <-ticker.C:
		}
	}
	if forward {
		// Docker may create a new unlabelled volume for the late request. The
		// production cleanup must preserve it; this fixture owns that request.
		volume, e := h.engine.VolumeInspect(context.Background(), record.Volume.Name, client.VolumeInspectOptions{})
		if e == nil && volume.Volume.Labels["io.backlot.owner"] == "" {
			_, e = h.engine.VolumeRemove(context.Background(), record.Volume.Name, client.VolumeRemoveOptions{})
			if e != nil {
				t.Fatal(e)
			}
		}
	}
	if output, err := exec.Command(binary, args...).CombinedOutput(); err != nil {
		t.Fatal("targeted destroy failed", err, string(output))
	}
	status, err := h.cli.Shared(context.Background(), "inspect", v1.SharedRequest{APIVersion: v1.Version, ServiceID: record.ID})
	if err != nil || !status.Services[0].CleanupPending {
		t.Fatal("absence falsely finished ambiguous retirement", err)
	}
	if _, err := h.engine.ContainerInspect(context.Background(), record.Server.Name, client.ContainerInspectOptions{}); !errdefs.IsNotFound(err) {
		t.Fatal("shared server remains", err)
	}
	if _, err := h.engine.VolumeInspect(context.Background(), record.Volume.Name, client.VolumeInspectOptions{}); !errdefs.IsNotFound(err) {
		t.Fatal("shared volume remains", err)
	}
	if _, err := h.engine.NetworkInspect(context.Background(), record.Network.Name, client.NetworkInspectOptions{}); !errdefs.IsNotFound(err) {
		t.Fatal("shared network remains", err)
	}
	intercepted.Store(false)
}

// TestSharedGenerationReuse retains an ambiguous old generation while proving
// fresh SQL storage and allocation parents. The delayed-create test exercises the
// real ambiguity producer; this case injects only its durable historical state.
func TestSharedGenerationReuse(t *testing.T) {
	f := newSharedMariaDBFixture(t, true)
	first := f.run("host", f.h.project)
	old := f.shared(t)
	credential := f.credential(t, first.Instance.ID, "native")
	witness := independentSharedWitness(t, f.db(t, credential))
	verifySharedWitness(t, f.db(t, credential), witness)
	// This independent service-level witness survives allocation release, so a
	// replacement accidentally sharing the old volume cannot pass vacuously.
	generationWitness := "generation_" + newID()[:16]
	oldAdmin := f.liveAdmin(t)
	if _, err := oldAdmin.Exec("CREATE DATABASE `" + generationWitness + "`"); err != nil {
		t.Fatal(err)
	}
	var present int
	if err := oldAdmin.QueryRow("SELECT COUNT(*) FROM information_schema.SCHEMATA WHERE SCHEMA_NAME=?", generationWitness).Scan(&present); err != nil || present != 1 {
		t.Fatal("service witness not established", err)
	}
	_ = oldAdmin.Close()
	f.cli("destroy", "--state-dir", f.h.dir, "--json", first.Instance.ID)
	f.h.close()
	state, err := openStore(f.h.dir)
	if err != nil {
		t.Fatal(err)
	}
	r, err := state.sharedService(old.ID)
	if err != nil {
		t.Fatal(err)
	}
	oldResources := []ownedResource{r.Server, r.Volume, r.Network}
	r.CreateUncertain = true
	if err = state.saveShared(&r, "daemon_recovery"); err != nil {
		t.Fatal(err)
	}
	if err = state.db.Close(); err != nil {
		t.Fatal(err)
	}
	f.h.start()
	retired, err := f.h.cli.DestroyShared(context.Background(), v1.SharedDestroyRequest{APIVersion: v1.Version, ServiceID: old.ID})
	if err != nil || !retired.Services[0].CleanupPending {
		t.Fatal("old retirement lost uncertainty", err)
	}
	if _, err = f.h.cli.Shared(context.Background(), "start", v1.SharedRequest{APIVersion: v1.Version, ServiceID: old.ID}); err == nil {
		t.Fatal("retired generation started")
	}
	// Select the new ID from allocation ownership, never reinterpret the old ID.
	f.serviceID = ""
	// The fixture's ordinary helper expects exactly one active service; discover
	// this replacement directly because list intentionally includes the retired one.
	output := f.cli("run", "host", "--project", f.h.project, "--config", f.configuration, "--state-dir", f.h.dir, "--startup-timeout", "90s", "--job-timeout", "30s", "--json")
	var second v1.InstanceResponse
	if err = json.Unmarshal(output, &second); err != nil || second.Instance.Status != v1.RuntimeReady {
		t.Fatal("fresh use failed", err)
	}
	nextCredential := f.credential(t, second.Instance.ID, "native")
	if nextCredential == credential {
		t.Fatal("replacement reused allocation credentials")
	}
	f.db(t, nextCredential)
	admin := f.liveAdmin(t)
	var count int
	if err = admin.QueryRow("SELECT COUNT(*) FROM information_schema.SCHEMATA WHERE SCHEMA_NAME=?", generationWitness).Scan(&count); err != nil || count != 0 {
		t.Fatal("old SQL state reached replacement", err)
	}
	listed, err := f.h.cli.Shared(context.Background(), "list", v1.SharedRequest{APIVersion: v1.Version})
	if err != nil {
		t.Fatal(err)
	}
	for _, candidate := range listed.Services {
		if !candidate.Retired {
			f.serviceID = candidate.ID
		}
	}
	if f.serviceID == "" || f.serviceID == old.ID {
		t.Fatal("replacement did not get independent identity")
	}
	f.h.close()
	state, err = openStore(f.h.dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = state.db.Close() }()
	replacement, err := state.sharedService(f.serviceID)
	if err != nil {
		t.Fatal(err)
	}
	for index, resource := range []ownedResource{replacement.Server, replacement.Volume, replacement.Network} {
		if resource.Name == oldResources[index].Name || resource.Token == oldResources[index].Token {
			t.Fatal("replacement reused retired resource authority")
		}
	}
	oldRecord, err := state.sharedService(old.ID)
	if err != nil || !oldRecord.Retired || !oldRecord.CreateUncertain || oldRecord.AdminPassword != "" || oldRecord.ImageID != "" {
		t.Fatal("retirement lost cleanup authority or retained launch secrets", err)
	}
	allocations, err := state.sharedAllocations(second.Instance.ID)
	if err != nil || allocations["database"].ServiceID != replacement.ID {
		t.Fatal("allocation selected wrong physical generation", err)
	}
}
