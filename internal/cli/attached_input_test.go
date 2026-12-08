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
	// A single startup burst must not become a future ready-only control after
	// merely discarding its first chunk. Reproduce the reviewer's exact burst.
	if _, err := master.Write([]byte(strings.Repeat("q", 1024) + "d")); err != nil {
		t.Fatal(err)
	}
	if n, err := unix.Poll([]unix.PollFd{{Fd: int32(slave.Fd()), Events: unix.POLLIN}}, 15000); err != nil || n == 0 {
		t.Fatal("startup burst unavailable", err)
	}
	if _, err := input.read(false); err != nil {
		t.Fatal(err)
	}
	for range 18 {
		if detach, err := input.read(true); detach || err != nil {
			t.Fatal("startup typeahead detached without a fresh ready key", detach, err)
		}
	}
	if _, err := master.Write([]byte(strings.Repeat("q", 1024) + "\x04")); err != nil {
		t.Fatal(err)
	}
	if n, err := unix.Poll([]unix.PollFd{{Fd: int32(slave.Fd()), Events: unix.POLLIN}}, 15000); err != nil || n == 0 {
		t.Fatal("startup EOF unavailable", err)
	}
	if _, err := input.read(false); !errors.Is(err, io.EOF) {
		t.Fatal("startup queue discard swallowed EOF", err)
	}
	for _, tc := range []struct {
		keys          string
		ready, detach bool
		err           error
	}{
		{"d", false, false, nil}, {"q\r", true, false, nil}, {"d", true, true, nil}, {"\x04", true, false, io.EOF},
	} {
		if _, err := master.Write([]byte(tc.keys)); err != nil {
			t.Fatal(err)
		}
		if n, err := unix.Poll([]unix.PollFd{{Fd: int32(slave.Fd()), Events: unix.POLLIN}}, 15000); err != nil || n == 0 {
			t.Fatal(err)
		}
		detach, err := input.read(tc.ready)
		if detach != tc.detach || !errors.Is(err, tc.err) {
			t.Fatal("key semantics", tc.keys, detach, err)
		}
	}
	if err := input.Close(); err != nil {
		t.Fatal(err)
	}
	after, err := term.GetState(int(slave.Fd()))
	if err != nil || !reflect.DeepEqual(before, after) {
		t.Fatal("input not restored", err)
	}
}
