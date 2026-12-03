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

func TestMCPStdioAdmission(t *testing.T) {
	for _, test := range []struct {
		name   string
		change func(*v1.Manifest)
		valid  bool
	}{
		{"native-persistent", func(*v1.Manifest) {}, true},
		{"container", func(m *v1.Manifest) {
			c := m.Components["tools"]
			c.Runtime = v1.Container
			c.Command = nil
			image := "fixture"
			c.Image = &v1.Value{Literal: &image}
			m.Components["tools"] = c
		}, false},
		{"disposable", func(m *v1.Manifest) {
			scene := m.Scenes["dev"]
			scene.Lifetime = v1.Disposable
			scene.Components = append(scene.Components, "job")
			scene.TerminalJob = "job"
			m.Scenes["dev"] = scene
		}, false},
		{"readiness", func(m *v1.Manifest) {
			c := m.Components["tools"]
			c.Readiness = &v1.Probe{Kind: "command", Command: &v1.Command{Tool: "fixture"}}
			m.Components["tools"] = c
		}, false},
		{"dependency-target", func(m *v1.Manifest) {
			c := m.Components["job"]
			c.DependsOn = []v1.Dependency{{Component: "tools", Condition: v1.Ready}}
			m.Components["job"] = c
		}, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			m := v1.Manifest{Version: v1.ManifestVersion, Project: "fixture", Tools: map[string]string{"fixture": "fixture"}, Components: map[string]v1.Component{
				"tools": {Kind: v1.MCPStdio, Runtime: v1.Native, Command: &v1.Command{Tool: "fixture"}},
				"job":   {Kind: v1.Job, Runtime: v1.Native, Policy: v1.EachStart, Command: &v1.Command{Tool: "fixture"}},
			}, Scenes: map[string]v1.Scene{"dev": {Lifetime: v1.Persistent, Components: []string{"tools"}}}}
			test.change(&m)
			if err := Validate(m); (err == nil) != test.valid {
				t.Fatalf("valid=%v error=%v", test.valid, err)
			}
		})
	}
}
