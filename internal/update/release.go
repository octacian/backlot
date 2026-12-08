// Package update owns advisory release observations and foreground installation
// provenance. It never opens daemon state or performs workload maintenance.
package update

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"
)

// Stable reports whether version is a canonical stable semantic version tag.
func Stable(version string) bool { return stableVersion.MatchString(version) }

var stableVersion = regexp.MustCompile(`^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$`)

// Newer compares canonical stable tags without integer overflow.
func Newer(target, current string) bool {
	if !Stable(target) || !Stable(current) {
		return false
	}
	a, b := strings.Split(target[1:], "."), strings.Split(current[1:], ".")
	for i := range a {
		if a[i] != b[i] {
			return len(a[i]) > len(b[i]) || len(a[i]) == len(b[i]) && a[i] > b[i]
		}
	}
	return false
}

// Checker selects the public release service. The zero value uses GitHub HTTPS.
// HTTP and URL are explicit test boundaries, never environment configuration.
type Checker struct {
	// HTTP is the request client; nil selects a bounded standard client.
	HTTP *http.Client
	// URL overrides the fixed GitHub API endpoint for owned test fixtures.
	URL string
	// Timeout shortens the overall diagnostic budget in failure tests.
	Timeout time.Duration
}

type publishedRelease struct {
	Tag        string `json:"tag_name"`
	Draft      bool   `json:"draft"`
	Prerelease bool   `json:"prerelease"`
	Published  string `json:"published_at"`
}

// Latest fetches a fresh published stable target, independently of any cache.
func (c Checker) Latest(ctx context.Context) (string, error) {
	budget := c.Timeout
	if budget == 0 {
		budget = 2 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	url := c.URL
	if url == "" {
		url = "https://api.github.com/repos/octacian/backlot/releases/latest"
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", err
	}
	request.Header.Set("Accept", "application/vnd.github+json")
	request.Header.Set("User-Agent", "backlot-release-check")
	client := c.HTTP
	if client == nil {
		client = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	}
	response, err := client.Do(request)
	if err != nil {
		return "", fmt.Errorf("release service unavailable: %w", err)
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK {
		return "", fmt.Errorf("release service returned HTTP %d", response.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, (64<<10)+1))
	if err != nil || len(data) > 64<<10 {
		return "", fmt.Errorf("release response unavailable or too large")
	}
	var release publishedRelease
	if err := json.Unmarshal(data, &release); err != nil {
		return "", fmt.Errorf("invalid release response: %w", err)
	}
	if _, err := time.Parse(time.RFC3339, release.Published); err != nil || release.Draft || release.Prerelease || !Stable(release.Tag) {
		return "", fmt.Errorf("release is not a published stable tag")
	}
	return release.Tag, nil
}
