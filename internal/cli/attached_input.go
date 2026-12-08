package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"sync"

	urfave "github.com/urfave/cli/v3"
	"golang.org/x/sys/unix"
	"golang.org/x/term"
)

func interactiveAttachment(c *urfave.Command) bool {
	return !c.Bool("json") && os.Getenv("TERM") != "dumb" && term.IsTerminal(int(os.Stdin.Fd())) && terminalFile(c.Writer) != nil
}

func attachedMode(c *urfave.Command) bool {
	if c.Name != "start" || len(c.Lineage()) < 2 || c.Lineage()[1].Name != "scene" || c.IsSet("attached") {
		return c.Bool("attached")
	}
	return !c.Bool("detached") && interactiveAttachment(c)
}

// selectedAttachment preserves the pre-effect choice across output wrapping or
// terminal loss. Direct adapters without an observer still resolve their flags.
func selectedAttachment(ctx context.Context, c *urfave.Command) bool {
	if observation, _ := ctx.Value(lifecycleObservationKey{}).(*lifecycleObservation); observation != nil {
		observation.mu.Lock()
		defer observation.mu.Unlock()
		return observation.attached
	}
	return attachedMode(c)
}

type attachedInputKey struct{}

// attachedInput owns stdin mode only. The existing attachment loop polls it;
// Close synchronizes with that bounded read before restoring the terminal.
type attachedInput struct {
	mu     sync.Mutex
	fd     int
	saved  *term.State
	closed bool
}

func newAttachedInput() (*attachedInput, error) {
	fd := int(os.Stdin.Fd())
	saved, err := term.GetState(fd)
	if err != nil {
		return nil, err
	}
	mode, err := unix.IoctlGetTermios(fd, attachedGetTermios)
	if err != nil {
		return nil, err
	}
	mode.Lflag &^= unix.ICANON | unix.ECHO | unix.ECHONL
	// Keep Ctrl+C in the terminal signal path, including second-interrupt escape.
	mode.Lflag |= unix.ISIG
	mode.Iflag &^= unix.IXON
	mode.Cc[unix.VINTR] = 3
	mode.Cc[unix.VMIN], mode.Cc[unix.VTIME] = 0, 0
	if err := unix.IoctlSetTermios(fd, attachedSetTermios, mode); err != nil {
		return nil, err
	}
	return &attachedInput{fd: fd, saved: saved}, nil
}

func (r *attachedInput) read(ready bool) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !ready {
		// Readiness may enable a control only after the whole queued startup
		// burst is gone. Bound work even under a continuous input producer;
		// failure to quiesce ends attachment as input failure, never detachment.
		var data [4096]byte
		for range 16 {
			n, err := r.readLocked(data[:])
			if err == unix.EINTR || err == unix.EAGAIN {
				continue
			}
			if err != nil {
				return false, err
			}
			if n == 0 {
				return false, nil
			}
			for _, key := range data[:n] {
				if key == 4 {
					return false, io.EOF
				}
			}
		}
		return false, fmt.Errorf("attached startup input did not settle before readiness")
	}
	var data [64]byte
	n, err := r.readLocked(data[:])
	if err == unix.EINTR || err == unix.EAGAIN {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	for _, key := range data[:n] {
		if key == 4 {
			return false, io.EOF
		}
		if key == 'd' {
			return true, nil
		}
	}
	return false, nil
}

// readLocked distinguishes an empty queue from hangup/error and consumes no
// more than the caller's buffer. Input mode makes the read itself nonblocking.
func (r *attachedInput) readLocked(data []byte) (int, error) {
	if r.closed {
		return 0, nil
	}
	poll := []unix.PollFd{{Fd: int32(r.fd), Events: unix.POLLIN}}
	_, err := unix.Poll(poll, 0)
	if err != nil {
		return 0, err
	}
	if poll[0].Revents&(unix.POLLHUP|unix.POLLERR|unix.POLLNVAL) != 0 {
		return 0, io.EOF
	}
	if poll[0].Revents&unix.POLLIN == 0 {
		return 0, nil
	}
	return unix.Read(r.fd, data)
}

// Close restores stdin mode after any in-flight bounded read has finished.
func (r *attachedInput) Close() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return nil
	}
	r.closed = true
	if err := term.Restore(r.fd, r.saved); err != nil {
		return fmt.Errorf("restore attached terminal input: %w", err)
	}
	return nil
}
