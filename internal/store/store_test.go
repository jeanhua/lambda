package store

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/jeanhua/lambda/internal/domain"
)

func TestStateOpenMutatePersistAndRollback(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "state.json")
	st, err := Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("Open must not write state file")
	}
	def := st.Snapshot()
	if def.SchemaVersion != StateSchemaVersion || def.Selections == nil || def.Activation.Env == nil || def.Settings.WorkspaceRoots == nil {
		t.Fatalf("unexpected defaults: %+v", def)
	}

	if err := st.Mutate(func(s *State) error {
		s.Settings.WorkspaceRoots = []string{"/ws/a"}
		s.Selections["go"] = domain.Installation{ID: "go:1", Provider: "go", Path: "/go/1.25"}
		s.Activation.PathPrefix = []string{"/go/1.25/bin"}
		s.Activation.Env["GOROOT"] = "/go/1.25"
		return nil
	}); err != nil {
		t.Fatalf("Mutate: %v", err)
	}
	// Snapshot is a deep copy.
	snap := st.Snapshot()
	snap.Settings.WorkspaceRoots[0] = "/mutated"
	snap.Selections["go"] = domain.Installation{}
	snap.Activation.Env["GOROOT"] = "changed"
	if cur := st.Snapshot(); cur.Settings.WorkspaceRoots[0] != "/ws/a" || cur.Selections["go"].ID != "go:1" || cur.Activation.Env["GOROOT"] != "/go/1.25" {
		t.Fatalf("Snapshot was not a deep copy: %+v", cur)
	}
	// Failing mutation leaves state unchanged.
	sentinel := errors.New("abort")
	if err := st.Mutate(func(s *State) error {
		s.Settings.WorkspaceRoots = []string{"/broken"}
		return sentinel
	}); !errors.Is(err, sentinel) {
		t.Fatalf("expected sentinel error, got %v", err)
	}
	if cur := st.Snapshot(); len(cur.Settings.WorkspaceRoots) != 1 || cur.Settings.WorkspaceRoots[0] != "/ws/a" {
		t.Fatalf("failed mutation changed memory state: %+v", cur.Settings.WorkspaceRoots)
	}

	// Reopen from disk.
	reopened, err := Open(path)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	got := reopened.Snapshot()
	if len(got.Settings.WorkspaceRoots) != 1 || got.Settings.WorkspaceRoots[0] != "/ws/a" || got.Selections["go"].Path != "/go/1.25" || got.Activation.Env["GOROOT"] != "/go/1.25" {
		t.Fatalf("persisted state mismatch: %+v", got)
	}

	// Corrupt file is reported.
	corrupt := filepath.Join(dir, "corrupt.json")
	_ = os.WriteFile(corrupt, []byte("{not json"), 0o644)
	if _, err := Open(corrupt); err == nil {
		t.Fatalf("expected corrupt state error")
	}
	// Future schema version is rejected.
	future := filepath.Join(dir, "future.json")
	_ = os.WriteFile(future, []byte(`{"schemaVersion": 999}`), 0o644)
	if _, err := Open(future); err == nil {
		t.Fatalf("expected future schema error")
	}
	// Empty file yields defaults.
	empty := filepath.Join(dir, "empty.json")
	_ = os.WriteFile(empty, nil, 0o644)
	if s, err := Open(empty); err != nil || s.Snapshot().SchemaVersion != StateSchemaVersion {
		t.Fatalf("empty state: %v err=%v", s, err)
	}
}

func TestSnapshotStoreCreateListReadAndMissing(t *testing.T) {
	dir := t.TempDir()
	filesDir := t.TempDir()
	snaps := NewSnapshotStore(dir)
	cfg := filepath.Join(filesDir, "settings.ini")
	if err := os.WriteFile(cfg, []byte("a=1\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	s1, err := snaps.Create("npm.user", cfg, "before change")
	if err != nil {
		t.Fatalf("Create existing: %v", err)
	}
	if s1.Missing || s1.SizeBytes != 4 || s1.TargetID != "npm.user" || s1.Path != cfg || s1.Reason != "before change" || s1.ID == "" {
		t.Fatalf("unexpected snapshot meta: %+v", s1)
	}
	if err := os.WriteFile(cfg, []byte("a=2\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	s2, err := snaps.Create("npm.user", cfg, "second")
	if err != nil || s2.ID == s1.ID {
		t.Fatalf("Create second: %+v err=%v", s2, err)
	}
	missingPath := filepath.Join(filesDir, "not-created.toml")
	s3, err := snaps.Create("cargo.user", missingPath, "before create")
	if err != nil || !s3.Missing || s3.SizeBytes != 0 {
		t.Fatalf("Create missing: %+v err=%v", s3, err)
	}
	if _, err := snaps.Create("", cfg, "bad"); err == nil {
		t.Fatalf("expected empty target error")
	}

	all, err := snaps.List("")
	if err != nil || len(all) != 3 {
		t.Fatalf("List all: %+v err=%v", all, err)
	}
	npmOnly, err := snaps.List("npm.user")
	if err != nil || len(npmOnly) != 2 {
		t.Fatalf("List npm: %+v err=%v", npmOnly, err)
	}
	for _, s := range npmOnly {
		if s.TargetID != "npm.user" {
			t.Fatalf("filter leaked %s", s.TargetID)
		}
	}

	// Contents are frozen at snapshot time.
	meta, content, mode, err := snaps.Read(s1.ID)
	if err != nil || meta.ID != s1.ID || string(content) != "a=1\n" {
		t.Fatalf("Read s1 = %q err=%v", content, err)
	}
	if runtime.GOOS != "windows" && mode.Perm() != 0o640 {
		t.Fatalf("mode = %o, want 640", mode.Perm())
	}
	if runtime.GOOS == "windows" && mode.Perm() == 0 {
		t.Fatalf("snapshot mode should be recorded, got %o", mode.Perm())
	}
	_, content2, _, err := snaps.Read(s2.ID)
	if err != nil || string(content2) != "a=2\n" {
		t.Fatalf("Read s2 = %q err=%v", content2, err)
	}
	meta3, content3, _, err := snaps.Read(s3.ID)
	if err != nil || !meta3.Missing || len(content3) != 0 {
		t.Fatalf("Read missing snapshot = %+v %q err=%v", meta3, content3, err)
	}
	if _, _, _, err := snaps.Read("snap-does-not-exist"); err == nil {
		t.Fatalf("expected missing snapshot error")
	}

	// A fresh store instance loads the persisted index.
	reopened := NewSnapshotStore(dir)
	again, err := reopened.List("")
	if err != nil || len(again) != 3 {
		t.Fatalf("reopened List = %+v err=%v", again, err)
	}
	_, contentAgain, _, err := reopened.Read(s1.ID)
	if err != nil || string(contentAgain) != "a=1\n" {
		t.Fatalf("reopened Read = %q err=%v", contentAgain, err)
	}
	// Ordering: newest first.
	if !(again[0].CreatedAt.After(again[1].CreatedAt) || again[0].CreatedAt.Equal(again[1].CreatedAt)) {
		t.Fatalf("snapshots not newest-first: %+v", again)
	}
}
