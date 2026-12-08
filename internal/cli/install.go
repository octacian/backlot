//go:build darwin || linux

package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"syscall"

	v1 "github.com/octacian/backlot/api/v1"
	"github.com/octacian/backlot/internal/daemon"
	"github.com/octacian/backlot/internal/native"
	urfave "github.com/urfave/cli/v3"
	"golang.org/x/term"
)

func installCommand() *urfave.Command {
	return &urfave.Command{Name: "install-replace", ArgsUsage: " ", Usage: "Installer-only verified replacement with selected-state shutdown consent", Description: "Used by install.sh; holds daemon ownership through atomic replacement and leaves the daemon stopped. Requires a verified release, private destination-local stage and terminal consent when running.\nExample: backlot install-replace --stage /private/bin/.stage/backlot --destination /private/bin/backlot --version v0.X.Y", Flags: append(daemonFlags(false), &urfave.BoolFlag{Name: "receipt", Usage: "Record script provenance after verified release installation"}, &urfave.StringFlag{Name: "stage", Usage: "Verified staged release executable (absolute path)", Required: true}, &urfave.StringFlag{Name: "destination", Usage: "Selected executable to replace (absolute path)", Required: true}, &urfave.StringFlag{Name: "version", Usage: "Expected canonical stable release tag", Required: true}), Action: func(ctx context.Context, c *urfave.Command) error {
		if c.Args().Len() != 0 || c.Bool("json") {
			return output(c, nil, &v1.PlanError{Code: "invalid_arguments", Message: "install-replace is a terminal/text helper and takes flags only"})
		}
		directory, err := directory(c)
		if err != nil {
			return err
		}
		ctx, cancel := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
		defer cancel()
		return installHelperResult(c.ErrWriter, daemon.Install(ctx, daemon.InstallOptions{Directory: directory, Stage: c.String("stage"), Destination: c.String("destination"), Version: c.String("version"), Receipt: c.Bool("receipt"), Consent: installConsent(ctx, c)}))
	}}
}

// installUnknownExit is private transport through install.sh, not a general
// interpretation of arbitrary child exit codes.
const installUnknownExit = 125

func installHelperResult(stderr io.Writer, err error) error {
	var unsettled *native.ChildSettlementError
	if errors.As(err, &unsettled) {
		_, writeErr := fmt.Fprintln(stderr, err)
		return errors.Join(&ExitError{Code: installUnknownExit}, writeErr)
	}
	return err
}

func installerChildResult(err error) error {
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == installUnknownExit {
		return &native.ChildSettlementError{Err: err}
	}
	return err
}

func installConsent(ctx context.Context, c *urfave.Command) func([]v1.ActivityResponse) error {
	return func(pages []v1.ActivityResponse) error {
		// Canonical tty reads must not block past the reader's cancellation check.
		tty, err := os.OpenFile("/dev/tty", os.O_RDWR|syscall.O_NONBLOCK, 0)
		if err != nil {
			return fmt.Errorf("shutdown requires a controlling terminal; installation cancelled")
		}
		defer func() { _ = tty.Close() }()
		if !term.IsTerminal(int(tty.Fd())) {
			return fmt.Errorf("shutdown requires a terminal")
		}
		reader := bufio.NewReader(terminalInput{ctx: ctx, fd: int(tty.Fd())})
		running, unresolved, preparing := installCounts(pages)
		if _, err := humanPrintf(humanOutputWriter(c, tty), "%s selected daemon is running; %d running/kept instances; %d unsettled/unknown workloads; up to %d preparing admissions observed. Shutdown stops its resources. Counts are changing observations.\n", hWarning("Warning:"), running, unresolved, preparing); err != nil {
			return err
		}
		choices := "y/n/l"
		for {
			if _, err := humanPrintf(humanOutputWriter(c, tty), "%s [%s] ", hLabel("Stop daemon and install?"), choices); err != nil {
				return err
			}
			answer, err := reader.ReadString('\n')
			if err != nil {
				return err
			}
			switch strings.ToLower(strings.TrimSpace(answer)) {
			case "y":
				return nil
			case "n":
				return fmt.Errorf("installation cancelled")
			case "l":
				if choices == "y/n/l" {
					for _, page := range pages {
						detail := *c
						detail.Writer = humanOutputWriter(c, tty)
						// authz: l retains the installer's full consent-review exception.
						detail.Name = "install-replace"
						if err := activityOutput(&detail, page); err != nil {
							return err
						}
					}
					choices = "y/n"
				}
			}
		}
	}
}

func installCounts(pages []v1.ActivityResponse) (running, unresolved, preparing int) {
	for _, page := range pages {
		preparing = max(preparing, page.PreparingAdmissions)
		for _, entry := range page.Entries {
			if entry.Settlement == nil {
				continue
			}
			if entry.Owner == "running" || entry.Kept {
				running++
			}
			if entry.Settlement.State != v1.ConsumerSettled {
				unresolved++
			}
		}
	}
	return running, unresolved, preparing
}
