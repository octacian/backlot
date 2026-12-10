package native

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The returned callback discharges the root only after joined cleanup or owned-fixture absence.
func testAuthorityStorage(t *testing.T) (Storage, func()) {
	t.Helper()
	root, err := os.MkdirTemp("/tmp", "bls-")
	if err != nil {
		t.Fatal(err)
	}
	verified := false
	t.Cleanup(func() {
		if !verified {
			t.Log("preserved owned native authority fixture", root)
			return
		}
		if err := os.RemoveAll(root); err != nil {
			t.Error(err)
		}
	})
	return Storage{Directory: root, Owner: t.Name()}, func() { verified = true }
}

func TestAuthorityStorageOwnershipAndRetirement(t *testing.T) {
	storage, releaseStorage := testAuthorityStorage(t)
	t.Cleanup(releaseStorage) // This fixture only writes files, never launches work.
	child, err := storage.allocate()
	if err != nil {
		t.Fatal(err)
	}
	receipt := filepath.Join(child, "receipt.json")
	if err := os.WriteFile(receipt, []byte("private capability witness"), 0600); err != nil {
		t.Fatal(err)
	}
	id := Identity{Control: filepath.Join(child, "s")}
	marker := filepath.Join(storage.bucket(), "owner")
	if err := os.WriteFile(marker, []byte("another owner"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := storage.Retire([]Identity{id}); err == nil {
		t.Fatal("mismatched owner retired authority")
	}
	if err := storage.Erase(); err == nil {
		t.Fatal("mismatched owner erased authority")
	}
	if _, err := os.Stat(receipt); err != nil {
		t.Fatal("foreign authority changed", err)
	}
	if err := os.WriteFile(marker, []byte(storage.Owner), 0600); err != nil {
		t.Fatal(err)
	}
	// A symlinked child must not authorize recursive deletion of another root.
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(storage.bucket(), "linked")); err != nil {
		t.Fatal(err)
	}
	if err := storage.Erase(); err == nil {
		t.Fatal("symlinked authority child accepted")
	}
	if err := os.Remove(filepath.Join(storage.bucket(), "linked")); err != nil {
		t.Fatal(err)
	}
	if err := storage.Retire([]Identity{id}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(child); !os.IsNotExist(err) {
		t.Fatal("released authority retained", err)
	}
	// Repeated release cleanup is harmless, and an absent legacy path is untouched.
	if err := storage.Retire([]Identity{id, {Control: filepath.Join(outside, "legacy.sock")}}); err != nil {
		t.Fatal(err)
	}
	if err := storage.Erase(); err != nil {
		t.Fatal(err)
	}
	if err := storage.Erase(); err != nil {
		t.Fatal(err)
	}
}

func TestAuthorityStorageRejectsUnsafeLaunch(t *testing.T) {
	for _, kind := range []string{"long-path", "permissions", "symlink"} {
		t.Run(kind, func(t *testing.T) {
			storage, releaseStorage := testAuthorityStorage(t)
			switch kind {
			case "long-path":
				storage.Directory = filepath.Join(storage.Directory, strings.Repeat("x", 108))
			case "permissions":
				if err := os.Chmod(storage.Directory, 0755); err != nil {
					t.Fatal(err)
				}
			case "symlink":
				if err := os.Symlink(t.TempDir(), filepath.Join(storage.Directory, "n")); err != nil {
					t.Fatal(err)
				}
			}
			if err := storage.Prepare(); err == nil {
				t.Fatal("unsafe placement accepted")
			}
			group, err := Start("/never-executed", nil, nil, storage)
			if group != nil {
				t.Cleanup(func() {
					if err := group.Stop(0); err != nil {
						t.Error("unexpected guardian cleanup; authority preserved", err)
						return
					}
					releaseStorage()
				})
			}
			if group != nil || err == nil {
				t.Fatal("unsafe storage reached guardian launch", err)
			}
			releaseStorage()
		})
	}
}

func TestAuthorityStorageEraseRetriesEmptyMarkerBoundary(t *testing.T) {
	storage, releaseStorage := testAuthorityStorage(t)
	t.Cleanup(releaseStorage) // This fixture only writes files, never launches work.
	if err := storage.Prepare(); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(storage.bucket(), "owner")); err != nil {
		t.Fatal(err)
	}
	if err := storage.Erase(); err != nil {
		t.Fatal("empty marker-unlink crash boundary", err)
	}
}

func TestAuthorityStorageCleanupOwnership(t *testing.T) {
	for _, verified := range []bool{false, true} {
		var root string
		t.Run(map[bool]string{false: "unverified", true: "verified"}[verified], func(t *testing.T) {
			storage, releaseStorage := testAuthorityStorage(t)
			root = storage.Directory
			if err := os.WriteFile(filepath.Join(root, "witness"), []byte("owned fixture"), 0600); err != nil {
				t.Fatal(err)
			}
			if verified {
				releaseStorage()
			} // Independent zero-launch fixture ownership.
		})
		// This parent created files only; no process owner exists in either branch.
		t.Cleanup(func() {
			if err := os.RemoveAll(root); err != nil {
				t.Error(err)
			}
		})
		_, err := os.Stat(filepath.Join(root, "witness"))
		if verified && !os.IsNotExist(err) || !verified && err != nil {
			t.Fatal("authority root cleanup ignored ownership", verified, err)
		}
	}
}
