package manifest

import (
	"errors"
	"testing"

	v1 "github.com/octacian/backlot/api/v1"
)

func TestPersistentArgumentReceiver(t *testing.T) {
	for _, variant := range []string{"job", "service", "container", "unknown", "unselected", "task-only", "fresh", "stdio", "disposable"} {
		t.Run(variant, func(t *testing.T) {
			job := v1.Component{Kind: v1.Job, Runtime: v1.Native, Policy: v1.EachStart, Command: &v1.Command{Tool: "sh"}}
			m := v1.Manifest{Version: v1.ManifestVersion, Project: "arguments", Tools: map[string]string{"sh": "sh"}, Components: map[string]v1.Component{"receiver": job, "other": job}, Scenes: map[string]v1.Scene{}}
			scene := v1.Scene{Lifetime: v1.Persistent, Components: []string{"receiver"}, ArgsComponent: "receiver"}
			switch variant {
			case "service":
				job.Kind, job.Policy = v1.Service, ""
				job.Readiness = &v1.Probe{Kind: "command", Command: &v1.Command{Tool: "sh"}, Timeout: "1s"}
			case "container":
				image := "fixture:local"
				job.Runtime, job.Command, job.Image = v1.Container, nil, &v1.Value{Literal: &image}
			case "unknown":
				scene.ArgsComponent = "missing"
			case "unselected", "task-only":
				scene.Components = []string{"other"}
				if variant == "task-only" {
					scene.Tasks = []string{"receiver"}
				}
			case "fresh":
				job.Policy, job.Initializes, job.Resources = v1.FreshOnly, []string{"data"}, []string{"data"}
				m.Resources = map[string]v1.Resource{"data": {Kind: "directory"}}
				scene.Resources = []string{"data"}
			case "stdio":
				job.Kind, job.Policy = v1.MCPStdio, ""
			case "disposable":
				scene.Lifetime, scene.TerminalJob = v1.Disposable, "receiver"
			}
			m.Components["receiver"], m.Scenes["dev"] = job, scene
			err := Validate(m)
			valid := variant == "job" || variant == "service" || variant == "container"
			if valid && err != nil {
				t.Fatal(err)
			}
			var detail *v1.PlanError
			if !valid && (!errors.As(err, &detail) || detail.Field != "scenes.dev.args_component") {
				t.Fatalf("receiver must be rejected at its declaration: %v", err)
			}
		})
	}
}
