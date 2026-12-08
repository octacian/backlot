package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"

	v1 "github.com/octacian/backlot/api/v1"
	urfave "github.com/urfave/cli/v3"
	"golang.org/x/sys/unix"
	"golang.org/x/term"
)

// attachedPresentation owns output, not input or runtime authority. Its mutex
// covers complete append/redraw units, including the lifecycle observer's notices.
// Hydrated startup fields live only here and are discarded when presentation ends.
type attachedPresentation struct {
	mu                               sync.Mutex
	command                          *urfave.Command
	sink                             io.Writer
	outputContext                    context.Context
	width, height                    int
	fields, details                  []humanField
	legend                           string
	pinnedRows                       int
	pinned, small, closed, immediate bool
}

type attachedPresentationKey struct{}

// outputFile unwraps only the repository's known output adapters, including pipes.
func outputFile(w io.Writer) *os.File {
	switch w := w.(type) {
	case humanWriter:
		return outputFile(w.writer)
	case lifecycleWriter:
		return outputFile(w.writer)
	case attachedOutput:
		return outputFile(w.presentation.sink)
	case *os.File:
		return w
	}
	return nil
}

func terminalFile(w io.Writer) *os.File {
	if file := outputFile(w); file != nil && term.IsTerminal(int(file.Fd())) {
		return file
	}
	return nil
}

func newAttachedPresentation(c *urfave.Command) *attachedPresentation {
	p := &attachedPresentation{command: c, legend: "Ctrl+C: stop", outputContext: context.Background()}
	if c.Bool("json") || os.Getenv("TERM") == "dumb" {
		return p
	}
	out, diag := terminalFile(c.Writer), terminalFile(c.ErrWriter)
	if out == nil || diag == nil {
		return p
	}
	a, err := out.Stat()
	if err != nil {
		return p
	}
	b, err := diag.Stat()
	if err != nil || !os.SameFile(a, b) {
		return p
	}
	width, height, err := term.GetSize(int(out.Fd()))
	if err == nil && width > 0 && height > 0 {
		p.sink, p.width, p.height = out, width, height
	}
	return p
}

// outputCommand routes both interactive destinations through the one owner.
// Plain/machine output preserves its original streams and framing.
func (p *attachedPresentation) outputCommand() *urfave.Command {
	if p.sink == nil {
		return p.command
	}
	c := *p.command
	w := attachedOutput{p}
	c.Writer = humanWriter{writer: w, color: humanColor(c.Writer)}
	c.ErrWriter = humanWriter{writer: w, color: humanColor(c.ErrWriter)}
	return &c
}

type attachedOutput struct{ presentation *attachedPresentation }

func (w attachedOutput) Write(data []byte) (int, error) {
	p := w.presentation
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return 0, io.ErrClosedPipe
	}
	if err := p.append(string(data)); err != nil {
		return 0, err
	}
	return len(data), nil
}

// Present consumes already validated attached records. It never reads fixtures,
// renews authority or copies hydrated details back into retained results.
func (p *attachedPresentation) Present(record v1.AttachedRecord) error {
	if p.sink == nil {
		return attachedRecord(p.command, record)
	}
	var text strings.Builder
	c := *p.command
	c.Writer = humanWriter{writer: &text, color: humanColor(c.Writer)}
	c.ErrWriter = humanWriter{writer: &text, color: humanColor(c.ErrWriter)}
	if err := attachedRecord(&c, record); err != nil {
		return err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return io.ErrClosedPipe
	}
	if record.Result != nil {
		result := record.Result
		status := hStatus(result.Instance.Status)
		if record.Error != nil {
			status = hWarning("last observed: " + string(result.Instance.Status))
		}
		p.fields = []humanField{{"Instance", hID(result.Instance.ID)}, {"Status", status}}
		if execution := result.Instance.Execution; execution != nil && execution.Origin != "" {
			p.fields = append(p.fields, humanField{"URL", hURL(execution.Origin)})
		}
		if record.Type == "ready" && result.StartupDetails != nil {
			p.details = nil
			summary := result.StartupDetails
			if summary.Warning != nil {
				p.details = append(p.details, humanField{"Warning", hWarning(summary.Warning.Message)})
			} else {
				for _, detail := range summary.Details {
					p.details = append(p.details, humanField{detail.Label, humanSpan{Text: detail.Value}})
				}
			}
		}
		if record.Type != "failure" && record.Type != "stopped" && (result.Instance.Status == v1.Starting || result.Instance.Status == v1.RuntimeReady || result.Instance.Status == v1.Stopping) {
			p.fields = append(p.fields, p.details...)
		} else {
			p.details = nil
		}
	}
	return p.append(text.String())
}

// SetLegend supplies controls owned by the caller, including a ready-only detach
// action. It grants no input or lease authority to the presenter.
func (p *attachedPresentation) SetLegend(legend string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.legend = legend
	if p.closed {
		return io.ErrClosedPipe
	}
	if p.sink == nil {
		return nil
	}
	return p.append("")
}

// Resize reflows only the retained view. It performs no private reads.
func (p *attachedPresentation) Resize(width, height int) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return io.ErrClosedPipe
	}
	if p.sink == nil || p.width == width && p.height == height {
		return nil
	}
	if err := p.restore(); err != nil {
		return err
	}
	p.width, p.height, p.small = width, height, false
	return p.append("")
}

// footer wraps complete escaped spans before styling. Reserve the terminal's
// last column so neither wide text nor pending autowrap can enter the log region.
func (p *attachedPresentation) footer() []string {
	width := p.width - 1
	if width < 2 {
		return nil
	}
	fields := append([]humanField(nil), p.fields...)
	fields = append(fields, humanField{"Controls", humanSpan{Text: p.legend}})
	var lines []string
	color := humanColor(p.command.Writer)
	for _, field := range fields {
		spans := []humanSpan{hLabel(field.label + ": "), field.value}
		line, used := "", 0
		for _, span := range spans {
			var chunk strings.Builder
			flush := func() {
				line += formatHuman(color, "%s", humanSpan{Role: span.Role, Text: chunk.String()})
				chunk.Reset()
			}
			for _, r := range terminalText(span.Text) {
				cells := 1
				if r > 127 {
					cells = 2
				}
				if used+cells > width {
					flush()
					lines = append(lines, line)
					line, used = "", 0
				}
				chunk.WriteRune(r)
				used += cells
			}
			flush()
		}
		lines = append(lines, line)
	}
	return lines
}

// append is called with mu held. Only this sink receives trusted cursor bytes;
// text has already passed through the shared human renderer.
func (p *attachedPresentation) append(text string) error {
	lines := p.footer()
	if p.pinned && p.pinnedRows != len(lines) {
		if err := p.restore(); err != nil {
			return err
		}
	}
	if len(p.fields) == 0 {
		return p.raw(text)
	}
	if len(lines) == 0 || len(lines)+1 >= p.height {
		if err := p.restore(); err != nil {
			return err
		}
		if !p.small {
			p.small = true
			text += formatHuman(humanColor(p.command.Writer), "%s\n", hWarning("Terminal too small for pinned status; complete details follow."))
			text += layoutFields(humanColor(p.command.Writer), p.fields)
			text += formatHuman(humanColor(p.command.Writer), "%s: %s\n", hLabel("Controls"), p.legend)
		}
		return p.raw(text)
	}
	p.small = false
	top := p.height - len(lines) + 1
	var b strings.Builder
	if !p.pinned {
		// Scroll existing content above the reserved footer without clearing history.
		b.WriteString("\x1b[r")
		fmt.Fprintf(&b, "\x1b[%d;1H%s", p.height, strings.Repeat("\n", len(lines)))
	}
	fmt.Fprintf(&b, "\x1b[1;%dr\x1b[%d;1H", top-1, top-1)
	b.WriteString(text)
	// DEC save/restore encloses only renderer-owned cursor movement.
	b.WriteString("\x1b7")
	for i, line := range lines {
		fmt.Fprintf(&b, "\x1b[%d;1H\x1b[2K%s", top+i, line)
	}
	b.WriteString("\x1b8")
	p.pinned = true
	p.pinnedRows = len(lines)
	return p.raw(b.String())
}

func (p *attachedPresentation) raw(text string) error {
	// Trusted line breaks must also work when the input owner disables OPOST.
	text = strings.ReplaceAll(text, "\n", "\r\n")
	return p.writeRaw(text)
}

func (p *attachedPresentation) writeRaw(text string) error {
	// A foreground terminal write must not defeat the observer's second-signal
	// escape. Poll backpressure on the existing writer, without a worker, and
	// honor observation cancellation. Restore descriptor flags before returning.
	if file, ok := p.sink.(*os.File); ok {
		raw, err := file.SyscallConn()
		if err != nil {
			return err
		}
		var writeErr error
		err = raw.Control(func(fd uintptr) {
			flags, flagErr := unix.FcntlInt(fd, unix.F_GETFL, 0)
			if flagErr != nil {
				writeErr = flagErr
				return
			}
			if _, flagErr = unix.FcntlInt(fd, unix.F_SETFL, flags|unix.O_NONBLOCK); flagErr != nil {
				writeErr = flagErr
				return
			}
			defer func() {
				_, restoreErr := unix.FcntlInt(fd, unix.F_SETFL, flags)
				writeErr = errors.Join(writeErr, restoreErr)
			}()
			for len(text) > 0 {
				n, err := unix.Write(int(fd), []byte(text))
				if errors.Is(err, unix.EINTR) {
					continue
				}
				if errors.Is(err, unix.EAGAIN) {
					if p.immediate {
						writeErr = err
						return
					}
					if cancelErr := p.outputContext.Err(); cancelErr != nil {
						writeErr = cancelErr
						return
					}
					_, pollErr := unix.Poll([]unix.PollFd{{Fd: int32(fd), Events: unix.POLLOUT}}, 50)
					if pollErr != nil && !errors.Is(pollErr, unix.EINTR) {
						writeErr = pollErr
						return
					}
					continue
				}
				if err != nil {
					writeErr = err
					return
				}
				if n == 0 {
					writeErr = io.ErrShortWrite
					return
				}
				text = text[n:]
			}
		})
		return errors.Join(err, writeErr)
	}
	_, err := writeHuman(p.sink, text)
	return err
}

func (p *attachedPresentation) restore() error {
	if !p.pinned {
		return nil
	}
	returnErr := p.raw(fmt.Sprintf("\x1b[r\x1b[0m\x1b[%d;1H\x1b[J", max(1, p.height-p.pinnedRows+1)))
	if returnErr == nil {
		p.pinned = false
	}
	return returnErr
}

// Close restores output state before the main diagnostic and drops private view
// values. No input mode was acquired here, so input remains the caller's property.
func (p *attachedPresentation) Close() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return nil
	}
	p.closed = true
	p.immediate = true
	err := p.restore()
	p.fields, p.details = nil, nil
	return err
}

// finalSummary runs after input/screen restoration and worker settlement. Even
// append-only split-stream output borrows the same owner's bounded terminal sink.
func (p *attachedPresentation) finalSummary(text string) error {
	return p.finalOutput(p.command.Writer, text)
}

// finalOutput retains the closed owner's bounded file-descriptor path for both
// the summary and main's diagnostic. Pipes keep their ordinary LF framing.
func (p *attachedPresentation) finalOutput(w io.Writer, text string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	saved := p.sink
	defer func() { p.sink = saved }()
	file := outputFile(w)
	p.sink = w
	if file != nil {
		p.sink = file
	}
	p.immediate = true
	if file != nil && term.IsTerminal(int(file.Fd())) {
		return p.raw(text)
	}
	return p.writeRaw(text)
}

// notice is used by the outer observer, which must remain able to escape blocked
// worker output. A busy terminal cannot accept another cursor writer. It reports
// whether the complete notice was accepted; existing observer callers may ignore it.
func (p *attachedPresentation) notice(message string) bool {
	if !p.mu.TryLock() {
		return false
	}
	defer p.mu.Unlock()
	if !p.closed {
		p.immediate = true
		defer func() { p.immediate = false }()
		return p.append(formatHuman(humanColor(p.command.ErrWriter), "%s\n", hWarning(strings.TrimSuffix(message, "\n")))) == nil
	}
	return false
}

// closeAttachedPresentation retains an existing failure when restoration fails.
func closeAttachedPresentation(p *attachedPresentation, err *error) {
	*err = errors.Join(*err, p.Close())
}
