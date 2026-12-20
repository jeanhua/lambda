package flutter

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
	"github.com/jeanhua/lambda/internal/planner"
)

type pubCmdState struct {
	pkgs               map[string]string
	calls              []core.ExecRequest
	listErr            error
	failDeactivate     bool
	failActivate       bool
	keepOnDeactivate   bool
	failListAfterDeact bool
	activateVersion    string
}

func (s *pubCmdState) handle(req core.ExecRequest) (core.ExecResult, error) {
	s.calls = append(s.calls, req)
	if len(req.Args) < 3 || req.Args[0] != "pub" || req.Args[1] != "global" {
		return core.ExecResult{ExitCode: 1}, fmt.Errorf("unexpected args: %v", req.Args)
	}
	switch req.Args[2] {
	case "list":
		if s.listErr != nil {
			return core.ExecResult{ExitCode: 1, Stderr: s.listErr.Error()}, s.listErr
		}
		if s.failListAfterDeact {
			return core.ExecResult{ExitCode: 1, Stderr: "list failed"}, errors.New("list failed")
		}
		names := make([]string, 0, len(s.pkgs))
		for name := range s.pkgs {
			names = append(names, name)
		}
		sort.Strings(names)
		var b strings.Builder
		for _, name := range names {
			fmt.Fprintf(&b, "%s %s\n", name, s.pkgs[name])
		}
		return core.ExecResult{Stdout: b.String()}, nil
	case "deactivate":
		if len(req.Args) != 4 {
			return core.ExecResult{ExitCode: 1}, fmt.Errorf("bad deactivate args: %v", req.Args)
		}
		if s.failDeactivate {
			return core.ExecResult{ExitCode: 1, Stderr: "deactivate failed"}, errors.New("exit status 1")
		}
		if !s.keepOnDeactivate {
			delete(s.pkgs, req.Args[3])
		}
		return core.ExecResult{Stdout: "Deactivated package " + req.Args[3] + ".\n"}, nil
	case "activate":
		if len(req.Args) != 4 {
			return core.ExecResult{ExitCode: 1}, fmt.Errorf("bad activate args: %v", req.Args)
		}
		if s.failActivate {
			return core.ExecResult{ExitCode: 1, Stderr: "activate failed"}, errors.New("exit status 1")
		}
		next := s.activateVersion
		if next == "" {
			next = "99.0.0"
		}
		s.pkgs[req.Args[3]] = next
		return core.ExecResult{Stdout: "Activated " + req.Args[3] + " " + next + ".\n"}, nil
	default:
		return core.ExecResult{ExitCode: 1}, fmt.Errorf("unexpected subcommand: %v", req.Args)
	}
}

func newPubTestEnv(t *testing.T, state *pubCmdState) (*Provider, *core.Runtime, core.Paths, string) {
	t.Helper()
	exec := &fakeExecutor{look: map[string]string{}, run: state.handle}
	rt, paths := newTestRuntime(t, exec, nil)
	rootDir := filepath.Join(paths.ManagedDir, "flutter", "3.32.0")
	makeFlutterRoot(t, rootDir, "windows", "3.32.0", "3.8.1", true)
	cacheDir := filepath.Join(t.TempDir(), "pub-cache")
	ov := rt.Overrides()
	ov["PUB_CACHE"] = cacheDir
	rt.SetOverrides(ov)
	return NewWithBase("http://invalid.invalid/releases"), rt, paths, rootDir
}

func TestGlobalPackagesPub(t *testing.T) {
	state := &pubCmdState{pkgs: map[string]string{"dart_style": "2.3.6", "protoc_plugin": "21.1.2"}}
	p, rt, _, rootDir := newPubTestEnv(t, state)
	pkgs, err := p.GlobalPackages(context.Background(), rt)
	if err != nil {
		t.Fatalf("GlobalPackages: %v", err)
	}
	if len(pkgs) != 2 || pkgs[0].Name != "dart_style" || pkgs[1].Name != "protoc_plugin" {
		t.Fatalf("packages = %+v", pkgs)
	}
	for _, pkg := range pkgs {
		if pkg.Provider != providerID || pkg.Manager != "pub" || pkg.Version == "" {
			t.Errorf("package = %+v", pkg)
		}
		if !core.SamePath(pkg.Runtime, rootDir) {
			t.Errorf("runtime = %q, want %q", pkg.Runtime, rootDir)
		}
		if !strings.HasPrefix(pkg.ID, providerID+":pub:"+pkg.Name+":") {
			t.Errorf("package id = %q", pkg.ID)
		}
		if pkg.InstallationID != core.InstallationID(providerID, core.CanonicalPath(rootDir)) {
			t.Errorf("installation id = %q", pkg.InstallationID)
		}
		if !strings.HasSuffix(filepath.ToSlash(pkg.Path), "/global_packages/"+pkg.Name) {
			t.Errorf("package path = %q", pkg.Path)
		}
	}
	if len(state.calls) != 1 {
		t.Fatalf("calls = %+v", state.calls)
	}
	req := state.calls[0]
	if filepath.Base(req.Command) != "dart.exe" && filepath.Base(req.Command) != "dart" {
		t.Errorf("command = %q", req.Command)
	}
	if !envHas(req.Env, "FLUTTER_ROOT", rootDir) {
		t.Errorf("env missing FLUTTER_ROOT: %v", req.Env)
	}
	binDir := filepath.Join(rootDir, "bin")
	pathFound := false
	for _, kv := range req.Env {
		k, v, ok := strings.Cut(kv, "=")
		if !ok || !strings.EqualFold(k, "PATH") {
			continue
		}
		pathFound = true
		sep := string(os.PathListSeparator)
		if isWindows(effectiveGOOS(rt)) {
			sep = ";"
		}
		parts := strings.Split(v, sep)
		if len(parts) == 0 || !core.SamePath(parts[0], binDir) {
			t.Errorf("PATH first entry = %v, want %q", parts, binDir)
		}
	}
	if !pathFound {
		t.Errorf("env missing PATH: %v", req.Env)
	}

	if _, err := p.GlobalPackages(context.Background(), nil); err == nil {
		t.Error("expected nil runtime error")
	}
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := p.GlobalPackages(canceled, rt); !errors.Is(err, context.Canceled) {
		t.Errorf("canceled error = %v", err)
	}
	// List failure surfaces.
	state.listErr = errors.New("boom")
	if _, err := p.GlobalPackages(context.Background(), rt); err == nil || !strings.Contains(err.Error(), "读取全局 pub 包列表失败") {
		t.Errorf("list error = %v", err)
	}
	state.listErr = nil

	// No runtime at all.
	emptyExec := &fakeExecutor{look: map[string]string{}}
	rtEmpty, _ := newTestRuntime(t, emptyExec, nil)
	if _, err := p.GlobalPackages(context.Background(), rtEmpty); err == nil || !strings.Contains(err.Error(), "未找到 Flutter/Dart 运行时") {
		t.Errorf("missing runtime error = %v", err)
	}
}

func TestPlanUninstallPackagePub(t *testing.T) {
	state := &pubCmdState{pkgs: map[string]string{"dart_style": "2.3.6", "protoc_plugin": "21.1.2"}}
	p, rt, _, rootDir := newPubTestEnv(t, state)
	pkgs, err := p.GlobalPackages(context.Background(), rt)
	if err != nil {
		t.Fatalf("GlobalPackages: %v", err)
	}
	target := pkgs[0]
	plan, err := p.PlanUninstallPackage(context.Background(), rt, target)
	if err != nil {
		t.Fatalf("PlanUninstallPackage: %v", err)
	}
	if !plan.Destructive || plan.Operation != "package.uninstall" || !strings.Contains(plan.Title, "卸载全局 pub 包 dart_style") {
		t.Errorf("plan = %+v", plan.Plan)
	}
	if len(plan.Steps) != 2 {
		t.Errorf("steps = %+v", plan.Steps)
	}
	if state.pkgs["dart_style"] == "" {
		t.Fatal("planning must not uninstall")
	}
	res, err := plan.Apply(context.Background(), planner.NopReporter{})
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	if _, still := state.pkgs["dart_style"]; still {
		t.Fatal("package still active after apply")
	}
	if state.pkgs["protoc_plugin"] == "" {
		t.Fatal("unrelated package removed")
	}
	if res.Outputs["package"] != "dart_style" || res.Outputs["version"] != "2.3.6" || res.Outputs["verified"] != "true" || res.Outputs["runtime"] != rootDir {
		t.Errorf("outputs = %+v", res.Outputs)
	}
	if !strings.Contains(res.Message, "全局 pub 包 dart_style 已卸载") {
		t.Errorf("message = %q", res.Message)
	}
	if len(res.ChangedPaths) != 1 || res.ChangedPaths[0] != target.Path {
		t.Errorf("changed paths = %v", res.ChangedPaths)
	}
	foundDeactivate := false
	for _, call := range state.calls {
		if len(call.Args) == 4 && call.Args[2] == "deactivate" && call.Args[3] == "dart_style" {
			foundDeactivate = true
		}
	}
	if !foundDeactivate {
		t.Errorf("calls = %+v", state.calls)
	}

	// Failure paths.
	for _, tc := range []struct {
		name string
		set  func()
		want string
	}{
		{"deactivate command fails", func() { state.failDeactivate = true }, "卸载全局 pub 包 protoc_plugin 失败"},
		{"verification still lists package", func() { state.failDeactivate = false; state.keepOnDeactivate = true }, "卸载校验失败"},
	} {
		tc.set()
		plan, err := p.PlanUninstallPackage(context.Background(), rt, pkgs[1])
		if err != nil {
			t.Fatalf("%s: PlanUninstallPackage: %v", tc.name, err)
		}
		if _, err := plan.Apply(context.Background(), planner.NopReporter{}); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want %q", tc.name, err, tc.want)
		}
	}
	state.failDeactivate = false
	state.keepOnDeactivate = false

	// Invalid packages and missing installed package.
	badProvider := target
	badProvider.Provider = "node"
	if _, err := p.PlanUninstallPackage(context.Background(), rt, badProvider); err == nil || !strings.Contains(err.Error(), "不是 Flutter 提供方") {
		t.Errorf("bad provider err = %v", err)
	}
	badManager := target
	badManager.Manager = "npm"
	if _, err := p.PlanUninstallPackage(context.Background(), rt, badManager); err == nil || !strings.Contains(err.Error(), "仅支持管理 pub") {
		t.Errorf("bad manager err = %v", err)
	}
	badName := target
	badName.Name = "../evil"
	if _, err := p.PlanUninstallPackage(context.Background(), rt, badName); err == nil || !strings.Contains(err.Error(), "无效的 pub 包名") {
		t.Errorf("bad name err = %v", err)
	}
	missing := target
	missing.Name = "missing_pkg"
	if _, err := p.PlanUninstallPackage(context.Background(), rt, missing); err == nil || !strings.Contains(err.Error(), "未安装") {
		t.Errorf("missing pkg err = %v", err)
	}
	if _, err := p.PlanUninstallPackage(context.Background(), nil, target); err == nil {
		t.Error("expected nil runtime error")
	}
}

func TestPlanUpgradePackagePub(t *testing.T) {
	state := &pubCmdState{pkgs: map[string]string{"protoc_plugin": "21.1.2"}, activateVersion: "22.0.0"}
	p, rt, _, rootDir := newPubTestEnv(t, state)
	pkgs, err := p.GlobalPackages(context.Background(), rt)
	if err != nil || len(pkgs) != 1 {
		t.Fatalf("GlobalPackages = %+v err=%v", pkgs, err)
	}
	pkg := pkgs[0]
	plan, err := p.PlanUpgradePackage(context.Background(), rt, pkg)
	if err != nil {
		t.Fatalf("PlanUpgradePackage: %v", err)
	}
	if plan.Operation != "package.upgrade" || plan.Destructive || !strings.Contains(plan.Title, "升级全局 pub 包 protoc_plugin") {
		t.Errorf("plan = %+v", plan.Plan)
	}
	if state.pkgs["protoc_plugin"] != "21.1.2" {
		t.Fatal("planning must not upgrade")
	}
	res, err := plan.Apply(context.Background(), planner.NopReporter{})
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	if state.pkgs["protoc_plugin"] != "22.0.0" {
		t.Fatalf("version after upgrade = %q", state.pkgs["protoc_plugin"])
	}
	if res.Outputs["previousVersion"] != "21.1.2" || res.Outputs["version"] != "22.0.0" || res.Outputs["verified"] != "true" {
		t.Errorf("outputs = %+v", res.Outputs)
	}
	if !strings.Contains(res.Message, "21.1.2 → 22.0.0") {
		t.Errorf("message = %q", res.Message)
	}
	if len(res.ChangedPaths) != 1 || res.ChangedPaths[0] != pkg.Path || res.Outputs["runtime"] != rootDir {
		t.Errorf("result = %+v", res)
	}
	foundActivate := false
	for _, call := range state.calls {
		if len(call.Args) == 4 && call.Args[2] == "activate" && call.Args[3] == "protoc_plugin" {
			foundActivate = true
		}
	}
	if !foundActivate {
		t.Errorf("calls = %+v", state.calls)
	}

	// Already latest when LatestVersion matches current version.
	latest := pkg
	latest.Version = "22.0.0"
	latest.LatestVersion = "22.0.0"
	latest.Outdated = false
	if _, err := p.PlanUpgradePackage(context.Background(), rt, latest); err == nil || !strings.Contains(err.Error(), "已是最新版本") {
		t.Errorf("latest err = %v", err)
	}
	// Re-activating the same version still reports success with a clear message.
	currentPkg := pkg
	currentPkg.Version = "22.0.0"
	plan2, err := p.PlanUpgradePackage(context.Background(), rt, currentPkg)
	if err != nil {
		t.Fatalf("PlanUpgradePackage same version: %v", err)
	}
	res2, err := plan2.Apply(context.Background(), planner.NopReporter{})
	if err != nil {
		t.Fatalf("apply same version: %v", err)
	}
	if !strings.Contains(res2.Message, "已是最新版本 22.0.0") {
		t.Errorf("same-version message = %q", res2.Message)
	}

	// Activate failure.
	state.failActivate = true
	planFail, err := p.PlanUpgradePackage(context.Background(), rt, currentPkg)
	if err != nil {
		t.Fatalf("PlanUpgradePackage failure case: %v", err)
	}
	if _, err := planFail.Apply(context.Background(), planner.NopReporter{}); err == nil || !strings.Contains(err.Error(), "升级全局 pub 包 protoc_plugin 失败") {
		t.Errorf("activate failure err = %v", err)
	}
	state.failActivate = false

	// Missing package on verify.
	missing := pkg
	missing.Name = "missing_pkg"
	if _, err := p.PlanUpgradePackage(context.Background(), rt, missing); err == nil || !strings.Contains(err.Error(), "未安装") {
		t.Errorf("missing upgrade err = %v", err)
	}
	// Verification failure after successful command (list fails).
	planListFail, err := p.PlanUpgradePackage(context.Background(), rt, currentPkg)
	if err != nil {
		t.Fatalf("plan list failure case: %v", err)
	}
	state.failListAfterDeact = true
	res3, err := planListFail.Apply(context.Background(), planner.NopReporter{})
	state.failListAfterDeact = false
	if err != nil {
		t.Fatalf("apply with list failure: %v", err)
	}
	if res3.Outputs["verified"] != "false" || !strings.Contains(res3.Message, "未能验证新版本") {
		t.Errorf("list failure result = %+v", res3)
	}
}

func TestParsePubGlobalListAndPackageNames(t *testing.T) {
	entries := parsePubGlobalList("No active package.\n\nfoo_bar 1.2.3\nbaz 0.0.1\nbad/name 2.0.0\n-nope 1.0.0\nfoo_bar 9.9.9\nonlyone\n")
	if len(entries) != 2 || entries[0].Name != "baz" || entries[1].Name != "foo_bar" || entries[1].Version != "1.2.3" {
		t.Fatalf("entries = %+v", entries)
	}
	for _, name := range []string{"foo", "foo_bar", "Foo.Bar-1"} {
		if !validPackageName(name) {
			t.Errorf("validPackageName(%q) = false", name)
		}
	}
	for _, name := range []string{"", " foo", "foo/bar", `foo\bar`, "-foo", ".foo", "..", "foo bar", "foo\nbar"} {
		if validPackageName(name) {
			t.Errorf("validPackageName(%q) = true", name)
		}
	}

	// Global package resolution falls back to pkg.Runtime when nothing else is installed.
	state := &pubCmdState{pkgs: map[string]string{"tool_x": "1.0.0"}}
	exec := &fakeExecutor{look: map[string]string{}, run: state.handle}
	rt, _ := newTestRuntime(t, exec, nil)
	customRoot := filepath.Join(t.TempDir(), "custom-sdk")
	makeFlutterRoot(t, customRoot, "windows", "3.29.0", "3.7.0", true)
	ov := rt.Overrides()
	ov["PUB_CACHE"] = filepath.Join(t.TempDir(), "cache")
	rt.SetOverrides(ov)
	p := NewWithBase("http://invalid.invalid/releases")
	pkgs, err := p.GlobalPackages(context.Background(), rt)
	if err == nil {
		t.Fatalf("expected missing runtime error, got packages %+v", pkgs)
	}
	// Package action resolves the runtime from pkg.Runtime / InstallationID fallback.
	state.pkgs = map[string]string{"tool_x": "1.0.0"}
	pkg := domain.GlobalPackage{Provider: providerID, Manager: "pub", Name: "tool_x", Version: "1.0.0", Runtime: customRoot}
	plan, err := p.PlanUpgradePackage(context.Background(), rt, pkg)
	if err != nil {
		t.Fatalf("PlanUpgradePackage custom runtime: %v", err)
	}
	if _, err := plan.Apply(context.Background(), planner.NopReporter{}); err != nil {
		t.Fatalf("apply custom runtime: %v", err)
	}
	if len(state.calls) == 0 || !strings.Contains(state.calls[len(state.calls)-1].Command, customRoot) {
		t.Errorf("custom runtime command = %+v", state.calls)
	}
	if _, err := os.Stat(filepath.Join(customRoot, "bin", "flutter.bat")); err != nil {
		t.Errorf("custom sdk missing: %v", err)
	}
}
