package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	v1 "github.com/octacian/backlot/api/v1"
	"github.com/octacian/backlot/internal/client"
	"github.com/octacian/backlot/internal/daemon"
	urfave "github.com/urfave/cli/v3"
	"golang.org/x/term"
)

func attachedRecord(c *urfave.Command, record v1.AttachedRecord) error {
	if c.Bool("json") {
		return json.NewEncoder(c.Writer).Encode(record)
	}
	if record.Log != nil {
		return writeLogRecord(c, *record.Log)
	}
	if record.Error != nil {
		if _, err := humanPrintln(c.ErrWriter, hFailure(record.Error)); err != nil {
			return err
		}
	}
	if record.Gap != "" {
		_, err := humanPrintln(c.ErrWriter, hWarning(record.Gap))
		return err
	}
	if _, err := humanPrintln(c.Writer, hLabel("Attached:"), record.Type); err != nil {
		return err
	}
	if record.Result != nil {
		if err := output(c, *record.Result, nil); err != nil {
			return err
		}
		return startupDetailsOutput(c, record.Result.StartupDetails)
	}
	return nil
}

// cleanupWait outlasts the daemon's owner join so its typed result, not a client
// deadline, reports slow cleanup.
func cleanupWait(grace time.Duration) time.Duration { return daemon.OwnerJoin(grace) + 10*time.Second }

func runAttached(ctx context.Context, c *urfave.Command, cli *client.Client, graceText string, start func(context.Context) (v1.InstanceResponse, error)) (err error) {
	var pendingBrowserWarning string
	input, _ := ctx.Value(attachedInputKey{}).(*attachedInput)
	presentation, _ := ctx.Value(attachedPresentationKey{}).(*attachedPresentation)
	present := func(record v1.AttachedRecord) error {
		if presentation != nil {
			return presentation.Present(record)
		}
		return attachedRecord(c, record)
	}
	finishBrowserWarning := func() {
		if pendingBrowserWarning != "" {
			// Only acknowledged release or terminal settlement permits a potentially
			// blocking optional warning. Its write failure cannot revive authority.
			if presentation != nil {
				if _, bounded := presentation.sink.(*os.File); bounded {
					presentation.notice("Warning: " + pendingBrowserWarning)
					pendingBrowserWarning = ""
					return
				}
			}
			_ = present(v1.AttachedRecord{APIVersion: v1.Version, Type: "warning", Gap: pendingBrowserWarning})
			pendingBrowserWarning = ""
		}
	}
	resize := make(chan os.Signal, 1)
	if presentation != nil && presentation.sink != nil {
		signal.Notify(resize, syscall.SIGWINCH)
		defer signal.Stop(resize)
	}
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(signals)
	// Acceptance returns authority even when a signal arrives during the request.
	response, err := start(context.WithoutCancel(ctx))
	if err != nil {
		var detail *v1.PlanError
		if errors.As(err, &detail) && detail.Code == "conflict" {
			copy := *detail
			copy.Message += "; attached starts cannot adopt existing runtime: use scene start --detached to ensure it, or status/logs to observe it"
			err = &copy
		}
		return output(c, nil, err)
	}
	manifestDrift, configDrift := response.ManifestDrift, response.ConfigDrift
	a := response.Attachment
	response.Attachment = nil
	request := v1.AttachedRequest{APIVersion: v1.Version, InstanceID: response.Instance.ID, Owner: a.Owner}
	grace, _ := time.ParseDuration(graceText)
	cleanupAttempted := false
	releaseRequested := false
	cleanup := func() (v1.SceneResponse, error) {
		cleanupAttempted = true
		bounded, cancel := context.WithTimeout(context.Background(), cleanupWait(grace))
		defer cancel()
		return cli.Attached(bounded, request, true)
	}
	// Errors (including a closed output pipe) never leave a renewing owner behind.
	defer func() {
		if err == nil {
			return
		}
		var stopped v1.SceneResponse
		var cleanupErr error
		if !cleanupAttempted && !releaseRequested {
			stopped, cleanupErr = cleanup()
		}
		if cleanupErr == nil && stopped.Result != nil && stopped.Result.Instance.ID == request.InstanceID && startupAttempt(stopped.Result.Instance) == request.Owner.Attempt {
			response = *stopped.Result
			response.ManifestDrift, response.ConfigDrift = manifestDrift, configDrift
		}
		var exit *ExitError
		if !errors.As(err, &exit) || cleanupErr != nil {
			cause := err
			if cleanupErr != nil {
				cause = cleanupErr
			}
			observed := lastObserved(response, cause)
			observed.Error = nil
			if writeErr := present(v1.AttachedRecord{APIVersion: v1.Version, Type: "failure", Result: &observed, Error: observationError(cause)}); writeErr != nil {
				err = errors.Join(err, writeErr)
			}
		}
		if cleanupErr != nil {
			err = fmt.Errorf("attached cleanup result unavailable: %w", cleanupErr)
		}
	}()
	emit := func(kind string, result *v1.InstanceResponse, log *v1.LogRecord, gap string) error {
		return present(v1.AttachedRecord{APIVersion: v1.Version, Type: kind, Result: result, Log: log, Gap: gap})
	}
	lease, _ := time.ParseDuration(a.LeaseDuration)
	interval := min(100*time.Millisecond, lease/4)
	logs := v1.LogsRequest{APIVersion: v1.Version, InstanceID: request.InstanceID}
	previous := v1.InstanceStatus("")
	summaryEmitted := false
	pendingCode := 0
	for {
		recordLifecycleOutcome(ctx, response, nil)
		code := pendingCode
		pendingCode = 0
		select {
		case received := <-signals:
			code = 130
			if received == syscall.SIGTERM {
				code = 143
			}
		default:
			if ctx.Err() != nil {
				code = 130
			}
		}
		if code != 0 {
			stopped, stopErr := cleanup()
			if stopErr != nil {
				return stopErr
			}
			if stopped.Result == nil || stopped.Result.Instance.ID != request.InstanceID || startupAttempt(stopped.Result.Instance) != request.Owner.Attempt {
				return startupConflict()
			}
			response = *stopped.Result
			response.ManifestDrift, response.ConfigDrift = manifestDrift, configDrift
		}
		if code == 0 && input != nil {
			detach, inputErr := input.read(previous == v1.RuntimeReady && response.Instance.Status == v1.RuntimeReady)
			if inputErr != nil {
				return fmt.Errorf("read attached terminal input: %w", inputErr)
			}
			if detach {
				// After dispatch, an unusable acknowledgement is unknown. Never
				// turn it into a second mutation through deferred cancellation.
				releaseRequested = true
				bounded, cancel := context.WithTimeout(context.WithoutCancel(ctx), min(lease/4, 5*time.Second))
				released, releaseErr := cli.DetachAttached(bounded, request)
				cancel()
				if releaseErr != nil {
					return releaseErr
				}
				if state, _ := ctx.Value(lifecycleObservationKey{}).(*lifecycleObservation); state != nil {
					state.mu.Lock()
					state.complete, state.detached = true, &released.Result
					state.mu.Unlock()
				}
				finishBrowserWarning()
				return nil
			}
		}
		recordLifecycleOutcome(ctx, response, nil)
		instance := response.Instance
		result := instance.Execution
		terminal := instance.Status != v1.Starting && instance.Status != v1.RuntimeReady && instance.Status != v1.Stopping
		failed := result == nil || result.Failure != "" || result.CollectionFailure != "" || result.CleanupFailure != "" || instance.Status == v1.Failed || instance.Status == v1.Interrupted
		if instance.Status != previous && !terminal {
			kind := string(instance.Status)
			if kind != "starting" && kind != "ready" {
				kind = "stopping"
			}
			ready := response
			if kind == "ready" && !summaryEmitted && len(instance.Plan.StartupDetails) > 0 {
				signalCtx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
				bounded, cancel := context.WithTimeout(signalCtx, min(lease/4, 5*time.Second))
				ready.StartupDetails = startupSummary(bounded, cli, response)
				cancel()
				interrupted := signalCtx.Err() != nil
				if interrupted {
					stop()
					continue
				}
				// Recheck ownership/readiness after private reads without retaining hydrated values.
				bounded, cancel = context.WithTimeout(signalCtx, min(lease/4, 5*time.Second))
				next, renewErr := cli.Attached(bounded, request, false)
				cancel()
				interrupted = signalCtx.Err() != nil
				stop()
				if interrupted {
					continue
				}
				if renewErr != nil {
					return renewErr
				}
				if next.Result == nil || next.Result.Instance.ID != request.InstanceID || startupAttempt(next.Result.Instance) != request.Owner.Attempt {
					return startupConflict()
				}
				response = *next.Result
				response.ManifestDrift, response.ConfigDrift = manifestDrift, configDrift
				if response.Instance.Status != v1.RuntimeReady {
					continue
				}
			}
			select {
			case received := <-signals:
				pendingCode = 130
				if received == syscall.SIGTERM {
					pendingCode = 143
				}
				continue
			default:
				if ctx.Err() != nil {
					continue
				}
			}
			if input != nil && kind == "ready" {
				// Discard startup typeahead before advertising the ready-only key.
				if _, inputErr := input.read(false); inputErr != nil {
					return fmt.Errorf("read attached terminal input: %w", inputErr)
				}
			}
			if kind == "ready" && !summaryEmitted && c.Bool("open") {
				var activationErr error
				response, pendingBrowserWarning, activationErr = openAttachedBrowser(ctx, c, cli, request, response, lease)
				if activationErr != nil {
					return activationErr
				}
				if response.Instance.Status != v1.RuntimeReady {
					continue
				}
				ready.Instance = response.Instance
				if pendingBrowserWarning != "" && presentation != nil {
					if _, bounded := presentation.sink.(*os.File); bounded && presentation.notice("Warning: "+pendingBrowserWarning) {
						pendingBrowserWarning = ""
					}
				}
			}
			if err = emit(kind, &ready, nil, ""); err != nil {
				return err
			}
			if input != nil {
				legend := "Ctrl+C: stop"
				if kind == "ready" {
					legend = "d: detach | Ctrl+C: stop"
				}
				if presentation != nil {
					if err := presentation.SetLegend(legend); err != nil {
						return err
					}
				} else if _, err := humanPrintf(c.Writer, "Controls: %s\n", legend); err != nil {
					return err
				}
			}
			summaryEmitted = summaryEmitted || kind == "ready"
			previous = instance.Status
		}
		drainCtx := ctx
		if terminal {
			bounded, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancel()
			drainCtx = bounded
		}
		// One bounded page per live iteration; a settled attempt drains available pages.
		for {
			bounded, cancel := context.WithTimeout(drainCtx, min(lease/4, 5*time.Second))
			page, logErr := cli.Logs(bounded, logs)
			cancel()
			if logErr != nil {
				return logErr
			}
			for _, record := range page.Records {
				if record.Attempt == request.Owner.Attempt {
					if err = emit("log", nil, &record, ""); err != nil {
						return err
					}
				}
			}
			if page.Gap != "" {
				if err = emit("gap", nil, nil, page.Gap); err != nil {
					return err
				}
			}
			for _, warning := range page.NativeOwnershipWarnings {
				if err = emit("warning", nil, nil, warning.Message); err != nil {
					return err
				}
			}
			before := logs.Offset
			logs.Offset = page.NextOffset
			if !terminal || logs.Offset == before {
				break
			}
		}
		if terminal {
			finishBrowserWarning()
			kind := "stopped"
			if failed {
				kind = "failure"
			}
			if err = emit(kind, &response, nil, ""); err != nil {
				return err
			}
			if failed {
				return &ExitError{Code: 1}
			}
			if code != 0 {
				return &ExitError{Code: code}
			}
			if instance.Status != v1.Stopped && instance.Status != v1.Destroyed {
				return &ExitError{Code: 1}
			}
			return nil
		}
		timer := time.NewTimer(interval)
		select {
		case <-timer.C:
		case <-resize:
			timer.Stop()
			if presentation != nil {
				f := terminalFile(presentation.sink)
				width, height, sizeErr := term.GetSize(int(f.Fd()))
				if sizeErr != nil {
					width, height = 0, 0
				}
				if resizeErr := presentation.Resize(width, height); resizeErr != nil {
					return resizeErr
				}
			}
		case received := <-signals:
			timer.Stop()
			pendingCode = 130
			if received == syscall.SIGTERM {
				pendingCode = 143
			}
		case <-ctx.Done():
			timer.Stop()
		}
		if pendingCode != 0 || ctx.Err() != nil {
			continue
		}
		bounded, cancel := context.WithTimeout(ctx, min(lease/4, 5*time.Second))
		next, renewErr := cli.Attached(bounded, request, false)
		cancel()
		if renewErr != nil {
			if ctx.Err() != nil {
				continue
			}
			return renewErr
		}
		if next.Result == nil || next.Result.Instance.ID != request.InstanceID || startupAttempt(next.Result.Instance) != request.Owner.Attempt {
			return startupConflict()
		}
		response = *next.Result
		response.ManifestDrift, response.ConfigDrift = manifestDrift, configDrift
	}
}

// openAttachedBrowser borrows only a bounded fraction of a freshly renewed
// exact owner's lease. Anchor the pause to request start, not reply arrival, and
// reserve leader-join time before renewing again; optional desktop work must not
// consume the time needed to preserve runtime ownership.
func openAttachedBrowser(ctx context.Context, c *urfave.Command, cli *client.Client, request v1.AttachedRequest, response v1.InstanceResponse, lease time.Duration) (v1.InstanceResponse, string, error) {
	manifestDrift, configDrift := response.ManifestDrift, response.ConfigDrift
	refresh := func() (time.Time, error) {
		started := time.Now()
		bounded, cancel := context.WithTimeout(ctx, min(lease/4, 5*time.Second))
		next, err := cli.Attached(bounded, request, false)
		cancel()
		if err != nil {
			return started, err
		}
		if next.Result == nil || next.Result.Instance.ID != request.InstanceID || startupAttempt(next.Result.Instance) != request.Owner.Attempt {
			return started, startupConflict()
		}
		response = *next.Result
		response.ManifestDrift, response.ConfigDrift = manifestDrift, configDrift
		return started, nil
	}
	started, err := refresh()
	if err != nil || response.Instance.Status != v1.RuntimeReady {
		return response, "", err
	}
	pause := min(lease/4, 5*time.Second, time.Until(started.Add(lease/2)))
	warning := openBrowserWithBudget(ctx, c, response.Instance, pause)
	_, err = refresh()
	return response, warning, err
}
