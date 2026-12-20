package uv

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
)

func TestGlobalPackagesAndToolActions(t *testing.T) {
	ctx := context.Background()
	exec := &fakeExecutor{look: map[string]string{}}
	rt, paths := newTestRuntime(t, exec, nil)
	uvDir := filepath.Join(resolveCanonicalPath(t.TempDir()), "uvbin")
	uvExe := filepath.Join(uvDir, "uv.exe")
	writeTestFile(t, uvExe, "stub-uv")
	exec.look["uv"] = uvExe

	blackPath := filepath.Join(paths.Home, "tools", "black")
	flaskPath := filepath.Join(paths.Home, "tools", "flask")
	initialList := "black v24.2.0 (" + blackPath + ")\n" +
		"- black (" + filepath.Join(paths.Home, "bin", "black.exe") + ")\n" +
		"- blackd (" + filepath.Join(paths.Home, "bin", "blackd.exe") + ")\n" +
		"flask v3.0.2 (" + flaskPath + ")\n"
	upgradedList := "black v25.0.0 (" + blackPath + ")\n" +
		"flask v3.0.2 (" + flaskPath + ")\n"
	listOutput := initialList
	listKey := execKey(uvExe, "tool", "list", "--show-paths")
	exec.run = func(_ context.Context, req core.ExecRequest) (core.ExecResult, error) {
		k := execKey(req.Command, req.Args...)
		switch k {
		case listKey:
			return core.ExecResult{Stdout: listOutput}, nil
		case execKey(uvExe, "tool", "uninstall", "black"):
			listOutput = "flask v3.0.2 (" + flaskPath + ")\n"
			return core.ExecResult{}, nil
		case execKey(uvExe, "tool", "upgrade", "black"):
			listOutput = upgradedList
			return core.ExecResult{}, nil
		default:
			return core.ExecResult{ExitCode: 1}, fmt.Errorf("unexpected command: %s %v", req.Command, req.Args)
		}
	}

	packages, err := (&Provider{}).GlobalPackages(ctx, rt)
	if err != nil {
		t.Fatalf("GlobalPackages: %v", err)
	}
	if len(packages) != 2 {
		t.Fatalf("packages = %+v", packages)
	}
	if packages[0].Name != "black" || packages[0].Version != "24.2.0" || packages[0].Manager != "uv" || packages[0].Provider != providerID {
		t.Fatalf("black package = %+v", packages[0])
	}
	if !core.SamePath(packages[0].Path, blackPath) {
		t.Errorf("black path = %q, want %q", packages[0].Path, blackPath)
	}
	if !core.SamePath(packages[0].Runtime, uvDir) || packages[0].InstallationID == "" {
		t.Errorf("black runtime/install id = %+v", packages[0])
	}
	if packages[1].Name != "flask" || packages[1].Version != "3.0.2" {
		t.Fatalf("flask package = %+v", packages[1])
	}

	// Invalid package metadata is rejected before running commands.
	for _, bad := range []domain.GlobalPackage{
		{Provider: "python", Manager: "uv", Name: "black"},
		{Provider: providerID, Manager: "npm", Name: "black"},
		{Provider: providerID, Manager: "uv", Name: "../black"},
		{Provider: providerID, Manager: "uv", Name: "--help"},
	} {
		if _, err := (&Provider{}).PlanUninstallPackage(ctx, rt, bad); err == nil {
			t.Errorf("accepted invalid package %+v", bad)
		}
	}
	if _, err := (&Provider{}).PlanUninstallPackage(ctx, rt, domain.GlobalPackage{Provider: providerID, Manager: "uv", Name: "missing"}); err == nil {
		t.Errorf("expected missing package error")
	}

	uninstallPlan, err := (&Provider{}).PlanUninstallPackage(ctx, rt, packages[0])
	if err != nil {
		t.Fatalf("PlanUninstallPackage: %v", err)
	}
	if !uninstallPlan.Destructive || uninstallPlan.Operation != "package.uninstall" || len(uninstallPlan.Steps) == 0 {
		t.Fatalf("uninstall plan = %+v", uninstallPlan.Plan)
	}
	unRes, err := uninstallPlan.Apply(ctx, nil)
	if err != nil {
		t.Fatalf("apply uninstall: %v", err)
	}
	if unRes.Outputs["verified"] != "true" || unRes.Message == "" {
		t.Fatalf("uninstall result = %+v", unRes)
	}
	if len(unRes.ChangedPaths) != 1 || !core.SamePath(unRes.ChangedPaths[0], blackPath) {
		t.Fatalf("uninstall changed paths = %v", unRes.ChangedPaths)
	}

	// Reset the listing before planning the upgrade.
	listOutput = initialList
	upgradePlan, err := (&Provider{}).PlanUpgradePackage(ctx, rt, packages[0])
	if err != nil {
		t.Fatalf("PlanUpgradePackage: %v", err)
	}
	upRes, err := upgradePlan.Apply(ctx, nil)
	if err != nil {
		t.Fatalf("apply upgrade: %v", err)
	}
	if upRes.Outputs["verified"] != "true" || upRes.Outputs["version"] != "25.0.0" || upRes.Outputs["previousVersion"] != "24.2.0" {
		t.Fatalf("upgrade result = %+v", upRes)
	}
	if !strings.Contains(upRes.Message, "25.0.0") {
		t.Fatalf("upgrade message = %q", upRes.Message)
	}

	// Already latest is rejected.
	listOutput = initialList
	latest := packages[0]
	latest.LatestVersion = "24.2.0"
	latest.Outdated = false
	if _, err := (&Provider{}).PlanUpgradePackage(ctx, rt, latest); err == nil || !strings.Contains(err.Error(), "已是最新版本") {
		t.Fatalf("expected already-latest error, got %v", err)
	}
}

func TestGlobalPackagesVerificationFailures(t *testing.T) {
	ctx := context.Background()
	exec := &fakeExecutor{look: map[string]string{}}
	rt, paths := newTestRuntime(t, exec, nil)
	uvDir := filepath.Join(resolveCanonicalPath(t.TempDir()), "uvbin")
	uvExe := filepath.Join(uvDir, "uv.exe")
	writeTestFile(t, uvExe, "stub-uv")
	exec.look["uv"] = uvExe
	blackPath := filepath.Join(paths.Home, "tools", "black")
	listOutput := "black v24.2.0 (" + blackPath + ")\n"
	listKey := execKey(uvExe, "tool", "list", "--show-paths")
	exec.run = func(_ context.Context, req core.ExecRequest) (core.ExecResult, error) {
		k := execKey(req.Command, req.Args...)
		switch k {
		case listKey:
			return core.ExecResult{Stdout: listOutput}, nil
		case execKey(uvExe, "tool", "uninstall", "black"):
			// Simulate a broken uninstall that leaves the tool listed.
			return core.ExecResult{}, nil
		case execKey(uvExe, "tool", "upgrade", "black"):
			return core.ExecResult{}, nil
		default:
			return core.ExecResult{ExitCode: 1}, fmt.Errorf("unexpected command: %s %v", req.Command, req.Args)
		}
	}
	pkg := domain.GlobalPackage{Provider: providerID, Manager: "uv", Name: "black"}
	uninstallPlan, err := (&Provider{}).PlanUninstallPackage(ctx, rt, pkg)
	if err != nil {
		t.Fatalf("PlanUninstallPackage: %v", err)
	}
	if _, err := uninstallPlan.Apply(ctx, nil); err == nil || !strings.Contains(err.Error(), "卸载校验失败") {
		t.Fatalf("expected uninstall verification failure, got %v", err)
	}
	upgradePlan, err := (&Provider{}).PlanUpgradePackage(ctx, rt, pkg)
	if err != nil {
		t.Fatalf("PlanUpgradePackage: %v", err)
	}
	if _, err := upgradePlan.Apply(ctx, nil); err != nil {
		// Upgrade verification reads the same version back successfully, so
		// this path exercises the "already latest" message rather than failure.
		t.Fatalf("upgrade apply: %v", err)
	}
}

func TestGlobalPackagesEmptyAndFailure(t *testing.T) {
	ctx := context.Background()
	exec := &fakeExecutor{look: map[string]string{}}
	rt, _ := newTestRuntime(t, exec, nil)
	uvDir := filepath.Join(resolveCanonicalPath(t.TempDir()), "uvbin")
	uvExe := filepath.Join(uvDir, "uv.exe")
	writeTestFile(t, uvExe, "stub-uv")
	exec.look["uv"] = uvExe

	exec.run = func(_ context.Context, req core.ExecRequest) (core.ExecResult, error) {
		if execKey(req.Command, req.Args...) == execKey(uvExe, "tool", "list", "--show-paths") {
			return core.ExecResult{Stderr: "No tools installed\n"}, nil
		}
		return core.ExecResult{ExitCode: 1}, fmt.Errorf("unexpected")
	}
	packages, err := (&Provider{}).GlobalPackages(ctx, rt)
	if err != nil || len(packages) != 0 {
		t.Fatalf("empty packages = %+v err=%v", packages, err)
	}

	exec.run = func(_ context.Context, req core.ExecRequest) (core.ExecResult, error) {
		return core.ExecResult{ExitCode: 1, Stderr: "boom"}, fmt.Errorf("exit status 1")
	}
	if _, err := (&Provider{}).GlobalPackages(ctx, rt); err == nil || !strings.Contains(err.Error(), "读取 uv 全局工具列表失败") {
		t.Fatalf("expected list failure, got %v", err)
	}

	// Command failure paths on plans.
	noExec := &fakeExecutor{look: map[string]string{}}
	emptyRT, _ := newTestRuntime(t, noExec, nil)
	if _, err := (&Provider{}).GlobalPackages(ctx, emptyRT); err == nil {
		t.Errorf("expected missing uv runtime error")
	}
}
