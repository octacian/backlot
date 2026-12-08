package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"

	v1 "github.com/octacian/backlot/api/v1"
	urfave "github.com/urfave/cli/v3"
)

func verbosityCommand(t *testing.T, verbose, machine bool, out, errout io.Writer) *urfave.Command {
	t.Helper()
	c := NewCommand(v1.VersionResponse{Version: "test", APIVersion: v1.Version}, out, errout)
	c.Flags = append(c.Flags, &urfave.StringFlag{Name: "state-dir"})
	args := []string{"backlot"}
	if verbose {
		args = append(args, "--verbose")
	}
	if machine {
		args = append(args, "--json")
	}
	args = append(args, "version")
	if err := c.Run(context.Background(), args); err != nil {
		t.Fatal(err)
	}
	return c
}

func TestVerboseInheritedAndAlias(t *testing.T) {
	for _, args := range [][]string{
		{"--verbose", "scene", "list"}, {"scene", "--verbose", "list"}, {"scene", "list", "-v"},
	} {
		var out bytes.Buffer
		args = append(append([]string{"backlot"}, args...), "--project", "../../examples/native-working-directory")
		if err := NewCommand(v1.VersionResponse{}, &out, &out).Run(context.Background(), args); err != nil {
			t.Fatal(args, err)
		}
		if !strings.Contains(out.String(), "Components:") {
			t.Fatal(out.String())
		}
	}
	for _, args := range [][]string{{"backlot", "--json", "--verbose", "--verbose", "version"}, {"backlot", "--json", "--verbose", "scene", "list", "--unknown=private-canary"}} {
		var out bytes.Buffer
		err := NewCommand(v1.VersionResponse{}, &out, &out).Run(context.Background(), args)
		var result v1.ErrorResponse
		if err == nil || json.Unmarshal(out.Bytes(), &result) != nil || result.Error.Code != "invalid_arguments" || strings.Contains(out.String(), "private-canary") {
			t.Fatal(err, out.String())
		}
	}
}

func TestVerboseMachineAndRawContracts(t *testing.T) {
	for _, tail := range [][]string{
		{"scene", "list", "--project", "../../examples/native-working-directory"},
		{"scene", "describe", "dev", "--project", "../../examples/native-working-directory"},
		{"version"}, {"contracts"}, {"schema", "manifest"}, {"licenses"}, {"completion", "bash"},
	} {
		for _, machine := range []bool{false, true} {
			// Human finite views deliberately differ; raw/script exceptions do not.
			if !machine && tail[0] != "schema" && tail[0] != "licenses" && tail[0] != "completion" {
				continue
			}
			var baseline []byte
			for _, verbose := range []bool{false, true} {
				var out bytes.Buffer
				args := []string{"backlot"}
				if machine {
					args = append(args, "--json")
				}
				if verbose {
					args = append(args, "-v")
				}
				args = append(args, tail...)
				if err := NewCommand(v1.VersionResponse{}, &out, &out).Run(context.Background(), args); err != nil {
					t.Fatal(args, err)
				}
				if !verbose {
					baseline = append([]byte(nil), out.Bytes()...)
				} else if !bytes.Equal(baseline, out.Bytes()) {
					t.Fatal("verbosity changed contract", args)
				}
			}
		}
	}
}

func TestConciseInstanceRetainsFailuresAndScope(t *testing.T) {
	code := 23
	result := v1.InstanceResponse{Instance: v1.Instance{ID: "full-id", Status: v1.Failed, Operation: v1.Operation{ID: "operation-detail"}, Execution: &v1.ExecutionResult{
		Attempt: "attempt-id", Outcome: v1.Failed, TerminalExitCode: &code, Kept: true, EvidenceExpired: true,
		Failure: "runtime failure", CollectionFailure: "collection failure", CleanupFailure: "cleanup failure",
		Components: []v1.ComponentResult{{Name: "failed-component", Status: "failed", ExitCode: &code}, {Name: "successful-component", Status: "succeeded"}},
		Settlement: &v1.ConsumerSettlement{State: v1.ConsumerUnknown},
	}}, ManifestDrift: true}
	for _, verbose := range []bool{false, true} {
		var out bytes.Buffer
		c := verbosityCommand(t, verbose, false, &out, &out)
		if err := c.Set("state-dir", "/private/state with space"); err != nil {
			t.Fatal(err)
		}
		out.Reset()
		if err := output(c, result, nil); err != nil {
			t.Fatal(err)
		}
		for _, fact := range []string{"full-id", "failed-component", "23", "runtime failure", "collection failure", "cleanup failure", "Kept resources: true", "Evidence expired: true", "Consumers: unknown", "drift", "--state-dir '/private/state with space'"} {
			if !strings.Contains(out.String(), fact) {
				t.Fatal("missing", fact, out.String())
			}
		}
		if strings.Contains(out.String(), "operation-detail") != verbose || strings.Contains(out.String(), "successful-component") != verbose {
			t.Fatal(out.String())
		}
	}
}

func TestConciseReadViewsAndWriteFailures(t *testing.T) {
	for _, value := range []any{
		v1.SceneDescriptionResponse{Project: "project", Scene: v1.SceneSummary{Name: "dev", Lifetime: v1.Persistent}, Prerequisites: v1.Prerequisites{Inputs: []v1.DeclaredInput{{Name: "password"}}}},
		v1.HistoryResponse{InstanceID: "instance", Attempts: []v1.AttemptSummary{{Attempt: "attempt", Status: v1.Failed, EvidenceExpired: true}}, Continuation: "cursor"},
		v1.HistoryPruneResponse{InstanceID: "instance", DryRun: true, Attempts: []v1.PrunedAttempt{{Attempt: "protected-attempt", Protected: true, Protection: "active consumer"}}},
		v1.ConfigurationResponse{Context: "caller", Tools: []v1.ToolCandidate{{Name: "go", Candidate: "go", SourceLayer: "PATH"}}},
		v1.DaemonConfigurationResponse{Context: "daemon", Directory: "/private", LeaseDuration: "1m"},
		v1.ContractsResponse{Context: "installed", Contracts: []v1.ReadContract{{ID: "read", Mode: "finite"}}},
		v1.AttemptResponse{Attempt: v1.Attempt{InstanceID: "instance", Result: v1.ExecutionResult{Attempt: "historical", Failure: "retained failure"}}},
	} {
		var out bytes.Buffer
		c := verbosityCommand(t, false, false, &out, &out)
		out.Reset()
		if err := discoveryOutput(c, value, nil); err != nil || out.Len() == 0 || json.Valid(out.Bytes()) {
			t.Fatal(value, err, out.String())
		}
		c.Writer, c.ErrWriter = failingWriter{}, failingWriter{}
		if err := discoveryOutput(c, value, nil); !errors.Is(err, io.ErrClosedPipe) {
			t.Fatal("lost write failure", value, err)
		}
	}
}

func TestConciseHistoricalEvidenceAndPruneSelection(t *testing.T) {
	var out bytes.Buffer
	c := verbosityCommand(t, false, false, &out, &out)
	if err := c.Set("state-dir", "/private/state with space"); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	result := v1.AttemptResponse{Attempt: v1.Attempt{InstanceID: "instance", Result: v1.ExecutionResult{Attempt: "attempt-A", Outcome: v1.Failed, CleanupFailure: "historical cleanup", Kept: true}}}
	if err := discoveryOutput(c, result, nil); err != nil {
		t.Fatal(err)
	}
	for _, command := range []string{"inspect --state-dir '/private/state with space' --attempt attempt-A instance", "logs --state-dir '/private/state with space' --page --attempt attempt-A instance", "export --state-dir '/private/state with space' --attempt attempt-A instance"} {
		if !strings.Contains(out.String(), command) {
			t.Fatalf("missing pinned evidence command %q: %s", command, out.String())
		}
	}
	if strings.Contains(out.String(), "backlot stop") || strings.Contains(out.String(), "backlot destroy") {
		t.Fatal("historical facts recommended current mutation", out.String())
	}
	out.Reset()
	prune := v1.HistoryPruneResponse{InstanceID: "instance", DryRun: true, Attempts: []v1.PrunedAttempt{{Attempt: "remove-A"}, {Attempt: "keep-B", Protected: true, Protection: "active consumer"}}}
	if err := discoveryOutput(c, prune, nil); err != nil {
		t.Fatal(err)
	}
	for _, identity := range []string{"remove-A", "keep-B", "active consumer"} {
		if !strings.Contains(out.String(), identity) {
			t.Fatal("prune review scope hidden", identity, out.String())
		}
	}
}

func TestVerboseRetainsNDJSONRecords(t *testing.T) {
	for _, emit := range []func(*urfave.Command) error{
		func(c *urfave.Command) error {
			return writeLogRecord(c, v1.LogRecord{InstanceID: "instance", Message: "app\x1b bytes\n"})
		},
		func(c *urfave.Command) error {
			return sceneRecord(c, v1.SceneFollowRecord{Type: "end", Reason: "expired"})
		},
		func(c *urfave.Command) error {
			return attachedRecord(c, v1.AttachedRecord{Type: "gap", Gap: "missing evidence"})
		},
		func(c *urfave.Command) error {
			return stopAllRecord(c, v1.StopAllRecord{Type: "accepted", OperationID: "operation"})
		},
		func(c *urfave.Command) error {
			return infraStopOutput(c, v1.InfraStopRecord{Type: "accepted", OperationID: "operation"})
		},
		func(c *urfave.Command) error {
			return cleanupRecord(c, v1.CleanupRecord{Type: "accepted", OperationID: "operation"})
		},
	} {
		var baseline []byte
		for _, verbose := range []bool{false, true} {
			var out bytes.Buffer
			c := verbosityCommand(t, verbose, true, &out, &out)
			out.Reset()
			if err := emit(c); err != nil {
				t.Fatal(err)
			}
			if !json.Valid(out.Bytes()) {
				t.Fatal(out.String())
			}
			if !verbose {
				baseline = append([]byte(nil), out.Bytes()...)
			} else if !bytes.Equal(baseline, out.Bytes()) {
				t.Fatal("machine record changed", out.String())
			}
		}
	}
}

func TestConciseDoctorAndLastObservedWarnings(t *testing.T) {
	for _, verbose := range []bool{false, true} {
		var out bytes.Buffer
		c := verbosityCommand(t, verbose, false, &out, &out)
		out.Reset()
		doctor := v1.DoctorResponse{Healthy: false, Checks: []v1.DoctorCheck{{Name: "healthy-check", Status: v1.DoctorOK, Message: "success-detail"}, {Name: "failed-check", Status: v1.DoctorFailed, Message: "repair-action"}, {Name: "native_cleanup", Context: "bounded-component", Status: v1.DoctorOK, Message: "Observed empty; unseen descendants may remain"}}, Paths: []v1.DoctorPath{{Name: "healthy-path", Path: "/present", State: "present"}, {Name: "missing-path", Path: "/missing", State: "missing"}}}
		if err := output(c, doctor, nil); err != nil {
			t.Fatal(err)
		}
		for _, text := range []string{"healthy=false", "failed-check", "repair-action", "missing-path", "native_cleanup", "bounded-component", "Observed empty; unseen descendants may remain"} {
			if !strings.Contains(out.String(), text) {
				t.Fatal(text, out.String())
			}
		}
		if strings.Contains(out.String(), "success-detail") != verbose || strings.Contains(out.String(), "healthy-path") != verbose {
			t.Fatal(out.String())
		}
		out.Reset()
		response := lastObserved(v1.InstanceResponse{Instance: v1.Instance{ID: "instance", Status: v1.Starting, Execution: &v1.ExecutionResult{Attempt: "attempt", Components: []v1.ComponentResult{{Name: "uncertain", Status: "unknown"}}}}, ManifestDrift: true, ConfigDrift: true}, io.ErrUnexpectedEOF)
		if err := output(c, response, nil); err != nil {
			t.Fatal(err)
		}
		for _, text := range []string{"Last observed", "unknown", "uncertain", "drift", "inspect"} {
			if !strings.Contains(out.String(), text) {
				t.Fatal(text, out.String())
			}
		}
	}
}

func TestVerboseFiniteResultIsolationAndLogPages(t *testing.T) {
	page := v1.LogPageResponse{InstanceID: "instance", Records: []v1.LogRecord{{InstanceID: "instance", Message: "app-log"}}, Continuation: "cursor", More: true, HistoricalCollection: "unknown", Gaps: []v1.EvidenceGap{{Code: "source_changed", Detail: "evidence missing"}}}
	for _, machine := range []bool{false, true} {
		var baseline []byte
		for _, verbose := range []bool{false, true} {
			var out bytes.Buffer
			c := verbosityCommand(t, verbose, machine, &out, &out)
			out.Reset()
			if err := discoveryOutput(c, page, nil); err != nil {
				t.Fatal(err)
			}
			if !verbose {
				baseline = append([]byte(nil), out.Bytes()...)
			} else if !bytes.Equal(baseline, out.Bytes()) {
				t.Fatal("log page changed with verbose", out.String())
			}
			if !machine {
				for _, text := range []string{"app-log", "evidence missing", "unknown", "cursor"} {
					if !strings.Contains(out.String(), text) {
						t.Fatal(text, out.String())
					}
				}
			}
		}
	}
	var baseline []byte
	for _, verbose := range []bool{false, true} {
		var out bytes.Buffer
		c := verbosityCommand(t, verbose, true, &out, &out)
		out.Reset()
		response := lastObserved(v1.InstanceResponse{Instance: v1.Instance{ID: "instance", Status: v1.Failed}}, io.ErrUnexpectedEOF)
		if err := output(c, response, nil); err != nil {
			t.Fatal(err)
		}
		if !json.Valid(out.Bytes()) {
			t.Fatal(out.String())
		}
		if !verbose {
			baseline = append([]byte(nil), out.Bytes()...)
		} else if !bytes.Equal(baseline, out.Bytes()) {
			t.Fatal("finite JSON changed", out.String())
		}
	}
}

func TestConciseConfigurationEscapesFieldBoundaries(t *testing.T) {
	var out bytes.Buffer
	c := verbosityCommand(t, false, false, &out, &out)
	out.Reset()
	field := "first\nsecond\x1b[2J"
	if err := discoveryOutput(c, v1.ConfigurationResponse{ManifestPath: field, Tools: []v1.ToolCandidate{{Name: "tool", Candidate: field, SourcePath: field}}}, nil); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "first\nsecond") || strings.ContainsRune(out.String(), '\x1b') || !strings.Contains(out.String(), `first\nsecond`) {
		t.Fatal(out.String())
	}
}
