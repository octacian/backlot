package cli

import (
	"bytes"
	"context"
	"fmt"
	"strings"

	urfave "github.com/urfave/cli/v3"
)

const humanHelpMetadataKey = "backlot.human-help"

func init() {
	// urfave's group --help path ignores CustomHelpTemplate. Install its supported
	// hook once, without per-invocation global mutation; other applications retain
	// the framework behavior. The parser and help command remain framework-owned.
	fallback := urfave.ShowSubcommandHelp
	urfave.ShowSubcommandHelp = func(c *urfave.Command) error {
		if enabled, _ := c.Root().Metadata[humanHelpMetadataKey].(bool); enabled {
			return showHumanHelp(c, false)
		}
		return fallback(c)
	}
	commandFallback := urfave.ShowCommandHelp
	urfave.ShowCommandHelp = func(ctx context.Context, c *urfave.Command, name string) error {
		if enabled, _ := c.Root().Metadata[humanHelpMetadataKey].(bool); enabled {
			for _, child := range c.Commands {
				if child.HasName(name) {
					return showHumanHelp(child, false)
				}
			}
		}
		return commandFallback(ctx, c, name)
	}
}

// configureHumanHelp annotates framework template labels at their source. It
// neither parses rendered help nor changes global framework printers/templates.
func configureHumanHelp(root *urfave.Command) {
	if root.Metadata == nil {
		root.Metadata = make(map[string]any)
	}
	root.Metadata[humanHelpMetadataKey] = true
	labels := humanHelpLabels()
	root.ExtraInfo = func() map[string]string {
		styles := make(map[string]string, len(labels))
		color := !root.Bool("json") && humanColor(humanOutputWriter(root, root.Writer))
		for _, label := range labels {
			styles[label] = fmt.Sprintf("%v", humanArgument{hLabel(label), color})
		}
		return styles
	}

	root.CustomRootCommandHelpTemplate = annotateHumanHelp(urfave.RootCommandHelpTemplate)
	var configure func(*urfave.Command)
	configure = func(c *urfave.Command) {
		source := urfave.CommandHelpTemplate
		if len(c.Commands) != 0 {
			source = urfave.SubcommandHelpTemplate
		}
		c.CustomHelpTemplate = annotateHumanHelp(source)
		for _, child := range c.Commands {
			configure(child)
		}
	}
	configure(root)
}

// showHumanHelp keeps action-triggered help on the same template path as --help.
// Framework text is trusted command metadata; application fields never enter it.
func showHumanHelp(c *urfave.Command, root bool) error {
	template := c.CustomHelpTemplate
	if root {
		template = c.CustomRootCommandHelpTemplate
	}
	if template == "" {
		source := urfave.CommandHelpTemplate
		if len(c.VisibleCommands()) != 0 {
			source = urfave.SubcommandHelpTemplate
		}
		template = annotateHumanHelp(source)
	}
	var output bytes.Buffer
	urfave.HelpPrinter(&output, template, c)
	_, err := writeHuman(c.Root().Writer, output.String())
	return err
}

func humanHelpLabels() []string {
	return []string{"NAME:", "USAGE:", "VERSION:", "DESCRIPTION:", "COMMANDS:", "GLOBAL OPTIONS:", "OPTIONS:", "CATEGORY:", "COPYRIGHT:"}
}
func annotateHumanHelp(source string) string {
	labels := humanHelpLabels()
	for _, label := range labels {
		source = strings.ReplaceAll(source, "\n"+label, "\n{{index (call .Root.ExtraInfo) "+fmt.Sprintf("%q", label)+"}}")
		if strings.HasPrefix(source, label) {
			source = "{{index (call .Root.ExtraInfo) " + fmt.Sprintf("%q", label) + "}}" + strings.TrimPrefix(source, label)
		}
	}
	return source
}
