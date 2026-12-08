package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	v1 "github.com/octacian/backlot/api/v1"
	"github.com/octacian/backlot/internal/client"
	"github.com/octacian/backlot/internal/daemon"
	"github.com/octacian/backlot/internal/plan"
	urfave "github.com/urfave/cli/v3"
)

func infraCommand() *urfave.Command {
	children := []*urfave.Command{}
	for _, name := range []string{"start", "status", "stop"} {
		flags := daemonFlags(false)
		if name == "start" {
			flags = append(flags, &urfave.StringFlag{Name: "config", Usage: "Machine configuration; omitted uses retained gateway settings or the default file"})
		}
		children = append(children, &urfave.Command{Name: name, ArgsUsage: " ", Usage: map[string]string{"start": "Start the selected daemon and configured managed gateway; report partial startup", "status": "Probe infrastructure readiness and show bounded recorded blockers", "stop": "Clean up workloads and infrastructure, then verify ownership release"}[name], Description: "One selected state directory. Stop retains data, credentials, CA and history, with live progress and no aggregate deadline. SIGINT/SIGTERM requests safe cancellation before administrative teardown commitment; after commitment it is too late. Second Ctrl-C exits observation while cleanup may continue. Clean interruption uses 130/143; failures or unknown completion use 1.\nExample: backlot infra " + name + " --json", Flags: flags, Action: infraAction})
	}
	return &urfave.Command{Name: "infra", Usage: "Start, inspect or cleanly stop infrastructure in one state directory", Commands: children}
}
func infraAction(ctx context.Context, c *urfave.Command) error {
	if c.Args().Len() != 0 {
		return output(c, nil, &v1.PlanError{Code: "invalid_arguments", Message: "infra commands take flags only"})
	}
	directory, err := directory(c)
	if err != nil {
		return output(c, nil, err)
	}
	if c.Name == "stop" {
		return shutdownAction(ctx, c, directory, true)
	}
	var signals chan os.Signal
	if c.Name == "start" {
		signals = make(chan os.Signal, 2)
		signal.Notify(signals, os.Interrupt, syscall.SIGTERM)
		defer signal.Stop(signals)
	}
	q := v1.InfraRequest{APIVersion: v1.Version}
	if c.Name == "start" {
		if c.String("config") != "" {
			q.ConfigPath, err = filepath.Abs(c.String("config"))
		} else {
			q.DefaultConfigPath, err = plan.DefaultConfigPath()
		}
		if err != nil {
			return output(c, nil, err)
		}
	}
	out := v1.InfraResponse{APIVersion: v1.Version, Directory: directory, Daemon: "unknown", Guidance: fmt.Sprintf("Inspect: backlot doctor --state-dir %q; no provider cleanup outside the daemon", directory)}
	if c.Name == "start" {
		err = finiteSignals(ctx, signals, true, func(start context.Context) error {
			_, err := daemon.Start(start, daemon.Options{Directory: directory, StartupProgress: daemonStartupProgress(c)})
			return err
		})
		if err == nil {
			out.Daemon = "running"
		}
	} else if _, statErr := os.Lstat(daemon.SocketPath(directory)); os.IsNotExist(statErr) {
		// Only held ownership establishes absence; reuse the private lock check.
		err = daemon.InfraAbsent(directory)
		if err == nil {
			out.Daemon = "absent"
		}
		out.Guidance = "Daemon socket absent; retained resources and gateway readiness unknown. Use explicit infra start for daemon-owned diagnosis."
	} else {
		err = daemon.CheckAccess(directory)
	}
	if err == nil && out.Daemon != "absent" {
		cli := client.New(daemon.SocketPath(directory))
		defer cli.Close()
		if c.Name == "start" {
			return observeLifecycle(ctx, c, cli, "infra/start", func(ctx context.Context, c *urfave.Command, id *v1.LifecycleIdentity) error {
				q.Control = id
				observed, readErr := cli.Infra(ctx, "start", q)
				if observed.Daemon != "" {
					out = observed
				}
				if readErr != nil && out.Error == nil {
					out.Error = observationError(readErr)
				}
				recordLifecycleOutcome(ctx, out, readErr)
				if writeErr := infraOutput(c, out); writeErr != nil {
					return writeErr
				}
				return readErr
			}, signals)
		}
		observed, readErr := cli.Infra(ctx, c.Name, q)
		if observed.Daemon != "" {
			out = observed
		}
		err = readErr
	}
	if err != nil {
		if out.Error == nil {
			out.Error = observationError(err)
		}
	}
	if writeErr := infraOutput(c, out); writeErr != nil {
		return writeErr
	}
	return err
}
func infraOutput(c *urfave.Command, r v1.InfraResponse) error {
	if c.Bool("json") {
		return json.NewEncoder(c.Writer).Encode(r)
	}
	if _, err := humanPrintf(c.Writer, "%s %q: ready %t\n%s %s (compatible API probe when running)\n", hLabel("Infrastructure"), r.Directory, r.Ready, hLabel("Daemon:"), r.Daemon); err != nil {
		return err
	}
	if g := r.Gateway; g != nil {
		if _, err := humanPrintln(c.Writer, "Gateway observation: managed status probes listeners; external readiness unknown"); err != nil {
			return err
		}
		if err := output(c, *g, nil); err != nil {
			return err
		}
	}
	if r.Activity != nil {
		if err := activityOutput(c, *r.Activity); err != nil {
			return err
		}
	}
	if r.Error != nil {
		if _, err := humanPrintln(c.Writer, hFailure(r.Error)); err != nil {
			return err
		}
	}
	_, err := humanPrintln(c.Writer, r.Guidance)
	return err
}
func infraStopOutput(c *urfave.Command, r v1.InfraStopRecord) error {
	if c.Bool("json") {
		return json.NewEncoder(c.Writer).Encode(r)
	}
	switch r.Type {
	case "control", "observation":
		_, err := humanPrintf(c.Writer, "%s %s; completion %s\n", hLabel("Cancellation"), hStatus(r.Observation.Cancellation), hStatus(r.Observation.Completion))
		return err
	case "accepted":
		_, err := humanPrintf(c.Writer, "%s shutdown accepted (%s); cleanup continues if observation ends\n", hLabel("Infrastructure"), hID(r.OperationID))
		return err
	case "phase":
		_, err := humanPrintf(c.Writer, "%s %s: %s%s\n", hLabel("Shutdown"), r.Phase, hStatus(r.State), infraFailureCode(r.Error))
		return err
	case "target":
		_, err := humanPrintf(c.Writer, "%s %s: %s%s\n", hLabel("Workload"), hID(r.Target.ID), hStatus(r.Target.Outcome), infraFailureCode(r.Target.Error))
		return err
	case "cleanup":
		state := humanSpan{Role: humanSuccess, Text: "succeeded"}
		detail := "; waiting for ownership release"
		if r.Cancelled {
			state = hWarning("cancelled")
			detail = "; administration retained"
		} else if r.Error != nil {
			state = hFailure("failed")
			detail = "; ownership completion not claimed"
		}
		_, err := humanPrintf(c.Writer, "%s %s%s\n", hLabel("Cleanup:"), state, detail)
		return err
	case "completion":
		_, err := humanPrintf(c.Writer, "%s %q: %s\n", hLabel("Infrastructure"), r.Directory, hStatus(r.State))
		if err == nil && r.Error != nil {
			_, err = humanPrintln(c.Writer, hFailure(r.Error))
		}
		return err
	}
	return nil
}

func infraFailureCode(detail *v1.PlanError) string {
	if detail == nil {
		return ""
	}
	return " (" + detail.Code + "; inspect activity/workload in the same scope)"
}
