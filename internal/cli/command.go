// Package cli adapts Backlot operations to human and machine-readable commands.
package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"

	"github.com/octacian/backlot"
	apiv1 "github.com/octacian/backlot/api/v1"
	"github.com/octacian/backlot/internal/update"
	urfave "github.com/urfave/cli/v3"
)

// NewCommand builds the CLI with explicit output writers and build metadata.
// Runtime commands are added as their implementations become available.
func NewCommand(version apiv1.VersionResponse, stdout, stderr io.Writer) *urfave.Command {
	version.StateVersion = apiv1.StateVersion
	command := &urfave.Command{
		Name: "backlot", Usage: "Manage isolated local development and testing scenes",
		Writer: stdout, ErrWriter: stderr, HideVersion: true,
		EnableShellCompletion: true,
		Before: func(ctx context.Context, _ *urfave.Command) (context.Context, error) {
			return context.WithValue(ctx, callerVersionKey{}, version), nil
		},
		Flags: []urfave.Flag{&urfave.BoolFlag{Name: "verbose", Aliases: []string{"v"}, Usage: "Include additional safe human detail; machine and raw output are unchanged", OnlyOnce: true}, &urfave.StringFlag{Name: "color", Value: "auto", Usage: "Human color: auto, always or never (auto respects NO_COLOR)", Validator: func(s string) error {
			if s != "auto" && s != "always" && s != "never" {
				return fmt.Errorf("expected auto, always or never")
			}
			return nil
		}}, &urfave.BoolFlag{Name: "json", Usage: "Emit shared typed JSON (help and licenses remain text)", OnlyOnce: true}},
		ExitErrHandler: func(context.Context, *urfave.Command, error) {},
		Action: func(ctx context.Context, command *urfave.Command) error {
			if command.Args().Len() != 0 {
				return output(command, nil, &apiv1.PlanError{Code: "invalid_arguments", Message: "unknown command; run backlot --help"})
			}
			return showHumanHelp(command, true)
		},
		Commands: append(append(preparationCommands(), runtimeCommands()...), installCommand(), upgradeCommand(version), mcpCommand(), taskCommand(), historyCommand(), configCommand(), schemaCommand(), contractsCommand(version), projectCommand(), daemonCommand(), infraCommand(), sceneCommand(), exportCommand(), gatewayCommand(), sharedCommand(), planCommand(), listCommand(), checkoutCommand(), orphanCommand(), activityCommand(), &urfave.Command{
			Name: "licenses", ArgsUsage: " ", Description: "Example: backlot licenses", Usage: "Show the project license and dependency notices",
			Action: func(_ context.Context, command *urfave.Command) error {
				if command.Args().Len() != 0 {
					return output(command, nil, &apiv1.PlanError{Code: "invalid_arguments", Message: "licenses takes no arguments"})
				}
				return backlot.WriteLicenses(command.Writer)
			},
		}, &urfave.Command{
			Name: "version", ArgsUsage: " ", Description: "Example: backlot version --json", Usage: "Show executable and API versions",
			Action: func(ctx context.Context, command *urfave.Command) error {
				if command.Args().Len() != 0 {
					return output(command, nil, &apiv1.PlanError{Code: "invalid_arguments", Message: "version takes no arguments"})
				}
				observed := version
				// Internal version children request build identity only, preventing
				// nested tool probes from outliving the outer inspection budget.
				if os.Getenv(update.IdentityOnlyEnvironment) == "1" {
					observed.Release = nil
					observed.Installation = nil
				} else {
					observed = diagnosticVersion(ctx, version)
				}
				if command.Bool("json") {
					return json.NewEncoder(command.Writer).Encode(observed)
				}
				if command.Bool("verbose") {
					return discoveryOutput(command, observed, nil)
				}
				_, err := humanPrintf(command.Writer, "%s %s (API %s)\n", hLabel("backlot"), version.Version, version.APIVersion)
				if err != nil {
					return err
				}
				return versionDetails(command.Writer, observed, command.Bool("verbose"))
			},
		}),
	}
	configureHumanHelp(command)
	configureCommand(command)
	configureFiniteSignals(command, "")
	configureReleaseNotices(command, version.Version, "")
	return command
}

// configureCommand applies the same framework error policy to leaves and groups.
func configureCommand(c *urfave.Command) {
	if c.Name == "plan" || c.Name == "run" || c.Name == "describe" {
		c.ShellComplete = sceneCompletion
	}
	c.OnUsageError = func(_ context.Context, command *urfave.Command, err error, _ bool) error {
		return output(command, nil, &apiv1.PlanError{Code: "invalid_arguments", Message: usageMessage(err) + "; run " + command.FullName() + " --help"})
	}
	for _, flag := range c.Flags {
		switch f := flag.(type) {
		case *urfave.BoolFlag:
			f.OnlyOnce = true
		case *urfave.StringFlag:
			f.OnlyOnce = true
		case *urfave.DurationFlag:
			f.OnlyOnce = true
		case *urfave.IntFlag:
			f.OnlyOnce = true
		case *urfave.Int64Flag:
			f.OnlyOnce = true
		}
	}
	if len(c.Commands) != 0 && c.Action == nil {
		c.Action = func(_ context.Context, command *urfave.Command) error {
			if command.Args().Len() != 0 {
				return output(command, nil, &apiv1.PlanError{Code: "invalid_arguments", Message: "unknown subcommand; run " + command.FullName() + " --help"})
			}
			return showHumanHelp(command, false)
		}
	}
	// Raw/protocol commands and the private terminal editor own their bytes.
	if c.Action != nil && c.Name != "licenses" && c.Name != "schema" && c.Name != "mcp" && c.Name != "setup" && c.Name != "install-replace" {
		action := c.Action
		c.Action = func(ctx context.Context, command *urfave.Command) error {
			if command.Bool("json") {
				return action(ctx, command)
			}
			human := *command
			human.Writer = humanOutputWriter(command, command.Writer)
			human.ErrWriter = humanOutputWriter(command, command.ErrWriter)
			if err := action(ctx, &human); err != nil {
				return humanError{err}
			}
			return nil
		}
	}
	for _, child := range c.Commands {
		configureCommand(child)
	}
}

// Framework errors may include rejected values; retain option names, never values.
func usageMessage(err error) string {
	message := err.Error()
	if match := regexp.MustCompile(`^flag provided but not defined: -([A-Za-z0-9][A-Za-z0-9-]{0,63})$`).FindStringSubmatch(message); match != nil {
		return "unknown option --" + match[1]
	}
	if match := regexp.MustCompile(`^invalid value .* for flag -([A-Za-z0-9][A-Za-z0-9-]{0,63}):`).FindStringSubmatch(message); match != nil {
		reason := "invalid value for --"
		if strings.Contains(message, "can't duplicate this flag") {
			reason = "duplicate option --"
		}
		return reason + match[1]
	}
	if match := regexp.MustCompile(`^flag needs an argument: -?([A-Za-z0-9][A-Za-z0-9-]{0,63})$`).FindStringSubmatch(message); match != nil {
		return "option --" + match[1] + " requires a value"
	}
	if match := regexp.MustCompile(`^Required flag "([A-Za-z0-9][A-Za-z0-9-]{0,63})" not set$`).FindStringSubmatch(message); match != nil {
		return "required option --" + match[1] + " is missing"
	}
	return "invalid command flags or arguments"
}
