package cli

import (
	"context"

	v1 "github.com/octacian/backlot/api/v1"
	urfave "github.com/urfave/cli/v3"
)

func fixtureCommands() []*urfave.Command {
	var commands []*urfave.Command
	for _, name := range []string{"fixtures", "secret"} {
		args, usage, example := "<instance-id>", "Discover fixtures with sensitive values redacted", "backlot fixtures --component db INSTANCE_ID"
		if name == "secret" {
			args, usage, example = "<instance-id> <fixture-name>", "Explicitly reveal one sensitive fixture; requires --component", "backlot secret --component db INSTANCE_ID password"
		}
		commands = append(commands, &urfave.Command{Name: name, ArgsUsage: args, Usage: usage, Description: "Example: " + example, Flags: append(daemonFlags(false), &urfave.StringFlag{Name: "component", Usage: "Component name (optional filter for fixtures; required for secret)"}), Action: func(ctx context.Context, c *urfave.Command) error {
			secret := c.Name == "secret"
			if c.Args().Len() != 1 && !secret || secret && (c.Args().Len() != 2 || c.String("component") == "") {
				return output(c, nil, &v1.PlanError{Code: "invalid_arguments", Message: "fixtures requires an instance ID; secret requires --component NAME and instance ID plus fixture name"})
			}
			cli, err := runtimeClient(c)
			if err != nil {
				return output(c, nil, err)
			}
			defer cli.Close()
			request := v1.FixturesRequest{APIVersion: v1.Version, InstanceID: c.Args().First(), Component: c.String("component")}
			var response v1.FixturesResponse
			if secret {
				request.SecretName = c.Args().Get(1)
				response, err = cli.FixtureSecret(ctx, request)
			} else {
				response, err = cli.Fixtures(ctx, request)
			}
			if err != nil || c.Bool("json") {
				return output(c, response, err)
			}
			rows := [][]humanSpan{}
			for _, fixture := range response.Fixtures {
				value := fixture.Value
				if fixture.Sensitive && !secret {
					value = "[redacted]"
				}
				row := []humanSpan{hLabel(fixture.Component + "/" + fixture.Name), plain(value)}
				if secret || c.Bool("verbose") {
					row = append(row, plain(fixture.Description))
				}
				rows = append(rows, row)
			}
			headers := []string{"Fixture", "Value"}
			if secret || c.Bool("verbose") {
				headers = append(headers, "Description")
			}
			return summaryTable(c.Writer, headers, rows)
		}})
	}
	return commands
}
