package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"

	v1 "github.com/octacian/backlot/api/v1"
	"github.com/octacian/backlot/internal/manifest"
	"github.com/octacian/backlot/internal/plan"
	"github.com/octacian/backlot/internal/projectconfig"
	urfave "github.com/urfave/cli/v3"
	"golang.org/x/term"
)

func projectCommand() *urfave.Command {
	return &urfave.Command{Name: "project", Usage: "Manage explicit private project setup", Commands: []*urfave.Command{projectIdentityCommand("diagnose"), projectIdentityCommand("reassociate"), {Name: "setup", ArgsUsage: " ", Description: "Inspect registered setup without flags; first setup prompts in a terminal. Explicit edits preserve unspecified private entries. Reassociation without input edits enrolls an exact existing or same-path staged association without rotating its private generation. Mismatched legacy locations require explicit new values; different-path marker copies require selected-path repair. Fresh setup at another path does not import old credentials.\n\nExamples:\n  backlot project setup\n  backlot project setup --edit\n  backlot project setup --from private.yaml --reassociate", Usage: "Configure once or inspect registered inputs and tools", Flags: []urfave.Flag{
		&urfave.StringFlag{Name: "project", Usage: "Project directory or manifest path (default: discover from working directory)"}, &urfave.StringFlag{Name: "config", Usage: "Machine configuration path (default: per-user configuration)"}, &urfave.StringFlag{Name: "from", Usage: "Import bounded private YAML/JSON document; - reads stdin"},
		&urfave.StringSliceFlag{Name: "generate", Usage: "Explicitly accept generation for a declared eligible input; repeat for multiple inputs"},
		&urfave.StringSliceFlag{Name: "remove-input", Usage: "Remove a named private input entry; repeat for multiple entries"}, &urfave.StringSliceFlag{Name: "remove-tool", Usage: "Remove a named private tool override; repeat for multiple entries"},
		&urfave.BoolFlag{Name: "edit", Usage: "Explicitly edit existing setup; prompt unless importing or generating values"}, &urfave.BoolFlag{Name: "reassociate", Usage: "Register moved or replaced project identity with explicit new values; do not import old credentials"},
		&urfave.BoolFlag{Name: "dangerously-reveal-secrets", Usage: "Reveal configured secrets in local inspection only"},
	}, Action: func(ctx context.Context, c *urfave.Command) error {
		if c.Args().Len() != 0 {
			return output(c, nil, &v1.PlanError{Code: "invalid_arguments", Message: "project setup takes flags only; use --from FILE/- for values"})
		}
		return projectSetup(ctx, c)
	}}}}
}

func projectSetup(ctx context.Context, c *urfave.Command) error {
	request := v1.ProjectSetupRequest{ProjectPath: c.String("project"), ConfigPath: c.String("config"), Generate: c.StringSlice("generate"), RemoveInputs: c.StringSlice("remove-input"), RemoveTools: c.StringSlice("remove-tool"), Edit: c.Bool("edit"), Reassociate: c.Bool("reassociate"), RevealSecrets: c.Bool("dangerously-reveal-secrets")}
	bad := func(message string) error {
		return output(c, nil, &v1.PlanError{Code: "invalid_arguments", Message: message})
	}

	from := c.String("from")
	mutation := from != "" || request.Edit || request.Reassociate || len(request.Generate) > 0 || len(request.RemoveInputs) > 0 || len(request.RemoveTools) > 0
	if request.RevealSecrets && mutation {
		return bad("--dangerously-reveal-secrets is inspection-only and cannot be combined with edits")
	}
	update := v1.PrivateConfig{Version: v1.ManifestVersion}
	if from != "" {
		var data []byte
		var err error
		sourcePath := from
		if from == "-" {
			sourcePath = "stdin"
		}
		format := filepath.Ext(from)
		if from == "-" {
			data, err = io.ReadAll(io.LimitReader(terminalInput{ctx: ctx, fd: int(os.Stdin.Fd())}, manifest.MaxBytes+1))
			format = ".yaml"
			if ctx.Err() != nil {
				return output(c, nil, ctx.Err())
			}
		} else {
			data, err = projectconfig.Read(from)
		}
		if err != nil {
			return output(c, nil, manifest.SourceError(err, "import", sourcePath))
		}
		update = v1.PrivateConfig{}
		if err := manifest.Decode(data, format, &update); err != nil {
			return output(c, nil, manifest.SourceError(err, "import", sourcePath))
		}
		if err := manifest.ValidatePrivate(update, v1.Manifest{}, false); err != nil {
			return output(c, nil, manifest.SourceError(err, "import", sourcePath))
		}
		request.Update = &update
	}
	setup, err := plan.OpenSetup(request)
	if err != nil {
		return output(c, nil, err)
	}
	result := setup.Inspect()
	if request.Reassociate && from == "" && !request.Edit && len(request.Generate) == 0 && len(request.RemoveInputs) == 0 && len(request.RemoveTools) == 0 && result.Registered {
		result, err = setup.Enroll(ctx)
		if err != nil {
			return output(c, nil, err)
		}
		return setupOutput(c, result)
	}
	interactive := term.IsTerminal(int(os.Stdin.Fd()))
	if !mutation && result.Registered {
		return setupOutput(c, result)
	}
	if !mutation && request.RevealSecrets {
		return setupOutput(c, result)
	}
	if from == "" && len(request.Generate) == 0 && (request.Edit || request.Reassociate || (len(request.RemoveInputs) == 0 && len(request.RemoveTools) == 0)) {
		if !interactive {
			return bad("first setup or --edit requires a terminal, --from FILE/- or explicit --generate NAME")
		}
		update, err = walkSetup(ctx, c, result)
		if err != nil {
			return output(c, nil, err)
		}
	}
	if ctx.Err() != nil {
		return output(c, nil, ctx.Err())
	}
	result, err = setup.Save(ctx, update, request.Generate, request.RemoveInputs, request.RemoveTools)
	if err != nil {
		if from != "" {
			sourcePath := from
			if from == "-" {
				sourcePath = "stdin"
			}
			err = manifest.SourceError(err, "import", sourcePath)
		}
		return output(c, nil, err)
	}
	if err := setupOutput(c, result); err != nil {
		return fmt.Errorf("%w: %w", &v1.PlanError{Code: "setup_committed_uncertain", Message: "setup committed but response delivery failed; inspect project setup before retrying; rollback was not performed"}, err)
	}
	return nil
}

func setupOutput(c *urfave.Command, result v1.ProjectSetupResponse) error {
	if c.Bool("json") {
		return output(c, result, nil)
	}
	human := *c
	human.Writer = humanOutputWriter(c, c.Writer)
	c = &human
	if _, err := humanPrintf(c.Writer, "%s registered=%t changed=%t\n%s %s\n", hLabel("Project setup:"), result.Registered, result.Changed, hLabel("Association:"), hStatus(result.Association)); err != nil {
		return err
	}
	if c.Bool("verbose") {
		if _, err := humanPrintln(c.Writer, hLabel("Private configuration:"), result.PrivatePath); err != nil {
			return err
		}
	}
	rows := [][]humanSpan{}
	for _, input := range result.Inputs {
		if !c.Bool("verbose") && input.Configured && input.RevealedValue == nil {
			continue
		}
		status := "missing"
		if input.Configured {
			status = "configured"
		}
		value := ""
		if input.RevealedValue != nil {
			value = *input.RevealedValue
		}
		rows = append(rows, []humanSpan{hLabel(input.Name), plain(status), plain(value)})
	}
	if len(rows) > 0 || len(result.Inputs) == 0 {
		if err := summaryTable(c.Writer, []string{"Input", "State", "Explicitly revealed value"}, rows); err != nil {
			return err
		}
	}
	if c.Bool("verbose") {
		rows = nil
		for _, tool := range result.Tools {
			rows = append(rows, []humanSpan{hLabel(tool.Name), plain(tool.Executable)})
		}
		return summaryTable(c.Writer, []string{"Tool", "Executable"}, rows)
	}

	return nil
}

func walkSetup(ctx context.Context, c *urfave.Command, status v1.ProjectSetupResponse) (result v1.PrivateConfig, resultErr error) {
	update := v1.PrivateConfig{Version: v1.ManifestVersion, Inputs: map[string]string{}, Tools: map[string]string{}}
	// Raw terminal reads return Ctrl-C/Ctrl-D as cancellation; deferred restoration
	// restores the original terminal state on every return, including hidden entry.
	terminal, restore, err := setupTerminal(ctx, c.ErrWriter)
	if err != nil {
		return update, err
	}
	defer func() {
		if err := restore(); err != nil && resultErr == nil {
			resultErr = err
		}
	}()
	read := func(prompt string, secret bool) (string, error) {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		var value string
		var err error
		if secret {
			value, err = terminal.ReadPassword(prompt)
		} else {
			terminal.SetPrompt(prompt)
			value, err = terminal.ReadLine()
		}
		if err != nil {
			return "", &v1.PlanError{Code: "setup_cancelled", Message: "setup cancelled or EOF; active configuration unchanged"}
		}
		return value, nil
	}
	for _, item := range status.Inputs {
		state := "missing"
		if item.Configured {
			state = "configured; empty keeps current"
		}
		if _, err := humanPrintf(c.ErrWriter, "%s %s (%s): %s\n", hLabel("Input"), item.Name, state, item.Description); err != nil {
			return update, err
		}
		if item.Generate != "" {
			answer, err := read("Accept generating a new random-hex-32 secret? Type yes to accept, no for custom, or cancel: ", false)
			if err != nil {
				return update, err
			}
			if answer == "cancel" {
				return update, &v1.PlanError{Code: "setup_cancelled", Message: "setup cancelled; active configuration unchanged"}
			}
			if answer == "yes" {
				value, err := plan.GenerateSetupSecret()
				if err != nil {
					return update, err
				}
				update.Inputs[item.Name] = value
				continue
			}
		}
		value, err := read("Value (Ctrl-D cancels): ", item.Secret)
		if err != nil {
			return update, err
		}
		if value != "" || !item.Configured {
			update.Inputs[item.Name] = value
		}
	}
	for _, item := range status.Tools {
		value, err := read("Tool "+item.Name+" ["+item.Executable+"] (empty keeps current): ", false)
		if err != nil {
			return update, err
		}
		if value != "" {
			update.Tools[item.Name] = value
		}
	}
	return update, nil
}
