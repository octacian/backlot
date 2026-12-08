//go:build darwin || linux

package cli

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	v1 "github.com/octacian/backlot/api/v1"
	urfave "github.com/urfave/cli/v3"
	"golang.org/x/sys/unix"
	"golang.org/x/term"
)

func TestSceneAttachmentSelection(t *testing.T) {
	master, slave := upgradePTY(t)
	defer func() { _ = master.Close(); _ = slave.Close() }()
	original := os.Stdin
	defer func() { os.Stdin = original }()
	pipe, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = pipe.Close(); _ = writer.Close() }()
	for _, tc := range []struct {
		name  string
		args  []string
		stdin *os.File
		out   io.Writer
		term  string
		want  bool
	}{
		{"terminal", nil, slave, slave, "xterm", true},
		{"actual-output-pipe", nil, slave, writer, "xterm", false},
		{"wrapped-output", nil, slave, humanWriter{writer: slave}, "xterm", true},
		{"presenter-output", nil, slave, humanWriter{writer: attachedOutput{&attachedPresentation{sink: slave}}}, "xterm", true},
		{"stdin-pipe", nil, pipe, slave, "xterm", false},
		{"dumb", nil, slave, slave, "dumb", false},
		{"json", []string{"--json"}, slave, slave, "xterm", false},
		{"detached", []string{"-d"}, slave, slave, "xterm", false},
		{"attached-false", []string{"--attached=false"}, slave, slave, "xterm", false},
		{"explicit-machine", []string{"--attached", "--json"}, pipe, writer, "dumb", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			os.Stdin = tc.stdin
			t.Setenv("TERM", tc.term)
			c := NewCommand(v1.VersionResponse{}, tc.out, io.Discard)
			for _, group := range c.Commands {
				if group.Name != "scene" {
					continue
				}
				for _, command := range group.Commands {
					if command.Name == "start" {
						command.Action = func(ctx context.Context, c *urfave.Command) error {
							if got := attachedMode(c); got != tc.want {
								t.Fatalf("attachment = %v, want %v", got, tc.want)
							}
							ctx = context.WithValue(ctx, lifecycleObservationKey{}, &lifecycleObservation{attached: tc.want})
							copy := *c
							copy.Writer = io.Discard
							if selectedAttachment(ctx, &copy) != tc.want {
								t.Fatal("attachment choice changed after observation began")
							}
							return nil
						}
					}
				}
			}
			if err := c.Run(context.Background(), append([]string{"backlot", "scene", "start", "dev"}, tc.args...)); err != nil {
				t.Fatal(err)
			}
		})
	}
	for _, args := range [][]string{
		{"scene", "start", "dev", "--attached", "--detached"},
		{"scene", "start", "dev", "--attached=false", "-d"},
		{"run", "dev", "--detached"},
	} {
		var out bytes.Buffer
		c := NewCommand(v1.VersionResponse{}, &out, io.Discard)
		err := c.Run(context.Background(), append([]string{"backlot", "--json"}, args...))
		var detail *v1.PlanError
		if !errors.As(err, &detail) || detail.Code != "invalid_arguments" {
			t.Fatal("flags reached runtime effects", args, err)
		}
	}
}

func TestAttachedInputRestorationAndReadyGate(t *testing.T) {
	master, slave := upgradePTY(t)
	defer func() { _ = master.Close(); _ = slave.Close() }()
	original := os.Stdin
	os.Stdin = slave
	defer func() { os.Stdin = original }()
	before, err := term.GetState(int(slave.Fd()))
	if err != nil {
		t.Fatal(err)
	}
	input, err := newAttachedInput()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = input.Close() }()
	mode, err := unix.IoctlGetTermios(int(slave.Fd()), attachedGetTermios)
	if err != nil || mode.Lflag&unix.ISIG == 0 || mode.Lflag&(unix.ICANON|unix.ECHO) != 0 {
		t.Fatal("input swallowed signals or requires Enter", err)
	}
	// Darwin cannot queue the reviewer's entire 1024q+d burst without a
	// reader. Stage it while still starting, leaving >64 bytes for the final
	// readiness discard. No ready read occurs until all 1025 bytes were sent.
	write := func(keys string) {
		t.Helper()
		fd := master.Fd()
		flags, err := unix.FcntlInt(fd, unix.F_GETFL, 0)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := unix.FcntlInt(fd, unix.F_SETFL, flags|unix.O_NONBLOCK); err != nil {
			t.Fatal(err)
		}
		defer func() {
			if _, err := unix.FcntlInt(fd, unix.F_SETFL, flags); err != nil {
				t.Error(err)
			}
		}()
		deadline := time.Now().Add(15 * time.Second)
		for len(keys) > 0 {
			n, err := unix.Write(int(fd), []byte(keys))
			if n > 0 {
				keys = keys[n:]
			}
			if err != nil && !errors.Is(err, unix.EAGAIN) && !errors.Is(err, unix.EINTR) {
				t.Fatal(err)
			}
			if time.Now().After(deadline) {
				t.Fatal("owned startup input write did not settle")
			}
			if len(keys) > 0 {
				_, _ = unix.Poll([]unix.PollFd{{Fd: int32(fd), Events: unix.POLLOUT}}, 10)
			}
		}
		if n, err := unix.Poll([]unix.PollFd{{Fd: int32(slave.Fd()), Events: unix.POLLIN}}, 15000); err != nil || n == 0 {
			t.Fatal("startup input unavailable", err)
		}
	}
	startup := func(last string) error {
		for range 4 {
			write(strings.Repeat("q", 240))
			if _, err := input.read(false); err != nil {
				return err
			}
		}
		write(strings.Repeat("q", 64) + last)
		_, err := input.read(false)
		return err
	}
	if err := startup("d"); err != nil {
		t.Fatal(err)
	}
	for range 18 {
		if detach, err := input.read(true); detach || err != nil {
			t.Fatal("startup typeahead detached without a fresh ready key", detach, err)
		}
	}
	if err := startup("\x04"); !errors.Is(err, io.EOF) {
		t.Fatal("startup queue discard swallowed EOF", err)
	}
	for _, tc := range []struct {
		keys          string
		ready, detach bool
		err           error
	}{
		{"d", false, false, nil}, {"q\r", true, false, nil}, {"d", true, true, nil}, {"\x04", true, false, io.EOF},
	} {
		write(tc.keys)
		detach, err := input.read(tc.ready)
		if detach != tc.detach || !errors.Is(err, tc.err) {
			t.Fatal("key semantics", tc.keys, detach, err)
		}
	}
	if err := input.Close(); err != nil {
		t.Fatal(err)
	}
	// All sent keys have been consumed. A nonconsuming readiness check
	// settles Darwin's kernel PENDIN reinput after TIOCSETA restores ICANON
	// (XNU tty.c ttnread); compare the complete state without masking bits.
	if n, err := unix.Poll([]unix.PollFd{{Fd: int32(slave.Fd()), Events: unix.POLLIN}}, 0); err != nil || n != 0 {
		t.Fatal("input queue not empty after restoration", n, err)
	}
	after, err := term.GetState(int(slave.Fd()))
	if err != nil || !reflect.DeepEqual(before, after) {
		t.Fatal("input not restored", err)
	}
}
