package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	v1 "github.com/octacian/backlot/api/v1"
	"github.com/octacian/backlot/internal/client"
	"github.com/octacian/backlot/internal/daemon"
	urfave "github.com/urfave/cli/v3"
)

// shutdownAction separates observation from explicit intent while preserving the
// legacy daemon-stop success object used by matching-binary installers.
func shutdownAction(ctx context.Context, c *urfave.Command, directory string, infra bool) error {
	signals := make(chan os.Signal, 2)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(signals)
	cli := client.New(daemon.SocketPath(directory))
	defer cli.Close()
	setup, cancelSetup := context.WithCancel(ctx)
	defer cancelSetup()
	type reserved struct {
		control v1.ShutdownControlResponse
		status  v1.DaemonStatusResponse
		err     error
	}
	reservation := make(chan reserved, 1)
	go func() {
		var r reserved
		r.status, r.err = cli.Status(setup)
		if r.err == nil {
			r.control, r.err = cli.ShutdownControl(setup, v1.ShutdownControlRequest{APIVersion: v1.Version, Contract: v1.InfraStopContract})
		}
		reservation <- r
	}()
	var r reserved
	select {
	case r = <-reservation:
		if r.err != nil {
			if infra {
				return daemon.InfraStop(ctx, directory, func(event v1.InfraStopRecord) error { return infraStopOutput(c, event) })
			}
			return output(c, nil, r.err)
		}
	case sig := <-signals:
		if sig == syscall.SIGTERM {
			return &ExitError{Code: 143}
		}
		return &ExitError{Code: 130}
	}
	observation, stop := context.WithCancel(ctx)
	defer stop()
	var mu, outputMu sync.Mutex
	failed, completed := false, false
	status := "unknown"
	operationID := r.control.OperationID
	joinedObserver := false
	done := make(chan error, 1)
	go func() {
		err := daemon.InfraStop(observation, directory, func(event v1.InfraStopRecord) error {
			mu.Lock()
			if event.Type == "accepted" {
				operationID = event.OperationID
				joinedObserver = event.OperationID != r.control.OperationID
			}
			failed = failed || event.Type != "completion" && event.Error != nil && event.Error.Code != "cancelled" || event.Target != nil && event.Target.Error != nil
			completed = completed || event.Type == "cleanup"
			mu.Unlock()
			if !infra {
				return nil
			}
			outputMu.Lock()
			defer outputMu.Unlock()
			return infraStopOutput(c, event)
		}, r.control)
		if err == nil && !infra {
			r.status.Status = "stopping"
			outputMu.Lock()
			err = output(c, r.status, nil)
			outputMu.Unlock()
		}
		done <- err
	}()
	controlOutput := make(chan error, 1)
	controlWritten := true
	cancelled := make(chan struct{}, 1)
	finalized := make(chan error, 1)
	interrupted, settled, controlDone, finalizing := false, false, false, false
	code := 130
	var operationErr error
	for {
		if settled && controlWritten && (!interrupted || controlDone) && !finalizing {
			finalizing = true
			mu.Lock()
			knownFailure, cancellation := failed, status
			mu.Unlock()
			interruptedSnapshot, operationErrSnapshot, codeSnapshot := interrupted, operationErr, code
			go func() {
				outputMu.Lock()
				defer outputMu.Unlock()
				if interruptedSnapshot && cancellation == "observation_only" {
					if knownFailure {
						finalized <- &ExitError{Code: 1}
					} else {
						finalized <- &ExitError{Code: codeSnapshot}
					}
					return
				}
				finalized <- stopAllExit(c, operationErrSnapshot, interruptedSnapshot, cancellation, knownFailure, codeSnapshot)
			}()
		}
		select {
		case sig := <-signals:
			if interrupted && sig == os.Interrupt {
				mu.Lock()
				state, knownFailure, complete, id := status, failed, completed, operationID
				mu.Unlock()
				completion := "unknown"
				if complete {
					completion = "known"
				}
				bestEffortBulkWarning(c.ErrWriter, fmt.Sprintf("Observation abandoned; cancellation %s; completion %s; cleanup may continue. Inspect activity in the same state directory.\n", state, completion))
				if outputMu.TryLock() {
					if c.Bool("json") {
						event := v1.InfraStopRecord{APIVersion: v1.Version, Type: "observation", DaemonGeneration: r.control.DaemonGeneration, OperationID: id, Observation: &v1.BulkObservation{Cancellation: state, Completion: completion, Escaped: true}}
						data, _ := json.Marshal(event)
						bestEffortBulkWarning(c.Writer, string(data)+"\n")
					}
					outputMu.Unlock()
				}
				if knownFailure {
					return &ExitError{Code: 1}
				}
				return &ExitError{Code: 130}
			}
			if interrupted {
				continue
			}
			interrupted = true
			mu.Lock()
			complete := completed
			join := joinedObserver
			if complete && !join {
				status = "too_late"
			}
			mu.Unlock()
			if complete && !join {
				controlDone = true
				continue
			}
			if sig == syscall.SIGTERM {
				code = 143
			}
			if join {
				// A known joiner only owns its observation, even if the control endpoint closes.
				mu.Lock()
				status = "observation_only"
				mu.Unlock()
				cancelled <- struct{}{}
				continue
			}
			go func() {
				exchange, cancel := context.WithTimeout(context.WithoutCancel(ctx), 20*time.Second)
				defer cancel()
				response, err := cli.ShutdownControl(exchange, v1.ShutdownControlRequest{APIVersion: v1.Version, Contract: v1.InfraStopContract, DaemonGeneration: r.control.DaemonGeneration, OperationID: r.control.OperationID})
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
				mu.Lock()
				status = state
				mu.Unlock()
				cancelled <- struct{}{}
			}()
		case <-cancelled:
			controlDone = true
			mu.Lock()
			state, id := status, operationID
			mu.Unlock()
			if state == "observation_only" {
				stop()
			}
			bestEffortBulkWarning(c.ErrWriter, fmt.Sprintf("Cancellation %s; waiting for safe settlement.\n", state))
			if infra {
				controlWritten = false
				go func() {
					outputMu.Lock()
					defer outputMu.Unlock()
					controlOutput <- infraStopOutput(c, v1.InfraStopRecord{APIVersion: v1.Version, Type: "control", DaemonGeneration: r.control.DaemonGeneration, OperationID: id, Observation: &v1.BulkObservation{Cancellation: state, Completion: "unknown"}})
				}()
			}
		case err := <-controlOutput:
			controlWritten = true
			if err != nil {
				mu.Lock()
				failed = true
				mu.Unlock()
			}

		case err := <-done:
			operationErr, settled = err, true
			done = nil
		case err := <-finalized:
			return err
		}
	}
}
