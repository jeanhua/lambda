package engine

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jeanhua/lambda/internal/config"
	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
	"github.com/jeanhua/lambda/internal/store"
)

func TestPlanSetUserEnvLifecycle(t *testing.T) {
	ctx := context.Background()
	paths := testPaths(t)
	rt := core.NewRuntime(paths, core.NoopExecutor{}, nil, "test")
	eng, st, fe := newEngineWithRuntime(t, paths, rt)

	cargo := filepath.Join(t.TempDir(), "cargo-home")
	plan, err := eng.PlanSetUserEnv(ctx, domain.UserEnvSetRequest{Key: "CARGO_HOME", Value: cargo, Reason: "测试配置"})
	if err != nil {
		t.Fatalf("PlanSetUserEnv: %v", err)
	}
	if plan.Operation != "env.set" || !plan.RequiresRestart {
		t.Fatalf("plan metadata = %+v", plan)
	}
	if len(plan.Steps) != 1 || plan.Steps[0].Kind != "env" {
		t.Fatalf("plan steps = %+v", plan.Steps)
	}
	if fe.count() != 0 || len(st.Snapshot().Activation.ExtraEnv) != 0 {
		t.Fatalf("planning must not write env vars")
	}
	task, err := eng.ApplyAndWait(ctx, plan.ID)
	if err != nil || task.Status != domain.TaskSucceeded {
		t.Fatalf("apply plan task=%+v err=%v", task, err)
	}
	if fe.count() != 1 {
		t.Fatalf("Env.Apply calls = %d, want 1", fe.count())
	}
	upd := fe.last()
	if upd.Reason != "测试配置" || upd.Set["CARGO_HOME"] != cargo {
		t.Fatalf("env update = %+v", upd)
	}
	snap := st.Snapshot()
	if snap.Activation.ExtraEnv["CARGO_HOME"] != cargo {
		t.Fatalf("ExtraEnv = %+v", snap.Activation.ExtraEnv)
	}
	if got := rt.Getenv("CARGO_HOME"); got != cargo {
		t.Fatalf("runtime Getenv(CARGO_HOME) = %q, want %q", got, cargo)
	}

	// Setting the same persisted value is a no-op.
	if _, err := eng.PlanSetUserEnv(ctx, domain.UserEnvSetRequest{Key: "CARGO_HOME", Value: cargo}); err == nil || !strings.Contains(err.Error(), "没有变化") {
		t.Fatalf("expected no-change error, got %v", err)
	}

	// Invalid requests are rejected before planning.
	for _, req := range []domain.UserEnvSetRequest{
		{Key: "", Value: "x"},
		{Key: "1BAD", Value: "x"},
		{Key: "BAD-KEY", Value: "x"},
		{Key: "PATH", Value: "/tmp"},
		{Key: "CARGO_HOME", Value: "line1\nline2"},
	} {
		if _, err := eng.PlanSetUserEnv(ctx, req); err == nil {
			t.Errorf("PlanSetUserEnv(%+v) error = nil, want error", req)
		}
	}

	// Keys owned by an activated installation cannot be modified.
	if err := st.Mutate(func(s *store.State) error {
		s.Selections["go"] = domain.Installation{
			ID:         "go:1",
			Provider:   "go",
			Activation: &domain.Activation{Env: map[string]string{"GOROOT": "/managed/go"}},
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.PlanSetUserEnv(ctx, domain.UserEnvSetRequest{Key: "GOROOT", Value: "/other"}); err == nil || !strings.Contains(err.Error(), "由已激活的工具链") {
		t.Fatalf("expected selection conflict error, got %v", err)
	}
	if _, err := eng.PlanSetUserEnv(ctx, domain.UserEnvSetRequest{Key: "GOROOT"}); err == nil || !strings.Contains(err.Error(), "由已激活的工具链") {
		t.Fatalf("expected selection conflict on unset, got %v", err)
	}
	if err := st.Mutate(func(s *store.State) error {
		delete(s.Selections, "go")
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// Clearing removes the persisted user environment variable.
	clearPlan, err := eng.PlanSetUserEnv(ctx, domain.UserEnvSetRequest{Key: "CARGO_HOME"})
	if err != nil {
		t.Fatalf("PlanSetUserEnv clear: %v", err)
	}
	if !strings.Contains(clearPlan.Title, "移除") {
		t.Errorf("clear plan title = %q", clearPlan.Title)
	}
	if _, err := eng.ApplyAndWait(ctx, clearPlan.ID); err != nil {
		t.Fatalf("apply clear: %v", err)
	}
	upd = fe.last()
	if len(upd.Unset) != 1 || upd.Unset[0] != "CARGO_HOME" {
		t.Fatalf("clear env update = %+v", upd)
	}
	if _, still := upd.Set["CARGO_HOME"]; still {
		t.Fatalf("clear must not set CARGO_HOME: %+v", upd.Set)
	}
	if _, ok := st.Snapshot().Activation.ExtraEnv["CARGO_HOME"]; ok {
		t.Fatalf("CARGO_HOME should be removed from ExtraEnv")
	}
	if got := rt.Getenv("CARGO_HOME"); got != "" {
		t.Fatalf("runtime Getenv(CARGO_HOME) after clear = %q, want empty", got)
	}
	if _, err := eng.PlanSetUserEnv(ctx, domain.UserEnvSetRequest{Key: "CARGO_HOME"}); err == nil || !strings.Contains(err.Error(), "没有变化") {
		t.Fatalf("expected no-change unset error, got %v", err)
	}
}

func TestRelocateRustupHomeRemapsSelection(t *testing.T) {
	ctx := context.Background()
	paths := testPaths(t)
	src := filepath.Join(paths.Home, ".rustup")
	cargoHome := filepath.Join(paths.Home, ".cargo")
	oldTC := filepath.Join(src, "toolchains", "stable-x86_64-unknown-linux-gnu")
	writeFile(t, filepath.Join(oldTC, "bin", "rustc"), "rustc-binary")
	writeFile(t, filepath.Join(src, "settings.toml"), "default_toolchain = \"stable\"\n")

	oldInst := domain.Installation{
		ID:         core.InstallationID("rust", core.CanonicalPath(oldTC)),
		Provider:   "rust",
		Name:       "stable-x86_64-unknown-linux-gnu",
		Path:       oldTC,
		Executable: filepath.Join(oldTC, "bin", "rustc"),
		Source:     "rustup",
		Selected:   true,
		Activation: &domain.Activation{
			PathDirs: []string{filepath.Join(cargoHome, "bin")},
			Env: map[string]string{
				"RUSTUP_HOME":      src,
				"CARGO_HOME":       cargoHome,
				"RUSTUP_TOOLCHAIN": "stable-x86_64-unknown-linux-gnu",
			},
		},
		Details: map[string]string{
			"rustupHome": src,
			"cargoHome":  cargoHome,
			"toolchain":  "stable-x86_64-unknown-linux-gnu",
		},
	}

	provider := &fakeProvider{id: "rust", name: "Rust"}
	provider.resolveRelocationFn = func(ctx context.Context, rt *core.Runtime, key string) (domain.StorageLocation, bool, error) {
		if strings.EqualFold(key, "rustupHome") || strings.EqualFold(key, "RUSTUP_HOME") {
			return domain.StorageLocation{
				Provider:     "rust",
				Kind:         "home",
				Name:         "Rustup 主目录（RUSTUP_HOME）",
				Path:         src,
				Relocatable:  true,
				RelocateKind: "env:RUSTUP_HOME",
				Risk:         "medium",
			}, true, nil
		}
		return domain.StorageLocation{}, false, nil
	}
	rt := core.NewRuntime(paths, core.NoopExecutor{}, nil, "test")
	eng, st, fe := newEngineWithRuntime(t, paths, rt, provider)
	if err := st.Mutate(func(s *store.State) error {
		s.Selections["rust"] = oldInst
		s.Activation.PathPrefix = []string{filepath.Join(cargoHome, "bin")}
		s.Activation.ExtraEnv = map[string]string{"RUSTUP_HOME": src}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	dest := filepath.Join(t.TempDir(), "rustup-moved")
	plan, err := eng.PlanRelocate(ctx, domain.RelocateRequest{Provider: "rust", EnvKey: "RUSTUP_HOME", Destination: dest})
	if err != nil {
		t.Fatalf("PlanRelocate: %v", err)
	}
	if !plan.RequiresRestart {
		t.Errorf("env relocation plan should require restart")
	}
	joinedWarn := strings.Join(plan.Warnings, "；")
	if !strings.Contains(joinedWarn, "RUSTUP_HOME") {
		t.Errorf("warnings missing RUSTUP_HOME: %v", plan.Warnings)
	}
	hasEnvStep := false
	for _, step := range plan.Steps {
		if step.Kind == "env" {
			hasEnvStep = true
		}
	}
	if !hasEnvStep {
		t.Errorf("plan steps missing env step: %+v", plan.Steps)
	}
	if _, err := os.Stat(dest); !os.IsNotExist(err) || fe.count() != 0 {
		t.Fatalf("planning must be read-only (dest err=%v, env calls=%d)", err, fe.count())
	}
	if got := st.Snapshot().Selections["rust"].Path; got != oldTC {
		t.Fatalf("selection changed during planning: %q", got)
	}

	task, err := eng.ApplyAndWait(ctx, plan.ID)
	if err != nil || task.Status != domain.TaskSucceeded {
		t.Fatalf("apply relocation task=%+v err=%v", task, err)
	}
	if _, err := os.Stat(filepath.Join(dest, "toolchains", "stable-x86_64-unknown-linux-gnu", "bin", "rustc")); err != nil {
		t.Fatalf("copied file missing: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dest, "settings.toml")); err != nil {
		t.Fatalf("copied settings.toml missing: %v", err)
	}
	sel := st.Snapshot().Selections["rust"]
	newTC := filepath.Join(dest, "toolchains", "stable-x86_64-unknown-linux-gnu")
	if !core.SamePath(sel.Path, newTC) {
		t.Errorf("selection Path = %q, want %q", sel.Path, newTC)
	}
	if !core.SamePath(sel.Executable, filepath.Join(newTC, "bin", "rustc")) {
		t.Errorf("selection Executable = %q", sel.Executable)
	}
	if sel.ID == oldInst.ID {
		t.Errorf("selection ID should be regenerated after path change")
	}
	if sel.Activation == nil || !core.SamePath(sel.Activation.Env["RUSTUP_HOME"], dest) {
		t.Errorf("selection Activation = %+v", sel.Activation)
	}
	if !core.SamePath(sel.Activation.Env["CARGO_HOME"], cargoHome) || sel.Activation.Env["RUSTUP_TOOLCHAIN"] != "stable-x86_64-unknown-linux-gnu" {
		t.Errorf("unrelated activation env changed: %+v", sel.Activation.Env)
	}
	if len(sel.Activation.PathDirs) != 1 || !core.SamePath(sel.Activation.PathDirs[0], filepath.Join(cargoHome, "bin")) {
		t.Errorf("cargo bin PathDirs changed: %+v", sel.Activation.PathDirs)
	}
	if !core.SamePath(sel.Details["rustupHome"], dest) || !core.SamePath(sel.Details["cargoHome"], cargoHome) {
		t.Errorf("selection Details = %+v", sel.Details)
	}
	snap := st.Snapshot()
	if !core.SamePath(snap.Activation.ExtraEnv["RUSTUP_HOME"], dest) {
		t.Errorf("ExtraEnv[RUSTUP_HOME] = %q, want %q", snap.Activation.ExtraEnv["RUSTUP_HOME"], dest)
	}
	if got := rt.Getenv("RUSTUP_HOME"); !core.SamePath(got, dest) {
		t.Errorf("runtime Getenv(RUSTUP_HOME) = %q, want %q", got, dest)
	}
	if rtSel, ok := rt.Selected("rust"); !ok || !core.SamePath(rtSel.Path, newTC) {
		t.Errorf("runtime selection = %+v ok=%v", rtSel, ok)
	}
	if fe.count() != 1 || !core.SamePath(fe.last().Set["RUSTUP_HOME"], dest) {
		t.Errorf("env updates = %d last=%+v", fe.count(), fe.last())
	}
	if _, err := os.Stat(src); err != nil {
		t.Errorf("old directory should be kept when RemoveOld=false: %v", err)
	}

	// Rollback closure restores previous selection paths and environment.
	dest2 := filepath.Join(t.TempDir(), "rustup-moved-2")
	_, rollback, err := eng.applyRelocatedEnv(ctx, "rust", "RUSTUP_HOME", dest, dest2, "rollback test")
	if err != nil {
		t.Fatalf("applyRelocatedEnv: %v", err)
	}
	if !core.SamePath(st.Snapshot().Selections["rust"].Path, filepath.Join(dest2, "toolchains", "stable-x86_64-unknown-linux-gnu")) {
		t.Fatalf("selection was not remapped forward")
	}
	if err := rollback(ctx); err != nil {
		t.Fatalf("rollback: %v", err)
	}
	sel = st.Snapshot().Selections["rust"]
	if !core.SamePath(sel.Path, newTC) {
		t.Errorf("rollback selection Path = %q, want %q", sel.Path, newTC)
	}
	if !core.SamePath(st.Snapshot().Activation.ExtraEnv["RUSTUP_HOME"], dest) {
		t.Errorf("rollback ExtraEnv = %+v", st.Snapshot().Activation.ExtraEnv)
	}
	if got := rt.Getenv("RUSTUP_HOME"); !core.SamePath(got, dest) {
		t.Errorf("rollback runtime Getenv = %q, want %q", got, dest)
	}
}

func TestRelocateEnvRejectsSelectionConflictAndCleansFailure(t *testing.T) {
	ctx := context.Background()
	paths := testPaths(t)
	src := filepath.Join(paths.Home, ".cargo")
	writeFile(t, filepath.Join(src, "bin", "tool"), "data")
	managedCargo := filepath.Join(paths.ManagedDir, "rust", "cargo")

	provider := &fakeProvider{id: "rust", name: "Rust"}
	provider.resolveRelocationFn = func(ctx context.Context, rt *core.Runtime, key string) (domain.StorageLocation, bool, error) {
		return domain.StorageLocation{
			Provider:     "rust",
			Kind:         "home",
			Name:         "Cargo 主目录（CARGO_HOME）",
			Path:         src,
			Relocatable:  true,
			RelocateKind: "env:CARGO_HOME",
			Risk:         "medium",
		}, true, nil
	}
	rt := core.NewRuntime(paths, core.NoopExecutor{}, nil, "test")
	eng, st, _ := newEngineWithRuntime(t, paths, rt, provider)
	if err := st.Mutate(func(s *store.State) error {
		s.Selections["rust"] = domain.Installation{
			ID:         "rust:managed",
			Provider:   "rust",
			Path:       filepath.Join(paths.ManagedDir, "rust", "rustup", "toolchains", "stable"),
			Activation: &domain.Activation{Env: map[string]string{"CARGO_HOME": managedCargo}},
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.PlanRelocate(ctx, domain.RelocateRequest{Provider: "rust", EnvKey: "CARGO_HOME", Destination: filepath.Join(t.TempDir(), "new-cargo")}); err == nil || !strings.Contains(err.Error(), "由已激活的工具链") || !strings.Contains(err.Error(), "不一致") {
		t.Fatalf("expected selection conflict error, got %v", err)
	}

	// Env.Apply failure cleans the copied destination and leaves state alone.
	paths2 := testPaths(t)
	pipSrc := filepath.Join(paths2.Home, ".cache", "pip")
	writeFile(t, filepath.Join(pipSrc, "http", "cached"), "pip-cache")
	provider2 := &fakeProvider{id: "python", name: "Python"}
	provider2.resolveRelocationFn = func(ctx context.Context, rt *core.Runtime, key string) (domain.StorageLocation, bool, error) {
		return domain.StorageLocation{
			Provider:     "python",
			Kind:         "cache",
			Name:         "pip 缓存",
			Path:         pipSrc,
			Relocatable:  true,
			RelocateKind: "env:PIP_CACHE_DIR",
			Risk:         "low",
		}, true, nil
	}
	rt2 := core.NewRuntime(paths2, core.NoopExecutor{}, nil, "test")
	eng2, st2, fe2 := newEngineWithRuntime(t, paths2, rt2, provider2)
	fe2.err = errors.New("simulated env failure")
	dest := filepath.Join(t.TempDir(), "pip-src-dest")
	plan, err := eng2.PlanRelocate(ctx, domain.RelocateRequest{Provider: "python", EnvKey: "pipCache", Destination: dest})
	if err != nil {
		t.Fatalf("PlanRelocate python: %v", err)
	}
	if _, err := eng2.ApplyAndWait(ctx, plan.ID); err == nil || !strings.Contains(err.Error(), "更新用户环境变量失败") || !strings.Contains(err.Error(), "新位置副本已清理") {
		t.Fatalf("expected env apply failure with cleanup, got %v", err)
	}
	if _, err := os.Stat(dest); !os.IsNotExist(err) {
		t.Fatalf("failed relocation should remove copied destination (err=%v)", err)
	}
	if len(st2.Snapshot().Activation.ExtraEnv) != 0 {
		t.Fatalf("failed relocation must not persist ExtraEnv: %+v", st2.Snapshot().Activation.ExtraEnv)
	}
	if got := rt2.Getenv("PIP_CACHE_DIR"); got != "" {
		t.Fatalf("runtime Getenv after failure = %q, want empty", got)
	}
}

func TestRelocateNPMPrefix(t *testing.T) {
	ctx := context.Background()
	paths := testPaths(t)
	npmrcPath := filepath.Join(paths.Home, ".npmrc")
	oldPrefix := filepath.Join(paths.Home, "npm-global-old")
	original := "# keep this comment\nregistry=https://registry.npmmirror.com/\nprefix=" + oldPrefix + "\nfund=false\n//registry.npmjs.org/:_authToken=secret-token\n"
	writeFile(t, npmrcPath, original)
	writeFile(t, filepath.Join(oldPrefix, "bin", "tool"), "global-tool")

	loc := fixedLocation("", "node", "npm 全局安装目录（prefix）", oldPrefix, "tools", "npm.prefix")
	provider := &fakeProvider{id: "node", name: "Node.js"}
	provider.storageFn = func(ctx context.Context, rt *core.Runtime) ([]domain.StorageLocation, error) {
		return []domain.StorageLocation{loc}, nil
	}
	rt := core.NewRuntime(paths, core.NoopExecutor{}, nil, "test")
	eng, _, _ := newEngineWithRuntime(t, paths, rt, provider)
	rt.SetOverrides(map[string]string{
		"npm_config_prefix":       "",
		"NPM_CONFIG_PREFIX":       "",
		"NPM_CONFIG_USERCONFIG":   npmrcPath,
		"npm_config_userconfig":   "",
		"NPM_CONFIG_GLOBALCONFIG": "",
	})

	dest := filepath.Join(t.TempDir(), "npm-global-new")
	plan, err := eng.PlanRelocate(ctx, domain.RelocateRequest{LocationID: loc.ID, Destination: dest})
	if err != nil {
		t.Fatalf("PlanRelocate npm.prefix: %v", err)
	}
	joinedWarn := strings.Join(plan.Warnings, "；")
	if !strings.Contains(joinedWarn, "PATH") {
		t.Errorf("prefix relocation warnings should mention PATH: %v", plan.Warnings)
	}
	internalPlan, err := eng.lookupPlan(plan.ID)
	if err != nil {
		t.Fatalf("lookupPlan: %v", err)
	}
	if len(internalPlan.SnapshotPaths) != 1 || !core.SamePath(internalPlan.SnapshotPaths[0], npmrcPath) || internalPlan.SnapshotTargetID != config.TargetNPMUser {
		t.Fatalf("snapshot metadata = %+v", internalPlan)
	}
	if got, _ := os.ReadFile(npmrcPath); string(got) != original {
		t.Fatalf("planning must not modify .npmrc")
	}
	task, err := eng.ApplyAndWait(ctx, plan.ID)
	if err != nil || task.Status != domain.TaskSucceeded {
		t.Fatalf("apply npm.prefix task=%+v err=%v", task, err)
	}
	if _, err := os.Stat(filepath.Join(dest, "bin", "tool")); err != nil {
		t.Fatalf("copied global tool missing: %v", err)
	}
	content, _ := os.ReadFile(npmrcPath)
	text := string(content)
	for _, want := range []string{
		"# keep this comment",
		"registry=https://registry.npmmirror.com/",
		"prefix=" + dest,
		"fund=false",
		"//registry.npmjs.org/:_authToken=secret-token",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf(".npmrc missing %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, oldPrefix) {
		t.Fatalf("old prefix should be replaced:\n%s", text)
	}
	snaps, err := eng.ConfigSnapshots(ctx, config.TargetNPMUser)
	if err != nil || len(snaps) != 1 {
		t.Fatalf("expected 1 npm snapshot, got %+v err=%v", snaps, err)
	}
	if _, err := os.Stat(oldPrefix); err != nil {
		t.Fatalf("old prefix must be kept when RemoveOld=false: %v", err)
	}

	// Environment override blocks prefix relocation.
	rt.SetOverrides(map[string]string{
		"npm_config_prefix":     "",
		"NPM_CONFIG_PREFIX":     filepath.Join(t.TempDir(), "env-prefix"),
		"NPM_CONFIG_USERCONFIG": npmrcPath,
	})
	if _, err := eng.PlanRelocate(ctx, domain.RelocateRequest{LocationID: loc.ID, Destination: filepath.Join(t.TempDir(), "npm-global-3")}); err == nil || !strings.Contains(err.Error(), "覆盖") {
		t.Fatalf("expected env override rejection, got %v", err)
	}
}

func TestRelocateMavenRepository(t *testing.T) {
	ctx := context.Background()
	paths := testPaths(t)
	src := filepath.Join(paths.Home, ".m2", "repository")
	writeFile(t, filepath.Join(src, "org", "example", "artifact.jar"), "jar-data")
	settingsPath := filepath.Join(paths.Home, ".m2", "settings.xml")
	original := `<?xml version="1.0" encoding="UTF-8"?>
<settings xmlns="http://maven.apache.org/SETTINGS/1.0.0">
  <!-- keep -->
  <localRepository>` + src + `</localRepository>
  <servers><server><id>private</id><username>u</username></server></servers>
  <mirrors>
    <mirror><id>other</id><url>https://other.example/repo</url><mirrorOf>other</mirrorOf></mirror>
  </mirrors>
</settings>
`
	writeFile(t, settingsPath, original)

	loc := fixedLocation("", "java", "Maven 本地仓库", src, "cache", "maven.repository")
	loc.Cleanable = true
	provider := &fakeProvider{id: "java", name: "Java"}
	provider.storageFn = func(ctx context.Context, rt *core.Runtime) ([]domain.StorageLocation, error) {
		return []domain.StorageLocation{loc}, nil
	}
	rt := core.NewRuntime(paths, core.NoopExecutor{}, nil, "test")
	eng, _, _ := newEngineWithRuntime(t, paths, rt, provider)

	dest := filepath.Join(t.TempDir(), "m2repo-new")
	plan, err := eng.PlanRelocate(ctx, domain.RelocateRequest{LocationID: loc.ID, Destination: dest})
	if err != nil {
		t.Fatalf("PlanRelocate maven.repository: %v", err)
	}
	internalPlan, err := eng.lookupPlan(plan.ID)
	if err != nil {
		t.Fatalf("lookupPlan: %v", err)
	}
	if len(internalPlan.SnapshotPaths) != 1 || !core.SamePath(internalPlan.SnapshotPaths[0], settingsPath) || internalPlan.SnapshotTargetID != config.TargetMavenSettings {
		t.Fatalf("snapshot metadata = %+v", internalPlan)
	}
	if got, _ := os.ReadFile(settingsPath); string(got) != original {
		t.Fatalf("planning must not modify settings.xml")
	}
	if _, err := os.Stat(dest); !os.IsNotExist(err) {
		t.Fatalf("planning must not create destination")
	}
	task, err := eng.ApplyAndWait(ctx, plan.ID)
	if err != nil || task.Status != domain.TaskSucceeded {
		t.Fatalf("apply maven relocation task=%+v err=%v", task, err)
	}
	if got, err := os.ReadFile(filepath.Join(dest, "org", "example", "artifact.jar")); err != nil || string(got) != "jar-data" {
		t.Fatalf("copied artifact mismatch: %q err=%v", string(got), err)
	}
	content, _ := os.ReadFile(settingsPath)
	text := string(content)
	for _, want := range []string{
		"<!-- keep -->",
		"<localRepository>" + dest + "</localRepository>",
		"<id>private</id>",
		"<id>other</id>",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("settings.xml missing %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, src) {
		t.Fatalf("old localRepository should be replaced:\n%s", text)
	}

	// External modification between plan and apply aborts without touching config.
	dest2 := filepath.Join(t.TempDir(), "m2repo-new-2")
	plan2, err := eng.PlanRelocate(ctx, domain.RelocateRequest{LocationID: loc.ID, Destination: dest2})
	if err != nil {
		t.Fatalf("PlanRelocate 2: %v", err)
	}
	external := text + "<!-- external edit -->\n"
	writeFile(t, settingsPath, external)
	if _, err := eng.ApplyAndWait(ctx, plan2.ID); err == nil || !strings.Contains(err.Error(), "已被修改") {
		t.Fatalf("expected external-change conflict, got %v", err)
	}
	if _, err := os.Stat(dest2); !os.IsNotExist(err) {
		t.Fatalf("failed relocation should clean destination (err=%v)", err)
	}
	if got, _ := os.ReadFile(settingsPath); string(got) != external {
		t.Fatalf("conflicting apply must not overwrite settings.xml: %s", got)
	}

	// Missing settings.xml: relocation creates it with localRepository.
	paths2 := testPaths(t)
	src2 := filepath.Join(paths2.Home, ".m2", "repository")
	writeFile(t, filepath.Join(src2, "lib.jar"), "jar")
	loc2 := fixedLocation("", "java", "Maven 本地仓库", src2, "cache", "maven.repository")
	provider2 := &fakeProvider{id: "java", name: "Java"}
	provider2.storageFn = func(ctx context.Context, rt *core.Runtime) ([]domain.StorageLocation, error) {
		return []domain.StorageLocation{loc2}, nil
	}
	rt2 := core.NewRuntime(paths2, core.NoopExecutor{}, nil, "test")
	eng2, _, _ := newEngineWithRuntime(t, paths2, rt2, provider2)
	dest3 := filepath.Join(t.TempDir(), "m2repo-3")
	plan3, err := eng2.PlanRelocate(ctx, domain.RelocateRequest{LocationID: loc2.ID, Destination: dest3})
	if err != nil {
		t.Fatalf("PlanRelocate missing settings: %v", err)
	}
	if _, err := eng2.ApplyAndWait(ctx, plan3.ID); err != nil {
		t.Fatalf("apply missing settings: %v", err)
	}
	created, err := os.ReadFile(filepath.Join(paths2.Home, ".m2", "settings.xml"))
	if err != nil || !strings.Contains(string(created), "<localRepository>"+dest3+"</localRepository>") {
		t.Fatalf("created settings.xml = %q err=%v", created, err)
	}
}
