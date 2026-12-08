package cli

import (
	"errors"
	"fmt"
	"io"
	"strings"

	urfave "github.com/urfave/cli/v3"
)

// humanRole describes a known fact, never a classification of rendered prose.
type humanRole uint8

const (
	humanProse humanRole = iota
	humanLabel
	humanURL
	humanCommand
	humanIdentity
	humanInfo
	humanSuccess
	humanWarning
	humanFailure
)

// humanSpan carries plain text; only the destination renderer owns ANSI bytes.
type humanSpan struct {
	// Role identifies the semantic fact supplied by the caller.
	Role humanRole
	// Text is unescaped field content, without renderer-owned controls.
	Text string
}

func hLabel(s string) humanSpan    { return humanSpan{humanLabel, s} }
func hID(s string) humanSpan       { return humanSpan{humanIdentity, s} }
func hURL(s string) humanSpan      { return humanSpan{humanURL, s} }
func hCommand(s string) humanSpan  { return humanSpan{humanCommand, s} }
func hWarning(s string) humanSpan  { return humanSpan{humanWarning, s} }
func hFailure(value any) humanSpan { return humanSpan{humanFailure, fmt.Sprint(value)} }

// hStatus accepts only known status/outcome fields at call sites. Unknown enum
// extensions stay neutral; a familiar word in application prose conveys no proof.
func hStatus(value any) humanSpan {
	text := fmt.Sprint(value)
	role := humanProse
	switch text {
	case "ready", "succeeded", "ok", "complete", "completed", "settled", "done", "observed_empty", "trusted":
		role = humanSuccess
	case "failed", "error", "rejected":
		role = humanFailure
	case "unknown", "unresolved", "unsettled", "unsupported", "deferred", "cancelled", "unattempted", "incomplete", "authority_lost", "blocked", "unavailable", "uncertain", "untrusted", "interrupted", "partial":
		role = humanWarning
	case "preparing", "prepared", "starting", "stopping", "running", "accepted", "acknowledged":
		role = humanInfo
	}
	return humanSpan{role, text}
}

// humanArgument formats each field before escaping it. Layout stays in the trusted
// format string, so application newlines cannot manufacture labels or ANSI spans.
type humanArgument struct {
	value any
	color bool
}

// Format implements fmt.Formatter with escaping before semantic styling.
func (a humanArgument) Format(state fmt.State, verb rune) {
	role, value := humanProse, a.value
	if span, ok := value.(humanSpan); ok {
		role, value = span.Role, span.Text
	}
	format := "%"
	for _, flag := range "#0+- " {
		if state.Flag(int(flag)) {
			format += string(flag)
		}
	}
	if width, ok := state.Width(); ok {
		format += fmt.Sprint(width)
	}
	if precision, ok := state.Precision(); ok {
		format += "." + fmt.Sprint(precision)
	}
	text := terminalText(fmt.Sprintf(format+string(verb), value))
	styles := [...]string{"", "1", "4;36", "1;36", "35", "36", "32", "33", "31"}
	if a.color && role > humanProse && int(role) < len(styles) && text != "" {
		text = "\x1b[" + styles[role] + "m" + text + "\x1b[0m"
	}
	_, _ = io.WriteString(state, text)
}

func humanColor(w io.Writer) bool {
	switch w := w.(type) {
	case humanWriter:
		return w.color
	case lifecycleWriter:
		return humanColor(w.writer)
	default:
		return false
	}
}

// writeHuman bypasses escaping only for text assembled by this renderer. Preserve
// lifecycle serialization around the entire record, including its style resets.
func writeHuman(w io.Writer, text string) (int, error) {
	switch w := w.(type) {
	case humanWriter:
		return writeHuman(w.writer, text)
	case lifecycleWriter:
		w.mu.Lock()
		defer w.mu.Unlock()
		return writeHuman(w.writer, text)
	default:
		n, err := io.WriteString(w, text)
		if err == nil && n != len(text) {
			err = io.ErrShortWrite
		}
		return n, err
	}
}
func humanPrintf(w io.Writer, format string, args ...any) (int, error) {
	return writeHuman(w, formatHuman(humanColor(w), format, args...))
}

// formatHuman renders trusted layout and escaped fields without performing I/O.
func formatHuman(color bool, format string, args ...any) string {
	fields := make([]any, len(args))
	for i, arg := range args {
		fields[i] = humanArgument{arg, color}
	}
	return fmt.Sprintf(format, fields...)
}
func humanPrintln(w io.Writer, args ...any) (int, error) {
	return humanPrintf(w, strings.TrimSuffix(strings.Repeat("%v ", len(args)), " ")+"\n", args...)
}

// WriteDiagnostic emits the single main-owned diagnostic without changing its
// classification or exit status. Machine diagnostics retain their original bytes.
// Post-detach failures retain bounded output through the closed terminal owner.
func WriteDiagnostic(c *urfave.Command, err error) error {
	if c.Bool("json") {
		_, writeErr := fmt.Fprintln(c.ErrWriter, err)
		return writeErr
	}
	var released *releasedOutputError
	if errors.As(err, &released) && released.owner != nil {
		writer := humanOutputWriter(c, c.ErrWriter)
		return released.owner.finalOutput(writer, formatHuman(humanColor(writer), "%s\n", hFailure(err)))
	}
	_, writeErr := humanPrintln(humanOutputWriter(c, c.ErrWriter), hFailure(err))
	return writeErr
}

func hExit(code *int, text string) humanSpan {
	role := humanWarning
	if code != nil {
		role = humanSuccess
		if *code != 0 {
			role = humanFailure
		}
	}
	return humanSpan{role, text}
}
