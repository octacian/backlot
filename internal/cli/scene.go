package cli

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	v1 "github.com/octacian/backlot/api/v1"
	"github.com/octacian/backlot/internal/client"
	"github.com/octacian/backlot/internal/plan"
	urfave "github.com/urfave/cli/v3"
)

func sceneCommand() *urfave.Command {
	children := sceneDiscoveryCommands()
	for _, name := range []string{"start", "status", "stop"} {
		flags := append(daemonFlags(false), &urfave.StringFlag{Name: "project", Usage: "Exact project directory or recognized manifest path (default: resolve from working directory)"})
		if name == "start" {
			flags = append(flags, browserFlags()...)
			flags = append(flags, &urfave.BoolFlag{Name: "attached", OnlyOnce: true, Usage: "Own a new attempt (default in human interactive terminals); Ctrl+C stops, d detaches after readiness"}, &urfave.BoolFlag{Name: "detached", Aliases: []string{"d"}, OnlyOnce: true, Usage: "Return at readiness and leave runtime running"}, &urfave.StringFlag{Name: "config", Usage: "Machine configuration path (default: per-user configuration)"}, &urfave.StringFlag{Name: "startup-timeout", Value: defaultStartupTimeout, Usage: "Startup budget; 0s is unlimited"}, &urfave.StringFlag{Name: "job-timeout", Value: defaultJobTimeout, Usage: "Job budget; 0s is unlimited"}, &urfave.StringFlag{Name: "stop-grace", Value: defaultStopGrace, Usage: "Grace before cleanup escalation"})
		}
		if name == "status" {
			flags = append(flags, statusFollowFlags()...)
		}
		argsUsage, argumentHelp := "<scene>", ""
		if name == "start" {
			argsUsage += " [-- args...]"
			argumentHelp = "Arguments append literally to args_component for this invocation only; a nonempty tail refuses active work. "
		}
		children = append(children, &urfave.Command{Name: name, Description: "Example: backlot scene " + name + " dev\n" + argumentHelp + "Named scenes resolve within the selected checkout; use status/inspect with an instance ID for exact recorded state. Interruption cancels initiated work at safe checkpoints; joining an existing start only observes it. Second Ctrl-C leaves initiated-work observation while cleanup may continue.", ArgsUsage: argsUsage, Usage: map[string]string{"start": "Start attached in a human terminal; --detached returns at readiness", "status": "Read a named persistent scene; --follow observes without lifecycle ownership", "stop": "Stop a recorded persistent scene, releasing unused instance networks and retaining data; cleanup failures can be retried; current manifest is not required"}[name], Flags: flags, Action: sceneAction})
	}
	for _, command := range runtimeCommands() {
		if command.Name != "restart" && command.Name != "reset" && command.Name != "destroy" {
			continue
		}
		command.ArgsUsage = "<scene>"
		if command.Name != "destroy" {
			command.ArgsUsage += " [-- args...]"
		}
		command.Description = strings.Replace(command.Description, "backlot "+command.Name+" INSTANCE_ID", "backlot scene "+command.Name+" dev", 1)
		if command.Name == "destroy" {
			filtered := command.Flags[:0]
			for _, flag := range command.Flags {
				if flag.Names()[0] != "acknowledge-unknown-container-creates" {
					filtered = append(filtered, flag)
				}
			}
			command.Flags = filtered
			command.Description += "\nUse export --allow-partial when evidence is incomplete."
		}
		command.Description += "\nSelect exactly one recorded persistent scene; --project selects its recorded project."
		command.Flags = append(command.Flags, &urfave.StringFlag{Name: "project", Usage: "Exact project directory or recognized manifest path (default: working directory)"})
		children = append(children, command)
	}
	return &urfave.Command{Name: "scene", Usage: "Discover declarations and manage recorded persistent scenes", Commands: children}
}

func sceneAction(ctx context.Context, c *urfave.Command) error {
	if err := validateBrowserFlags(c); err != nil {
		return output(c, nil, err)
	}
	if c.Name == "start" && c.IsSet("attached") && c.IsSet("detached") {
		return output(c, nil, &v1.PlanError{Code: "invalid_arguments", Message: "--attached and --detached cannot be combined"})
	}
	if c.Args().Len() == 0 || c.Name != "start" && c.Args().Len() != 1 {
		return output(c, nil, &v1.PlanError{Code: "invalid_arguments", Message: "scene command requires one scene name"})
	}
	target := v1.SceneTarget{Scene: c.Args().First()}
	var err error
	target.CWD, err = os.Getwd()
	if err != nil {
		return output(c, nil, err)
	}
	if c.String("project") != "" {
		target.ProjectPath, err = filepath.Abs(c.String("project"))
		if err != nil {
			return output(c, nil, err)
		}
	}
	if err := target.Validate(); err != nil {
		return output(c, nil, err)
	}
	if c.Name == "status" {
		if _, err := statusFollowOptions(c); err != nil {
			return output(c, nil, err)
		}
		if c.Bool("follow") {
			return followStatus(ctx, c, v1.SceneRequest{APIVersion: v1.Version, Target: target})
		}
	}
	if c.Bool("open") {
		_, project, err := plan.Discover(target.CWD, target.ProjectPath)
		if err != nil {
			return output(c, nil, err)
		}
		if err := validateBrowserScene(c, project, target.Scene); err != nil {
			return output(c, nil, err)
		}
	}
	cli, err := runtimeClient(c)
	if err != nil {
		return output(c, nil, err)
	}
	defer cli.Close()
	request := v1.SceneRequest{APIVersion: v1.Version, Target: target}
	if c.Name != "start" && !c.Bool("follow") {
		var response v1.SceneResponse
		if c.Name == "stop" {
			return observeLifecycle(ctx, c, cli, "scene/stop", func(ctx context.Context, c *urfave.Command, id *v1.LifecycleIdentity) error {
				request.Control = id
				response, err := cli.StopScene(ctx, request)
				if err != nil {
					return lifecycleOutput(ctx, c, nil, err)
				}
				return lifecycleSceneOutput(ctx, c, response)
			})
		} else {
			response, err = cli.SceneStatus(ctx, request)
		}
		if err != nil {
			return output(c, nil, err)
		}
		return sceneOutput(c, response, nil)
	}
	return observeLifecycle(ctx, c, cli, "scene/start", func(ctx context.Context, c *urfave.Command, id *v1.LifecycleIdentity) error {
		return startScene(ctx, c, cli, target, c.Args().Tail(), nil, id)
	})
}

func statusFollowFlags() []urfave.Flag {
	return []urfave.Flag{&urfave.BoolFlag{Name: "follow", Usage: "Observe initial and changed sampled status"}, &urfave.DurationFlag{Name: "interval", Value: time.Second, Usage: "Sample interval (100ms through 1m)"}, &urfave.DurationFlag{Name: "duration", Value: 30 * time.Minute, Usage: "Total follow budget (1s through 24h)"}}
}

func statusFollowOptions(c *urfave.Command) (client.SceneFollowOptions, error) {
	options := client.SceneFollowOptions{Interval: c.Duration("interval"), Duration: c.Duration("duration")}
	if !c.Bool("follow") && (c.IsSet("interval") || c.IsSet("duration")) {
		return options, &v1.PlanError{Code: "invalid_arguments", Message: "--interval and --duration require --follow"}
	}
	if c.Bool("follow") {
		if options.Interval == 0 || options.Duration == 0 {
			return options, &v1.PlanError{Code: "invalid_observation", Message: "follow interval and duration must be positive and bounded"}
		}
		return options, options.Validate()
	}
	return options, nil
}

func followStatus(ctx context.Context, c *urfave.Command, request v1.SceneRequest) error {
	options, err := statusFollowOptions(c)
	if err != nil {
		return output(c, nil, err)
	}
	cli, err := runtimeClient(c)
	if err != nil {
		return sceneFollowError(c, err)
	}
	defer cli.Close()
	// One joined signal owner for both named and exact-ID observation. Cancellation
	// only stops sampling; it never invokes runtime cleanup or lease renewal.
	signalCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(signals)
	done := make(chan struct{})
	exitCode := 130
	go func() {
		defer close(done)
		select {
		case received := <-signals:
			if received == syscall.SIGTERM {
				exitCode = 143
			}
			cancel()
		case <-signalCtx.Done():
		}
	}()
	err = cli.FollowScene(signalCtx, request, options, func(record v1.SceneFollowRecord) error { return sceneRecord(c, record) })
	cancel()
	<-done
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return &ExitError{Code: exitCode}
	}
	return err
}

func sceneFollowError(c *urfave.Command, err error) error {
	detail := &v1.PlanError{Code: "observation_failed", Message: "cannot begin status observation"}
	var typed *v1.PlanError
	if errors.As(err, &typed) {
		detail = typed
	}
	if writeErr := sceneRecord(c, v1.SceneFollowRecord{APIVersion: v1.Version, Type: "error", Time: time.Now().UTC().Format(time.RFC3339Nano), Error: detail}); writeErr != nil {
		return writeErr
	}
	return err
}

func sceneRecord(c *urfave.Command, record v1.SceneFollowRecord) error {
	if c.Bool("json") {
		return json.NewEncoder(c.Writer).Encode(record)
	}
	if record.Snapshot != nil {
		if err := sceneOutput(c, *record.Snapshot, nil); err != nil {
			return err
		}
	}
	if record.Error != nil {
		_, err := humanPrintln(c.ErrWriter, hFailure(record.Error.Error()))
		return err
	}
	if record.Reason == "" {
		return nil
	}
	_, err := humanPrintf(c.Writer, "%s %s\n", hLabel("Observation"), record.Reason)
	return err
}

func sceneOutput(c *urfave.Command, response v1.SceneResponse, err error) error {
	if err != nil {
		if response.Result == nil {
			return output(c, nil, err)
		}
		response.Error = observationError(err)
		observed := lastObserved(*response.Result, err)
		observed.Error = nil
		response.Result = &observed
		if writeErr := sceneOutput(c, response, nil); writeErr != nil {
			return writeErr
		}
		return err
	}
	if c.Bool("json") {
		return json.NewEncoder(c.Writer).Encode(response)
	}
	if _, err := humanPrintln(c.Writer, hLabel("Scene:"), hStatus(response.Outcome)); err != nil {
		return err
	}
	if response.Result != nil {
		if err := output(c, *response.Result, nil); err != nil {
			return err
		}
	}
	if response.Error != nil {
		_, err := humanPrintln(c.ErrWriter, hFailure(response.Error))
		return err
	}
	return nil
}

func startScene(ctx context.Context, c *urfave.Command, cli *client.Client, target v1.SceneTarget, terminal []string, signals <-chan os.Signal, controls ...*v1.LifecycleIdentity) error {
	request := v1.SceneStartRequest{Attached: selectedAttachment(ctx, c), APIVersion: v1.Version, CWD: target.CWD, Plan: v1.PlanRequest{Scene: target.Scene, ProjectPath: target.ProjectPath, TerminalArgs: terminal}, Options: v1.ExecutionOptions{StartupTimeout: c.String("startup-timeout"), JobTimeout: c.String("job-timeout"), StopGrace: c.String("stop-grace")}}
	if c.String("config") != "" {
		var err error
		request.Plan.ConfigPath, err = filepath.Abs(c.String("config"))
		if err != nil {
			return output(c, nil, err)
		}
	}
	if len(controls) > 0 {
		request.Control = controls[0]
	}
	if request.Attached {
		return runAttached(ctx, c, cli, request.Options.StopGrace, func(start context.Context) (v1.InstanceResponse, error) {
			response, err := cli.StartScene(start, request)
			if err != nil {
				return v1.InstanceResponse{}, err
			}
			return *response.Result, nil
		})
	}
	startCtx := context.WithoutCancel(ctx)
	if request.Control != nil {
		startCtx = ctx
	}
	response, err := cli.StartScene(startCtx, request)
	if err != nil {
		return output(c, nil, err)
	}
	id := response.Result.Instance.ID
	attempt := startupAttempt(response.Result.Instance)
	checkout := response.Checkout
	canonicalTarget := response.CanonicalTarget
	driftManifest, driftConfig := response.Result.ManifestDrift, response.Result.ConfigDrift
	cancelStart := func(code int) error {
		grace, _ := time.ParseDuration(request.Options.StopGrace)
		cleanup, cancel := context.WithTimeout(context.Background(), cleanupWait(grace))
		defer cancel()
		result, err := cli.StopExecutionWithRequest(cleanup, v1.StopRequest{APIVersion: v1.Version, InstanceID: id, ExpectedAttempt: attempt})
		if err != nil {
			return sceneOutput(c, response, err)
		}
		if result.Instance.ID != id || startupAttempt(result.Instance) != attempt {
			return sceneOutput(c, response, startupConflict())
		}
		result.ManifestDrift, result.ConfigDrift = driftManifest, driftConfig
		response.Result = &result
		if err := lifecycleSceneOutput(ctx, c, response); err != nil {
			return err
		}
		return cancelledExit(result.Instance, code)
	}
	previousStatus := ""
	for {
		// Retain validated failure evidence before progress output can block observation.
		recordLifecycleOutcome(ctx, response, nil)
		if err := observedProgress(c, response.Result.Instance, &previousStatus); err != nil {
			return err
		}
		instance := response.Result.Instance
		select {
		case received := <-signals:
			code := 130
			if received == syscall.SIGTERM {
				code = 143
			}
			return cancelStart(code)
		default:
		}
		if attempt == "" || startupAttempt(instance) != attempt {
			return sceneOutput(c, response, startupConflict())
		}
		switch instance.Status {
		case v1.RuntimeReady:
			browserWarning(c, openBrowser(ctx, c, instance))
			if len(instance.Plan.StartupDetails) > 0 {
				summaryCtx, cancel := context.WithCancel(ctx)
				joined := make(chan struct{})
				go func() {
					defer close(joined)
					select {
					case <-signals:
						cancel()
					case <-summaryCtx.Done():
					}
				}()
				response.Result.StartupDetails = startupSummary(summaryCtx, cli, *response.Result)
				cancel()
				<-joined
			}
			if err := lifecycleSceneOutput(ctx, c, response); err != nil {
				return err
			}
			return startupDetailsOutput(c, response.Result.StartupDetails)
		case v1.Failed, v1.Interrupted, v1.Cancelled, v1.Stopped, v1.Destroyed:
			if err := lifecycleSceneOutput(ctx, c, response); err != nil {
				return err
			}
			return executionExit(instance)
		}
		timer := time.NewTimer(50 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			if request.Control != nil {
				return sceneOutput(c, response, ctx.Err())
			}
			return cancelStart(130)
		case received := <-signals:
			timer.Stop()
			code := 130
			if received == syscall.SIGTERM {
				code = 143
			}
			return cancelStart(code)
		case <-timer.C:
		}
		next, inspectErr := cli.SceneStatus(ctx, v1.SceneRequest{APIVersion: v1.Version, Target: v1.SceneTarget{InstanceID: instance.ID}})
		err = inspectErr
		if err != nil {
			if ctx.Err() != nil && request.Control == nil {
				return cancelStart(130)
			}
			return sceneOutput(c, response, err)
		}
		if next.Result == nil || next.Result.Instance.ID != id || startupAttempt(next.Result.Instance) != attempt || next.DaemonGeneration != response.DaemonGeneration {
			return sceneOutput(c, response, startupConflict())
		}
		response = next
		response.Checkout = checkout
		response.CanonicalTarget = canonicalTarget
		response.Result.ManifestDrift, response.Result.ConfigDrift = driftManifest, driftConfig
	}
}

func namedLifecycleTarget(c *urfave.Command) (*v1.SceneTarget, error) {
	if len(c.Lineage()) < 2 || c.Lineage()[1].Name != "scene" {
		return nil, nil
	}
	cwd, err := os.Getwd()
	if err != nil {
		return nil, err
	}
	target := &v1.SceneTarget{Scene: c.Args().First(), CWD: cwd}
	if c.String("project") != "" {
		target.ProjectPath, err = filepath.Abs(c.String("project"))
		if err != nil {
			return nil, err
		}
	}
	return target, target.Validate()
}
