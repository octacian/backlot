package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"golang.org/x/sys/unix"
	"io"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	v1 "github.com/octacian/backlot/api/v1"
	urfave "github.com/urfave/cli/v3"
)

func activityCommand() *urfave.Command {
	return &urfave.Command{Name: "activity", ArgsUsage: " ", Usage: "Inspect one bounded recorded activity page across the selected daemon scope", Description: "No provider probes: ports, origins and infrastructure status are recorded intent. Owner observations and settlement are separate. Incomplete pages never prove global absence.\nExample: backlot activity --json", Flags: append(daemonFlags(false), &urfave.StringFlag{Name: "after", Usage: "Previous page next_after cursor"}, &urfave.IntFlag{Name: "limit", Value: 100, Usage: "Page results, 1 through 100"}), Action: func(ctx context.Context, c *urfave.Command) error {
		if c.Args().Len() != 0 || c.Int("limit") < 1 {
			return output(c, nil, &v1.PlanError{Code: "invalid_arguments", Message: "activity takes flags only and a positive limit"})
		}
		q := v1.ActivityRequest{APIVersion: v1.Version, After: c.String("after"), Limit: c.Int("limit")}
		if err := q.Validate(); err != nil {
			return output(c, nil, err)
		}
		cli, err := runtimeClient(c)
		if err != nil {
			return output(c, nil, err)
		}
		defer cli.Close()
		out, err := cli.Activity(ctx, q)
		return output(c, out, err)
	}}
}
func stopAllAction(ctx context.Context, c *urfave.Command) error {
	if c.Args().Len() != 0 || c.IsSet("force") {
		return output(c, nil, &v1.PlanError{Code: "invalid_arguments", Message: "stop --all accepts no instance ID or force option"})
	}
	cli, err := runtimeClient(c)
	if err != nil {
		return output(c, nil, err)
	}
	defer cli.Close()
	signals := make(chan os.Signal, 2)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(signals)
	setupCtx, setupCancel := context.WithCancel(ctx)
	defer setupCancel()
	type reservation struct {
		control v1.BulkControlResponse
		err     error
	}
	reserved := make(chan reservation, 1)
	go func() {
		control, err := cli.BulkControl(setupCtx, v1.BulkControlRequest{APIVersion: v1.Version, Contract: v1.StopAllContract})
		reserved <- reservation{control, err}
	}()
	var control v1.BulkControlResponse
	select {
	case result := <-reserved:
		if result.err != nil {
			return output(c, nil, result.err)
		}
		control = result.control
	case sig := <-signals:
		setupCancel()
		// Setup cannot authorize workload effects, even if its reply was lost.
		code := 130
		if sig == syscall.SIGTERM {
			code = 143
		}
		return &ExitError{Code: code}
	}
	// Explicit signals use their own channel; caller cancellation only ends observation.
	observation, stop := context.WithCancel(ctx)
	defer stop()
	var mu sync.Mutex
	state := "unknown"
	var outputMu sync.Mutex
	knownFailure, complete := false, false
	controlDone := false
	controlWritten := true
	controlOutput := make(chan error, 1)
	writeControl := func(status string) {
		controlWritten = false
		go func() {
			outputMu.Lock()
			defer outputMu.Unlock()
			mu.Lock()
			completion := "unknown"
			if complete {
				completion = "known"
			}
			mu.Unlock()
			controlOutput <- stopAllRecord(c, v1.StopAllRecord{APIVersion: v1.Version, Type: "control", DaemonGeneration: control.DaemonGeneration, OperationID: control.OperationID, Observation: &v1.BulkObservation{Cancellation: status, Completion: completion}})
		}()
	}
	done := make(chan error, 1)
	go func() {
		_, err := cli.StopAll(observation, v1.StopAllRequest{APIVersion: v1.Version, All: true, Contract: v1.StopAllContract, DaemonGeneration: control.DaemonGeneration, OperationID: control.OperationID}, func(r v1.StopAllRecord) error {
			mu.Lock()
			if r.Target != nil && (r.Target.CollectionFailed || r.Target.Outcome == "failed" || r.Target.Outcome == "unresolved") {
				knownFailure = true
			}
			if r.Summary != nil {
				complete = true
				knownFailure = knownFailure || r.Summary.Error != nil
			}
			mu.Unlock()
			outputMu.Lock()
			defer outputMu.Unlock()
			return stopAllRecord(c, r)
		})
		done <- err
	}()
	cancelled := make(chan error, 1)
	interrupted := false
	exit := 130
	var streamErr error
	settled := false
	streamDone := (<-chan error)(done)
	finalized := make(chan error, 1)
	finalizing, finalReady := false, false
	var finalErr error
	controlOutputFailed := false
	for {
		if finalReady && controlWritten && (!interrupted || controlDone) {
			if controlOutputFailed {
				return &ExitError{Code: 1}
			}
			return finalErr
		}
		if settled && controlWritten && (!interrupted || controlDone) && !finalizing {
			finalizing = true
			mu.Lock()
			status, failed := state, knownFailure
			mu.Unlock()
			interruptedSnapshot, streamErrSnapshot, exitSnapshot := interrupted, streamErr, exit
			go func() {
				outputMu.Lock()
				defer outputMu.Unlock()
				finalized <- stopAllExit(c, streamErrSnapshot, interruptedSnapshot, status, failed, exitSnapshot)
			}()
		}
		select {
		case sig := <-signals:
			if interrupted && sig == os.Interrupt {
				mu.Lock()
				status, failed, completed := state, knownFailure, complete
				mu.Unlock()
				completion := "unknown"
				if completed {
					completion = "known"
				}
				bestEffortBulkWarning(c.ErrWriter, fmt.Sprintf("Observation abandoned; cancellation %s; completion %s; cleanup may continue. Inspect activity and known targets.\n", status, completion))
				if outputMu.TryLock() {
					record := v1.StopAllRecord{APIVersion: v1.Version, Type: "observation", DaemonGeneration: control.DaemonGeneration, OperationID: control.OperationID, Observation: &v1.BulkObservation{Cancellation: status, Completion: completion, Escaped: true}}
					if c.Bool("json") {
						data, _ := json.Marshal(record)
						bestEffortBulkWarning(c.Writer, string(data)+"\n")
					} else {
						bestEffortBulkWarning(c.Writer, fmt.Sprintf("Cancellation %s; completion %s; cleanup may continue.\n", status, completion))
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
			mu.Lock()
			completed := complete
			mu.Unlock()
			if completed {
				mu.Lock()
				state = "too_late"
				mu.Unlock()
				controlDone = true
				writeControl("too_late")
				continue
			}
			if sig == syscall.SIGTERM {
				exit = 143
			}
			go func() {
				exchange, cancel := context.WithTimeout(context.WithoutCancel(ctx), 20*time.Second)
				defer cancel()
				response, err := cli.BulkControl(exchange, v1.BulkControlRequest{APIVersion: v1.Version, Contract: v1.StopAllContract, DaemonGeneration: control.DaemonGeneration, OperationID: control.OperationID})
				status := "unknown"
				var detail *v1.PlanError
				if errors.As(err, &detail) && (detail.Code == "not_found" || detail.Code == "invalid_request" || detail.Code == "invalid_document") {
					status = "rejected"
				}
				if err == nil {
					status = "acknowledged"
					if response.State == "too_late" {
						status = "too_late"
					}
				}
				mu.Lock()
				state = status
				mu.Unlock()
				cancelled <- err
			}()
		case <-cancelled:
			controlDone = true
			mu.Lock()
			status := state
			mu.Unlock()
			bestEffortBulkWarning(c.ErrWriter, fmt.Sprintf("Cancellation %s; waiting for safe settlement.\n", status))
			writeControl(status)
		case err := <-controlOutput:
			controlWritten = true
			if err != nil {
				controlOutputFailed = true
				mu.Lock()
				knownFailure = true
				mu.Unlock()
			}

		case result := <-finalized:
			finalErr, finalReady = result, true
		case err := <-streamDone:
			streamErr, settled, streamDone = err, true, nil
			var detail *v1.PlanError
			if errors.As(err, &detail) && detail.Code != "result_unknown" && detail.Code != "daemon_unavailable" && detail.Code != "invalid_response" && detail.Code != "cancelled" {
				mu.Lock()
				knownFailure = true
				mu.Unlock()
			}
		}
	}

}

// stopAllExit formats terminal errors under the output owner, leaving signal handling available.
func stopAllExit(c *urfave.Command, streamErr error, interrupted bool, status string, failed bool, signalExit int) error {
	var detail *v1.PlanError
	if errors.As(streamErr, &detail) && detail.Code == "partial_failure" {
		return streamErr
	}
	if failed {
		return &ExitError{Code: 1}
	}
	if interrupted && (status == "unknown" || status == "rejected") {
		return output(c, nil, &v1.PlanError{Code: "result_unknown", Message: "cancellation not acknowledged; inspect activity and known targets; do not automatically retry"})
	}
	if interrupted && status == "acknowledged" && errors.As(streamErr, &detail) && detail.Code == "cancelled" {
		return &ExitError{Code: signalExit}
	}
	if streamErr != nil {
		return output(c, nil, streamErr)
	}
	if interrupted && status == "acknowledged" {
		return &ExitError{Code: signalExit}
	}
	return nil
}

func activityOutput(c *urfave.Command, r v1.ActivityResponse) error {
	writer := humanOutputWriter(c, c.Writer)
	detailed := c.Bool("verbose") || c.Name == "install-replace"
	if _, err := humanPrintf(writer, "%s %s; preparing admissions: %d; admission closed: %t\n", hLabel("Gateway recorded status:"), hStatus(r.GatewayStatus), r.PreparingAdmissions, r.AdmissionClosed); err != nil {
		return err
	}
	if len(r.Entries) == 0 {
		if _, err := humanPrintln(writer, "No recorded activity entries."); err != nil {
			return err
		}
	}
	for _, e := range r.Entries {
		kind, _, _ := strings.Cut(e.Key, "/")
		if err := summaryTable(writer, []string{"Kind", "ID", "Status", "Project", "Scene", "Kept"}, [][]humanSpan{{plain(kind), hID(e.ID), hStatus(e.Status), plain(e.Project), plain(e.Scene), plain(e.Kept)}}); err != nil {
			return err
		}
		if detailed {
			if _, err := humanPrintf(writer, "%s %q; owner: %s\n", hLabel("  Checkout:"), e.Checkout, e.Owner); err != nil {
				return err
			}
		}
		if e.Settlement != nil {
			if _, err := humanPrintf(writer, "%s %s (%s); details: %s\n", hLabel("  Settlement:"), hStatus(e.Settlement.State), e.Settlement.Cause, hCommand(scopedCommand(c, "inspect", e.ID))); err != nil {
				return err
			}
		}
		if detailed && e.Origin != "" {
			if _, err := humanPrintf(writer, "%s %q\n", hLabel("  Recorded origin:"), hURL(e.Origin)); err != nil {
				return err
			}
		}
		for _, name := range sortedNames(e.Ports) {
			port := e.Ports[name]
			if !detailed {
				continue
			}
			if _, err := humanPrintf(writer, "  Recorded port %s: %d\n", name, port); err != nil {
				return err
			}
		}
		if detailed && e.LastTransition != nil {
			t := e.LastTransition
			if _, err := humanPrintf(writer, "%s %s -> %s (%s at %s)\n", hLabel("  Transition:"), t.From, t.To, t.Cause, t.At); err != nil {
				return err
			}
		}
		for _, b := range e.Blockers {
			action := "stop/restart"
			if !b.Stop {
				action = "destroy"
			} else if b.Destroy {
				action += "/destroy"
			}
			next := scopedCommand(c, "stop", e.ID)
			if b.Destroy && !b.Stop {
				next = scopedCommand(c, "destroy", e.ID) + " (explicitly removes retained data)"
			}
			if _, err := humanPrintf(writer, "  Blocks %s %s %s; next: %s\n", b.Kind, hID(b.ServiceID), action, hCommand(next)); err != nil {
				return err
			}
		}
	}
	if !r.Complete {
		_, err := humanPrintf(writer, "Incomplete observation; continue: %s --after %s\n", hCommand(scopedCommand(c, "activity", "")), cleanupShellQuote(r.NextAfter))
		return err
	}
	return nil
}
func stopAllRecord(c *urfave.Command, r v1.StopAllRecord) error {
	if c.Bool("json") {
		return json.NewEncoder(c.Writer).Encode(r)
	}
	if r.Observation != nil {
		warning := ""
		if r.Observation.Escaped {
			warning = "; cleanup may continue"
		}
		_, err := humanPrintf(c.Writer, "%s %s; completion %s%s\n", hLabel("Cancellation"), hStatus(r.Observation.Cancellation), hStatus(r.Observation.Completion), warning)
		return err
	}
	if r.Type == "accepted" {
		_, err := humanPrintf(c.Writer, "%s %s (daemon %s)\n", hLabel("Bulk stop"), hID(r.OperationID), hID(r.DaemonGeneration))
		return err
	}
	if t := r.Target; t != nil {
		if t.Outcome == "stopped" {
			_, err := humanPrintf(c.Writer, "%s: stopped\n", hID(t.ID))
			return err
		}
		gap := ""
		if t.CollectionFailed && t.Outcome == "unattempted" {
			gap = "; collection failed"
		}
		_, err := humanPrintf(c.Writer, "%s: %s (%s)%s; inspect: %s\n", hID(t.ID), hStatus(t.Outcome), t.Reason, gap, hCommand("backlot inspect "+t.ID))
		return err
	}
	s := r.Summary
	if _, err := humanPrintf(c.Writer, "%d stopped, %d failed, %d unresolved, %d unattempted; selection complete: %t; preceding admissions joined: %t\n", s.Stopped, s.Failed, s.Unresolved, s.Unattempted, s.SelectionComplete, s.AdmissionsJoined); err != nil {
		return err
	}
	if len(s.FailedIDs)+len(s.UnresolvedIDs) > 0 {
		if err := humanList(c.Writer, "Inspect", append(append([]string{}, s.FailedIDs...), s.UnresolvedIDs...)); err != nil {
			return err
		}
	}
	if s.Error != nil {
		_, err := humanPrintln(c.Writer, hFailure(s.Error.Message))
		return err
	}
	return nil
}

// bestEffortBulkWarning writes only immediately available bytes to OS-backed output.
// Observer escape may not wait for pipes or custom writers; daemon ownership is independent.
func bestEffortBulkWarning(writer io.Writer, message string) {
	file, ok := writer.(*os.File)
	if !ok {
		return
	}
	raw, err := file.SyscallConn()
	if err != nil {
		return
	}
	_ = raw.Control(func(descriptor uintptr) {
		flags, err := unix.FcntlInt(descriptor, unix.F_GETFL, 0)
		if err != nil {
			return
		}
		if _, err := unix.FcntlInt(descriptor, unix.F_SETFL, flags|unix.O_NONBLOCK); err != nil {
			return
		}
		defer func() { _, _ = unix.FcntlInt(descriptor, unix.F_SETFL, flags) }()
		_, _ = unix.Write(int(descriptor), []byte(message))
	})
}
