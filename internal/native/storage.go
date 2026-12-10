package native

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/octacian/backlot/internal/localipc"
)

// Storage places private guardian authority beneath persistent daemon state.
// Owner is the full instance identity, or ManagedOwner for the independent gateway.
type Storage struct {
	// Directory is the existing private persistent daemon state directory.
	Directory string
	// Owner is the complete instance identity or ManagedOwner, never a locator.
	Owner string
}

// ManagedOwner selects the gateway's separate authority bucket.
const ManagedOwner = "managed-gateway"

func (s Storage) bucket() string {
	digest := sha256.Sum256([]byte(s.Owner))
	name := hex.EncodeToString(digest[:12])
	if s.Owner == ManagedOwner {
		name = "g"
	}
	return filepath.Join(s.Directory, "n", name)
}

// Prepare validates placement before a caller commits uncertain launch intent.
// Path length is checked using the longest child name allocated by MkdirTemp.
func (s Storage) Prepare() error {
	if s.Owner == "" {
		return errors.New("native authority storage owner missing")
	}
	limit := 103 // Darwin pathname sockets; Linux has four additional bytes.
	if runtime.GOOS == "linux" {
		limit = 107
	}
	if len(filepath.Join(s.bucket(), strings.Repeat("0", 10), "s")) > limit {
		return errors.New("native authority socket path is too long; select a shorter persistent --state-dir")
	}
	_, err := s.open(true)
	return err
}

// open checks every private boundary, including the full owner behind the compact
// locator. A digest collision or partial allocation never authorizes adoption.
func (s Storage) open(create bool) (bool, error) {
	if s.Owner == "" {
		return false, errors.New("native authority storage owner missing")
	}
	if err := localipc.Directory(s.Directory, false); err != nil {
		return false, err
	}
	parent := filepath.Join(s.Directory, "n")
	for _, path := range []string{parent, s.bucket()} {
		if _, err := os.Lstat(path); os.IsNotExist(err) && !create {
			return false, nil
		}
		if path == s.bucket() && create {
			err := os.Mkdir(path, 0700)
			if err == nil {
				if err := os.WriteFile(filepath.Join(path, "owner"), []byte(s.Owner), 0600); err != nil {
					return false, err
				}
			} else if !os.IsExist(err) {
				return false, err
			}
		}
		if err := localipc.Directory(path, create && path == parent); err != nil {
			return false, err
		}
	}
	marker := filepath.Join(s.bucket(), "owner")
	if err := localipc.File(marker, false); err != nil {
		return false, err
	}
	data, err := os.ReadFile(marker)
	if err != nil || string(data) != s.Owner {
		return false, errors.New("native authority storage owner differs; preserved")
	}
	return true, nil
}

func (s Storage) allocate() (string, error) {
	if err := s.Prepare(); err != nil {
		return "", err
	}
	return os.MkdirTemp(s.bucket(), "")
}

// Retire removes only this owner's recorded new-layout authorities. The caller
// must first commit durable consumer release and join its local runtime owners.
// Legacy control paths remain untouched and retain their existing recovery rules.
func (s Storage) Retire(ids []Identity) error {
	var names []string
	for _, id := range ids {
		child := filepath.Dir(id.Control)
		if filepath.Dir(child) == s.bucket() && filepath.Base(id.Control) == "s" {
			names = append(names, filepath.Base(child))
		}
	}
	if len(names) == 0 {
		return nil
	}
	exists, err := s.open(false)
	if err != nil || !exists {
		return err
	}
	root, err := os.OpenRoot(s.bucket())
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	for _, name := range names {
		if err := localipc.Directory(filepath.Join(s.bucket(), name), false); err != nil {
			if _, statErr := root.Lstat(name); os.IsNotExist(statErr) {
				continue
			}
			return err
		}
		if err := root.RemoveAll(name); err != nil {
			return fmt.Errorf("native authority retirement failed: %w", err)
		}
	}
	return nil
}

// Erase removes this owner's complete bucket, including prior-attempt residuals.
// The caller must own durable destroy intent, or a committed stopped gateway.
// Ordinary evidence pruning must never call Erase.
func (s Storage) Erase() error {
	exists, err := s.open(false)
	if err != nil {
		// A crash can occur after unlinking the marker and before removing the
		// empty bucket. Removing only an empty private directory is safe; no
		// remaining bytes are adopted or erased without the full owner marker.
		if _, markerErr := os.Lstat(filepath.Join(s.bucket(), "owner")); os.IsNotExist(markerErr) {
			boundaryErr := errors.Join(localipc.Directory(s.Directory, false), localipc.Directory(filepath.Join(s.Directory, "n"), false), localipc.Directory(s.bucket(), false))
			if boundaryErr == nil {
				return os.Remove(s.bucket())
			}
		}
		return err
	}
	if !exists {
		return err
	}
	root, err := os.OpenRoot(s.bucket())
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	entries, err := os.ReadDir(s.bucket())
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if entry.Name() == "owner" {
			continue
		}
		if err := localipc.Directory(filepath.Join(s.bucket(), entry.Name()), false); err != nil {
			return err
		}
		if err := root.RemoveAll(entry.Name()); err != nil {
			return err
		}
	}
	if err := root.Remove("owner"); err != nil {
		return err
	}
	return os.Remove(s.bucket())
}
