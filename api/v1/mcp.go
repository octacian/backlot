package v1

import (
	"path/filepath"
	"strings"
)

// MCPBinding binds one private protocol stream to its launch directory.
// The first line of /v1/mcp/connect is this typed JSON object; subsequent lines
// are SDK-owned MCP messages. Successful responses contain only MCP messages.
type MCPBinding struct {
	// APIVersion negotiates the local daemon contract.
	APIVersion string `json:"api_version"`
	// CWD is the absolute launch directory. The daemon fixes its canonical anchor
	// at admission and retries missing-project discovery until permanently bound.
	CWD string `json:"cwd"`
}

// Validate rejects relative or malformed caller locations.
func (b MCPBinding) Validate() error {
	if b.APIVersion != Version || !filepath.IsAbs(b.CWD) || strings.ContainsRune(b.CWD, 0) || len(b.CWD) > 4096 {
		return &PlanError{Code: "invalid_request", Message: "MCP requires a compatible API and absolute launch directory"}
	}
	return nil
}
