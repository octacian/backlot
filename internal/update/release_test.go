package update

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gofrs/flock"
)

func TestPublishedReleaseBoundary(t *testing.T) {
	for _, body := range []string{
		`{"tag_name":"v1.2.3","published_at":"2026-12-01T00:00:00Z"}`,
		`{"tag_name":"v01.2.3","published_at":"2026-12-01T00:00:00Z"}`,
		`{"tag_name":"v1.2.3-rc1","published_at":"2026-12-01T00:00:00Z"}`,
		`{"tag_name":"v1.2.3","draft":true,"published_at":"2026-12-01T00:00:00Z"}`,
		`{"tag_name":"v1.2.3","prerelease":true,"published_at":"2026-12-01T00:00:00Z"}`,
		`{"tag_name":"v1.2.3"}`, strings.Repeat(" ", 65537), `invalid`,
	} {
		t.Run(fmt.Sprint(len(body), body[:min(35, len(body))]), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = fmt.Fprint(w, body) }))
			defer server.Close()
			tag, err := (Checker{URL: server.URL}).Latest(context.Background())
			valid := body == `{"tag_name":"v1.2.3","published_at":"2026-12-01T00:00:00Z"}`
			if valid && (err != nil || tag != "v1.2.3") || !valid && err == nil {
				t.Fatalf("tag=%q err=%v", tag, err)
			}
		})
	}
	for _, status := range []int{http.StatusForbidden, http.StatusTooManyRequests, http.StatusNotFound} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(status) }))
		if _, err := (Checker{URL: server.URL}).Latest(context.Background()); err == nil {
			t.Fatal("accepted failed service response")
		}
		server.Close()
	}
}

func TestCheckCancellation(t *testing.T) {
	entered := make(chan struct{})
	left := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { close(entered); <-r.Context().Done(); close(left) }))
	defer server.Close()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { _, err := (Checker{URL: server.URL}).Latest(ctx); done <- err }()
	<-entered
	cancel()
	if err := <-done; err == nil {
		t.Fatal("cancelled request succeeded")
	}
	<-left
}

func TestCacheRefreshBackoffAndNotice(t *testing.T) {
	var calls atomic.Int32
	var offline atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		if offline.Load() {
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		_, _ = fmt.Fprint(w, `{"tag_name":"v1.2.3","published_at":"2026-12-01T00:00:00Z"}`)
	}))
	defer server.Close()
	cache := Cache{Directory: t.TempDir(), Checker: Checker{URL: server.URL}}
	if err := os.Chmod(cache.Directory, 0700); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if got := cache.Observe(ctx, true, false); got.Status != "fresh" || got.Latest != "v1.2.3" {
		t.Fatal(got)
	}
	cache.Observe(ctx, true, false)
	var notice bytes.Buffer
	cache.Notice(&notice, "v1.1.0")
	if notice.Len() == 0 {
		t.Fatal("new release not surfaced")
	}
	notice.Reset()
	cache.Notice(&notice, "v1.1.0")
	if notice.Len() != 0 {
		t.Fatal("repeated notice")
	}
	if calls.Load() != 1 {
		t.Fatal("fresh cache queried network")
	}
	if err := cache.locked(false, func(path string, r *cacheRecord) error {
		r.Checked = time.Now().Add(-48 * time.Hour)
		r.Next = time.Time{}
		return writePrivate(path, r)
	}); err != nil {
		t.Fatal(err)
	}
	offline.Store(true)
	if got := cache.Observe(ctx, true, false); got.Status != "stale" || got.Latest != "v1.2.3" {
		t.Fatal(got)
	}
	cache.Observe(ctx, true, false)
	if calls.Load() != 2 {
		t.Fatal("failure backoff was ignored")
	}
	if got := cache.Observe(ctx, true, true); got.Status != "disabled" || got.Latest != "" {
		t.Fatal(got)
	}
	cache.Observe(ctx, false, false)
	if calls.Load() != 2 {
		t.Fatal("passive/disabled observation queried network")
	}
	if err := cache.locked(false, func(path string, r *cacheRecord) error { r.Latest = "v1.3.0"; return writePrivate(path, r) }); err != nil {
		t.Fatal(err)
	}
	cache.Notice(&notice, "v1.1.0")
	if !strings.Contains(notice.String(), "v1.3.0") {
		t.Fatal("new version was suppressed by earlier notice", notice.String())
	}

}

func TestCacheBusyAndSymlinkAreAdvisory(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	cache := Cache{Directory: dir}
	lock := flock.New(filepath.Join(dir, "releases.lock"), flock.SetPermissions(0600))
	defer func() { _ = lock.Close() }()
	if held, err := lock.TryLock(); err != nil || !held {
		t.Fatal(err)
	}
	if got := cache.Observe(context.Background(), false, false); got.Status != "unavailable" {
		t.Fatal(got)
	}
	if err := lock.Unlock(); err != nil {
		t.Fatal(err)
	}
	victim := filepath.Join(t.TempDir(), "victim")
	if err := os.WriteFile(victim, []byte("preserved"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(victim, filepath.Join(dir, "releases.json")); err != nil {
		t.Fatal(err)
	}
	if got := cache.Observe(context.Background(), true, false); got.Status != "unavailable" {
		t.Fatal(got)
	}
	data, err := os.ReadFile(victim)
	if err != nil || string(data) != "preserved" {
		t.Fatal("unsafe cache touched target", err)
	}
}

func TestStableVersionOrdering(t *testing.T) {
	for _, pair := range [][2]string{{"v1.0.0", "v0.99.99"}, {"v2.0.10", "v2.0.9"}, {"v9999999999999999999999.0.0", "v9999999999999999999998.99.99"}} {
		if !Newer(pair[0], pair[1]) || Newer(pair[1], pair[0]) || Newer(pair[0], pair[0]) {
			t.Fatal(pair)
		}
	}
	for _, version := range []string{"v01.1.1", "v1.1.1+build", "dev", "v1.1.1-rc1", "v1.1.1\n"} {
		if Stable(version) || Newer(version, "v0.1.0") {
			t.Fatal(version)
		}
	}
}
