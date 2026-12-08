package cli

import (
	"fmt"
	v1 "github.com/octacian/backlot/api/v1"
	urfave "github.com/urfave/cli/v3"
	"strings"
)

func diagnosisOutput(c *urfave.Command, r v1.DiagnosisResponse) error {
	// Existing terminal sanitization also covers paths and command argument presentation.
	w := humanOutputWriter(c, c.Writer)
	if _, err := humanPrintf(w, "%s %d candidates; %d blockers across candidate repair previews (%d from alternative candidates; use --section blockers). %d affected consumers; %d settled records summarized (use --section history).\n", hLabel("Recovery:"), r.Candidates, r.Blockers, r.AlternativeBlockers, r.Consumers, r.History); err != nil {
		return err
	}
	for _, e := range r.Entries {
		switch e.Kind {
		case "candidate":
			candidate := e.Candidate
			if _, err := humanPrintf(w, "%s %s; project %s\n%s %s\n%s %s\n", hLabel("Checkout"), hID(candidate.CheckoutID), hID(candidate.ProjectID), hLabel("  Origin:"), candidate.Origin.Path, hLabel("  Current:"), candidate.Current.Path); err != nil {
				return err
			}
			for _, fact := range candidate.Facts {
				if !c.Bool("verbose") {
					continue
				}
				if _, err := humanPrintln(w, "  "+fact); err != nil {
					return err
				}
			}
		case "blocker", "notice":
			b := e.Reason
			kind := humanSpan{Role: humanInfo, Text: e.Kind}
			if e.Kind == "blocker" {
				kind.Role = humanWarning
			}
			if _, err := humanPrintf(w, "%s [%s] preview checkout=%s project=%s; affected checkout=%s instance=%s scene=%s component=%s: %s\n", kind, b.Code, hID(b.PreviewCheckoutID), hID(b.PreviewProjectID), hID(b.CheckoutID), hID(b.InstanceID), b.Scene, b.Component, b.Message); err != nil {
				return err
			}
		case "consumer":
			i := e.Consumer
			if _, err := humanPrintf(w, "%s %s (%s, %s); checkout %s; launched at %s; current %s\n", hLabel("Consumer"), hID(i.InstanceID), i.Scene, hStatus(i.Status), hID(i.CheckoutID), i.RecordedPath, i.CurrentPath); err != nil {
				return err
			}
		}
		for _, action := range e.Actions {
			if _, err := humanPrintln(w, "  "+action.Purpose); err != nil {
				return err
			}
			if len(action.CallerInputs) > 0 {
				if _, err := humanPrintln(w, hLabel("  Replace caller-supplied values:"), strings.Join(action.CallerInputs, ", ")); err != nil {
					return err
				}
			}
			if _, err := humanPrintln(w, hCommand("  "+recoveryCommand(action))); err != nil {
				return err
			}
		}
	}
	if r.Next != "" {
		args := []string{"project", "diagnose", "--project", r.Request.Selection.ProjectPath, "--section", r.Request.Section, "--limit", fmt.Sprint(r.Request.Limit), "--cursor", r.Next}
		q := r.Request.Selection
		for _, v := range [][2]string{{"--checkout-id", q.CheckoutID}, {"--project-id", q.ProjectID}, {"--config", q.ConfigPath}, {"--state-dir", c.String("state-dir")}} {
			if v[1] != "" {
				args = append(args, v[0], v[1])
			}
		}
		if _, err := humanPrintln(w, hLabel("Continue:"), hCommand(recoveryCommand(v1.RecoveryAction{Args: append([]string{"backlot"}, args...), RegistryRoot: q.RegistryRoot}))); err != nil {
			return err
		}
	}
	return nil
}

func recoveryCommand(a v1.RecoveryAction) string {
	args := make([]string, len(a.Args))
	for n, arg := range a.Args {
		args[n] = cleanupShellQuote(arg)
	}
	prefix := ""
	if a.RegistryRoot != "" {
		prefix = "BACKLOT_PROJECT_CONFIG_DIR=" + cleanupShellQuote(a.RegistryRoot) + " "
	}
	return prefix + strings.Join(args, " ")
}
