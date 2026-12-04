package daemon

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/containerd/errdefs"
	"github.com/moby/moby/api/pkg/stdcopy"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/mount"
	"github.com/moby/moby/api/types/network"
	"github.com/moby/moby/client"
	v1 "github.com/octacian/backlot/api/v1"
	"github.com/octacian/backlot/internal/localipc"
	"github.com/octacian/backlot/internal/native"
	"github.com/octacian/backlot/internal/plan"
)

// dockerEngine is the official Docker client boundary, with explicit local
// endpoint selection and API negotiation. Image building/pulling is external.
type dockerEngine struct {
	*client.Client
	stopClient *client.Client
	// stopSlack extends a stop request beyond the engine grace; zero selects dockerStopSlack.
	stopSlack time.Duration
}

const (
	// Covers a cold or idle engine (e.g. Docker Desktop waking) answering create;
	// a client-side timeout does not cancel the engine's work.
	dockerHeaderTimeout = 30 * time.Second
	dockerStopSlack     = 10 * time.Second
)

func newDocker(endpoint string) (*dockerEngine, error) {
	return newDockerWithBounds(endpoint, dockerHeaderTimeout, dockerStopSlack)
}

// newDockerWithBounds exists so tests can shorten the transport bounds.
func newDockerWithBounds(endpoint string, header, stopSlack time.Duration) (*dockerEngine, error) {
	parsed, parseErr := url.Parse(endpoint)
	if parseErr != nil || parsed.Scheme != "unix" || parsed.Host != "" || !filepath.IsAbs(parsed.Path) || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return nil, problem("missing_provider", "Docker work requires a local Unix socket endpoint")
	}
	endpoint = "unix://" + parsed.Path
	// Bound response headers while leaving collected streams unbounded. The
	// explicit HTTP scheme is local Unix-socket transport, without TLS inference.
	c, err := client.New(client.WithHTTPClient(&http.Client{Transport: &http.Transport{ResponseHeaderTimeout: header}}), client.WithHost(endpoint), client.WithScheme("http"))
	if err != nil {
		return nil, problem("missing_provider", "cannot configure local Docker client")
	}
	stop, err := client.New(client.WithHTTPClient(&http.Client{Transport: &http.Transport{}}), client.WithHost(endpoint), client.WithScheme("http"))
	if err != nil {
		return nil, errors.Join(problem("missing_provider", "cannot configure local Docker stop client"), c.Close())
	}
	return &dockerEngine{Client: c, stopClient: stop, stopSlack: stopSlack}, nil
}

// Close releases both operation-specific transports.
func (d *dockerEngine) Close() error {
	return errors.Join(d.Client.Close(), d.stopClient.Close())
}

// ContainerStop lets the engine use its requested grace before the request ends.
func (d *dockerEngine) ContainerStop(ctx context.Context, id string, options client.ContainerStopOptions) (client.ContainerStopResult, error) {
	if options.Timeout != nil && *options.Timeout >= 0 {
		var cancel context.CancelFunc
		slack := d.stopSlack
		if slack <= 0 {
			slack = dockerStopSlack
		}
		ctx, cancel = context.WithTimeout(ctx, time.Duration(*options.Timeout)*time.Second+slack)
		defer cancel()
	} else if _, bounded := ctx.Deadline(); !bounded {
		return client.ContainerStopResult{}, errors.New("docker stop with default or indefinite grace requires a context deadline")
	}
	// The ordinary transport's header budget is shorter than valid stop grace.
	return d.stopClient.ContainerStop(ctx, id, options)
}

func resourceLabels(r ownedResource) map[string]string {
	return map[string]string{"io.backlot.owner": r.Token}
}
func owned(labels map[string]string, r ownedResource) error {
	if !validID(r.Token) || labels["io.backlot.owner"] != r.Token {
		return problem("cleanup_failed", "Docker ownership uncertain; resource preserved")
	}
	return nil
}
func resourceHandle(r ownedResource) string {
	if r.ID != "" {
		return r.ID
	}
	return r.Name
}
func createDockerResource(ctx context.Context, d *dockerEngine, r ownedResource) (string, error) {
	if d == nil {
		return "", problem("missing_provider", "Docker resource requires configured local engine")
	}
	// VolumeCreate may return an existing volume. Never label or adopt that object.
	switch r.Kind {
	case "volume":
		if _, err := d.VolumeInspect(ctx, r.Name, client.VolumeInspectOptions{}); !errdefs.IsNotFound(err) {
			if err == nil {
				err = problem("conflict", "generated volume name already exists; preserved")
			}
			return "", err
		}
		out, err := d.VolumeCreate(ctx, client.VolumeCreateOptions{Name: r.Name, Labels: resourceLabels(r)})
		if err != nil {
			return "", err
		}
		if err = owned(out.Volume.Labels, r); err != nil {
			return "", err
		}
		return out.Volume.Name, nil
	case "network":
		if _, err := d.NetworkInspect(ctx, r.Name, client.NetworkInspectOptions{}); !errdefs.IsNotFound(err) {
			if err == nil {
				err = problem("conflict", "recorded network name already exists; preserved")
			}
			return "", err
		}
		out, err := d.NetworkCreate(ctx, r.Name, client.NetworkCreateOptions{Driver: "bridge", Labels: resourceLabels(r)})
		if err != nil {
			return "", err
		}
		return out.ID, nil
	}
	return "", problem("unsupported_runtime", "unsupported Docker resource")
}
func verifyDockerResource(ctx context.Context, d *dockerEngine, r ownedResource) error {
	ctx, cancel := cleanupCallContext(ctx, 30*time.Second)
	defer cancel()
	if d == nil {
		return problem("missing_provider", "recorded Docker engine required for resource verification")
	}
	handle := resourceHandle(r)
	switch r.Kind {
	case "volume":
		out, err := d.VolumeInspect(ctx, handle, client.VolumeInspectOptions{})
		if err != nil {
			return err
		}
		return owned(out.Volume.Labels, r)
	case "network":
		out, err := d.NetworkInspect(ctx, handle, client.NetworkInspectOptions{})
		if err != nil {
			return err
		}
		if r.ID != "" && out.Network.ID != r.ID {
			return problem("cleanup_failed", "network immutable identity changed; preserved")
		}
		return owned(out.Network.Labels, r)
	case "container":
		out, err := d.ContainerInspect(ctx, handle, client.ContainerInspectOptions{})
		if err != nil {
			return err
		}
		if r.ID != "" && out.Container.ID != r.ID {
			return problem("cleanup_failed", "container immutable identity changed; preserved")
		}
		if out.Container.Config == nil {
			return problem("cleanup_failed", "container configuration missing; preserved")
		}
		return owned(out.Container.Config.Labels, r)
	}
	return problem("state_corrupt", "unknown Docker allocation kind")
}
func removeDockerResource(ctx context.Context, d *dockerEngine, r ownedResource) error {
	ctx, cancel := cleanupCallContext(ctx, 30*time.Second)
	defer cancel()
	if err := verifyDockerResource(ctx, d, r); err != nil {
		if errdefs.IsNotFound(err) {
			return nil
		}
		return err
	}
	switch r.Kind {
	case "volume":
		_, err := d.VolumeRemove(ctx, resourceHandle(r), client.VolumeRemoveOptions{})
		return err
	case "network":
		_, err := d.NetworkRemove(ctx, resourceHandle(r), client.NetworkRemoveOptions{})
		return err
	}
	return problem("state_corrupt", "unsupported resource removal")
}
func (d *dockerEngine) noConsumers(ctx context.Context, g resourceGeneration) error {
	call, cancel := cleanupCallContext(ctx, 30*time.Second)
	list, err := d.ContainerList(call, client.ContainerListOptions{All: true})
	cancel()
	if err != nil {
		return err
	}
	desktop, checkedDesktop := false, false
	for _, item := range list.Items {
		call, cancel := cleanupCallContext(ctx, 30*time.Second)
		inspect, err := d.ContainerInspect(call, item.ID, client.ContainerInspectOptions{})
		cancel()
		if errdefs.IsNotFound(err) {
			continue
		}
		if err != nil {
			return err
		}
		c := inspect.Container
		for _, r := range g.Resources {
			if r.Removed {
				continue
			}
			for _, m := range c.Mounts {
				if r.Kind == "volume" && m.Name == r.Name {
					return problem("cleanup_failed", "storage still has a Docker consumer; preserved")
				}
				if r.Kind == "directory" && m.Type == mount.TypeBind {
					if desktopBindSource(m.Source) && !checkedDesktop {
						checkedDesktop = true
						if runtime.GOOS == "darwin" {
							call, cancel := cleanupCallContext(ctx, 30*time.Second)
							info, err := d.Info(call, client.InfoOptions{})
							cancel()
							// Unavailable provenance leaves translation unverified. The raw
							// host identity can still positively identify a consumer.
							desktop = err == nil && info.Info.OperatingSystem == "Docker Desktop" && info.Info.OSType == "linux"
						}
					}
					// Ownership authorizes directory deletion. An uncertain foreign
					// identity is not a veto, nor proof that the bind is unrelated.
					// The classifier checks every viable candidate before returning.
					overlap, _ := engineBindSourceOverlap(r.Name, m.Source, desktop, filepath.EvalSymlinks)
					if !overlap {
						continue
					}
					return problem("cleanup_failed", "directory has a positively identified Docker bind consumer; preserved; remove the consumer before retrying reset/destroy")
				}
			}
			if r.Kind == "network" {
				// Never-started declarations can retain only the name, with no endpoint ID.
				if c.HostConfig != nil && (r.Name != "" && string(c.HostConfig.NetworkMode) == r.Name || r.ID != "" && string(c.HostConfig.NetworkMode) == r.ID) {
					return problem("cleanup_failed", "network still has a Docker consumer; preserved")
				}
				if c.NetworkSettings == nil {
					continue
				}
				for name, n := range c.NetworkSettings.Networks {
					if r.Name != "" && name == r.Name || r.ID != "" && (name == r.ID || n != nil && n.NetworkID == r.ID) {
						return problem("cleanup_failed", "network still has a Docker consumer; preserved")
					}
				}
			}
		}
	}
	return nil
}

func desktopBindSource(source string) bool {
	return source == "/host_mnt" || strings.HasPrefix(source, "/host_mnt/")
}

// engineBindSourceOverlap classifies inspected foreign metadata only. A false
// result with an error means unknown, not proven unrelated. Cleanup deliberately
// permits that uncertainty once resource ownership is authenticated; ordinary
// project mount/private-state validation must retain its stricter semantics.
// resolve is a filesystem seam for testing both Desktop identities without
// creating a global /host_mnt tree. Candidate failures never mask a known overlap.
func engineBindSourceOverlap(directory, source string, desktop bool, resolve func(string) (string, error)) (bool, error) {
	candidates := []string{source}
	if desktop && desktopBindSource(source) && filepath.Clean(source) == source {
		counterpart := strings.TrimPrefix(source, "/host_mnt")
		if counterpart == "" {
			counterpart = "/"
		}
		candidates = append(candidates, counterpart)
	}
	var uncertainty error
	if desktopBindSource(source) && !desktop {
		uncertainty = errors.New("foreign Docker bind namespace is unverified; ownership-authorized cleanup permits unknown consumers")
	}
	for _, candidate := range candidates {
		if !filepath.IsAbs(candidate) {
			uncertainty = errors.New("foreign Docker bind identity is unresolved; ownership-authorized cleanup permits unknown consumers")
			continue
		}
		identity, err := resolve(candidate)
		if err != nil {
			uncertainty = errors.New("foreign Docker bind identity is unresolved; ownership-authorized cleanup permits unknown consumers")
			continue
		}
		overlap, err := bindSourcesOverlap(directory, identity)
		if overlap {
			return true, nil
		}
		if err != nil {
			uncertainty = err
		}
	}
	return false, uncertainty
}

// bindSourcesOverlap resolves aliases before comparing path components in both
// directions. An unresolvable source cannot prove that a mount or deletion is safe.
func bindSourcesOverlap(a, b string) (bool, error) {
	a, err := canonicalBindSource(a)
	if err != nil {
		return false, err
	}
	b, err = canonicalBindSource(b)
	if err != nil {
		return false, err
	}
	within := func(parent, child string) bool {
		rel, err := filepath.Rel(parent, child)
		return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
	}
	if within(a, b) || within(b, a) {
		return true, nil
	}
	// EvalSymlinks preserves spelling on case-insensitive filesystems. Compare
	// actual ancestor identities so a case alias cannot hide the same directory.
	for _, pair := range [][2]string{{a, b}, {b, a}} {
		parent, err := os.Stat(pair[0])
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return false, fmt.Errorf("inspect bind boundary: %w", err)
		}
		for candidate := pair[1]; ; candidate = filepath.Dir(candidate) {
			child, err := os.Stat(candidate)
			if err == nil && os.SameFile(parent, child) {
				return true, nil
			}
			if err != nil && !os.IsNotExist(err) {
				return false, fmt.Errorf("inspect bind ancestor: %w", err)
			}
			if filepath.Dir(candidate) == candidate {
				break
			}
		}
	}
	return false, nil
}

// canonicalBindSource resolves existing ancestors, retaining a missing suffix.
// Docker can retain an unrelated bind declaration after its host path disappears;
// absence alone must not make that declaration alias a different private path.
func canonicalBindSource(source string) (string, error) {
	if !filepath.IsAbs(source) {
		return "", problem("cleanup_failed", "Docker bind source is not absolute; storage preserved")
	}
	// Resolve before cleaning: a symlink followed by ".." has filesystem
	// semantics that differ from lexical path cleaning.
	if resolved, err := filepath.EvalSymlinks(source); err == nil {
		return resolved, nil
	}
	original := filepath.Clean(source)
	if original != source {
		return "", problem("cleanup_failed", "cannot resolve noncanonical Docker bind source; storage preserved")
	}
	for candidate := original; ; candidate = filepath.Dir(candidate) {
		_, err := os.Lstat(candidate)
		if err == nil {
			resolved, err := filepath.EvalSymlinks(candidate)
			if err != nil {
				return "", problem("cleanup_failed", "cannot resolve Docker bind source; storage preserved")
			}
			suffix, err := filepath.Rel(candidate, original)
			if err != nil {
				return "", err
			}
			return filepath.Join(resolved, suffix), nil
		}
		if !os.IsNotExist(err) || filepath.Dir(candidate) == candidate {
			return "", problem("cleanup_failed", "cannot inspect Docker bind source; storage preserved")
		}
	}
}

// workload allows the coordinator to supervise native and container work using
// the same finite-job, service-health and cancellation decisions.
type workload interface {
	Result() *native.Exit
	Alive() bool
	Stop(time.Duration) error
	PGID() int
}
type dockerWork struct {
	engine    *dockerEngine
	resource  ownedResource
	mu        sync.Mutex
	exit      *native.Exit
	logDone   chan struct{}
	logReader io.ReadCloser
	logErr    error
}

// PGID returns zero because Docker owns the isolated process namespace.
func (w *dockerWork) PGID() int { return 0 }

// Result observes termination or an infrastructure failure without retrying work.
func (w *dockerWork) Result() *native.Exit {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.exit != nil && w.exit.Known {
		result := *w.exit
		if w.logErr != nil {
			result.CollectionFailure = "container output collection failed"
		}
		return &result
	}
	if w.logErr != nil && w.exit == nil {
		return &native.Exit{Error: fmt.Sprintf("container output collection failed: %v", w.logErr), CollectionFailure: "container output collection failed"}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	out, err := w.engine.ContainerInspect(ctx, resourceHandle(w.resource), client.ContainerInspectOptions{})
	if err != nil {
		return &native.Exit{Error: fmt.Sprintf("Docker inspection failed: %v", err)}
	}
	if out.Container.State != nil && !out.Container.State.Running {
		w.exit = &native.Exit{Known: true, Code: out.Container.State.ExitCode, Error: out.Container.State.Error}
	}
	return w.exit
}

// Alive reports whether the container is still running.
func (w *dockerWork) Alive() bool { return w.Result() == nil }

// Stop verifies ownership, joins output and confirms the consumer stopped.
func (w *dockerWork) Stop(grace time.Duration) error {
	ctx, cancel := context.WithTimeout(context.Background(), grace+10*time.Second)
	defer cancel()
	defer w.joinLogs()
	if err := verifyDockerResource(ctx, w.engine, w.resource); err != nil {
		if errdefs.IsNotFound(err) {
			return nil
		}
		return err
	}
	seconds := int((grace + time.Second - 1) / time.Second)
	if _, err := w.engine.ContainerStop(ctx, resourceHandle(w.resource), client.ContainerStopOptions{Timeout: &seconds}); err != nil {
		return err
	}
	out, err := w.engine.ContainerInspect(ctx, resourceHandle(w.resource), client.ContainerInspectOptions{})
	if err != nil {
		return err
	}
	if out.Container.State == nil || out.Container.State.Running {
		return problem("cleanup_failed", "Docker consumer did not stop; data retained")
	}
	w.joinLogs()
	w.mu.Lock()
	defer w.mu.Unlock()
	w.exit = &native.Exit{Known: true, Code: out.Container.State.ExitCode, Error: out.Container.State.Error}
	if w.logErr != nil {
		w.exit.CollectionFailure = "container output collection failed"
	}
	return nil
}

func (w *dockerWork) joinLogs() {
	select {
	case <-w.logDone:
	case <-time.After(3 * time.Second):
		_ = w.logReader.Close()
		<-w.logDone
	}
}

type dockerLogWriter struct {
	file                           *os.File
	mu                             *sync.Mutex
	id, component, attempt, stream string
}

func (w dockerLogWriter) Write(data []byte) (int, error) {
	size := len(data)
	for len(data) > 0 {
		// JSON escaping expands a UTF-8 control byte to six bytes. Keep
		// serialized records below the retained reader's 64 KiB bound.
		n := min(len(data), 8<<10)
		chunk := data[:n]
		data = data[n:]
		record := v1.LogRecord{InstanceID: w.id, Component: w.component, Attempt: w.attempt, Time: time.Now().UTC().Format(time.RFC3339Nano), Stream: w.stream, Message: string(chunk)}
		if !utf8.Valid(chunk) {
			record.Message = ""
			record.Data = base64.StdEncoding.EncodeToString(chunk)
		}
		w.mu.Lock()
		err := json.NewEncoder(w.file).Encode(record)
		w.mu.Unlock()
		if err != nil {
			return 0, err
		}
	}
	return size, nil
}
func (s *store) captureContainer(ctx context.Context, id string, d *dockerEngine, r ownedResource, follow bool) (io.ReadCloser, chan struct{}, *dockerWork, error) {
	directory := filepath.Join(s.directory, "logs")
	if err := localipc.Directory(directory, true); err != nil {
		return nil, nil, nil, err
	}
	path := filepath.Join(directory, id+"-"+r.Attempt+"-output.ndjson")
	if _, err := os.Lstat(path); err == nil {
		if err = localipc.File(path, false); err != nil {
			return nil, nil, nil, err
		}
	} else if !os.IsNotExist(err) {
		return nil, nil, nil, err
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		return nil, nil, nil, err
	}
	reader, err := d.ContainerLogs(ctx, resourceHandle(r), client.ContainerLogsOptions{ShowStdout: true, ShowStderr: true, Follow: follow})
	if err != nil {
		_ = file.Close()
		return nil, nil, nil, err
	}
	w := &dockerWork{engine: d, resource: r, logDone: make(chan struct{}), logReader: reader}
	var mu sync.Mutex
	stdout := dockerLogWriter{file: file, mu: &mu, id: id, component: r.Component, attempt: r.Attempt, stream: "stdout"}
	stderr := stdout
	stderr.stream = "stderr"
	go func() {
		_, copyErr := stdcopy.StdCopy(stdout, stderr, reader)
		closeErr := errors.Join(reader.Close(), file.Close())
		w.mu.Lock()
		w.logErr = errors.Join(copyErr, closeErr)
		w.mu.Unlock()
		close(w.logDone)
	}()
	return reader, w.logDone, w, nil
}
func (s *service) launchContainer(ctx context.Context, id string, c v1.PlannedComponent, snap plan.Snapshot, result *v1.ExecutionResult, entry *execution) (*dockerWork, error) {
	if err := entry.source.verify(); err != nil {
		return nil, err
	}
	image, err := resolvedValue(*c.Image, c.Name+"/image", id, snap, result, entry, c.Runtime)
	if err != nil {
		return nil, err
	}
	env, err := resolvedEnvironment(c.Name, c.Environment, id, snap, result, entry, c.Runtime)
	if err != nil {
		return nil, err
	}
	r := ownedResource{Kind: "container", Token: newID(), Component: c.Name, Attempt: result.Attempt}
	r.Name = "backlot-" + r.Token
	args, err := resolvedArguments(c.Args, id, snap, result, entry, c.Runtime)
	if err != nil {
		return nil, err
	}
	config := &container.Config{Image: image, Cmd: args, Env: env, Labels: resourceLabels(r), ExposedPorts: network.PortSet{}}
	host := &container.HostConfig{RestartPolicy: container.RestartPolicy{Name: container.RestartPolicyDisabled}, PortBindings: network.PortMap{}}
	host.ExtraHosts, err = containerOriginHosts(c, snap, result.Origin)
	if err != nil {
		return nil, err
	}
	for _, port := range c.Ports {
		p, err := network.ParsePort(strconv.Itoa(port.ContainerPort) + "/tcp")
		if err != nil {
			return nil, err
		}
		config.ExposedPorts[p] = struct{}{}
		host.PortBindings[p] = []network.PortBinding{{HostIP: publishAddress(snap.Docker), HostPort: strconv.Itoa(result.Ports[port.Resource])}}
	}
	for _, m := range c.Mounts {
		x := mount.Mount{Target: m.Target, ReadOnly: m.ReadOnly, Type: mount.TypeBind}
		if m.OriginCACert != "" {
			x.Source, err = s.store.consumerCACertPath(snap)
			if err != nil {
				return nil, err
			}
			if !m.ReadOnly || x.Source == "" || x.Source != entry.caCertPath {
				return nil, problem("gateway_ca", "public root mount has no validated matching CA")
			}
		} else if m.Resource != "" {
			allocation := entry.resources.Resources[m.Resource]
			x.Source = allocation.Name
			if allocation.Kind == "volume" {
				x.Type = mount.TypeVolume
			}
		} else {
			project := filepath.Dir(snap.Plan.ManifestPath)
			output := snap.Plan.Outputs[m.Output]
			x.Source, err = plan.OutputPath(project, output.Path)
			if err != nil {
				return nil, err
			}
			if err = s.store.validateOutputBindSource(x.Source); err != nil {
				return nil, err
			}
			root, openErr := os.OpenRoot(project)
			if openErr != nil {
				return nil, openErr
			}
			mkdirErr := root.MkdirAll(output.Path, 0755)
			closeErr := root.Close()
			if err = errors.Join(mkdirErr, closeErr); err != nil {
				return nil, err
			}
			checked, checkErr := plan.OutputPath(project, output.Path)
			if checkErr != nil {
				return nil, checkErr
			}
			if checked != x.Source {
				return nil, problem("invalid_output", "checkout output changed during container mount preparation")
			}

		}
		if m.OriginCACert == "" && x.Type == mount.TypeBind {
			if m.Output != "" {
				err = s.store.validateOutputBindSource(x.Source)
			} else {
				err = s.store.validateGatewayBindSource(x.Source)
			}
			if err != nil {
				return nil, err
			}
		}
		host.Mounts = append(host.Mounts, x)
	}
	networking := &network.NetworkingConfig{EndpointsConfig: map[string]*network.EndpointSettings{}}
	for name, allocation := range entry.resources.Resources {
		if allocation.Kind == "network" && (name == "@network" || contains(c.Resources, name)) {
			networking.EndpointsConfig[allocation.Name] = &network.EndpointSettings{NetworkID: allocation.ID, Aliases: []string{c.Name}}
		}
	}
	for name, connection := range entry.shared {
		if contains(c.Resources, name) {
			networking.EndpointsConfig[connection.Network.Name] = &network.EndpointSettings{NetworkID: connection.Network.ID}
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	entry.resources.Containers = append(entry.resources.Containers, r)
	index := len(entry.resources.Containers) - 1
	if err = s.store.saveResources(id, *entry.resources); err != nil {
		return nil, err
	}
	out, err := entry.docker.ContainerCreate(ctx, client.ContainerCreateOptions{Name: r.Name, Config: config, HostConfig: host, NetworkingConfig: networking})
	if err != nil {
		// Only typed definitive rejections establish no effect; transport and server failures remain unknown.
		if errdefs.IsInvalidArgument(err) || errdefs.IsNotFound(err) {
			r.CreateOutcome = "rejected"
			entry.resources.Containers[index] = r
			if saveErr := s.store.saveResources(id, *entry.resources); saveErr != nil {
				return nil, errors.Join(err, saveErr)
			}
		}
		action := "create container (use external Docker tooling to pull/build the declared image)"
		if len(host.ExtraHosts) > 0 {
			action = "create container (pre-pull/build the declared image; explicit origin mappings require Engine host-gateway support)"
		}
		return nil, providerFailure(action, err)
	}
	r.ID = out.ID
	entry.resources.Containers[index] = r
	if err = s.store.saveResources(id, *entry.resources); err != nil {
		return nil, err
	}
	if _, err = entry.docker.ContainerStart(ctx, r.ID, client.ContainerStartOptions{}); err != nil {
		conflict := false
		for _, port := range c.Ports {
			listener, bindErr := net.Listen("tcp", net.JoinHostPort(publishAddress(snap.Docker).String(), strconv.Itoa(result.Ports[port.Resource])))
			if bindErr != nil {
				conflict = true
			} else {
				_ = listener.Close()
			}
		}
		if conflict {
			cleanupCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			// Keep the full journal unchanged until this individual failed consumer is gone.
			if cleanupErr := verifyDockerResource(cleanupCtx, entry.docker, r); cleanupErr != nil {
				return nil, cleanupErr
			}
			zero := 0
			if _, cleanupErr := entry.docker.ContainerStop(cleanupCtx, r.ID, client.ContainerStopOptions{Timeout: &zero}); cleanupErr != nil {
				return nil, cleanupErr
			}
			inspect, cleanupErr := entry.docker.ContainerInspect(cleanupCtx, r.ID, client.ContainerInspectOptions{})
			if cleanupErr != nil {
				return nil, cleanupErr
			}
			if inspect.Container.State == nil || inspect.Container.State.Running {
				return nil, problem("cleanup_failed", "failed bind consumer remains live")
			}
			if _, cleanupErr = entry.docker.ContainerRemove(cleanupCtx, r.ID, client.ContainerRemoveOptions{RemoveVolumes: true}); cleanupErr != nil {
				return nil, cleanupErr
			}
			r.Removed = true
			entry.resources.Containers[index] = r
			if cleanupErr = s.store.saveResources(id, *entry.resources); cleanupErr != nil {
				return nil, cleanupErr
			}
			return nil, problem("port_conflict", "Docker bind conflict; retry only if no earlier consumer used the allocation")
		}
		return nil, providerFailure("start container", err)
	}
	// Output owner outlives startup/job deadlines, and is joined before removal.
	_, _, w, err := s.store.captureContainer(context.Background(), id, entry.docker, r, true)
	if w != nil {
		entry.containers = append(entry.containers, w)
	}
	return w, err
}
func contains(values []string, value string) bool {
	for _, v := range values {
		if v == value {
			return true
		}
	}
	return false
}
func removeContainer(ctx context.Context, d *dockerEngine, r ownedResource) error {
	ctx, cancel := cleanupCallContext(ctx, 30*time.Second)
	defer cancel()
	// Pin pending names before effects; later name reuse never authorizes a target.
	if r.ID == "" {
		var err error
		r.ID, err = recoverResourceEffect(ctx, d, r)
		if errdefs.IsNotFound(err) {
			return nil
		}
		if err != nil {
			return err
		}
	}
	if err := verifyDockerResource(ctx, d, r); err != nil {
		if errdefs.IsNotFound(err) {
			return nil
		}
		return err
	}
	zero := 0
	if _, err := d.ContainerStop(ctx, r.ID, client.ContainerStopOptions{Timeout: &zero}); err != nil {
		return err
	}
	out, err := d.ContainerInspect(ctx, r.ID, client.ContainerInspectOptions{})
	if err != nil {
		return err
	}
	if out.Container.ID != r.ID || out.Container.State == nil || out.Container.State.Running {
		return problem("cleanup_failed", "owned container remains live or changed; resources preserved")
	}
	if _, err := d.ContainerRemove(ctx, r.ID, client.ContainerRemoveOptions{RemoveVolumes: true}); err != nil && !errdefs.IsNotFound(err) {
		return err
	}
	if _, err := d.ContainerInspect(ctx, r.ID, client.ContainerInspectOptions{}); !errdefs.IsNotFound(err) {
		if err != nil {
			return err
		}
		return problem("cleanup_failed", "owned container absence unverified; obligation retained")
	}
	return nil
}
func (s *store) containerRemoved(id string, g *resourceGeneration, i int) error {
	g.Containers[i].Removed = true
	return s.saveResources(id, *g)
}
func (s *store) cleanupContainers(ctx context.Context, id string, g *resourceGeneration, d *dockerEngine) error {
	var failures error
	for i, r := range g.Containers {
		if r.Removed {
			continue
		}
		if err := cleanupBefore(ctx); err != nil {
			return errors.Join(failures, err)
		}
		r, err := s.pinContainer(ctx, id, g, i, d, false)
		if err == nil && r.ID != "" {
			err = removeContainer(ctx, d, r)
		}
		if err != nil {
			cleanupResourceOutcome(ctx, r.Component, "container", "unresolved")
			failures = errors.Join(failures, err)
			continue
		}
		if err := s.containerRemoved(id, g, i); err != nil {
			cleanupResourceOutcome(ctx, r.Component, "container", "unresolved")
			failures = errors.Join(failures, err)
		} else {
			cleanupRemoved(ctx, r.Component, "container")
		}
	}
	return failures
}
func resolvedEnvironment(name string, environment map[string]v1.PlannedValue, id string, snap plan.Snapshot, result *v1.ExecutionResult, entry *execution, runtime v1.Runtime) ([]string, error) {
	var env []string
	for key, value := range environment {
		text, err := resolvedValue(value, name+"/environment/"+key, id, snap, result, entry, runtime)
		if err != nil {
			return nil, err
		}
		env = append(env, key+"="+text)
	}
	sort.Strings(env)
	return env, nil
}
func resolvedValue(value v1.PlannedValue, key, id string, snap plan.Snapshot, result *v1.ExecutionResult, entry *execution, runtime v1.Runtime) (string, error) {
	if entry != nil && entry.referencePlan != nil {
		id = entry.referenceID
		snap.Plan = *entry.referencePlan
	}
	if value.Redacted {
		value = snap.Secrets[key]
	}
	if value.Composition != nil {
		return resolveComposition(*value.Composition, runtime, func(v v1.Value) (string, error) {
			return resolvedValue(plannedValue(v), key, id, snap, result, entry, runtime)
		})
	}
	r := value.Symbolic
	if r != nil && r.Kind == "build_image" {
		return resolvedBuildImage(r, key, id, snap, result, entry)
	}
	if r != nil && r.Kind == "resource" && snap.Plan.Resources[r.Name].Kind == "allocation" {
		connection, ok := entry.shared[r.Name]
		if !ok {
			return "", problem("allocation_unavailable", "shared allocation is not ready")
		}
		switch r.Field {
		case "host":
			if runtime == v1.Container {
				return connection.Alias, nil
			}
			return "127.0.0.1", nil
		case "port":
			if runtime == v1.Container {
				return strconv.Itoa(connection.InternalPort), nil
			}
			return strconv.Itoa(connection.Port), nil
		case "database":
			return connection.Request.Database, nil
		case "username":
			return connection.Request.Username, nil
		case "password":
			return connection.Request.Password, nil
		}
		return "", problem("invalid_contract", "unknown allocation field")
	}
	if r != nil && r.Kind == "resource" && r.Field == "ca_cert_path" {
		if entry == nil || entry.caCertPath == "" || snap.Plan.Publish == nil || snap.Plan.Publish.Resource != r.Name || snap.Plan.Resources[r.Name].Kind != "origin" {
			return "", problem("invalid_contract", "ca_cert_path requires a managed published origin and explicit environment assignment")
		}
		if runtime == v1.Container {
			name, suffix, ok := strings.Cut(key, "/environment/")
			if ok && suffix != "" {
				for _, component := range snap.Plan.Components {
					if component.Name == name && component.Runtime == v1.Container {
						for _, mount := range component.Mounts {
							if mount.OriginCACert == r.Name && mount.ReadOnly {
								return mount.Target, nil
							}
						}
					}
				}
			}
			return "", problem("invalid_contract", "container ca_cert_path requires its explicit read-only origin_ca_cert mount and environment assignment")
		}
		return entry.caCertPath, nil
	}
	if r != nil && r.Kind == "resource" && (r.Field == "url" || r.Field == "hostname") {
		if snap.Plan.Publish == nil || r.Name != snap.Plan.Publish.Resource || result.Origin == "" {
			return "", problem("invalid_publication", "origin reference requires the scene publication")
		}
		if r.Field == "hostname" {
			u, err := url.Parse(result.Origin)
			if err != nil {
				return "", problem("invalid_publication", "invalid canonical origin")
			}
			return u.Hostname(), nil
		}
		return result.Origin, nil
	}
	if r != nil && r.Kind == "resource" && r.Field != "port" {
		resource, ok := entry.resources.Resources[r.Name]
		if !ok {
			return "", problem("state_corrupt", "resource allocation missing")
		}
		if r.Field == "value" {
			return resource.Value, nil
		}
		return resource.Name, nil
	}
	if r != nil && r.Kind == "service" && runtime == v1.Container {
		for _, c := range snap.Plan.Components {
			if c.Name == r.Name {
				if c.Runtime != v1.Container {
					if snap.Docker == nil || snap.Docker.HostAddress == "" {
						return "", problem("missing_host_address", "container-to-native references require config.docker.host_address and a native listener bound to a reachable interface")
					}
					if r.Field == "host" {
						return snap.Docker.HostAddress, nil
					}
					return strconv.Itoa(result.Ports[c.Ports[r.Port].Resource]), nil
				}
				if r.Field == "host" {
					return r.Name, nil
				}
				return strconv.Itoa(c.Ports[r.Port].ContainerPort), nil
			}
		}
	}
	if r != nil && r.Kind == "service" && r.Field == "host" && runtime == v1.Native {
		for _, component := range snap.Plan.Components {
			if component.Name == r.Name && component.Runtime == v1.Container {
				return mappedAddress(snap.Docker).String(), nil
			}
		}
	}
	return runtimeValue(value, id, snap.Plan, result.Ports)
}

// authz: only the final numeric destination and authenticated binding establish ownership.
func containerProbeOwned(ctx context.Context, d *dockerEngine, w *dockerWork, c v1.PlannedComponent, ports map[string]int, address netip.Addr, destination string) error {
	host, portText, err := net.SplitHostPort(destination)
	if err != nil {
		return problem("readiness_unowned", "invalid container probe destination")
	}
	expected := address
	if expected.IsUnspecified() {
		expected = mappedAddress(&v1.DockerConfig{PublishAddress: address.String()})
	}
	ip, err := netip.ParseAddr(host)
	if err != nil || ip != expected {
		return problem("readiness_unowned", "container probe destination must match owned host binding")
	}
	resource := ""
	for _, p := range c.Ports {
		if portText == strconv.Itoa(ports[p.Resource]) {
			resource = p.Resource
		}
	}

	var port v1.ServicePort
	for _, p := range c.Ports {
		if p.Resource == resource {
			port = p
		}
	}
	if resource == "" || port.ContainerPort == 0 {
		return problem("readiness_unowned", "container network probes require a destination bound by that component; use a native command probe for other checks")
	}
	if err := verifyDockerResource(ctx, d, w.resource); err != nil {
		return err
	}
	inspect, err := d.ContainerInspect(ctx, w.resource.ID, client.ContainerInspectOptions{})
	if err != nil {
		return err
	}
	p, err := network.ParsePort(strconv.Itoa(port.ContainerPort) + "/tcp")
	if err != nil {
		return err
	}
	if inspect.Container.NetworkSettings != nil {
		for _, binding := range inspect.Container.NetworkSettings.Ports[p] {
			if binding.HostIP == address && binding.HostPort == strconv.Itoa(ports[resource]) {
				return nil
			}
		}
	}
	return problem("readiness_unowned", "Docker port binding does not match owned allocation")
}

func publishAddress(config *v1.DockerConfig) netip.Addr {
	if config != nil && config.PublishAddress != "" {
		return netip.MustParseAddr(config.PublishAddress)
	}
	return netip.MustParseAddr("127.0.0.1")
}

// A wildcard bind is dialed through loopback in its own address family.
func mappedAddress(config *v1.DockerConfig) netip.Addr {
	address := publishAddress(config)
	if address.IsUnspecified() {
		if address.Is6() {
			return netip.MustParseAddr("::1")
		}
		return netip.MustParseAddr("127.0.0.1")
	}
	return address
}

// Recovery stops only containers bearing the recorded capability; output gaps
// remain explicit. It never resumes jobs or silently recreates retained state.
// recoverContainers keeps historical collection gaps independent of verified cleanup.
func (s *store) recoverContainers(id string, g *resourceGeneration, checkpoints ...func() bool) (collection, cleanup error) {
	if g.ID == "" || len(g.Containers) == 0 {
		return nil, nil
	}
	d, err := newDocker(g.Endpoint)
	if err != nil {
		return nil, err
	}
	defer func() { _ = d.Close() }()
	for i, r := range g.Containers {
		if r.Removed {
			continue
		}
		if !stopCheckpoint(checkpoints) {
			if cleanup != nil {
				return collection, cleanup
			}
			return collection, context.Canceled
		}
		// Each capability gets its own budget; one survivor cannot hide other releases.
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		r, err = s.pinContainer(ctx, id, g, i, d, false)
		if err != nil || r.ID == "" {
			cancel()
			if err != nil {
				cleanup = errors.Join(cleanup, err)
			} else {
				cleanup = errors.Join(cleanup, s.containerRemoved(id, g, i))
			}
			continue
		}
		collected, removed := s.recoverContainer(ctx, id, d, r)
		cancel()
		if collection == nil {
			collection = collected
		}
		if removed != nil {
			cleanup = errors.Join(cleanup, removed)
			continue
		}
		cleanup = errors.Join(cleanup, s.containerRemoved(id, g, i))
	}
	return collection, cleanup
}

func (s *store) recoverContainer(ctx context.Context, id string, d *dockerEngine, r ownedResource) (collection, cleanup error) {
	if err := verifyDockerResource(ctx, d, r); err != nil {
		if errdefs.IsNotFound(err) {
			return nil, nil
		}
		return nil, err
	}
	zero := 0
	if _, err := d.ContainerStop(ctx, resourceHandle(r), client.ContainerStopOptions{Timeout: &zero}); err != nil {
		return nil, err
	}
	_, done, w, err := s.captureContainer(ctx, id, d, r, false)
	if err == nil {
		<-done
		err = w.logErr
	}
	if err != nil {
		collection = problem("collection_failed", "recovery container logs could not be retained")
	}
	// Lost output does not authorize deletion; removeContainer independently
	// authenticates the exact effect and verifies its final absence.
	return collection, removeContainer(ctx, d, r)
}

// providerFailure retains its cause for classification without publishing engine
// diagnostics that can contain a sensitive image/configuration value.
type providerError struct {
	operation string
	cause     error
}

// Error returns a safe diagnostic without engine-supplied sensitive details.
func (e *providerError) Error() string {
	return "Docker " + e.operation + " failed (" + string(classifyProviderFailure(e.cause)) + "); check the configured local engine"
}

// Unwrap retains the provider cause for internal error classification.
func (e *providerError) Unwrap() error { return e.cause }
func providerFailure(operation string, cause error) error {
	return &providerError{operation: operation, cause: cause}
}

// providerFailureClass is an allowlisted diagnostic, never provider-supplied text.
type providerFailureClass string

func classifyProviderFailure(err error) providerFailureClass {
	var timeout net.Error
	switch {
	case errors.Is(err, context.Canceled), errdefs.IsCanceled(err):
		return "cancelled"
	case errors.Is(err, context.DeadlineExceeded), errdefs.IsDeadlineExceeded(err):
		return "deadline_exceeded"
	case errors.As(err, &timeout) && timeout.Timeout():
		return "timeout"
	case errdefs.IsNotFound(err):
		return "not_found"
	case errdefs.IsConflict(err):
		return "conflict"
	case errdefs.IsInvalidArgument(err):
		return "invalid_argument"
	case errdefs.IsUnauthorized(err):
		return "unauthorized"
	case errdefs.IsPermissionDenied(err):
		return "permission_denied"
	case errdefs.IsUnavailable(err):
		return "unavailable"
	case errdefs.IsInternal(err):
		return "internal"
	case client.IsErrConnectionFailed(err):
		// The SDK can discard transport detail; do not infer a timeout.
		return "connection_failed"
	default:
		return "unknown"
	}
}
