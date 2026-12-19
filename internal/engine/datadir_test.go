package engine

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
	"github.com/jeanhua/lambda/internal/store"
)

func TestSetScanDirsValidationPersistenceAndRuntime(t *testing.T) {
	provider := &fakeProvider{id: "fake", name: "Fake"}
	eng, _, _, _ := newTestEngine(t, provider)
	ctx := context.Background()

	dirA := t.TempDir()
	dirB := t.TempDir()
	filePath := filepath.Join(t.TempDir(), "file.txt")
	if err := os.WriteFile(filePath, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	if _, err := eng.SetScanDirs(ctx, "missing", []string{dirA}); err == nil {
		t.Errorf("expected unknown provider error")
	}
	if _, err := eng.SetScanDirs(ctx, "fake", []string{"relative/path"}); err == nil {
		t.Errorf("expected error for relative dir")
	}
	if _, err := eng.SetScanDirs(ctx, "fake", []string{filepath.Join(t.TempDir(), "missing")}); err == nil {
		t.Errorf("expected error for missing dir")
	}
	if _, err := eng.SetScanDirs(ctx, "fake", []string{filePath}); err == nil {
		t.Errorf("expected error for file path")
	}

	got, err := eng.SetScanDirs(ctx, "fake", []string{dirA, "  " + dirA + string(filepath.Separator) + " ", dirB})
	if err != nil {
		t.Fatalf("SetScanDirs: %v", err)
	}
	if len(got) != 2 || got[0] != filepath.Clean(dirA) || got[1] != filepath.Clean(dirB) {
		t.Fatalf("cleaned dirs = %v", got)
	}
	if runtimeDirs := eng.Runtime.ScanDirs("fake"); len(runtimeDirs) != 2 || runtimeDirs[0] != filepath.Clean(dirA) {
		t.Errorf("runtime scan dirs = %v", runtimeDirs)
	}
	view, err := eng.GetSettings(ctx)
	if err != nil {
		t.Fatalf("GetSettings: %v", err)
	}
	if len(view.ScanDirs["fake"]) != 2 {
		t.Errorf("SettingsView.ScanDirs = %+v", view.ScanDirs)
	}
	// Persisted to state file and reloadable.
	reopened, err := store.Open(eng.Runtime.Paths.StateFile)
	if err != nil {
		t.Fatalf("reopen store: %v", err)
	}
	if dirs := reopened.Snapshot().Settings.ScanDirs["fake"]; len(dirs) != 2 {
		t.Errorf("persisted scan dirs = %v", dirs)
	}

	// Empty list removes the override.
	got, err = eng.SetScanDirs(ctx, "fake", []string{"  "})
	if err != nil {
		t.Fatalf("clear SetScanDirs: %v", err)
	}
	if len(got) != 0 {
		t.Errorf("cleared dirs = %v", got)
	}
	if runtimeDirs := eng.Runtime.ScanDirs("fake"); len(runtimeDirs) != 0 {
		t.Errorf("runtime scan dirs after clear = %v", runtimeDirs)
	}
	view, _ = eng.GetSettings(ctx)
	if _, ok := view.ScanDirs["fake"]; ok {
		t.Errorf("scan dirs should be removed, got %+v", view.ScanDirs)
	}

	// Doctor reports persisted scan directories that disappeared.
	missing := filepath.Join(t.TempDir(), "gone")
	if err := eng.Store.Mutate(func(st *store.State) error {
		st.Settings.ScanDirs["fake"] = []string{missing}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	report, err := eng.Doctor(ctx)
	if err != nil {
		t.Fatalf("Doctor: %v", err)
	}
	found := false
	for _, f := range report.Findings {
		if f.ID == "scan-dir-fake-0" && f.Severity == "warning" && f.Provider == "fake" {
			found = true
		}
	}
	if !found {
		t.Errorf("Doctor findings = %+v, want scan-dir-fake-0 warning", report.Findings)
	}
}

func TestPlanSetDataDirValidation(t *testing.T) {
	eng, _, _, paths := newTestEngine(t, &fakeProvider{id: "fake"})
	ctx := context.Background()
	if err := os.MkdirAll(paths.DataDir, 0o755); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name string
		req  domain.DataDirChangeRequest
		want string
	}{
		{"remove-old-without-migrate", domain.DataDirChangeRequest{Destination: filepath.Join(t.TempDir(), "dst"), Migrate: false, RemoveOld: true}, "未启用迁移"},
		{"empty", domain.DataDirChangeRequest{Destination: "  "}, "不能为空"},
		{"relative", domain.DataDirChangeRequest{Destination: "relative/data"}, "绝对路径"},
		{"same", domain.DataDirChangeRequest{Destination: paths.DataDir}, "已经是"},
		{"inside-data", domain.DataDirChangeRequest{Destination: filepath.Join(paths.DataDir, "nested")}, "互相包含"},
		{"ancestor-of-data", domain.DataDirChangeRequest{Destination: filepath.Dir(paths.DataDir)}, "互相包含"},
		{"home", domain.DataDirChangeRequest{Destination: paths.Home}, "主目录"},
		{"home-ancestor", domain.DataDirChangeRequest{Destination: filepath.Dir(paths.Home)}, "互相包含"},
		{"config-overlap", domain.DataDirChangeRequest{Destination: filepath.Join(paths.ConfigDir, "data")}, "配置目录"},
		{"cache-overlap", domain.DataDirChangeRequest{Destination: filepath.Join(paths.CacheDir, "data")}, "缓存目录"},
		{"managed-overlap", domain.DataDirChangeRequest{Destination: paths.ManagedDir}, "互相包含"},
	}
	for _, tc := range cases {
		_, err := eng.PlanSetDataDir(ctx, tc.req)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want contains %q", tc.name, err, tc.want)
		}
	}

	nonEmpty := t.TempDir()
	_ = os.WriteFile(filepath.Join(nonEmpty, "existing.txt"), []byte("x"), 0o644)
	if _, err := eng.PlanSetDataDir(ctx, domain.DataDirChangeRequest{Destination: nonEmpty, Migrate: true}); err == nil || !strings.Contains(err.Error(), "不为空") {
		t.Errorf("non-empty dest err = %v", err)
	}
	fileDest := filepath.Join(t.TempDir(), "file")
	_ = os.WriteFile(fileDest, []byte("x"), 0o644)
	if _, err := eng.PlanSetDataDir(ctx, domain.DataDirChangeRequest{Destination: fileDest}); err == nil || !strings.Contains(err.Error(), "不是目录") {
		t.Errorf("file dest err = %v", err)
	}

	eng.Runtime.Paths.Portable = true
	if _, err := eng.PlanSetDataDir(ctx, domain.DataDirChangeRequest{Destination: filepath.Join(t.TempDir(), "dst")}); err == nil || !strings.Contains(err.Error(), "便携模式") {
		t.Errorf("portable err = %v", err)
	}
}

func prepareDataDirState(t *testing.T, eng *Engine, paths core.Paths) string {
	t.Helper()
	ctx := context.Background()
	_ = ctx
	projectDir := filepath.Join(paths.DataDir, "projects")
	scanDir := filepath.Join(paths.DataDir, "scan-fake")
	installDir := filepath.Join(paths.ManagedDir, "fake", "1.0")
	for _, dir := range []string{projectDir, scanDir, filepath.Join(installDir, "bin"), filepath.Join(paths.QuarantineDir, "items", "q1"), filepath.Join(paths.SnapshotsDir, "config"), filepath.Join(paths.TasksDir)} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	exePath := filepath.Join(installDir, "bin", "fake.exe")
	if err := os.WriteFile(exePath, []byte("fake"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(paths.DataDir, "marker.txt"), []byte("old-data"), 0o644); err != nil {
		t.Fatal(err)
	}
	installID := core.InstallationID("fake", core.CanonicalPath(installDir))
	inst := domain.Installation{
		ID:         installID,
		Provider:   "fake",
		Name:       "Fake 1.0",
		Version:    "1.0",
		Path:       installDir,
		Executable: exePath,
		Source:     "managed",
		Managed:    true,
		Activation: &domain.Activation{
			PathDirs: []string{filepath.Join(installDir, "bin")},
			Env:      map[string]string{"FAKE_HOME": installDir},
		},
	}
	if err := eng.Store.Mutate(func(st *store.State) error {
		st.Settings.WorkspaceRoots = []string{projectDir}
		st.Settings.ScanDirs = map[string][]string{"fake": {scanDir}}
		st.Selections = map[string]domain.Installation{"fake": inst}
		st.EnvOverrides = map[string]string{
			"FAKE_HOME": installDir,
			"FAKE_PATH": filepath.Join(installDir, "bin") + string(os.PathListSeparator) + "/usr/bin",
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	// Quarantine index with old paths.
	index := quarantineIndex{
		SchemaVersion: quarantineIndexSchema,
		Records: []domain.QuarantineRecord{{
			ID:             "q1",
			Provider:       "fake",
			OriginalPath:   filepath.Join(paths.CacheDir, "items", "q1"),
			QuarantinePath: filepath.Join(paths.QuarantineDir, "items", "q1"),
		}},
	}
	data, _ := json.MarshalIndent(index, "", "  ")
	if err := os.WriteFile(filepath.Join(paths.QuarantineDir, "index.json"), data, 0o644); err != nil {
		t.Fatal(err)
	}
	return inst.ID
}

func TestPlanSetDataDirMigrateAndSwitch(t *testing.T) {
	eng, _, fe, paths := newTestEngine(t, &fakeProvider{id: "fake"})
	ctx := context.Background()
	prepareDataDirState(t, eng, paths)

	dest := filepath.Join(t.TempDir(), "new-data")
	plan, err := eng.PlanSetDataDir(ctx, domain.DataDirChangeRequest{Destination: dest, Migrate: true, RemoveOld: false})
	if err != nil {
		t.Fatalf("PlanSetDataDir: %v", err)
	}
	if plan.Operation != "settings.data-dir" || plan.Destructive {
		t.Errorf("plan metadata = %+v", plan)
	}
	if !strings.Contains(plan.Title, dest) || len(plan.Steps) < 4 || len(plan.Warnings) == 0 {
		t.Errorf("plan = %+v", plan)
	}
	if plan.EstimatedDiskBytes <= 0 {
		t.Errorf("EstimatedDiskBytes = %d", plan.EstimatedDiskBytes)
	}
	if _, err := os.Stat(dest); !os.IsNotExist(err) {
		t.Fatalf("dest should not exist after planning")
	}
	if _, err := os.Stat(paths.ConfigFile); !os.IsNotExist(err) {
		t.Fatalf("config file should not exist after planning")
	}

	task, err := eng.ApplyAndWait(ctx, plan.ID)
	if err != nil {
		t.Fatalf("ApplyAndWait: %v (task=%+v)", err, task)
	}
	if task.Status != domain.TaskSucceeded {
		t.Fatalf("task = %+v", task)
	}

	newPaths := eng.Runtime.Paths
	if newPaths.DataDir != dest {
		t.Fatalf("Runtime.Paths.DataDir = %q, want %q", newPaths.DataDir, dest)
	}
	if newPaths.ManagedDir != filepath.Join(dest, "toolchains") || newPaths.DownloadsDir != filepath.Join(paths.CacheDir, "downloads") {
		t.Errorf("new managed/downloads paths = %q / %q", newPaths.ManagedDir, newPaths.DownloadsDir)
	}
	if newPaths.ConfigDir != paths.ConfigDir || newPaths.ConfigFile != paths.ConfigFile {
		t.Errorf("config paths should stay stable: %+v", newPaths)
	}
	// Data copied.
	if data, err := os.ReadFile(filepath.Join(dest, "marker.txt")); err != nil || string(data) != "old-data" {
		t.Errorf("marker copy = %q, %v", data, err)
	}
	newInstallDir := filepath.Join(dest, "toolchains", "fake", "1.0")
	if _, err := os.Stat(filepath.Join(newInstallDir, "bin", "fake.exe")); err != nil {
		t.Errorf("managed exe not copied: %v", err)
	}
	// Old data retained.
	if _, err := os.Stat(filepath.Join(paths.DataDir, "marker.txt")); err != nil {
		t.Errorf("old data should be retained without removeOld: %v", err)
	}
	// State file written at new location with remapped references.
	st, err := store.Open(newPaths.StateFile)
	if err != nil {
		t.Fatalf("open new state: %v", err)
	}
	snap := st.Snapshot()
	if len(snap.Settings.WorkspaceRoots) != 1 || snap.Settings.WorkspaceRoots[0] != filepath.Join(dest, "projects") {
		t.Errorf("workspace roots = %v", snap.Settings.WorkspaceRoots)
	}
	if got := snap.Settings.ScanDirs["fake"]; len(got) != 1 || got[0] != filepath.Join(dest, "scan-fake") {
		t.Errorf("scan dirs = %v", got)
	}
	sel, ok := snap.Selections["fake"]
	if !ok {
		t.Fatalf("selection missing after migration")
	}
	if sel.Path != newInstallDir || sel.Executable != filepath.Join(newInstallDir, "bin", "fake.exe") {
		t.Errorf("selection paths = %q / %q", sel.Path, sel.Executable)
	}
	wantID := core.InstallationID("fake", core.CanonicalPath(newInstallDir))
	if sel.ID != wantID {
		t.Errorf("selection ID = %q, want %q", sel.ID, wantID)
	}
	if sel.Activation == nil || sel.Activation.PathDirs[0] != filepath.Join(newInstallDir, "bin") ||
		sel.Activation.Env["FAKE_HOME"] != newInstallDir {
		t.Errorf("selection activation = %+v", sel.Activation)
	}
	if snap.EnvOverrides["FAKE_HOME"] != newInstallDir {
		t.Errorf("EnvOverrides = %+v", snap.EnvOverrides)
	}
	wantPath := filepath.Join(newInstallDir, "bin") + string(os.PathListSeparator) + "/usr/bin"
	if snap.EnvOverrides["FAKE_PATH"] != wantPath {
		t.Errorf("EnvOverrides FAKE_PATH = %q, want %q", snap.EnvOverrides["FAKE_PATH"], wantPath)
	}
	// Quarantine index remapped.
	idxData, err := os.ReadFile(filepath.Join(newPaths.QuarantineDir, "index.json"))
	if err != nil {
		t.Fatalf("read quarantine index: %v", err)
	}
	var idx quarantineIndex
	if err := json.Unmarshal(idxData, &idx); err != nil {
		t.Fatalf("parse quarantine index: %v", err)
	}
	if len(idx.Records) != 1 || idx.Records[0].QuarantinePath != filepath.Join(dest, "quarantine", "items", "q1") {
		t.Errorf("quarantine records = %+v", idx.Records)
	}
	// Config file records override.
	cfgData, err := os.ReadFile(paths.ConfigFile)
	if err != nil {
		t.Fatalf("read config file: %v", err)
	}
	var cfg map[string]any
	if err := json.Unmarshal(cfgData, &cfg); err != nil {
		t.Fatalf("parse config file: %v", err)
	}
	if cfg["dataDir"] != dest {
		t.Errorf("config dataDir = %v, want %s", cfg["dataDir"], dest)
	}
	// Runtime env and store switched.
	if got := eng.Runtime.Getenv("FAKE_HOME"); got != newInstallDir {
		t.Errorf("Runtime.Getenv(FAKE_HOME) = %q, want %q", got, newInstallDir)
	}
	if got := eng.Runtime.ScanDirs("fake"); len(got) != 1 || got[0] != filepath.Join(dest, "scan-fake") {
		t.Errorf("Runtime.ScanDirs = %v", got)
	}
	if fe.count() != 1 {
		t.Fatalf("env updates = %d, want 1", fe.count())
	}
	update := fe.last()
	if update.Set["FAKE_HOME"] != newInstallDir || len(update.PathPrepend) == 0 ||
		update.PathPrepend[0] != filepath.Join(newInstallDir, "bin") {
		t.Errorf("env update = %+v", update)
	}
	if eng.Store.Snapshot().Selections["fake"].Path != newInstallDir {
		t.Errorf("in-memory store selection not remapped")
	}
	// Task finished inside new data directory.
	taskDetail, err := eng.Tasks.Get(task.ID)
	if err != nil {
		t.Fatalf("GetTask after switch: %v", err)
	}
	if taskDetail.Task.Status != domain.TaskSucceeded {
		t.Errorf("persisted task status = %q", taskDetail.Task.Status)
	}
	// GetSettings reflects new paths.
	view, _ := eng.GetSettings(ctx)
	if view.Paths.DataDir != dest {
		t.Errorf("SettingsView.Paths.DataDir = %q", view.Paths.DataDir)
	}
}

func TestPlanSetDataDirRemoveOldAndRollback(t *testing.T) {
	eng, _, _, paths := newTestEngine(t, &fakeProvider{id: "fake"})
	ctx := context.Background()
	prepareDataDirState(t, eng, paths)

	dest := filepath.Join(t.TempDir(), "new-data")
	plan, err := eng.PlanSetDataDir(ctx, domain.DataDirChangeRequest{Destination: dest, Migrate: true, RemoveOld: true})
	if err != nil {
		t.Fatalf("PlanSetDataDir: %v", err)
	}
	if !plan.Destructive {
		t.Errorf("RemoveOld plan should be destructive")
	}
	if _, err := eng.ApplyAndWait(ctx, plan.ID); err != nil {
		t.Fatalf("ApplyAndWait: %v", err)
	}
	if _, err := os.Stat(paths.DataDir); !os.IsNotExist(err) {
		t.Errorf("old data dir should be removed, stat err = %v", err)
	}

	// Rollback when env update fails: config untouched, destination cleaned,
	// runtime paths unchanged.
	eng2, _, fe2, paths2 := newTestEngine(t, &fakeProvider{id: "fake"})
	prepareDataDirState(t, eng2, paths2)
	fe2.err = errors.New("env update boom")
	dest2 := filepath.Join(t.TempDir(), "rollback-data")
	plan2, err := eng2.PlanSetDataDir(ctx, domain.DataDirChangeRequest{Destination: dest2, Migrate: true})
	if err != nil {
		t.Fatalf("PlanSetDataDir rollback: %v", err)
	}
	if _, err := eng2.ApplyAndWait(ctx, plan2.ID); err == nil || !strings.Contains(err.Error(), "env update boom") {
		t.Fatalf("ApplyAndWait error = %v, want env failure", err)
	}
	if eng2.Runtime.Paths.DataDir != paths2.DataDir {
		t.Errorf("runtime data dir changed after rollback: %q", eng2.Runtime.Paths.DataDir)
	}
	if _, err := os.Stat(dest2); !os.IsNotExist(err) {
		t.Errorf("dest should be cleaned after failed apply")
	}
	if _, err := os.Stat(paths2.ConfigFile); !os.IsNotExist(err) {
		t.Errorf("config file should not be written on failed apply")
	}
}

func TestPlanSetDataDirWithoutMigrate(t *testing.T) {
	eng, _, _, paths := newTestEngine(t, &fakeProvider{id: "fake"})
	ctx := context.Background()
	if err := os.MkdirAll(paths.DataDir, 0o755); err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(t.TempDir(), "fresh-data")
	plan, err := eng.PlanSetDataDir(ctx, domain.DataDirChangeRequest{Destination: dest, Migrate: false})
	if err != nil {
		t.Fatalf("PlanSetDataDir: %v", err)
	}
	if _, err := eng.ApplyAndWait(ctx, plan.ID); err != nil {
		t.Fatalf("ApplyAndWait: %v", err)
	}
	if eng.Runtime.Paths.DataDir != dest {
		t.Errorf("data dir = %q, want %q", eng.Runtime.Paths.DataDir, dest)
	}
	for _, dir := range []string{filepath.Join(dest, "toolchains"), filepath.Join(dest, "snapshots"), filepath.Join(dest, "quarantine"), filepath.Join(dest, "tasks")} {
		if info, err := os.Stat(dir); err != nil || !info.IsDir() {
			t.Errorf("expected initialized dir %s: %v", dir, err)
		}
	}
	if _, err := os.Stat(filepath.Join(dest, "state.json")); err != nil {
		t.Errorf("state file not written: %v", err)
	}
}
