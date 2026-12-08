//go:build darwin || linux

package cli

import (
	"context"
	"errors"
	"fmt"
	"golang.org/x/sys/unix"
	"os"
	"os/exec"
	"syscall"
	"time"
)

// upgradeTerminal hands only the caller's foreground terminal to its private
// child group. The joined restoration fork performs its ioctl with signals
// blocked by Go, avoiding process-global SIGTTOU changes in the parent.
func upgradeTerminal(command *exec.Cmd) (func() error, error) {
	command.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	tty, err := os.OpenFile("/dev/tty", os.O_RDWR, 0)
	if errors.Is(err, syscall.ENXIO) || errors.Is(err, syscall.ENODEV) || os.IsNotExist(err) {
		return func() error { return nil }, nil
	}
	if err != nil {
		return nil, err
	}
	saved, err := unix.IoctlGetInt(int(tty.Fd()), unix.TIOCGPGRP)
	if err != nil || saved != syscall.Getpgrp() {
		_ = tty.Close()
		return nil, fmt.Errorf("upgrade caller does not own foreground terminal")
	}
	command.SysProcAttr = &syscall.SysProcAttr{Foreground: true, Ctty: int(tty.Fd())}
	return func() error {
		defer func() { _ = tty.Close() }()
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		restore := exec.CommandContext(ctx, "/usr/bin/true")
		restore.SysProcAttr = &syscall.SysProcAttr{Foreground: true, Pgid: saved, Ctty: int(tty.Fd())}
		restore.WaitDelay = time.Second
		if err := restore.Run(); err != nil {
			return fmt.Errorf("restore caller foreground terminal: %w", err)
		}
		current, err := unix.IoctlGetInt(int(tty.Fd()), unix.TIOCGPGRP)
		if err != nil || current != saved {
			return fmt.Errorf("caller foreground terminal restoration unconfirmed")
		}
		return nil
	}, nil
}
