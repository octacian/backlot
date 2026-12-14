package plan

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"reflect"
	"testing"

	v1 "github.com/octacian/backlot/api/v1"
)

func TestPersistentSceneArgumentPlanning(t *testing.T) {
	for _, runtime := range []v1.Runtime{v1.Native, v1.Container} {
		t.Run(string(runtime), func(t *testing.T) {
			root := t.TempDir()
			job := v1.Component{Kind: v1.Job, Runtime: runtime, Policy: v1.EachStart}
			if runtime == v1.Native {
				job.Command = &v1.Command{Tool: "sh", Args: v1.StringArguments("declared")}
			} else {
				image := "fixture:local"
				job.Image, job.Args = &v1.Value{Literal: &image}, v1.StringArguments("declared")
			}
			m := v1.Manifest{Version: v1.ManifestVersion, Project: "arguments", Tools: map[string]string{"sh": "sh"}, Components: map[string]v1.Component{"receiver": job, "other": job}, Scenes: map[string]v1.Scene{"dev": {Lifetime: v1.Persistent, Components: []string{"receiver", "other"}, ArgsComponent: "receiver"}}}
			if runtime == v1.Native {
				scene := m.Scenes["dev"]
				scene.Tasks = []string{"receiver"}
				m.Scenes["dev"] = scene
			}
			data, err := json.Marshal(m)
			if err != nil {
				t.Fatal(err)
			}
			write(t, filepath.Join(root, "backlot.json"), data)
			config := filepath.Join(root, "machine.json")
			write(t, config, []byte(`{"version":"backlot/v1","docker":{"endpoint":"unix:///not-contacted.sock"}}`))
			tail := []string{"a b", "", "--json", "${literal}", "$(literal)"}
			request := v1.PlanRequest{Scene: "dev", ProjectPath: root, ConfigPath: config, TerminalArgs: tail}
			result, err := Resolve(request)
			if err != nil {
				t.Fatal(err)
			}
			for _, c := range result.Components {
				args := c.Args
				if c.Command != nil {
					args = c.Command.Args
				}
				want := v1.StringArguments("declared")
				if c.Name == "receiver" {
					want = append(want, v1.StringArguments(tail...)...)
				}
				if !reflect.DeepEqual(args, want) {
					t.Fatalf("%s argv %v want %v", c.Name, args, want)
				}
			}
			if runtime == v1.Native {
				source, err := Locate(root)
				if err != nil {
					t.Fatal(err)
				}
				snapshot, err := Prepare(source, request)
				if err != nil || !reflect.DeepEqual(snapshot.Tasks["receiver"].Component.Command.Args, v1.StringArguments("declared")) {
					t.Fatal("scene tail leaked into explicit task defaults", err)
				}
				request.TerminalArgs = nil
				task, err := PrepareTask(source, request, "receiver")
				if err != nil || !reflect.DeepEqual(task.Tasks["receiver"].Component.Command.Args, v1.StringArguments("declared")) {
					t.Fatal("task selection changed default arguments", err)
				}
			}
			request.TerminalArgs = []string{"nul\x00argument"}
			_, err = Resolve(request)
			var detail *v1.PlanError
			if !errors.As(err, &detail) || detail.Code != "invalid_arguments" || detail.Field != "terminal_args" {
				t.Fatal("NUL not rejected before execution", err)
			}
		})
	}
}
