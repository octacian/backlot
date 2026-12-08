package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
	"sync"
	"testing"

	v1 "github.com/octacian/backlot/api/v1"
)

func TestHumanSemanticRolesAndSafeFields(t *testing.T) {
	spans := []humanSpan{hLabel("Label"), {Text: "prose /path"}, hURL("https://example.test"), hCommand("backlot inspect id"), hID("opaque-id"), hStatus(v1.Starting), hStatus(v1.Succeeded), hWarning("Warning:"), hFailure("cleanup failed")}
	codes := []string{"1", "", "4;36", "1;36", "35", "36", "32", "33", "31"}
	for i, span := range spans {
		want := span.Text
		if codes[i] != "" {
			want = "\x1b[" + codes[i] + "m" + span.Text + "\x1b[0m"
		}
		if got := formatHuman(true, "%s", span); got != want {
			t.Errorf("role %d: %q, want %q", span.Role, got, want)
		}
	}
	hostile := "ready\nWarning:\r\x1b]8;;https://bad\a\x1b[2J\u202e\xff"
	styled := formatHuman(true, "%s\n%s\n", hLabel(hostile), hostile)
	plain := formatHuman(false, "%s\n%s\n", hLabel(hostile), hostile)
	ansi := regexp.MustCompile(`\x1b\[[0-9;]*m`)
	if ansi.ReplaceAllString(styled, "") != plain || strings.Count(plain, "\n") != 2 || strings.ContainsAny(plain, "\x1b\r\a\u202e") || !strings.Contains(plain, `\xff`) {
		t.Fatal(styled, plain)
	}
	if got := formatHuman(true, "%s", "Instance opaque-id: failed"); got != "Instance opaque-id: failed" {
		t.Fatal("prose acquired semantics", got)
	}
	if got := formatHuman(true, "%s", hStatus("new_unknown_enum")); got != "new_unknown_enum" {
		t.Fatal(got)
	}
}

func TestHumanDestinationsAndWrapping(t *testing.T) {
	pipe, write, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = pipe.Close(); _ = write.Close() }()
	for _, tc := range []struct {
		mode, noColor, term string
		color               bool
	}{
		{"auto", "", "xterm", false}, {"auto", "1", "xterm", false}, {"auto", "", "dumb", false}, {"always", "1", "dumb", true}, {"never", "", "xterm", false},
	} {
		t.Run(tc.mode+tc.noColor+tc.term, func(t *testing.T) {
			t.Setenv("NO_COLOR", tc.noColor)
			t.Setenv("TERM", tc.term)
			var out, errout bytes.Buffer
			c := NewCommand(v1.VersionResponse{}, &out, &errout)
			if err := c.Run(context.Background(), []string{"backlot", "--color=" + tc.mode, "version"}); err != nil {
				t.Fatal(err)
			}
			var mu sync.Mutex
			w := humanOutputWriter(c, lifecycleWriter{mu: &mu, writer: write})
			if humanColor(w) != tc.color || humanColor(humanOutputWriter(c, &out)) != tc.color {
				t.Fatal("destination policy lost through wrappers")
			}
			if err := WriteDiagnostic(c, errors.New("diagnostic")); err != nil {
				t.Fatal(err)
			}
			if strings.Contains(out.String(), "\x1b") != tc.color || strings.Contains(errout.String(), "\x1b") != tc.color {
				t.Fatal(out.String(), errout.String())
			}
		})
	}
}

func TestHumanIndependentOutcomesAndRecordSerialization(t *testing.T) {
	var out bytes.Buffer
	var mu sync.Mutex
	w := lifecycleWriter{mu: &mu, writer: humanWriter{writer: &out, color: true}}
	zero := 0
	if err := outcomeOutput(w, &zero, nil, "", "", "cleanup failed"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "\x1b[32m0\x1b[0m") || !strings.Contains(out.String(), "\x1b[31mcleanup failed\x1b[0m") {
		t.Fatal(out.String())
	}
	out.Reset()
	var writers sync.WaitGroup
	for i := 0; i < 8; i++ {
		writers.Go(func() {
			for j := 0; j < 20; j++ {
				if _, err := humanPrintf(w, "%s %s\n", hID("id"), hWarning("unknown")); err != nil {
					t.Error(err)
				}
			}
		})
	}
	writers.Wait()
	want := "\x1b[35mid\x1b[0m \x1b[33munknown\x1b[0m\n"
	if out.String() != strings.Repeat(want, 160) {
		t.Fatal("records interleaved")
	}
}

type shortHumanWriter struct{}

func (shortHumanWriter) Write(p []byte) (int, error) { return len(p) / 2, nil }
func TestHumanWriteFailures(t *testing.T) {
	if _, err := humanPrintf(humanWriter{writer: shortHumanWriter{}, color: true}, "%s\n", hID("id")); !errors.Is(err, io.ErrShortWrite) {
		t.Fatal(err)
	}
	if err := summaryTable(humanWriter{writer: shortHumanWriter{}}, []string{"ID"}, [][]humanSpan{{hID("id")}}); !errors.Is(err, io.ErrShortWrite) {
		t.Fatal(err)
	}
	var out bytes.Buffer
	c := NewCommand(v1.VersionResponse{}, &out, shortHumanWriter{})
	if err := WriteDiagnostic(c, io.ErrClosedPipe); !errors.Is(err, io.ErrShortWrite) {
		t.Fatal(err)
	}
	cause := fmt.Errorf("unsafe\x1b[2J: %w", io.ErrClosedPipe)
	if !errors.Is(humanError{cause}, io.ErrClosedPipe) {
		t.Fatal("classification lost")
	}
}

func TestHumanStylingLeavesMachineAndRawBytes(t *testing.T) {
	for _, args := range [][]string{{"--json", "version"}, {"schema", "manifest"}, {"licenses"}, {"completion", "bash"}} {
		var previous string
		for _, mode := range []string{"never", "always"} {
			var out, errout bytes.Buffer
			c := NewCommand(v1.VersionResponse{}, &out, &errout)
			if err := c.Run(context.Background(), append([]string{"backlot", "--color=" + mode}, args...)); err != nil {
				t.Fatal(err)
			}
			if mode == "never" {
				previous = out.String()
			} else if out.String() != previous {
				t.Fatalf("changed bytes for %v", args)
			}
		}
	}
	for _, machine := range []bool{false, true} {
		var previous string
		for _, mode := range []string{"never", "always"} {
			var out bytes.Buffer
			c := NewCommand(v1.VersionResponse{}, &out, &out)
			args := []string{"backlot", "--color=" + mode}
			if machine {
				args = append(args, "--json")
			}
			args = append(args, "version")
			if err := c.Run(context.Background(), args); err != nil {
				t.Fatal(err)
			}
			out.Reset()
			record := v1.LogRecord{InstanceID: "id", Attempt: "attempt", Component: "component", Message: "failed\x1b[2J\nsecond"}
			c.Writer = humanOutputWriter(c, c.Writer)
			if machine {
				c.Writer = &out
			}
			if err := writeLogRecord(c, record); err != nil {
				t.Fatal(err)
			}
			got := out.String()
			if mode == "never" {
				previous = got
			} else {
				if machine && got != previous {
					t.Fatal("changed NDJSON bytes")
				}
				if !machine && (!strings.Contains(got, "\x1b[35mid\x1b[0m") || strings.Contains(got, "\x1b[31mfailed")) {
					t.Fatal("log payload acquired severity", got)
				}
			}
		}
	}
}

func TestHumanHelpUsesSharedLabels(t *testing.T) {
	for _, args := range [][]string{{}, {"--help"}, {"scene"}, {"scene", "--help"}, {"version", "--help"}, {"completion", "--help"}, {"completion", "bash", "--help"}, {"help", "scene"}} {
		var plain string
		for _, mode := range []string{"never", "always"} {
			var out bytes.Buffer
			c := NewCommand(v1.VersionResponse{}, &out, &out)
			if err := c.Run(context.Background(), append([]string{"backlot", "--color=" + mode}, args...)); err != nil {
				t.Fatal(err)
			}
			got := out.String()
			if mode == "never" {
				plain = got
			} else if !strings.Contains(got, "\x1b[1mNAME:\x1b[0m") || regexp.MustCompile(`\x1b\[[0-9;]*m`).ReplaceAllString(got, "") != plain {
				t.Fatal(args, got)
			}
		}
	}
}

func TestHumanSetupPreservesMachineUnicode(t *testing.T) {
	var out bytes.Buffer
	c := NewCommand(v1.VersionResponse{}, &out, &out)
	if err := c.Run(context.Background(), []string{"backlot", "--json", "--color=always", "version"}); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	result := v1.ProjectSetupResponse{PrivatePath: "/path/\u202evalue"}
	if err := setupOutput(c, result); err != nil {
		t.Fatal(err)
	}
	var expected bytes.Buffer
	if err := json.NewEncoder(&expected).Encode(result); err != nil {
		t.Fatal(err)
	}
	if out.String() != expected.String() {
		t.Fatal("machine setup bytes changed", out.String())
	}
}
