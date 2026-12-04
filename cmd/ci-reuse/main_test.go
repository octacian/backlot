package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRelevantInputs(t *testing.T) {
	for _, path := range []string{"internal/runtime.go", "examples/test.yaml", ".github/workflows/check.yml", ".github/README.md", "skills/backlot/SKILL.md", "docs/https.md", "docs/cli.md", "docs/mcp.md", "THIRD_PARTY_NOTICES.md"} {
		if !relevant(path) {
			t.Errorf("executable input %q excluded", path)
		}
	}
	for _, path := range []string{"README.md", "docs/testing.md", "docs/adr/decision.md", "examples/ci-scenes/README.md"} {
		if relevant(path) {
			t.Errorf("prose %q included", path)
		}
	}
}

func TestExecutedJobEvidence(t *testing.T) {
	success := job{Name: "gate", Status: "completed", Conclusion: "success", Attempt: 2}
	for _, tc := range []struct {
		name string
		jobs []job
		want bool
	}{
		{"executed", []job{success}, true},
		{"missing", nil, false},
		{"duplicate", []job{success, success}, false},
		{"old attempt", []job{{Name: "gate", Status: "completed", Conclusion: "success", Attempt: 1}}, false},
		{"skipped", []job{{Name: "gate", Status: "completed", Conclusion: "skipped", Attempt: 2}}, false},
		{"in progress", []job{{Name: "gate", Status: "in_progress", Attempt: 2}}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := successful(tc.jobs, []string{"gate"}, 2); got != tc.want {
				t.Fatalf("got %t", got)
			}
		})
	}
}

func TestTestedMergeReference(t *testing.T) {
	sha := strings.Repeat("a", 40)
	good := fmt.Sprintf(`{"referenced_workflows":[{"path":"owner/repo/.github/workflows/changes.yml@%s","ref":"refs/pull/7/merge","sha":"%s"}]}`, sha, sha)
	for _, tc := range []struct {
		name, data string
		want       bool
	}{
		{"exact", good, true},
		{"different repository", strings.ReplaceAll(good, "owner/repo", "other/repo"), false},
		{"different PR", strings.ReplaceAll(good, "pull/7", "pull/8"), false},
		{"different workflow", strings.ReplaceAll(good, "changes.yml", "other.yml"), false},
		{"missing", `{}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var r run
			if err := json.Unmarshal([]byte(tc.data), &r); err != nil {
				t.Fatal(err)
			}
			_, err := mergeSHA(r, "owner/repo", 7)
			if (err == nil) != tc.want {
				t.Fatal(err)
			}
		})
	}
}

// These predicates can silently omit required gates, so exercise evidence boundaries
// independently of hosted workflow configuration and API availability.
func TestSelectRun(t *testing.T) {
	base, head, merge := strings.Repeat("a", 40), strings.Repeat("b", 40), strings.Repeat("c", 40)
	for _, tc := range []struct {
		name, status, conclusion, diff, parents string
		attempt                                 int
		skip, apiFailure, oldAttempt, truncated bool
		want                                    bool
	}{
		{name: "executed success", status: "completed", conclusion: "success", attempt: 2, want: true},
		{name: "prose changed", status: "completed", conclusion: "success", attempt: 2, diff: "docs/testing.md\x00", want: true},
		{name: "code changed", status: "completed", conclusion: "success", attempt: 2, diff: "internal/a.go\x00"},
		{name: "generated input", status: "completed", conclusion: "success", attempt: 2, diff: "docs/cli.md\x00"},
		{name: "workflow changed", status: "completed", conclusion: "success", attempt: 2, diff: ".github/workflows/check.yml\x00"},
		{name: "new failure blocks older success", status: "completed", conclusion: "failure", attempt: 2},
		{name: "cancelled", status: "completed", conclusion: "cancelled", attempt: 2},
		{name: "incomplete", status: "in_progress", attempt: 2},
		{name: "skipped jobs", status: "completed", conclusion: "success", attempt: 2, skip: true},
		{name: "old attempt jobs", status: "completed", conclusion: "success", attempt: 2, oldAttempt: true},
		{name: "partial job page", status: "completed", conclusion: "success", attempt: 2, truncated: true},
		{name: "different base", status: "completed", conclusion: "success", attempt: 2, parents: strings.Repeat("d", 40) + " " + head},
		{name: "wrong head", status: "completed", conclusion: "success", attempt: 2, parents: base + " " + base},
		{name: "API unavailable", apiFailure: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			execute := func(name string, args ...string) ([]byte, error) {
				text := strings.Join(args, " ")
				if name == "git" {
					switch args[0] {
					case "rev-parse":
						return []byte(merge), nil
					case "show":
						if args[len(args)-1] == "HEAD" || tc.parents == "" {
							return []byte(base + " " + head), nil
						}
						return []byte(tc.parents), nil
					case "fetch":
						return nil, nil
					case "diff":
						return []byte(tc.diff), nil
					}
				}
				if name == "gh" {
					if tc.apiFailure {
						return nil, fmt.Errorf("API unavailable")
					}
					if strings.Contains(text, "/workflows/") {
						return []byte(`{"workflow_runs":[{"id":10,"pull_requests":[{"number":7}]},{"id":9,"pull_requests":[{"number":7}]}]}`), nil
					}
					if strings.Contains(text, "/jobs?") {
						if !strings.Contains(text, "/attempts/2/") {
							t.Fatal("jobs not bound to latest attempt")
						}
						jobs := []job{}
						for _, n := range gates["check"] {
							j := job{Name: n, Status: "completed", Conclusion: "success", Attempt: 2}
							if tc.skip {
								j.Conclusion = "skipped"
							}
							if tc.oldAttempt {
								j.Attempt = 1
							}
							jobs = append(jobs, j)
						}
						total := len(jobs)
						if tc.truncated {
							total++
						}
						return json.Marshal(map[string]any{"jobs": jobs, "total_count": total})
					}
					calls++
					if calls > 1 {
						t.Fatal("older run considered after newest relevant adverse evidence")
					}
					return []byte(fmt.Sprintf(`{"id":10,"head_sha":%q,"event":"pull_request","path":".github/workflows/check.yml","status":%q,"conclusion":%q,"run_attempt":%d,"referenced_workflows":[{"path":"owner/repo/.github/workflows/changes.yml@%s","ref":"refs/pull/7/merge","sha":"%s"}]}`, head, tc.status, tc.conclusion, tc.attempt, merge, merge)), nil
				}
				return nil, fmt.Errorf("unexpected command %s %s", name, text)
			}
			// Different input/base candidates may be skipped, so give them no older match.
			if tc.diff != "" && !tc.want || tc.parents != "" {
				original := execute
				execute = func(name string, args ...string) ([]byte, error) {
					if name == "gh" && strings.Contains(strings.Join(args, " "), "/workflows/") {
						return []byte(`{"workflow_runs":[{"id":10,"pull_requests":[{"number":7}]}]}`), nil
					}
					return original(name, args...)
				}
			}
			url, _ := selectRun(execute, "owner/repo", "check", 7, 11)
			if (url != "") != tc.want {
				t.Fatalf("reuse=%q, want %t", url, tc.want)
			}
		})
	}
}

func TestGitInputChanges(t *testing.T) {
	root := t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		out, err := command("git", append([]string{"-C", root}, args...)...)
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(string(out))
	}
	write := func(path, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, path), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	git("init", "-q")
	git("config", "user.name", "Fixture")
	git("config", "user.email", "fixture@example.invalid")
	write("runtime.go", "package fixture\n")
	git("add", ".")
	git("commit", "-qm", "initial")
	base := git("rev-parse", "HEAD")
	execute := func(name string, args ...string) ([]byte, error) {
		return command(name, append([]string{"-C", root}, args...)...)
	}
	for _, kind := range []string{"addition", "deletion", "mode", "rename", "prose"} {
		t.Run(kind, func(t *testing.T) {
			git("reset", "--hard", base)
			git("clean", "-fdq")
			switch kind {
			case "addition":
				write("extra.go", "package fixture\n")
			case "deletion":
				git("rm", "runtime.go")
			case "mode":
				if err := os.Chmod(filepath.Join(root, "runtime.go"), 0700); err != nil {
					t.Fatal(err)
				}
			case "rename":
				git("mv", "runtime.go", "renamed.go")
			case "prose":
				write("README.md", "updated prose\n")
			}
			git("add", ".")
			git("commit", "-qm", kind)
			equal, err := unchanged(execute, base, "HEAD")
			if err != nil {
				t.Fatal(err)
			}
			if equal != (kind == "prose") {
				t.Fatalf("unchanged=%t", equal)
			}
		})
	}
}

func TestRunPolicy(t *testing.T) {
	for _, tc := range []struct{ name, event, key, force, attempt, want string }{
		{"main never reuses", "push", "check", "false", "2", "reuse=false\nforce=false\n"},
		{"release opts out", "pull_request", "", "false", "2", "reuse=false\nforce=false\n"},
		{"rerun forces validation", "pull_request", "check", "false", "2", "reuse=false\nforce=true\n"},
		{"force overrides reuse", "pull_request", "check", "true", "1", "reuse=false\nforce=true\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			output := filepath.Join(t.TempDir(), "output")
			if err := os.WriteFile(output, nil, 0600); err != nil {
				t.Fatal(err)
			}
			t.Setenv("GITHUB_OUTPUT", output)
			t.Setenv("GITHUB_STEP_SUMMARY", "")
			t.Setenv("GITHUB_RUN_ATTEMPT", tc.attempt)
			t.Setenv("GITHUB_EVENT_NAME", tc.event)
			t.Setenv("CI_REUSE_KEY", tc.key)
			t.Setenv("CI_FORCE", tc.force)
			// An unusable gh command proves these policies require no evidence lookup.
			t.Setenv("PATH", t.TempDir())
			t.Setenv("CI_PR", "7")
			t.Setenv("GITHUB_RUN_ID", "11")
			main()
			got, err := os.ReadFile(output)
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != tc.want {
				t.Fatalf("output=%q", got)
			}
		})
	}
}
