package cli

import (
	"context"
	"errors"
	"io"
	"os"
	"os/signal"
	"syscall"

	v1 "github.com/octacian/backlot/api/v1"
	urfave "github.com/urfave/cli/v3"
)

func mcpCommand() *urfave.Command {
	return &urfave.Command{Name: "mcp", Usage: "Serve checkout-bound project tools over stdio", ArgsUsage: " ", Description: "Example: backlot mcp\nRequires an accessible daemon. Without a manifest, serves an empty session and retries discovery on tool requests until bound. Start persistent scenes explicitly to expose backends. Standard output is reserved for MCP.", Flags: daemonFlags(false), Action: func(ctx context.Context, c *urfave.Command) error {
		if c.Args().Len() != 0 || c.Bool("json") {
			return &v1.PlanError{Code: "invalid_arguments", Message: "mcp accepts no arguments or --json; stdout is MCP protocol"}
		}
		cwd, err := os.Getwd()
		if err != nil {
			return err
		}
		cli, err := runtimeClient(c)
		if err != nil {
			return err
		}
		defer cli.Close()
		ctx, cancel := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
		defer cancel()
		stream, err := cli.ConnectMCP(ctx, v1.MCPBinding{APIVersion: v1.Version, CWD: cwd})
		if err != nil {
			return err
		}
		defer func() { _ = stream.Close() }()
		// Stdio belongs to this command. Closing the input on disconnect releases
		// a blocked read so both copy owners join before the command returns.
		input := c.Reader
		if input == nil {
			input = os.Stdin
		}
		if input == os.Stdin {
			owned, err := mcpStdio(os.Stdin)
			if err != nil {
				return err
			}
			input = owned
		}
		stdout := c.Writer
		if stdout == os.Stdout {
			owned, err := mcpStdio(os.Stdout)
			if err != nil {
				return err
			}
			stdout = owned
		}
		closer, ok := input.(io.Closer)
		if !ok {
			return &v1.PlanError{Code: "invalid_arguments", Message: "MCP requires a closable standard input"}
		}
		done := make(chan error, 2)
		go func() { _, e := io.Copy(stream, input); done <- e }()
		go func() { _, e := io.Copy(stdout, stream); done <- e }()
		var first error
		received := false
		select {
		case first = <-done:
			received = true
		case <-ctx.Done():
			first = ctx.Err()
		}
		_ = stream.Close()
		_ = closer.Close()
		if closer, ok := stdout.(io.Closer); ok {
			_ = closer.Close()
		}
		if !received {
			<-done
		}
		<-done
		if errors.Is(first, context.Canceled) {
			return nil
		}
		return first
	}}
}
