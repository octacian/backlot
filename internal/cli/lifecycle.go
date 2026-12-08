package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	v1 "github.com/octacian/backlot/api/v1"
	"github.com/octacian/backlot/internal/client"
	urfave "github.com/urfave/cli/v3"
)

type lifecycleObservationKey struct{}

// releasedOutputError carries only the closed output owner to main. Unwrap keeps
// the original classification; it grants no runtime or cancellation authority.
type releasedOutputError struct {
	cause error
	owner *attachedPresentation
}

// Error retains the original diagnostic text without exposing the owner.
func (e *releasedOutputError) Error() string { return e.cause.Error() }

// Unwrap retains the original exit and error classification.
func (e *releasedOutputError) Unwrap() error { return e.cause }

type lifecycleObservation struct {
	mu               sync.Mutex
	failed, complete bool
	attached         bool
	detached         *v1.InstanceResponse
}
type lifecycleWriter struct {
	mu     *sync.Mutex
	writer io.Writer
}

func (w lifecycleWriter) Write(data []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.writer.Write(data)
}

// lifecycleOutput records outcome before output can block. Observer escape cannot
// turn an already known application or cleanup failure into a clean signal exit.
func lifecycleOutput(ctx context.Context, c *urfave.Command, value any, err error) error {
	recordLifecycleOutcome(ctx, value, err)
	return output(c, value, err)
}
func recordLifecycleOutcome(ctx context.Context, value any, err error) {
	if observation, _ := ctx.Value(lifecycleObservationKey{}).(*lifecycleObservation); observation != nil {
		observation.mu.Lock()
		if err != nil && !lifecycleInterruption(err) {
			observation.failed = true
		}
		var instance *v1.Instance
		switch result := value.(type) {
		case v1.DoctorResponse:
			observation.failed = observation.failed || !result.Healthy
			observation.complete = true
		case v1.ExportResponse:
			exported := result.Result
			observation.failed = observation.failed || exported.Failure != "" || exported.CollectionFailure != "" || exported.CleanupFailure != "" || exported.TerminalExitCode != nil && *exported.TerminalExitCode != 0
			observation.complete = err == nil
		case v1.CleanupRecord:
			observation.failed = observation.failed || result.Type == "target" && (result.Outcome == "failed" || result.Outcome == "unresolved") || result.Resource != nil && (result.Resource.Outcome == "failed" || result.Resource.Outcome == "unresolved")
			if result.Summary != nil {
				observation.complete = true
				observation.failed = observation.failed || result.Summary.Failed > 0 || result.Summary.Unresolved > 0
			}
		case v1.InstanceResponse:
			instance = &result.Instance
		case v1.SceneResponse:
			if result.Result != nil {
				instance = &result.Result.Instance
			}
		default:
			observation.complete = err == nil
		}
		if instance != nil && instance.Execution != nil {
			result := instance.Execution
			// Cancelled terminal codes describe interruption, not an independent job failure.
			// Failures observed before cancellation remain latched.
			observation.failed = observation.failed || result.Failure != "" || result.CollectionFailure != "" || result.CleanupFailure != "" || result.TerminalExitCode != nil && *result.TerminalExitCode != 0 && !result.Cancelled
			observation.complete = observation.complete || instance.Status == v1.RuntimeReady && !observation.attached || instance.Status != v1.RuntimeReady && instance.Status != v1.Starting && instance.Status != v1.Stopping
		}
		observation.mu.Unlock()
	}
}
func lifecycleInterruption(err error) bool {
	var detail *v1.PlanError
	if errors.As(err, &detail) {
		switch detail.Code {
		case "cancelled", "export_interrupted", "result_unknown", "completion_unknown", "daemon_unavailable", "invalid_response", "observation_failed":
			return true
		}
	}
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}

// observeLifecycle only owns signal intent and observation. Domain adapters retain
// their existing requests, output and lease/attachment rules; no effects are retried.
func observeLifecycle(ctx context.Context, c *urfave.Command, cli *client.Client, kind string, run func(context.Context, *urfave.Command, *v1.LifecycleIdentity) error, provided ...<-chan os.Signal) (resultErr error) {
	var state *lifecycleObservation
	var presentation *attachedPresentation
	summaryCommand := c
	// Registered first: input and screen restoration precede the final detached
	// summary. Once acknowledged, output failure cannot reacquire cleanup authority.
	defer func() {
		if state == nil {
			return
		}
		state.mu.Lock()
		detached := state.detached
		state.mu.Unlock()
		if detached != nil {
			text := formatHuman(humanColor(summaryCommand.Writer), "Detached %s; scene remains running.\nStop: %s\n", hID(detached.Instance.ID), hCommand(scopedCommand(summaryCommand, "stop", detached.Instance.ID)))
			var err error
			if presentation != nil {
				err = presentation.finalSummary(text)
			} else {
				_, err = writeHuman(summaryCommand.Writer, text)
			}
			resultErr = errors.Join(resultErr, err)
			if resultErr != nil && presentation != nil {
				resultErr = &releasedOutputError{cause: resultErr, owner: presentation}
			}
		}
	}()
	var signals <-chan os.Signal
	if len(provided) > 0 {
		signals = provided[0]
	} else {
		notifications := make(chan os.Signal, 2)
		signal.Notify(notifications, os.Interrupt, syscall.SIGTERM)
		defer signal.Stop(notifications)
		signals = notifications
	}
	setup, cancelSetup := context.WithCancel(ctx)
	defer cancelSetup()
	type reserved struct {
		response v1.LifecycleControlResponse
		err      error
	}
	reservation := make(chan reserved, 1)
	go func() {
		response, err := cli.LifecycleControl(setup, v1.LifecycleControlRequest{APIVersion: v1.Version, Contract: v1.LifecycleContract, Kind: kind})
		reservation <- reserved{response, err}
	}()
	var control v1.LifecycleControlResponse
	select {
	case r := <-reservation:
		if r.err != nil {
			return output(c, nil, r.err)
		}
		control = r.response
	case sig := <-signals:
		if sig == syscall.SIGTERM {
			return &ExitError{Code: 143}
		}
		return &ExitError{Code: 130}
	}
	attached := attachedMode(c)
	interactive := interactiveAttachment(c)
	if attached && !c.Bool("json") {
		presentation = newAttachedPresentation(c)
		defer closeAttachedPresentation(presentation, &resultErr)
		if presentation.sink != nil {
			ctx = context.WithValue(ctx, attachedPresentationKey{}, presentation)
			c = presentation.outputCommand()
		}
	}
	if attached && interactive {
		input, err := newAttachedInput()
		if err != nil {
			return output(c, nil, fmt.Errorf("configure attached terminal input: %w", err))
		}
		defer func() { resultErr = errors.Join(resultErr, input.Close()) }()
		ctx = context.WithValue(ctx, attachedInputKey{}, input)
	}
	observation, stop := context.WithCancel(ctx)
	defer stop()
	if presentation != nil {
		presentation.outputContext = observation
	}
	state = &lifecycleObservation{attached: attached}
	observation = context.WithValue(observation, lifecycleObservationKey{}, state)
	var outputMu sync.Mutex
	worker := *c
	worker.Writer = lifecycleWriter{mu: &outputMu, writer: c.Writer}
	done := make(chan error, 1)
	go func() { done <- run(observation, &worker, &control.Identity) }()
	type cancellation struct{ state string }
	cancelled := make(chan cancellation, 1)
	interrupted, settled, controlDone := false, false, false
	status := "unknown"
	code := 130
	var result error
	for {
		state.mu.Lock()
		released, failed := state.detached != nil, state.failed
		state.mu.Unlock()
		if settled && (!interrupted || controlDone || released) {
			// A validated release retires initiating cancellation authority even
			// when its ordinary transient handle has already become unavailable.
			if released {
				if result == nil && failed {
					return &ExitError{Code: 1}
				}
				return result
			}
			if interrupted && (status == "unknown" || status == "rejected") {
				return &v1.PlanError{Code: "result_unknown", Message: "cancellation not acknowledged; inspect known targets before explicit recovery"}
			}
			if interrupted && (status == "acknowledged" || status == "observation_only") {
				var exit *ExitError
				var detail *v1.PlanError
				cleanCancelled := errors.As(result, &detail) && (detail.Code == "cancelled" || detail.Code == "export_interrupted")
				if status == "observation_only" || result == nil || errors.As(result, &exit) && exit.Code == 130 || cleanCancelled {
					state.mu.Lock()
					failed := state.failed
					state.mu.Unlock()
					if failed {
						return &ExitError{Code: 1}
					}
					return &ExitError{Code: code}
				}
			}
			return result
		}
		select {
		case sig := <-signals:
			if interrupted && sig == os.Interrupt {
				state.mu.Lock()
				failed, complete := state.failed, state.complete
				state.mu.Unlock()
				completion := "unknown"
				if complete {
					completion = "known"
				}
				message := fmt.Sprintf("Observation abandoned; cancellation %s; completion %s; cleanup may continue. Inspect known targets in the same state directory.", status, completion)
				if presentation != nil && presentation.sink != nil {
					presentation.notice(message + "\n")
				} else {
					bestEffortBulkWarning(c.ErrWriter, message+"\n")
				}
				if outputMu.TryLock() {
					if c.Bool("json") {
						data, _ := json.Marshal(v1.LifecycleObservation{APIVersion: v1.Version, Type: "observation", Identity: control.Identity, Observation: v1.BulkObservation{Cancellation: status, Completion: completion, Escaped: true}})
						bestEffortBulkWarning(c.Writer, string(data)+"\n")
					}
					outputMu.Unlock()
				}
				if failed {
					return &ExitError{Code: 1}
				}
				return &ExitError{Code: 130}
			}
			if interrupted {
				continue
			}
			interrupted = true
			if sig == syscall.SIGTERM {
				code = 143
			}
			state.mu.Lock()
			complete := state.complete
			state.mu.Unlock()
			if settled || complete {
				status = "too_late"
				controlDone = true
				continue
			}
			go func() {
				exchange, cancel := context.WithTimeout(context.WithoutCancel(ctx), 20*time.Second)
				defer cancel()
				response, err := cli.LifecycleControl(exchange, v1.LifecycleControlRequest{APIVersion: v1.Version, Contract: v1.LifecycleContract, Kind: kind, Identity: &control.Identity})
				state := "unknown"
				var detail *v1.PlanError
				if errors.As(err, &detail) && (detail.Code == "not_found" || detail.Code == "invalid_request") {
					state = "rejected"
				}
				if err == nil {
					state = "acknowledged"
					switch response.State {
					case "observation_only", "too_late":
						state = response.State
					}
				}
				cancelled <- cancellation{state}
			}()
		case response := <-cancelled:
			status, controlDone = response.state, true
			if status == "observation_only" {
				stop()
			}
			if presentation != nil && presentation.sink != nil {
				presentation.notice(fmt.Sprintf("Cancellation %s; waiting for safe settlement.", status))
			} else {
				bestEffortBulkWarning(c.ErrWriter, fmt.Sprintf("Cancellation %s; waiting for safe settlement.\n", status))
			}
		case err := <-done:
			result, settled = err, true
			done = nil
		}
	}
}

func lifecycleSceneOutput(ctx context.Context, c *urfave.Command, response v1.SceneResponse) error {
	recordLifecycleOutcome(ctx, response, nil)
	return sceneOutput(c, response, nil)
}
