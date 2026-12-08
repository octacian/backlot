//go:build darwin || linux

package native

import (
	"context"
	"errors"
	"fmt"
	"os"
	"syscall"
	"time"
)

// UnreapedChildExited observes a caller-owned direct child without reaping it.
// The caller must retain exclusive Wait ownership: the unreaped leader pins its
// PID and process-group identity until SettleChildGroup completes.
func UnreapedChildExited(child *os.Process) (bool, error) {
	if child == nil || child.Pid <= 1 {
		return false, fmt.Errorf("missing owned child")
	}
	return anchorExited(child.Pid)
}

// SettleChildGroup terminates a private group pinned by its unreaped direct-child
// leader. The caller must have created that group and must not call Wait until
// this returns. No observed PID/name confers authority; the owned fork does.
// Success proves no LIVE members in that group, not absence of escaped sessions.
// Failure leaves settlement unknown and forbids deleting inputs still in use.
func SettleChildGroup(child *os.Process, grace time.Duration) error {
	if child == nil || child.Pid <= 1 || child.Pid == syscall.Getpgrp() {
		return fmt.Errorf("invalid owned child group")
	}
	pgid, err := unreapedChildGroup(child.Pid)
	if err != nil {
		return fmt.Errorf("owned child group unavailable: %w", err)
	}
	if pgid != child.Pid {
		return fmt.Errorf("owned child no longer pins its private group")
	}
	ctx, cancel := context.WithTimeout(context.Background(), grace+5*time.Second)
	defer cancel()
	live := func() (bool, error) {
		members, err := groupMembersContext(ctx, child.Pid)
		if err != nil {
			return false, err
		}
		for _, pid := range members {
			exited, err := anchorExitedContext(ctx, pid)
			if os.IsNotExist(err) || errors.Is(err, syscall.ESRCH) {
				continue
			}
			if err != nil {
				return false, err
			}
			if !exited {
				return true, nil
			}
		}
		return false, ctx.Err()
	}
	// A signal races naturally with exit. EPERM on Darwin's zombie-only groups
	// is not proof: only subsequent complete live-member observations can settle.
	signal := func(sig syscall.Signal) error {
		err := signalGroup(child.Pid, sig)
		if errors.Is(err, syscall.ESRCH) || errors.Is(err, syscall.EPERM) {
			return nil
		}
		return err
	}
	if err := signal(syscall.SIGTERM); err != nil {
		return err
	}
	escalation := time.NewTimer(grace)
	defer escalation.Stop()
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	empty := false
	for {
		active, err := live()
		if err != nil {
			return fmt.Errorf("owned group settlement unavailable: %w", err)
		}
		if !active && empty {
			return nil
		}
		empty = !active
		select {
		case <-ctx.Done():
			return fmt.Errorf("owned group still unsettled: %w", ctx.Err())
		case <-escalation.C:
			if err := signal(syscall.SIGKILL); err != nil {
				return err
			}
		case <-tick.C:
		}
	}
}
