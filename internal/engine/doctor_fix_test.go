package engine

import (
	"context"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"unicode/utf16"

	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
	"github.com/jeanhua/lambda/internal/planner"
	"github.com/jeanhua/lambda/internal/store"
)

func TestPlanDoctorFixOneClickEnvAndWorkspace(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	binDir := filepath.Join(root, "gopath", "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	missingRoot := filepath.Join(root, "missing-workspace")
	provider := &fakeProvider{id: "fake", name: "Fake"}
	provider.diagnoseFn = func(ctx context.Context, rt *core.Runtime, det domain.Detection) ([]domain.Finding, error) {
		findings := []domain.Finding{}
		pathValue := rt.Getenv("PATH")
		if !strings.Contains(strings.ToLower(pathValue), strings.ToLower(binDir)) {
			findings = append(findings, domain.Finding{
				ID:         "fake.path",
				Severity:   "warning",
				Provider:   "fake",
				Title:      "bin 未加入 PATH",
				Suggestion: "加入 PATH",
				Fix: &domain.FindingFix{
					Label:     "加入 PATH",
					Summary:   "将 bin 目录加入用户 PATH",
					Automatic: true,
					Kind:      domain.FixKindEnv,
					Risk:      "low",
					PathAdd:   []string{binDir},
					EnvSet:    map[string]string{"FAKE_DOCTOR_KEY": "enabled"},
				},
			})
		}
		findings = append(findings, domain.Finding{
			ID:         "fake.manual",
			Severity:   "info",
			Provider:   "fake",
			Title:      "需要手动处理",
			Suggestion: "执行命令",
			Fix: &domain.FindingFix{
				Label:     "查看命令",
				Summary:   "手动执行安装命令",
				Automatic: false,
				Kind:      domain.FixKindManual,
				Commands:  []string{"echo install-tool"},
			},
		})
		return findings, nil
	}
	eng, st, fe, paths := newTestEngine(t, provider)
	if err := st.Mutate(func(s *store.State) error {
		s.Settings.WorkspaceRoots = []string{missingRoot}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// A single-finding plan must stay unapplied until the user confirms.
	single, err := eng.PlanDoctorFix(ctx, []string{"fake.path"})
	if err != nil {
		t.Fatalf("PlanDoctorFix single: %v", err)
	}
	if single.Operation != "doctor.optimize" || single.Title != "优化：bin 未加入 PATH" {
		t.Fatalf("unexpected single plan: %+v", single)
	}
	if !single.RequiresRestart || len(single.Steps) == 0 {
		t.Fatalf("single plan missing steps/restart flag: %+v", single)
	}
	if fe.count() != 0 {
		t.Fatalf("planning must not touch the environment")
	}

	manualPlan, err := eng.PlanDoctorFix(ctx, []string{"fake.manual"})
	if err != nil {
		t.Fatalf("PlanDoctorFix manual: %v", err)
	}
	if !manualPlan.Manual || len(manualPlan.Commands) != 1 || manualPlan.Commands[0] != "echo install-tool" {
		t.Fatalf("unexpected manual plan: %+v", manualPlan)
	}
	if _, err := eng.Apply(ctx, manualPlan.ID); err == nil {
		t.Fatalf("manual doctor plan must not execute")
	} else {
		var me planner.ErrManualAction
		if !errors.As(err, &me) {
			t.Fatalf("expected ErrManualAction, got %T %v", err, err)
		}
	}

	// One-click selects every automatic fix (env + workspace) and skips manual.
	all, err := eng.PlanDoctorFix(ctx, nil)
	if err != nil {
		t.Fatalf("PlanDoctorFix one-click: %v", err)
	}
	if all.Manual {
		t.Fatalf("one-click plan must be executable: %+v", all)
	}
	if !strings.Contains(all.Title, "2 项诊断问题") {
		t.Fatalf("one-click title = %q", all.Title)
	}
	if len(all.Warnings) == 0 {
		t.Fatalf("expected warnings about restart/workspace")
	}
	task, err := eng.ApplyAndWait(ctx, all.ID)
	if err != nil {
		t.Fatalf("ApplyAndWait: %v", err)
	}
	if task.Status != domain.TaskSucceeded || !strings.Contains(task.Message, "2 项诊断优化") {
		t.Fatalf("unexpected task: %+v", task)
	}
	if fe.count() != 1 {
		t.Fatalf("expected 1 env apply, got %d", fe.count())
	}
	update := fe.last()
	if len(update.PathPrepend) != 1 || update.PathPrepend[0] != binDir {
		t.Fatalf("PathPrepend = %v", update.PathPrepend)
	}
	if update.Set["FAKE_DOCTOR_KEY"] != "enabled" {
		t.Fatalf("Set = %v", update.Set)
	}
	if len(update.Unset) != 0 {
		t.Fatalf("Unset = %v", update.Unset)
	}
	snap := st.Snapshot()
	if len(snap.Settings.WorkspaceRoots) != 0 {
		t.Fatalf("workspace roots should be removed: %v", snap.Settings.WorkspaceRoots)
	}
	if len(snap.Activation.ExtraPath) != 1 || snap.Activation.ExtraPath[0] != binDir {
		t.Fatalf("ExtraPath = %v", snap.Activation.ExtraPath)
	}
	if snap.Activation.ExtraEnv["FAKE_DOCTOR_KEY"] != "enabled" {
		t.Fatalf("ExtraEnv = %v", snap.Activation.ExtraEnv)
	}
	if got := eng.Runtime.Getenv("FAKE_DOCTOR_KEY"); got != "enabled" {
		t.Fatalf("runtime overlay not refreshed: %q", got)
	}
	pathValue := eng.Runtime.Getenv("PATH")
	if !strings.Contains(strings.ToLower(pathValue), strings.ToLower(binDir)) {
		t.Fatalf("runtime PATH not refreshed: %q", pathValue)
	}
	if _, err := os.Stat(filepath.Join(paths.DataDir, "env-backups")); err != nil {
		t.Fatalf("env backup dir missing: %v", err)
	}

	// After applying, the env and workspace findings disappear; manual remains.
	report, err := eng.Doctor(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range report.Findings {
		if f.ID == "fake.path" {
			t.Fatalf("path finding should be resolved after apply: %+v", f)
		}
		if strings.HasPrefix(f.ID, "workspace-") {
			t.Fatalf("workspace finding should be resolved after apply: %+v", f)
		}
	}
}

func TestEngineRestartRestoresDoctorEnvironmentOverlay(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	binDir := filepath.Join(root, "gopath", "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	provider := &fakeProvider{id: "fake", name: "Fake"}
	provider.diagnoseFn = func(ctx context.Context, rt *core.Runtime, det domain.Detection) ([]domain.Finding, error) {
		if strings.Contains(strings.ToLower(rt.Getenv("PATH")), strings.ToLower(binDir)) {
			return nil, nil
		}
		return []domain.Finding{{
			ID:         "fake.path",
			Severity:   "warning",
			Provider:   "fake",
			Title:      "bin 未加入 PATH",
			Suggestion: "加入 PATH",
			Fix: &domain.FindingFix{
				Label:     "加入 PATH",
				Summary:   "将 bin 目录加入用户 PATH",
				Automatic: true,
				Kind:      domain.FixKindEnv,
				Risk:      "low",
				PathAdd:   []string{binDir},
				EnvSet:    map[string]string{"FAKE_DOCTOR_KEY": "enabled"},
			},
		}}, nil
	}
	eng, _, _, paths := newTestEngine(t, provider)
	plan, err := eng.PlanDoctorFix(ctx, []string{"fake.path"})
	if err != nil {
		t.Fatalf("PlanDoctorFix: %v", err)
	}
	if _, err := eng.ApplyAndWait(ctx, plan.ID); err != nil {
		t.Fatalf("ApplyAndWait: %v", err)
	}

	// Simulate restarting Lambda with a stale inherited PATH and OS env that
	// do not yet contain the values persisted in state.json.
	baseDir := filepath.Join(root, "base-bin")
	t.Setenv("PATH", baseDir)
	t.Setenv("FAKE_DOCTOR_KEY", "")
	st2, err := store.Open(paths.StateFile)
	if err != nil {
		t.Fatal(err)
	}
	reg := core.NewRegistry()
	reg.MustRegister(provider)
	rt := core.NewRuntime(paths, core.NoopExecutor{}, nil, "0.1.0-test")
	eng2 := New(reg, st2, rt, store.NewSnapshotStore(filepath.Join(paths.SnapshotsDir, "config")), &fakeEnv{})

	pathValue := rt.Getenv("PATH")
	if !strings.Contains(strings.ToLower(pathValue), strings.ToLower(binDir)) {
		t.Fatalf("startup overlay missing managed PATH entry: %q", pathValue)
	}
	if got := rt.Getenv("FAKE_DOCTOR_KEY"); got != "enabled" {
		t.Fatalf("startup overlay FAKE_DOCTOR_KEY = %q, want enabled", got)
	}
	report, err := eng2.Doctor(ctx)
	if err != nil {
		t.Fatalf("Doctor: %v", err)
	}
	for _, f := range report.Findings {
		if f.ID == "fake.path" {
			t.Fatalf("finding should be resolved after restart: %+v", f)
		}
	}
	if _, err := eng2.PlanDoctorFix(ctx, []string{"fake.path"}); err == nil || !strings.Contains(err.Error(), "已过期或不存在") {
		t.Fatalf("stale finding plan error = %v, want expired warning", err)
	}
}

func TestNewRestoresSelectionAndExtraActivationOverlay(t *testing.T) {
	t.Setenv("OLD_BAD_KEY", "stale-value")
	root := t.TempDir()
	baseDir := filepath.Join(root, "base-bin")
	managedDir := filepath.Join(root, "selected", "bin")
	staleDir := filepath.Join(root, "old-selected", "bin")
	target := filepath.Join(root, "selected")
	t.Setenv("PATH", strings.Join([]string{staleDir, baseDir}, string(os.PathListSeparator)))

	paths := testPaths(t)
	st, err := store.Open(paths.StateFile)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Mutate(func(s *store.State) error {
		s.Selections = map[string]domain.Installation{
			"fake": {
				ID:       "fake-1",
				Provider: "fake",
				Name:     "Fake",
				Path:     target,
				Activation: &domain.Activation{
					PathDirs: []string{managedDir},
					Env:      map[string]string{"FAKE_HOME": target},
				},
			},
		}
		s.Activation = store.ActivationState{
			PathPrefix: []string{staleDir},
			Env:        map[string]string{"OLD_BAD_KEY": "old", "FAKE_HOME": target},
			ExtraPath:  []string{},
			ExtraEnv:   map[string]string{},
		}
		s.EnvOverrides = map[string]string{"FAKE_HOME": "user-override"}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	reg := core.NewRegistry()
	rt := core.NewRuntime(paths, core.NoopExecutor{}, nil, "0.1.0-test")
	New(reg, st, rt, store.NewSnapshotStore(filepath.Join(paths.SnapshotsDir, "config")), &fakeEnv{})

	parts := filepath.SplitList(rt.Getenv("PATH"))
	if len(parts) != 3 || parts[0] != managedDir || parts[1] != staleDir || parts[2] != baseDir {
		t.Fatalf("startup PATH = %v, want [%s %s %s]", parts, managedDir, staleDir, baseDir)
	}
	if got := rt.Getenv("OLD_BAD_KEY"); got != "" {
		t.Fatalf("startup overlay OLD_BAD_KEY = %q, want masked", got)
	}
	if got := rt.Getenv("FAKE_HOME"); got != "user-override" {
		t.Fatalf("startup overlay FAKE_HOME = %q, want user override", got)
	}
	sel, ok := rt.Selected("fake")
	if !ok || sel.ID != "fake-1" {
		t.Fatalf("startup selection = %+v, ok=%v", sel, ok)
	}
}

func TestPlanDoctorFixUnsetDeactivateAndRuntimeMask(t *testing.T) {
	ctx := context.Background()
	t.Setenv("OLD_BAD_KEY", "stale")
	provider := &fakeProvider{id: "fake", name: "Fake"}
	provider.diagnoseFn = func(ctx context.Context, rt *core.Runtime, det domain.Detection) ([]domain.Finding, error) {
		if strings.TrimSpace(rt.Getenv("OLD_BAD_KEY")) == "" {
			return nil, nil
		}
		return []domain.Finding{{
			ID:       "fake.old-bad",
			Severity: "warning",
			Provider: "fake",
			Title:    "无效环境变量",
			Fix: &domain.FindingFix{
				Label:     "移除无效变量",
				Summary:   "移除 OLD_BAD_KEY",
				Automatic: true,
				Kind:      domain.FixKindEnv,
				Risk:      "medium",
				EnvUnset:  []string{"OLD_BAD_KEY"},
			},
		}}, nil
	}
	eng, st, fe, _ := newTestEngine(t, provider)
	if err := st.Mutate(func(s *store.State) error {
		s.Selections["fake"] = domain.Installation{ID: "fake:gone", Provider: "fake", Path: "/gone", Version: "1.0"}
		s.Activation.Env = map[string]string{"FAKE_HOME": "/gone"}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if got := eng.Runtime.Getenv("OLD_BAD_KEY"); got != "stale" {
		t.Fatalf("runtime base env = %q", got)
	}
	plan, err := eng.PlanDoctorFix(ctx, nil)
	if err != nil {
		t.Fatalf("PlanDoctorFix: %v", err)
	}
	if !strings.Contains(plan.Title, "2 项诊断问题") {
		t.Fatalf("expected deactivate + env unset, got %q (%s)", plan.Title, mustJSON(t, plan))
	}
	if _, err := eng.ApplyAndWait(ctx, plan.ID); err != nil {
		t.Fatalf("ApplyAndWait: %v", err)
	}
	if fe.count() != 1 {
		t.Fatalf("expected 1 env apply, got %d", fe.count())
	}
	update := fe.last()
	wantUnset := map[string]bool{"OLD_BAD_KEY": true, "FAKE_HOME": true}
	if len(update.Unset) != len(wantUnset) {
		t.Fatalf("Unset = %v", update.Unset)
	}
	for _, k := range update.Unset {
		if !wantUnset[k] {
			t.Fatalf("unexpected unset key %q in %v", k, update.Unset)
		}
	}
	if len(update.Set) != 0 || len(update.PathPrepend) != 0 {
		t.Fatalf("unexpected set/path after deactivate: %+v", update)
	}
	snap := st.Snapshot()
	if _, ok := snap.Selections["fake"]; ok {
		t.Fatalf("stale selection should be removed")
	}
	if len(snap.Activation.Env) != 0 || len(snap.Activation.ExtraEnv) != 0 {
		t.Fatalf("activation env not cleared: %+v", snap.Activation)
	}
	if got := eng.Runtime.Getenv("OLD_BAD_KEY"); got != "" {
		t.Fatalf("runtime mask failed: OLD_BAD_KEY=%q", got)
	}
	report, err := eng.Doctor(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range report.Findings {
		if f.ID == "fake.old-bad" || f.ID == "selection-missing-fake" {
			t.Fatalf("finding should be resolved: %+v", f)
		}
	}
}

func TestPlanDoctorFixActivateSelectionMissingFromPath(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	binDir := filepath.Join(root, "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(binDir, "fake")
	if err := os.WriteFile(exe, []byte("fake"), 0o755); err != nil {
		t.Fatal(err)
	}
	id := core.InstallationID("fake", core.CanonicalPath(root))
	inst := domain.Installation{
		ID:         id,
		Provider:   "fake",
		Name:       "Fake",
		Version:    "2.0.0",
		Path:       root,
		Executable: exe,
		Source:     "managed",
		Managed:    true,
		Activation: &domain.Activation{PathDirs: []string{binDir}, Env: map[string]string{"FAKE_HOME": root}},
	}
	provider := &fakeProvider{id: "fake", name: "Fake"}
	provider.detectFn = func(ctx context.Context, rt *core.Runtime) (domain.Detection, error) {
		return domain.Detection{
			Provider:      "fake",
			Found:         true,
			Installations: []domain.Installation{inst},
		}, nil
	}
	eng, st, fe, _ := newTestEngine(t, provider)
	if err := st.Mutate(func(s *store.State) error {
		s.Selections["fake"] = inst
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	// The runtime initially has no selection overlay; reload the state passed
	// to Runtime by constructing a fresh engine is unnecessary because
	// finalizeDetection overlays selected flags, and Doctor only needs state.
	report, err := eng.Doctor(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var finding *domain.Finding
	for i := range report.Findings {
		if report.Findings[i].ID == "selection-not-on-path-fake" {
			finding = &report.Findings[i]
		}
	}
	if finding == nil || finding.Fix == nil || finding.Fix.Kind != domain.FixKindActivate {
		t.Fatalf("missing activate fix: %s", mustJSON(t, report))
	}
	plan, err := eng.PlanDoctorFix(ctx, []string{"selection-not-on-path-fake"})
	if err != nil {
		t.Fatalf("PlanDoctorFix: %v", err)
	}
	if _, err := eng.ApplyAndWait(ctx, plan.ID); err != nil {
		t.Fatalf("ApplyAndWait: %v", err)
	}
	if fe.count() != 1 {
		t.Fatalf("expected env apply, got %d", fe.count())
	}
	update := fe.last()
	if len(update.PathPrepend) != 1 || update.PathPrepend[0] != binDir {
		t.Fatalf("PathPrepend = %v", update.PathPrepend)
	}
	if update.Set["FAKE_HOME"] != root {
		t.Fatalf("Set = %v", update.Set)
	}
	snap := st.Snapshot()
	sel, ok := snap.Selections["fake"]
	if !ok || sel.Activation == nil || len(sel.Activation.PathDirs) != 1 {
		t.Fatalf("selection not persisted with activation: %+v", snap.Selections)
	}
	cur, ok := eng.Runtime.Selected("fake")
	if !ok || cur.ID != id {
		t.Fatalf("runtime selection not updated: %+v ok=%v", cur, ok)
	}
}

func TestPlanDoctorFixEnvConflictWithSelection(t *testing.T) {
	ctx := context.Background()
	provider := newManagedFakeProvider("fake", t)
	provider.diagnoseFn = func(ctx context.Context, rt *core.Runtime, det domain.Detection) ([]domain.Finding, error) {
		return []domain.Finding{{
			ID:       "fake.conflict",
			Severity: "warning",
			Provider: "fake",
			Title:    "环境变量冲突",
			Fix: &domain.FindingFix{
				Label:     "设置 FAKE_HOME",
				Automatic: true,
				Kind:      domain.FixKindEnv,
				EnvSet:    map[string]string{"FAKE_HOME": "/different"},
			},
		}}, nil
	}
	eng, _, _, _ := newTestEngine(t, provider)
	installPlan, err := eng.PlanInstall(ctx, domain.InstallRequest{Provider: "fake", Activate: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := eng.ApplyAndWait(ctx, installPlan.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.PlanDoctorFix(ctx, []string{"fake.conflict"}); err == nil || !strings.Contains(err.Error(), "由已激活的工具链") {
		t.Fatalf("expected selection env conflict, got %v", err)
	}
	// One-click skips the conflicting fix instead of failing outright.
	oneClick, err := eng.PlanDoctorFix(ctx, nil)
	if err != nil {
		t.Fatalf("one-click should skip conflicting fix: %v", err)
	}
	if !strings.Contains(strings.Join(oneClick.Warnings, "\n"), "跳过") {
		t.Fatalf("expected conflict skip warning, got %v", oneClick.Warnings)
	}
	if strings.Contains(mustJSON(t, oneClick.Steps), "/different") {
		t.Fatalf("conflicting env fix must not appear in steps: %s", mustJSON(t, oneClick.Steps))
	}
}

func TestPlanDoctorFixMsvcEnvCapture(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("MSVC 环境修复仅在 Windows 上可用")
	}
	ctx := context.Background()
	root := t.TempDir()
	vcvars := filepath.Join(root, "vcvars64.bat")
	if err := os.WriteFile(vcvars, []byte("@echo off\r\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	provider := &fakeProvider{id: "cpp", name: "C++"}
	provider.diagnoseFn = func(ctx context.Context, rt *core.Runtime, det domain.Detection) ([]domain.Finding, error) {
		return []domain.Finding{{
			ID:       "cpp.msvc-dev-prompt",
			Severity: "info",
			Provider: "cpp",
			Title:    "cl.exe 未在 PATH 中",
			Fix: &domain.FindingFix{
				Label:     "配置 MSVC 环境",
				Summary:   "写入 MSVC 环境变量",
				Automatic: true,
				Kind:      domain.FixKindMsvcEnv,
				Risk:      "low",
				Vcvars:    vcvars,
			},
		}}, nil
	}
	eng, st, fe, _ := newTestEngine(t, provider)
	captured := `C:\Windows\System32;C:\tools`
	finalPath := `C:\VS\bin;C:\Windows\System32;C:\tools;C:\Windows\Kits\bin`
	script := strings.Join([]string{
		"__VSCMD_PREINIT_PATH=" + captured,
		"Path=" + finalPath,
		"INCLUDE=C:\\VS\\include;C:\\Kits\\include",
		"LIB=C:\\VS\\lib",
		"LIBPATH=C:\\VS\\libpath",
		"Platform=x64",
		"SECRET_TOKEN=must-not-persist",
		"USERNAME=alice",
	}, "\r\n")
	var gotReq core.ExecRequest
	runs := 0
	eng.Runtime.Exec = scriptedExecutor{run: func(ctx context.Context, req core.ExecRequest) (core.ExecResult, error) {
		runs++
		gotReq = req
		return core.ExecResult{Stdout: utf16LE(script)}, nil
	}}

	plan, err := eng.PlanDoctorFix(ctx, nil)
	if err != nil {
		t.Fatalf("PlanDoctorFix: %v", err)
	}
	if runs != 1 {
		t.Fatalf("expected one vcvars capture run, got %d", runs)
	}
	if gotReq.Command != "cmd.exe" || !strings.Contains(gotReq.RawCommandLine, `/u /d /s /c "call "`) ||
		!strings.Contains(gotReq.RawCommandLine, vcvars) {
		t.Fatalf("unexpected capture request: %+v", gotReq)
	}
	if len(plan.Steps) < 3 {
		t.Fatalf("expected MSVC detail steps, got %s", mustJSON(t, plan.Steps))
	}
	if _, err := eng.ApplyAndWait(ctx, plan.ID); err != nil {
		t.Fatalf("ApplyAndWait: %v", err)
	}
	if fe.count() != 1 {
		t.Fatalf("expected env apply, got %d", fe.count())
	}
	update := fe.last()
	if update.Set["INCLUDE"] != `C:\VS\include;C:\Kits\include` || update.Set["LIB"] != `C:\VS\lib` ||
		update.Set["LIBPATH"] != `C:\VS\libpath` || update.Set["Platform"] != "x64" {
		t.Fatalf("MSVC env not captured: %v", update.Set)
	}
	if _, leaked := update.Set["SECRET_TOKEN"]; leaked {
		t.Fatalf("non-whitelisted variable leaked into user env: %v", update.Set)
	}
	if len(update.PathPrepend) != 2 || update.PathPrepend[0] != `C:\VS\bin` || update.PathPrepend[1] != `C:\Windows\Kits\bin` {
		t.Fatalf("MSVC PATH dirs = %v", update.PathPrepend)
	}
	snap := st.Snapshot()
	if snap.Activation.ExtraEnv["INCLUDE"] == "" {
		t.Fatalf("ExtraEnv missing INCLUDE: %+v", snap.Activation.ExtraEnv)
	}
	if got := eng.Runtime.Getenv("INCLUDE"); got != `C:\VS\include;C:\Kits\include` {
		t.Fatalf("runtime overlay INCLUDE = %q", got)
	}
}

func TestPlanDoctorFixLenientSkipsBrokenMsvc(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	binDir := filepath.Join(root, "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	provider := &fakeProvider{id: "cpp", name: "C++"}
	provider.diagnoseFn = func(ctx context.Context, rt *core.Runtime, det domain.Detection) ([]domain.Finding, error) {
		return []domain.Finding{
			{
				ID:       "cpp.msvc-dev-prompt",
				Severity: "info",
				Provider: "cpp",
				Title:    "cl.exe 未在 PATH 中",
				Fix: &domain.FindingFix{
					Label:     "配置 MSVC 环境",
					Automatic: true,
					Kind:      domain.FixKindMsvcEnv,
					Vcvars:    filepath.Join(root, "missing-vcvars.bat"),
				},
			},
			{
				ID:       "cpp.extra",
				Severity: "warning",
				Provider: "cpp",
				Title:    "加入自定义目录",
				Fix: &domain.FindingFix{
					Label:     "加入 PATH",
					Automatic: true,
					Kind:      domain.FixKindEnv,
					PathAdd:   []string{binDir},
				},
			},
		}, nil
	}
	eng, _, fe, _ := newTestEngine(t, provider)
	if _, err := eng.PlanDoctorFix(ctx, []string{"cpp.msvc-dev-prompt"}); err == nil {
		t.Fatalf("explicit MSVC fix should fail when vcvars is missing")
	}
	plan, err := eng.PlanDoctorFix(ctx, nil)
	if err != nil {
		t.Fatalf("one-click should skip broken MSVC fix: %v", err)
	}
	joined := strings.Join(plan.Warnings, "\n")
	if !strings.Contains(joined, "跳过") || !strings.Contains(joined, "配置 MSVC 环境") {
		t.Fatalf("expected skip warning, got %v", plan.Warnings)
	}
	if _, err := eng.ApplyAndWait(ctx, plan.ID); err != nil {
		t.Fatalf("ApplyAndWait: %v", err)
	}
	if fe.count() != 1 {
		t.Fatalf("expected remaining env fix to apply, got %d", fe.count())
	}
	if update := fe.last(); len(update.PathPrepend) != 1 || update.PathPrepend[0] != binDir {
		t.Fatalf("PathPrepend = %v", update.PathPrepend)
	}
}

func TestPlanDoctorFixStaleStateConflict(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	binDir := filepath.Join(root, "bin")
	provider := &fakeProvider{id: "fake", name: "Fake"}
	provider.diagnoseFn = func(ctx context.Context, rt *core.Runtime, det domain.Detection) ([]domain.Finding, error) {
		return []domain.Finding{{
			ID:       "fake.path",
			Severity: "warning",
			Provider: "fake",
			Title:    "加入 PATH",
			Fix: &domain.FindingFix{
				Label:     "加入 PATH",
				Automatic: true,
				Kind:      domain.FixKindEnv,
				PathAdd:   []string{binDir},
			},
		}}, nil
	}
	eng, st, fe, _ := newTestEngine(t, provider)
	plan, err := eng.PlanDoctorFix(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Mutate(func(s *store.State) error {
		s.Activation.ExtraPath = []string{"/other"}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.ApplyAndWait(ctx, plan.ID); err == nil || !strings.Contains(err.Error(), "已发生变化") {
		t.Fatalf("expected stale plan error, got %v", err)
	}
	if fe.count() != 0 {
		t.Fatalf("stale plan must not apply env changes")
	}
}

func TestParseMSVCEnvironmentFallbacks(t *testing.T) {
	if _, err := parseMSVCEnvironment("NO_PATH_HERE=1\r\n", ""); err == nil {
		t.Fatalf("expected error when PATH is missing")
	}
	plain := strings.Join([]string{
		`__VSCMD_PREINIT_PATH=C:\tools`,
		`PATH=C:\opt\vs\bin;C:\tools`,
		`INCLUDE=C:\opt\vs\include`,
	}, "\n")
	cap, err := parseMSVCEnvironment(plain, "")
	if err != nil {
		t.Fatalf("parse plain UTF-8 output: %v", err)
	}
	if cap.Env["INCLUDE"] != `C:\opt\vs\include` {
		t.Fatalf("Env = %v", cap.Env)
	}
	if len(cap.PathDirs) != 1 || cap.PathDirs[0] != `C:\opt\vs\bin` {
		t.Fatalf("PathDirs = %v", cap.PathDirs)
	}
}

type scriptedExecutor struct {
	run func(ctx context.Context, req core.ExecRequest) (core.ExecResult, error)
}

func (s scriptedExecutor) LookPath(file string) (string, error) { return file, nil }

func (s scriptedExecutor) Run(ctx context.Context, req core.ExecRequest) (core.ExecResult, error) {
	return s.run(ctx, req)
}

func utf16LE(s string) string {
	u := utf16.Encode([]rune(s))
	b := make([]byte, len(u)*2)
	for i, v := range u {
		binary.LittleEndian.PutUint16(b[2*i:], v)
	}
	return string(b)
}
