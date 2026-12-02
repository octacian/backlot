package manifest

import (
	v1 "github.com/octacian/backlot/api/v1"
	"testing"
)

func TestMCPEndpointValidation(t *testing.T) {
	// Endpoint declarations reuse the service's allocated ports and literal paths;
	// they cannot introduce caller-controlled URLs or scene-local destinations.
	for _, test := range []struct {
		name     string
		endpoint v1.MCPEndpoint
		kind     v1.ComponentKind
		valid    bool
	}{
		{"owned-port", v1.MCPEndpoint{Port: "http", Path: "/mcp"}, v1.Service, true},
		{"unknown-port", v1.MCPEndpoint{Port: "foreign", Path: "/mcp"}, v1.Service, false},
		{"query", v1.MCPEndpoint{Port: "http", Path: "/mcp?url=foreign"}, v1.Service, false},
		{"traversal", v1.MCPEndpoint{Port: "http", Path: "/a/../mcp"}, v1.Service, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			m := adoption(t)
			c := m.Components["server"]
			c.Kind = test.kind
			c.MCP = map[string]v1.MCPEndpoint{"tools": test.endpoint}
			m.Components["server"] = c
			err := Validate(m)
			if (err == nil) != test.valid {
				t.Fatalf("valid=%v error=%v", test.valid, err)
			}
		})
	}
}
