//go:build darwin || linux

package native

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"syscall"
	"time"
)

// ChildSettlementError reports unknown cleanup; callers must retain inputs that
// could still be in use. It does not confer authority for a later retry.
type ChildSettlementError struct {
	// Err is the failure that prevented confirmed settlement.
	Err error
}

func (e *ChildSettlementError) Error() string {
	return "owned child group settlement unknown; preserve private inputs: " + e.Err.Error()
}
func (e *ChildSettlementError) Unwrap() error { return e.Err }

// RunChild starts and joins one prepared command through owned group settlement.
// A nil SysProcAttr gets a private group. The only other supported arrangement
// is the caller's explicit foreground handoff to a new group. Stdin, bounded
// output writers, execution deadline and bounded WaitDelay belong to the caller;
// noninteractive probes leave Stdin nil and do not perform a terminal handoff.
func RunChild(ctx context.Context, command *exec.Cmd, grace time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if command.SysProcAttr == nil {
		command.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	}
	if command.SysProcAttr.Pgid != 0 || (!command.SysProcAttr.Setpgid && !command.SysProcAttr.Foreground) {
		return fmt.Errorf("command requires a new private group")
	}
	if command.WaitDelay == 0 {
		command.WaitDelay = time.Second
	}
	if err := command.Start(); err != nil {
		return err
	}
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	var observation error
	for {
		exited, err := UnreapedChildExited(command.Process)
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
	if err := SettleChildGroup(command.Process, grace); err != nil {
		return &ChildSettlementError{Err: errors.Join(observation, err)}
	}
	if err := errors.Join(observation, command.Wait()); err != nil {
		return err
	}
	return nil
}
