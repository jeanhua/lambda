package engine

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
)

func writeTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestPlanClearDataRejectsInvalidSelection(t *testing.T) {
	eng, _, _, _ := newTestEngine(t, &fakeProvider{id: "fake"})
	ctx := context.Background()

	if _, err := eng.PlanClearData(ctx, domain.ClearDataRequest{}); err == nil || !strings.Contains(err.Error(), "至少选择一个") {
		t.Fatalf("empty categories error = %v", err)
	}
	if _, err := eng.PlanClearData(ctx, domain.ClearDataRequest{Categories: []string{"unknown"}}); err == nil || !strings.Contains(err.Error(), "未知的清空类别") {
		t.Fatalf("unknown category error = %v", err)
	}

	// A pending task blocks clearing task history during planning.
	active := eng.Tasks.Create("install", "进行中的任务", "fake", "")
	if _, err := eng.PlanClearData(ctx, domain.ClearDataRequest{Categories: []string{domain.ClearDataTasks}}); err == nil || !strings.Contains(err.Error(), "正在执行或排队") {
		t.Fatalf("active task error = %v", err)
	}
	eng.Tasks.Finish(active.ID, domain.TaskSucceeded, "完成", "")
	if eng.Tasks.ActiveCount() != 0 {
		t.Fatalf("active count after finish = %d", eng.Tasks.ActiveCount())
	}
	plan, err := eng.PlanClearData(ctx, domain.ClearDataRequest{Categories: []string{domain.ClearDataTasks}})
	if err != nil {
		t.Fatalf("plan after finish: %v", err)
	}
	if !plan.Destructive || plan.Operation != "settings.clear-data" {
		t.Fatalf("unexpected plan: %+v", plan)
	}
}

func TestPlanClearDataIsReadOnlyAndClearsAllCategories(t *testing.T) {
	eng, _, _, paths := newTestEngine(t, &fakeProvider{id: "fake"})
	ctx := context.Background()

	workspace := t.TempDir()
	scanDir := t.TempDir()
	if err := eng.SetWorkspaceRoots(ctx, []string{workspace}); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.SetScanDirs(ctx, "fake", []string{scanDir}); err != nil {
		t.Fatal(err)
	}

	// Task history + persisted plan snapshot.
	oldTask := eng.Tasks.Create("install", "旧任务", "fake", "plan-old")
	eng.Tasks.Finish(oldTask.ID, domain.TaskSucceeded, "完成", "")
	if err := eng.Tasks.SavePlan(domain.Plan{ID: "plan-old", Operation: "install", Title: "旧方案"}); err != nil {
		t.Fatal(err)
	}

	// Snapshot.
	targetFile := filepath.Join(t.TempDir(), "config.txt")
	writeTestFile(t, targetFile, "original\n")
	if _, err := eng.Snapshots.Create("fake", targetFile, "修改前备份"); err != nil {
		t.Fatal(err)
	}

	// Quarantine item + index, download cache and a managed toolchain marker.
	writeTestFile(t, filepath.Join(paths.QuarantineDir, "items", "q1", "data.txt"), "quarantined\n")
	writeTestFile(t, filepath.Join(paths.QuarantineDir, "index.json"), `{"schemaVersion":1,"records":[]}`)
	downloadFile := filepath.Join(paths.DownloadsDir, "toolchain.zip")
	writeTestFile(t, downloadFile, "archive")
	managedMarker := filepath.Join(paths.ManagedDir, "fake", "1.0.0", "bin", "fake")
	writeTestFile(t, managedMarker, "binary")

	plan, err := eng.PlanClearData(ctx, domain.ClearDataRequest{Categories: []string{
		domain.ClearDataSettings,
		domain.ClearDataDownloads,
		domain.ClearDataQuarantine,
		domain.ClearDataSnapshots,
		domain.ClearDataTasks,
	}})
	if err != nil {
		t.Fatalf("PlanClearData: %v", err)
	}
	if plan.Operation != "settings.clear-data" || !plan.Destructive {
		t.Fatalf("unexpected plan: %+v", plan)
	}
	if len(plan.Steps) != 5 {
		t.Fatalf("steps = %d, want 5", len(plan.Steps))
	}
	if len(plan.Warnings) == 0 {
		t.Fatal("expected warnings on destructive clear plan")
	}

	// Planning must not touch anything.
	if _, err := os.Stat(downloadFile); err != nil {
		t.Fatalf("planning removed download file: %v", err)
	}
	if _, err := os.Stat(filepath.Join(paths.QuarantineDir, "index.json")); err != nil {
		t.Fatalf("planning removed quarantine index: %v", err)
	}
	if snaps, err := eng.Snapshots.List(""); err != nil || len(snaps) == 0 {
		t.Fatalf("planning removed snapshots: %v, %v", snaps, err)
	}
	if view, err := eng.GetSettings(ctx); err != nil || len(view.WorkspaceRoots) != 1 || len(view.ScanDirs["fake"]) != 1 {
		t.Fatalf("planning changed settings: %+v, %v", view, err)
	}

	if _, err := eng.ApplyAndWait(ctx, plan.ID); err != nil {
		t.Fatalf("ApplyAndWait: %v", err)
	}

	// Task history: only the still-running clear task remains; old plan snapshot gone.
	tasks := eng.Tasks.List()
	if len(tasks) != 1 || tasks[0].Kind != "settings.clear-data" || tasks[0].ID == oldTask.ID {
		t.Fatalf("tasks after clear = %+v", tasks)
	}
	if _, err := os.Stat(filepath.Join(paths.TasksDir, oldTask.ID+".json")); !os.IsNotExist(err) {
		t.Fatalf("old task file still present: %v", err)
	}
	if _, err := eng.Tasks.LoadPlan("plan-old"); err == nil {
		t.Fatal("old plan snapshot still loadable")
	}

	// Snapshots cleared in memory and on disk, and store still works afterwards.
	if snaps, err := eng.Snapshots.List(""); err != nil || len(snaps) != 0 {
		t.Fatalf("snapshots after clear = %+v, %v", snaps, err)
	}
	if err := filepath.WalkDir(paths.SnapshotsDir, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			t.Fatalf("snapshot file still present: %s", p)
		}
		return nil
	}); err != nil && !os.IsNotExist(err) {
		t.Fatalf("walk snapshot dir: %v", err)
	}
	if _, err := eng.Snapshots.Create("fake", targetFile, "清空后备份"); err != nil {
		t.Fatalf("create snapshot after clear: %v", err)
	}
	if snaps, err := eng.Snapshots.List(""); err != nil || len(snaps) != 1 {
		t.Fatalf("snapshots after re-create = %+v, %v", snaps, err)
	}

	// Quarantine and downloads directories exist but have no entries left.
	for _, dir := range []string{paths.QuarantineDir, paths.DownloadsDir} {
		entries, err := os.ReadDir(dir)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			t.Fatalf("read %s: %v", dir, err)
		}
		if len(entries) != 0 {
			t.Fatalf("%s not empty after clear: %v", dir, entries)
		}
	}

	// Settings reset.
	view, err := eng.GetSettings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(view.WorkspaceRoots) != 0 || len(view.ScanDirs) != 0 {
		t.Fatalf("settings after clear = %+v", view)
	}
	if dirs := eng.Runtime.ScanDirs("fake"); len(dirs) != 0 {
		t.Fatalf("runtime scan dirs after clear = %v", dirs)
	}

	// Unrelated managed data stays intact.
	if _, err := os.Stat(managedMarker); err != nil {
		t.Fatalf("managed toolchain marker removed: %v", err)
	}
	if _, err := os.Stat(paths.StateFile); err != nil {
		t.Fatalf("state file removed: %v", err)
	}
}

func TestPlanClearDataSelectiveCategories(t *testing.T) {
	eng, _, _, paths := newTestEngine(t, &fakeProvider{id: "fake"})
	ctx := context.Background()

	downloadFile := filepath.Join(paths.DownloadsDir, "a.zip")
	writeTestFile(t, downloadFile, "archive")
	quarantineFile := filepath.Join(paths.QuarantineDir, "items", "q1", "data.txt")
	writeTestFile(t, quarantineFile, "quarantined")
	workspace := t.TempDir()
	if err := eng.SetWorkspaceRoots(ctx, []string{workspace}); err != nil {
		t.Fatal(err)
	}

	plan, err := eng.PlanClearData(ctx, domain.ClearDataRequest{Categories: []string{"downloads"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Steps) != 1 {
		t.Fatalf("steps = %+v", plan.Steps)
	}
	if _, err := eng.ApplyAndWait(ctx, plan.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(downloadFile); !os.IsNotExist(err) {
		t.Fatalf("download file still exists: %v", err)
	}
	if _, err := os.Stat(quarantineFile); err != nil {
		t.Fatalf("quarantine file removed unexpectedly: %v", err)
	}
	view, err := eng.GetSettings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(view.WorkspaceRoots) != 1 {
		t.Fatalf("workspace roots changed: %+v", view.WorkspaceRoots)
	}
}

func TestPlanClearDataRejectsUnsafePaths(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(p *core.Paths)
		cats   []string
	}{
		{"downloads equals cache root", func(p *core.Paths) { p.DownloadsDir = p.CacheDir }, []string{domain.ClearDataDownloads}},
		{"tasks equals data root", func(p *core.Paths) { p.TasksDir = p.DataDir }, []string{domain.ClearDataTasks}},
		{"tasks inside managed dir", func(p *core.Paths) { p.TasksDir = filepath.Join(p.ManagedDir, "tasks") }, []string{domain.ClearDataTasks}},
		{"snapshots outside data root", func(p *core.Paths) { p.SnapshotsDir = p.Home }, []string{domain.ClearDataSnapshots}},
		{"quarantine inside config dir", func(p *core.Paths) { p.QuarantineDir = filepath.Join(p.ConfigDir, "quarantine") }, []string{domain.ClearDataQuarantine}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			eng, _, _, _ := newTestEngine(t, &fakeProvider{id: "fake"})
			paths := eng.Runtime.Paths
			tc.mutate(&paths)
			eng.Runtime.Paths = paths
			if _, err := eng.PlanClearData(context.Background(), domain.ClearDataRequest{Categories: tc.cats}); err == nil {
				t.Fatalf("expected error for %s", tc.name)
			}
		})
	}
}
