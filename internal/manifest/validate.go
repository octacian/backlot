package manifest

import (
	"net"
	"net/netip"
	"net/url"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	v1 "github.com/octacian/backlot/api/v1"
	"github.com/octacian/backlot/internal/compose"
)

var identifier = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,62}$`)
var envKey = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
var routePath = regexp.MustCompile(v1.LiteralRoutePathPattern)

func invalid(field, message string) error {
	return &v1.PlanError{Code: "invalid_contract", Field: field, Message: message}
}

func names[T any](values map[string]T, field string) error {
	for name := range values {
		if !identifier.MatchString(name) {
			return invalid(field, "names must start with a lowercase letter and contain at most 63 lowercase letters, digits, underscores or hyphens")
		}
	}
	return nil
}

func unique(values []string, field string) error {
	seen := map[string]bool{}
	for _, value := range values {
		if value == "" || seen[value] {
			return invalid(field, "empty or duplicate selection")
		}
		seen[value] = true
	}
	return nil
}

// Validate checks every reusable declaration and each scene's closed graph.
func Validate(m v1.Manifest) error {
	if m.Version != v1.ManifestVersion {
		return invalid("version", "unsupported version; use backlot/v1")
	}
	if !identifier.MatchString(m.Project) {
		return invalid("project", "provide a stable lowercase project identifier")
	}
	if len(m.Components) == 0 || len(m.Scenes) == 0 {
		return invalid("manifest", "declare components and scenes")
	}
	checks := []error{names(m.BuildImages, "build_images"), names(m.SharedServices, "shared_services"), names(m.Tools, "tools"), names(m.Inputs, "inputs"), names(m.Environments, "environments"), names(m.Resources, "resources"), names(m.Outputs, "outputs"), names(m.Components, "components"), names(m.Scenes, "scenes")}
	for _, err := range checks {
		if err != nil {
			return err
		}
	}
	for name, input := range m.Inputs {
		if strings.ContainsRune(input.Description, 0) || (input.Generate != "" && (input.Generate != "random-hex-32" || !input.Secret)) {
			return invalid("inputs."+name, "generation requires a secret input and random-hex-32; descriptions must not contain NUL")
		}
	}
	for name, tool := range m.Tools {
		if tool == "" || strings.ContainsRune(tool, 0) {
			return invalid("tools."+name, "provide an executable name or path")
		}
	}
	for name, r := range m.Resources {
		if !slices.Contains([]string{"port", "volume", "directory", "secret", "network", "origin", "allocation"}, r.Kind) {
			return invalid("resources."+name, "unsupported resource kind")
		}
	}
	for name, shared := range m.SharedServices {
		validManager := (shared.Manager == "mariadb" && shared.Port == 3306) || (shared.Manager == "postgresql" && shared.Port == 5432)
		if !validManager || shared.Image == "" || strings.ContainsRune(shared.Image, 0) || shared.Storage != "volume" || shared.Admin != "generated" {
			return invalid("shared_services."+name, "requires mariadb/3306 or postgresql/5432, an explicit image, volume storage and generated admin")
		}
		duration, err := time.ParseDuration(shared.ReadinessTimeout)
		if err != nil || duration <= 0 || duration > 24*time.Hour {
			return invalid("shared_services."+name, "readiness_timeout must be positive and at most 24h")
		}
		for _, arg := range shared.Args {
			if strings.ContainsRune(arg, 0) {
				return invalid("shared_services."+name, "NUL is not permitted")
			}
		}
	}
	for name, resource := range m.Resources {
		_, exists := m.SharedServices[resource.SharedService]
		if resource.Kind == "allocation" && !exists || resource.Kind != "allocation" && resource.SharedService != "" {
			return invalid("resources."+name, "allocation requires a declared shared_service; other kinds cannot select one")
		}
	}
	outputPaths := map[string]v1.Output{}
	for name, o := range m.Outputs {
		if !safePath(o.Path) || !identifier.MatchString(o.ConcurrencyGroup) {
			return invalid("outputs."+name, "declare a safe relative path and concurrency_group")
		}
		for existing, other := range outputPaths {
			if o.Path == existing || strings.HasPrefix(o.Path, existing+"/") || strings.HasPrefix(existing, o.Path+"/") {
				if other.ConcurrencyGroup != o.ConcurrencyGroup {
					return invalid("outputs."+name, "overlapping output paths must share a concurrency group")
				}
				if (o.EmptyBeforeExecution || other.EmptyBeforeExecution) && (o.Path != existing || o.EmptyBeforeExecution != other.EmptyBeforeExecution) {
					return invalid("outputs."+name, "disposable output overlaps require the same directory, group and empty_before_execution setting")
				}
			}
		}
		outputPaths[o.Path] = o
	}
	for name, e := range m.Environments {
		if err := environment(m, e, "environments."+name); err != nil {
			return err
		}
	}
	for name, c := range m.Components {
		if err := names(c.Artifacts, "components."+name+".artifacts"); err != nil {
			return err
		}
		if err := names(c.Fixtures, "components."+name+".fixtures"); err != nil {
			return err
		}
		for _, artifact := range c.Artifacts {
			valid := safePath(artifact.Path)
			if c.Runtime == v1.Container {
				valid = strings.HasPrefix(artifact.Path, "/") && safePath(strings.TrimPrefix(artifact.Path, "/"))
			}
			if !valid {
				return invalid("components."+name+".artifacts", "declare a safe checkout-relative native path or absolute container path")
			}
		}
		for key, fixture := range c.Fixtures {
			if caCertPath(fixture.Value) {
				return invalid("components."+name+".fixtures."+key, "ca_cert_path is only supported in explicit environment assignments")
			}
			if err := value(m, fixture.Value, "components."+name+".fixtures."+key); err != nil {
				return err
			}
		}
		if err := component(m, name, c); err != nil {
			return err
		}
	}
	if err := validateBuildImages(m); err != nil {
		return err
	}
	all := v1.Scene{}
	for name := range m.Components {
		all.Components = append(all.Components, name)
	}
	slices.Sort(all.Components)
	if _, err := Order(m, all); err != nil {
		return err
	}
	for name, s := range m.Scenes {
		if err := scene(m, name, s); err != nil {
			return err
		}
	}
	return nil
}

func safePath(p string) bool {
	return p != "" && p != "." && path.Clean(p) == p && !strings.HasPrefix(p, "/") && p != ".." && !strings.HasPrefix(p, "../") && !strings.ContainsAny(p, "\\:\x00")
}

func command(m v1.Manifest, c *v1.Command, field string) error {
	if c == nil || c.Tool == "" {
		return invalid(field, "declare a tool and argument array")
	}
	if _, ok := m.Tools[c.Tool]; !ok {
		return invalid(field+".tool", "unknown tool; declare it in tools")
	}
	if c.WorkingDirectory != "" && c.WorkingDirectory != "." && !safePath(c.WorkingDirectory) {
		return invalid(field+".working_directory", "use a safe manifest-relative directory without traversal, or dot for the manifest directory")
	}
	for _, arg := range c.Args {
		if err := argument(m, arg, field+".args"); err != nil {
			return err
		}
	}
	return nil
}

func environment(m v1.Manifest, e v1.Environment, field string) error {
	for _, list := range [][]string{e.PassThrough, e.Seeds, e.Required} {
		if err := unique(list, field); err != nil {
			return err
		}
	}
	for _, key := range append(slices.Clone(e.PassThrough), e.Required...) {
		if !envKey.MatchString(key) {
			return invalid(field, "invalid environment variable name")
		}
	}
	for _, seed := range e.Seeds {
		if !safePath(seed) {
			return invalid(field+".seeds", "seed paths must be safe checkout-relative paths")
		}
	}
	for key, v := range e.Assign {
		if !envKey.MatchString(key) {
			return invalid(field+".assign", "invalid environment variable name")
		}
		if err := value(m, v, field+".assign."+diagnosticKey(key)); err != nil {
			return err
		}
	}
	return nil
}

func value(m v1.Manifest, v v1.Value, field string) error {
	count := 0
	for _, present := range []bool{v.Literal != nil, v.Ref != nil, v.Format != nil, v.HostPort != nil, v.URLPath != nil, v.FilePath != nil} {
		if present {
			count++
		}
	}
	if count != 1 {
		return invalid(field, "provide exactly one literal, ref, format, host_port, url_path or file_path")
	}
	if v.Ref == nil && v.Literal == nil {
		if v.Format != nil && v.Format.Values == nil {
			return invalid(field, "format requires template and values array")
		}
		if v.URLPath != nil && v.URLPath.Parts == nil || v.FilePath != nil && v.FilePath.Parts == nil {
			return invalid(field, "path requires base and parts array")
		}
		for _, operand := range v.Operands() {
			if err := value(m, operand, field); err != nil {
				return err
			}
		}
		if _, err := compose.Resolve(v, "", func(v v1.Value) (v1.Value, error) { return v, nil }); err != nil {
			return invalid(field, err.Error())
		}
		return nil
	}
	if v.Literal != nil {
		if strings.ContainsRune(*v.Literal, 0) {
			return invalid(field, "NUL is not permitted")
		}
		return nil
	}
	r := v.Ref
	switch r.Kind {
	case "build_image":
		if _, ok := m.BuildImages[r.Name]; !ok || (r.Field != "tag" && r.Field != "id") || r.Port != "" {
			return invalid(field, "build_image requires a declared name and tag or id field")
		}
	case "input":
		if _, ok := m.Inputs[r.Name]; !ok || r.Field != "" || r.Port != "" {
			return invalid(field, "input reference requires a declared name only")
		}
	case "instance":
		if r.Name != "" || r.Port != "" || !slices.Contains([]string{"id", "checkout", "project", "scene"}, r.Field) {
			return invalid(field, "invalid instance reference")
		}
	case "resource":
		resource, ok := m.Resources[r.Name]
		fields := map[string]string{"port": "port", "directory": "path", "volume": "name", "network": "name", "secret": "value", "origin": "url"}
		defaultField, simple := fields[resource.Kind]
		validField := resource.Kind == "allocation" && slices.Contains([]string{"host", "port", "database", "username", "password"}, r.Field) || simple && r.Field == defaultField || (resource.Kind == "origin" && (r.Field == "ca_cert_path" || r.Field == "hostname"))
		if !ok || !validField || r.Port != "" {
			return invalid(field, "reference must use the declared resource kind's field")
		}
	case "output":
		if _, ok := m.Outputs[r.Name]; !ok || r.Field != "path" || r.Port != "" {
			return invalid(field, "output reference requires a declared name and path field")
		}
	case "service":
		c, ok := m.Components[r.Name]
		if !ok || c.Kind != v1.Service || (r.Field != "host" && r.Field != "port") || (r.Field == "host" && r.Port != "") {
			return invalid(field, "invalid service reference")
		}
		if r.Field == "port" {
			if _, ok := c.Ports[r.Port]; !ok {
				return invalid(field, "unknown service port")
			}
		}
	default:
		return invalid(field, "unknown reference kind")
	}
	return nil
}

func probe(m v1.Manifest, p *v1.Probe, field string) error {
	if p == nil {
		return invalid(field, "services require an explicit readiness probe")
	}
	d, err := time.ParseDuration(p.Timeout)
	if err != nil || d < 0 || d > 24*time.Hour {
		return invalid(field+".timeout", "provide a nonnegative deadline at most 24h (0 is unlimited)")
	}
	switch p.Kind {
	case "command":
		if p.Target != nil {
			return invalid(field, "command probe cannot have target")
		}
		return command(m, p.Command, field+".command")
	case "tcp", "http":
		if p.Command != nil || p.Target == nil {
			return invalid(field, "network probe requires target only")
		}
		if err := p.Target.Walk(func(v v1.Value) error {
			if caCertPath(v) {
				return invalid(field, "ca_cert_path is only supported in explicit environment assignments")
			}
			if buildImageRef(v) != nil {
				return invalid(field, "build_image is not a readiness value")
			}
			return nil
		}); err != nil {
			return err
		}
		if err := value(m, *p.Target, field+".target"); err != nil {
			return err
		}
		if r := p.Target.Ref; r != nil {
			if p.Kind == "tcp" && ((r.Kind != "service" && r.Kind != "resource") || r.Field != "port") {
				return invalid(field, "TCP probe requires a symbolic port or literal host:port")
			}
			if p.Kind == "http" && (r.Kind != "resource" || r.Field != "url") {
				return invalid(field, "HTTP probe requires an origin reference or literal HTTP(S) URL")
			}
		} else if p.Target.Literal == nil {
			if resolved, err := compose.Resolve(*p.Target, v1.Native, func(v v1.Value) (v1.Value, error) { return v, nil }); err != nil {
				return invalid(field, err.Error())
			} else if resolved.Literal != nil {
				copy := *p
				copy.Target = &resolved
				return probe(m, &copy, field)
			}
			if caCertPath(*p.Target) {
				return invalid(field, "ca_cert_path is only supported in explicit environment assignments")
			}
			return nil
		} else if p.Kind == "tcp" {
			_, port, err := net.SplitHostPort(*p.Target.Literal)
			if err != nil || !validNetworkPort(port) {
				return invalid(field, "TCP probe target must be host:port with a numeric port in 1..65535")
			}
		} else {
			u, err := url.Parse(*p.Target.Literal)
			if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil || !validURLPort(u) {
				return invalid(field, "HTTP probe target must be an HTTP(S) URL without credentials and with any explicit port in 1..65535")
			}
		}
		return nil
	default:
		return invalid(field, "unsupported probe kind")
	}
}

func component(m v1.Manifest, name string, c v1.Component) error {
	f := "components." + name
	if c.Kind != v1.Service && c.Kind != v1.Job && c.Kind != v1.MCPStdio {
		return invalid(f+".kind", "use service, job or mcp-stdio")
	}
	switch c.Runtime {
	case v1.Native:
		if c.Image != nil || len(c.Args) > 0 || len(c.Mounts) > 0 || len(c.HostMappings) > 0 {
			return invalid(f, "native work uses command; image, args, mounts and host_mappings are container-only")
		}
		if err := command(m, c.Command, f+".command"); err != nil {
			return err
		}
	case v1.Container:
		if c.Command != nil || c.Image == nil {
			return invalid(f, "container work requires image and optional args; command is native-only")
		}
		if c.Image.Literal != nil && *c.Image.Literal == "" {
			return invalid(f+".image", "provide a nonempty image reference")
		}
		if c.Image.Ref == nil && c.Image.Literal == nil {
			return invalid(f+".image", "image requires a literal or supported reference")
		}
		if c.Image.Ref != nil && c.Image.Ref.Kind != "input" && (c.Image.Ref.Kind != "build_image" || c.Image.Ref.Field != "id") {
			return invalid(f+".image", "image references require an input or build_image id")
		}
		if err := value(m, *c.Image, f+".image"); err != nil {
			return err
		}
	default:
		return invalid(f+".runtime", "use native or container")
	}
	for _, arg := range c.Args {
		if err := argument(m, arg, f+".args"); err != nil {
			return err
		}
	}
	switch c.Kind {
	case v1.Job:
		if c.Policy != v1.FreshOnly && c.Policy != v1.EachStart {
			return invalid(f+".policy", "jobs require fresh-only or each-start")
		}
		if c.Readiness != nil || len(c.Ports) > 0 {
			return invalid(f, "jobs cannot declare readiness or ports")
		}
		if c.Policy == v1.FreshOnly && len(c.Initializes) == 0 {
			return invalid(f+".initializes", "fresh-only jobs must name resource generations they initialize")
		}
		if c.Policy == v1.EachStart && len(c.Initializes) > 0 {
			return invalid(f+".initializes", "each-start jobs cannot record fresh initialization")
		}
	case v1.MCPStdio:
		if c.Runtime != v1.Native || c.Policy != "" || len(c.Initializes)+len(c.Ports)+len(c.MCP)+len(c.Outputs)+len(c.Artifacts)+len(c.Fixtures) > 0 || c.Readiness != nil {
			return invalid(f, "mcp-stdio requires a native command without policy, initialization, ports, endpoints, outputs, artifacts, fixtures or readiness")
		}
	default:
		if c.Policy != "" || len(c.Initializes) > 0 {
			return invalid(f, "job policy and initializes are job-only")
		}
		if err := probe(m, c.Readiness, f+".readiness"); err != nil {
			return err
		}
		readinessValues := []v1.Value{}
		if c.Readiness.Target != nil {
			readinessValues = append(readinessValues, *c.Readiness.Target)
		}
		if c.Readiness.Command != nil {
			for _, arg := range c.Readiness.Command.Args {
				readinessValues = append(readinessValues, arg.Value)
			}
		}
		for _, readinessValue := range readinessValues {
			if err := readinessValue.Walk(func(v v1.Value) error {
				if v.Ref != nil && v.Ref.Kind == "resource" && m.Resources[v.Ref.Name].Kind == "origin" {
					return invalid(f+".readiness", "published origin readiness belongs in the aggregate publish probe to avoid a startup cycle")
				}
				return nil
			}); err != nil {
				return err
			}
		}
	}
	for _, list := range [][]string{c.Resources, c.Outputs, c.EnvironmentSets, c.Initializes} {
		if err := unique(list, f); err != nil {
			return err
		}
	}
	for _, r := range c.Resources {
		if _, ok := m.Resources[r]; !ok {
			return invalid(f+".resources", "unknown resource")
		}
	}
	for _, r := range c.Initializes {
		res, ok := m.Resources[r]
		if !ok || !slices.Contains(c.Resources, r) || (res.Kind != "volume" && res.Kind != "directory" && res.Kind != "allocation") {
			return invalid(f+".initializes", "initialize a declared, attached volume, directory or allocation")
		}
	}
	for _, o := range c.Outputs {
		if _, ok := m.Outputs[o]; !ok {
			return invalid(f+".outputs", "unknown output")
		}
	}
	for _, e := range c.EnvironmentSets {
		if _, ok := m.Environments[e]; !ok {
			return invalid(f+".environment_sets", "unknown environment set")
		}
	}
	if err := environment(m, c.Environment, f+".environment"); err != nil {
		return err
	}
	portResources := map[string]bool{}
	for name, endpoint := range c.MCP {
		if !identifier.MatchString(name) || c.Kind != v1.Service || c.Ports[endpoint.Port].Resource == "" || !routePath.MatchString(endpoint.Path) || path.Clean(endpoint.Path) != endpoint.Path {
			return invalid(f+".mcp", "MCP endpoints require names, a service port and a literal absolute path")
		}
	}
	for name, port := range c.Ports {
		r := port.Resource
		if (c.Runtime == v1.Native && port.ContainerPort != 0) || (c.Runtime == v1.Container && (port.ContainerPort < 1 || port.ContainerPort > 65535)) {
			return invalid(f+".ports", "container ports must be 1..65535; native ports omit container_port")
		}
		if !identifier.MatchString(name) || m.Resources[r].Kind != "port" || !slices.Contains(c.Resources, r) || portResources[r] {
			return invalid(f+".ports", "ports need unique declared, attached port resources")
		}
		portResources[r] = true
	}
	mappedOrigins := map[string]bool{}
	for _, mapping := range c.HostMappings {
		if m.Resources[mapping.Origin].Kind != "origin" || !slices.Contains(c.Resources, mapping.Origin) || mappedOrigins[mapping.Origin] {
			return invalid(f+".host_mappings", "host mappings require unique attached origin resources")
		}
		if mapping.Host != "host-gateway" {
			return invalid(f+".host_mappings", "configure the explicit Engine host-gateway token; DNS names and copied IP addresses are unsupported")
		}
		mappedOrigins[mapping.Origin] = true
	}
	mounts := map[string]bool{}
	for _, mount := range c.Mounts {
		sources := 0
		for _, source := range []string{mount.Resource, mount.Output, mount.OriginCACert} {
			if source != "" {
				sources++
			}
		}
		if sources != 1 || !strings.HasPrefix(mount.Target, "/") || path.Clean(mount.Target) != mount.Target || mounts[mount.Target] || strings.ContainsRune(mount.Target, 0) {
			return invalid(f+".mounts", "declare one storage source and unique absolute target")
		}
		mounts[mount.Target] = true
		if mount.OriginCACert != "" {
			if m.Resources[mount.OriginCACert].Kind != "origin" || !slices.Contains(c.Resources, mount.OriginCACert) || !mount.ReadOnly || mount.Target == "/" {
				return invalid(f+".mounts", "origin_ca_cert requires an attached origin and read-only absolute file target")
			}
			for _, other := range c.Mounts {
				if other.Target != mount.Target && (other.Target == "/" || other.OriginCACert == mount.OriginCACert || strings.HasPrefix(other.Target+"/", mount.Target+"/") || strings.HasPrefix(mount.Target+"/", other.Target+"/")) {
					return invalid(f+".mounts", "origin CA mounts must be unique and cannot overlap another mount")
				}
			}
		}
		if mount.Resource != "" {
			kind := m.Resources[mount.Resource].Kind
			if !slices.Contains(c.Resources, mount.Resource) || (kind != "volume" && kind != "directory") {
				return invalid(f+".mounts", "mount requires an attached volume or directory")
			}
		}
		if mount.Output != "" && !slices.Contains(c.Outputs, mount.Output) {
			return invalid(f+".mounts", "mount requires an attached output")
		}
	}
	deps := map[string]bool{}
	for _, d := range c.DependsOn {
		target, ok := m.Components[d.Component]
		if !ok || target.Kind == v1.MCPStdio || d.Component == name || deps[d.Component] || (target.Kind == v1.Service && d.Condition != v1.Ready) || (target.Kind == v1.Job && d.Condition != v1.Completed) {
			return invalid(f+".depends_on", "dependency must name another component with ready service or completed job gate")
		}
		deps[d.Component] = true
	}
	return nil
}

func scene(m v1.Manifest, name string, s v1.Scene) error {
	if err := selectedBuildImages(m, s); err != nil {
		return err
	}
	f := "scenes." + name
	if s.Lifetime != v1.Persistent && s.Lifetime != v1.Disposable {
		return invalid(f+".lifetime", "use persistent or disposable")
	}
	if len(s.Components) == 0 {
		return invalid(f+".components", "select at least one component")
	}
	if err := unique(s.Components, f+".components"); err != nil {
		return err
	}
	if err := unique(s.Resources, f+".resources"); err != nil {
		return err
	}
	for _, r := range s.Resources {
		if _, ok := m.Resources[r]; !ok {
			return invalid(f+".resources", "unknown resource")
		}
	}
	if len(s.StartupDetails) > 0 && s.Lifetime != v1.Persistent {
		return invalid(f+".startup_details", "startup details require a persistent scene")
	}
	for _, detail := range s.StartupDetails {
		component, ok := m.Components[detail.Component]
		if !ok || !slices.Contains(s.Components, detail.Component) {
			return invalid(f+".startup_details", "select a fixture on a selected component")
		}
		if _, ok := component.Fixtures[detail.Fixture]; !ok || strings.TrimSpace(detail.Label) == "" || strings.ContainsAny(detail.Label, "\x00\r\n") {
			return invalid(f+".startup_details", "select an existing fixture and a nonempty single-line label")
		}
	}
	if err := unique(s.Tasks, f+".tasks"); err != nil {
		return err
	}
	if len(s.Tasks) > 0 && s.Lifetime != v1.Persistent {
		return invalid(f+".tasks", "tasks require a persistent scene")
	}
	for _, name := range s.Tasks {
		c, ok := m.Components[name]
		if !ok || c.Kind != v1.Job || c.Runtime != v1.Native || c.Policy != v1.EachStart || len(c.Initializes) != 0 {
			return invalid(f+".tasks", "enable native each-start jobs without initialization")
		}
		for _, image := range m.BuildImages {
			if image.Producer == name {
				return invalid(f+".tasks", "tasks cannot produce build images")
			}
		}
		for _, r := range c.Resources {
			if !slices.Contains(s.Resources, r) {
				return invalid(f+".tasks", "task resources must already be selected by the parent")
			}
		}
		for _, d := range c.DependsOn {
			if !slices.Contains(s.Components, d.Component) {
				return invalid(f+".tasks", "task dependencies must be selected parent components")
			}
		}
		for _, value := range componentValues(m, c) {
			if err := selectedReference(m, s, c, value, f+".tasks"); err != nil {
				return err
			}
		}
	}
	ports := map[string]bool{}
	initializers := map[string]bool{}
	for _, name := range s.Components {
		c, ok := m.Components[name]
		if !ok {
			return invalid(f+".components", "unknown component")
		}
		for _, r := range c.Resources {
			if !slices.Contains(s.Resources, r) {
				return invalid(f+".resources", "selected component resource is not selected")
			}
		}
		if c.Kind == v1.MCPStdio && s.Lifetime != v1.Persistent {
			return invalid(f+".components", "mcp-stdio requires a persistent scene")
		}
		for _, port := range c.Ports {
			r := port.Resource
			if ports[r] {
				return invalid(f, "two services cannot own the same port")
			}
			ports[r] = true
		}
		for _, r := range c.Initializes {
			if initializers[r] {
				return invalid(f, "resource has conflicting fresh-only initializers")
			}
			initializers[r] = true
		}
		for _, d := range c.DependsOn {
			if !slices.Contains(s.Components, d.Component) {
				return invalid(f, "dependency is not selected; explicitly include it")
			}
		}
		for _, mapping := range c.HostMappings {
			if s.Publish == nil || s.Publish.Resource != mapping.Origin {
				return invalid(f+".components."+name+".host_mappings", "host mappings require scene publication of that origin")
			}
		}
		for _, mount := range c.Mounts {
			if mount.OriginCACert != "" && (s.Publish == nil || s.Publish.Resource != mount.OriginCACert) {
				return invalid(f+".components."+name+".mounts", "origin_ca_cert requires scene publication of that origin")
			}
		}
		values := componentValues(m, c)
		for _, v := range values {
			if err := selectedReference(m, s, c, v, f+".components."+name); err != nil {
				return err
			}
		}
	}
	if s.ArgsComponent != "" {
		c, ok := m.Components[s.ArgsComponent]
		if s.Lifetime != v1.Persistent || !ok || !slices.Contains(s.Components, s.ArgsComponent) || (c.Kind != v1.Service && (c.Kind != v1.Job || c.Policy != v1.EachStart)) {
			return invalid(f+".args_component", "select one persistent startup service or each-start job")
		}
	}
	if s.Lifetime == v1.Disposable {
		c, ok := m.Components[s.TerminalJob]
		if !ok || c.Kind != v1.Job || c.Policy != v1.EachStart || !slices.Contains(s.Components, s.TerminalJob) {
			return invalid(f+".terminal_job", "disposable scenes require a selected each-start job")
		}
		reachable := map[string]bool{}
		var visit func(string)
		visit = func(n string) {
			if reachable[n] {
				return
			}
			reachable[n] = true
			for _, d := range m.Components[n].DependsOn {
				visit(d.Component)
			}
		}
		visit(s.TerminalJob)
		if len(reachable) != len(s.Components) {
			return invalid(f+".terminal_job", "all selected work must gate the terminal job")
		}
	} else if s.TerminalJob != "" {
		return invalid(f+".terminal_job", "terminal job is disposable-only")
	}
	if s.Publish != nil {
		p := s.Publish
		if m.Resources[p.Resource].Kind != "origin" || !slices.Contains(s.Resources, p.Resource) || len(p.Routes) == 0 {
			return invalid(f+".publish", "select an origin resource and at least one route")
		}
		paths := map[string]bool{}
		for _, r := range p.Routes {
			c := m.Components[r.Service]
			if !routePath.MatchString(r.Path) || path.Clean(r.Path) != r.Path || paths[r.Path] || !slices.Contains(s.Components, r.Service) || c.Kind != v1.Service || c.Ports[r.Port].Resource == "" || (r.Prefix != "preserve" && r.Prefix != "strip") {
				return invalid(f+".publish.routes", "declare unique absolute paths, selected service ports and preserve/strip prefix policy")
			}
			paths[r.Path] = true
		}
		if p.Probe.Kind != "http" {
			return invalid(f+".publish.probe", "aggregate publication probe must use http")
		}
		if err := probe(m, &p.Probe, f+".publish.probe"); err != nil {
			return err
		}
		outputs := []string{}
		for _, name := range s.Components {
			outputs = append(outputs, m.Components[name].Outputs...)
		}
		if err := selectedReference(m, s, v1.Component{Runtime: v1.Native, Resources: s.Resources, Outputs: outputs}, *p.Probe.Target, f+".publish.probe"); err != nil {
			return err
		}
		if !publicationValue(*p.Probe.Target, p.Resource) {
			return invalid(f+".publish.probe", "aggregate probe must reference the published origin")
		}
	}
	_, err := Order(m, s)
	return err
}

func componentValues(m v1.Manifest, c v1.Component) []v1.Value {
	var values []v1.Value
	for _, fixture := range c.Fixtures {
		values = append(values, fixture.Value)
	}
	for _, name := range c.EnvironmentSets {
		for _, v := range m.Environments[name].Assign {
			values = append(values, v)
		}
	}
	for _, v := range c.Environment.Assign {
		values = append(values, v)
	}
	if c.Image != nil {
		values = append(values, *c.Image)
	}
	if c.Readiness != nil && c.Readiness.Target != nil {
		values = append(values, *c.Readiness.Target)
	}
	for _, arg := range c.Args {
		values = append(values, arg.Value)
	}
	if c.Command != nil {
		for _, arg := range c.Command.Args {
			values = append(values, arg.Value)
		}
	}
	if c.Readiness != nil && c.Readiness.Command != nil {
		for _, arg := range c.Readiness.Command.Args {
			values = append(values, arg.Value)
		}
	}
	return values
}

func selectedReference(m v1.Manifest, s v1.Scene, c v1.Component, v v1.Value, field string) error {
	for _, child := range v.Operands() {
		if err := selectedReference(m, s, c, child, field); err != nil {
			return err
		}
	}

	if v.Ref == nil {
		return nil
	}
	r := v.Ref
	if caCertPath(v) && c.Runtime == v1.Container {
		found := false
		for _, mount := range c.Mounts {
			if mount.OriginCACert == r.Name {
				found = true
			}
		}
		if !found {
			return invalid(field, "container ca_cert_path requires an explicit origin_ca_cert mount")
		}
	}
	switch r.Kind {
	case "resource":
		if !slices.Contains(s.Resources, r.Name) || !slices.Contains(c.Resources, r.Name) {
			return invalid(field, "resource reference requires scene selection and component attachment")
		}
		if m.Resources[r.Name].Kind == "origin" && (s.Publish == nil || s.Publish.Resource != r.Name) {
			return invalid(field, "origin reference requires publication")
		}
	case "service":
		if !slices.Contains(s.Components, r.Name) {
			return invalid(field, "referenced service is not selected")
		}
	case "output":
		if !slices.Contains(c.Outputs, r.Name) {
			return invalid(field, "output reference requires component attachment")
		}
	}
	return nil
}

// Order returns a deterministic dependency-first order, rejecting cycles.
func Order(m v1.Manifest, s v1.Scene) ([]string, error) {
	state := map[string]int{}
	var order []string
	var visit func(string) error
	visit = func(n string) error {
		if state[n] == 1 {
			return invalid("components."+diagnosticKey(n)+".depends_on", "dependency cycle detected")
		}
		if state[n] == 2 {
			return nil
		}
		state[n] = 1
		for _, d := range m.Components[n].DependsOn {
			if err := visit(d.Component); err != nil {
				return err
			}
		}
		state[n] = 2
		order = append(order, n)
		return nil
	}
	for _, name := range s.Components {
		if err := visit(name); err != nil {
			return nil, err
		}
	}
	return order, nil
}

// ValidateMachine validates local settings without contacting providers.
func ValidateMachine(c v1.MachineConfig) error {
	if c.Version != v1.ManifestVersion {
		return invalid("config.version", "unsupported version; use backlot/v1")
	}
	if err := validateTools(c.Tools); err != nil {
		return err
	}
	if c.Docker != nil {
		if c.Docker.HostAddress != "" && !validHostAddress(c.Docker.HostAddress) {
			return invalid("config.docker.host_address", "use a host name or numeric IP without port, scheme or credentials")
		}
		if c.Docker.PublishAddress != "" {
			address, err := netip.ParseAddr(c.Docker.PublishAddress)
			if err != nil || address.Zone() != "" || address.IsMulticast() {
				return invalid("config.docker.publish_address", "use a numeric host bind address without zone or port")
			}
		}
		u, err := url.Parse(c.Docker.Endpoint)
		if err != nil || u.Scheme != "unix" || u.Path == "" || u.Host != "" || u.RawQuery != "" || u.Fragment != "" || u.User != nil {
			return invalid("config.docker.endpoint", "use a local unix socket URL")
		}
	}
	if c.Caddy != nil {
		value := CaddyDefaults(*c.Caddy)
		c.Caddy = &value
		if value.Mode != "managed" && value.Mode != "external" {
			return invalid("config.caddy.mode", "use managed or external")
		}
		if value.Mode == "managed" {
			u, err := url.Parse(value.Endpoint)
			if err != nil || u.Scheme != "http" || u.Hostname() != "127.0.0.1" || u.Port() == "" || u.Path != "" || !validURLPort(u) || value.Scope != "backlot-managed" || value.DomainSuffix != "backlot.localhost" || value.HostAddress != "127.0.0.1" || !filepath.IsAbs(value.Executable) || *value.HTTPSPort < 1024 {
				return invalid("config.caddy", "managed mode requires an absolute native executable, loopback HTTP admin endpoint, unprivileged HTTPS port, and fixed managed scope/domain/upstream address")
			}
			port, _ := strconv.Atoi(u.Port())
			if port < 1024 || port == *value.HTTPSPort {
				return invalid("config.caddy.endpoint", "managed admin port must be unprivileged and distinct from HTTPS")
			}
			if value.HTTPSBindAddress != "" {
				address, err := netip.ParseAddr(value.HTTPSBindAddress)
				if err != nil || !address.Is4() || address.IsMulticast() || address.String() != value.HTTPSBindAddress {
					return invalid("config.caddy.https_bind_address", "use a canonical numeric IPv4 bind address; administration remains loopback")
				}
			}
		} else if value.HTTPSBindAddress != "" {
			return invalid("config.caddy.https_bind_address", "external mode leaves listener configuration to the operator")
		} else if value.Executable != "" {
			return invalid("config.caddy.executable", "external mode never launches an executable")
		}
		if c.Caddy.HTTPSPort != nil && (*c.Caddy.HTTPSPort < 1 || *c.Caddy.HTTPSPort > 65535) {
			return invalid("config.caddy.https_port", "use a port in 1..65535")
		}
		u, err := url.Parse(c.Caddy.Endpoint)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil || !validURLPort(u) || u.RawQuery != "" || u.Fragment != "" {
			return invalid("config.caddy.endpoint", "provide an HTTP(S) admin URL without credentials, query or fragment and with any explicit port in 1..65535")
		}
		if !identifier.MatchString(c.Caddy.Scope) || !validDomain(c.Caddy.DomainSuffix) || len(c.Caddy.DomainSuffix) > 209 || !validHostAddress(c.Caddy.HostAddress) {
			return invalid("config.caddy", "declare owned scope, domain_suffix and gateway-reachable host_address")
		}
	}
	if c.Storage != nil {
		d, err := time.ParseDuration(c.Storage.RetentionAge)
		if err != nil || d <= 0 || c.Storage.RetentionBytes <= 0 || c.Storage.Directory == "" {
			return invalid("config.storage", "declare directory, positive retention_age and retention_bytes")
		}
	}
	return nil
}

func validHostAddress(value string) bool {
	if ip, err := netip.ParseAddr(value); err == nil {
		return ip.Zone() == "" && !ip.IsUnspecified() && !ip.IsMulticast()
	}
	if len(value) == 0 || len(value) > 253 {
		return false
	}
	for _, label := range strings.Split(value, ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, char := range label {
			if char >= 'a' && char <= 'z' || char >= 'A' && char <= 'Z' || char >= '0' && char <= '9' || char == '-' {
				continue
			}
			return false
		}
	}
	return true
}

func validDomain(value string) bool {
	if len(value) > 253 || !strings.Contains(value, ".") {
		return false
	}
	for _, label := range strings.Split(value, ".") {
		if len(label) == 0 || len(label) > 63 || strings.HasPrefix(label, "-") || strings.HasSuffix(label, "-") {
			return false
		}
		for _, r := range label {
			if (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '-' {
				return false
			}
		}
	}
	return true
}

// validNetworkPort accepts numeric destinations only, without service lookup.
func validNetworkPort(port string) bool {
	number, err := strconv.ParseUint(port, 10, 16)
	return err == nil && number > 0
}

// validURLPort allows HTTP(S) defaults but rejects an explicitly empty port.
// url.Parse has already checked the authority and nonnumeric port syntax.
func validURLPort(u *url.URL) bool {
	if u.Port() == "" {
		return !strings.HasSuffix(u.Host, ":")
	}
	return validNetworkPort(u.Port())
}

func caCertPath(v v1.Value) bool {
	found := false
	_ = v.Walk(func(v v1.Value) error {
		found = found || v.Ref != nil && v.Ref.Kind == "resource" && v.Ref.Field == "ca_cert_path"
		return nil
	})
	return found
}

// ValidatePrivate validates structure and optionally membership for staged retirement repair.
func ValidatePrivate(c v1.PrivateConfig, m v1.Manifest, membership bool) error {
	if c.Version != v1.ManifestVersion {
		return invalid("version", "unsupported version; use backlot/v1")
	}
	if err := names(c.Inputs, "inputs"); err != nil {
		return err
	}
	for _, input := range c.Inputs {
		if strings.ContainsRune(input, 0) {
			return invalid("inputs", "NUL is not permitted")
		}
	}
	if err := validateTools(c.Tools); err != nil {
		return err
	}
	if !membership {
		return nil
	}
	return validateMembership(m, c.Inputs, c.Tools, true)
}

// ValidateMembership rejects all undeclared values, including unused or overridden entries.
func ValidateMembership(m v1.Manifest, inputs, tools map[string]string) error {
	return validateMembership(m, inputs, tools, false)
}

func validateMembership(m v1.Manifest, inputs, tools map[string]string, private bool) error {
	repair := func(kind string) string {
		if private {
			return "; use project setup --remove-" + kind + " NAME with an explicit edit to repair private declarations"
		}
		return ""
	}
	for name := range inputs {
		if _, ok := m.Inputs[name]; !ok {
			return invalid("inputs."+name, "undeclared input"+repair("input"))
		}
	}
	for name := range tools {
		if _, ok := m.Tools[name]; !ok {
			return invalid("tools."+name, "undeclared tool"+repair("tool"))
		}
	}
	return nil
}

// ValidIdentifier checks names accepted by declaration and explicit removal contracts.
func ValidIdentifier(name string) bool { return identifier.MatchString(name) }

// validateTools applies scalar/name rules shared by independent config layers.
func validateTools(tools map[string]string) error {
	if err := names(tools, "tools"); err != nil {
		return err
	}
	for _, tool := range tools {
		if tool == "" || strings.ContainsRune(tool, 0) {
			return invalid("tools", "provide executable names or paths")
		}
	}
	return nil
}

func argument(m v1.Manifest, arg v1.Argument, field string) error {
	if err := value(m, arg.Value, field); err != nil {
		return err
	}
	return arg.Walk(func(v v1.Value) error {
		if v.Secret || v.Ref != nil && (v.Ref.Kind == "input" && m.Inputs[v.Ref.Name].Secret || v.Ref.Kind == "resource" && (m.Resources[v.Ref.Name].Kind == "secret" || m.Resources[v.Ref.Name].Kind == "allocation" && v.Ref.Field == "password")) {
			return invalid(field, "sensitive values are not permitted in argv")
		}
		if caCertPath(v) {
			return invalid(field, "ca_cert_path is only supported in explicit environment assignments")
		}
		if buildImageRef(v) != nil {
			return invalid(field, "build_image references are only for producer environment and container image")
		}
		return nil
	})
}

// Only an origin in the destination-bearing branch establishes publication identity.
func publicationValue(v v1.Value, origin string) bool {
	if v.Ref != nil {
		return v.Ref.Kind == "resource" && v.Ref.Name == origin && v.Ref.Field == "url"
	}
	if v.URLPath != nil {
		return publicationValue(v.URLPath.Base, origin)
	}
	if v.Format != nil {
		// A format can append a known path to the canonical origin, but cannot replace its authority.
		if len(v.Format.Values) >= 1 && (v.Format.Template == "%s" || strings.HasPrefix(v.Format.Template, "%s/")) {
			return publicationValue(v.Format.Values[0], origin)
		}
	}
	return false
}

// ValidateProbeTarget applies the literal network destination contract after planning resolves inputs.
func ValidateProbeTarget(kind, target string) error {
	return probe(v1.Manifest{}, &v1.Probe{Kind: kind, Target: &v1.Value{Literal: &target}, Timeout: "0s"}, "readiness.target")
}
