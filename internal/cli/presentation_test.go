package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"

	v1 "github.com/octacian/backlot/api/v1"
	urfave "github.com/urfave/cli/v3"
)

func TestPresentationModesAndMachineIsolation(t *testing.T) {
	for _, tc := range []struct {
		mode    string
		noColor string
		ansi    bool
	}{{"auto", "", false}, {"always", "1", true}, {"never", "", false}, {"auto", "1", false}} {
		t.Run(tc.mode+tc.noColor, func(t *testing.T) {
			t.Setenv("NO_COLOR", tc.noColor)
			for _, machine := range []bool{false, true} {
				var out, errout bytes.Buffer
				c := NewCommand(v1.VersionResponse{}, &out, &errout)
				args := []string{"backlot", "--color", tc.mode}
				if machine {
					args = append(args, "--json")
				}
				args = append(args, "version")
				if err := c.Run(context.Background(), args); err != nil {
					t.Fatal(err)
				}
				if machine && (!json.Valid(out.Bytes()) || strings.Contains(out.String(), "\x1b")) {
					t.Fatal(out.String())
				}
				// Exercise the styled result path with the same parsed global flags.
				out.Reset()
				if err := output(c, v1.InstanceResponse{Instance: v1.Instance{ID: "full-id", Status: v1.Failed}}, nil); err != nil {
					t.Fatal(err)
				}
				if got := strings.Contains(out.String(), "\x1b"); got != (tc.ansi && !machine) {
					t.Fatal(out.String())
				}
			}
		})
	}
}

func TestSafeHumanLogsPreserveStructuredBytes(t *testing.T) {
	record := v1.LogRecord{InstanceID: "id", Component: "app\x1b]bad", Message: "first\r\x1b[2J\nsecond\xff"}
	var out bytes.Buffer
	c := &urfave.Command{Writer: &out}
	if err := writeLogRecord(c, record); err != nil {
		t.Fatal(err)
	}
	if strings.ContainsAny(out.String(), "\x1b\r") || strings.Count(out.String(), "app") != 2 || !strings.Contains(out.String(), `\xff`) {
		t.Fatal(out.String())
	}
	out.Reset()
	record.Message = ""
	record.Data = "AP8b"
	if err := writeLogRecord(c, record); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "binary 3 bytes; base64 AP8b") {
		t.Fatal(out.String())
	}
	var raw bytes.Buffer
	root := NewCommand(v1.VersionResponse{}, &raw, &raw)
	if err := root.Run(context.Background(), []string{"backlot", "--json", "version"}); err != nil {
		t.Fatal(err)
	}
	raw.Reset()
	if err := writeLogRecord(root, record); err != nil {
		t.Fatal(err)
	}
	var decoded v1.LogRecord
	if err := json.Unmarshal(raw.Bytes(), &decoded); err != nil || decoded != record {
		t.Fatal(decoded, err)
	}
}

func TestSummaryKeepsFullIdentityAndFailure(t *testing.T) {
	var out bytes.Buffer
	identity := strings.Repeat("a", 64)
	failure := "failed 日本語 " + strings.Repeat("detail", 30)
	if err := summaryTable(humanWriter{writer: &out}, []string{"ID", "STATUS"}, [][]humanSpan{{hID(identity), hFailure(failure)}}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "ID: "+identity) || !strings.Contains(out.String(), failure) {
		t.Fatal(out.String())
	}
}

func TestCompletionAndInvalidColor(t *testing.T) {
	var out, errout bytes.Buffer
	c := NewCommand(v1.VersionResponse{}, &out, &errout)
	if err := c.Run(context.Background(), []string{"backlot", "completion", "bash"}); err != nil || !strings.Contains(out.String(), "complete") {
		t.Fatal(err, out.String())
	}
	out.Reset()
	c = NewCommand(v1.VersionResponse{}, &out, &errout)
	if err := c.Run(context.Background(), []string{"backlot", "--json", "--color=secret-invalid", "version"}); err == nil || strings.Contains(out.String(), "secret-invalid") || !json.Valid(out.Bytes()) {
		t.Fatal(err, out.String())
	}
	out.Reset()
	c = NewCommand(v1.VersionResponse{}, &out, &errout)
	if err := c.Run(context.Background(), []string{"backlot", "plan", "--project", "../../examples/native-working-directory", "--generate-shell-completion"}); err != nil || !strings.Contains(out.String(), "dev") {
		t.Fatal(err, out.String())
	}
}

func TestHumanErrorKeepsClassificationWithoutTerminalControls(t *testing.T) {
	var out bytes.Buffer
	c := NewCommand(v1.VersionResponse{}, &out, &out)
	err := c.Run(context.Background(), []string{"backlot", "plan", "dev", "--project", t.TempDir() + "/bad\x1b[2J"})
	if err == nil || strings.Contains(err.Error(), "\x1b") {
		t.Fatal(err)
	}
	cause := fmt.Errorf("unsafe\x1b[2J: %w", io.ErrClosedPipe)
	if !errors.Is(humanError{cause}, io.ErrClosedPipe) {
		t.Fatal("lost classification")
	}
}
