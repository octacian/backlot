package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"
	"testing"

	apiv1 "github.com/octacian/backlot/api/v1"
)

func TestVersionJSONUsesSharedContract(t *testing.T) {
	t.Setenv("BACKLOT_NO_UPDATE_CHECK", "1")
	var stdout, stderr bytes.Buffer
	want := apiv1.VersionResponse{StateVersion: apiv1.StateVersion, Version: "0.1.0", APIVersion: apiv1.Version, Commit: "abc123"}
	command := NewCommand(want, &stdout, &stderr)
	if err := command.Run(context.Background(), []string{"backlot", "version", "--json"}); err != nil {
		t.Fatal(err)
	}
	var got apiv1.VersionResponse
	decoder := json.NewDecoder(&stdout)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&got); err != nil {
		t.Fatal(err)
	}
	if got.Release == nil || got.Release.Status != "disabled" || got.Installation == nil || got.Installation.Method != "unknown" {
		t.Fatalf("missing caller observations: %+v", got)
	}
	got.Release, got.Installation = nil, nil
	if got != want || stderr.Len() != 0 {
		t.Fatalf("response=%+v, stderr=%q", got, stderr.String())
	}
	if err := decoder.Decode(&got); !errors.Is(err, io.EOF) {
		t.Fatalf("expected one JSON result, got %v", err)
	}
}

func TestRejectsUnsupportedCommandsAndArguments(t *testing.T) {
	for _, args := range [][]string{
		{"backlot", "run", "preview"},
		{"backlot", "version", "extra"},
		{"backlot", "licenses", "extra"},
		{"backlot", "version", "--unsupported"},
	} {
		t.Run(strings.Join(args[1:], "/"), func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			if err := NewCommand(apiv1.VersionResponse{}, &stdout, &stderr).Run(context.Background(), args); err == nil {
				t.Fatal("invalid invocation reported success")
			}
		})
	}
}

func TestOutputFailureIsReturned(t *testing.T) {
	command := NewCommand(apiv1.VersionResponse{}, failingWriter{}, io.Discard)
	if err := command.Run(context.Background(), []string{"backlot", "version", "--json"}); !errors.Is(err, io.ErrClosedPipe) {
		t.Fatalf("expected output error, got %v", err)
	}
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

func TestLicensesIncludesCanonicalText(t *testing.T) {
	license, err := os.ReadFile("../../LICENSE")
	if err != nil {
		t.Fatal(err)
	}
	notices, err := os.ReadFile("../../THIRD_PARTY_NOTICES.md")
	if err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	if err := NewCommand(apiv1.VersionResponse{}, &stdout, &stderr).Run(context.Background(), []string{"backlot", "licenses"}); err != nil {
		t.Fatal(err)
	}
	if want := string(license) + "\n" + string(notices); stdout.String() != want || stderr.Len() != 0 {
		t.Fatal("licenses output differs from canonical attribution")
	}
}

func TestLicensesReturnsOutputFailure(t *testing.T) {
	command := NewCommand(apiv1.VersionResponse{}, failingWriter{}, io.Discard)
	if err := command.Run(context.Background(), []string{"backlot", "licenses"}); !errors.Is(err, io.ErrClosedPipe) {
		t.Fatalf("expected output error, got %v", err)
	}
}
