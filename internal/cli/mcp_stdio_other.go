//go:build !darwin && !linux

package cli

import (
	v1 "github.com/octacian/backlot/api/v1"
	"os"
)

func mcpStdio(*os.File) (*os.File, error) {
	return nil, &v1.PlanError{Code: "unsupported_platform", Message: "MCP stdio routing requires a supported macOS or Linux host"}
}
