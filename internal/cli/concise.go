package cli

import (
	"fmt"
	"io"
	"slices"
	"strings"

	v1 "github.com/octacian/backlot/api/v1"
	urfave "github.com/urfave/cli/v3"
)

// conciseDiscovery selects fields from typed facts, before escaping or styling.
// Detailed views remain available through verbose without fetching more data.
func conciseDiscovery(c *urfave.Command, value any) (bool, error) {
	w := humanOutputWriter(c, c.Writer)
	switch r := value.(type) {
	case v1.VersionResponse:
		if err := humanFields(w, humanField{"Version", plain(r.Version)}, humanField{"API", plain(r.APIVersion)}, humanField{"State version", plain(r.StateVersion)}, humanField{"Commit", hID(r.Commit)}, humanField{"Build time", plain(r.BuildTime)}); err != nil {
			return true, err
		}
		return true, versionDetails(w, r, c.Bool("verbose"))
	case v1.SceneDescriptionResponse:
		return true, sceneDescriptionOutput(c, r)
	case v1.ConfigurationResponse:
		if _, err := humanPrintf(w, "%s\n%s %s\n%s %s (present=%t)\n%s %s (present=%t; association=%s)\n%s %s\n", r.Context, hLabel("Manifest:"), terminalText(r.ManifestPath), hLabel("Machine:"), terminalText(r.MachinePath), r.MachinePresent, hLabel("Private:"), terminalText(r.PrivatePath), r.PrivatePresent, hStatus(r.Association), hLabel("Prospective daemon:"), terminalText(r.DaemonDirectory)); err != nil {
			return true, err
		}
		if c.Bool("verbose") {
			if err := humanFields(w, humanField{"Default machine", humanSpan{Text: r.DefaultMachinePath}}, humanField{"Prospective socket", humanSpan{Text: r.DaemonSocket}}); err != nil {
				return true, err
			}
		}
		rows := [][]humanSpan{}
		for _, input := range r.Inputs {
			row := []humanSpan{hLabel(input.Name), {Text: fmt.Sprint(input.Configured)}}
			if c.Bool("verbose") {
				row = append(row, humanSpan{Text: input.Description}, humanSpan{Text: fmt.Sprint(input.Secret)}, humanSpan{Text: input.Generate})
			}
			rows = append(rows, row)
		}
		headers := []string{"Input", "Configured"}
		if c.Bool("verbose") {
			headers = append(headers, "Description", "Secret", "Generate")
		}
		if err := summaryTable(w, headers, rows); err != nil {
			return true, err
		}
		rows = nil
		for _, tool := range r.Tools {
			rows = append(rows, []humanSpan{hLabel(tool.Name), {Text: tool.Candidate}, {Text: tool.SourceLayer}, {Text: tool.SourcePath}})
		}
		if err := summaryTable(w, []string{"Tool", "Candidate", "Source layer", "Source path"}, rows); err != nil {
			return true, err
		}
		return true, configurationSettings(w, r, c.Bool("verbose"))

	case v1.DaemonConfigurationResponse:
		if _, err := humanPrintln(w, r.Context); err != nil {
			return true, err
		}
		fields := []humanField{{"Directory", humanSpan{Text: r.Directory}}, {"Lease", humanSpan{Text: r.LeaseDuration}}, {"Retention attempts", humanSpan{Text: fmt.Sprint(r.RetentionAttempts)}}, {"Retention age", humanSpan{Text: r.RetentionAge}}, {"Retention bytes", humanSpan{Text: fmt.Sprint(r.RetentionBytes)}}}
		if c.Bool("verbose") {
			fields = append(fields, humanField{"API", humanSpan{Text: r.APIVersion}}, humanField{"State version", humanSpan{Text: fmt.Sprint(r.StateVersion)}}, humanField{"Daemon generation", hID(r.DaemonGeneration)}, humanField{"Socket", humanSpan{Text: r.Socket}})
		}
		return true, humanFields(w, fields...)

	case v1.ContractsResponse:
		if _, err := humanPrintf(w, "%s (API %s, state %d)\n", r.Context, r.APIVersion, r.StateVersion); err != nil {
			return true, err
		}
		if r.Executable != nil {
			if _, err := humanPrintln(w, hLabel("Executable:"), r.Executable.Version); err != nil {
				return true, err
			}
		}
		if r.DaemonGeneration != "" {
			if _, err := humanPrintln(w, hLabel("Daemon generation:"), hID(r.DaemonGeneration)); err != nil {
				return true, err
			}
		}
		if err := humanList(w, "Schemas", r.Schemas); err != nil {
			return true, err
		}
		if c.Bool("verbose") && r.Executable != nil {
			if err := humanFields(w, humanField{"Executable API", humanSpan{Text: r.Executable.APIVersion}}, humanField{"Executable state version", humanSpan{Text: fmt.Sprint(r.Executable.StateVersion)}}, humanField{"Commit", hID(r.Executable.Commit)}, humanField{"Build time", humanSpan{Text: r.Executable.BuildTime}}); err != nil {
				return true, err
			}
		}
		rows := [][]humanSpan{}
		for _, contract := range r.Contracts {
			rows = append(rows, []humanSpan{hID(contract.ID), {Text: contract.Mode}})
		}
		return true, summaryTable(w, []string{"Contract", "Mode"}, rows)

	case v1.HistoryResponse:
		if _, err := humanPrintln(w, hLabel("Instance:"), hID(r.InstanceID)); err != nil {
			return true, err
		}
		rows := [][]humanSpan{}
		headers := []string{"Attempt", "Status", "Completed", "Evidence expired", "Protected"}
		if c.Bool("verbose") {
			headers = append(headers, "Provenance", "Sequence")
		}
		for _, a := range r.Attempts {
			row := []humanSpan{hID(a.Attempt), hStatus(a.Status), {Text: a.CompletedAt}, {Text: fmt.Sprint(a.EvidenceExpired)}, {Text: fmt.Sprint(a.Protected)}}
			if c.Bool("verbose") {
				row = append(row, humanSpan{Text: a.Provenance}, humanSpan{Text: fmt.Sprint(a.Sequence)})
			}
			rows = append(rows, row)
		}
		if err := summaryTable(w, headers, rows); err != nil {
			return true, err
		}

		if r.Continuation != "" {
			_, err := humanPrintln(w, "Continue with --after", r.Continuation)
			return true, err
		}
		return true, nil
	case v1.HistoryPruneResponse:
		protected := 0
		rows := [][]humanSpan{}
		headers := []string{"Attempt", "Protected", "Protection"}
		if c.Bool("verbose") {
			headers = append(headers, "Bytes")
		}
		for _, a := range r.Attempts {
			if a.Protected {
				protected++
			}
			row := []humanSpan{hID(a.Attempt), {Text: fmt.Sprint(a.Protected)}, {Text: a.Protection}}
			if c.Bool("verbose") {
				row = append(row, humanSpan{Text: fmt.Sprint(a.Bytes)})
			}
			rows = append(rows, row)
		}
		if err := summaryTable(w, headers, rows); err != nil {
			return true, err
		}
		if c.Bool("verbose") {
			for _, a := range r.Attempts {
				if err := humanList(w, "Reasons for "+a.Attempt, a.Reasons); err != nil {
					return true, err
				}
			}
		}
		_, err := humanPrintf(w, "%s %s: dry-run=%t; %d removable, %d protected\n", hLabel("Instance"), hID(r.InstanceID), r.DryRun, len(r.Attempts)-protected, protected)
		return true, err

	case v1.AttemptResponse:
		a := r.Attempt
		response := v1.InstanceResponse{Instance: v1.Instance{ID: a.InstanceID, Status: a.Status, Execution: &a.Result, NativeOwnershipWarnings: a.NativeOwnershipWarnings}}
		if _, err := humanPrintf(w, "%s %s (provenance: %s)\n", hLabel("Historical attempt"), hID(a.Result.Attempt), a.Provenance); err != nil {
			return true, err
		}
		if c.Bool("verbose") {
			if err := humanFields(w, humanField{"Sequence", humanSpan{Text: fmt.Sprint(a.Sequence)}}, humanField{"Created", humanSpan{Text: a.CreatedAt}}, humanField{"Started", humanSpan{Text: a.StartedAt}}, humanField{"Source project", plain(a.Source.Project)}, humanField{"Source scene", plain(a.Source.Scene)}, humanField{"Source lifetime", plain(a.Source.Lifetime)}, humanField{"Source checkout ID", hID(a.Source.CheckoutID)}, humanField{"Source Git head", hID(a.Source.GitHead)}, humanField{"Manifest digest", hID(a.Source.ManifestDigest)}, humanField{"Config digest", hID(a.Source.ConfigDigest)}, humanField{"Effective config digest", hID(a.Source.EffectiveConfigDigest)}); err != nil {
				return true, err
			}
		}
		if err := outputWithAttempt(c, response, nil, a.Result.Attempt); err != nil {
			return true, err
		}
		if c.Bool("verbose") {
			return true, historicalMetadataOutput(w, a)
		}
		return true, nil
	case v1.LogPageResponse:
		if len(r.Records) == 0 {
			if _, err := humanPrintln(w, "No log records in this page."); err != nil {
				return true, err
			}
		}
		for _, record := range r.Records {
			if err := writeLogRecord(c, record); err != nil {
				return true, err
			}
		}
		for _, warning := range r.NativeOwnershipWarnings {
			if _, err := humanPrintln(humanOutputWriter(c, c.ErrWriter), hWarning("Warning:"), warning.Message); err != nil {
				return true, err
			}
		}
		for _, gap := range r.Gaps {
			if _, err := humanPrintf(w, "Evidence gap [%s] attempt %s: %s\n", gap.Code, hID(gap.Attempt), terminalText(gap.Detail)); err != nil {
				return true, err
			}
		}
		_, err := humanPrintf(w, "%s %s: active=%t; historical collection=%s; more=%t\n%s %s\n", hLabel("Instance"), hID(r.InstanceID), r.Active, hStatus(r.HistoricalCollection), r.More, hLabel("Continuation:"), r.Continuation)
		return true, err
	}
	return false, nil
}

// configurationSettings renders only already allowlisted effective settings.
func configurationSettings(w io.Writer, r v1.ConfigurationResponse, verbose bool) error {
	if d := r.Docker; d != nil {
		if err := humanBlock(w, hLabel("Docker"), humanSpan{Text: "endpoint: " + d.Endpoint}, humanSpan{Text: "host_address: " + d.HostAddress}, humanSpan{Text: "publish_address: " + d.PublishAddress}); err != nil {
			return err
		}
	}
	if d := r.Caddy; d != nil {
		port := "default"
		if d.HTTPSPort != nil {
			port = fmt.Sprint(*d.HTTPSPort)
		}
		if err := humanBlock(w, hLabel("Caddy"), humanSpan{Text: "mode: " + d.Mode}, humanSpan{Text: "executable: " + d.Executable}, humanSpan{Text: "https_bind_address: " + d.HTTPSBindAddress}, humanSpan{Text: "https_port: " + port}, humanSpan{Text: "endpoint: " + d.Endpoint}, humanSpan{Text: "scope: " + d.Scope}, humanSpan{Text: "domain_suffix: " + d.DomainSuffix}, humanSpan{Text: "host_address: " + d.HostAddress}); err != nil {
			return err
		}
	}
	if d := r.DeclaredStorage; d != nil {
		if err := humanBlock(w, hLabel("Declared storage intent"), humanSpan{Text: "directory: " + d.Directory}, humanSpan{Text: "retention_age: " + d.RetentionAge}, humanSpan{Text: fmt.Sprintf("retention_bytes: %d", d.RetentionBytes)}); err != nil {
			return err
		}
	}
	if !verbose {
		return nil
	}
	d := r.Defaults
	return humanBlock(w, hLabel("Prospective defaults"), humanSpan{Text: "startup_timeout: " + d.Execution.StartupTimeout}, humanSpan{Text: "job_timeout: " + d.Execution.JobTimeout}, humanSpan{Text: "stop_grace: " + d.Execution.StopGrace}, humanSpan{Text: fmt.Sprintf("keep_on_failure: %t", d.Execution.KeepOnFailure)}, humanSpan{Text: "lease_duration: " + d.LeaseDuration}, humanSpan{Text: fmt.Sprintf("retention_attempts: %d", d.RetentionAttempts)}, humanSpan{Text: "retention_age: " + d.RetentionAge}, humanSpan{Text: fmt.Sprintf("retention_bytes: %d", d.RetentionBytes)})
}

// sortedNames preserves determinism for declaration maps without inspecting values.
func sortedNames[T any](values map[string]T) []string {
	names := make([]string, 0, len(values))
	for name := range values {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

// scopedCommand preserves the caller's selected daemon scope in recovery guidance.
func scopedCommand(c *urfave.Command, action, id string) string {
	command := "backlot " + action
	if state := c.String("state-dir"); state != "" {
		command += " --state-dir " + cleanupShellQuote(state)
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
