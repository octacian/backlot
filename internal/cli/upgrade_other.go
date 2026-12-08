//go:build !darwin && !linux

package cli

import (
	"context"
	"fmt"
	v1 "github.com/octacian/backlot/api/v1"
	urfave "github.com/urfave/cli/v3"
)

func upgradeCommand(v1.VersionResponse) *urfave.Command {
	return &urfave.Command{Name: "upgrade", Usage: "Self-upgrade requires macOS or Linux", Action: func(context.Context, *urfave.Command) error {
		return fmt.Errorf("self-upgrade requires macOS ARM64 or Linux amd64")
	}}
}
