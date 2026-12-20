package engine

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/jeanhua/lambda/internal/config"
	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
	"github.com/jeanhua/lambda/internal/planner"
	"github.com/jeanhua/lambda/internal/store"
)

var _ *planner.Plan

// fakeGoExec emulates the `go env` subcommands used by cache relocation.
type fakeGoExec struct {
	mu          sync.Mutex
	goBin       string
	goenvPath   string
	values      map[string]string
	calls       [][]string
	failWrite   bool
	mismatch    bool
	mismatchKey string
	mismatchAt  int
	writes      int
}

func (f *fakeGoExec) LookPath(file string) (string, error) {
	if file == "go" {
		return f.goBin, nil
	}
	return "", fmt.Errorf("executable %q not found", file)
}

func (f *fakeGoExec) Run(ctx context.Context, req core.ExecRequest) (core.ExecResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, append([]string{}, req.Args...))
	if len(req.Args) == 0 || req.Args[0] != "env" {
		return core.ExecResult{ExitCode: 1, Stderr: "unexpected command"}, fmt.Errorf("unexpected command")
	}
	switch {
	case len(req.Args) == 2 && req.Args[1] == "GOENV":
		return core.ExecResult{Stdout: f.goenvPath + "\n"}, nil
	case len(req.Args) == 2:
		key := req.Args[1]
		val := f.values[key]
		mismatchKey := f.mismatchKey
		if mismatchKey == "" {
			mismatchKey = "GOMODCACHE"
		}
		if f.mismatch && f.writes > f.mismatchAt && key == mismatchKey {
			val = filepath.Join(filepath.Dir(val), "wrong-location")
		}
		return core.ExecResult{Stdout: val + "\n"}, nil
	case len(req.Args) == 3 && req.Args[1] == "-w":
		if f.failWrite {
			return core.ExecResult{ExitCode: 1, Stderr: "simulated go env -w failure"}, fmt.Errorf("exit status 1")
		}
		kv := strings.SplitN(req.Args[2], "=", 2)
		if len(kv) != 2 {
			return core.ExecResult{ExitCode: 2, Stderr: "invalid assignment"}, fmt.Errorf("invalid assignment")
		}
		f.values[kv[0]] = kv[1]
		f.writes++
		return core.ExecResult{}, nil
	case len(req.Args) == 3 && req.Args[1] == "-u":
		delete(f.values, req.Args[2])
		f.writes++
		return core.ExecResult{}, nil
	}
	return core.ExecResult{ExitCode: 2, Stderr: "unsupported args"}, fmt.Errorf("unsupported args")
}

func (f *fakeGoExec) value(key string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.values[key]
}

func newEngineWithRuntime(t *testing.T, paths core.Paths, rt *core.Runtime, providers ...core.Provider) (*Engine, *store.Store, *fakeEnv) {
	t.Helper()
	st, err := store.Open(paths.StateFile)
	if err != nil {
		t.Fatal(err)
	}
	reg := core.NewRegistry()
	for _, p := range providers {
		reg.MustRegister(p)
	}
	snaps := store.NewSnapshotStore(filepath.Join(paths.SnapshotsDir, "config"))
	fe := &fakeEnv{}
	return New(reg, st, rt, snaps, fe), st, fe
}

func fixedLocation(id, provider, name, path, kind, relocateKind string) domain.StorageLocation {
	return domain.StorageLocation{
		ID:           core.LocationID(provider, kind, core.CanonicalPath(path)),
		Provider:     provider,
		Kind:         kind,
		Name:         name,
		Path:         path,
		Cleanable:    true,
		Relocatable:  true,
		RelocateKind: relocateKind,
		Risk:         "low",
		Exists:       true,
	}
}

func TestRelocateNPMCache(t *testing.T) {
	ctx := context.Background()
	paths := testPaths(t)
	npmrcPath := filepath.Join(paths.Home, ".npmrc")
	original := "# keep this comment\nregistry=https://registry.npmmirror.com/\ncache=/old/cache\nfund=false\n//registry.npmjs.org/:_authToken=secret-token\n"
	writeFile(t, npmrcPath, original)
	src := filepath.Join(paths.Home, ".npm-cache")
	writeFile(t, filepath.Join(src, "_cacache", "index-v5", "aa", "bb"), "cached-data")
	writeFile(t, filepath.Join(src, "_logs", "debug.log"), "log-line")

	loc := fixedLocation("", "node", "npm 缓存", src, "cache", "npm.cache")
	provider := &fakeProvider{id: "node", name: "Node.js"}
	provider.storageFn = func(ctx context.Context, rt *core.Runtime) ([]domain.StorageLocation, error) {
		return []domain.StorageLocation{loc}, nil
	}
	rt := core.NewRuntime(paths, core.NoopExecutor{}, nil, "0.1.0-test")
	eng, _, _ := newEngineWithRuntime(t, paths, rt, provider)
	rt.SetOverrides(map[string]string{
		"npm_config_cache":        "",
		"NPM_CONFIG_CACHE":        "",
		"NPM_CONFIG_USERCONFIG":   npmrcPath,
		"npm_config_userconfig":   "",
		"NPM_CONFIG_GLOBALCONFIG": "",
	})

	// The plan must be read-only and must keep config state as a snapshot.
	dest := filepath.Join(t.TempDir(), "relocated-npm-cache")
	plan, err := eng.PlanRelocate(ctx, domain.RelocateRequest{LocationID: loc.ID, Destination: dest})
	if err != nil {
		t.Fatalf("PlanRelocate: %v", err)
	}
	if plan.Destructive {
		t.Fatalf("relocation without RemoveOld must not be destructive")
	}
	internalPlan, err := eng.lookupPlan(plan.ID)
	if err != nil {
		t.Fatalf("lookupPlan: %v", err)
	}
	if len(internalPlan.SnapshotPaths) != 1 || !core.SamePath(internalPlan.SnapshotPaths[0], npmrcPath) || internalPlan.SnapshotTargetID != config.TargetNPMUser {
		t.Fatalf("unexpected snapshot metadata: paths=%v target=%q", internalPlan.SnapshotPaths, internalPlan.SnapshotTargetID)
	}
	if _, err := os.Stat(dest); !os.IsNotExist(err) {
		t.Fatalf("planning must not create destination (err=%v)", err)
	}
	if got, _ := os.ReadFile(npmrcPath); string(got) != original {
		t.Fatalf("planning must not modify .npmrc: %q", string(got))
	}
	if snaps, _ := eng.ConfigSnapshots(ctx, config.TargetNPMUser); len(snaps) != 0 {
		t.Fatalf("planning must not create snapshots: %+v", snaps)
	}

	task, err := eng.ApplyAndWait(ctx, plan.ID)
	if err != nil {
		t.Fatalf("apply relocate: %v", err)
	}
	if task.Status != domain.TaskSucceeded {
		t.Fatalf("unexpected task status: %+v", task)
	}
	if got, err := os.ReadFile(filepath.Join(dest, "_cacache", "index-v5", "aa", "bb")); err != nil || string(got) != "cached-data" {
		t.Fatalf("copied cache content mismatch: %q err=%v", string(got), err)
	}
	if got, err := os.ReadFile(filepath.Join(dest, "_logs", "debug.log")); err != nil || string(got) != "log-line" {
		t.Fatalf("copied cache log mismatch: %q err=%v", string(got), err)
	}
	newContent, _ := os.ReadFile(npmrcPath)
	for _, want := range []string{
		"# keep this comment",
		"registry=https://registry.npmmirror.com/",
		"fund=false",
		"//registry.npmjs.org/:_authToken=secret-token",
		"cache=" + dest,
	} {
		if !strings.Contains(string(newContent), want) {
			t.Fatalf(".npmrc missing %q after relocation:\n%s", want, string(newContent))
		}
	}
	if strings.Contains(string(newContent), "/old/cache") {
		t.Fatalf("old cache value should be replaced:\n%s", string(newContent))
	}
	if _, err := os.Stat(src); err != nil {
		t.Fatalf("source cache must be kept when RemoveOld=false: %v", err)
	}
	snaps, err := eng.ConfigSnapshots(ctx, config.TargetNPMUser)
	if err != nil || len(snaps) != 1 {
		t.Fatalf("expected 1 npm snapshot, got %+v err=%v", snaps, err)
	}

	// External modification between plan and apply must abort before config write.
	dest2 := filepath.Join(t.TempDir(), "relocated-npm-cache-2")
	plan2, err := eng.PlanRelocate(ctx, domain.RelocateRequest{LocationID: loc.ID, Destination: dest2})
	if err != nil {
		t.Fatalf("PlanRelocate 2: %v", err)
	}
	external := "external edit\ncache=" + dest + "\n"
	writeFile(t, npmrcPath, external)
	if _, err := eng.ApplyAndWait(ctx, plan2.ID); err == nil || !strings.Contains(err.Error(), "已被修改") {
		t.Fatalf("expected external-change conflict, got %v", err)
	}
	if _, err := os.Stat(dest2); !os.IsNotExist(err) {
		t.Fatalf("failed relocation should remove copied destination (err=%v)", err)
	}
	if got, _ := os.ReadFile(npmrcPath); string(got) != external {
		t.Fatalf("conflicting apply must not overwrite .npmrc: %q", string(got))
	}

	// RemoveOld marks the plan destructive and deletes the old cache after success.
	dest3 := filepath.Join(t.TempDir(), "relocated-npm-cache-3")
	plan3, err := eng.PlanRelocate(ctx, domain.RelocateRequest{LocationID: loc.ID, Destination: dest3, RemoveOld: true})
	if err != nil {
		t.Fatalf("PlanRelocate 3: %v", err)
	}
	if !plan3.Destructive {
		t.Fatalf("RemoveOld relocation must be destructive")
	}
	if _, err := eng.ApplyAndWait(ctx, plan3.ID); err != nil {
		t.Fatalf("apply relocate with RemoveOld: %v", err)
	}
	if _, err := os.Stat(dest3); err != nil {
		t.Fatalf("new destination missing: %v", err)
	}
	if _, err := os.Stat(src); !os.IsNotExist(err) {
		t.Fatalf("old cache should be removed (err=%v)", err)
	}
	finalContent, _ := os.ReadFile(npmrcPath)
	if !strings.Contains(string(finalContent), "cache="+dest3) {
		t.Fatalf(".npmrc not updated to final destination:\n%s", string(finalContent))
	}
}

func TestRelocateGoModCache(t *testing.T) {
	ctx := context.Background()
	paths := testPaths(t)
	src := filepath.Join(paths.Home, "go", "pkg", "mod")
	writeFile(t, filepath.Join(src, "cache", "download", "example.com", "mod", "@v", "list"), "v1.0.0\n")
	writeFile(t, filepath.Join(src, "example.com", "mod@v1.0.0", "go.mod"), "module example.com/mod\n")
	goenvPath := filepath.Join(paths.ConfigDir, "go", "env")
	writeFile(t, goenvPath, "GOMODCACHE="+src+"\n")

	exec := &fakeGoExec{
		goBin:     filepath.Join(paths.Home, "go", "bin", "go"),
		goenvPath: goenvPath,
		values:    map[string]string{"GOMODCACHE": src, "GOCACHE": filepath.Join(paths.Home, "go-cache")},
	}
	loc := fixedLocation("", "go", "Go 模块缓存", src, "cache", "go.modcache")
	provider := &fakeProvider{id: "go", name: "Go"}
	provider.storageFn = func(ctx context.Context, rt *core.Runtime) ([]domain.StorageLocation, error) {
		return []domain.StorageLocation{loc}, nil
	}
	rt := core.NewRuntime(paths, exec, nil, "0.1.0-test")
	eng, _, _ := newEngineWithRuntime(t, paths, rt, provider)
	rt.SetOverrides(map[string]string{"GOMODCACHE": "", "GOCACHE": ""})

	dest := filepath.Join(t.TempDir(), "modcache")
	plan, err := eng.PlanRelocate(ctx, domain.RelocateRequest{LocationID: loc.ID, Destination: dest})
	if err != nil {
		t.Fatalf("PlanRelocate: %v", err)
	}
	internalPlan, err := eng.lookupPlan(plan.ID)
	if err != nil {
		t.Fatalf("lookupPlan: %v", err)
	}
	if len(internalPlan.SnapshotPaths) != 1 || !core.SamePath(internalPlan.SnapshotPaths[0], goenvPath) || internalPlan.SnapshotTargetID != config.TargetGoEnv {
		t.Fatalf("unexpected snapshot metadata: %v %q", internalPlan.SnapshotPaths, internalPlan.SnapshotTargetID)
	}
	if exec.value("GOMODCACHE") != src {
		t.Fatalf("planning must not change go env")
	}
	if _, err := eng.ApplyAndWait(ctx, plan.ID); err != nil {
		t.Fatalf("apply relocate: %v", err)
	}
	if got, err := os.ReadFile(filepath.Join(dest, "example.com", "mod@v1.0.0", "go.mod")); err != nil || string(got) != "module example.com/mod\n" {
		t.Fatalf("copied module missing: %q err=%v", string(got), err)
	}
	if got := exec.value("GOMODCACHE"); !core.SamePath(got, dest) {
		t.Fatalf("GOMODCACHE = %q, want %s", got, dest)
	}
	if _, err := os.Stat(src); err != nil {
		t.Fatalf("source must remain: %v", err)
	}
	snaps, err := eng.ConfigSnapshots(ctx, config.TargetGoEnv)
	if err != nil || len(snaps) != 1 {
		t.Fatalf("expected go env snapshot, got %+v err=%v", snaps, err)
	}

	// Verification mismatch: copied destination is removed and old env value restored.
	exec.mu.Lock()
	exec.mismatchAt = exec.writes
	exec.mismatch = true
	exec.mu.Unlock()
	previous := exec.value("GOMODCACHE")
	dest2 := filepath.Join(t.TempDir(), "modcache-2")
	plan2, err := eng.PlanRelocate(ctx, domain.RelocateRequest{LocationID: loc.ID, Destination: dest2})
	if err != nil {
		t.Fatalf("PlanRelocate 2: %v", err)
	}
	if _, err := eng.ApplyAndWait(ctx, plan2.ID); err == nil || !strings.Contains(err.Error(), "配置校验失败") {
		t.Fatalf("expected verification failure, got %v", err)
	}
	if _, err := os.Stat(dest2); !os.IsNotExist(err) {
		t.Fatalf("mismatch must cleanup copied destination (err=%v)", err)
	}
	if got := exec.value("GOMODCACHE"); !core.SamePath(got, previous) {
		t.Fatalf("GOMODCACHE should be reverted to %q, got %q", previous, got)
	}

	// Write failure: destination is cleaned up and go env untouched.
	exec.mu.Lock()
	exec.mismatch = false
	exec.failWrite = true
	exec.mu.Unlock()
	dest3 := filepath.Join(t.TempDir(), "modcache-3")
	plan3, err := eng.PlanRelocate(ctx, domain.RelocateRequest{LocationID: loc.ID, Destination: dest3})
	if err != nil {
		t.Fatalf("PlanRelocate 3: %v", err)
	}
	if _, err := eng.ApplyAndWait(ctx, plan3.ID); err == nil || !strings.Contains(err.Error(), "go env -w") {
		t.Fatalf("expected go env -w failure, got %v", err)
	}
	if _, err := os.Stat(dest3); !os.IsNotExist(err) {
		t.Fatalf("failed write must cleanup copied destination (err=%v)", err)
	}
	if got := exec.value("GOMODCACHE"); !core.SamePath(got, previous) {
		t.Fatalf("GOMODCACHE must be unchanged after failed write, got %q", got)
	}
	exec.mu.Lock()
	exec.failWrite = false
	exec.mu.Unlock()

	// Environment overrides are supported: the plan warns and syncs the user
	// environment variable for the overridden key.
	rt.SetOverrides(map[string]string{"GOMODCACHE": filepath.Join(t.TempDir(), "forced"), "GOCACHE": ""})
	envPlan, err := eng.PlanRelocate(ctx, domain.RelocateRequest{LocationID: loc.ID, Destination: filepath.Join(t.TempDir(), "modcache-env")})
	if err != nil {
		t.Fatalf("PlanRelocate with env override: %v", err)
	}
	if !strings.Contains(strings.Join(envPlan.Warnings, "；"), "环境变量覆盖") {
		t.Fatalf("expected env override warning, got %v", envPlan.Warnings)
	}
	rt.SetOverrides(map[string]string{"GOMODCACHE": "", "GOCACHE": ""})

	// Destination validation.
	nonEmptyDest := t.TempDir()
	writeFile(t, filepath.Join(nonEmptyDest, "keep.txt"), "x")
	cases := []struct {
		name string
		dest string
		want string
	}{
		{"inside lambda data dir", filepath.Join(paths.DataDir, "moved"), "Lambda"},
		{"inside managed dir", filepath.Join(paths.ManagedDir, "go-moved"), "Lambda"},
		{"equal source", src, "不能互相包含"},
		{"inside source", filepath.Join(src, "nested"), "不能互相包含"},
		{"parent of source", filepath.Dir(src), "不能"},
		{"existing non-empty destination", nonEmptyDest, "已存在"},
		{"relative destination", "relative-cache", "绝对路径"},
	}
	for _, tc := range cases {
		if _, err := eng.PlanRelocate(ctx, domain.RelocateRequest{LocationID: loc.ID, Destination: tc.dest}); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("%s: expected error containing %q, got %v", tc.name, tc.want, err)
		}
	}
	if _, err := eng.PlanRelocate(ctx, domain.RelocateRequest{LocationID: "missing-id", Destination: filepath.Join(t.TempDir(), "x")}); err == nil || !strings.Contains(err.Error(), "不存在") {
		t.Fatalf("expected missing location error, got %v", err)
	}

	// An existing empty destination directory is accepted.
	emptyDest := t.TempDir()
	emptyPlan, err := eng.PlanRelocate(ctx, domain.RelocateRequest{LocationID: loc.ID, Destination: emptyDest})
	if err != nil {
		t.Fatalf("PlanRelocate with empty existing destination: %v", err)
	}
	if _, err := eng.ApplyAndWait(ctx, emptyPlan.ID); err != nil {
		t.Fatalf("apply relocate into empty existing destination: %v", err)
	}
	if got, err := os.ReadFile(filepath.Join(emptyDest, "example.com", "mod@v1.0.0", "go.mod")); err != nil || string(got) != "module example.com/mod\n" {
		t.Fatalf("copied module missing in empty destination: %q err=%v", string(got), err)
	}

	// Non-relocatable locations are rejected.
	plain := fixedLocation("", "go", "Go 构建缓存", filepath.Join(paths.Home, "plain-cache"), "cache", "")
	plain.Relocatable = false
	writeFile(t, filepath.Join(plain.Path, "f"), "x")
	provider.storageFn = func(ctx context.Context, rt *core.Runtime) ([]domain.StorageLocation, error) {
		return []domain.StorageLocation{plain}, nil
	}
	if _, err := eng.PlanRelocate(ctx, domain.RelocateRequest{LocationID: plain.ID, Destination: filepath.Join(t.TempDir(), "plain")}); err == nil || !strings.Contains(err.Error(), "不支持迁移") {
		t.Fatalf("expected non-relocatable rejection, got %v", err)
	}
}

func TestRelocateGoByEnvKeyAndGopathNestedDirs(t *testing.T) {
	ctx := context.Background()
	paths := testPaths(t)
	src := filepath.Join(paths.Home, "gopath-old")
	modDir := filepath.Join(src, "pkg", "mod")
	buildDir := filepath.Join(src, "build-cache")
	binDir := filepath.Join(src, "bin")
	writeFile(t, filepath.Join(src, "workspace.txt"), "root")
	writeFile(t, filepath.Join(modDir, "example.com", "mod@v1.0.0", "go.mod"), "module example.com/mod\n")
	writeFile(t, filepath.Join(buildDir, "cache.bin"), "cache")
	writeFile(t, filepath.Join(binDir, "tool.exe"), "binary")
	goenvPath := filepath.Join(paths.ConfigDir, "go", "env")
	writeFile(t, goenvPath, "GOPATH="+src+"\n")

	exec := &fakeGoExec{
		goBin:     filepath.Join(paths.Home, "go", "bin", "go"),
		goenvPath: goenvPath,
		values: map[string]string{
			"GOPATH":     src,
			"GOMODCACHE": modDir,
			"GOCACHE":    buildDir,
			"GOBIN":      binDir,
		},
	}
	provider := &fakeProvider{id: "go", name: "Go"}
	provider.resolveRelocationFn = func(ctx context.Context, rt *core.Runtime, key string) (domain.StorageLocation, bool, error) {
		switch strings.ToUpper(key) {
		case "GOPATH":
			return domain.StorageLocation{
				Provider: "go", Kind: "workspace", Name: "Go 工作区（GOPATH）",
				Path: exec.value("GOPATH"), Relocatable: true, RelocateKind: "go.gopath", Risk: "medium",
			}, true, nil
		case "GOBIN":
			return domain.StorageLocation{
				Provider: "go", Kind: "tools", Name: "Go 工具二进制",
				Path: exec.value("GOBIN"), Relocatable: true, RelocateKind: "go.gobin", Risk: "medium",
			}, true, nil
		default:
			return domain.StorageLocation{}, false, nil
		}
	}
	rt := core.NewRuntime(paths, exec, nil, "0.1.0-test")
	eng, st, _ := newEngineWithRuntime(t, paths, rt, provider)
	rt.SetOverrides(map[string]string{"GOPATH": "", "GOMODCACHE": "", "GOCACHE": "", "GOBIN": ""})

	dest := filepath.Join(t.TempDir(), "gopath-new")
	plan, err := eng.PlanRelocate(ctx, domain.RelocateRequest{Provider: "go", EnvKey: "GOPATH", Destination: dest})
	if err != nil {
		t.Fatalf("PlanRelocate GOPATH: %v", err)
	}
	if plan.Provider != "go" || plan.Operation != "deps.relocate" {
		t.Fatalf("plan identity = (%q, %q)", plan.Provider, plan.Operation)
	}
	if exec.value("GOPATH") != src {
		t.Fatalf("planning modified GOPATH: %q", exec.value("GOPATH"))
	}
	if _, err := os.Stat(dest); !os.IsNotExist(err) {
		t.Fatalf("planning must not create destination (err=%v)", err)
	}
	internalPlan, err := eng.lookupPlan(plan.ID)
	if err != nil {
		t.Fatalf("lookupPlan: %v", err)
	}
	if len(internalPlan.SnapshotPaths) != 1 || !core.SamePath(internalPlan.SnapshotPaths[0], goenvPath) || internalPlan.SnapshotTargetID != config.TargetGoEnv {
		t.Fatalf("unexpected snapshot metadata: %v %q", internalPlan.SnapshotPaths, internalPlan.SnapshotTargetID)
	}
	task, err := eng.ApplyAndWait(ctx, plan.ID)
	if err != nil || task.Status != domain.TaskSucceeded {
		t.Fatalf("apply GOPATH relocate: task=%+v err=%v", task, err)
	}
	for _, rel := range []string{"workspace.txt", filepath.Join("pkg", "mod", "example.com", "mod@v1.0.0", "go.mod"), filepath.Join("build-cache", "cache.bin"), filepath.Join("bin", "tool.exe")} {
		if _, err := os.Stat(filepath.Join(dest, rel)); err != nil {
			t.Errorf("copied file missing at %s: %v", rel, err)
		}
	}
	wantMod := filepath.Join(dest, "pkg", "mod")
	wantBuild := filepath.Join(dest, "build-cache")
	wantBin := filepath.Join(dest, "bin")
	if !core.SamePath(exec.value("GOPATH"), dest) ||
		!core.SamePath(exec.value("GOMODCACHE"), wantMod) ||
		!core.SamePath(exec.value("GOCACHE"), wantBuild) ||
		!core.SamePath(exec.value("GOBIN"), wantBin) {
		t.Fatalf("go env after GOPATH relocate = %+v (want dest %s)", exec.values, dest)
	}
	if _, err := os.Stat(src); err != nil {
		t.Fatalf("source GOPATH should remain: %v", err)
	}
	if snaps, _ := eng.ConfigSnapshots(ctx, config.TargetGoEnv); len(snaps) != 1 {
		t.Fatalf("expected go env snapshot, got %+v", snaps)
	}

	// GOBIN relocation resolved by provider key (no scanned location ID).
	destBin := filepath.Join(t.TempDir(), "tools-new")
	planBin, err := eng.PlanRelocate(ctx, domain.RelocateRequest{Provider: "go", EnvKey: "GOBIN", Destination: destBin, RemoveOld: true})
	if err != nil {
		t.Fatalf("PlanRelocate GOBIN: %v", err)
	}
	if !planBin.Destructive {
		t.Fatalf("RemoveOld should mark GOBIN plan destructive")
	}
	if _, err := eng.ApplyAndWait(ctx, planBin.ID); err != nil {
		t.Fatalf("apply GOBIN relocate: %v", err)
	}
	if !core.SamePath(exec.value("GOBIN"), destBin) {
		t.Fatalf("GOBIN = %q, want %s", exec.value("GOBIN"), destBin)
	}
	if got, err := os.ReadFile(filepath.Join(destBin, "tool.exe")); err != nil || string(got) != "binary" {
		t.Fatalf("copied tool mismatch: %q err=%v", string(got), err)
	}
	if _, err := os.Stat(wantBin); !os.IsNotExist(err) {
		t.Fatalf("old GOBIN should be removed (err=%v)", err)
	}
	_ = st

	// Unsupported env key and unknown provider are rejected.
	if _, err := eng.PlanRelocate(ctx, domain.RelocateRequest{Provider: "go", EnvKey: "GOROOT", Destination: filepath.Join(t.TempDir(), "x")}); err == nil || !strings.Contains(err.Error(), "不支持迁移") {
		t.Fatalf("expected unsupported key error, got %v", err)
	}
	if _, err := eng.PlanRelocate(ctx, domain.RelocateRequest{Provider: "missing", EnvKey: "GOPATH", Destination: filepath.Join(t.TempDir(), "x")}); err == nil || !strings.Contains(err.Error(), "未注册") {
		t.Fatalf("expected unknown provider error, got %v", err)
	}
}

func TestRelocateGoEnvOverrideSyncsUserEnv(t *testing.T) {
	ctx := context.Background()
	paths := testPaths(t)
	src := filepath.Join(paths.Home, "gobin-src")
	writeFile(t, filepath.Join(src, "tool.exe"), "binary")
	goenvPath := filepath.Join(paths.ConfigDir, "go", "env")
	writeFile(t, goenvPath, "GOBIN="+src+"\n")

	exec := &fakeGoExec{
		goBin:     filepath.Join(paths.Home, "go", "bin", "go"),
		goenvPath: goenvPath,
		values:    map[string]string{"GOBIN": src},
	}
	provider := &fakeProvider{id: "go", name: "Go"}
	provider.resolveRelocationFn = func(ctx context.Context, rt *core.Runtime, key string) (domain.StorageLocation, bool, error) {
		if !strings.EqualFold(key, "GOBIN") {
			return domain.StorageLocation{}, false, nil
		}
		return domain.StorageLocation{
			Provider: "go", Kind: "tools", Name: "Go 工具二进制",
			Path: rt.Getenv("GOBIN"), Relocatable: true, RelocateKind: "go.gobin", Risk: "medium",
		}, true, nil
	}
	rt := core.NewRuntime(paths, exec, nil, "0.1.0-test")
	eng, st, fe := newEngineWithRuntime(t, paths, rt, provider)
	rt.SetOverrides(map[string]string{"GOBIN": src, "GOPATH": ""})

	dest := filepath.Join(t.TempDir(), "gobin-new")
	plan, err := eng.PlanRelocate(ctx, domain.RelocateRequest{Provider: "go", EnvKey: "GOBIN", Destination: dest})
	if err != nil {
		t.Fatalf("PlanRelocate with env override: %v", err)
	}
	if !strings.Contains(strings.Join(plan.Warnings, "；"), "环境变量覆盖") {
		t.Fatalf("expected env override warning, got %v", plan.Warnings)
	}
	hasEnvStep := false
	for _, step := range plan.Steps {
		if step.Kind == "env" {
			hasEnvStep = true
		}
	}
	if !hasEnvStep {
		t.Fatalf("expected env sync mentioned in steps: %+v", plan.Steps)
	}
	if _, err := eng.ApplyAndWait(ctx, plan.ID); err != nil {
		t.Fatalf("apply GOBIN relocate with env override: %v", err)
	}
	if !core.SamePath(exec.value("GOBIN"), dest) {
		t.Fatalf("GOBIN go env = %q, want %s", exec.value("GOBIN"), dest)
	}
	if got := st.Snapshot().Activation.ExtraEnv["GOBIN"]; !core.SamePath(got, dest) {
		t.Fatalf("ExtraEnv[GOBIN] = %q, want %s", got, dest)
	}
	if got := rt.Getenv("GOBIN"); !core.SamePath(got, dest) {
		t.Fatalf("runtime Getenv(GOBIN) = %q, want %s", got, dest)
	}
	if fe.count() != 1 || !core.SamePath(fe.last().Set["GOBIN"], dest) {
		t.Fatalf("env updates = %d last=%+v", fe.count(), fe.last())
	}

	// Verification failure rolls back both go env and the user environment.
	src2 := filepath.Join(paths.Home, "gobin-src2")
	writeFile(t, filepath.Join(src2, "tool.exe"), "binary2")
	exec.mu.Lock()
	exec.values = map[string]string{"GOBIN": src2}
	exec.mismatchKey = "GOBIN"
	exec.mismatchAt = exec.writes
	exec.mismatch = true
	exec.mu.Unlock()
	rt.SetOverrides(map[string]string{"GOBIN": src2, "GOPATH": ""})
	destFail := filepath.Join(t.TempDir(), "gobin-fail")
	planFail, err := eng.PlanRelocate(ctx, domain.RelocateRequest{Provider: "go", EnvKey: "GOBIN", Destination: destFail})
	if err != nil {
		t.Fatalf("PlanRelocate failure case: %v", err)
	}
	if _, err := eng.ApplyAndWait(ctx, planFail.ID); err == nil || !strings.Contains(err.Error(), "配置校验失败") {
		t.Fatalf("expected verification failure, got %v", err)
	}
	if _, err := os.Stat(destFail); !os.IsNotExist(err) {
		t.Fatalf("failed relocation must clean destination (err=%v)", err)
	}
	if !core.SamePath(exec.value("GOBIN"), src2) {
		t.Fatalf("GOBIN should be reverted to %q, got %q", src2, exec.value("GOBIN"))
	}
	if got := rt.Getenv("GOBIN"); !core.SamePath(got, src2) {
		t.Fatalf("runtime Getenv(GOBIN) after rollback = %q, want %s", got, src2)
	}
}
