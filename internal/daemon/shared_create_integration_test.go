//go:build darwin || linux

package daemon

import (
	"bytes"
	"context"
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
		_, err := h.cli.DestroyShared(context.Background(), v1.SharedDestroyRequest{APIVersion: v1.Version, ServiceID: record.ID, AcknowledgeUnknownContainerCreates: true})
		var detail *v1.PlanError
		if err != nil && (!errors.As(err, &detail) || detail.Code != "not_found") {
			t.Error("owned shared cleanup failed", err)
		}
	})
	output, err := exec.Command(binary, "shared", "start", "--state-dir", h.dir, "--json", record.ID).CombinedOutput()
	if err == nil || !intercepted.Load() {
		t.Fatal("create fault not reached", err, string(output))
	}
	for _, action := range []string{"start", "stop"} {
		if _, err := h.cli.Shared(context.Background(), action, v1.SharedRequest{APIVersion: v1.Version, ServiceID: record.ID}); err == nil {
			t.Fatal("transient absence settled create", action)
		}
	}
	if creates.Load() != 1 {
		t.Fatal("unknown submission was retried", creates.Load())
	}
	h.crash()
	h.start()
	if _, err := h.cli.DestroyShared(context.Background(), v1.SharedDestroyRequest{APIVersion: v1.Version, ServiceID: record.ID, Force: true}); err == nil {
		t.Fatal("force settled unknown across restart")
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
	if !forward {
		args = append(args, "--acknowledge-unknown-container-creates")
	}
	args = append(args, record.ID)
	if output, err := exec.Command(binary, args...).CombinedOutput(); err != nil {
		t.Fatal("targeted destroy failed", err, string(output))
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
