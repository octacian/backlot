package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"

	v1 "github.com/octacian/backlot/api/v1"
	urfave "github.com/urfave/cli/v3"
)

// conciseDiscovery selects fields from typed facts, before escaping or styling.
// Detailed views remain available through verbose without fetching more data.
func conciseDiscovery(c *urfave.Command, value any) (bool, error) {
	w := humanOutputWriter(c, c.Writer)
	switch r := value.(type) {
	case v1.SceneDescriptionResponse:
		if _, err := fmt.Fprintf(w, "Scene %s/%s (%s); terminal=%s\n", r.Project, r.Scene.Name, r.Scene.Lifetime, r.Scene.TerminalJob); err != nil {
			return true, err
		}
		for _, component := range r.Components {
			if _, err := fmt.Fprintf(w, "%s: %s %s\n", component.Name, component.Runtime, component.Kind); err != nil {
				return true, err
			}
		}
		_, err := fmt.Fprintf(w, "Prerequisites (not checked): tools=%s; inputs=%s; seeds=%s; required=%s; pass-through=%s; Docker=%t; Caddy=%t\n", strings.Join(r.Prerequisites.Tools, ", "), inputNames(r.Prerequisites.Inputs), strings.Join(r.Prerequisites.Seeds, ", "), strings.Join(r.Prerequisites.Required, ", "), strings.Join(r.Prerequisites.PassThrough, ", "), r.Prerequisites.Docker, r.Prerequisites.Caddy)
		return true, err
	case v1.ConfigurationResponse:
		if _, err := fmt.Fprintf(w, "%s\nManifest: %s\nMachine: %s (present=%t)\nPrivate: %s (present=%t; association=%s)\nProspective daemon: %s\n", r.Context, terminalText(r.ManifestPath), terminalText(r.MachinePath), r.MachinePresent, terminalText(r.PrivatePath), r.PrivatePresent, r.Association, terminalText(r.DaemonDirectory)); err != nil {
			return true, err
		}
		for _, input := range r.Inputs {
			if _, err := fmt.Fprintf(w, "Input %s: configured=%t\n", input.Name, input.Configured); err != nil {
				return true, err
			}
		}
		for _, tool := range r.Tools {
			if _, err := fmt.Fprintf(w, "Tool %s: %s (%s: %s)\n", tool.Name, terminalText(tool.Candidate), tool.SourceLayer, terminalText(tool.SourcePath)); err != nil {
				return true, err
			}
		}
		// Provider settings are effective configuration, not optional provenance.
		return true, configurationSettings(w, r)
	case v1.DaemonConfigurationResponse:
		_, err := fmt.Fprintf(w, "%s\nDirectory: %s\nLease: %s; retention: %d attempts, %s, %d bytes\n", r.Context, terminalText(r.Directory), r.LeaseDuration, r.RetentionAttempts, r.RetentionAge, r.RetentionBytes)
		return true, err
	case v1.ContractsResponse:
		if _, err := fmt.Fprintf(w, "%s (API %s, state %d)\nSchemas: %s\n", r.Context, r.APIVersion, r.StateVersion, strings.Join(r.Schemas, ", ")); err != nil {
			return true, err
		}
		if r.Executable != nil {
			if _, err := fmt.Fprintln(w, "Executable:", r.Executable.Version); err != nil {
				return true, err
			}
		}
		if r.DaemonGeneration != "" {
			if _, err := fmt.Fprintln(w, "Daemon generation:", r.DaemonGeneration); err != nil {
				return true, err
			}
		}
		for _, contract := range r.Contracts {
			if _, err := fmt.Fprintf(w, "%s: %s\n", contract.ID, contract.Mode); err != nil {
				return true, err
			}
		}
		return true, nil
	case v1.HistoryResponse:
		if _, err := fmt.Fprintln(w, "Instance:", r.InstanceID); err != nil {
			return true, err
		}
		for _, a := range r.Attempts {
			if _, err := fmt.Fprintf(w, "%s: %s; completed=%s; evidence expired=%t; protected=%t\n", a.Attempt, a.Status, a.CompletedAt, a.EvidenceExpired, a.Protected); err != nil {
				return true, err
			}
		}
		if r.Continuation != "" {
			_, err := fmt.Fprintln(w, "Continue with --after", r.Continuation)
			return true, err
		}
		return true, nil
	case v1.HistoryPruneResponse:
		protected := 0
		for _, a := range r.Attempts {
			if a.Protected {
				protected++
				if _, err := fmt.Fprintf(w, "Protected %s: %s\n", a.Attempt, terminalText(a.Protection)); err != nil {
					return true, err
				}
			}
		}
		_, err := fmt.Fprintf(w, "Instance %s: dry-run=%t; %d removable, %d protected\n", r.InstanceID, r.DryRun, len(r.Attempts)-protected, protected)
		return true, err
	case v1.AttemptResponse:
		a := r.Attempt
		response := v1.InstanceResponse{Instance: v1.Instance{ID: a.InstanceID, Status: a.Status, Execution: &a.Result, NativeOwnershipWarnings: a.NativeOwnershipWarnings}}
		if _, err := fmt.Fprintf(w, "Historical attempt %s (provenance: %s)\n", a.Result.Attempt, a.Provenance); err != nil {
			return true, err
		}
		return true, output(c, response, nil)
	case v1.LogPageResponse:
		for _, record := range r.Records {
			if err := writeLogRecord(c, record); err != nil {
				return true, err
			}
		}
		for _, warning := range r.NativeOwnershipWarnings {
			if _, err := fmt.Fprintln(humanOutputWriter(c, c.ErrWriter), "Warning:", warning.Message); err != nil {
				return true, err
			}
		}
		for _, gap := range r.Gaps {
			if _, err := fmt.Fprintf(w, "Evidence gap [%s] attempt %s: %s\n", gap.Code, gap.Attempt, terminalText(gap.Detail)); err != nil {
				return true, err
			}
		}
		_, err := fmt.Fprintf(w, "Instance %s: active=%t; historical collection=%s; more=%t\nContinuation: %s\n", r.InstanceID, r.Active, r.HistoricalCollection, r.More, r.Continuation)
		return true, err
	}
	return false, nil
}

func inputNames(inputs []v1.DeclaredInput) string {
	names := make([]string, 0, len(inputs))
	for _, input := range inputs {
		names = append(names, input.Name)
	}
	return strings.Join(names, ", ")
}

// configurationSettings retains effective provider and storage settings in the concise view.
func configurationSettings(w io.Writer, r v1.ConfigurationResponse) error {
	for _, setting := range []struct {
		name    string
		value   any
		present bool
	}{
		{"Docker", r.Docker, r.Docker != nil}, {"Caddy", r.Caddy, r.Caddy != nil}, {"Declared storage intent", r.DeclaredStorage, r.DeclaredStorage != nil},
	} {
		if !setting.present {
			continue
		}
		if _, err := fmt.Fprintln(w, setting.name+":"); err != nil {
			return err
		}
		if err := json.NewEncoder(w).Encode(setting.value); err != nil {
			return err
		}
	}
	return nil
}

// scopedCommand preserves the caller's selected daemon scope in recovery guidance.
func scopedCommand(c *urfave.Command, action, id string) string {
	command := "backlot " + action
	if state := c.String("state-dir"); state != "" {
		command += " --state-dir " + cleanupShellQuote(state)
	}
	if action == "inspect" && c.Name == "inspect" {
		if attempt := c.String("attempt"); attempt != "" {
			command += " --attempt " + commandArgument(attempt)
		} else if c.Bool("last-completed") {
			command += " --last-completed"
		}
	}
	if id != "" {
		command += " " + commandArgument(id)
	}
	return command
}

func commandArgument(value string) string {
	if value != "" && strings.IndexFunc(value, func(r rune) bool {
		return (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') && !strings.ContainsRune("_./:-", r)
	}) == -1 {
		return value
	}
	return cleanupShellQuote(value)
}

// visibleComponents retains non-success and contradictory exits in compact results.
func visibleComponents(components []v1.ComponentResult, verbose bool) []v1.ComponentResult {
	if verbose {
		return components
	}
	var visible []v1.ComponentResult
	for _, component := range components {
		if component.Status != string(v1.Succeeded) && component.Status != string(v1.RuntimeReady) || component.ExitCode != nil && *component.ExitCode != 0 {
			visible = append(visible, component)
		}
	}
	return visible
}
