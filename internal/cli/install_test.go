//go:build darwin || linux

package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	v1 "github.com/octacian/backlot/api/v1"
	"github.com/octacian/backlot/internal/native"
	"os/exec"
	"testing"
)

func TestInstallCountsAndFraming(t *testing.T) {
	pages := []v1.ActivityResponse{{PreparingAdmissions: 2, Entries: []v1.ActivityEntry{
		{Owner: "running", Settlement: &v1.ConsumerSettlement{State: v1.ConsumerUnsettled}},
		{Kept: true, Settlement: &v1.ConsumerSettlement{State: v1.ConsumerUnsettled}},
		{Settlement: &v1.ConsumerSettlement{State: v1.ConsumerUnknown}},
		{Settlement: &v1.ConsumerSettlement{State: v1.ConsumerSettled}},
		{Status: "running"},
	}}, {PreparingAdmissions: 1}}
	running, unresolved, preparing := installCounts(pages)
	if running != 2 || unresolved != 3 || preparing != 2 {
		t.Fatal(running, unresolved, preparing)
	}
	var out, diagnostic bytes.Buffer
	err := NewCommand(v1.VersionResponse{}, &out, &diagnostic).Run(context.Background(), []string{"backlot", "install-replace", "--stage", "/stage", "--destination", "/dest", "--version", "v0.4.0", "--json"})
	var response v1.ErrorResponse
	if err == nil || json.Unmarshal(out.Bytes(), &response) != nil || response.Error.Code != "invalid_arguments" {
		t.Fatal(err, out.String())
	}
}

func TestInstallerUnknownSettlementTransport(t *testing.T) {
	var out bytes.Buffer
	ordinary := errors.New("ordinary failure")
	if got := installHelperResult(&out, ordinary); got != ordinary || out.Len() != 0 {
		t.Fatal(got, out.String())
	}
	unknown := &native.ChildSettlementError{Err: errors.New("owned observation unavailable")}
	err := installHelperResult(&out, unknown)
	var exit *ExitError
	if !errors.As(err, &exit) || exit.Code != installUnknownExit || !bytes.Contains(out.Bytes(), []byte("settlement unknown")) {
		t.Fatal(err, out.String())
	}
	// Exit 125 has meaning only at the known installer transport boundary. The
	// general child runner leaves arbitrary subprocess failures as exit failures.
	err = upgradeChildWithGrace(context.Background(), []string{"sh", "-c", "exit 125"}, nil, nil, nil, 0)
	var unsettled *native.ChildSettlementError
	var processExit *exec.ExitError
	if errors.As(err, &unsettled) || !errors.As(err, &processExit) || processExit.ExitCode() != 125 {
		t.Fatal(err)
	}
	if !errors.As(installerChildResult(err), &unsettled) {
		t.Fatal("installer status lost unknown state", err)
	}
	if installerChildResult(ordinary) != ordinary {
		t.Fatal("ordinary failure changed")
	}
}
