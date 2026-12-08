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
	if w.color && (strings.HasPrefix(text, "Instance ") || strings.HasPrefix(text, "STATUS ") || strings.HasPrefix(text, "COMPONENT ")) {
		text = "\x1b[1m" + text + "\x1b[0m"
	}
	n, err := io.WriteString(w.writer, text)
	if err == nil && n != len(text) {
		err = io.ErrShortWrite
	}
	if err != nil {
		return 0, err
	}
	return len(p), nil
}
func terminalWidth(w io.Writer) int {
	if l, ok := w.(lifecycleWriter); ok {
		w = l.writer
	}
	if h, ok := w.(humanWriter); ok {
		w = h.writer
	}
	if f, ok := w.(interface{ Fd() uintptr }); ok {
		width, _, err := term.GetSize(int(f.Fd()))
		if err == nil {
			return width
		}
	}
	return 80
}
func humanOutputWriter(c *urfave.Command, w io.Writer) io.Writer {
	if l, ok := w.(lifecycleWriter); ok {
		if _, wrapped := l.writer.(humanWriter); wrapped {
			return w
		}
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

// summaryTable falls back to labelled rows rather than cutting identities or failures.
func summaryTable(w io.Writer, headers []string, rows [][]string) error {
	widths := make([]int, len(headers))
	total := 0
	for i, h := range headers {
		widths[i] = cellWidth(h)
	}
	for _, row := range rows {
		for i, s := range row {
			widths[i] = max(widths[i], cellWidth(s))
		}
	}
	for _, n := range widths {
		total += n + 2
	}
	if total > terminalWidth(w) {
		for _, row := range rows {
			for i, s := range row {
				if _, err := fmt.Fprintf(w, "%s: %s\n", headers[i], s); err != nil {
					return err
				}
			}
			if _, err := fmt.Fprintln(w); err != nil {
				return err
			}
		}
		return nil
	}
	for _, row := range append([][]string{headers}, rows...) {
		for i, s := range row {
			if _, err := fmt.Fprintf(w, "%s%s", s, strings.Repeat(" ", widths[i]-cellWidth(s)+2)); err != nil {
				return err
			}
		}
		if _, err := fmt.Fprintln(w); err != nil {
			return err
		}
	}
	return nil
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
		_, err := fmt.Fprintf(humanOutputWriter(c, c.ErrWriter), "Observed %s: %s\n", instance.ID, state)
		return err
	}
	_, err := fmt.Fprintf(humanOutputWriter(c, c.ErrWriter), "Observed %s: %s (attempt %s)\n", instance.ID, state, startupAttempt(instance))
	return err
}
