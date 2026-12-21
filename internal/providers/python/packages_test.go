package python

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
	"github.com/jeanhua/lambda/internal/planner"
)

func pipMetadataOutput(entries []pipMetadataEntry) string {
	data, err := json.Marshal(entries)
	if err != nil {
		panic(err)
	}
	return string(data)
}

func joinedArgs(req core.ExecRequest) string {
	return strings.Join(req.Args, " ")
}

func TestGlobalPackagesListsPipPackagesWithOutdated(t *testing.T) {
	exec := &fakeExecutor{look: map[string]string{}}
	rt, paths := newTestRuntime(t, exec, nil)
	root := filepath.Join(paths.ManagedDir, "python", "3.12.7")
	exe, _ := makePythonRoot(t, root, "windows", true)
	requestsDir := filepath.Join(root, "Lib", "site-packages", "requests")
	richDir := filepath.Join(root, "Lib", "site-packages", "rich")
	writeTestFile(t, filepath.Join(requestsDir, "__init__.py"), "x")

	meta := pipMetadataOutput([]pipMetadataEntry{
		{Name: "Rich", Version: "13.0.0", Path: richDir},
		{Name: "requests", Version: "2.32.0", Path: requestsDir},
	})

	var sawOutdated bool
	var metaEnv []string
	exec.run = func(req core.ExecRequest) (core.ExecResult, error) {
		args := joinedArgs(req)
		switch {
		case len(req.Args) == 2 && req.Args[0] == "-c" && req.Args[1] == pipMetadataScript:
			if req.Command != resolveCanonicalPath(exe) {
				t.Errorf("metadata command = %q, want %q", req.Command, resolveCanonicalPath(exe))
			}
			metaEnv = append([]string(nil), req.Env...)
			return core.ExecResult{Stdout: meta}, nil
		case args == "-m pip list --outdated --format=json":
			sawOutdated = true
			return core.ExecResult{Stdout: `[{"name":"requests","version":"2.32.0","latest_version":"2.32.3","latest_filetype":"wheel"}]`}, nil
		default:
			return core.ExecResult{ExitCode: 1}, fmt.Errorf("unexpected command: %s %s", req.Command, args)
		}
	}

	p := &Provider{}
	packages, err := p.GlobalPackages(context.Background(), rt)
	if err != nil {
		t.Fatalf("GlobalPackages: %v", err)
	}
	if !sawOutdated {
		t.Fatalf("expected pip outdated check")
	}
	if len(packages) != 2 {
		t.Fatalf("packages = %+v, want 2", packages)
	}
	// Sorted case-insensitively: requests before Rich.
	reqPkg, richPkg := packages[0], packages[1]
	if reqPkg.Name != "requests" || reqPkg.Version != "2.32.0" || reqPkg.Path != cleanAbs(requestsDir) {
		t.Fatalf("requests package = %+v", reqPkg)
	}
	if reqPkg.Provider != providerID || reqPkg.Manager != pipManager {
		t.Errorf("requests provider/manager = %q/%q", reqPkg.Provider, reqPkg.Manager)
	}
	if reqPkg.Runtime != cleanAbs(root) {
		t.Errorf("requests runtime = %q, want %q", reqPkg.Runtime, cleanAbs(root))
	}
	wantID := core.InstallationID(providerID, canonicalKey(root))
	if reqPkg.InstallationID != wantID {
		t.Errorf("requests installationId = %q, want %q", reqPkg.InstallationID, wantID)
	}
	if reqPkg.LatestVersion != "2.32.3" || !reqPkg.Outdated {
		t.Errorf("requests update status = latest %q outdated %v", reqPkg.LatestVersion, reqPkg.Outdated)
	}
	if richPkg.Name != "Rich" || richPkg.LatestVersion != "13.0.0" || richPkg.Outdated {
		t.Errorf("Rich update status = %+v", richPkg)
	}
	if richPkg.ID == reqPkg.ID || !strings.HasPrefix(richPkg.ID, providerID+":"+pipManager+":Rich:") {
		t.Errorf("unexpected Rich package ID %q", richPkg.ID)
	}

	envOK := false
	pathOK := false
	for _, kv := range metaEnv {
		k, v, _ := strings.Cut(kv, "=")
		if strings.EqualFold(k, "PIP_DISABLE_PIP_VERSION_CHECK") && v == "1" {
			envOK = true
		}
		if strings.EqualFold(k, "PATH") && strings.HasPrefix(v, cleanAbs(root)) {
			pathOK = true
		}
	}
	if !envOK {
		t.Errorf("PIP_DISABLE_PIP_VERSION_CHECK not set in env")
	}
	if !pathOK {
		t.Errorf("runtime bin dir not prepended to PATH")
	}
}

func TestGlobalPackagesPipOutdatedFailureKeepsUpdateUnknown(t *testing.T) {
	exec := &fakeExecutor{look: map[string]string{}}
	rt, _ := newTestRuntime(t, exec, nil)
	root := filepath.Join(tempDir(t), "path-python")
	exe, _ := makePythonRoot(t, root, "windows", true)
	exec.look["python"] = exe
	pkgPath := filepath.Join(root, "Lib", "site-packages", "attrs")
	meta := pipMetadataOutput([]pipMetadataEntry{{Name: "attrs", Version: "23.1.0", Path: pkgPath}})
	exec.run = func(req core.ExecRequest) (core.ExecResult, error) {
		switch joinedArgs(req) {
		case "-c " + pipMetadataScript:
			return core.ExecResult{Stdout: meta}, nil
		case "-m pip list --outdated --format=json":
			return core.ExecResult{ExitCode: 1, Stderr: "network unreachable"}, fmt.Errorf("exit status 1")
		default:
			return core.ExecResult{ExitCode: 1}, fmt.Errorf("unexpected command: %s %s", req.Command, joinedArgs(req))
		}
	}
	p := &Provider{}
	packages, err := p.GlobalPackages(context.Background(), rt)
	if err != nil {
		t.Fatalf("GlobalPackages: %v", err)
	}
	if len(packages) != 1 || packages[0].Name != "attrs" || packages[0].Version != "23.1.0" {
		t.Fatalf("packages = %+v", packages)
	}
	if packages[0].LatestVersion != "" || packages[0].Outdated {
		t.Errorf("update status should stay unknown, got latest=%q outdated=%v", packages[0].LatestVersion, packages[0].Outdated)
	}
	if packages[0].Runtime != cleanAbs(root) {
		t.Errorf("runtime = %q, want %q", packages[0].Runtime, cleanAbs(root))
	}
}

func TestGlobalPackagesInvalidMetadataOutput(t *testing.T) {
	exec := &fakeExecutor{look: map[string]string{}}
	rt, _ := newTestRuntime(t, exec, nil)
	root := filepath.Join(tempDir(t), "path-python")
	exe, _ := makePythonRoot(t, root, "windows", true)
	exec.look["python"] = exe
	exec.run = func(req core.ExecRequest) (core.ExecResult, error) {
		return core.ExecResult{Stdout: "not json"}, nil
	}
	p := &Provider{}
	if _, err := p.GlobalPackages(context.Background(), rt); err == nil || !strings.Contains(err.Error(), "解析 pip 全局包列表失败") {
		t.Fatalf("expected parse error, got %v", err)
	}
}

func TestGlobalPackagesNoPythonRuntime(t *testing.T) {
	exec := &fakeExecutor{look: map[string]string{}}
	rt, _ := newTestRuntime(t, exec, nil)
	p := &Provider{}
	if _, err := p.GlobalPackages(context.Background(), rt); err == nil || !strings.Contains(err.Error(), "未找到 Python 运行时") {
		t.Fatalf("expected missing runtime error, got %v", err)
	}
}

func TestValidatePipPackageName(t *testing.T) {
	valid := []string{"requests", "scikit-learn", "zope.interface", "Pillow", "a", "A1", "foo_bar-baz.qux"}
	for _, name := range valid {
		if !validPipPackageName(name) {
			t.Errorf("validPipPackageName(%q) = false, want true", name)
		}
	}
	invalid := []string{"", " ", "-requests", ".hidden", "_private", "bad name", "foo/bar", "foo\\bar", "foo;rm", "foo@1.0", "requests\n", "café", "foo-", "foo."}
	for _, name := range invalid {
		if validPipPackageName(name) {
			t.Errorf("validPipPackageName(%q) = true, want false", name)
		}
	}
}

func TestValidatePipPackageForAction(t *testing.T) {
	cases := []struct {
		name string
		pkg  domain.GlobalPackage
		want string
	}{
		{"wrong provider", domain.GlobalPackage{Provider: "node", Manager: "pip", Name: "requests"}, "Python 提供方"},
		{"wrong manager", domain.GlobalPackage{Provider: providerID, Manager: "npm", Name: "requests"}, "仅支持管理 pip 全局包"},
		{"unsafe name", domain.GlobalPackage{Provider: providerID, Manager: "pip", Name: "--upgrade"}, "无效的 pip 包名"},
	}
	for _, tc := range cases {
		err := validatePackageForAction(tc.pkg)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want %q", tc.name, err, tc.want)
		}
	}
	if err := validatePackageForAction(domain.GlobalPackage{Provider: providerID, Manager: pipManager, Name: "requests"}); err != nil {
		t.Errorf("valid package rejected: %v", err)
	}
}

func TestPipNormalizeName(t *testing.T) {
	cases := map[string]string{
		"Requests":         "requests",
		"zope.interface":   "zope-interface",
		"foo_bar__baz":     "foo-bar-baz",
		"  Foo.-_Bar  ":    "foo-bar",
		"":                 "",
		"already-normal-1": "already-normal-1",
	}
	for in, want := range cases {
		if got := pipNormalizeName(in); got != want {
			t.Errorf("pipNormalizeName(%q) = %q, want %q", in, got, want)
		}
	}
}

type pipTestEnv struct {
	rt        *core.Runtime
	exe       string
	root      string
	installed map[string]string
	calls     []string
}

func newPipTestEnv(t *testing.T) *pipTestEnv {
	t.Helper()
	exec := &fakeExecutor{look: map[string]string{}}
	rt, paths := newTestRuntime(t, exec, nil)
	root := filepath.Join(paths.ManagedDir, "python", "3.12.7")
	exe, _ := makePythonRoot(t, root, "windows", true)
	id := core.InstallationID(providerID, canonicalKey(root))
	rt.SetSelected(providerID, domain.Installation{
		ID:         id,
		Provider:   providerID,
		Name:       "Python 3.12.7",
		Version:    "3.12.7",
		Path:       root,
		Executable: exe,
		Source:     sourceManaged,
		Managed:    true,
	})
	env := &pipTestEnv{
		rt:        rt,
		exe:       resolveCanonicalPath(exe),
		root:      root,
		installed: map[string]string{},
	}
	exec.run = func(req core.ExecRequest) (core.ExecResult, error) {
		if req.Command != env.exe {
			return core.ExecResult{ExitCode: 1}, fmt.Errorf("unexpected command: %s %s", req.Command, joinedArgs(req))
		}
		args := joinedArgs(req)
		env.calls = append(env.calls, args)
		if len(req.Args) == 2 && req.Args[0] == "-c" && req.Args[1] == pipMetadataScript {
			entries := make([]pipMetadataEntry, 0, len(env.installed))
			for name, version := range env.installed {
				entries = append(entries, pipMetadataEntry{
					Name:    name,
					Version: version,
					Path:    filepath.Join(root, "Lib", "site-packages", strings.ToLower(name)),
				})
			}
			return core.ExecResult{Stdout: pipMetadataOutput(entries)}, nil
		}
		return core.ExecResult{ExitCode: 1}, fmt.Errorf("unexpected command: %s %s", req.Command, args)
	}
	return env
}

func (e *pipTestEnv) pkg(name, version, latest string, outdated bool) domain.GlobalPackage {
	pkgPath := filepath.Join(e.root, "Lib", "site-packages", strings.ToLower(name))
	return domain.GlobalPackage{
		ID:             core.PackageID(providerID, pipManager, name, version, pkgPath),
		Provider:       providerID,
		Manager:        pipManager,
		Name:           name,
		Version:        version,
		Path:           pkgPath,
		Runtime:        e.root,
		InstallationID: core.InstallationID(providerID, canonicalKey(e.root)),
		LatestVersion:  latest,
		Outdated:       outdated,
	}
}

func TestPlanUninstallPipPackage(t *testing.T) {
	env := newPipTestEnv(t)
	env.installed["requests"] = "2.31.0"
	// Let the fake executor perform the uninstall when invoked.
	fakeRun := env.rt.Exec.(*fakeExecutor).run
	env.rt.Exec.(*fakeExecutor).run = func(req core.ExecRequest) (core.ExecResult, error) {
		if joinedArgs(req) == "-m pip uninstall -y requests" {
			env.calls = append(env.calls, joinedArgs(req))
			delete(env.installed, "requests")
			return core.ExecResult{Stdout: "Successfully uninstalled requests"}, nil
		}
		return fakeRun(req)
	}

	p := &Provider{}
	ctx := context.Background()
	plan, err := p.PlanUninstallPackage(ctx, env.rt, env.pkg("requests", "2.31.0", "", false))
	if err != nil {
		t.Fatalf("PlanUninstallPackage: %v", err)
	}
	if !plan.Destructive || plan.Provider != providerID || plan.Operation != "package.uninstall" {
		t.Fatalf("plan metadata = %+v", plan.Plan)
	}
	if !strings.Contains(plan.Title, "卸载全局 pip 包 requests") {
		t.Errorf("Title = %q", plan.Title)
	}
	if len(plan.Steps) != 2 || plan.Steps[0].Target != "pip uninstall -y requests" {
		t.Errorf("Steps = %+v", plan.Steps)
	}
	res, err := plan.Apply(ctx, planner.NopReporter{})
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if res.Outputs["package"] != "requests" || res.Outputs["version"] != "2.31.0" || res.Outputs["verified"] != "true" {
		t.Errorf("Outputs = %+v", res.Outputs)
	}
	if len(res.ChangedPaths) != 1 || res.ChangedPaths[0] != env.pkg("requests", "2.31.0", "", false).Path {
		t.Errorf("ChangedPaths = %+v", res.ChangedPaths)
	}
	wantRun := false
	for _, call := range env.calls {
		if call == "-m pip uninstall -y requests" {
			wantRun = true
		}
	}
	if !wantRun {
		t.Errorf("calls = %+v, want pip uninstall", env.calls)
	}
	if _, ok := env.installed["requests"]; ok {
		t.Errorf("package still installed after apply")
	}
}

func TestPlanUninstallPipPackageVerificationFails(t *testing.T) {
	env := newPipTestEnv(t)
	env.installed["requests"] = "2.31.0"
	fakeRun := env.rt.Exec.(*fakeExecutor).run
	env.rt.Exec.(*fakeExecutor).run = func(req core.ExecRequest) (core.ExecResult, error) {
		if joinedArgs(req) == "-m pip uninstall -y requests" {
			env.calls = append(env.calls, joinedArgs(req))
			return core.ExecResult{Stdout: "ok"}, nil
		}
		return fakeRun(req)
	}
	p := &Provider{}
	plan, err := p.PlanUninstallPackage(context.Background(), env.rt, env.pkg("requests", "2.31.0", "", false))
	if err != nil {
		t.Fatalf("PlanUninstallPackage: %v", err)
	}
	if _, err := plan.Apply(context.Background(), planner.NopReporter{}); err == nil || !strings.Contains(err.Error(), "卸载校验失败") {
		t.Fatalf("Apply error = %v, want verification failure", err)
	}
}

func TestPlanUninstallPipPackageValidation(t *testing.T) {
	env := newPipTestEnv(t)
	env.installed["requests"] = "2.31.0"
	p := &Provider{}
	bad := env.pkg("requests", "2.31.0", "", false)
	bad.Manager = "npm"
	if _, err := p.PlanUninstallPackage(context.Background(), env.rt, bad); err == nil || !strings.Contains(err.Error(), "仅支持管理 pip 全局包") {
		t.Fatalf("err = %v, want manager validation", err)
	}
	if _, err := p.PlanUninstallPackage(context.Background(), nil, env.pkg("requests", "2.31.0", "", false)); err == nil || !strings.Contains(err.Error(), "缺少运行时") {
		t.Fatalf("err = %v, want missing runtime", err)
	}
	// Package that is no longer installed is rejected during planning.
	if _, err := p.PlanUninstallPackage(context.Background(), env.rt, env.pkg("missing", "1.0.0", "", false)); err == nil || !strings.Contains(err.Error(), "未安装或已被移除") {
		t.Fatalf("err = %v, want not installed", err)
	}
}

func TestPlanUpgradePipPackage(t *testing.T) {
	env := newPipTestEnv(t)
	env.installed["requests"] = "2.31.0"
	fakeRun := env.rt.Exec.(*fakeExecutor).run
	env.rt.Exec.(*fakeExecutor).run = func(req core.ExecRequest) (core.ExecResult, error) {
		if joinedArgs(req) == "-m pip install --upgrade --no-input requests" {
			env.calls = append(env.calls, joinedArgs(req))
			env.installed["requests"] = "2.32.3"
			return core.ExecResult{Stdout: "Successfully installed requests-2.32.3"}, nil
		}
		return fakeRun(req)
	}
	p := &Provider{}
	ctx := context.Background()
	pkg := env.pkg("requests", "2.31.0", "2.32.3", true)
	plan, err := p.PlanUpgradePackage(ctx, env.rt, pkg)
	if err != nil {
		t.Fatalf("PlanUpgradePackage: %v", err)
	}
	if plan.Provider != providerID || plan.Operation != "package.upgrade" || plan.Destructive {
		t.Fatalf("plan metadata = %+v", plan.Plan)
	}
	if !strings.Contains(plan.Title, "升级全局 pip 包 requests") {
		t.Errorf("Title = %q", plan.Title)
	}
	if len(plan.Steps) != 2 || plan.Steps[0].Target != "pip install --upgrade requests" {
		t.Errorf("Steps = %+v", plan.Steps)
	}
	res, err := plan.Apply(ctx, planner.NopReporter{})
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if res.Outputs["package"] != "requests" || res.Outputs["previousVersion"] != "2.31.0" ||
		res.Outputs["version"] != "2.32.3" || res.Outputs["verified"] != "true" {
		t.Errorf("Outputs = %+v", res.Outputs)
	}
	if !strings.Contains(res.Message, "2.31.0 → 2.32.3") {
		t.Errorf("Message = %q", res.Message)
	}
	if len(res.ChangedPaths) != 1 || res.ChangedPaths[0] != pkg.Path {
		t.Errorf("ChangedPaths = %+v", res.ChangedPaths)
	}
	if env.installed["requests"] != "2.32.3" {
		t.Errorf("fake install not applied: %+v", env.installed)
	}
}

func TestPlanUpgradePipPackageAlreadyLatest(t *testing.T) {
	env := newPipTestEnv(t)
	env.installed["requests"] = "2.32.3"
	p := &Provider{}
	_, err := p.PlanUpgradePackage(context.Background(), env.rt, env.pkg("requests", "2.32.3", "2.32.3", false))
	if err == nil || !strings.Contains(err.Error(), "已是最新版本") {
		t.Fatalf("err = %v, want already latest", err)
	}
}

func TestPlanUpgradePipPackageFailureSurfacesOutput(t *testing.T) {
	env := newPipTestEnv(t)
	env.installed["requests"] = "2.31.0"
	fakeRun := env.rt.Exec.(*fakeExecutor).run
	env.rt.Exec.(*fakeExecutor).run = func(req core.ExecRequest) (core.ExecResult, error) {
		if joinedArgs(req) == "-m pip install --upgrade --no-input requests" {
			env.calls = append(env.calls, joinedArgs(req))
			return core.ExecResult{ExitCode: 1, Stderr: "ERROR: No matching distribution found for requests"}, fmt.Errorf("exit status 1")
		}
		return fakeRun(req)
	}
	p := &Provider{}
	plan, err := p.PlanUpgradePackage(context.Background(), env.rt, env.pkg("requests", "2.31.0", "2.32.3", true))
	if err != nil {
		t.Fatalf("PlanUpgradePackage: %v", err)
	}
	if _, err := plan.Apply(context.Background(), planner.NopReporter{}); err == nil || !strings.Contains(err.Error(), "No matching distribution") {
		t.Fatalf("Apply error = %v, want pip stderr detail", err)
	}
}
