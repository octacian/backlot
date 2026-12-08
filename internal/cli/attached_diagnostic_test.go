//go:build darwin || linux

package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"testing"
	"time"

	urfave "github.com/urfave/cli/v3"
	"golang.org/x/sys/unix"
)

func TestReleasedDiagnosticKeepsOrdinaryAndMachineBytes(t *testing.T) {
	cause := errors.New("untrusted\x1b[2J diagnostic")
	marked := &releasedOutputError{cause: cause, owner: &attachedPresentation{closed: true}}
	if marked.Error() != cause.Error() || !errors.Is(marked, cause) {
		t.Fatal("post-release marker changed classification")
	}
	for _, machine := range []bool{false, true} {
		var expected string
		for i, failure := range []error{cause, marked} {
			var out, diagnostic bytes.Buffer
			c := &urfave.Command{Writer: &out, ErrWriter: &diagnostic, Flags: []urfave.Flag{&urfave.BoolFlag{Name: "json"}, &urfave.StringFlag{Name: "color", Value: "always"}}, Action: func(_ context.Context, c *urfave.Command) error { return WriteDiagnostic(c, failure) }}
			args := []string{"diagnostic"}
			if machine {
				args = append(args, "--json")
			}
			if err := c.Run(context.Background(), args); err != nil {
				t.Fatal(err)
			}
			if out.Len() != 0 {
				t.Fatal("diagnostic changed output stream")
			}
			if i == 0 {
				expected = diagnostic.String()
			} else if diagnostic.String() != expected {
				t.Fatal("post-release framing/style/redaction changed", diagnostic.String(), expected)
			}
			if machine && diagnostic.String() != cause.Error()+"\n" {
				t.Fatal("machine diagnostic bytes changed")
			}
		}
	}
}

func TestReleasedDiagnosticBoundsRedirectedStderr(t *testing.T) {
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = reader.Close(); _ = writer.Close() }()
	// Prime Darwin's write-history flag before comparing the exact flags.
	if _, err := writer.Write([]byte("x")); err != nil {
		t.Fatal(err)
	}
	var prime [1]byte
	if _, err := reader.Read(prime[:]); err != nil {
		t.Fatal(err)
	}
	fd := writer.Fd()
	flags, err := unix.FcntlInt(fd, unix.F_GETFL, 0)
	if err != nil {
		t.Fatal(err)
	}
	guard, stop := context.WithTimeout(context.Background(), 10*time.Second)
	defer stop()
	if err := saturateAttachedOutput(guard, writer); err != nil {
		t.Fatal("saturate owned diagnostic pipe", err)
	}
	var out bytes.Buffer
	owner := &attachedPresentation{closed: true, sink: writer}
	c := &urfave.Command{Writer: &out, ErrWriter: humanWriter{writer: attachedOutput{owner}}}
	failure := &releasedOutputError{cause: errors.New("post-ACK output failed"), owner: owner}
	result := make(chan error, 1)
	go func() { result <- WriteDiagnostic(c, failure) }()
	select {
	case err = <-result:
	case <-guard.Done():
		var drain [8192]byte
		_, _ = reader.Read(drain[:])
		select {
		case <-result:
		case <-time.After(15 * time.Second):
			t.Fatal("redirected diagnostic did not join")
		}
		t.Fatal("post-ACK diagnostic blocked on redirected stderr")
	}
	if !errors.Is(err, unix.EAGAIN) {
		t.Fatal("redirected write failure became success", err)
	}
	after, err := unix.FcntlInt(fd, unix.F_GETFL, 0)
	if err != nil || after != flags || out.Len() != 0 {
		t.Fatal("descriptor flags or stderr selection changed", err, flags, after)
	}
}

// saturateAttachedOutput requires exclusive ownership of this file description's
// flags while filling. Control pins its descriptor; never call File.Fd inside
// this region because Go can clear O_NONBLOCK. All writes are nonblocking, and
// cancellation bounds even an unexpected reader that prevents saturation.
func saturateAttachedOutput(ctx context.Context, file *os.File) error {
	raw, err := file.SyscallConn()
	if err != nil {
		return err
	}
	var fillErr error
	err = raw.Control(func(fd uintptr) {
		flags, err := unix.FcntlInt(fd, unix.F_GETFL, 0)
		if err != nil {
			fillErr = err
			return
		}
		if _, err := unix.FcntlInt(fd, unix.F_SETFL, flags|unix.O_NONBLOCK); err != nil {
			fillErr = err
			return
		}
		defer func() {
			_, err := unix.FcntlInt(fd, unix.F_SETFL, flags)
			fillErr = errors.Join(fillErr, err)
		}()
		data := bytes.Repeat([]byte("x"), 4096)
		for {
			if err := ctx.Err(); err != nil {
				fillErr = fmt.Errorf("owned output did not saturate: %w", err)
				return
			}
			n, err := unix.Write(int(fd), data)
			if errors.Is(err, unix.EINTR) {
				continue
			}
			if errors.Is(err, unix.EAGAIN) {
				// Atomic pipe writes can reject a chunk before every byte is full.
				if len(data) > 1 {
					data = data[:1]
					continue
				}
				return
			}
			if err != nil {
				fillErr = err
				return
			}
			if n == 0 {
				fillErr = io.ErrShortWrite
				return
			}
		}
	})
	return errors.Join(err, fillErr)
}
