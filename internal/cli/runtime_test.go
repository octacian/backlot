package cli

import (
	"bytes"
	"context"
	v1 "github.com/octacian/backlot/api/v1"
	"strings"
	"testing"
)

func TestRuntimeRejectsInapplicableOptions(t *testing.T) {
	for _, args := range [][]string{{"backlot", "run", "dev", "--job-timeout"}, {"backlot", "run", "dev", "--unknown"}, {"backlot", "restart", "id", "--", "extra"}, {"backlot", "restart", "id", "--attached"}, {"backlot", "reset", "id", "--attached"}, {"backlot", "run", "dev", "--attached", "--keep-on-failure"}, {"backlot", "run", "dev", "--attached", "--", "arg"}} {
		var stdout, stderr bytes.Buffer
		command := NewCommand(v1.VersionResponse{APIVersion: v1.Version}, &stdout, &stderr)
		if err := command.Run(context.Background(), args); err == nil {
			t.Fatal("invalid runtime args accepted", args)
		}
	}
	var stdout, stderr bytes.Buffer
	command := NewCommand(v1.VersionResponse{APIVersion: v1.Version}, &stdout, &stderr)
	err := command.Run(context.Background(), []string{"backlot", "run", "dev", "--json", "--state-dir", "/nonexistent-backlot-native-fixture", "--", "--json", "focus"})
	if err == nil || !strings.Contains(stdout.String(), `"api_version":"v1"`) {
		t.Fatal("runtime parser lost JSON flag or interpreted forwarded flag", stdout.String(), err)
	}
}

func TestForceUnsupportedActions(t *testing.T) {
	for _, action := range []string{"run", "restart", "reset", "shared list", "shared inspect", "shared start", "shared stop", "shared restart"} {
		var stdout, stderr bytes.Buffer
		command := NewCommand(v1.VersionResponse{APIVersion: v1.Version}, &stdout, &stderr)
		args := append([]string{"backlot"}, strings.Fields(action)...)
		args = append(args, "--force")
		err := command.Run(context.Background(), args)
		if err == nil || !strings.Contains(err.Error(), "unknown option") {
			t.Fatal("unsupported action accepted force", action, err)
		}
	}
}

func TestImageChangeOnlyOnRestart(t *testing.T) {
	for _, action := range []string{"run", "reset"} {
		var stdout, stderr bytes.Buffer
		command := NewCommand(v1.VersionResponse{APIVersion: v1.Version}, &stdout, &stderr)
		err := command.Run(context.Background(), []string{"backlot", action, "target", "--allow-image-change"})
		if err == nil || !strings.Contains(err.Error(), "unknown option") {
			t.Fatal("accepted unsupported image override", action, err)
		}
	}
	var stdout, stderr bytes.Buffer
	command := NewCommand(v1.VersionResponse{APIVersion: v1.Version}, &stdout, &stderr)
	err := command.Run(context.Background(), []string{"backlot", "restart", "target", "--allow-image-change", "--json", "--state-dir", "/nonexistent-backlot-image-fixture"})
	if err == nil || strings.Contains(err.Error(), "unknown option") || !strings.Contains(stdout.String(), `"api_version":"v1"`) {
		t.Fatal("restart parser rejected flag or lost JSON", err, stdout.String())
	}
}

func TestUnknownCreateAcknowledgementOnlyExactDestroy(t *testing.T) {
	for _, action := range []string{"stop", "scene destroy", "checkout destroy", "orphan cleanup"} {
		var stdout, stderr bytes.Buffer
		command := NewCommand(v1.VersionResponse{APIVersion: v1.Version}, &stdout, &stderr)
		args := append([]string{"backlot"}, strings.Fields(action)...)
		args = append(args, "--acknowledge-unknown-container-creates")
		if err := command.Run(context.Background(), args); err == nil || !strings.Contains(err.Error(), "unknown option") {
			t.Fatal("unsupported acknowledgement accepted", action, err)
		}
	}
}

func TestNativeSurvivorAcknowledgementOnlyDestructiveActions(t *testing.T) {
	for _, action := range []string{"run", "restart", "stop", "scene start", "scene restart", "scene stop", "checkout destroy", "orphan cleanup"} {
		var stdout, stderr bytes.Buffer
		command := NewCommand(v1.VersionResponse{APIVersion: v1.Version}, &stdout, &stderr)
		args := append([]string{"backlot"}, strings.Fields(action)...)
		args = append(args, "--acknowledge-native-survivors")
		if err := command.Run(context.Background(), args); err == nil || !strings.Contains(err.Error(), "unknown option") {
			t.Fatal("unsupported native acknowledgement accepted", action, err)
		}
	}
}
