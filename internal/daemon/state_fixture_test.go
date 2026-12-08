//go:build darwin || linux

package daemon

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"testing"

	v1 "github.com/octacian/backlot/api/v1"
	bolt "go.etcd.io/bbolt"
)

func copyStateFixture(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "state.db"), data, 0600); err != nil {
		t.Fatal(err)
	}
	return dir
}

func copyStateNine(t *testing.T) string {
	t.Helper()
	return copyStateFixture(t, "testdata/state/v9/state.db")
}

func TestRetainedStateNine(t *testing.T) { testRetainedState(t, copyStateNine(t), 9) }
func TestRetainedStateTen(t *testing.T) {
	testRetainedState(t, copyStateFixture(t, "testdata/state/v10/state.db"), 10)
}
func TestRetainedStateEleven(t *testing.T) {
	testRetainedState(t, copyStateFixture(t, "testdata/state/v11/state.db"), 11)
}
func TestRetainedStateThirteen(t *testing.T) {
	testRetainedState(t, copyStateFixture(t, "testdata/state/v13/state.db"), 13)
}

func TestRetainedStateFourteen(t *testing.T) {
	testRetainedState(t, copyStateFixture(t, "testdata/state/v14/state.db"), 14)
}

func TestRetainedStateFifteen(t *testing.T) {
	testRetainedState(t, copyStateFixture(t, "testdata/state/v15/state.db"), 15)
}

func TestRetainedStateSixteen(t *testing.T) {
	dir := copyStateFixture(t, "testdata/state/v16/state.db")
	db, err := bolt.Open(filepath.Join(dir, "state.db"), 0600, nil)
	if err != nil {
		t.Fatal(err)
	}
	before := stateContents(t, &store{db: db})
	_ = db.Close()
	before["meta"]["version"] = strconv.Itoa(v1.StateVersion)
	expectedSharedGenerations(t, before)
	for range 2 {
		state, err := openStore(dir)
		if err != nil {
			t.Fatal(err)
		}
		after := stateContents(t, state)
		_ = state.db.Close()
		if !reflect.DeepEqual(before, after) {
			t.Fatal("semantic migration changed historical bytes or reopen")
		}
	}
}

func TestRetainedStateTwelve(t *testing.T) {
	testRetainedState(t, copyStateFixture(t, "testdata/state/v12/state.db"), 12)
}

func testRetainedState(t *testing.T, dir string, version int) {
	t.Helper()
	db, err := bolt.Open(filepath.Join(dir, "state.db"), 0600, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Update(func(tx *bolt.Tx) error {
		if err := tx.Bucket([]byte("meta")).Put([]byte("unknown-passive"), []byte{0, 255, 1}); err != nil {
			return err
		}
		b, err := tx.CreateBucket([]byte("unrelated-passive"))
		if err != nil {
			return err
		}
		return b.Put([]byte("opaque"), []byte{255, 0, 2})
	}); err != nil {
		t.Fatal(err)
	}
	before := stateContents(t, &store{db: db})
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	wantInstances := 2
	if version == 11 {
		wantInstances = 3
	}
	wantSlots := 1
	if version == 12 || version == 13 || version == 14 || version == 15 {
		wantSlots = 2
	}
	if before["meta"]["version"] != strconv.Itoa(version) || len(before["instances"]) != wantInstances || len(before["checkouts"]) != 1 || len(before["persistent"]) != wantSlots || len(before["snapshots"]) != wantInstances || len(before["secrets"]) != wantInstances {
		t.Fatal("fixture lost its historical record classes")
	}
	before["meta"]["version"] = strconv.Itoa(v1.StateVersion)
	expectedSharedGenerations(t, before)
	for _, name := range sharedBuckets {
		before[name] = map[string]string{}
	}
	var migrated map[string]map[string]string
	for range 2 {
		s, err := openStore(dir)
		if err != nil {
			t.Fatal(err)
		}
		func() {
			defer func() {
				if err := s.db.Close(); err != nil {
					t.Error(err)
				}
			}()
			after := stateContents(t, s)
			if migrated != nil && !reflect.DeepEqual(migrated, after) {
				t.Fatal("reopen changed history")
			}
			migrated = after
			wantAttempts := 1
			if version == 11 {
				wantAttempts = 2
			}
			if len(after["attempts"]) != wantAttempts || len(after["attempt_sequences"]) != wantAttempts || len(after["evidence_deletions"]) != 0 {
				t.Fatal("migration did not seed only known current attempts")
			}
			if err := s.db.View(func(tx *bolt.Tx) error {
				for id, raw := range before["checkouts"] {
					var expected v1.CheckoutIdentity
					if err := json.Unmarshal([]byte(raw), &expected); err != nil {
						return err
					}
					b, err := readCheckoutBinding(tx, id)
					if err != nil {
						return err
					}
					// v15 already enrolled logical mappings; full source bytes are checked below.
					if version < 15 && (b.Current != expected || b.Revision != "" || b.Acknowledgement != "") {
						t.Fatal("migration invented binding provenance")
					}
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			comparable := stateContents(t, s)
			if version < 13 {
				for _, name := range []string{"project_bindings", "checkout_bindings"} {
					delete(comparable, name)
				}
			}
			if version < 12 {
				for _, name := range []string{"attempts", "attempt_sequences", "evidence_deletions"} {
					delete(comparable, name)
				}
			}
			if !reflect.DeepEqual(before, comparable) {
				t.Fatal("open/reopen rewrote retained records")
			}
			list, err := s.list(v1.ListRequest{APIVersion: v1.Version})
			if err != nil || len(list.Instances) != wantInstances {
				t.Fatal("cannot read historical instances", err)
			}
			prepared, completed := false, false
			for _, summary := range list.Instances {
				i, err := s.inspect(summary.ID)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := s.snapshot(i.ID); err != nil {
					t.Fatal(err)
				}
				if i.Plan.Lifetime == v1.Persistent && i.Status == v1.Prepared {
					prepared = true
				}
				if ((i.Plan.Lifetime == v1.Disposable && i.Status == v1.Succeeded) || ((version == 12 || version == 13 || version == 14 || version == 15) && i.Status == v1.Stopped)) && i.Execution != nil && len(i.Execution.NativeCleanup) == 1 && i.Execution.NativeCleanup[0].Confidence == v1.ObservedEmpty {
					completed = true
				}
			}
			if !prepared || !completed {
				t.Fatal("missing prepared scene or completed native cleanup history")
			}
		}()
	}
}

func TestRetainedStateNineRejectedCopy(t *testing.T) {
	for _, kind := range []string{"unsupported", "corrupt", "pre9", "experimental7", "missing source", "collision"} {
		t.Run(kind, func(t *testing.T) {
			dir := copyStateNine(t)
			path := filepath.Join(dir, "state.db")
			db, err := bolt.Open(path, 0600, nil)
			if err != nil {
				t.Fatal(err)
			}
			err = db.Update(func(tx *bolt.Tx) error {
				if kind == "unsupported" {
					return tx.Bucket([]byte("meta")).Put([]byte("version"), []byte("999999"))
				}
				switch kind {
				case "pre9":
					return tx.Bucket([]byte("meta")).Put([]byte("version"), []byte("8"))
				case "experimental7":
					return tx.Bucket([]byte("meta")).Put([]byte("version"), []byte("7"))
				case "missing source":
					return tx.DeleteBucket([]byte("resources"))
				case "collision":
					_, err := tx.CreateBucket([]byte("shared_allocations"))
					return err
				}
				return tx.Bucket([]byte("runtime")).Put([]byte("invalid-orphan"), []byte(`null`))
			})
			if closeErr := db.Close(); err != nil || closeErr != nil {
				t.Fatal(err, closeErr)
			}
			before, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			sentinel := filepath.Join(dir, "passive-file")
			if err := os.WriteFile(sentinel, []byte("preserve"), 0600); err != nil {
				t.Fatal(err)
			}
			if s, err := openStore(dir); err == nil {
				_ = s.db.Close()
				t.Fatal("rejected fixture accepted")
			}
			after, err := os.ReadFile(path)
			if err != nil || !bytes.Equal(before, after) {
				t.Fatal("rejection changed DB bytes", err)
			}
			if data, err := os.ReadFile(sentinel); err != nil || string(data) != "preserve" {
				t.Fatal("rejection touched passive file", err)
			}
		})
	}
}

func TestRetainedStateTenRejectsInventedPinsUnchanged(t *testing.T) {
	data, err := os.ReadFile("testdata/state/v10/state.db")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "state.db")
	if err = os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	db, err := bolt.Open(path, 0600, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err = db.Update(func(tx *bolt.Tx) error {
		key := tx.Bucket([]byte("instances")).Cursor()
		id, _ := key.First()
		return tx.Bucket([]byte("resources")).Put(id, []byte(`{"build_images":{}}`))
	}); err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if s, err := openStore(dir); err == nil {
		_ = s.db.Close()
		t.Fatal("invented source pins accepted")
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Fatal("rejected v10 fixture changed")
	}
}

func TestRetainedStateTwelveSharedRegistration(t *testing.T) {
	dir := copyStateFixture(t, "testdata/state/v12/state-shared.db")
	db, err := bolt.Open(filepath.Join(dir, "state.db"), 0600, nil)
	if err != nil {
		t.Fatal(err)
	}
	before := stateContents(t, &store{db: db})
	if len(before["shared_projects"]) != 1 || len(before["shared_paths"]) != 1 {
		t.Fatal("genuine shared predecessor missing registration")
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	before["meta"]["version"] = strconv.Itoa(v1.StateVersion)
	expectedSharedGenerations(t, before)
	for range 2 {
		state, err := openStore(dir)
		if err != nil {
			t.Fatal(err)
		}
		after := stateContents(t, state)
		delete(after, "project_bindings")
		delete(after, "checkout_bindings")
		if !reflect.DeepEqual(before, after) {
			t.Fatal("shared predecessor authority bytes rewritten")
		}
		if err := state.db.View(func(tx *bolt.Tx) error {
			for id, raw := range before["shared_projects"] {
				var origin sharedProjectIdentity
				if err := json.Unmarshal([]byte(raw), &origin); err != nil {
					return err
				}
				b, err := readProjectBinding(tx, id)
				if err != nil {
					return err
				}
				if b.Current != origin || b.Revision != "" || b.Acknowledgement != "" {
					t.Fatal("migration invented shared provenance")
				}
				if err := tx.Bucket([]byte("instances")).ForEach(func(k, d []byte) error {
					r, err := load(tx, string(k))
					if err != nil {
						return err
					}
					owners, err := retainedSharedProjects(tx, r.Instance)
					if err != nil {
						return err
					}
					if len(owners) != 1 || !owners[id] {
						t.Fatal("source12 prepared-only ownership not recovered from retained provenance")
					}
					return nil
				}); err != nil {
					return err
				}

			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		if err := state.db.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestTaskMigrationRejectsInventedLegacyCapturesUnchanged(t *testing.T) {
	dir := copyStateFixture(t, "testdata/state/v13/state.db")
	path := filepath.Join(dir, "state.db")
	db, err := bolt.Open(path, 0600, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Update(func(tx *bolt.Tx) error {
		c := tx.Bucket([]byte("snapshots")).Cursor()
		key, data := c.First()
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(data, &fields); err != nil {
			return err
		}
		fields["tasks"] = json.RawMessage(`{}`)
		return put(tx, "snapshots", string(key), fields)
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if s, err := openStore(dir); err == nil {
		_ = s.db.Close()
		t.Fatal("invented legacy capture accepted")
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Fatal("failed migration changed predecessor bytes")
	}
}

func TestStateSixteenRejectsNewCreateAuthorityUnchanged(t *testing.T) {
	dir := copyStateFixture(t, "testdata/state/v16/state.db")
	path := filepath.Join(dir, "state.db")
	db, err := bolt.Open(path, 0600, nil)
	if err != nil {
		t.Fatal(err)
	}
	err = db.Update(func(tx *bolt.Tx) error {
		id, _ := tx.Bucket([]byte("instances")).Cursor().First()
		g := resourceGeneration{ID: newID(), Resources: map[string]ownedResource{}, Initialized: map[string]bool{}, Containers: []ownedResource{{Kind: "container", Name: "pending", Token: newID(), Attempt: newID(), CreateOutcome: "operator_acknowledged"}}}
		return put(tx, "resources", string(id), g)
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = db.Close()
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if state, err := openStore(dir); err == nil {
		_ = state.db.Close()
		t.Fatal("version16 carried unrecognized future create authority")
	}
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatal("source rejection changed bytes", err)
	}
}

func TestStateSixteenMissingResourcesRejectedUnchanged(t *testing.T) {
	dir := copyStateFixture(t, "testdata/state/v16/state.db")
	path := filepath.Join(dir, "state.db")
	db, err := bolt.Open(path, 0600, nil)
	if err != nil {
		t.Fatal(err)
	}
	err = db.Update(func(tx *bolt.Tx) error { return tx.DeleteBucket([]byte("resources")) })
	closeErr := db.Close()
	if err != nil || closeErr != nil {
		t.Fatal(err, closeErr)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	state, err := openStore(dir)
	if err == nil {
		_ = state.db.Close()
		t.Fatal("missing required source bucket accepted")
	}
	code(t, err, "state_corrupt")
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatal("rejected predecessor changed bytes", err)
	}
}
func TestRetainedStateSeventeen(t *testing.T) {
	dir := copyStateFixture(t, "testdata/state/v17/state.db")
	db, err := bolt.Open(filepath.Join(dir, "state.db"), 0600, nil)
	if err != nil {
		t.Fatal(err)
	}
	before := stateContents(t, &store{db: db})
	_ = db.Close()
	before["meta"]["version"] = strconv.Itoa(v1.StateVersion)
	expectedSharedGenerations(t, before)
	for range 2 {
		state, err := openStore(dir)
		if err != nil {
			t.Fatal(err)
		}
		after := stateContents(t, state)
		_ = state.db.Close()
		if !reflect.DeepEqual(before, after) {
			t.Fatal("semantic migration changed historical bytes or reopen")
		}
	}
}

func TestStateSeventeenMissingSharedServicesRejectedUnchanged(t *testing.T) {
	dir := copyStateFixture(t, "testdata/state/v17/state.db")
	path := filepath.Join(dir, "state.db")
	db, err := bolt.Open(path, 0600, nil)
	if err != nil {
		t.Fatal(err)
	}
	err = db.Update(func(tx *bolt.Tx) error { return tx.DeleteBucket([]byte("shared_services")) })
	closeErr := db.Close()
	if err != nil || closeErr != nil {
		t.Fatal(err, closeErr)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	state, err := openStore(dir)
	if err == nil {
		_ = state.db.Close()
		t.Fatal("missing required source bucket accepted")
	}
	code(t, err, "state_corrupt")
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatal("rejected predecessor changed bytes", err)
	}
}

func TestStateSeventeenRejectsNewCreateAuthorityUnchanged(t *testing.T) {
	dir := copyStateFixture(t, "testdata/state/v17/state.db")
	path := filepath.Join(dir, "state.db")
	db, err := bolt.Open(path, 0600, nil)
	if err != nil {
		t.Fatal(err)
	}
	err = db.Update(func(tx *bolt.Tx) error {
		return tx.Bucket([]byte("shared_services")).Put([]byte(newID()), []byte(`{"server_create_outcome":"operator_acknowledged"}`))
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = db.Close()
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if state, err := openStore(dir); err == nil {
		_ = state.db.Close()
		t.Fatal("version17 carried unrecognized future create authority")
	}
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatal("source rejection changed bytes", err)
	}
}

func expectedSharedGenerations(t *testing.T, content map[string]map[string]string) {
	t.Helper()
	content["shared_active"] = map[string]string{}
	for id, raw := range content["shared_services"] {
		var r sharedServiceRecord
		if err := json.Unmarshal([]byte(raw), &r); err != nil {
			t.Fatal(err)
		}
		r.CreateUncertain = true
		if r.Destroying {
			r.Retired = true
			r.AdminPassword = ""
			r.ImageID = ""
			r.EffectiveArgs = nil
			r.Declaration = v1.SharedService{}
			r.Port, r.Failure = 0, ""
		} else {
			content["shared_active"][hash(r.Project.ID+"/"+r.Name)] = id
		}
		data, err := json.Marshal(r)
		if err != nil {
			t.Fatal(err)
		}
		content["shared_services"][id] = string(data)
	}
}

func TestSharedGenerationMigrationRollback(t *testing.T) {
	dir := copyStateFixture(t, "testdata/state/v17/state.db")
	path := filepath.Join(dir, "state.db")
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	db, err := bolt.Open(path, 0600, nil)
	if err != nil {
		t.Fatal(err)
	}
	steps := append([]stateMigration{}, stateMigrations...)
	for i := range steps {
		if steps[i].from == 17 {
			migrate := steps[i].apply
			steps[i].apply = func(tx *bolt.Tx) error {
				if err := migrate(tx); err != nil {
					return err
				}
				if tx.Bucket([]byte("shared_active")) == nil {
					t.Fatal("failure did not reach generation migration")
				}
				return problem("state_corrupt", "injected after generation publication")
			}
		}
	}
	err = db.Update(func(tx *bolt.Tx) error { return openStateVersion(tx, v1.StateVersion, steps) })
	if err == nil {
		t.Fatal("injected failure committed")
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatal("failed migration changed predecessor", err)
	}
}

func TestRetainedStateEighteen(t *testing.T) {
	dir := copyStateFixture(t, "testdata/state/v18/state.db")
	db, err := bolt.Open(filepath.Join(dir, "state.db"), 0600, nil)
	if err != nil {
		t.Fatal(err)
	}
	before := stateContents(t, &store{db: db})
	_ = db.Close()
	before["meta"]["version"] = strconv.Itoa(v1.StateVersion)
	for range 2 {
		state, err := openStore(dir)
		if err != nil {
			t.Fatal(err)
		}
		after := stateContents(t, state)
		if err := state.db.Update(func(tx *bolt.Tx) error { return openStateVersion(tx, 18, stateMigrations) }); err == nil {
			t.Fatal("old writer accepted transition-capable state")
		}
		if !reflect.DeepEqual(after, stateContents(t, state)) {
			t.Fatal("old writer rejection changed state")
		}
		_ = state.db.Close()
		if !reflect.DeepEqual(before, after) {
			t.Fatal("route transition fence changed historical records or reopen")
		}
	}
}

func TestStateEighteenRejectsTransitionAuthorityUnchanged(t *testing.T) {
	dir := copyStateFixture(t, "testdata/state/v18/state.db")
	db, err := bolt.Open(filepath.Join(dir, "state.db"), 0600, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Update(func(tx *bolt.Tx) error {
		c := tx.Bucket([]byte("runtime")).Cursor()
		key, raw := c.First()
		var row map[string]any
		if err := json.Unmarshal(raw, &row); err != nil {
			return err
		}
		row["gateway"] = map[string]any{"loading": true}
		return put(tx, "runtime", string(key), row)
	}); err != nil {
		t.Fatal(err)
	}
	before := stateContents(t, &store{db: db})
	_ = db.Close()
	if state, err := openStore(dir); err == nil {
		_ = state.db.Close()
		t.Fatal("predecessor accepted new route authority")
	}
	db, err = bolt.Open(filepath.Join(dir, "state.db"), 0600, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if !reflect.DeepEqual(before, stateContents(t, &store{db: db})) {
		t.Fatal("rejected predecessor changed")
	}
}
