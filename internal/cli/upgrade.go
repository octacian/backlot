//go:build darwin || linux

package cli

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/octacian/backlot"
	v1 "github.com/octacian/backlot/api/v1"
	"github.com/octacian/backlot/internal/daemon"
	"github.com/octacian/backlot/internal/native"
	"github.com/octacian/backlot/internal/update"
	urfave "github.com/urfave/cli/v3"
)

func upgradeCommand(version v1.VersionResponse) *urfave.Command {
	return &urfave.Command{Name: "upgrade", ArgsUsage: " ", Usage: "Upgrade a recognized installation through selected-state maintenance", Description: "Resolve a fresh stable release, disclose commands, then confirm replacement. --yes approves the upgrade only; running-daemon shutdown still requires separate terminal consent. Leaves the daemon stopped. JSON emits a plan and final result as NDJSON and requires --yes.\nExample: backlot upgrade --state-dir /absolute/private/state", Flags: append(daemonFlags(false), &urfave.BoolFlag{Name: "yes", Aliases: []string{"y"}, Usage: "Approve the disclosed upgrade (does not bypass daemon shutdown consent)"}, &urfave.BoolFlag{Name: "skills", Usage: "Opt in to interactive project skill installation from the matching release tag"}), Action: func(ctx context.Context, c *urfave.Command) error {
		if c.Args().Len() != 0 || c.Bool("json") && (!c.Bool("yes") || c.Bool("skills")) {
			return output(c, nil, &v1.PlanError{Code: "invalid_arguments", Message: "upgrade takes flags only; JSON requires --yes and excludes interactive --skills"})
		}
		ctx, cancel := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
		defer cancel()
		return runUpgrade(ctx, c, version, update.Checker{})
	}}
}

func runUpgrade(ctx context.Context, c *urfave.Command, version v1.VersionResponse, checker update.Checker) error {
	binary, err := os.Executable()
	if err != nil {
		return output(c, nil, err)
	}
	return upgradeAt(ctx, c, version, checker, binary)
}

func upgradeAt(ctx context.Context, c *urfave.Command, version v1.VersionResponse, checker update.Checker, binary string) error {
	installation := update.Detect(ctx, binary, version.Version)
	if installation.Method == "unknown" {
		return output(c, nil, &v1.PlanError{Code: "unsupported_installation", Message: installation.Reason + "; follow https://github.com/octacian/backlot/blob/main/docs/operations.md#upgrade-removal-and-compatibility"})
	}
	target, err := checker.Latest(ctx)
	if err != nil {
		return output(c, nil, &v1.PlanError{Code: "release_unavailable", Message: "cannot resolve a fresh stable release; retry explicitly when online"})
	}
	if update.Newer(version.Version, target) {
		return output(c, nil, &v1.PlanError{Code: "downgrade_refused", Message: "latest published release is older than this executable"})
	}
	dir, err := directory(c)
	if err != nil {
		return output(c, nil, err)
	}
	stage, err := os.MkdirTemp(filepath.Dir(binary), ".backlot-upgrade-*")
	if err != nil {
		return output(c, nil, err)
	}
	removeStage := true
	defer func() {
		if removeStage {
			_ = os.RemoveAll(stage)
		}
	}()
	record := v1.UpgradeRecord{APIVersion: v1.Version, Type: "plan", Version: target, Installation: installation, StateDirectory: dir, Skills: "skipped"}
	var command []string
	if installation.Method == "script" {
		script := filepath.Join(stage, "install.sh")
		if err := os.WriteFile(script, []byte(backlot.InstallerScript()), 0600); err != nil {
			return output(c, nil, err)
		}
		command = []string{"sh", script, "--destination", binary, "--state-dir", dir, "--expected-version", target}
		record.Commands = [][]string{command}
	} else {
		command = []string{"go", "install", "github.com/octacian/backlot/cmd/backlot@" + target}
		record.Commands = [][]string{append([]string{"env", "GOBIN=" + stage}, command...)}
	}
	_, npxErr := exec.LookPath("npx")
	if c.Bool("skills") && npxErr == nil {
		record.Commands = append(record.Commands, skillArguments(target))
	}
	if err := upgradeOutput(c, record); err != nil {
		return err
	}
	if !c.Bool("yes") {
		if err := confirmUpgrade(ctx); err != nil {
			return upgradeFailure(c, record, err)
		}
	}
	if !update.Newer(target, version.Version) {
		record.Installed, record.Receipt = true, "not_required"
	} else {
		var environment []string
		if installation.Method == "go" {
			environment = append(os.Environ(), "GOBIN="+stage)
		}
		var childOut, childErr io.Writer
		if installation.Method == "script" && !c.Bool("json") {
			childOut, childErr = c.Writer, c.ErrWriter
		}
		err = upgradeChild(ctx, command, environment, childOut, childErr)
		if err != nil && installation.Method == "script" && c.Bool("json") {
			err = fmt.Errorf("release installer failed; running-daemon shutdown requires separate terminal consent: %w", err)
		}
		if installation.Method == "go" && err == nil {
			staged := filepath.Join(stage, "backlot")
			info, statErr := os.Lstat(staged)
			if statErr != nil {
				err = statErr
			} else if !info.Mode().IsRegular() {
				err = fmt.Errorf("go stage must be a regular executable")
			} else {
				err = os.Chmod(staged, 0755)
			}
		}
		if installation.Method == "go" && err == nil {
			err = daemon.Install(ctx, daemon.InstallOptions{Directory: dir, Stage: filepath.Join(stage, "backlot"), Destination: binary, Version: target, Consent: installConsent(ctx, c)})
		}
		if err != nil {
			var unsettled *upgradeSettlementError
			if errors.As(err, &unsettled) {
				removeStage = false
				err = fmt.Errorf("%w; inputs retained at %s", err, stage)
			}
			// A receipt error follows rename. Inspect only the selected executable,
			// never retry effects or infer successful daemon cleanup from absence.

			if installedVersion(context.WithoutCancel(ctx), binary) == target {
				record.Installed, record.Receipt = true, "not_required"
				if installation.Method == "script" {
					record.Receipt = "failed"
					if update.Detect(context.WithoutCancel(ctx), binary, target).Method == "script" {
						record.Receipt = "written"
					}
				}
				err = fmt.Errorf("binary installed; installation finishing failed; inspect receipt and rerun the official installer if needed: %w", err)
			}
			return upgradeFailure(c, record, err)
		}
		record.Installed, record.Receipt = true, "not_required"
		if installation.Method == "script" {
			record.Receipt = "written"
		}
	}
	if c.Bool("skills") {
		if _, err := exec.LookPath("npx"); err != nil {
			record.Skills = "unavailable"
			if _, err := fmt.Fprintf(c.ErrWriter, "npx is unavailable; install matching skills manually: %q\n", skillArguments(target)); err != nil {
				return err
			}
		} else {
			if err := upgradeChild(ctx, skillArguments(target), nil, c.Writer, c.ErrWriter); err != nil {
				record.Skills = "failed"
				var unsettled *upgradeSettlementError
				if errors.As(err, &unsettled) {
					removeStage = false
					err = fmt.Errorf("%w; inputs retained at %s", err, stage)
				}
				return upgradeFailure(c, record, err)
			}
			record.Skills = "installed"
		}
	}
	record.Type = "result"
	return upgradeOutput(c, record)
}

func installedVersion(ctx context.Context, binary string) string {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, binary, "version", "--json")
	command.Env = append(os.Environ(), "BACKLOT_NO_UPDATE_CHECK=1")
	command.WaitDelay = time.Second
	var capture limitedUpgradeOutput
	command.Stdout = &capture
	err := command.Run()
	data := capture.Bytes()
	var version v1.VersionResponse
	if err != nil || len(data) > 8192 || json.Unmarshal(data, &version) != nil {
		return ""
	}
	return version.Version
}

func skillArguments(version string) []string {
	return []string{"npx", "skills@1.7.4", "add", "https://github.com/octacian/backlot/tree/" + version, "--skill", "backlot-setup", "--skill", "backlot"}
}

func confirmUpgrade(ctx context.Context) error {
	tty, err := os.OpenFile("/dev/tty", os.O_RDWR|syscall.O_NONBLOCK, 0)
	if err != nil {
		return fmt.Errorf("upgrade requires terminal confirmation or --yes")
	}
	defer func() { _ = tty.Close() }()
	if _, err := fmt.Fprint(tty, "Perform this upgrade? [y/n] "); err != nil {
		return err
	}
	answer, err := bufio.NewReader(terminalInput{ctx: ctx, fd: int(tty.Fd())}).ReadString('\n')
	if err != nil || strings.ToLower(strings.TrimSpace(answer)) != "y" {
		return fmt.Errorf("upgrade cancelled")
	}
	return nil
}

func upgradeOutput(c *urfave.Command, record v1.UpgradeRecord) error {
	if c.Bool("json") {
		return json.NewEncoder(c.Writer).Encode(record)
	}
	if record.Type == "plan" {
		if _, err := fmt.Fprintf(c.Writer, "Upgrade %s to %s at %s; selected daemon state %s will remain stopped.\n", record.Installation.Method, record.Version, record.Installation.Path, record.StateDirectory); err != nil {
			return err
		}
		for _, args := range record.Commands {
			if _, err := fmt.Fprintf(c.Writer, "Run: %q\n", args); err != nil {
				return err
			}
		}
		return nil
	}
	_, err := fmt.Fprintf(c.Writer, "Binary installed: %t; receipt: %s; skills: %s\n", record.Installed, record.Receipt, record.Skills)
	return err
}

func upgradeFailure(c *urfave.Command, record v1.UpgradeRecord, failure error) error {
	record.Type, record.Failure = "result", failure.Error()
	if err := upgradeOutput(c, record); err != nil {
		return err
	}
	return &v1.PlanError{Code: "upgrade_failed", Message: failure.Error()}
}

// upgradeChild retains the unreaped leader as group authority through settlement.
func upgradeChild(ctx context.Context, args, environment []string, stdout, stderr io.Writer) error {
	return upgradeChildWithGrace(ctx, args, environment, stdout, stderr, 5*time.Second)
}

// upgradeSettlementError means cleanup could not be proved; inputs must survive.
type upgradeSettlementError struct{ cause error }

func (e *upgradeSettlementError) Error() string {
	return "owned upgrade group settlement unknown; preserve private inputs: " + e.cause.Error()
}
func (e *upgradeSettlementError) Unwrap() error { return e.cause }

func upgradeChildWithGrace(ctx context.Context, args, environment []string, stdout, stderr io.Writer, grace time.Duration) (result error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Minute)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return err
	}
	command := exec.Command(args[0], args[1:]...)
	command.Env, command.Stdin = environment, os.Stdin
	command.WaitDelay = 5 * time.Second
	var capture limitedUpgradeOutput
	if stdout == nil {
		stdout = &capture
	}
	if stderr == nil {
		stderr = &capture
	}
	command.Stdout, command.Stderr = stdout, stderr
	restore, err := upgradeTerminal(command)
	if err != nil {
		return err
	}
	defer func() { result = errors.Join(result, restore()) }()
	if err := command.Start(); err != nil {
		return err
	}
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	var observation error
	for {
		exited, err := native.UnreapedChildExited(command.Process)
		if err != nil {
			observation = err
			break
		}
		if exited {
			break
		}
		select {
		case <-ctx.Done():
			observation = ctx.Err()
		case <-tick.C:
		}
		if observation != nil {
			break
		}
	}
	// invariant: Wait cannot run before group settlement; reaping the leader would
	// release the identity that authorizes these group signals.
	if err := native.SettleChildGroup(command.Process, grace); err != nil {
		return &upgradeSettlementError{cause: errors.Join(observation, err)}
	}
	if err := errors.Join(observation, command.Wait()); err != nil {
		return fmt.Errorf("%s failed: %w", args[0], err)
	}
	return nil
}

type limitedUpgradeOutput struct{ bytes.Buffer }

func (b *limitedUpgradeOutput) Write(p []byte) (int, error) {
	if b.Len()+len(p) > 64<<10 {
		return 0, fmt.Errorf("upgrade child output exceeded limit")
	}
	return b.Buffer.Write(p)
}
