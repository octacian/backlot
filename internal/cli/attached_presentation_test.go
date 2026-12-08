package cli

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"

	v1 "github.com/octacian/backlot/api/v1"
	urfave "github.com/urfave/cli/v3"
)

func attachedView(t *testing.T, sink io.Writer) (*attachedPresentation, v1.AttachedRecord) {
	t.Helper()
	c := &urfave.Command{Writer: sink, ErrWriter: sink}
	p := &attachedPresentation{command: c, sink: sink, width: 100, height: 24, legend: "Ctrl+C: stop"}
	record := v1.AttachedRecord{Type: "ready", Result: &v1.InstanceResponse{Instance: v1.Instance{ID: strings.Repeat("a", 64), Status: v1.RuntimeReady, Execution: &v1.ExecutionResult{Attempt: "owned-attempt", Origin: "https://scene.example.test/complete/path"}}, StartupDetails: &v1.StartupSummary{Attempt: "owned-attempt", Details: []v1.StartupDetail{{StartupDetailSelection: v1.StartupDetailSelection{Label: "Connection"}, Value: "selected-private-value", Sensitive: true}}}}}
	return p, record
}

func TestAttachedFooterRetainsCompleteAuthorizedView(t *testing.T) {
	var out bytes.Buffer
	p, record := attachedView(t, &out)
	record.Result.StartupDetails.Details = append(record.Result.StartupDetails.Details, v1.StartupDetail{StartupDetailSelection: v1.StartupDetailSelection{Label: "Hostile\x1b[2J"}, Value: "世界\n\x1b[31m\xff"})
	if err := p.Present(record); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 25; i++ {
		if err := p.Present(v1.AttachedRecord{Type: "log", Log: &v1.LogRecord{Message: "service\x1b[2J\nnext", Attempt: "owned-attempt"}}); err != nil {
			t.Fatal(err)
		}
	}
	if strings.Contains(out.String(), "\x1b[2J") || strings.Contains(out.String(), "\x1b[31m") {
		t.Fatal("application controls executed")
	}
	if err := p.Resize(23, 40); err != nil {
		t.Fatal(err)
	}
	lines := p.footer()
	var joined strings.Builder
	for _, line := range lines {
		if cellWidth(line) > 22 {
			t.Fatalf("footer exceeds reserved width: %q", line)
		}
		joined.WriteString(line)
	}
	for _, value := range []string{record.Result.Instance.ID, record.Result.Instance.Execution.Origin, "selected-private-value", "世界\\n\\x1b[31m\\xff", "Ctrl+C: stop"} {
		if !strings.Contains(joined.String(), value) {
			t.Fatalf("lost complete field %q: %s", value, joined.String())
		}
	}
	// Stopping observes the same owned attempt; it must not discard its view early.
	next := *record.Result
	next.Instance.Status = v1.Stopping
	next.StartupDetails = nil
	if err := p.Present(v1.AttachedRecord{Type: "stopping", Result: &next}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(p.footer(), ""), "selected-private-value") {
		t.Fatal("discarded authorized view while attached")
	}
	if next.StartupDetails != nil {
		t.Fatal("view mutated retained response")
	}
	if err := p.SetLegend("Ctrl+C: stop; d: detach"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(p.footer(), ""), "d: detach") {
		t.Fatal("caller legend missing")
	}
	out.Reset()
	next.Instance.Status = v1.RuntimeReady
	if err := p.Present(v1.AttachedRecord{Type: "failure", Result: &next, Error: &v1.PlanError{Code: "observation_failed", Message: "Last observed snapshot; current state unknown"}}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "selected-private-value") || !strings.Contains(strings.Join(p.footer(), ""), "last observed: ready") {
		t.Fatal("failure view revealed retained secrets or asserted current readiness")
	}
	if err := p.Close(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "\x1b[r\x1b[0m") || p.fields != nil || p.details != nil {
		t.Fatal("restoration or transient value disposal missing")
	}
	if err := p.Present(record); !errors.Is(err, io.ErrClosedPipe) {
		t.Fatal("closed owner accepted output", err)
	}
}

func TestAttachedTooSmallFallbackAndDisclosureUnavailable(t *testing.T) {
	var out bytes.Buffer
	p, record := attachedView(t, &out)
	if err := p.Present(record); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := p.Resize(12, 4); err != nil {
		t.Fatal(err)
	}
	for _, value := range []string{"Terminal too small", record.Result.Instance.ID, record.Result.Instance.Execution.Origin, "Connection: selected-private-value", "Ctrl+C: stop"} {
		if !strings.Contains(out.String(), value) {
			t.Fatal("fallback lost material field", value, out.String())
		}
	}
	if p.pinned {
		t.Fatal("impossible footer remained pinned")
	}
	if err := p.Resize(120, 30); err != nil || !p.pinned {
		t.Fatal("resize did not restore pinning", err)
	}
	out.Reset()
	record.Result.StartupDetails = &v1.StartupSummary{Warning: &v1.PlanError{Code: "startup_details_unavailable", Message: "Startup details unavailable"}}
	if err := p.Present(record); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "selected-private-value") || !strings.Contains(strings.Join(p.footer(), ""), "Startup details unavailable") {
		t.Fatal("partial or stale disclosure")
	}
}

type failAttachedWriter struct {
	bytes.Buffer
	fail bool
}

func (w *failAttachedWriter) Write(data []byte) (int, error) {
	if w.fail {
		return 0, io.ErrClosedPipe
	}
	return w.Buffer.Write(data)
}
func (w *failAttachedWriter) WriteString(text string) (int, error) { return w.Write([]byte(text)) }

func TestAttachedRestoresAfterWriteFailure(t *testing.T) {
	var sink failAttachedWriter
	p, record := attachedView(t, &sink)
	sink.fail = true
	if err := p.Present(record); !errors.Is(err, io.ErrClosedPipe) {
		t.Fatal("write error lost", err)
	}
	sink.fail = false
	if err := p.Close(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(sink.String(), "\x1b[r\x1b[0m") {
		t.Fatal("no restore after partial frame failure")
	}
}

func TestAttachedOutputDestinationsShareOwner(t *testing.T) {
	var out bytes.Buffer
	p, record := attachedView(t, &out)
	if err := p.Present(record); err != nil {
		t.Fatal(err)
	}
	c := p.outputCommand()
	var done sync.WaitGroup
	for _, writer := range []io.Writer{c.Writer, c.ErrWriter} {
		done.Add(1)
		go func(w io.Writer) {
			defer done.Done()
			for i := 0; i < 10; i++ {
				if _, err := humanPrintln(w, "complete-record"); err != nil {
					t.Error(err)
				}
			}
		}(writer)
	}
	done.Wait()
	if strings.Count(out.String(), "complete-record") != 20 {
		t.Fatal("lost concurrent output")
	}
	if !p.pinned {
		t.Fatal("append destroyed footer")
	}
}

func TestAttachedPlainAndMachineKeepOriginalRecords(t *testing.T) {
	for _, machine := range []bool{false, true} {
		var expected, actual bytes.Buffer
		c := &urfave.Command{Name: "attached", Writer: &actual, ErrWriter: &actual, Flags: []urfave.Flag{&urfave.BoolFlag{Name: "json"}}, Action: func(_ context.Context, c *urfave.Command) error {
			_, record := attachedView(t, &actual)
			original := *c
			original.Writer, original.ErrWriter = &expected, &expected
			if err := attachedRecord(&original, record); err != nil {
				return err
			}
			p := newAttachedPresentation(c)
			if p.sink != nil {
				t.Fatal("pipe granted screen ownership")
			}
			if err := p.Present(record); err != nil {
				return err
			}
			return p.Close()
		}}
		args := []string{"attached"}
		if machine {
			args = append(args, "--json")
		}
		if err := c.Run(context.Background(), args); err != nil {
			t.Fatal(err)
		}
		if actual.String() != expected.String() || strings.Contains(actual.String(), "\x1b[") {
			t.Fatal("plain/machine records changed")
		}
	}
}
