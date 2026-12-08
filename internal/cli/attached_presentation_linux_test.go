//go:build linux

package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"reflect"
	"testing"

	urfave "github.com/urfave/cli/v3"
	"golang.org/x/sys/unix"
)

func TestAttachedTerminalOwnershipAndInputPreservation(t *testing.T) {
	master, err := os.OpenFile("/dev/ptmx", os.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = master.Close() }()
	if err := unix.IoctlSetPointerInt(int(master.Fd()), unix.TIOCSPTLCK, 0); err != nil {
		t.Fatal(err)
	}
	number, err := unix.IoctlGetInt(int(master.Fd()), unix.TIOCGPTN)
	if err != nil {
		t.Fatal(err)
	}
	slave, err := os.OpenFile(fmt.Sprintf("/dev/pts/%d", number), os.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = slave.Close() }()
	if err := unix.IoctlSetWinsize(int(slave.Fd()), unix.TIOCSWINSZ, &unix.Winsize{Row: 30, Col: 120}); err != nil {
		t.Fatal(err)
	}
	before, err := unix.IoctlGetTermios(int(slave.Fd()), unix.TCGETS)
	if err != nil {
		t.Fatal(err)
	}
	// Simulate an input owner's output-mode choice without acquiring raw input.
	before.Oflag &^= unix.OPOST
	if err := unix.IoctlSetTermios(int(slave.Fd()), unix.TCSETS, before); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TERM", "xterm")
	c := &urfave.Command{Writer: humanWriter{writer: slave}, ErrWriter: humanWriter{writer: slave}}
	p := newAttachedPresentation(c)
	if p.sink == nil || p.width != 120 || p.height != 30 {
		t.Fatal("usable terminal not selected")
	}
	_, record := attachedView(t, slave)
	if err := p.Present(record); err != nil {
		t.Fatal(err)
	}
	if err := p.Close(); err != nil {
		t.Fatal(err)
	}
	after, err := unix.IoctlGetTermios(int(slave.Fd()), unix.TCGETS)
	if err != nil || !reflect.DeepEqual(before, after) {
		t.Fatal("presentation changed input mode", err)
	}
	if err := unix.SetNonblock(int(master.Fd()), true); err != nil {
		t.Fatal(err)
	}
	data := make([]byte, 8192)
	n, err := unix.Read(int(master.Fd()), data)
	if err != nil || !bytes.Contains(data[:n], []byte("\r\n")) {
		t.Fatal("line breaks depend on caller output mode", err)
	}
	t.Setenv("TERM", "dumb")
	if newAttachedPresentation(c).sink != nil {
		t.Fatal("dumb terminal got cursor controls")
	}
	t.Setenv("TERM", "xterm")
	c.ErrWriter = master
	if newAttachedPresentation(c).sink != nil {
		t.Fatal("distinct terminals got competing cursor owners")
	}
}

func TestAttachedBlockedOutputHonorsObservationCancellation(t *testing.T) {
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = reader.Close(); _ = writer.Close() }()
	fd := int(writer.Fd())
	flags, err := unix.FcntlInt(uintptr(fd), unix.F_GETFL, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := unix.SetNonblock(fd, true); err != nil {
		t.Fatal(err)
	}
	// Establish actual backpressure before cancellation; no sleep or timing claim.
	for {
		_, err := unix.Write(fd, make([]byte, 4096))
		if errors.Is(err, unix.EAGAIN) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	if _, err := unix.FcntlInt(uintptr(fd), unix.F_SETFL, flags); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	p := &attachedPresentation{sink: writer, outputContext: ctx}
	if err := p.raw("pending frame"); !errors.Is(err, context.Canceled) {
		t.Fatal("blocked output ignored observation cancellation", err)
	}
	after, err := unix.FcntlInt(uintptr(fd), unix.F_GETFL, 0)
	if err != nil || after != flags {
		t.Fatal("output descriptor flags not restored", err)
	}
}
