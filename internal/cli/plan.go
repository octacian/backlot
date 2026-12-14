package cli

import (
	"context"
	"io"

	v1 "github.com/octacian/backlot/api/v1"
	"github.com/octacian/backlot/internal/plan"
	urfave "github.com/urfave/cli/v3"
)

func planCommand() *urfave.Command {
	return &urfave.Command{Name: "plan", Usage: "Validate an offline scene plan without executing work", ArgsUsage: "<scene> [-- args...]", Description: "Validate typed values and argv without allocation. Compositions retain unresolved references; sensitive values are redacted. Forwarded arguments append literally to the disposable terminal job or persistent args_component. Example: backlot plan test --project . -- -run TestExample", Flags: []urfave.Flag{&urfave.StringFlag{Name: "project", Usage: "Project directory or manifest path"}, &urfave.StringFlag{Name: "config", Usage: "Machine configuration path"}}, Action: func(_ context.Context, c *urfave.Command) error {
		if c.Args().Len() == 0 {
			return output(c, nil, &v1.PlanError{Code: "invalid_arguments", Message: "plan requires a scene name"})
		}
		result, err := plan.Resolve(v1.PlanRequest{Scene: c.Args().First(), ProjectPath: c.String("project"), ConfigPath: c.String("config"), TerminalArgs: c.Args().Tail()})
		if err != nil || c.Bool("json") {
			return output(c, result, err)
		}
		if _, err := humanPrintf(c.Writer, "%s %s/%s (%s)\nNo work executed; allocation values remain symbolic and secrets are redacted.\n", hLabel("Plan"), result.Project, result.Scene, result.Lifetime); err != nil {
			return err
		}
		rows := [][]humanSpan{}
		for _, component := range result.Components {
			rows = append(rows, []humanSpan{hLabel(component.Name), plain(component.Runtime), plain(component.Kind)})
		}
		if err := summaryTable(c.Writer, []string{"Component", "Runtime", "Kind"}, rows); err != nil {
			return err
		}

		if !c.Bool("verbose") {
			return nil
		}
		if _, err := humanPrintln(c.Writer, hLabel("Checkout:"), result.Checkout); err != nil {
			return err
		}
		return executableOutput(c.Writer, result, "caller/offline selection")
	}}
}

func executableOutput(w io.Writer, result v1.PlanResponse, context string) error {
	for _, component := range result.Components {
		readiness, probeDirectory := "", ""
		if component.Readiness != nil {
			readiness, probeDirectory = component.Readiness.Executable, component.Readiness.WorkingDirectory
		}
		for _, selection := range []struct{ role, path, directory string }{{"command", component.Executable, component.WorkingDirectory}, {"readiness", readiness, probeDirectory}} {
			if selection.path == "" {
				continue
			}
			if _, err := humanPrintf(w, "  %s %s (%s): %q\n", hLabel(component.Name), selection.role, context, selection.path); err != nil {
				return err
			}
			if selection.directory != "" {
				if _, err := humanPrintf(w, "    working directory: %q\n", selection.directory); err != nil {
					return err
				}
			}
		}
	}
	return nil
}
