package v1

import "strconv"

// PlanRequest selects an offline scene and literal arguments for its declared receiver.
type PlanRequest struct {
	Scene       string `json:"scene"`
	ProjectPath string `json:"project_path,omitempty"`
	ConfigPath  string `json:"config_path,omitempty"`
	// TerminalArgs appends to the disposable terminal job or persistent args_component.
	TerminalArgs []string `json:"terminal_args,omitempty"`
}

// PlanResponse is a redacted, allocation-free execution plan.
type PlanResponse struct {
	// Tasks lists enabled task names without private launch details.
	Tasks                 []string                 `json:"tasks,omitempty"`
	BuildImages           map[string]BuildImage    `json:"build_images,omitempty"`
	SharedServices        map[string]SharedService `json:"shared_services,omitempty"`
	StartupDetails        []StartupDetailSelection `json:"startup_details,omitempty"`
	EffectiveConfigDigest string                   `json:"effective_config_digest,omitempty"`
	APIVersion            string                   `json:"api_version"`
	Project               string                   `json:"project"`
	Checkout              string                   `json:"checkout"`
	ManifestPath          string                   `json:"manifest_path"`
	ManifestDigest        string                   `json:"manifest_digest"`
	ConfigDigest          string                   `json:"config_digest,omitempty"`
	Scene                 string                   `json:"scene"`
	Lifetime              Lifetime                 `json:"lifetime"`
	TerminalJob           string                   `json:"terminal_job,omitempty"`
	Components            []PlannedComponent       `json:"components"`
	Resources             map[string]Resource      `json:"resources,omitempty"`
	Outputs               map[string]Output        `json:"outputs,omitempty"`
	Publish               *Publication             `json:"publish,omitempty"`
}

// PlannedValue contains a known value, symbolic reference, unresolved composition or redaction.
// Redacted values never carry a payload.
type PlannedValue struct {
	Literal  *string    `json:"literal,omitempty"`
	Symbolic *Reference `json:"symbolic,omitempty"`
	// Composition retains typed partially resolved operands and their provenance.
	Composition *Value `json:"composition,omitempty"`
	Redacted    bool   `json:"redacted,omitempty"`
}

// PlannedComponent contains selected work in dependency order.
type PlannedComponent struct {
	// MCP preserves selected endpoint metadata without resolved destinations.
	MCP map[string]MCPEndpoint `json:"mcp,omitempty"`
	// WorkingDirectory is the canonical native cwd; empty means the manifest directory.
	WorkingDirectory string `json:"working_directory,omitempty"`

	Artifacts    map[string]ArtifactSource `json:"artifacts,omitempty"`
	Fixtures     map[string]PlannedFixture `json:"fixtures,omitempty"`
	Name         string                    `json:"name"`
	Kind         ComponentKind             `json:"kind"`
	Runtime      Runtime                   `json:"runtime"`
	Command      *Command                  `json:"command,omitempty"`
	Args         []Argument                `json:"args,omitempty"`
	Policy       JobPolicy                 `json:"policy,omitempty"`
	Initializes  []string                  `json:"initializes,omitempty"`
	DependsOn    []Dependency              `json:"depends_on,omitempty"`
	Resources    []string                  `json:"resources,omitempty"`
	Outputs      []string                  `json:"outputs,omitempty"`
	Ports        map[string]ServicePort    `json:"ports,omitempty"`
	HostMappings []HostMapping             `json:"host_mappings,omitempty"`
	Mounts       []Mount                   `json:"mounts,omitempty"`
	Readiness    *PlannedProbe             `json:"readiness,omitempty"`
	Executable   string                    `json:"executable,omitempty"`
	Environment  map[string]PlannedValue   `json:"environment"`
	Image        *PlannedValue             `json:"image,omitempty"`
}

// ErrorResponse is the shared actionable error envelope for finite operations.
type ErrorResponse struct {
	APIVersion string    `json:"api_version"`
	Error      PlanError `json:"error"`
}

// PlanError identifies a failure category and field/component context.
type PlanError struct {
	// Registration contains safe actionable selected-store registration diagnostics.
	Registration *RegistrationResult `json:"registration,omitempty"`
	Code         string              `json:"code"`
	SourceLayer  string              `json:"source_layer,omitempty"`
	SourcePath   string              `json:"source_path,omitempty"`
	Field        string              `json:"field,omitempty"`
	Message      string              `json:"message"`
}

// Error formats diagnostic fields and quotes the declaration path.
func (e *PlanError) Error() string {
	message := e.Message
	if e.Field != "" {
		message = e.Field + ": " + message
	}
	if e.SourceLayer != "" {
		message = e.SourceLayer + " source " + strconv.Quote(e.SourcePath) + ": " + message
	}
	return message
}

// PlannedProbe preserves readiness intent with a redacted or symbolic target.
type PlannedProbe struct {
	// WorkingDirectory is the canonical host command cwd; empty means the manifest directory.
	WorkingDirectory string `json:"working_directory,omitempty"`

	Executable string        `json:"executable,omitempty"`
	Kind       string        `json:"kind"`
	Target     *PlannedValue `json:"target,omitempty"`
	Command    *Command      `json:"command,omitempty"`
	Timeout    string        `json:"timeout"`
}

// PlannedFixture exposes metadata and a redacted or symbolic value.
type PlannedFixture struct {
	Description string       `json:"description,omitempty"`
	Value       PlannedValue `json:"value"`
}
