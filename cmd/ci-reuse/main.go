// Command ci-reuse conservatively selects prior executed PR validation evidence.
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
)

type run struct {
	ID         int64  `json:"id"`
	Attempt    int    `json:"run_attempt"`
	Head       string `json:"head_sha"`
	Event      string `json:"event"`
	Status     string `json:"status"`
	Conclusion string `json:"conclusion"`
	Path       string `json:"path"`
	PRs        []struct {
		Number int `json:"number"`
	} `json:"pull_requests"`
	References []struct{ Path, Ref, SHA string } `json:"referenced_workflows"`
}

type job struct {
	Name       string `json:"name"`
	Status     string `json:"status"`
	Conclusion string `json:"conclusion"`
	Attempt    int    `json:"run_attempt"`
}

var gates = map[string][]string{
	"check": {
		"Check (macos-15)", "Check (ubuntu-24.04)",
		"Static (macos-15)", "Static (ubuntu-24.04)",
		"Race (native, macos-15)", "Race (native, ubuntu-24.04)",
		"Race (lifecycle, macos-15)", "Race (lifecycle, ubuntu-24.04)",
		"Race (packages, macos-15)", "Race (packages, ubuntu-24.04)",
		"Race (remaining, macos-15)", "Race (remaining, ubuntu-24.04)",
		"Linux runtime (Ubuntu 24.04 amd64)", "Linux HTTPS (Ubuntu 24.04 amd64)",
		"Linux Gateway (Ubuntu 24.04 amd64)", "Linux Recovery (Ubuntu 24.04 amd64)",
		"Linux Docker (Ubuntu 24.04 amd64)", "Linux PostgreSQL (Ubuntu 24.04 amd64)",
		"Owned host trust (ubuntu-24.04)",
	},
	"scenes":         {"Chromium scene (1/2)", "Chromium scene (2/2)"},
	"recipes":        {"recipes", "Recipe (Playwright)", "Recipe (MariaDB)"},
	"project-inputs": {"project-inputs"},
}
var shaPattern = regexp.MustCompile(`^[0-9a-f]{40}$`)

func command(name string, args ...string) ([]byte, error) {
	c := exec.Command(name, args...)
	var stderr bytes.Buffer
	c.Stderr = &stderr
	out, err := c.Output()
	if err != nil {
		return nil, fmt.Errorf("%s: %w: %s", name, err, stderr.String())
	}
	return out, nil
}

// relevant excludes prose only; generator inputs and all CI files remain inputs.
// This deliberately covers more than path selection to avoid another dependency graph.
func relevant(path string) bool {
	if !strings.HasSuffix(path, ".md") || strings.HasPrefix(path, ".github/") || strings.HasPrefix(path, "skills/") {
		return true
	}
	switch path {
	case "THIRD_PARTY_NOTICES.md", "docs/adoption.md", "docs/cli.md", "docs/mcp.md", "docs/platforms.md", "docs/evidence.md", "docs/agent-skills.md", "docs/operations.md", "docs/manifest.md", "docs/daemon.md", "docs/containers.md", "docs/https.md":
		return true
	}
	return false
}

func unchanged(execute func(string, ...string) ([]byte, error), old, current string) (bool, error) {
	out, err := execute("git", "diff", "--no-renames", "--name-only", "-z", old, current, "--")
	if err != nil {
		return false, err
	}
	for _, path := range strings.Split(string(out), "\x00") {
		if path != "" && relevant(path) {
			return false, nil
		}
	}
	return true, nil
}

func successful(jobs []job, expected []string, attempt int) bool {
	// Additional jobs must also execute successfully; newly added gates cannot hide
	// behind an unchanged list of expected names.
	for _, j := range jobs {
		if j.Attempt != attempt || j.Status != "completed" || j.Conclusion != "success" {
			return false
		}
	}
	for _, name := range expected {
		found := 0
		for _, j := range jobs {
			if j.Name != name {
				continue
			}
			if j.Attempt != attempt || j.Status != "completed" || j.Conclusion != "success" {
				return false
			}
			found++
		}
		if found != 1 {
			return false
		}
	}
	return true
}

func mergeSHA(r run, repo string, pr int) (string, error) {
	ref := fmt.Sprintf("refs/pull/%d/merge", pr)
	var sha string
	for _, entry := range r.References {
		if entry.Ref == ref && entry.Path == repo+"/.github/workflows/changes.yml@"+entry.SHA && shaPattern.MatchString(entry.SHA) {
			if sha != "" {
				return "", fmt.Errorf("ambiguous reusable workflow reference")
			}
			sha = entry.SHA
		}
	}
	if sha == "" {
		return "", fmt.Errorf("missing tested merge reference")
	}
	return sha, nil
}

func selectRun(execute func(string, ...string) ([]byte, error), repo, key string, pr int, currentID int64) (string, error) {
	api := func(path string, target any) error {
		out, err := execute("gh", "api", path)
		if err != nil {
			return err
		}
		return json.Unmarshal(out, target)
	}
	expected, ok := gates[key]
	if !ok {
		return "", fmt.Errorf("unknown gate %q", key)
	}
	current, err := execute("git", "rev-parse", "HEAD")
	if err != nil {
		return "", err
	}
	parents, err := execute("git", "show", "-s", "--format=%P", "HEAD")
	if err != nil {
		return "", err
	}
	parent := strings.Fields(string(parents))
	if len(parent) != 2 {
		return "", fmt.Errorf("checkout is not a PR merge")
	}
	var list struct {
		Runs []run `json:"workflow_runs"`
	}
	// Bounded lookup: absent evidence costs runtime, never validation coverage.
	path := fmt.Sprintf("repos/%s/actions/workflows/%s.yml/runs?event=pull_request&per_page=30", repo, key)
	if err := api(path, &list); err != nil {
		return "", err
	}
	for _, candidate := range list.Runs {
		if candidate.ID == currentID {
			continue
		}
		samePR := false
		for _, p := range candidate.PRs {
			if p.Number == pr {
				samePR = true
			}
		}
		if !samePR {
			continue
		}
		// Resolve the latest attempt and its immutable tested source, not mutable PR metadata.
		var r run
		if err := api(fmt.Sprintf("repos/%s/actions/runs/%d", repo, candidate.ID), &r); err != nil {
			return "", err
		}
		if r.ID != candidate.ID || r.Event != "pull_request" || r.Path != ".github/workflows/"+key+".yml" || !shaPattern.MatchString(r.Head) {
			return "", fmt.Errorf("inconsistent run identity")
		}
		merge, err := mergeSHA(r, repo, pr)
		if err != nil {
			return "", err
		}
		if _, err := execute("git", "fetch", "--no-tags", "--depth=2", "origin", merge); err != nil {
			return "", err
		}
		previousParents, err := execute("git", "show", "-s", "--format=%P", merge)
		if err != nil {
			return "", err
		}
		previous := strings.Fields(string(previousParents))
		if len(previous) != 2 || previous[1] != r.Head {
			return "", fmt.Errorf("tested head mismatch")
		}
		if previous[0] != parent[0] {
			continue
		}
		equal, err := unchanged(execute, merge, strings.TrimSpace(string(current)))
		if err != nil {
			return "", err
		}
		if !equal {
			continue
		}
		// The newest relevant run is authoritative, including adverse/incomplete evidence.
		if r.Status != "completed" || r.Conclusion != "success" || r.Attempt < 1 {
			return "", nil
		}
		var jobs struct {
			Total int   `json:"total_count"`
			Jobs  []job `json:"jobs"`
		}
		if err := api(fmt.Sprintf("repos/%s/actions/runs/%d/attempts/%d/jobs?per_page=100", repo, r.ID, r.Attempt), &jobs); err != nil {
			return "", err
		}
		if jobs.Total != len(jobs.Jobs) || !successful(jobs.Jobs, expected, r.Attempt) {
			return "", nil
		}
		return fmt.Sprintf("https://github.com/%s/actions/runs/%d/attempts/%d", repo, r.ID, r.Attempt), nil
	}
	return "", nil
}

func appendFile(path, text string) error {
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, writeErr := f.WriteString(text)
	return errors.Join(writeErr, f.Close())
}

func main() {
	eligible := os.Getenv("GITHUB_EVENT_NAME") == "pull_request" && os.Getenv("CI_REUSE_KEY") != ""
	force := eligible && (os.Getenv("CI_FORCE") == "true" || (os.Getenv("GITHUB_RUN_ATTEMPT") != "" && os.Getenv("GITHUB_RUN_ATTEMPT") != "1"))
	url := ""
	reason := "ordinary path-selected validation"
	if !force && eligible {
		pr, err := strconv.Atoi(os.Getenv("CI_PR"))
		id, idErr := strconv.ParseInt(os.Getenv("GITHUB_RUN_ID"), 10, 64)
		if err == nil && idErr == nil && pr > 0 && id > 0 {
			url, err = selectRun(command, os.Getenv("GITHUB_REPOSITORY"), os.Getenv("CI_REUSE_KEY"), pr, id)
		}
		if err != nil {
			reason = "evidence unavailable; run validation"
			fmt.Fprintln(os.Stderr, err)
		}
	}
	output := fmt.Sprintf("reuse=%t\nforce=%t\n", url != "", force)
	if path := os.Getenv("GITHUB_OUTPUT"); path != "" {
		if err := appendFile(path, output); err != nil {
			panic(err)
		}
	}
	fmt.Print(output)
	if force {
		reason = "forced validation requested"
	}
	if url != "" {
		reason = "Reusing executed validation: " + url
	}
	fmt.Println(reason)
	if path := os.Getenv("GITHUB_STEP_SUMMARY"); path != "" {
		if err := appendFile(path, reason+"\n"); err != nil {
			panic(err)
		}
	}
}
