package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	v1 "github.com/octacian/backlot/api/v1"
	"github.com/octacian/backlot/internal/plan"
	urfave "github.com/urfave/cli/v3"
	"golang.org/x/term"
)

// terminalText keeps untrusted control bytes visible without executing them.
// Newlines are retained only by the renderer, never by application fields.
func terminalText(s string) string {
	var b strings.Builder
	for len(s) > 0 {
		r, n := utf8.DecodeRuneInString(s)
		if r == utf8.RuneError && n == 1 {
			fmt.Fprintf(&b, "\\x%02x", s[0])
		} else if unicode.IsControl(r) || unicode.In(r, unicode.Cf, unicode.Zl, unicode.Zp) {
			b.WriteString(strings.Trim(strconv.QuoteRune(r), "'"))
		} else {
			b.WriteRune(r)
		}
		s = s[n:]
	}
	return b.String()
}

// humanError protects the final main-owned diagnostic while preserving classification.
type humanError struct{ error }

func (e humanError) Error() string { return terminalText(e.error.Error()) }
func (e humanError) Unwrap() error { return e.error }

type humanWriter struct {
	writer io.Writer
	color  bool
}

func (w humanWriter) Write(p []byte) (int, error) {
	lines := strings.Split(string(p), "\n")
	for i, line := range lines {
		lines[i] = terminalText(line)
	}
	text := strings.Join(lines, "\n")
	n, err := io.WriteString(w.writer, text)
	if err == nil && n != len(text) {
		err = io.ErrShortWrite
	}
	if err != nil {
		return 0, err
	}
	return len(p), nil
}

// terminalWidth returns zero when the destination has no usable terminal width.
// Color forcing never grants a pipe or dumb terminal layout capabilities.
func terminalWidth(w io.Writer) int {
	if os.Getenv("TERM") == "dumb" {
		return 0
	}
	switch v := w.(type) {
	case lifecycleWriter:
		return terminalWidth(v.writer)
	case humanWriter:
		return terminalWidth(v.writer)
	}
	if f, ok := w.(interface{ Fd() uintptr }); ok && term.IsTerminal(int(f.Fd())) {
		width, _, err := term.GetSize(int(f.Fd()))
		if err == nil && width > 0 {
			return width
		}
	}
	return 0
}
func humanOutputWriter(c *urfave.Command, w io.Writer) io.Writer {
	if l, ok := w.(lifecycleWriter); ok {
		l.writer = humanOutputWriter(c, l.writer)
		return l
	}
	if _, ok := w.(humanWriter); ok {
		return w
	}
	color := false
	if c.String("color") == "always" {
		color = true
	} else if c.String("color") != "never" && os.Getenv("NO_COLOR") == "" && os.Getenv("TERM") != "dumb" {
		if f, ok := w.(interface{ Fd() uintptr }); ok {
			color = term.IsTerminal(int(f.Fd()))
		}
	}
	return humanWriter{w, color}
}

// cellWidth conservatively budgets two cells for non-ASCII runes; overestimating
// combining marks selects the safe stacked layout rather than clipping values.
func cellWidth(s string) int {
	width := 0
	for _, r := range terminalText(s) {
		if r > 127 {
			width += 2
		} else {
			width++
		}
	}
	return width
}

// summaryTable samples the destination once for each finite unit or stream event.
func summaryTable(w io.Writer, headers []string, rows [][]humanSpan) error {
	_, err := writeHuman(w, layoutTable(humanColor(w), terminalWidth(w), headers, rows))
	return err
}

// layoutTable preserves complete fields, choosing labelled records if they cannot
// all fit. The conservative cell budget can stack early, never truncate text.
func layoutTable(color bool, width int, headers []string, rows [][]humanSpan) string {
	if len(rows) == 0 {
		return formatHuman(color, "  %s: none.\n", hLabel(headers[0]))
	}
	widths := make([]int, len(headers))
	for i, h := range headers {
		widths[i] = cellWidth(h)
	}
	for _, row := range rows {
		for i, s := range row {
			widths[i] = max(widths[i], cellWidth(s.Text))
		}
	}
	total := max(0, len(headers)-1) * 2
	for _, n := range widths {
		total += n
	}
	var b strings.Builder
	if width <= 0 || total > width {
		for n, row := range rows {
			if n > 0 {
				b.WriteByte('\n')
			}
			for i, s := range row {
				b.WriteString(formatHuman(color, "  %s: %s\n", hLabel(headers[i]), s))
			}
		}
		return b.String()
	}
	heading := make([]humanSpan, len(headers))
	for i, h := range headers {
		heading[i] = hLabel(h)
	}
	for _, row := range append([][]humanSpan{heading}, rows...) {
		for i, s := range row {
			b.WriteString(formatHuman(color, "%s", s))
			if i+1 < len(row) {
				b.WriteString(strings.Repeat(" ", widths[i]-cellWidth(s.Text)+2))
			}
		}
		b.WriteByte('\n')
	}
	return b.String()
}

type humanField struct {
	label string
	value humanSpan
}

func humanFields(w io.Writer, fields ...humanField) error {
	_, err := writeHuman(w, layoutFields(humanColor(w), fields))
	return err
}

func layoutFields(color bool, fields []humanField) string {
	var b strings.Builder
	for _, field := range fields {
		b.WriteString(formatHuman(color, "  %s: %s\n", hLabel(field.label), field.value))
	}
	return b.String()
}

func humanList(w io.Writer, label string, items []string) error {
	_, err := writeHuman(w, layoutList(humanColor(w), label, items))
	return err
}

func layoutList(color bool, label string, items []string) string {
	var b strings.Builder
	b.WriteString(formatHuman(color, "%s:\n", hLabel(label)))
	if len(items) == 0 {
		b.WriteString("  None.\n")
	}
	for _, item := range items {
		b.WriteString(formatHuman(color, "  - %s\n", item))
	}
	return b.String()
}

// humanBlock accepts separate logical lines, not embedded application newlines.
func humanBlock(w io.Writer, label humanSpan, lines ...humanSpan) error {
	_, err := writeHuman(w, layoutBlock(humanColor(w), label, lines))
	return err
}

func layoutBlock(color bool, label humanSpan, lines []humanSpan) string {
	var b strings.Builder
	b.WriteString(formatHuman(color, "%s:\n", label))
	if len(lines) == 0 {
		b.WriteString("  None.\n")
	}
	for _, line := range lines {
		b.WriteString(formatHuman(color, "  %s\n", line))
	}
	return b.String()
}

func sceneCompletion(_ context.Context, c *urfave.Command) {
	if c.Args().Len() > 1 {
		return
	}
	result, err := plan.ListScenes(c.String("project"))
	if err != nil {
		return
	}
	for _, s := range result.Scenes {
		if strings.HasPrefix(s.Name, c.Args().First()) {
			if _, err := fmt.Fprintln(c.Writer, s.Name); err != nil {
				return
			}
		}
	}
}

// observedProgress emits only changes already returned by the existing observer.
func observedProgress(c *urfave.Command, instance v1.Instance, previous *string) error {
	state := string(instance.Status)
	if c.Bool("json") || state == *previous {
		return nil
	}
	*previous = state
	if !c.Bool("verbose") {
		_, err := humanPrintf(humanOutputWriter(c, c.ErrWriter), "Observed %s: %s\n", hID(instance.ID), hStatus(instance.Status))
		return err
	}
	_, err := humanPrintf(humanOutputWriter(c, c.ErrWriter), "Observed %s: %s (attempt %s)\n", hID(instance.ID), hStatus(instance.Status), hID(startupAttempt(instance)))
	return err
}
