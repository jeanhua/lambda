package engine

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
	"github.com/jeanhua/lambda/internal/planner"
	"github.com/jeanhua/lambda/internal/store"
)

func TestInstallActivateDeactivateFlow(t *testing.T) {
	ctx := context.Background()
	provider := newManagedFakeProvider("fake", t)
	eng, st, fe, paths := newTestEngine(t, provider)

	plan, err := eng.PlanInstall(ctx, domain.InstallRequest{Provider: "fake", Activate: true})
	if err != nil {
		t.Fatalf("PlanInstall: %v", err)
	}
	if plan.ID == "" || plan.Operation != "install" {
		t.Fatalf("unexpected plan metadata: %+v", plan)
	}
	if len(plan.Steps) < 2 {
		t.Fatalf("expected activation step to be appended, got %d steps", len(plan.Steps))
	}
	if !plan.RequiresRestart {
		t.Fatalf("expected RequiresRestart for activation plan")
	}
	target := filepath.Join(paths.ManagedDir, "fake", "1.0.0")
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Fatalf("planning must not create target dir (err=%v)", err)
	}

	task, err := eng.ApplyAndWait(ctx, plan.ID)
	if err != nil {
		t.Fatalf("ApplyAndWait: %v", err)
	}
	if task.Status != domain.TaskSucceeded {
		t.Fatalf("task status = %s, error=%s", task.Status, task.Error)
	}
	if task.Progress != 100 || !strings.Contains(task.Message, "激活") {
		t.Fatalf("unexpected task final state: %+v", task)
	}
	if _, err := os.Stat(target); err != nil {
		t.Fatalf("target dir not created: %v", err)
	}
	if fe.count() != 1 {
		t.Fatalf("expected 1 env apply, got %d", fe.count())
	}
	update := fe.last()
	binDir := filepath.Join(target, "bin")
	if len(update.PathPrepend) != 1 || update.PathPrepend[0] != binDir {
		t.Fatalf("PathPrepend = %v", update.PathPrepend)
	}
	if update.Set["FAKE_HOME"] != target {
		t.Fatalf("env set = %v", update.Set)
	}
	if len(update.PreviousPath) != 0 || len(update.Unset) != 0 {
		t.Fatalf("unexpected previous/unset: %+v", update)
	}

	snap := st.Snapshot()
	sel, ok := snap.Selections["fake"]
	if !ok || sel.ID == "" || !sel.Selected {
		t.Fatalf("selection not persisted: %+v", snap.Selections)
	}
	if len(snap.Activation.PathPrefix) != 1 || snap.Activation.PathPrefix[0] != binDir {
		t.Fatalf("activation path prefix = %v", snap.Activation.PathPrefix)
	}
	if snap.Activation.UpdatedAt.IsZero() || snap.Activation.BackupPath == "" {
		t.Fatalf("activation metadata not saved: %+v", snap.Activation)
	}

	scan := eng.Scan(ctx)
	if len(scan.Providers) != 1 || !scan.Providers[0].Found || len(scan.Providers[0].Installations) != 1 {
		t.Fatalf("unexpected scan: %+v", scan)
	}
	inst := scan.Providers[0].Installations[0]
	if !inst.Selected || inst.Active {
		t.Fatalf("installation flags wrong: selected=%v active=%v", inst.Selected, inst.Active)
	}
	if inst.ID != sel.ID {
		t.Fatalf("selected ID mismatch: %s != %s", inst.ID, sel.ID)
	}

	// Uninstalling the active selection must be refused before the provider runs.
	if _, err := eng.PlanUninstall(ctx, "fake", inst.ID); err == nil || !strings.Contains(err.Error(), "已被 Lambda 激活") {
		t.Fatalf("expected active-uninstall refusal, got %v", err)
	}

	// Re-applying activation on the same installation is allowed.
	replan, err := eng.PlanActivate(ctx, "fake", inst.ID)
	if err != nil {
		t.Fatalf("PlanActivate again: %v", err)
	}
	if !strings.Contains(replan.Title, "重新应用") {
		t.Fatalf("unexpected reapply title: %s", replan.Title)
	}

	deact, err := eng.PlanDeactivate(ctx, "fake")
	if err != nil {
		t.Fatalf("PlanDeactivate: %v", err)
	}
	if deact.Operation != "deactivate" || !deact.RequiresRestart {
		t.Fatalf("unexpected deactivate plan: %+v", deact)
	}
	if _, err := eng.ApplyAndWait(ctx, deact.ID); err != nil {
		t.Fatalf("apply deactivate: %v", err)
	}
	if fe.count() != 2 {
		t.Fatalf("expected 2 env applies, got %d", fe.count())
	}
	u2 := fe.last()
	if len(u2.PathPrepend) != 0 {
		t.Fatalf("expected empty PathPrepend after deactivate, got %v", u2.PathPrepend)
	}
	if len(u2.PreviousPath) != 1 || u2.PreviousPath[0] != binDir {
		t.Fatalf("PreviousPath = %v", u2.PreviousPath)
	}
	if len(u2.Unset) != 1 || u2.Unset[0] != "FAKE_HOME" {
		t.Fatalf("Unset = %v", u2.Unset)
	}
	after := st.Snapshot()
	if _, ok := after.Selections["fake"]; ok {
		t.Fatalf("selection should be removed after deactivate")
	}
	if len(after.Activation.PathPrefix) != 0 {
		t.Fatalf("activation prefix should be empty: %v", after.Activation.PathPrefix)
	}
	// Deactivating again should fail cleanly.
	if _, err := eng.PlanDeactivate(ctx, "fake"); err == nil {
		t.Fatalf("expected error when deactivating an inactive provider")
	}
}

func TestManualPlanIsNotExecuted(t *testing.T) {
	ctx := context.Background()
	provider := &fakeProvider{id: "manual", name: "Manual"}
	provider.planInstallFn = func(ctx context.Context, rt *core.Runtime, req domain.InstallRequest) (*planner.Plan, error) {
		return planner.ManualPlan(domain.Plan{
			Provider:  "manual",
			Operation: "install",
			Title:     "手动安装",
		}, []string{"sudo apt-get install -y gcc"}, "需要手动执行"), nil
	}
	eng, _, fe, _ := newTestEngine(t, provider)
	plan, err := eng.PlanInstall(ctx, domain.InstallRequest{Provider: "manual"})
	if err != nil {
		t.Fatal(err)
	}
	if !plan.Manual || len(plan.Commands) != 1 {
		t.Fatalf("unexpected manual plan: %+v", plan)
	}
	if _, err := eng.Apply(ctx, plan.ID); err == nil {
		t.Fatalf("expected ErrManualAction from Apply")
	} else {
		var me planner.ErrManualAction
		if !errors.As(err, &me) || len(me.Commands) != 1 {
			t.Fatalf("expected ErrManualAction, got %T %v", err, err)
		}
	}
	if fe.count() != 0 {
		t.Fatalf("manual plan must not apply env changes")
	}
}

func TestTaskCancelAndEvents(t *testing.T) {
	ctx := context.Background()
	provider := &fakeProvider{id: "slow", name: "Slow"}
	provider.planInstallFn = func(ctx context.Context, rt *core.Runtime, req domain.InstallRequest) (*planner.Plan, error) {
		return planner.New(domain.Plan{
			Provider: "slow", Operation: "install", Title: "慢任务",
		}, func(ctx context.Context, rep planner.Reporter) (domain.PlanResult, error) {
			rep.Progress(10, "准备中")
			rep.Log("info", "等待取消")
			<-ctx.Done()
			return domain.PlanResult{}, ctx.Err()
		}), nil
	}
	eng, _, _, paths := newTestEngine(t, provider)
	plan, err := eng.PlanInstall(ctx, domain.InstallRequest{Provider: "slow"})
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var events []domain.TaskEvent
	eng.OnTaskEvent(func(ev domain.TaskEvent) {
		mu.Lock()
		events = append(events, ev)
		mu.Unlock()
	})
	task, err := eng.Apply(ctx, plan.ID)
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if !eng.Tasks.Cancel(task.ID) {
		t.Fatalf("Cancel returned false")
	}
	final, err := eng.Tasks.Wait(ctx, task.ID)
	if err != nil {
		t.Fatalf("Wait: %v", err)
	}
	if final.Status != domain.TaskCanceled {
		t.Fatalf("status = %s, want canceled (error=%s)", final.Status, final.Error)
	}
	detail, err := eng.Tasks.Get(task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(detail.Logs) == 0 {
		t.Fatalf("expected logs to be persisted")
	}
	if _, err := os.Stat(filepath.Join(paths.TasksDir, task.ID+".json")); err != nil {
		t.Fatalf("task file not persisted: %v", err)
	}
	// Give the final status event a moment to be emitted, then ensure it exists.
	deadline := time.Now().Add(time.Second)
	for {
		mu.Lock()
		var sawCanceled bool
		for _, ev := range events {
			if ev.Type == "status" && ev.Task.Status == domain.TaskCanceled {
				sawCanceled = true
			}
		}
		mu.Unlock()
		if sawCanceled || time.Now().After(deadline) {
			if !sawCanceled {
				t.Fatalf("expected canceled status event, got %+v", events)
			}
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	// Persisted task list should include the task even from a fresh manager.
	reloaded := NewTaskManager(paths.TasksDir, nil)
	list := reloaded.List()
	if len(list) != 1 || list[0].ID != task.ID {
		t.Fatalf("reloaded tasks = %+v", list)
	}
}

func TestTaskPlanPersistsAcrossRestartAsReadOnly(t *testing.T) {
	ctx := context.Background()
	provider := newManagedFakeProvider("fake", t)
	eng, _, _, paths := newTestEngine(t, provider)
	plan, err := eng.PlanInstall(ctx, domain.InstallRequest{Provider: "fake"})
	if err != nil {
		t.Fatalf("PlanInstall: %v", err)
	}
	if _, err := eng.ApplyAndWait(ctx, plan.ID); err != nil {
		t.Fatalf("ApplyAndWait: %v", err)
	}

	// Simulate an app restart: the in-memory plan table starts empty but the
	// persisted task history and its plan snapshot remain on disk.
	st2, err := store.Open(paths.StateFile)
	if err != nil {
		t.Fatal(err)
	}
	reg := core.NewRegistry()
	reg.MustRegister(provider)
	rt := core.NewRuntime(paths, core.NoopExecutor{}, nil, "0.1.0-test")
	eng2 := New(reg, st2, rt, store.NewSnapshotStore(filepath.Join(paths.SnapshotsDir, "config")), &fakeEnv{})

	reloaded, err := eng2.GetPlan(ctx, plan.ID)
	if err != nil {
		t.Fatalf("GetPlan after restart: %v", err)
	}
	if reloaded.ID != plan.ID || reloaded.Title != plan.Title || len(reloaded.Steps) != len(plan.Steps) {
		t.Fatalf("reloaded plan = %+v, want %+v", reloaded, plan)
	}
	if !reloaded.ReadOnly {
		t.Fatalf("reloaded historical plan must be read-only")
	}
	if _, err := eng2.Apply(ctx, plan.ID); err == nil {
		t.Fatalf("historical plan must not be applicable after restart")
	}
	if _, err := eng2.GetPlan(ctx, "../"+plan.ID); err == nil {
		t.Fatalf("invalid plan id must be rejected")
	}
	if _, err := eng2.Tasks.LoadPlan("..\\escape"); err == nil {
		t.Fatalf("plan id with path separators must be rejected")
	}
}

func TestActivationConflictDetection(t *testing.T) {
	ctx := context.Background()
	provider := newManagedFakeProvider("fake", t)
	eng, st, fe, _ := newTestEngine(t, provider)
	installPlan, err := eng.PlanInstall(ctx, domain.InstallRequest{Provider: "fake"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := eng.ApplyAndWait(ctx, installPlan.ID); err != nil {
		t.Fatal(err)
	}
	det, err := eng.ScanProvider(ctx, "fake")
	if err != nil || len(det.Installations) != 1 {
		t.Fatalf("scan provider: %v, %+v", err, det)
	}
	actPlan, err := eng.PlanActivate(ctx, "fake", det.Installations[0].ID)
	if err != nil {
		t.Fatalf("PlanActivate: %v", err)
	}
	// Mutate activation state behind the plan's back.
	if err := st.Mutate(func(s *store.State) error {
		s.Activation.PathPrefix = []string{"/something/changed"}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	_, err = eng.ApplyAndWait(ctx, actPlan.ID)
	if err == nil || !strings.Contains(err.Error(), "已发生变化") {
		t.Fatalf("expected conflict error, got %v", err)
	}
	if fe.count() != 0 {
		t.Fatalf("env must not be applied on conflict")
	}
}

func TestDoctorFindingsAndProviderPanic(t *testing.T) {
	ctx := context.Background()
	provider := newManagedFakeProvider("fake", t)
	provider.diagnoseFn = func(ctx context.Context, rt *core.Runtime, det domain.Detection) ([]domain.Finding, error) {
		return []domain.Finding{{Severity: "warning", Title: "模拟诊断", Detail: "详情"}}, nil
	}
	eng, st, _, _ := newTestEngine(t, provider)
	plan, err := eng.PlanInstall(ctx, domain.InstallRequest{Provider: "fake", Activate: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := eng.ApplyAndWait(ctx, plan.ID); err != nil {
		t.Fatal(err)
	}
	report, err := eng.Doctor(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var hasDiagnose, hasNotOnPath bool
	for _, f := range report.Findings {
		if f.Title == "模拟诊断" && f.Provider == "fake" {
			hasDiagnose = true
		}
		if f.ID == "selection-not-on-path-fake" {
			hasNotOnPath = true
		}
	}
	if !hasDiagnose || !hasNotOnPath {
		t.Fatalf("missing expected findings: %s", mustJSON(t, report))
	}
	if report.Summary.Errors != 0 || report.Summary.Warnings < 1 || report.Summary.Infos < 1 {
		t.Fatalf("unexpected summary: %+v", report.Summary)
	}

	// Inject a missing selection and an invalid workspace root.
	if err := st.Mutate(func(s *store.State) error {
		s.Selections["fake"] = domain.Installation{ID: "fake:missing", Provider: "fake", Path: "/gone", Version: "0.0.0"}
		s.Settings.WorkspaceRoots = []string{filepath.Join(t.TempDir(), "not-there")}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	report2, err := eng.Doctor(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var hasMissing, hasWorkspace bool
	for _, f := range report2.Findings {
		if f.ID == "selection-missing-fake" {
			hasMissing = true
		}
		if strings.Contains(f.ID, "workspace-") && f.Title == "工作区目录不可用" {
			hasWorkspace = true
		}
	}
	if !hasMissing || !hasWorkspace {
		t.Fatalf("missing doctor findings: %s", mustJSON(t, report2))
	}

	// A panicking provider must not crash Scan or Doctor.
	panicking := &fakeProvider{id: "boom", name: "Boom"}
	panicking.detectFn = func(ctx context.Context, rt *core.Runtime) (domain.Detection, error) {
		panic("kaboom")
	}
	eng2, _, _, _ := newTestEngine(t, panicking)
	scan := eng2.Scan(ctx)
	if len(scan.Providers) != 1 || !strings.Contains(scan.Providers[0].Error, "内部错误") {
		t.Fatalf("panic not captured: %+v", scan.Providers)
	}
	rep3, err := eng2.Doctor(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if rep3.Summary.Errors != 1 {
		t.Fatalf("expected 1 error finding from panicking provider: %+v", rep3)
	}
}
