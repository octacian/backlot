package cli

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"

	v1 "github.com/octacian/backlot/api/v1"
)

func TestTableFitBoundaryAndCompleteFallback(t *testing.T) {
	headers := []string{"ID", "State"}
	rows := [][]humanSpan{{hID("abcd"), hStatus("ready")}}
	// Four ID cells, two separating spaces, five state cells.
	fitted := layoutTable(false, 11, headers, rows)
	if fitted != "ID    State\nabcd  ready\n" {
		t.Fatal(fitted)
	}
	for _, width := range []int{10, 0} {
		got := layoutTable(false, width, headers, rows)
		if !strings.Contains(got, "ID: abcd") || !strings.Contains(got, "State: ready") {
			t.Fatal(width, got)
		}
	}
	// Re-evaluation after resize never retains padding or a prior layout choice.
	if got := layoutTable(false, 11, headers, rows); got != fitted {
		t.Fatal(got)
	}
	long := strings.Repeat("full-identity/", 40)
	failure := "failure 日本語 e\u0301; recover with the complete command"
	got := layoutTable(false, 20, headers, [][]humanSpan{{hID(long), hFailure(failure)}})
	if !strings.Contains(got, long) || !strings.Contains(got, failure) {
		t.Fatal(got)
	}
	// Escaped controls occupy visible cells, not the original one-byte input.
	safe := layoutTable(false, 6, []string{"A", "B"}, [][]humanSpan{{plain("\x1b"), plain("x")}})
	if strings.ContainsRune(safe, '\x1b') || !strings.Contains(safe, `A: \x1b`) {
		t.Fatal(safe)
	}
}

func TestLayoutOwnsFieldBoundaries(t *testing.T) {
	attack := "first\nforged:\r\x1b]8;;bad\a\u009b2J\u202e\xff"
	escaped := terminalText(attack)
	for name, render := range map[string]func(bool) string{
		"table":  func(color bool) string { return layoutTable(color, 0, []string{"Field"}, [][]humanSpan{{hID(attack)}}) },
		"fields": func(color bool) string { return layoutFields(color, []humanField{{"Field", hID(attack)}}) },
		"list":   func(color bool) string { return layoutList(color, "Values", []string{attack}) },
		"block":  func(color bool) string { return layoutBlock(color, hLabel("Code"), []humanSpan{hCommand(attack)}) },
	} {
		t.Run(name, func(t *testing.T) {
			plain := render(false)
			if !strings.Contains(plain, escaped) || strings.ContainsAny(plain, "\r\x1b\a") || strings.Contains(plain, "\nforged:") {
				t.Fatal(plain)
			}
			styled := render(true)
			if !strings.Contains(styled, escaped) || strings.Contains(styled, "\x1b]8") {
				t.Fatal(styled)
			}
		})
	}
	if got := layoutList(false, "Names", []string{"one", "two"}); got != "Names:\n  - one\n  - two\n" {
		t.Fatal(got)
	}
	for _, got := range []string{layoutTable(false, 80, []string{"Components"}, nil), layoutList(false, "Names", nil), layoutBlock(false, hLabel("Config"), nil)} {
		if !strings.Contains(strings.ToLower(got), "none") {
			t.Fatal(got)
		}
	}
}

func TestLayoutWriterErrorsAndPlainDestinations(t *testing.T) {
	t.Setenv("TERM", "xterm")
	var out bytes.Buffer
	w := humanWriter{writer: &out, color: true}
	if terminalWidth(w) != 0 {
		t.Fatal("buffer acquired terminal width")
	}
	rows := [][]humanSpan{{hID("complete-id"), hStatus("failed")}}
	if err := summaryTable(w, []string{"ID", "State"}, rows); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "ID") || !strings.Contains(out.String(), ": ") || !strings.Contains(out.String(), "\x1b[") {
		t.Fatal(out.String())
	}
	t.Setenv("TERM", "dumb")
	if terminalWidth(w) != 0 {
		t.Fatal("dumb terminal acquired layout capabilities")
	}
	for _, writer := range []io.Writer{failingWriter{}, shortLayoutWriter{}} {
		expected := io.ErrClosedPipe
		if _, ok := writer.(shortLayoutWriter); ok {
			expected = io.ErrShortWrite
		}
		for _, emit := range []func(io.Writer) error{
			func(w io.Writer) error { return summaryTable(w, []string{"ID", "State"}, rows) },
			func(w io.Writer) error { return humanFields(w, humanField{"ID", hID("complete-id")}) },
			func(w io.Writer) error { return humanList(w, "Names", []string{"one"}) },
			func(w io.Writer) error { return humanBlock(w, hLabel("Code"), hCommand("backlot inspect full-id")) },
		} {
			if err := emit(writer); !errors.Is(err, expected) {
				t.Fatal(err)
			}
		}
	}
}

type shortLayoutWriter struct{}

func (shortLayoutWriter) Write(p []byte) (int, error) { return len(p) - 1, nil }

func TestTypedVerboseDiscoveryPreservesMaterialFacts(t *testing.T) {
	for _, value := range []any{
		v1.SceneDescriptionResponse{Project: "project", Scene: v1.SceneSummary{Name: "dev"}, Components: []v1.DeclaredComponent{{Name: "app", Runtime: v1.Native, Kind: v1.Service, Resources: []string{"data"}}}, Outputs: map[string]v1.Output{"reports": {Path: "reports", ConcurrencyGroup: "one", EmptyBeforeExecution: true}}, Prerequisites: v1.Prerequisites{Inputs: []v1.DeclaredInput{{Name: "password", Secret: true}}}},
		v1.ConfigurationResponse{Context: "prospective caller", Docker: &v1.DockerConfig{Endpoint: "unix:///private/docker.sock", PublishAddress: "0.0.0.0"}, Caddy: &v1.CaddyConfig{Mode: "managed", HTTPSBindAddress: "127.0.0.1"}, DeclaredStorage: &v1.StorageConfig{Directory: "/private/storage"}},
		v1.DaemonConfigurationResponse{Context: "active daemon", DaemonGeneration: "full-generation", Socket: "/private/socket"},
		v1.ContractsResponse{Context: "installed", Executable: &v1.VersionResponse{Version: "dev", Commit: "full-commit", BuildTime: "source-time"}},
		v1.HistoryResponse{Attempts: []v1.AttemptSummary{{Attempt: "attempt", Provenance: "historical", Sequence: 4}}},
		v1.HistoryPruneResponse{DryRun: true, Attempts: []v1.PrunedAttempt{{Attempt: "protected", Protected: true, Protection: "live consumer", Reasons: []string{"age limit"}, Bytes: 4096}}},
		v1.AttemptResponse{Attempt: v1.Attempt{Provenance: "historical", Source: v1.ExportSource{Project: "old-project", GitHead: "old-git"}, Result: v1.ExecutionResult{Attempt: "exact-attempt", CleanupFailure: "historical uncertainty", Ports: map[string]int{"http": 4321}, Artifacts: []v1.ArtifactRecord{{Path: "retained-report"}}, Fixtures: []v1.FixtureRecord{{Name: "password", Sensitive: true, Value: "must-stay-private"}}}}},
	} {
		var out bytes.Buffer
		c := verbosityCommand(t, true, false, &out, &out)
		out.Reset()
		if err := discoveryOutput(c, value, nil); err != nil {
			t.Fatal(err)
		}
		if strings.HasPrefix(strings.TrimSpace(out.String()), "{") {
			t.Fatal(out.String())
		}
		var facts []string
		switch value.(type) {
		case v1.SceneDescriptionResponse:
			facts = []string{"Empty before execution (destructive)", "true", "password", "not checked", "reports", "data"}
		case v1.ConfigurationResponse:
			facts = []string{"prospective caller", "unix:///private/docker.sock", "0.0.0.0", "127.0.0.1", "/private/storage", "Prospective defaults"}
		case v1.DaemonConfigurationResponse:
			facts = []string{"active daemon", "full-generation", "/private/socket"}
		case v1.ContractsResponse:
			facts = []string{"full-commit", "source-time"}
		case v1.HistoryResponse:
			facts = []string{"historical", "4"}
		case v1.HistoryPruneResponse:
			facts = []string{"protected", "live consumer", "age limit", "4096", "dry-run=true"}
		case v1.AttemptResponse:
			facts = []string{"historical uncertainty", "exact-attempt", "old-project", "old-git", "4321", "retained-report", "[redacted]"}
		}
		if strings.Contains(out.String(), "must-stay-private") {
			t.Fatal("historical presentation broadened secret disclosure")
		}
		for _, fact := range facts {
			if !strings.Contains(out.String(), fact) {
				t.Fatal("missing", fact, out.String())
			}
		}
	}
}
