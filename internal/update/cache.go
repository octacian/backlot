package update

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/gofrs/flock"
	v1 "github.com/octacian/backlot/api/v1"
	"github.com/octacian/backlot/internal/localipc"
)

type cacheRecord struct {
	Latest  string    `json:"latest,omitempty"`
	Checked time.Time `json:"checked"`
	Next    time.Time `json:"next"`
	Noticed string    `json:"noticed,omitempty"`
}

// Cache keeps disposable observations outside daemon state. Directory must be private.
type Cache struct {
	// Directory overrides the per-user cache path for owned fixtures.
	Directory string
	// Checker selects the release request boundary.
	Checker Checker
}

func (c Cache) directory() (string, error) {
	if c.Directory != "" {
		return c.Directory, nil
	}
	root, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(root, "backlot"), nil
}

func readPrivate(path string, result any) error {
	if err := localipc.File(path, false); err != nil {
		return err
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, 8193))
	if err != nil || len(data) > 8192 {
		return fmt.Errorf("invalid observation file size")
	}
	return json.Unmarshal(data, result)
}

func writePrivate(path string, value any) error {
	if _, err := os.Lstat(path); err == nil {
		if err := localipc.File(path, false); err != nil {
			return err
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".backlot-record-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(f.Name()) }()
	err = json.NewEncoder(f).Encode(value)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

// locked never waits for another CLI; failures leave unrelated operations untouched.
func (c Cache) locked(create bool, action func(string, *cacheRecord) error) error {
	dir, err := c.directory()
	if err != nil {
		return err
	}
	if err := localipc.Directory(dir, create); err != nil {
		return err
	}
	path := filepath.Join(dir, "releases.json")
	lockPath := filepath.Join(dir, "releases.lock")
	if _, err := os.Lstat(lockPath); err == nil {
		if err := localipc.File(lockPath, false); err != nil {
			return err
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	lock := flock.New(lockPath, flock.SetPermissions(0600))
	defer func() { _ = lock.Close() }()
	held, err := lock.TryLock()
	if err != nil {
		return err
	}
	if !held {
		return fmt.Errorf("release cache busy")
	}
	var record cacheRecord
	if err := readPrivate(path, &record); err != nil && !os.IsNotExist(err) {
		return err
	}
	if record.Latest != "" && !Stable(record.Latest) || record.Noticed != "" && !Stable(record.Noticed) {
		return fmt.Errorf("invalid cached release")
	}
	return action(path, &record)
}

// Observe optionally refreshes stale information. Errors are advisory, never command failures.
func (c Cache) Observe(ctx context.Context, refresh, disabled bool) v1.ReleaseObservation {
	result := v1.ReleaseObservation{Status: "unavailable"}
	if disabled {
		result.Status = "disabled"
		return result
	}
	_ = c.locked(refresh, func(path string, record *cacheRecord) error {
		now := time.Now().UTC()
		if refresh && !now.Before(record.Next) {
			latest, err := c.Checker.Latest(ctx)
			record.Next = now.Add(time.Hour)
			if err == nil {
				record.Latest, record.Checked, record.Next = latest, now, now.Add(24*time.Hour)
			}
			// Cache failure cannot hide an observation already obtained this invocation.
			_ = writePrivate(path, record)
		}
		if record.Latest != "" && !record.Checked.IsZero() {
			result.Latest, result.CheckedAt, result.Status = record.Latest, record.Checked.Format(time.RFC3339), "stale"
			if now.Before(record.Checked.Add(24 * time.Hour)) {
				result.Status = "fresh"
			}
		}
		return nil
	})
	return result
}

// Notice writes a cached notice at most once per version while its record survives.
// It performs no network access and treats storage/output errors as best effort.
func (c Cache) Notice(w io.Writer, current string) {
	_ = c.locked(false, func(path string, record *cacheRecord) error {
		if record.Noticed == record.Latest || !Newer(record.Latest, current) {
			return nil
		}
		if _, err := fmt.Fprintf(w, "Backlot %s is available (installed %s); run backlot upgrade.\n", record.Latest, current); err != nil {
			return err
		}
		record.Noticed = record.Latest
		return writePrivate(path, record)
	})
}
