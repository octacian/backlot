package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	v1 "github.com/octacian/backlot/api/v1"
	"github.com/octacian/backlot/internal/client"
	"github.com/octacian/backlot/internal/daemon"
	"github.com/octacian/backlot/internal/plan"
	urfave "github.com/urfave/cli/v3"
)

func daemonFlags(lease bool) []urfave.Flag {
	flags := []urfave.Flag{&urfave.StringFlag{Name: "state-dir", Usage: "Private daemon state/socket directory (absolute path)"}}
	if lease {
		flags = append(flags, &urfave.IntFlag{Name: "retention-attempts", Value: daemon.DefaultRetentionAttempts, Usage: "Positive completed attempt count per instance"}, &urfave.DurationFlag{Name: "retention-age", Value: daemon.DefaultRetentionAge, Usage: "Completed evidence retention age"}, &urfave.Int64Flag{Name: "retention-bytes", Value: daemon.DefaultRetentionBytes, Usage: "Daemon-wide evidence size cap"}, &urfave.DurationFlag{Name: "lease-duration", Value: daemon.DefaultLeaseDuration, Usage: "Disposable disconnect grace period (100ms to 24h)"})
	}
	return flags
}
func directory(c *urfave.Command) (string, error) {
	dir := c.String("state-dir")
	if dir == "" {
		return daemon.DefaultDirectory()
	}
	return filepath.Abs(dir)
}
func output(c *urfave.Command, value any, err error) error {
	return outputWithAttempt(c, value, err, "")
}

// outputWithAttempt pins historical evidence guidance to the returned attempt.
func outputWithAttempt(c *urfave.Command, value any, err error, historicalAttempt string) error {
	if err != nil {
		if c.Bool("json") {
			detail := &v1.PlanError{Code: "daemon_failed", Message: "local daemon operation failed"}
			if c.Name == "plan" {
				detail = &v1.PlanError{Code: "plan_failed", Message: "cannot resolve plan"}
			}
			var typed *v1.PlanError
			if errors.As(err, &typed) {
				detail = typed
			}
			if writeErr := json.NewEncoder(c.Writer).Encode(v1.ErrorResponse{APIVersion: v1.Version, Error: *detail}); writeErr != nil {
				return writeErr
			}
		}
		return err
	}
	if c.Bool("json") {
		return json.NewEncoder(c.Writer).Encode(value)
	}
	human := *c
	human.Writer = humanOutputWriter(c, c.Writer)
	human.ErrWriter = humanOutputWriter(c, c.ErrWriter)
	c = &human
	switch result := value.(type) {
	case v1.ActivityResponse:
		return activityOutput(c, result)
	case v1.GatewayResponse:
		for _, warning := range result.NativeOwnershipWarnings {
			if _, e := fmt.Fprintln(c.ErrWriter, "Warning:", warning.Message); e != nil {
				return e
			}
		}
		_, err = fmt.Fprintf(c.Writer, "Gateway %s (%s, HTTPS port %d)\n%s\n", result.Status, result.Mode, result.HTTPSPort, result.Message)
		if err == nil && result.HostTrust != nil {
			_, err = fmt.Fprintf(c.Writer, "Root SHA-256: %s\nHost trust: %s (%s)\n%s\n%s\n", result.RootFingerprint, result.HostTrust.Status, result.HostTrust.Store, result.HostTrust.Message, result.TrustCommand)
		}
	case v1.GatewayTrustResult:
		return gatewayTrustOutput(c.Writer, result, c.Bool("verbose"))
	case v1.SharedResponse:
		for _, service := range result.Services {
			if _, err = fmt.Fprintf(c.Writer, "Shared %s (%s/%s): %s\nAllocations: %d; pending releases: %d\n", service.ID, service.ProjectID, service.Name, service.Status, service.Allocations, service.PendingReleases); err != nil {
				return err
			}
			if service.Retired {
				if _, err = fmt.Fprintf(c.Writer, "Retired: true; cleanup pending: %t\n", service.CleanupPending); err != nil {
					return err
				}
			}
			if transition := service.LastTransition; c.Bool("verbose") && transition != nil {
				if _, err = fmt.Fprintf(c.Writer, "Transition: %s -> %s (%s at %s)\n", transition.From, transition.To, transition.Cause, transition.At); err != nil {
					return err
				}
			}
			if service.Failure != "" {
				if _, err = fmt.Fprintln(c.Writer, "Failure:", service.Failure); err != nil {
					return err
				}
			}
		}
	case v1.DaemonStatusResponse:
		if c.Bool("verbose") {
			_, err = fmt.Fprintf(c.Writer, "Daemon %s (API %s, state %d, PID %d)\n", result.Status, result.APIVersion, result.StateVersion, result.PID)
		} else {
			_, err = fmt.Fprintln(c.Writer, "Daemon:", result.Status)
		}
	case v1.InstanceResponse:
		if result.NativeSurvivorsAcknowledged {
			if _, err = fmt.Fprintln(c.ErrWriter, "Warning: Data deletion accepted despite abandoned native writers; process absence and cleanup were not verified."); err != nil {
				return err
			}
		}
		if result.Error != nil {
			if _, err = fmt.Fprintln(c.ErrWriter, result.Error); err != nil {
				return err
			}
		}
		if result.Instance.Execution != nil {
			for _, warning := range result.Instance.Execution.ImageChangeWarnings {
				if _, e := fmt.Fprintln(c.ErrWriter, "Warning:", warning.Message); e != nil {
					return e
				}
			}
		}
		for _, warning := range result.Instance.NativeOwnershipWarnings {
			if _, e := fmt.Fprintln(c.ErrWriter, "Warning:", warning.Message); e != nil {
				return e
			}
		}
		_, err = fmt.Fprintf(c.Writer, "Instance %s: %s\n", result.Instance.ID, result.Instance.Status)
		if err == nil && result.Instance.Plan.Scene != "" && !c.Bool("verbose") {
			_, err = fmt.Fprintf(c.Writer, "Scene: %s/%s\n", result.Instance.Plan.Project, result.Instance.Plan.Scene)
		}
		if err == nil && c.Bool("verbose") {
			if _, err = fmt.Fprintln(c.Writer, "Operation:", result.Instance.Operation.ID); err != nil {
				return err
			}
			_, err = fmt.Fprintf(c.Writer, "Project: %s / %s (%s)\nCheckout: %s\n", result.Instance.Plan.Project, result.Instance.Plan.Scene, result.Instance.Plan.Lifetime, result.Instance.Plan.Checkout)
		}
		if err == nil && c.Bool("verbose") {
			err = executableOutput(c.Writer, result.Instance.Plan, "recorded selection; original source/context unrecorded")
		}
		if err == nil && result.Instance.Execution != nil && result.Instance.Execution.Origin != "" {
			_, err = fmt.Fprintf(c.Writer, "URL: %s\n", result.Instance.Execution.Origin)
		}
		if result.Instance.Execution != nil && err == nil {
			for _, r := range result.Instance.Execution.NativeCleanup {
				if _, err = fmt.Fprintf(c.Writer, "Native cleanup %s: %s (%s)\n%s\n", r.Component, r.Confidence, r.Reason, r.Detail); err != nil {
					break
				}
				if r.ResourceRelease != "" {
					_, err = fmt.Fprintf(c.Writer, "Native resource release: %s (historical confidence and collection unchanged)\n", r.ResourceRelease)
					if err != nil {
						break
					}
				}
			}
		}
		if result.Instance.Execution != nil && err == nil {
			execution := result.Instance.Execution
			outcome := string(execution.Outcome)
			if outcome == "" {
				outcome = "unknown"
			}
			if c.Bool("verbose") || result.Instance.Status != v1.RuntimeReady && execution.Outcome != v1.Succeeded {
				if _, err = fmt.Fprintln(c.Writer, "Attempt:", execution.Attempt); err != nil {
					return err
				}
			}
			if _, err = fmt.Fprintln(c.Writer, "Outcome:", outcome); err != nil {
				return err
			}
			for _, fact := range []struct {
				label string
				value bool
			}{{"Cancelled", execution.Cancelled}, {"Kept resources", execution.Kept}, {"Evidence expired", execution.EvidenceExpired}} {
				if fact.value || c.Bool("verbose") {
					if _, err = fmt.Fprintf(c.Writer, "%s: %t\n", fact.label, fact.value); err != nil {
						return err
					}
				}
			}
			if settlement := execution.Settlement; settlement != nil {
				if _, err = fmt.Fprintf(c.Writer, "Consumers: %s (%s)\n", settlement.State, settlement.Cause); err != nil {
					return err
				}
				if c.Bool("verbose") && settlement.ObservedAt != "" {
					if _, err = fmt.Fprintln(c.Writer, "Release observed:", settlement.ObservedAt); err != nil {
						return err
					}
				}
				for _, blocker := range settlement.Blockers {
					if _, err = fmt.Fprintf(c.Writer, "Consumer fence [%s]: %s %s\n", blocker.Code, blocker.InstanceID, blocker.Component); err != nil {
						return err
					}
				}
				if settlement.OmittedBlockers > 0 {
					if _, err = fmt.Fprintln(c.Writer, "Further consumer fences:", settlement.OmittedBlockers); err != nil {
						return err
					}
				}
			}
			if len(execution.NativeCleanup) > 0 {
				if _, err = fmt.Fprintln(c.Writer, "Native cleanup is bounded observation, not universal descendant absence."); err != nil {
					return err
				}
			}
			if err = outcomeOutput(c.Writer, execution.TerminalExitCode, visibleComponents(execution.Components, c.Bool("verbose")), execution.Failure, execution.CollectionFailure, execution.CleanupFailure); err != nil {
				return err
			}
			if execution.FailureDetail != nil {
				if _, err = fmt.Fprintf(c.Writer, "Failure detail [%s]: %s\n", execution.FailureDetail.Code, execution.FailureDetail); err != nil {
					return err
				}
			}
			for _, detail := range execution.CleanupDetails {
				if _, err = fmt.Fprintf(c.Writer, "Cleanup detail [%s]: %s\n", detail.Code, &detail); err != nil {
					return err
				}
			}
			if c.Bool("verbose") || (execution.Outcome != v1.Succeeded && result.Instance.Status != v1.RuntimeReady) || execution.Failure != "" || execution.CollectionFailure != "" || execution.CleanupFailure != "" || execution.Kept || execution.EvidenceExpired || result.Error != nil {
				id := result.Instance.ID
				command := func(action string) string {
					if historicalAttempt == "" {
						return scopedCommand(c, action, id)
					}
					base := scopedCommand(c, action, "")
					if action == "logs" {
						base += " --page"
					}
					// The returned identity also pins --last-completed against later starts.
					return base + " --attempt " + commandArgument(historicalAttempt) + " " + commandArgument(id)
				}
				if _, err = fmt.Fprintf(c.Writer, "Inspect: %s\nLogs: %s\nExport: %s --output NEW_DIRECTORY\n", command("inspect"), command("logs"), command("export")); err != nil {
					return err
				}
			}
			if execution.Kept || execution.CleanupFailure != "" {
				if historicalAttempt != "" {
					_, err = fmt.Fprintln(c.Writer, "Historical cleanup facts do not establish current ownership; inspect the current instance before lifecycle actions.")
				} else {
					_, err = fmt.Fprintf(c.Writer, "Cleanup: inspect ownership, then %s or %s for explicit data removal\n", scopedCommand(c, "stop", result.Instance.ID), scopedCommand(c, "destroy", result.Instance.ID))
				}
				if err != nil {
					return err
				}
			}
		}
		if result.Instance.Execution == nil && err == nil {
			_, err = fmt.Fprintln(c.Writer, "Metadata only; no application work executed or readiness observed.")
		}
		if err == nil && (result.ManifestDrift || result.ConfigDrift) {
			_, err = fmt.Fprintln(c.Writer, "Manifest/config drift detected; the original snapshot is preserved.")
		}
		if err == nil && result.Instance.Operation.Reason != "" {
			_, err = fmt.Fprintln(c.Writer, "Operation reason:", result.Instance.Operation.Reason)
		}
		if err == nil && result.LeaseToken != "" {
			_, err = fmt.Fprintf(c.Writer, "Disposable lease expires %s; renew using the private token returned by JSON preparation.\n", result.Instance.LeaseExpiresAt)
		}
	case v1.ListResponse:
		if result.Checkout != nil {
			if _, err = fmt.Fprintln(c.Writer, "Checkout:", result.Checkout.Path); err != nil {
				return err
			}
		}
		rows := [][]string{}
		for _, instance := range result.Instances {
			row := []string{string(instance.Status), instance.Project + "/" + instance.Scene, instance.ID, instance.Origin}
			if c.Bool("verbose") {
				row = append(row, string(instance.Lifetime), instance.Checkout, instance.CreatedAt)
			}
			rows = append(rows, row)
		}
		if len(rows) == 0 {
			_, err = fmt.Fprintln(c.Writer, "No recorded instances match this selection.")
		} else {
			headers := []string{"STATUS", "PROJECT/SCENE", "ID", "URL"}
			if c.Bool("verbose") {
				headers = append(headers, "LIFETIME", "CHECKOUT", "CREATED")
			}
			err = summaryTable(c.Writer, headers, rows)
		}

		if err == nil && result.NextAfterID != "" {
			_, err = fmt.Fprintf(c.Writer, "Continue with --after %s\n", result.NextAfterID)
		}
	case v1.DoctorResponse:
		for _, path := range result.Paths {
			if !c.Bool("verbose") && path.State == "present" {
				continue
			}
			if _, err = fmt.Fprintf(c.Writer, "%s: %q (%s)\n", path.Name, path.Path, path.State); err != nil {
				return err
			}
		}
		if _, err = fmt.Fprintf(c.Writer, "Doctor: healthy=%t; %d checks observed\n", result.Healthy, len(result.Checks)); err != nil {
			return err
		}
		for _, check := range result.Checks {
			// A successful native observation still carries material confidence limits.
			if !c.Bool("verbose") && check.Status == "ok" && check.Name != "native_cleanup" {
				continue
			}
			if _, err = fmt.Fprintf(c.Writer, "%s [%s]: %s — %s\n", check.Name, check.Context, check.Status, check.Message); err != nil {
				break
			}
		}
	}
	return err
}
func daemonCommand() *urfave.Command {
	children := []*urfave.Command{daemonConfigurationCommand()}
	for _, name := range []string{"serve", "start", "stop", "status"} {
		children = append(children, &urfave.Command{Name: name, ArgsUsage: " ", Description: "Example: backlot daemon " + name + map[string]string{"stop": "\nSIGINT/SIGTERM cancels before administrative teardown commitment; later cancellation is too late. Second Ctrl-C leaves observation. Success retains the compatible stopping result after cleanup and ownership release."}[name], Usage: map[string]string{"serve": "Serve the local daemon in the foreground until shutdown or signal", "start": "Start the local daemon and wait for compatible access", "stop": "Coordinate cancellable shutdown and wait for cleanup and ownership release", "status": "Observe daemon connectivity and API/state compatibility"}[name], Flags: daemonCommandFlags(name), Action: func(ctx context.Context, c *urfave.Command) error {
			if c.Args().Len() != 0 {
				return output(c, nil, &v1.PlanError{Code: "invalid_arguments", Message: "daemon commands take flags only"})
			}
			dir, err := directory(c)
			if err != nil {
				return output(c, nil, err)
			}
			if (c.Name == "start" || c.Name == "serve") && c.Int("retention-attempts") <= 0 {
				return output(c, nil, &v1.PlanError{Code: "invalid_retention", Message: "retention-attempts must be positive"})
			}
			options := daemon.Options{RetentionAttempts: c.Int("retention-attempts"), Directory: dir, LeaseDuration: c.Duration("lease-duration"), RetentionAge: c.Duration("retention-age"), RetentionBytes: c.Int64("retention-bytes")}
			if c.Name == "serve" {
				signalCtx, cancel := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
				defer cancel()
				if err := daemon.Serve(signalCtx, options); err != nil {
					return output(c, nil, err)
				}
				return nil
			}
			var response v1.DaemonStatusResponse
			if c.Name == "start" {
				if c.Duration("startup-timeout") <= 0 {
					return output(c, nil, &v1.PlanError{Code: "invalid_arguments", Message: "startup-timeout must be positive"})
				}
				options.StartupTimeout = c.Duration("startup-timeout")
				options.StartupProgress = daemonStartupProgress(c)
				signalCtx, cancel := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
				defer cancel()
				ctx = signalCtx
				response, err = daemon.Start(ctx, options)
			} else {
				if err = daemon.CheckAccess(dir); err == nil {
					cli := client.New(daemon.SocketPath(dir))
					defer cli.Close()
					if c.Name == "stop" {
						return shutdownAction(ctx, c, dir, false)
					} else {
						response, err = cli.Status(ctx)
					}
				}
			}
			return output(c, response, err)
		}})
	}
	return &urfave.Command{Name: "daemon", Usage: "Explicit local metadata daemon control", Commands: children}
}
func daemonCommandFlags(name string) []urfave.Flag {
	flags := daemonFlags(name == "serve" || name == "start")
	if name == "start" {
		flags = append(flags, &urfave.DurationFlag{Name: "startup-timeout", Value: daemon.DefaultStartupTimeout, OnlyOnce: true, Usage: "Positive wait for daemon recovery and compatible access"})
	}
	return flags
}

func daemonStartupProgress(c *urfave.Command) func(time.Duration) error {
	if c.Bool("json") {
		return nil
	}
	return func(elapsed time.Duration) error {
		_, err := fmt.Fprintf(c.ErrWriter, "Waiting for daemon recovery and compatible access (%s elapsed)\n", elapsed.Truncate(time.Second))
		return err
	}
}

func preparationCommands() []*urfave.Command {
	commands := []*urfave.Command{{Name: "prepare", Description: "Preparation does not establish runtime readiness; use run or scene start to execute.\nExample: backlot prepare dev", ArgsUsage: "<scene>", Usage: "Persist scene metadata without executing application work", Flags: append(daemonFlags(false), &urfave.StringFlag{Name: "project", Usage: "Project directory or manifest path (default: discover from working directory)"}, &urfave.StringFlag{Name: "config", Usage: "Machine configuration path (default: per-user configuration)"}), Action: func(ctx context.Context, c *urfave.Command) error {
		if c.Args().Len() != 1 {
			return output(c, nil, &v1.PlanError{Code: "invalid_arguments", Message: "usage: backlot prepare [flags] <scene>"})
		}
		dir, err := directory(c)
		if err != nil {
			return output(c, nil, err)
		}
		cwd, err := os.Getwd()
		if err != nil {
			return output(c, nil, err)
		}
		_, project, err := plan.Discover(cwd, c.String("project"))
		if err != nil {
			return output(c, nil, err)
		}
		config := c.String("config")
		if config != "" {
			config, err = filepath.Abs(config)
			if err != nil {
				return output(c, nil, err)
			}
		}
		if err := daemon.CheckAccess(dir); err != nil {
			return output(c, nil, err)
		}
		cli := client.New(daemon.SocketPath(dir))
		defer cli.Close()
		response, err := cli.Prepare(ctx, v1.PrepareRequest{APIVersion: v1.Version, Plan: v1.PlanRequest{Scene: c.Args().First(), ProjectPath: project, ConfigPath: config}})
		return output(c, response, err)
	}}}
	for _, name := range []string{"inspect", "status", "cancel", "renew"} {
		flags := daemonFlags(false)
		if name == "inspect" {
			flags = append(flags, &urfave.StringFlag{Name: "attempt", Usage: "Inspect an exact retained attempt"}, &urfave.BoolFlag{Name: "last-completed", Usage: "Inspect newest completed retained attempt"})
		}
		if name == "status" {
			flags = append(flags, statusFollowFlags()...)
		}
		if name == "renew" {
			flags = append(flags, &urfave.StringFlag{Name: "lease-token", Usage: "Private capability from disposable preparation"})
		}
		commands = append(commands, &urfave.Command{Name: name, Description: "Example: backlot " + name + map[string]string{"inspect": " INSTANCE_ID", "status": " --follow INSTANCE_ID", "cancel": " INSTANCE_ID", "renew": " --lease-token TOKEN INSTANCE_ID"}[name], ArgsUsage: "<instance-id>", Usage: map[string]string{"inspect": "Read recorded metadata and execution without changing runtime", "status": "Read a recorded instance; --follow samples without lifecycle ownership", "cancel": "Cancel metadata preparation without executing work", "renew": "Renew a disposable lease with its private capability"}[name], Flags: flags, Action: func(ctx context.Context, c *urfave.Command) error {
			if c.Args().Len() != 1 {
				return output(c, nil, &v1.PlanError{Code: "invalid_arguments", Message: "command requires one recorded instance ID"})
			}
			if c.Name == "inspect" && c.IsSet("attempt") && c.Bool("last-completed") {
				return output(c, nil, &v1.PlanError{Code: "invalid_arguments", Message: "attempt and last-completed are mutually exclusive"})
			}
			if c.Name == "status" {
				if _, err := statusFollowOptions(c); err != nil {
					return output(c, nil, err)
				}
				if c.Bool("follow") {
					return followStatus(ctx, c, v1.SceneRequest{APIVersion: v1.Version, Target: v1.SceneTarget{InstanceID: c.Args().First()}})
				}
			}
			dir, err := directory(c)
			if err != nil {
				return output(c, nil, err)
			}
			if err := daemon.CheckAccess(dir); err != nil {
				return output(c, nil, err)
			}
			cli := client.New(daemon.SocketPath(dir))
			defer cli.Close()
			if c.Name == "inspect" && (c.IsSet("attempt") || c.Bool("last-completed")) {

				response, err := cli.Attempt(ctx, v1.AttemptRequest{APIVersion: v1.Version, InstanceID: c.Args().First(), Attempt: c.String("attempt"), LastCompleted: c.Bool("last-completed")})
				return discoveryOutput(c, response, err)
			}
			var response v1.InstanceResponse
			switch c.Name {
			case "inspect", "status":
				response, err = cli.Inspect(ctx, c.Args().First())
			case "cancel":
				response, err = cli.Cancel(ctx, c.Args().First())
			case "renew":
				response, err = cli.Renew(ctx, c.Args().First(), c.String("lease-token"))
			}
			return output(c, response, err)
		}})
	}
	commands = append(commands, doctorCommand())
	return commands
}

// lastObserved reports only an already validated snapshot and strips transient disclosure.
func lastObserved(response v1.InstanceResponse, err error) v1.InstanceResponse {
	response.LeaseToken, response.Attachment, response.StartupDetails = "", nil, nil
	response.Error = observationError(err)
	return response
}

func observationError(err error) *v1.PlanError {
	detail := &v1.PlanError{Code: "observation_failed", Message: "operation result could not be observed"}
	var typed *v1.PlanError
	if errors.As(err, &typed) {
		detail = typed
	}
	return &v1.PlanError{Code: detail.Code, Message: "Last observed snapshot; current/final state is unknown. " + detail.Message + "; inspect the recorded ID with the same --state-dir before recovery"}
}

func observedFailure(c *urfave.Command, response v1.InstanceResponse, err error) error {
	if writeErr := output(c, lastObserved(response, err), nil); writeErr != nil {
		return writeErr
	}
	return err
}

func outcomeOutput(w io.Writer, exit *int, components []v1.ComponentResult, failure, collection, cleanup string) error {
	exitText := "unknown"
	if exit != nil {
		exitText = fmt.Sprint(*exit)
	}
	if _, err := fmt.Fprintln(w, "Terminal exit:", exitText); err != nil {
		return err
	}
	rows := [][]string{}
	for _, component := range components {
		code := "unknown"
		if component.ExitCode != nil {
			code = fmt.Sprint(*component.ExitCode)
		}
		rows = append(rows, []string{component.Name, string(component.Status), code})
	}
	if len(rows) > 0 {
		if err := summaryTable(w, []string{"COMPONENT", "STATUS", "EXIT"}, rows); err != nil {
			return err
		}
	}

	for _, item := range []struct{ label, reason string }{{"Runtime failure", failure}, {"Collection failure", collection}, {"Cleanup failure", cleanup}} {
		if item.reason != "" {
			if _, err := fmt.Fprintln(w, item.label+":", item.reason); err != nil {
				return err
			}
		}
	}
	return nil
}
