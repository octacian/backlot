package v1

// ManifestVersion is the supported project and machine schema version.
const ManifestVersion = "backlot/v1"

// Lifetime specifies resource retention across executions.
type Lifetime string

// Supported scene lifetimes.
const (
	Persistent Lifetime = "persistent"
	Disposable Lifetime = "disposable"
)

// ComponentKind distinguishes scene services, finite jobs and connection-scoped MCP work.
type ComponentKind string

// Supported component kinds.
const (
	Service ComponentKind = "service"
	// MCPStdio declares connection-scoped native MCP work in a persistent scene.
	MCPStdio ComponentKind = "mcp-stdio"
	Job      ComponentKind = "job"
)

// Runtime selects native or generic container execution.
type Runtime string

// Supported execution runtimes.
const (
	Native    Runtime = "native"
	Container Runtime = "container"
)

// JobPolicy determines when a job is eligible to run.
type JobPolicy string

// Supported job policies.
const (
	FreshOnly JobPolicy = "fresh-only"
	EachStart JobPolicy = "each-start"
)

// Gate is an explicit dependency completion condition.
type Gate string

// Supported dependency gates.
const (
	Ready     Gate = "ready"
	Completed Gate = "completed"
)

// Manifest declares reusable components and independently selected scenes.
type Manifest struct {
	BuildImages    map[string]BuildImage    `json:"build_images,omitempty" yaml:"build_images,omitempty"`
	SharedServices map[string]SharedService `json:"shared_services,omitempty" yaml:"shared_services,omitempty"`
	Version        string                   `json:"version" yaml:"version" jsonschema_description:"Contract version; use backlot/v1."`
	Project        string                   `json:"project" yaml:"project" jsonschema_description:"Stable project identifier, independent of branch names."`
	Tools          map[string]string        `json:"tools,omitempty" yaml:"tools,omitempty" jsonschema_description:"Named executables; planning checks availability without running them."`
	Inputs         map[string]Input         `json:"inputs,omitempty" yaml:"inputs,omitempty" jsonschema_description:"Explicit external inputs; keep machine credentials out of projects."`
	Environments   map[string]Environment   `json:"environments,omitempty" yaml:"environments,omitempty" jsonschema_description:"Reusable environment layers; include them explicitly."`
	Resources      map[string]Resource      `json:"resources,omitempty" yaml:"resources,omitempty" jsonschema_description:"Instance-owned allocations selected explicitly; planning does not provision them."`
	Outputs        map[string]Output        `json:"outputs,omitempty" yaml:"outputs,omitempty" jsonschema_description:"Checkout output paths and serialization groups."`
	Components     map[string]Component     `json:"components" yaml:"components" jsonschema_description:"Reusable services, jobs and native connection-scoped MCP commands."`
	Scenes         map[string]Scene         `json:"scenes" yaml:"scenes" jsonschema_description:"Named workflows with explicit selection and lifetime."`
}

// Input declares a required externally supplied value and its sensitivity.
type Input struct {
	Description string `json:"description,omitempty" yaml:"description,omitempty"`
	Generate    string `json:"generate,omitempty" yaml:"generate,omitempty"`
	Secret      bool   `json:"secret,omitempty" yaml:"secret,omitempty" jsonschema_description:"Treat the value as sensitive in ordinary plan output."`
}

// Environment explicitly layers selected inherited values, literal seeds and assignments.
type Environment struct {
	PassThrough []string         `json:"pass_through,omitempty" yaml:"pass_through,omitempty" jsonschema_description:"Selected inherited environment variable names; never inherit the full environment."`
	Seeds       []string         `json:"seeds,omitempty" yaml:"seeds,omitempty" jsonschema_description:"Read-only checkout-relative KEY=value files, layered in declaration order."`
	Assign      map[string]Value `json:"assign,omitempty" yaml:"assign,omitempty" jsonschema_description:"Explicit environment assignments applied after seeds."`
	Required    []string         `json:"required,omitempty" yaml:"required,omitempty" jsonschema_description:"Environment keys that must be present after layering."`
}

// Value is exactly one literal, reference or bounded composition.
type Value struct {
	Literal *string    `json:"literal,omitempty" yaml:"literal,omitempty" jsonschema_description:"Literal string, including an empty string; one of literal, ref, format, host_port, url_path or file_path."`
	Ref     *Reference `json:"ref,omitempty" yaml:"ref,omitempty" jsonschema_description:"Bounded symbolic reference; one of literal, ref, format, host_port, url_path or file_path."`
	// Format substitutes sequential string operands without reinterpreting them.
	Format *FormatValue `json:"format,omitempty" yaml:"format,omitempty" jsonschema_description:"Sequential %s substitution and %% literal percent; at most 1 MiB rendered bytes."`
	// HostPort constructs an IPv6-safe host and numeric port pair.
	HostPort *HostPortValue `json:"host_port,omitempty" yaml:"host_port,omitempty" jsonschema_description:"IPv6-safe hostname/IP and decimal port in 1..65535; at most 1 MiB rendered bytes."`
	// URLPath appends a path beneath an absolute HTTP(S) base.
	URLPath *URLPathValue `json:"url_path,omitempty" yaml:"url_path,omitempty" jsonschema_description:"Append beneath a credential-free absolute HTTP(S) base without query, fragment or traversal; at most 1 MiB rendered bytes."`
	// FilePath joins and cleans paths for the actual native or container consumer.
	FilePath *FilePathValue `json:"file_path,omitempty" yaml:"file_path,omitempty" jsonschema_description:"Join and clean filesystem base and parts; traversal is allowed without containment or path conversion; at most 1 MiB rendered bytes."`
	Secret   bool           `json:"secret,omitempty" yaml:"secret,omitempty" jsonschema_description:"Treat the value as sensitive in ordinary plan output."`
}

// Reference identifies a value without expression evaluation or interpolation.
// An origin supports url, hostname and ca_cert_path; ca_cert_path is the explicitly mapped managed
// public root certificate path, only for explicit environment assignments.
// Allocation-dependent values remain symbolic during offline planning.
type Reference struct {
	Kind  string `json:"kind" yaml:"kind" jsonschema_description:"Explicit discriminator; see the supported values and conditional fields."`
	Name  string `json:"name,omitempty" yaml:"name,omitempty" jsonschema_description:"Declared identifier used by this reference; graph lookup happens in backlot plan."`
	Field string `json:"field,omitempty" yaml:"field,omitempty" jsonschema_description:"Bounded field selected from the referenced object."`
	Port  string `json:"port,omitempty" yaml:"port,omitempty" jsonschema_description:"Named service port, required by service port references."`
}

// BuildImage names a native each-start job producing an attempt-scoped local image.
type BuildImage struct {
	Producer string `json:"producer" yaml:"producer" jsonschema:"minLength=1"`
}

// Resource declares an instance-owned allocation; planning never provisions it.
type Resource struct {
	SharedService string `json:"shared_service,omitempty" yaml:"shared_service,omitempty"`
	Kind          string `json:"kind" yaml:"kind" jsonschema_description:"Explicit discriminator; see the supported values and conditional fields."`
}

// Output declares a checkout-relative mutable path and serialization group.
type Output struct {
	// EmptyBeforeExecution authorizes emptying this scratch directory before each new execution.
	EmptyBeforeExecution bool   `json:"empty_before_execution,omitempty" yaml:"empty_before_execution,omitempty" jsonschema_description:"Irreversibly empty and recreate this scratch directory under output locks or task reservations before each new execution; omitted or false preserves existing contents."`
	Path                 string `json:"path" yaml:"path" jsonschema:"minLength=1" jsonschema_description:"Safe checkout-relative mutable output path."`
	ConcurrencyGroup     string `json:"concurrency_group" yaml:"concurrency_group" jsonschema:"minLength=1" jsonschema_description:"Named serialization group for overlapping checkout outputs."`
}

// Command declares an executable tool and direct argument vector.
type Command struct {
	// WorkingDirectory selects a manifest-relative cwd; omitted readiness commands inherit native service cwd.
	WorkingDirectory string `json:"working_directory,omitempty" yaml:"working_directory,omitempty" jsonschema_description:"Existing manifest-relative directory for native execution; dot selects the manifest directory. Native service readiness commands inherit service cwd when omitted; other commands default to the manifest directory."`

	Tool string     `json:"tool" yaml:"tool" jsonschema:"minLength=1" jsonschema_description:"Name from the project tools map; no implicit shell interpretation."`
	Args []Argument `json:"args,omitempty" yaml:"args,omitempty" jsonschema_description:"Scalar strings or explicit values; each resolves to one argument without shell expansion or splitting. Sensitive arguments are rejected."`
}

// Dependency gates execution on another selected component.
type Dependency struct {
	Component string `json:"component" yaml:"component" jsonschema:"minLength=1" jsonschema_description:"Selected dependency component name."`
	Condition Gate   `json:"condition" yaml:"condition" jsonschema_description:"Wait for a service to be ready or a job to complete successfully."`
}

// Probe declares observed availability and a bounded deadline.
type Probe struct {
	Kind    string   `json:"kind" yaml:"kind" jsonschema_description:"Explicit discriminator; see the supported values and conditional fields."`
	Target  *Value   `json:"target,omitempty" yaml:"target,omitempty" jsonschema_description:"Probe destination or absolute mount target, according to this contract."`
	Command *Command `json:"command,omitempty" yaml:"command,omitempty" jsonschema_description:"Explicit native executable tool and argument vector."`
	Timeout string   `json:"timeout" yaml:"timeout" jsonschema:"minLength=1" jsonschema_description:"Nonnegative Go duration, at most 24h; 0s is unlimited subject to other execution budgets."`
}

// Mount connects declared storage, checkout output or a public origin CA to a container path.
type Mount struct {
	OriginCACert string `json:"origin_ca_cert,omitempty" yaml:"origin_ca_cert,omitempty" jsonschema_description:"Attached published managed origin whose public root is mounted as a read-only file; never a key or CA directory."`
	Resource     string `json:"resource,omitempty" yaml:"resource,omitempty" jsonschema_description:"Declared resource name; selection and kind are checked by backlot plan."`
	Output       string `json:"output,omitempty" yaml:"output,omitempty" jsonschema_description:"Declared checkout output name attached to the component."`
	Target       string `json:"target" yaml:"target" jsonschema:"minLength=1" jsonschema_description:"Probe destination or absolute mount target, according to this contract."`
	ReadOnly     bool   `json:"read_only,omitempty" yaml:"read_only,omitempty" jsonschema_description:"Mount the declared source read-only."`
}

// HostMapping explicitly maps a published origin hostname to Docker's host gateway.
// The Engine expands the special token at each container create.
type HostMapping struct {
	Origin string `json:"origin" yaml:"origin" jsonschema:"minLength=1" jsonschema_description:"Attached and published origin whose canonical hostname is mapped."`
	Host   string `json:"host" yaml:"host" jsonschema:"enum=host-gateway" jsonschema_description:"Explicit Engine host-gateway token, expanded by Docker at each container create; no copied IP or resolver helper."`
}

// ServicePort maps an allocated host port to an explicit container listener when needed.
type ServicePort struct {
	Resource      string `json:"resource" yaml:"resource" jsonschema:"minLength=1" jsonschema_description:"Declared resource name; selection and kind are checked by backlot plan."`
	ContainerPort int    `json:"container_port,omitempty" yaml:"container_port,omitempty" jsonschema:"minimum=0,maximum=65535" jsonschema_description:"Container listener port 1..65535; native services omit this or use zero."`
}

// MCPEndpoint declares a local Streamable HTTP endpoint on an owned service port.
type MCPEndpoint struct {
	// Port names an allocated service port.
	Port string `json:"port" yaml:"port"`
	// Path is a literal absolute URL path without query or fragment.
	Path string `json:"path" yaml:"path"`
}

// Component declares native or container work with explicit dependencies.
type Component struct {
	// MCP declares named Streamable HTTP endpoints selected with this service.
	MCP             map[string]MCPEndpoint    `json:"mcp,omitempty" yaml:"mcp,omitempty"`
	Artifacts       map[string]ArtifactSource `json:"artifacts,omitempty" yaml:"artifacts,omitempty"`
	Fixtures        map[string]Fixture        `json:"fixtures,omitempty" yaml:"fixtures,omitempty"`
	Kind            ComponentKind             `json:"kind" yaml:"kind" jsonschema_description:"Explicit discriminator; see the supported values and conditional fields."`
	Runtime         Runtime                   `json:"runtime" yaml:"runtime" jsonschema_description:"Native command or generic container; selects command versus image."`
	Command         *Command                  `json:"command,omitempty" yaml:"command,omitempty" jsonschema_description:"Explicit native executable tool and argument vector."`
	Image           *Value                    `json:"image,omitempty" yaml:"image,omitempty" jsonschema_description:"Container image literal, declared input or build_image id reference."`
	Args            []Argument                `json:"args,omitempty" yaml:"args,omitempty" jsonschema_description:"Scalar strings or explicit values; each resolves to one argument without shell expansion or splitting. Sensitive arguments are rejected."`
	Policy          JobPolicy                 `json:"policy,omitempty" yaml:"policy,omitempty" jsonschema_description:"Job scheduling policy; services omit this field."`
	Initializes     []string                  `json:"initializes,omitempty" yaml:"initializes,omitempty" jsonschema_description:"Attached volume/directory/allocation generations initialized by a fresh-only job."`
	DependsOn       []Dependency              `json:"depends_on,omitempty" yaml:"depends_on,omitempty" jsonschema_description:"Explicit ready-service or completed-job dependencies."`
	EnvironmentSets []string                  `json:"environment_sets,omitempty" yaml:"environment_sets,omitempty" jsonschema_description:"Reusable environment sets included in this order."`
	Environment     Environment               `json:"environment,omitempty" yaml:"environment,omitempty" jsonschema_description:"Component environment layers applied after included sets."`
	Resources       []string                  `json:"resources,omitempty" yaml:"resources,omitempty" jsonschema_description:"Instance-owned allocations selected explicitly; planning does not provision them."`
	Outputs         []string                  `json:"outputs,omitempty" yaml:"outputs,omitempty" jsonschema_description:"Checkout output paths and serialization groups."`
	Ports           map[string]ServicePort    `json:"ports,omitempty" yaml:"ports,omitempty" jsonschema_description:"Named allocated host ports with explicit container listeners when needed."`
	HostMappings    []HostMapping             `json:"host_mappings,omitempty" yaml:"host_mappings,omitempty" jsonschema_description:"Explicit managed origin hostname mappings to the Engine host gateway at each container create."`
	Mounts          []Mount                   `json:"mounts,omitempty" yaml:"mounts,omitempty" jsonschema_description:"Container storage/output mounts with exactly one source each."`
	Readiness       *Probe                    `json:"readiness,omitempty" yaml:"readiness,omitempty" jsonschema_description:"Required service probe; process liveness alone is insufficient."`
}

// LiteralRoutePathPattern bounds publication paths to literal URL segments.
const LiteralRoutePathPattern = `^/([A-Za-z0-9._~-]+(/[A-Za-z0-9._~-]+)*)?$`

// Route is a case-sensitive literal segment-prefix route to a selected service port.
type Route struct {
	Path    string `json:"path" yaml:"path" jsonschema:"minLength=1" jsonschema_description:"Checkout-relative output path or absolute route path, according to this contract."`
	Service string `json:"service" yaml:"service" jsonschema:"minLength=1" jsonschema_description:"Selected service name receiving this route."`
	Port    string `json:"port" yaml:"port" jsonschema:"minLength=1" jsonschema_description:"Named service port, required by service port references."`
	Prefix  string `json:"prefix" yaml:"prefix" jsonschema:"enum=preserve,enum=strip" jsonschema_description:"Preserve or strip the matched route prefix."`
}

// Publication requests a symbolic HTTPS origin and owned routes.
type Publication struct {
	Resource string  `json:"resource" yaml:"resource" jsonschema:"minLength=1" jsonschema_description:"Declared resource name; selection and kind are checked by backlot plan."`
	Routes   []Route `json:"routes" yaml:"routes" jsonschema_description:"Nonempty bounded routes inside the owned publication."`
	Probe    Probe   `json:"probe" yaml:"probe" jsonschema_description:"Aggregate HTTP readiness through the published origin."`
}

// Scene explicitly selects all work and resources for one workflow.
type Scene struct {
	// ArgsComponent receives literal invocation arguments after its declared argv.
	ArgsComponent string `json:"args_component,omitempty" yaml:"args_component,omitempty" jsonschema_description:"Selected persistent startup service or each-start job receiving literal forwarded arguments."`
	// Tasks enables finite native each-start jobs for explicit invocation.
	Tasks          []string                 `json:"tasks,omitempty" yaml:"tasks,omitempty" jsonschema_description:"Native each-start jobs explicitly enabled on a persistent scene; never added to startup work."`
	StartupDetails []StartupDetailSelection `json:"startup_details,omitempty" yaml:"startup_details,omitempty" jsonschema_description:"Ordered fixtures automatically displayed after persistent startup, including selected sensitive values."`
	Lifetime       Lifetime                 `json:"lifetime" yaml:"lifetime" jsonschema_description:"Persistent retains data; disposable runs finish at a terminal job."`
	Components     []string                 `json:"components" yaml:"components" jsonschema_description:"Explicit nonempty selection of component names; dependencies are never included implicitly."`
	Resources      []string                 `json:"resources,omitempty" yaml:"resources,omitempty" jsonschema_description:"Instance-owned allocations selected explicitly; planning does not provision them."`
	TerminalJob    string                   `json:"terminal_job,omitempty" yaml:"terminal_job,omitempty" jsonschema_description:"Selected each-start job; required for disposable scenes."`
	Publish        *Publication             `json:"publish,omitempty" yaml:"publish,omitempty" jsonschema_description:"Optional owned HTTPS origin, routes and aggregate readiness."`
}

// MachineConfig contains local provider settings and executable overrides.
// It is never included in ordinary plan output.
type MachineConfig struct {
	Version string            `json:"version" yaml:"version" jsonschema_description:"Contract version; use backlot/v1."`
	Tools   map[string]string `json:"tools,omitempty" yaml:"tools,omitempty" jsonschema_description:"Named executables; planning checks availability without running them."`
	Docker  *DockerConfig     `json:"docker,omitempty" yaml:"docker,omitempty" jsonschema_description:"Local engine configuration; planning does not contact Docker."`
	Caddy   *CaddyConfig      `json:"caddy,omitempty" yaml:"caddy,omitempty" jsonschema_description:"Explicit managed or external gateway settings; no health check during planning."`
	Storage *StorageConfig    `json:"storage,omitempty" yaml:"storage,omitempty" jsonschema_description:"Future daemon storage and evidence retention settings."`
}

// DockerConfig selects local engine access without contacting it during planning.
type DockerConfig struct {
	Endpoint       string `json:"endpoint" yaml:"endpoint" jsonschema:"minLength=1" jsonschema_description:"Local Docker unix socket URL or Caddy HTTP(S) admin URL."`
	HostAddress    string `json:"host_address,omitempty" yaml:"host_address,omitempty" jsonschema_description:"Container-reachable host address for native service references; native apps must bind a reachable interface."`
	PublishAddress string `json:"publish_address,omitempty" yaml:"publish_address,omitempty" jsonschema_description:"Numeric host address for mapped container ports; defaults to 127.0.0.1. Exposure is explicitly operator-selected."`
}

// CaddyConfig selects explicit managed or external gateway ownership.
type CaddyConfig struct {
	Mode             string `json:"mode,omitempty" yaml:"mode,omitempty" jsonschema:"enum=managed,enum=external" jsonschema_description:"Gateway ownership; omitted retains legacy external mode."`
	Executable       string `json:"executable,omitempty" yaml:"executable,omitempty" jsonschema_description:"Absolute stock native Caddy executable; required only in managed mode."`
	HTTPSBindAddress string `json:"https_bind_address,omitempty" yaml:"https_bind_address,omitempty" jsonschema_description:"Explicit additional IPv4 managed HTTPS reachability; omitted keeps IPv4/IPv6 loopback. 0.0.0.0 binds all IPv4 interfaces. Administration stays loopback."`
	HTTPSPort        *int   `json:"https_port,omitempty" yaml:"https_port,omitempty" jsonschema:"minimum=1,maximum=65535" jsonschema_description:"Explicit HTTPS listener port; defaults to 8443 managed or 443 external. Nondefault ports appear in the canonical origin."`
	Endpoint         string `json:"endpoint,omitempty" yaml:"endpoint,omitempty" jsonschema:"minLength=1" jsonschema_description:"Admin HTTP(S) URL; managed defaults to http://127.0.0.1:2020."`
	Scope            string `json:"scope,omitempty" yaml:"scope,omitempty" jsonschema:"minLength=1" jsonschema_description:"Owned external subroute ID; managed defaults to backlot-managed."`
	DomainSuffix     string `json:"domain_suffix,omitempty" yaml:"domain_suffix,omitempty" jsonschema:"minLength=1" jsonschema_description:"External lowercase domain suffix; managed defaults to backlot.localhost."`
	HostAddress      string `json:"host_address,omitempty" yaml:"host_address,omitempty" jsonschema:"minLength=1" jsonschema_description:"Gateway-reachable upstream address; managed fixes 127.0.0.1."`
}

// StorageConfig describes future daemon storage and evidence retention bounds.
type StorageConfig struct {
	Directory      string `json:"directory" yaml:"directory" jsonschema:"minLength=1" jsonschema_description:"Future daemon state and evidence directory."`
	RetentionAge   string `json:"retention_age" yaml:"retention_age" jsonschema:"minLength=1" jsonschema_description:"Positive Go duration; for example 168h. Planning checks duration syntax."`
	RetentionBytes int64  `json:"retention_bytes" yaml:"retention_bytes" jsonschema:"minimum=1,maximum=9223372036854775807" jsonschema_description:"Positive evidence retention size in bytes."`
}

// ArtifactSource names a file or directory collected before runtime removal.
// Native paths are checkout-relative; container paths are absolute.
type ArtifactSource struct {
	Path string `json:"path" yaml:"path" jsonschema:"minLength=1"`
}

// Fixture declares a discoverable identity or credential for a component.
type Fixture struct {
	Description string `json:"description,omitempty" yaml:"description,omitempty"`
	Value       Value  `json:"value" yaml:"value"`
}

// StartupDetailSelection authorizes displaying one selected component fixture.
type StartupDetailSelection struct {
	Component string `json:"component" yaml:"component"`
	Fixture   string `json:"fixture" yaml:"fixture"`
	Label     string `json:"label" yaml:"label" jsonschema:"minLength=1"`
}
