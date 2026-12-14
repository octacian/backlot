package cli

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	v1 "github.com/octacian/backlot/api/v1"
	"github.com/octacian/backlot/internal/client"
	"github.com/octacian/backlot/internal/daemon"
	"github.com/octacian/backlot/internal/plan"
	urfave "github.com/urfave/cli/v3"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func runtimeCommands() []*urfave.Command {
	commands := []*urfave.Command{}
	for _, name := range []string{"run", "restart", "reset"} {
		flags := append(daemonFlags(false), &urfave.StringFlag{Name: "config", Usage: "Machine configuration path"}, &urfave.StringFlag{Name: "startup-timeout", Value: defaultStartupTimeout, Usage: "Startup budget; 0s is unlimited"}, &urfave.StringFlag{Name: "job-timeout", Value: defaultJobTimeout, Usage: "Job budget; 0s is unlimited"}, &urfave.StringFlag{Name: "stop-grace", Value: defaultStopGrace, Usage: "Grace before cleanup escalation"})
		flags = append(flags, browserFlags()...)
		usage, args := "Ensure a persistent scene is running, or wait for disposable completion", "<scene> [-- args...]"
		if name == "run" {
			flags = append(flags, &urfave.BoolFlag{Name: "attached", Usage: "Own a persistent attempt until this client ends; pin terminal status above the Ctrl+C legend"}, &urfave.BoolFlag{Name: "keep-on-failure", Usage: "Keep disposable resources after failure"}, &urfave.StringFlag{Name: "project", Usage: "Project directory or manifest path"})
		} else {
			usage, args = "Restart a recorded persistent instance, retaining data", "<instance-id> [-- args...]"
			if name == "restart" {
				flags = append(flags, &urfave.BoolFlag{Name: "allow-image-change", Usage: "Accept changed build-image IDs with retained-data compatibility risk"})
			} else {
				usage = "Stop and replace a recorded persistent instance's data, then start fresh"
				flags = append(flags, nativeSurvivorFlag())
			}
		}
		commands = append(commands, &urfave.Command{Name: name, Usage: usage, ArgsUsage: args, Description: map[string]string{"run": "Persistent runs return at readiness and remain running; disposable runs wait, collect evidence and clean up. Arguments append literally to the disposable terminal job or persistent args_component; nonempty tails refuse active persistent work and are not reused by later invocations. SIGINT/SIGTERM cancels initiated work before acceptance or at safe checkpoints; a joined persistent start only stops observing. Clean interruption uses 130/143; failures or unknown outcomes use 1. Second Ctrl-C leaves observation while cleanup may continue. --attached owns a persistent attempt and stops it on client loss.\nExample: backlot run test -- -run TestExample", "restart": "Example: backlot restart INSTANCE_ID -- --mode preview\nArguments append literally to args_component for this attempt only; retained-data compatibility checks still apply.\nInterruption stops later independent steps, including replacement startup; current cleanup settles. Second Ctrl-C leaves observation.", "reset": "Example: backlot reset INSTANCE_ID -- --mode preview\nArguments append literally to args_component for this attempt only.\nInterruption stops later independent steps, including replacement startup; completed data deletion is not undone. Second Ctrl-C leaves observation."}[name], Flags: flags, Action: runNative})
	}
	commands = append(commands, &urfave.Command{Name: "stop", ArgsUsage: "<instance-id> | --all", Description: "With --all: no ID or force; attempt all safely identifiable workloads, stream compact outcomes, retain disposable and persistent data, leave infrastructure running. SIGINT/SIGTERM requests cooperative cancellation and safe settlement (130/143 when clean); second Ctrl-C exits observation while cleanup may continue. Unknown acknowledgement/completion and failures return 1. Disconnect alone does not cancel. JSON emits typed NDJSON acceptance, target outcomes, summary and cancellation observations. Individual failures return nonzero without skipping independent workloads; inspect activity before explicit recovery.\nRetain persistent data; release verified-unused instance networks, including already-stopped records. Cleanup failure retains unresolved networks; restore provider/ownership or remove foreign consumers and retry stop.\nExample: backlot stop INSTANCE_ID", Usage: "Stop runtime; --force acknowledges potentially live native survivors", Flags: append(daemonFlags(false), &urfave.BoolFlag{Name: "all", Usage: "Stop all eligible workloads with live progress, retaining data and infrastructure"}, &urfave.BoolFlag{Name: "force", Usage: "Relinquish unresolved native claims; survivors may still run/write"}), Action: func(ctx context.Context, c *urfave.Command) error {
		if c.Bool("all") {
			return stopAllAction(ctx, c)
		}
		if c.Args().Len() != 1 {
			return output(c, nil, &v1.PlanError{Code: "invalid_arguments", Message: "stop requires one recorded instance ID or --all"})
		}
		cli, err := runtimeClient(c)
		if err != nil {
			return output(c, nil, err)
		}
		defer cli.Close()
		request := v1.StopRequest{APIVersion: v1.Version, InstanceID: c.Args().First(), Force: c.Bool("force")}
		if request.Force {
			selected, err := cli.Inspect(ctx, request.InstanceID)
			if err != nil {
				return output(c, nil, err)
			}
			if selected.Instance.Execution != nil {
				request.ExpectedAttempt = selected.Instance.Execution.Attempt
			}
		}
		return observeLifecycle(ctx, c, cli, "stop", func(ctx context.Context, c *urfave.Command, id *v1.LifecycleIdentity) error {
			request.Control = id
			response, err := cli.StopExecutionWithRequest(ctx, request)
			return lifecycleOutput(ctx, c, response, err)
		})
	}})
	commands = append(commands, &urfave.Command{Name: "destroy", ArgsUsage: "<instance-id>", Description: "Successful destroy irreversibly erases attempt results, logs and artifacts; export first.\nExample: backlot destroy INSTANCE_ID", Usage: "Remove runtime/data; --force waives shared ownership proof only, retaining consumer/native/private-resource fences", Flags: append(daemonFlags(false), nativeSurvivorFlag(), &urfave.BoolFlag{Name: "acknowledge-unknown-container-creates", Usage: "Assert original Engine requests were externally quiesced; incorrect acknowledgement risks late survivors and data loss"}, &urfave.BoolFlag{Name: "force", Usage: "Waive shared ownership proof only; consumer, native and private-resource fences still apply"}), Action: func(ctx context.Context, c *urfave.Command) error {
		if c.Args().Len() != 1 {
			return output(c, nil, &v1.PlanError{Code: "invalid_arguments", Message: "destroy requires one recorded instance ID"})
		}
		target, err := namedLifecycleTarget(c)
		if err != nil {
			return output(c, nil, err)
		}
		cli, err := runtimeClient(c)
		if err != nil {
			return output(c, nil, err)
		}
		defer cli.Close()
		request := v1.DestroyRequest{Contract: v1.DestroyContract, APIVersion: v1.Version, InstanceID: c.Args().First(), Target: target, Force: c.Bool("force"), AcknowledgeUnknownContainerCreates: c.Bool("acknowledge-unknown-container-creates")}
		if target != nil {
			request.InstanceID = ""
		}
		if c.Bool("acknowledge-native-survivors") {
			request.AcknowledgeNativeSurvivors, err = nativeSurvivorAcknowledgement(ctx, cli, request.InstanceID, target)
			if err != nil {
				return output(c, nil, err)
			}
		}
		return observeLifecycle(ctx, c, cli, "destroy", func(ctx context.Context, c *urfave.Command, id *v1.LifecycleIdentity) error {
			request.Control = id
			response, err := cli.DestroyWithRequest(ctx, request)
			return lifecycleOutput(ctx, c, response, err)
		})
	}})
	commands = append(commands, &urfave.Command{Name: "logs", ArgsUsage: "<instance-id>", Description: "Reads retained logs after teardown too; SIGINT/SIGTERM exits observation with 130/143 without stopping runtime. JSON emits log NDJSON.\nExample: backlot logs --follow --component app INSTANCE_ID", Usage: "Read retained component logs", Flags: append(daemonFlags(false), &urfave.BoolFlag{Name: "page", Usage: "Emit one finite bounded log page"}, &urfave.StringFlag{Name: "attempt", Usage: "Page attempt ID"}, &urfave.StringFlag{Name: "stream", Usage: "Page stream stdout or stderr"}, &urfave.StringFlag{Name: "after", Usage: "Transient page continuation"}, &urfave.IntFlag{Name: "limit", Value: 100, Usage: "Page records, 1 through 1000"}, &urfave.BoolFlag{Name: "follow", Usage: "Stream new logs until runtime settles or observation is interrupted"}, &urfave.StringFlag{Name: "component", Usage: "Filter logs by component name (default: all components)"}), Action: func(ctx context.Context, c *urfave.Command) error {
		if c.Args().Len() != 1 {
			return output(c, nil, &v1.PlanError{Code: "invalid_arguments", Message: "logs requires one recorded instance ID"})
		}
		if c.Bool("page") {
			return logPageAction(ctx, c)
		}
		if c.IsSet("attempt") || c.IsSet("stream") || c.IsSet("after") || c.IsSet("limit") {
			return output(c, nil, &v1.PlanError{Code: "invalid_arguments", Message: "attempt, stream, after and limit require --page"})
		}
		cli, err := runtimeClient(c)
		if err != nil {
			return output(c, nil, err)
		}
		defer cli.Close()
		request := v1.LogsRequest{APIVersion: v1.Version, InstanceID: c.Args().First(), Component: c.String("component")}
		for {
			response, err := cli.Logs(ctx, request)
			if err != nil {
				if ctx.Err() != nil {
					return nil
				}
				return output(c, nil, err)
			}
			for _, record := range response.Records {
				if err := writeLogRecord(c, record); err != nil {
					return err
				}
			}
			for _, warning := range response.NativeOwnershipWarnings {
				if _, err := humanPrintln(c.ErrWriter, hWarning("Warning:"), warning.Message); err != nil {
					return err
				}
			}
			if response.Gap != "" {
				if _, err := humanPrintln(c.ErrWriter, hWarning(response.Gap)); err != nil {
					return err
				}
			}
			previous := request.Offset
			request.Offset = response.NextOffset
			if !c.Bool("follow") {
				if request.Offset == previous || len(response.Records) == 0 {
					return nil
				}
				continue
			}
			if !response.Active && request.Offset == previous {
				return nil
			}
			select {
			case <-ctx.Done():
				return nil
			case <-time.After(100 * time.Millisecond):
			}
		}
	}})
	return append(commands, fixtureCommands()...)
}
func runtimeClient(c *urfave.Command) (*client.Client, error) {
	dir, err := directory(c)
	if err != nil {
		return nil, err
	}
	if err := daemon.CheckAccess(dir); err != nil {
		return nil, err
	}
	return client.New(daemon.SocketPath(dir)), nil
}
func runNative(ctx context.Context, c *urfave.Command) error {
	if err := validateBrowserFlags(c); err != nil {
		return output(c, nil, err)
	}
	if c.Args().Len() == 0 {
		return output(c, nil, &v1.PlanError{Code: "invalid_arguments", Message: "run requires a scene; restart/reset require a recorded instance ID or scene target"})
	}
	terminal := c.Args().Tail()
	if c.Bool("attached") && c.Bool("keep-on-failure") {
		return output(c, nil, &v1.PlanError{Code: "invalid_arguments", Message: "--attached cannot combine with --keep-on-failure"})
	}
	args := c.Args().Slice()
	target, err := namedLifecycleTarget(c)
	if err != nil {
		return output(c, nil, err)
	}
	cli, err := runtimeClient(c)
	if err != nil {
		return output(c, nil, err)
	}
	defer cli.Close()
	request := v1.RunRequest{AllowImageChange: c.Bool("allow-image-change"), Attached: c.Bool("attached"), APIVersion: v1.Version, Options: v1.ExecutionOptions{StartupTimeout: c.String("startup-timeout"), JobTimeout: c.String("job-timeout"), StopGrace: c.String("stop-grace"), KeepOnFailure: c.Bool("keep-on-failure")}}
	request.Target = target
	if target == nil && (c.Name == "restart" || c.Name == "reset") {
		previous, err := cli.Inspect(ctx, args[0])
		if err != nil {
			return output(c, nil, err)
		}
		request.InstanceID = args[0]
		projectPath := previous.Instance.Plan.ManifestPath
		if previous.Instance.Association != nil {
			projectPath = previous.Instance.Association.ProjectPath
		}
		request.Plan = v1.PlanRequest{Scene: previous.Instance.Plan.Scene, ProjectPath: projectPath}
	} else if target == nil {
		cwd, err := os.Getwd()
		if err != nil {
			return output(c, nil, err)
		}
		_, project, err := plan.Discover(cwd, c.String("project"))
		if err != nil {
			return output(c, nil, err)
		}
		request.Plan = v1.PlanRequest{Scene: args[0], ProjectPath: project}
	}
	request.Plan.TerminalArgs = terminal
	if c.Bool("open") {
		if target != nil {
			previous, err := cli.SceneStatus(ctx, v1.SceneRequest{APIVersion: v1.Version, Target: *target})
			if err != nil {
				return output(c, nil, err)
			}
			if previous.Result == nil {
				return output(c, nil, browserArguments("--open requires a recorded scene"))
			}
			project := previous.Result.Instance.Plan.ManifestPath
			if previous.Result.Instance.Association != nil {
				project = previous.Result.Instance.Association.ProjectPath
			}
			if err := validateBrowserScene(c, project, previous.Result.Instance.Plan.Scene); err != nil {
				return output(c, nil, err)
			}
		} else {
			if err := validateBrowserScene(c, request.Plan.ProjectPath, request.Plan.Scene); err != nil {
				return output(c, nil, err)
			}
		}
	}
	if c.Bool("acknowledge-native-survivors") {
		request.AcknowledgeNativeSurvivors, err = nativeSurvivorAcknowledgement(ctx, cli, request.InstanceID, target)
		if err != nil {
			return output(c, nil, err)
		}
	}
	if c.String("config") != "" {
		request.Plan.ConfigPath, err = filepath.Abs(c.String("config"))
		if err != nil {
			return output(c, nil, err)
		}
	}
	if request.Attached {
		return observeLifecycle(ctx, c, cli, "run", func(ctx context.Context, c *urfave.Command, id *v1.LifecycleIdentity) error {
			request.Control = id
			return runAttached(ctx, c, cli, request.Options.StopGrace, func(start context.Context) (v1.InstanceResponse, error) { return cli.Run(start, request) })
		})
	}
	return observeLifecycle(ctx, c, cli, c.Name, func(ctx context.Context, c *urfave.Command, id *v1.LifecycleIdentity) error {
		request.Control = id
		var response v1.InstanceResponse
		switch c.Name {
		case "reset":
			response, err = cli.Reset(ctx, request)
		case "restart":
			response, err = cli.Restart(ctx, request)
		default:
			response, err = cli.Run(ctx, request)
		}
		if err != nil {
			return lifecycleOutput(ctx, c, nil, err)
		}
		return waitExecution(ctx, c, cli, request.Options, response, func() int { return 130 })
	})
}

func waitExecution(signalCtx context.Context, c *urfave.Command, cli *client.Client, options v1.ExecutionOptions, response v1.InstanceResponse, cancellationCode func() int) error {
	id := response.Instance.ID
	attempt := startupAttempt(response.Instance)
	manifestDrift, configDrift := response.ManifestDrift, response.ConfigDrift
	token := response.LeaseToken
	nativeAcknowledged := response.NativeSurvivorsAcknowledged
	previousStatus := ""
	for {
		response.NativeSurvivorsAcknowledged = nativeAcknowledged
		// Retain validated failure evidence before progress output can block observation.
		recordLifecycleOutcome(signalCtx, response, nil)
		if err := observedProgress(c, response.Instance, &previousStatus); err != nil {
			return err
		}
		if signalCtx.Err() != nil {
			if signalCtx.Value(lifecycleObservationKey{}) != nil {
				return observedFailure(c, response, signalCtx.Err())
			}
			grace := 10 * time.Second
			if options.StopGrace != "" {
				grace, _ = time.ParseDuration(options.StopGrace)
			}
			cleanup, cancel := context.WithTimeout(context.Background(), cleanupWait(grace))
			stopped, stopErr := cli.StopExecutionWithRequest(cleanup, v1.StopRequest{APIVersion: v1.Version, InstanceID: id, ExpectedAttempt: attempt})
			cancel()
			if stopErr != nil {
				return observedFailure(c, response, stopErr)
			}
			if stopped.Instance.ID != id || startupAttempt(stopped.Instance) != attempt {
				return observedFailure(c, response, startupConflict())
			}
			stopped.ManifestDrift, stopped.ConfigDrift = manifestDrift, configDrift
			response = stopped
			if err := lifecycleOutput(signalCtx, c, response, nil); err != nil {
				return err
			}
			return cancelledExit(response.Instance, cancellationCode())
		}
		if attempt == "" || startupAttempt(response.Instance) != attempt {
			return observedFailure(c, response, startupConflict())
		}
		if response.Instance.Status == v1.RuntimeReady {
			browserWarning(c, openBrowser(signalCtx, c, response.Instance))
			return startupOutput(signalCtx, c, cli, response)
		}
		switch response.Instance.Status {
		case v1.Succeeded:
			if err := lifecycleOutput(signalCtx, c, response, nil); err != nil {
				return err
			}
			return executionExit(response.Instance)
		case v1.Failed, v1.Interrupted, v1.Cancelled, v1.Stopped, v1.Destroyed:
			if err := lifecycleOutput(signalCtx, c, response, nil); err != nil {
				return err
			}
			return executionExit(response.Instance)
		}
		if response.Instance.Status == v1.Stopping {
			token = ""
		}
		if token != "" {
			expiry, err := time.Parse(time.RFC3339Nano, response.Instance.LeaseExpiresAt)
			if err != nil {
				return err
			}
			if time.Until(expiry) < 15*time.Second {
				renewed, renewErr := cli.Renew(signalCtx, id, token)
				if renewErr != nil {
					if signalCtx.Err() != nil {
						continue
					}
					current, inspectErr := cli.Inspect(signalCtx, id)
					if inspectErr == nil && current.Instance.ID == id && startupAttempt(current.Instance) == attempt && current.Instance.Status != v1.Starting && current.Instance.Status != v1.RuntimeReady {
						current.ManifestDrift, current.ConfigDrift = manifestDrift, configDrift
						response = current
						token = ""
						continue
					}
					return observedFailure(c, response, renewErr)
				}
				if renewed.Instance.ID != id || startupAttempt(renewed.Instance) != attempt {
					return observedFailure(c, response, startupConflict())
				}
				renewed.ManifestDrift, renewed.ConfigDrift = manifestDrift, configDrift
				response = renewed
			}
		}
		select {
		case <-signalCtx.Done():
			if signalCtx.Value(lifecycleObservationKey{}) != nil {
				return observedFailure(c, response, signalCtx.Err())
			}
			grace := 10 * time.Second
			if options.StopGrace != "" {
				grace, _ = time.ParseDuration(options.StopGrace)
			}
			cleanup, cancel := context.WithTimeout(context.Background(), cleanupWait(grace))
			stopped, stopErr := cli.StopExecutionWithRequest(cleanup, v1.StopRequest{APIVersion: v1.Version, InstanceID: id, ExpectedAttempt: attempt})
			cancel()
			if stopErr != nil {
				return observedFailure(c, response, stopErr)
			}
			if stopped.Instance.ID != id || startupAttempt(stopped.Instance) != attempt {
				return observedFailure(c, response, startupConflict())
			}
			stopped.ManifestDrift, stopped.ConfigDrift = manifestDrift, configDrift
			response = stopped
			if err := lifecycleOutput(signalCtx, c, response, nil); err != nil {
				return err
			}
			return cancelledExit(response.Instance, cancellationCode())
		case <-time.After(50 * time.Millisecond):
		}
		next, inspectErr := cli.Inspect(signalCtx, id)
		err := inspectErr
		if err != nil {
			if signalCtx.Err() != nil {
				continue
			}
			return observedFailure(c, response, err)
		}
		if next.Instance.ID != id || startupAttempt(next.Instance) != attempt {
			return observedFailure(c, response, startupConflict())
		}
		next.ManifestDrift, next.ConfigDrift = manifestDrift, configDrift
		response = next
	}
}

func writeLogRecord(c *urfave.Command, record v1.LogRecord) error {
	if c.Bool("json") {
		return json.NewEncoder(c.Writer).Encode(record)
	}
	payload := record.Message
	if record.Data != "" {
		data, err := base64.StdEncoding.DecodeString(record.Data)
		if err != nil {
			return err
		}
		payload = fmt.Sprintf("[binary %d bytes; base64 %s]", len(data), record.Data)
	}
	var rendered strings.Builder
	for _, line := range strings.Split(strings.TrimSuffix(payload, "\n"), "\n") {
		rendered.WriteString(formatHuman(humanColor(c.Writer), "%s %s %s %s/%s:\n  %s\n", record.Time, hID(record.InstanceID), hID(record.Attempt), hLabel(record.Component), record.Stream, line))
	}
	_, err := writeHuman(c.Writer, rendered.String())
	return err
}

func nativeSurvivorFlag() *urfave.BoolFlag {
	return &urfave.BoolFlag{Name: "acknowledge-native-survivors", OnlyOnce: true, Usage: "Accept data deletion despite previously relinquished native writers; survivors may corrupt deleted or replacement data"}
}

// Capture consent once; a stale acknowledgement must never be refreshed automatically.
func nativeSurvivorAcknowledgement(ctx context.Context, cli *client.Client, id string, target *v1.SceneTarget) (*v1.NativeSurvivorAcknowledgement, error) {
	var instance v1.Instance
	if target != nil {
		response, err := cli.SceneStatus(ctx, v1.SceneRequest{APIVersion: v1.Version, Target: *target})
		if err != nil {
			return nil, err
		}
		if response.Result == nil {
			return nil, &v1.PlanError{Code: "not_found", Message: "recorded scene is unavailable for native survivor acknowledgement"}
		}
		instance = response.Result.Instance
	} else {
		response, err := cli.Inspect(ctx, id)
		if err != nil {
			return nil, err
		}
		instance = response.Instance
	}
	ack := &v1.NativeSurvivorAcknowledgement{InstanceID: instance.ID, Attempt: startupAttempt(instance), History: instance.NativeOwnershipWarnings}
	if err := ack.Validate(); err != nil {
		return nil, err
	}
	return ack, nil
}
