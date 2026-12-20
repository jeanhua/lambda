package adopt

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
	"github.com/jeanhua/lambda/internal/planner"
)

func testRuntime(t *testing.T) (*core.Runtime, core.Paths) {
	t.Helper()
	base := t.TempDir()
	paths := core.Paths{
		Home:       filepath.Join(base, "home"),
		ConfigDir:  filepath.Join(base, "config"),
		DataDir:    filepath.Join(base, "data"),
		CacheDir:   filepath.Join(base, "cache"),
		ManagedDir: filepath.Join(base, "data", "toolchains"),
	}
	for _, dir := range []string{paths.Home, paths.ConfigDir, paths.DataDir, paths.CacheDir, paths.ManagedDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	rt := core.NewRuntime(paths, core.NoopExecutor{}, nil, "test")
	rt.GOOS = "windows"
	rt.GOARCH = "amd64"
	return rt, paths
}

func writeAdoptTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o755); err != nil {
		t.Fatal(err)
	}
}

func adoptTestSource(t *testing.T, base string) (source, exe string) {
	t.Helper()
	source = filepath.Join(base, "external", "tool")
	exe = filepath.Join(source, "bin", "tool.exe")
	writeAdoptTestFile(t, exe, "fake-tool")
	writeAdoptTestFile(t, filepath.Join(source, "share", "data.txt"), "data")
	return source, exe
}

func adoptTestOptions(paths core.Paths, source, exe string) Options {
	root := filepath.Join(paths.ManagedDir, "fake")
	target := filepath.Join(root, "1.0.0")
	rel, _ := RelativeExecutable(source, exe)
	return Options{
		Provider:      "fake",
		Name:          "Fake 1.0.0",
		Label:         "Fake 1.0.0",
		Version:       "1.0.0",
		RawVersion:    "fake 1.0.0",
		SourcePath:    source,
		ManagedRoot:   root,
		TargetPath:    target,
		ExecutableRel: rel,
		Activation: &domain.Activation{
			PathDirs: []string{filepath.Join(target, "bin")},
			Env:      map[string]string{"FAKE_HOME": target},
		},
		Details: map[string]string{"home": target},
	}
}

func TestBuildAndApplyCopyPreservesSource(t *testing.T) {
	rt, paths := testRuntime(t)
	source, exe := adoptTestSource(t, t.TempDir())
	opts := adoptTestOptions(paths, source, exe)

	plan, err := Build(context.Background(), rt, opts)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if plan.Operation != "adopt" || plan.Provider != "fake" {
		t.Fatalf("plan metadata = %+v", plan.Plan)
	}
	if plan.Destructive {
		t.Fatalf("plan without RemoveSource must not be destructive")
	}
	if plan.Target == nil || !plan.Target.Managed || plan.Target.Source != "managed" {
		t.Fatalf("target = %+v", plan.Target)
	}
	if plan.Target.Path != opts.TargetPath || plan.Target.Activation == nil {
		t.Fatalf("target path/activation = %+v", plan.Target)
	}
	// Planning must be read-only.
	if _, err := os.Lstat(opts.TargetPath); !os.IsNotExist(err) {
		t.Fatalf("planning created target %s (err=%v)", opts.TargetPath, err)
	}
	if _, err := os.Stat(filepath.Join(opts.TargetPath, "share", "data.txt")); !os.IsNotExist(err) {
		t.Fatalf("planning created files under target")
	}

	res, err := plan.Apply(context.Background(), planner.NopReporter{})
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if _, err := os.Stat(filepath.Join(opts.TargetPath, "bin", "tool.exe")); err != nil {
		t.Fatalf("managed executable missing: %v", err)
	}
	if got, err := os.ReadFile(filepath.Join(opts.TargetPath, "share", "data.txt")); err != nil || string(got) != "data" {
		t.Fatalf("managed data = (%q, %v)", got, err)
	}
	if _, err := os.Stat(exe); err != nil {
		t.Fatalf("source should be preserved: %v", err)
	}
	if len(res.ChangedPaths) != 1 || res.ChangedPaths[0] != opts.TargetPath {
		t.Fatalf("ChangedPaths = %v", res.ChangedPaths)
	}
	if res.Outputs["path"] != opts.TargetPath || res.Outputs["version"] != "1.0.0" {
		t.Fatalf("Outputs = %v", res.Outputs)
	}
	if !strings.Contains(res.Message, "已转入 Lambda 托管") {
		t.Fatalf("Message = %q", res.Message)
	}
}

func TestApplyRemoveSourceDestructive(t *testing.T) {
	rt, paths := testRuntime(t)
	source, exe := adoptTestSource(t, t.TempDir())
	opts := adoptTestOptions(paths, source, exe)
	opts.RemoveSource = true
	plan, err := Build(context.Background(), rt, opts)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if !plan.Destructive {
		t.Fatalf("RemoveSource plan must be destructive")
	}
	res, err := plan.Apply(context.Background(), planner.NopReporter{})
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if _, err := os.Lstat(source); !os.IsNotExist(err) {
		t.Fatalf("source should be removed (err=%v)", err)
	}
	if len(res.ChangedPaths) != 2 || res.ChangedPaths[0] != opts.TargetPath || res.ChangedPaths[1] != source {
		t.Fatalf("ChangedPaths = %v", res.ChangedPaths)
	}
	if !strings.Contains(res.Message, "原安装目录已删除") {
		t.Fatalf("Message = %q", res.Message)
	}
}

func TestApplySourceRemovalFailureKeepsManagedCopy(t *testing.T) {
	rt, paths := testRuntime(t)
	source, exe := adoptTestSource(t, t.TempDir())
	opts := adoptTestOptions(paths, source, exe)
	opts.RemoveSource = true
	opts.RemoveSourceFn = func(context.Context, string, planner.Reporter) error {
		return errors.New("locked")
	}
	plan, err := Build(context.Background(), rt, opts)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	res, err := plan.Apply(context.Background(), planner.NopReporter{})
	if err != nil {
		t.Fatalf("Apply should tolerate source cleanup failure: %v", err)
	}
	if _, err := os.Stat(filepath.Join(opts.TargetPath, "bin", "tool.exe")); err != nil {
		t.Fatalf("managed target missing: %v", err)
	}
	if _, err := os.Stat(source); err != nil {
		t.Fatalf("source directory should remain when removal fails: %v", err)
	}
	if !strings.Contains(res.Message, "警告") || !strings.Contains(res.Message, "locked") {
		t.Fatalf("Message = %q, want cleanup warning", res.Message)
	}
	if len(res.ChangedPaths) != 1 {
		t.Fatalf("ChangedPaths = %v, want only managed target", res.ChangedPaths)
	}
}

func TestApplyVerifyFailureRollsBackStaging(t *testing.T) {
	rt, paths := testRuntime(t)
	source, exe := adoptTestSource(t, t.TempDir())
	opts := adoptTestOptions(paths, source, exe)
	opts.VerifyFn = func(string) error { return errors.New("bad copy") }
	plan, err := Build(context.Background(), rt, opts)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if _, err := plan.Apply(context.Background(), planner.NopReporter{}); err == nil {
		t.Fatalf("Apply should fail verification")
	}
	if _, err := os.Lstat(opts.TargetPath); !os.IsNotExist(err) {
		t.Fatalf("failed adoption left target behind: %v", err)
	}
	entries, err := os.ReadDir(opts.ManagedRoot)
	if err == nil {
		for _, entry := range entries {
			if strings.Contains(entry.Name(), ".adopt-") || entry.Name() == filepath.Base(opts.TargetPath) {
				t.Fatalf("failed adoption left entry %q", entry.Name())
			}
		}
	}
	if _, err := os.Stat(exe); err != nil {
		t.Fatalf("source should remain after failure: %v", err)
	}
}

func TestApplyAfterCommitFailureRemovesTarget(t *testing.T) {
	rt, paths := testRuntime(t)
	source, exe := adoptTestSource(t, t.TempDir())
	opts := adoptTestOptions(paths, source, exe)
	opts.AfterCommit = func(context.Context, string, planner.Reporter) error {
		return errors.New("hook failed")
	}
	plan, err := Build(context.Background(), rt, opts)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if _, err := plan.Apply(context.Background(), planner.NopReporter{}); err == nil || !strings.Contains(err.Error(), "准备托管环境失败") {
		t.Fatalf("Apply error = %v", err)
	}
	if _, err := os.Lstat(opts.TargetPath); !os.IsNotExist(err) {
		t.Fatalf("failed AfterCommit left target behind: %v", err)
	}
}

func TestBuildRejectsTargetConflictAndUnsafePaths(t *testing.T) {
	rt, paths := testRuntime(t)
	source, exe := adoptTestSource(t, t.TempDir())

	conflict := adoptTestOptions(paths, source, exe)
	if err := os.MkdirAll(filepath.Join(conflict.TargetPath, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := Build(context.Background(), rt, conflict); err == nil || !strings.Contains(err.Error(), "已存在") {
		t.Fatalf("target conflict error = %v", err)
	}

	outside := adoptTestOptions(paths, source, exe)
	outside.ManagedRoot = filepath.Join(t.TempDir(), "outside-root")
	outside.TargetPath = filepath.Join(outside.ManagedRoot, "1.0.0")
	if _, err := Build(context.Background(), rt, outside); err == nil || !strings.Contains(err.Error(), "托管根目录") {
		t.Fatalf("outside managed root error = %v", err)
	}

	protected := adoptTestOptions(paths, source, exe)
	protected.SourcePath = paths.Home
	if _, err := Build(context.Background(), rt, protected); err == nil || !strings.Contains(err.Error(), "Lambda") {
		t.Fatalf("protected source error = %v", err)
	}

	missingExe := adoptTestOptions(paths, source, exe)
	missingExe.TargetPath = filepath.Join(missingExe.ManagedRoot, "1.0.1")
	missingExe.ExecutableRel = filepath.Join("bin", "missing.exe")
	if _, err := Build(context.Background(), rt, missingExe); err == nil || !strings.Contains(err.Error(), "可执行文件") {
		t.Fatalf("missing executable error = %v", err)
	}
}

func TestBuildRejectsNonDirectChildTarget(t *testing.T) {
	rt, paths := testRuntime(t)
	source, exe := adoptTestSource(t, t.TempDir())
	opts := adoptTestOptions(paths, source, exe)
	opts.TargetPath = filepath.Join(opts.ManagedRoot, "nested", "1.0.0")
	if _, err := Build(context.Background(), rt, opts); err == nil || !strings.Contains(err.Error(), "直接子目录") {
		t.Fatalf("nested target error = %v", err)
	}
}
