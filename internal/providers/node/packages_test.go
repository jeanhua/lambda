package node

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
	"github.com/jeanhua/lambda/internal/planner"
)

func setupSelectedRuntime(t *testing.T, rt *core.Runtime, version string) (domain.Installation, string, string) {
	t.Helper()
	root := filepath.Join(rt.Paths.ManagedDir, "node", version)
	exe, npm := createNodeRoot(t, root, rt.GOOS, true)
	inst := domain.Installation{
		ID:         core.InstallationID(providerID, core.CanonicalPath(root)),
		Provider:   providerID,
		Name:       nodeDisplayName,
		Version:    version,
		Path:       root,
		Executable: exe,
		Source:     "managed",
		Managed:    true,
		Activation: activationFor(root, rt.GOOS),
	}
	rt.SetSelected(providerID, inst)
	return inst, root, npm
}

func TestGlobalPackages(t *testing.T) {
	exec := &fakeExecutor{}
	rt, _ := newTestRuntime(t, exec)
	inst, root, npm := setupSelectedRuntime(t, rt, "24.16.0")
	prefix := filepath.Join(rt.Paths.Home, "npm-global")

	lsJSON := `{
		"name": "lib",
		"version": "1.0.0",
		"dependencies": {
			"typescript": {"version": "5.6.3"},
			"@angular/cli": {"version": "18.2.0"},
			"bad name": {"version": "1.0.0"},
			"-evil": {"version": "1.0.0"},
			"..": {"version": "1.0.0"},
			"with/slash": {"version": "1.0.0"}
		}
	}`
	var lsCall, prefixCall *core.ExecRequest
	exec.runFunc = func(ctx context.Context, req core.ExecRequest) (core.ExecResult, error) {
		if normCmdPath(req.Command) != normCmdPath(npm) {
			return core.ExecResult{ExitCode: 1}, fmt.Errorf("unexpected executable %s", req.Command)
		}
		call := req
		switch strings.Join(req.Args, " ") {
		case "prefix -g":
			prefixCall = &call
			return core.ExecResult{Stdout: prefix + "\n"}, nil
		case "ls -g --depth=0 --json":
			lsCall = &call
			return core.ExecResult{Stdout: lsJSON}, nil
		case "outdated -g --json --depth=0":
			// npm exits non-zero when outdated packages are found.
			return core.ExecResult{
				Stdout:   `{"typescript":{"current":"5.6.3","wanted":"5.6.3","latest":"5.7.2"}}`,
				ExitCode: 1,
			}, errors.New("exit status 1")
		default:
			return core.ExecResult{ExitCode: 1}, fmt.Errorf("unexpected args %v", req.Args)
		}
	}

	p := &Provider{distBase: defaultDistBase}
	packages, err := p.GlobalPackages(context.Background(), rt)
	if err != nil {
		t.Fatalf("GlobalPackages: %v", err)
	}
	if len(packages) != 2 {
		t.Fatalf("got %d packages: %+v", len(packages), packages)
	}
	wantNames := []string{"@angular/cli", "typescript"}
	wantVersions := []string{"18.2.0", "5.6.3"}
	modulesRoot := globalModulesRoot(prefix, rt.GOOS)
	for i, name := range wantNames {
		pkg := packages[i]
		wantPath := filepath.Join(modulesRoot, filepath.FromSlash(name))
		if pkg.Name != name || pkg.Version != wantVersions[i] {
			t.Errorf("package[%d] = %+v, want %s@%s", i, pkg, name, wantVersions[i])
		}
		if pkg.Provider != providerID || pkg.Manager != "npm" {
			t.Errorf("package[%d] provider/manager = %s/%s", i, pkg.Provider, pkg.Manager)
		}
		if pkg.Path != wantPath {
			t.Errorf("package[%d].Path = %q, want %q", i, pkg.Path, wantPath)
		}
		if pkg.Runtime != prefix {
			t.Errorf("package[%d].Runtime = %q, want %q", i, pkg.Runtime, prefix)
		}
		if pkg.InstallationID != inst.ID {
			t.Errorf("package[%d].InstallationID = %q, want %q", i, pkg.InstallationID, inst.ID)
		}
		if wantID := core.PackageID(providerID, "npm", name, wantVersions[i], wantPath); pkg.ID != wantID {
			t.Errorf("package[%d].ID = %q, want %q", i, pkg.ID, wantID)
		}
		if pkg.SizeBytes != 0 {
			t.Errorf("package[%d].SizeBytes = %d, want 0", i, pkg.SizeBytes)
		}
	}
	if packages[0].LatestVersion != "18.2.0" || packages[0].Outdated {
		t.Errorf("@angular/cli update status = latest %q outdated %v, want current", packages[0].LatestVersion, packages[0].Outdated)
	}
	if packages[1].LatestVersion != "5.7.2" || !packages[1].Outdated {
		t.Errorf("typescript update status = latest %q outdated %v, want outdated 5.7.2", packages[1].LatestVersion, packages[1].Outdated)
	}
	if prefixCall == nil || prefixCall.Timeout <= 0 || prefixCall.Timeout > 20*time.Second {
		t.Errorf("prefix call = %+v", prefixCall)
	}
	if lsCall == nil || lsCall.Timeout <= 0 || lsCall.Timeout < 10*time.Second {
		t.Errorf("ls call = %+v", lsCall)
	}
	if lsCall != nil {
		val, ok := envValue(lsCall.Env, "PATH", rt.GOOS)
		wantPrefix := nodeBinDir(root, rt.GOOS) + pathListSeparator(rt.GOOS)
		if !ok || !strings.HasPrefix(val, wantPrefix) {
			t.Errorf("ls env PATH = %q (found=%v), want prefix %q", val, ok, wantPrefix)
		}
	}
}

func TestGlobalPackagesPrefixFallbackAndWarnings(t *testing.T) {
	exec := &fakeExecutor{}
	rt, _ := newTestRuntime(t, exec)
	_, root, npm := setupSelectedRuntime(t, rt, "24.16.0")
	lsJSON := `{"dependencies":{"typescript":{"version":"5.6.3"}}}`

	exec.runFunc = func(ctx context.Context, req core.ExecRequest) (core.ExecResult, error) {
		if normCmdPath(req.Command) != normCmdPath(npm) {
			return core.ExecResult{ExitCode: 1}, fmt.Errorf("unexpected executable %s", req.Command)
		}
		switch strings.Join(req.Args, " ") {
		case "prefix -g":
			return core.ExecResult{Stdout: "", Stderr: "npm ERR! code ENOENT", ExitCode: 1}, errors.New("exit status 1")
		case "ls -g --depth=0 --json":
			// Real npm ls can exit non-zero because of warnings while stdout is valid JSON.
			return core.ExecResult{Stdout: lsJSON, Stderr: "npm warn EBADENGINE Unsupported engine", ExitCode: 1}, errors.New("exit status 1")
		case "outdated -g --json --depth=0":
			return core.ExecResult{Stdout: `{"error":{"code":"ECONNREFUSED","summary":"registry unreachable"}}`, Stderr: "npm ERR! network", ExitCode: 1}, errors.New("exit status 1")
		default:
			return core.ExecResult{ExitCode: 1}, fmt.Errorf("unexpected args %v", req.Args)
		}
	}

	p := &Provider{distBase: defaultDistBase}
	packages, err := p.GlobalPackages(context.Background(), rt)
	if err != nil {
		t.Fatalf("GlobalPackages: %v", err)
	}
	if len(packages) != 1 {
		t.Fatalf("packages = %+v", packages)
	}
	pkg := packages[0]
	if pkg.Name != "typescript" || pkg.Version != "5.6.3" {
		t.Errorf("pkg = %+v", pkg)
	}
	if pkg.LatestVersion != "" || pkg.Outdated {
		t.Errorf("failed update check should leave status unknown, got latest=%q outdated=%v", pkg.LatestVersion, pkg.Outdated)
	}
	if pkg.Runtime != root {
		t.Errorf("Runtime = %q, want fallback root %q", pkg.Runtime, root)
	}
	wantPath := filepath.Join(globalModulesRoot(root, rt.GOOS), "typescript")
	if pkg.Path != wantPath {
		t.Errorf("Path = %q, want %q", pkg.Path, wantPath)
	}
}

func TestGlobalPackagesErrors(t *testing.T) {
	t.Run("parse error", func(t *testing.T) {
		exec := &fakeExecutor{}
		rt, _ := newTestRuntime(t, exec)
		_, _, npm := setupSelectedRuntime(t, rt, "24.16.0")
		exec.runFunc = func(ctx context.Context, req core.ExecRequest) (core.ExecResult, error) {
			if normCmdPath(req.Command) != normCmdPath(npm) {
				return core.ExecResult{ExitCode: 1}, fmt.Errorf("unexpected executable %s", req.Command)
			}
			if strings.Join(req.Args, " ") == "prefix -g" {
				return core.ExecResult{ExitCode: 1}, errors.New("prefix failed")
			}
			return core.ExecResult{Stdout: `{"dependencies": {`, Stderr: "npm warn something", ExitCode: 1}, errors.New("exit status 1")
		}
		p := &Provider{distBase: defaultDistBase}
		_, err := p.GlobalPackages(context.Background(), rt)
		if err == nil || !strings.Contains(err.Error(), "解析全局 npm 包列表失败") {
			t.Fatalf("error = %v", err)
		}
	})

	t.Run("empty output failure", func(t *testing.T) {
		exec := &fakeExecutor{}
		rt, _ := newTestRuntime(t, exec)
		_, _, npm := setupSelectedRuntime(t, rt, "24.16.0")
		exec.runFunc = func(ctx context.Context, req core.ExecRequest) (core.ExecResult, error) {
			if normCmdPath(req.Command) != normCmdPath(npm) {
				return core.ExecResult{ExitCode: 1}, fmt.Errorf("unexpected executable %s", req.Command)
			}
			if strings.Join(req.Args, " ") == "prefix -g" {
				return core.ExecResult{ExitCode: 1}, errors.New("prefix failed")
			}
			return core.ExecResult{Stderr: "npm ERR! network", ExitCode: 1}, errors.New("exit status 1")
		}
		p := &Provider{distBase: defaultDistBase}
		_, err := p.GlobalPackages(context.Background(), rt)
		if err == nil || !strings.Contains(err.Error(), "读取全局 npm 包列表失败") {
			t.Fatalf("error = %v", err)
		}
	})

	t.Run("no runtime", func(t *testing.T) {
		exec := &fakeExecutor{}
		rt, _ := newTestRuntime(t, exec)
		p := &Provider{distBase: defaultDistBase}
		_, err := p.GlobalPackages(context.Background(), rt)
		if err == nil || err.Error() != "未找到 Node.js/npm 运行时" {
			t.Fatalf("error = %v", err)
		}
	})
}

func TestValidPackageName(t *testing.T) {
	valid := []string{"typescript", "lodash", "a", "0xabc", "_legacy", "a.b-c_d", "@angular/cli", "@types/node", "@scope/pkg.js", "@my.scope/pkg_name-1"}
	for _, name := range valid {
		if !validPackageName(name) {
			t.Errorf("validPackageName(%q) = false, want true", name)
		}
	}
	invalid := []string{
		"", "-evil", " evil", "evil ", "has space", "a/b", "../x", "..", ".", ".hidden",
		"@scope", "@scope/", "@/pkg", "@-scope/pkg", "@scope/-pkg", "@scope/pkg/extra",
		"@scope//pkg", "a\\b", "@scope/pkg\\x", "@scope/.hidden", "@scope/..", "中文", "pkg@1.0.0",
	}
	for _, name := range invalid {
		if validPackageName(name) {
			t.Errorf("validPackageName(%q) = true, want false", name)
		}
	}
}

func marshalNpmLs(installed map[string]string) string {
	deps := map[string]map[string]string{}
	for name, version := range installed {
		deps[name] = map[string]string{"version": version}
	}
	data, _ := json.Marshal(map[string]any{"name": "lib", "dependencies": deps})
	return string(data)
}

func TestPlanUninstallPackage(t *testing.T) {
	exec := &fakeExecutor{}
	rt, _ := newTestRuntime(t, exec)
	inst, root, npm := setupSelectedRuntime(t, rt, "24.16.0")
	prefix := filepath.Join(rt.Paths.Home, "npm-global")

	installed := map[string]string{"typescript": "5.6.3", "@angular/cli": "18.2.0"}
	failUninstall := false
	noopUninstall := false
	failList := false
	var uninstallCalls []core.ExecRequest
	var mu sync.Mutex

	exec.runFunc = func(ctx context.Context, req core.ExecRequest) (core.ExecResult, error) {
		if normCmdPath(req.Command) != normCmdPath(npm) {
			return core.ExecResult{ExitCode: 1}, fmt.Errorf("unexpected executable %s", req.Command)
		}
		args := strings.Join(req.Args, " ")
		switch {
		case args == "prefix -g":
			return core.ExecResult{Stdout: prefix + "\n"}, nil
		case args == "ls -g --depth=0 --json":
			mu.Lock()
			fail := failList
			payload := marshalNpmLs(installed)
			mu.Unlock()
			if fail {
				return core.ExecResult{Stderr: "npm ERR! list failed", ExitCode: 1}, errors.New("exit status 1")
			}
			return core.ExecResult{Stdout: payload}, nil
		case args == "outdated -g --json --depth=0":
			return core.ExecResult{Stdout: "{}"}, nil
		case len(req.Args) == 3 && req.Args[0] == "uninstall" && req.Args[1] == "-g" && req.Args[2] == "typescript":
			uninstallCalls = append(uninstallCalls, req)
			mu.Lock()
			defer mu.Unlock()
			if failUninstall {
				return core.ExecResult{Stderr: "npm ERR! uninstall failed", ExitCode: 1}, errors.New("exit status 1")
			}
			if !noopUninstall {
				delete(installed, "typescript")
			}
			return core.ExecResult{Stdout: "removed 1 package"}, nil
		default:
			return core.ExecResult{ExitCode: 1}, fmt.Errorf("unexpected args %v", req.Args)
		}
	}

	p := &Provider{distBase: defaultDistBase}
	packages, err := p.GlobalPackages(context.Background(), rt)
	if err != nil {
		t.Fatalf("GlobalPackages: %v", err)
	}
	var ts domain.GlobalPackage
	for _, pkg := range packages {
		if pkg.Name == "typescript" {
			ts = pkg
		}
	}
	if ts.Name == "" {
		t.Fatalf("typescript package not listed: %+v", packages)
	}
	if ts.InstallationID != inst.ID {
		t.Errorf("pkg InstallationID = %q, want %q", ts.InstallationID, inst.ID)
	}

	// Validation errors.
	badProvider := ts
	badProvider.Provider = "rust"
	if _, err := p.PlanUninstallPackage(context.Background(), rt, badProvider); err == nil {
		t.Error("expected provider validation error")
	}
	badManager := ts
	badManager.Manager = "cargo"
	if _, err := p.PlanUninstallPackage(context.Background(), rt, badManager); err == nil {
		t.Error("expected manager validation error")
	}
	badName := ts
	badName.Name = "-rf"
	if _, err := p.PlanUninstallPackage(context.Background(), rt, badName); err == nil {
		t.Error("expected name validation error")
	}

	// The package must still be installed.
	stale := ts
	stale.Name = "not-installed"
	if _, err := p.PlanUninstallPackage(context.Background(), rt, stale); err == nil || !strings.Contains(err.Error(), "未安装") {
		t.Errorf("stale package error = %v", err)
	}
	failList = true
	if _, err := p.PlanUninstallPackage(context.Background(), rt, ts); err == nil || !strings.Contains(err.Error(), "无法验证") {
		t.Errorf("list verification error = %v", err)
	}
	failList = false

	plan, err := p.PlanUninstallPackage(context.Background(), rt, ts)
	if err != nil {
		t.Fatalf("PlanUninstallPackage: %v", err)
	}
	if !plan.Destructive || plan.Operation != "package.uninstall" || plan.Provider != providerID {
		t.Errorf("plan metadata = destructive:%v %s/%s", plan.Destructive, plan.Provider, plan.Operation)
	}
	if !strings.Contains(plan.Title, "typescript") || !strings.Contains(plan.Summary, "typescript") {
		t.Errorf("plan title/summary = %q / %q", plan.Title, plan.Summary)
	}
	if plan.Steps == nil || len(plan.Steps) < 2 {
		t.Errorf("Steps = %+v", plan.Steps)
	}

	// Command failure must surface npm stderr.
	failUninstall = true
	if _, err := plan.Apply(context.Background(), planner.NopReporter{}); err == nil || !strings.Contains(err.Error(), "uninstall failed") {
		t.Errorf("uninstall failure error = %v", err)
	}
	failUninstall = false
	if _, ok := installed["typescript"]; !ok {
		t.Fatal("failed uninstall must not remove package from state")
	}

	// A successful command that leaves the package listed must fail verification.
	noopUninstall = true
	if _, err := plan.Apply(context.Background(), planner.NopReporter{}); err == nil || !strings.Contains(err.Error(), "卸载校验失败") {
		t.Errorf("verification error = %v", err)
	}
	noopUninstall = false

	result, err := plan.Apply(context.Background(), planner.NopReporter{})
	if err != nil {
		t.Fatalf("Apply uninstall: %v", err)
	}
	if result.Outputs["verified"] != "true" || result.Outputs["package"] != "typescript" {
		t.Errorf("outputs = %+v", result.Outputs)
	}
	if len(result.ChangedPaths) != 1 || result.ChangedPaths[0] != ts.Path {
		t.Errorf("ChangedPaths = %+v", result.ChangedPaths)
	}
	if _, ok := installed["typescript"]; ok {
		t.Error("package still present after uninstall")
	}
	if len(uninstallCalls) == 0 {
		t.Fatal("npm uninstall was never executed")
	}
	for _, call := range uninstallCalls {
		if strings.Join(call.Args, " ") != "uninstall -g typescript" {
			t.Errorf("uninstall args = %v", call.Args)
		}
		if call.Timeout <= 30*time.Second {
			t.Errorf("uninstall timeout = %v, want a longer install timeout", call.Timeout)
		}
		val, ok := envValue(call.Env, "PATH", rt.GOOS)
		wantPrefix := nodeBinDir(root, rt.GOOS) + pathListSeparator(rt.GOOS)
		if !ok || !strings.HasPrefix(val, wantPrefix) {
			t.Errorf("uninstall env PATH = %q (found=%v), want prefix %q", val, ok, wantPrefix)
		}
	}

	// After uninstall the same package request is rejected.
	if _, err := p.PlanUninstallPackage(context.Background(), rt, ts); err == nil || !strings.Contains(err.Error(), "未安装") {
		t.Errorf("post-uninstall plan error = %v", err)
	}
}

func TestPlanUpgradePackage(t *testing.T) {
	exec := &fakeExecutor{}
	rt, _ := newTestRuntime(t, exec)
	_, _, npm := setupSelectedRuntime(t, rt, "24.16.0")
	prefix := filepath.Join(rt.Paths.Home, "npm-global")

	installed := map[string]string{"typescript": "5.6.3"}
	failInstall := false
	failList := false
	var installCalls []core.ExecRequest
	var mu sync.Mutex

	exec.runFunc = func(ctx context.Context, req core.ExecRequest) (core.ExecResult, error) {
		if normCmdPath(req.Command) != normCmdPath(npm) {
			return core.ExecResult{ExitCode: 1}, fmt.Errorf("unexpected executable %s", req.Command)
		}
		args := strings.Join(req.Args, " ")
		switch {
		case args == "prefix -g":
			return core.ExecResult{Stdout: prefix + "\n"}, nil
		case args == "ls -g --depth=0 --json":
			mu.Lock()
			fail := failList
			payload := marshalNpmLs(installed)
			mu.Unlock()
			if fail {
				return core.ExecResult{Stderr: "npm ERR! list failed", ExitCode: 1}, errors.New("exit status 1")
			}
			return core.ExecResult{Stdout: payload}, nil
		case args == "outdated -g --json --depth=0":
			return core.ExecResult{Stdout: `{"typescript":{"current":"5.6.3","wanted":"5.6.3","latest":"5.7.2"}}`, ExitCode: 1}, errors.New("exit status 1")
		case args == "install -g typescript@latest":
			installCalls = append(installCalls, req)
			mu.Lock()
			defer mu.Unlock()
			if failInstall {
				return core.ExecResult{Stderr: "npm ERR! install failed", ExitCode: 1}, errors.New("exit status 1")
			}
			installed["typescript"] = "5.7.2"
			return core.ExecResult{Stdout: "changed 1 package"}, nil
		default:
			return core.ExecResult{ExitCode: 1}, fmt.Errorf("unexpected args %v", req.Args)
		}
	}

	p := &Provider{distBase: defaultDistBase}
	packages, err := p.GlobalPackages(context.Background(), rt)
	if err != nil || len(packages) != 1 {
		t.Fatalf("GlobalPackages = (%+v, %v)", packages, err)
	}
	pkg := packages[0]

	plan, err := p.PlanUpgradePackage(context.Background(), rt, pkg)
	if err != nil {
		t.Fatalf("PlanUpgradePackage: %v", err)
	}
	if plan.Operation != "package.upgrade" || plan.Provider != providerID || plan.Destructive {
		t.Errorf("plan metadata = %s/%s destructive=%v", plan.Provider, plan.Operation, plan.Destructive)
	}
	if !strings.Contains(plan.Title, "typescript") || !strings.Contains(plan.Summary, "5.6.3") {
		t.Errorf("plan title/summary = %q / %q", plan.Title, plan.Summary)
	}
	if plan.Steps == nil || len(plan.Steps) < 2 {
		t.Errorf("Steps = %+v", plan.Steps)
	}

	failInstall = true
	if _, err := plan.Apply(context.Background(), planner.NopReporter{}); err == nil || !strings.Contains(err.Error(), "install failed") {
		t.Errorf("upgrade failure error = %v", err)
	}
	failInstall = false
	if installed["typescript"] != "5.6.3" {
		t.Fatalf("failed install changed state: %v", installed)
	}

	result, err := plan.Apply(context.Background(), planner.NopReporter{})
	if err != nil {
		t.Fatalf("Apply upgrade: %v", err)
	}
	if result.Outputs["version"] != "5.7.2" || result.Outputs["previousVersion"] != "5.6.3" || result.Outputs["verified"] != "true" {
		t.Errorf("outputs = %+v", result.Outputs)
	}
	if !strings.Contains(result.Message, "5.7.2") {
		t.Errorf("message = %q", result.Message)
	}
	if len(installCalls) == 0 {
		t.Fatal("npm install was never executed")
	}
	for _, call := range installCalls {
		if strings.Join(call.Args, " ") != "install -g typescript@latest" {
			t.Errorf("install args = %v", call.Args)
		}
		if call.Timeout <= time.Minute {
			t.Errorf("install timeout = %v, want a long timeout", call.Timeout)
		}
	}

	// When post-install verification cannot read the list, the upgrade still succeeds.
	plan2, err := p.PlanUpgradePackage(context.Background(), rt, pkg)
	if err != nil {
		t.Fatalf("PlanUpgradePackage (unverified): %v", err)
	}
	failList = true
	result, err = plan2.Apply(context.Background(), planner.NopReporter{})
	if err != nil {
		t.Fatalf("Apply upgrade (unverified): %v", err)
	}
	if result.Outputs["verified"] != "false" {
		t.Errorf("expected verified=false, got %+v", result.Outputs)
	}
	if !strings.Contains(result.Message, "未能验证") {
		t.Errorf("unverified message = %q", result.Message)
	}
	failList = false

	// Not installed package is rejected.
	missing := pkg
	missing.Name = "definitely-not-installed"
	if _, err := p.PlanUpgradePackage(context.Background(), rt, missing); err == nil || !strings.Contains(err.Error(), "未安装") {
		t.Errorf("missing package error = %v", err)
	}
}

func TestRuntimeSelectionFallbacks(t *testing.T) {
	t.Run("path node when nothing selected", func(t *testing.T) {
		exec := &fakeExecutor{}
		rt, base := newTestRuntime(t, exec)
		extRoot := filepath.Join(base, "path-node")
		extExe, extNpm := createNodeRoot(t, extRoot, rt.GOOS, true)
		exec.lookPaths = map[string]string{"node": extExe}
		prefix := filepath.Join(base, "prefix")
		exec.runFunc = func(ctx context.Context, req core.ExecRequest) (core.ExecResult, error) {
			if normCmdPath(req.Command) != normCmdPath(extNpm) {
				return core.ExecResult{ExitCode: 1}, fmt.Errorf("unexpected executable %s", req.Command)
			}
			switch strings.Join(req.Args, " ") {
			case "prefix -g":
				return core.ExecResult{Stdout: prefix + "\n"}, nil
			case "ls -g --depth=0 --json":
				return core.ExecResult{Stdout: `{"dependencies":{"yarn":{"version":"1.22.22"}}}`}, nil
			case "outdated -g --json --depth=0":
				return core.ExecResult{Stdout: "{}"}, nil
			default:
				return core.ExecResult{ExitCode: 1}, fmt.Errorf("unexpected args %v", req.Args)
			}
		}
		p := &Provider{distBase: defaultDistBase}
		packages, err := p.GlobalPackages(context.Background(), rt)
		if err != nil {
			t.Fatalf("GlobalPackages: %v", err)
		}
		if len(packages) != 1 || packages[0].Runtime != prefix {
			t.Fatalf("packages = %+v", packages)
		}
		wantID := core.InstallationID(providerID, core.CanonicalPath(extRoot))
		if packages[0].InstallationID != wantID {
			t.Errorf("InstallationID = %q, want %q", packages[0].InstallationID, wantID)
		}
	})

	t.Run("first managed installation when no PATH node", func(t *testing.T) {
		exec := &fakeExecutor{}
		rt, _ := newTestRuntime(t, exec)
		oldRoot := filepath.Join(rt.Paths.ManagedDir, "node", "22.14.0")
		newRoot := filepath.Join(rt.Paths.ManagedDir, "node", "24.16.0")
		createNodeRoot(t, oldRoot, rt.GOOS, true)
		_, newNpm := createNodeRoot(t, newRoot, rt.GOOS, true)
		prefix := filepath.Join(rt.Paths.Home, "prefix")
		exec.runFunc = func(ctx context.Context, req core.ExecRequest) (core.ExecResult, error) {
			if normCmdPath(req.Command) != normCmdPath(newNpm) {
				return core.ExecResult{ExitCode: 1}, fmt.Errorf("unexpected executable %s", req.Command)
			}
			switch strings.Join(req.Args, " ") {
			case "prefix -g":
				return core.ExecResult{Stdout: prefix + "\n"}, nil
			case "ls -g --depth=0 --json":
				return core.ExecResult{Stdout: `{"dependencies":{}}`}, nil
			default:
				return core.ExecResult{ExitCode: 1}, fmt.Errorf("unexpected args %v", req.Args)
			}
		}
		p := &Provider{distBase: defaultDistBase}
		packages, err := p.GlobalPackages(context.Background(), rt)
		if err != nil {
			t.Fatalf("GlobalPackages: %v", err)
		}
		if len(packages) != 0 {
			t.Fatalf("expected empty packages, got %+v", packages)
		}
		if packages == nil {
			t.Error("GlobalPackages should return a non-nil slice")
		}
	})

	t.Run("matches package installation id when selection cleared", func(t *testing.T) {
		exec := &fakeExecutor{}
		rt, _ := newTestRuntime(t, exec)
		oldRoot := filepath.Join(rt.Paths.ManagedDir, "node", "22.14.0")
		newRoot := filepath.Join(rt.Paths.ManagedDir, "node", "24.16.0")
		oldExe, oldNpm := createNodeRoot(t, oldRoot, rt.GOOS, true)
		createNodeRoot(t, newRoot, rt.GOOS, true)
		oldID := core.InstallationID(providerID, core.CanonicalPath(oldRoot))
		rt.SetSelected(providerID, domain.Installation{
			ID: oldID, Provider: providerID, Version: "22.14.0", Path: oldRoot, Executable: oldExe,
			Source: "managed", Managed: true, Activation: activationFor(oldRoot, rt.GOOS),
		})
		prefix := filepath.Join(rt.Paths.Home, "prefix")
		installed := map[string]string{"typescript": "5.6.3"}
		usedOldNpm := false
		exec.runFunc = func(ctx context.Context, req core.ExecRequest) (core.ExecResult, error) {
			if normCmdPath(req.Command) == normCmdPath(oldNpm) {
				usedOldNpm = true
			}
			switch {
			case normCmdPath(req.Command) == normCmdPath(oldNpm) && strings.Join(req.Args, " ") == "prefix -g":
				return core.ExecResult{Stdout: prefix + "\n"}, nil
			case normCmdPath(req.Command) == normCmdPath(oldNpm) && strings.Join(req.Args, " ") == "ls -g --depth=0 --json":
				return core.ExecResult{Stdout: marshalNpmLs(installed)}, nil
			case normCmdPath(req.Command) == normCmdPath(oldNpm) && strings.Join(req.Args, " ") == "outdated -g --json --depth=0":
				return core.ExecResult{Stdout: "{}"}, nil
			case normCmdPath(req.Command) == normCmdPath(oldNpm) && strings.Join(req.Args, " ") == "uninstall -g typescript":
				return core.ExecResult{Stdout: "removed"}, nil
			default:
				return core.ExecResult{ExitCode: 1}, fmt.Errorf("unexpected command %s %v", req.Command, req.Args)
			}
		}
		p := &Provider{distBase: defaultDistBase}
		packages, err := p.GlobalPackages(context.Background(), rt)
		if err != nil || len(packages) != 1 {
			t.Fatalf("GlobalPackages = (%+v, %v)", packages, err)
		}
		pkg := packages[0]
		rt.ClearSelected(providerID)
		usedOldNpm = false
		// Uninstall succeeds but verification would still list typescript; we only
		// assert that the runtime chosen was the one from InstallationID.
		if _, err := p.PlanUninstallPackage(context.Background(), rt, pkg); err != nil {
			t.Fatalf("PlanUninstallPackage: %v", err)
		}
		if !usedOldNpm {
			t.Error("runtime was not resolved from pkg.InstallationID")
		}
	})

	t.Run("manager installation id when no selected or path runtime", func(t *testing.T) {
		exec := &fakeExecutor{}
		rt, _ := newTestRuntime(t, exec)
		nvmBase := filepath.Join(t.TempDir(), "nvm")
		var root string
		if rt.GOOS == "windows" {
			overrideEnv(rt, map[string]string{"NVM_HOME": nvmBase})
			root = filepath.Join(nvmBase, "v22.14.0")
		} else {
			overrideEnv(rt, map[string]string{"NVM_DIR": nvmBase})
			root = filepath.Join(nvmBase, "versions", "node", "v22.14.0")
		}
		exe, npm := createNodeRoot(t, root, rt.GOOS, true)
		nvmID := core.InstallationID(providerID, core.CanonicalPath(root))
		prefix := filepath.Join(rt.Paths.Home, "nvm-npm-global")
		installed := map[string]string{"typescript": "5.6.3"}
		exec.runFunc = func(ctx context.Context, req core.ExecRequest) (core.ExecResult, error) {
			if normCmdPath(req.Command) == normCmdPath(exe) && strings.Join(req.Args, " ") == "--version" {
				return core.ExecResult{Stdout: "v22.14.0\n"}, nil
			}
			if normCmdPath(req.Command) != normCmdPath(npm) {
				return core.ExecResult{ExitCode: 1}, fmt.Errorf("unexpected executable %s %v", req.Command, req.Args)
			}
			switch strings.Join(req.Args, " ") {
			case "prefix -g":
				return core.ExecResult{Stdout: prefix + "\n"}, nil
			case "ls -g --depth=0 --json":
				return core.ExecResult{Stdout: marshalNpmLs(installed)}, nil
			case "uninstall -g typescript":
				delete(installed, "typescript")
				return core.ExecResult{Stdout: "removed"}, nil
			default:
				return core.ExecResult{ExitCode: 1}, fmt.Errorf("unexpected args %v", req.Args)
			}
		}
		modulesRoot := globalModulesRoot(prefix, rt.GOOS)
		p := &Provider{distBase: defaultDistBase}
		pkg := domain.GlobalPackage{
			ID:             core.PackageID(providerID, "npm", "typescript", "5.6.3", filepath.Join(modulesRoot, "typescript")),
			Provider:       providerID,
			Manager:        "npm",
			Name:           "typescript",
			Version:        "5.6.3",
			Path:           filepath.Join(modulesRoot, "typescript"),
			Runtime:        prefix,
			InstallationID: nvmID,
		}
		plan, err := p.PlanUninstallPackage(context.Background(), rt, pkg)
		if err != nil {
			t.Fatalf("PlanUninstallPackage via manager installation: %v", err)
		}
		if _, err := plan.Apply(context.Background(), planner.NopReporter{}); err != nil {
			t.Fatalf("Apply uninstall via manager installation: %v", err)
		}
		if _, ok := installed["typescript"]; ok {
			t.Error("package still installed after uninstall")
		}
	})
}

func TestParseNpmOutdatedJSON(t *testing.T) {
	latest, err := parseNpmOutdatedJSON(`{"typescript":{"current":"5.6.3","wanted":"5.6.3","latest":"5.7.2"},"@angular/cli":{"current":"18.1.0","wanted":"18.2.0","latest":"18.2.0"}}`)
	if err != nil {
		t.Fatalf("parseNpmOutdatedJSON: %v", err)
	}
	if latest["typescript"] != "5.7.2" || latest["@angular/cli"] != "18.2.0" || len(latest) != 2 {
		t.Errorf("latest = %+v", latest)
	}

	empty, err := parseNpmOutdatedJSON("{}")
	if err != nil || len(empty) != 0 {
		t.Errorf("empty output = (%+v, %v)", empty, err)
	}

	wrapped, err := parseNpmOutdatedJSON("warning text\n{\"typescript\":{\"latest\":\"5.7.2\"}}\n")
	if err != nil || wrapped["typescript"] != "5.7.2" {
		t.Errorf("wrapped output = (%+v, %v)", wrapped, err)
	}

	for name, out := range map[string]string{
		"empty":   "",
		"invalid": "not json",
		"error":   `{"error":{"code":"ECONNREFUSED","summary":"refused"}}`,
		"null":    "null",
		"array":   "[]",
	} {
		if got, err := parseNpmOutdatedJSON(out); err == nil {
			t.Errorf("%s input should fail, got %+v", name, got)
		}
	}
}

func TestPlanUpgradePackageUpToDate(t *testing.T) {
	exec := &fakeExecutor{}
	rt, _ := newTestRuntime(t, exec)
	_, _, npm := setupSelectedRuntime(t, rt, "24.16.0")
	prefix := filepath.Join(rt.Paths.Home, "npm-global")

	installed := map[string]string{"typescript": "5.7.2"}
	outdatedOut := "{}"
	outdatedErr := error(nil)
	var outdatedCalls int
	var mu sync.Mutex

	exec.runFunc = func(ctx context.Context, req core.ExecRequest) (core.ExecResult, error) {
		if normCmdPath(req.Command) != normCmdPath(npm) {
			return core.ExecResult{ExitCode: 1}, fmt.Errorf("unexpected executable %s", req.Command)
		}
		args := strings.Join(req.Args, " ")
		switch args {
		case "prefix -g":
			return core.ExecResult{Stdout: prefix + "\n"}, nil
		case "ls -g --depth=0 --json":
			mu.Lock()
			payload := marshalNpmLs(installed)
			mu.Unlock()
			return core.ExecResult{Stdout: payload}, nil
		case "outdated -g --json --depth=0":
			mu.Lock()
			outdatedCalls++
			out, err := outdatedOut, outdatedErr
			mu.Unlock()
			return core.ExecResult{Stdout: out, ExitCode: 1}, err
		default:
			return core.ExecResult{ExitCode: 1}, fmt.Errorf("unexpected args %v", req.Args)
		}
	}

	p := &Provider{distBase: defaultDistBase}
	packages, err := p.GlobalPackages(context.Background(), rt)
	if err != nil || len(packages) != 1 {
		t.Fatalf("GlobalPackages = (%+v, %v)", packages, err)
	}
	if outdatedCalls != 1 {
		t.Fatalf("outdated calls = %d, want 1", outdatedCalls)
	}
	if packages[0].LatestVersion != "5.7.2" || packages[0].Outdated {
		t.Fatalf("up-to-date package = %+v", packages[0])
	}
	if _, err := p.PlanUpgradePackage(context.Background(), rt, packages[0]); err == nil || !strings.Contains(err.Error(), "已是最新版本") {
		t.Errorf("up-to-date upgrade error = %v", err)
	}

	// A reported latest that differs from the installed version is still upgradable.
	mu.Lock()
	outdatedOut = `{"typescript":{"current":"5.7.2","wanted":"5.7.2","latest":"5.8.0"}}`
	outdatedErr = errors.New("exit status 1")
	mu.Unlock()
	packages, err = p.GlobalPackages(context.Background(), rt)
	if err != nil || len(packages) != 1 {
		t.Fatalf("GlobalPackages = (%+v, %v)", packages, err)
	}
	if packages[0].LatestVersion != "5.8.0" || !packages[0].Outdated {
		t.Fatalf("outdated package = %+v", packages[0])
	}
	if _, err := p.PlanUpgradePackage(context.Background(), rt, packages[0]); err != nil {
		t.Errorf("outdated upgrade error = %v", err)
	}

	// Unknown update status (registry failure) must not hide the upgrade action.
	mu.Lock()
	outdatedOut = `{"error":{"code":"ECONNREFUSED"}}`
	outdatedErr = errors.New("exit status 1")
	mu.Unlock()
	packages, err = p.GlobalPackages(context.Background(), rt)
	if err != nil || len(packages) != 1 {
		t.Fatalf("GlobalPackages = (%+v, %v)", packages, err)
	}
	if packages[0].LatestVersion != "" || packages[0].Outdated {
		t.Fatalf("unknown-status package = %+v", packages[0])
	}
	if _, err := p.PlanUpgradePackage(context.Background(), rt, packages[0]); err != nil {
		t.Errorf("unknown-status upgrade error = %v", err)
	}
}
