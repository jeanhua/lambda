package rust

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
)

func managedInstallation(t *testing.T, env *testEnv, dirName string, active, selected bool) domain.Installation {
	t.Helper()
	rt := env.rt
	triple, err := hostTriple(rt.GOOS, rt.GOARCH)
	if err != nil {
		t.Fatal(err)
	}
	if dirName == "" {
		dirName = "stable-" + triple
	}
	managedRustup := managedRustupHome(rt)
	managedCargo := managedCargoHome(rt)
	dir := createToolchain(t, managedRustup, dirName, rt.GOOS)
	return domain.Installation{
		ID:         testInstallationID(dir),
		Provider:   providerID,
		Name:       dirName,
		Version:    "1.85.0",
		Path:       dir,
		Executable: filepath.Join(dir, "bin", exeName("rustc", rt.GOOS)),
		Source:     sourceManaged,
		Managed:    true,
		Active:     active,
		Selected:   selected,
		Activation: &domain.Activation{
			PathDirs: []string{filepath.Join(managedCargo, "bin")},
			Env: map[string]string{
				"RUSTUP_HOME":      managedRustup,
				"CARGO_HOME":       managedCargo,
				"RUSTUP_TOOLCHAIN": dirName,
			},
		},
		Details: map[string]string{
			"rustupHome": managedRustup,
			"cargoHome":  managedCargo,
			"toolchain":  dirName,
		},
	}
}

func TestPlanUpgradeManagedChannel(t *testing.T) {
	env := newTestRuntime(t, "linux", "amd64")
	rt := env.rt
	triple := "x86_64-unknown-linux-gnu"
	managedRustup := managedRustupHome(rt)
	managedCargo := managedCargoHome(rt)
	rustupPath := filepath.Join(managedCargo, "bin", "rustup")
	writeFile(t, rustupPath, "managed rustup", 0o755)
	inst := managedInstallation(t, env, "stable-"+triple, true, false)

	plan, err := (&provider{}).PlanUpgrade(testContext(t), rt, inst)
	if err != nil {
		t.Fatalf("PlanUpgrade error: %v", err)
	}
	if plan.Provider != providerID || plan.Operation != "upgrade" {
		t.Errorf("provider=%q operation=%q", plan.Provider, plan.Operation)
	}
	if !strings.Contains(plan.Title, "stable-"+triple) {
		t.Errorf("title = %q", plan.Title)
	}
	if len(plan.Steps) != 2 {
		t.Errorf("steps = %d, want 2", len(plan.Steps))
	}
	if len(plan.Warnings) == 0 {
		t.Errorf("warnings empty")
	}
	if plan.Destructive {
		t.Errorf("upgrade should not be Destructive")
	}
	if !plan.ActivateAfter {
		t.Errorf("ActivateAfter = false, want true for Active inst")
	}
	if plan.Target == nil || plan.Target.ID != inst.ID || plan.Target.Path != inst.Path {
		t.Errorf("target = %+v", plan.Target)
	}
	if plan.Target.Version != "1.85.0" || plan.Target.Active != true {
		t.Errorf("target before apply = %+v", plan.Target)
	}
	if len(env.exec.recordedRuns()) != 0 {
		t.Errorf("PlanUpgrade must not execute commands: %+v", env.exec.recordedRuns())
	}

	rustcPath := filepath.Join(inst.Path, "bin", "rustc")
	baseRun := versionRunFn(map[string]string{
		rustcPath: "rustc 1.86.0 (abcd1234 2025-03-01)\n",
	})
	var updateRun core.ExecRequest
	env.exec.runFn = func(ctx context.Context, req core.ExecRequest) (core.ExecResult, error) {
		if core.SamePath(req.Command, rustupPath) {
			updateRun = req
			return core.ExecResult{ExitCode: 0, Stdout: "info: updating stable\n"}, nil
		}
		return baseRun(ctx, req)
	}
	rep := &testReporter{}
	result, err := plan.Apply(testContext(t), rep)
	if err != nil {
		t.Fatalf("Apply error: %v", err)
	}
	if updateRun.Command == "" {
		t.Fatal("rustup update was not executed")
	}
	if strings.Join(updateRun.Args, " ") != "update stable" {
		t.Errorf("args = %v, want [update stable]", updateRun.Args)
	}
	if updateRun.Timeout != upgradeTimeout {
		t.Errorf("timeout = %v, want %v", updateRun.Timeout, upgradeTimeout)
	}
	if got := envLookupMust(t, updateRun.Env, "RUSTUP_HOME"); got != managedRustup {
		t.Errorf("RUSTUP_HOME = %q", got)
	}
	if got := envLookupMust(t, updateRun.Env, "CARGO_HOME"); got != managedCargo {
		t.Errorf("CARGO_HOME = %q", got)
	}
	if envContainsKey(updateRun.Env, "RUSTUP_TOOLCHAIN") {
		t.Errorf("update env must not contain RUSTUP_TOOLCHAIN: %v", updateRun.Env)
	}
	if plan.Target.Version != "1.86.0" || plan.Target.RawVersion != "rustc 1.86.0 (abcd1234 2025-03-01)" {
		t.Errorf("target after apply version=%q raw=%q", plan.Target.Version, plan.Target.RawVersion)
	}
	if !core.SamePath(plan.Target.Executable, rustcPath) {
		t.Errorf("target executable = %q", plan.Target.Executable)
	}
	if result.Outputs["channel"] != "stable" || result.Outputs["toolchain"] != "stable-"+triple {
		t.Errorf("outputs = %v", result.Outputs)
	}
	if len(result.ChangedPaths) != 1 || !core.SamePath(result.ChangedPaths[0], inst.Path) {
		t.Errorf("ChangedPaths = %v", result.ChangedPaths)
	}
	if len(rep.progresses) == 0 || rep.progresses[len(rep.progresses)-1] != 100 {
		t.Errorf("progresses = %v", rep.progresses)
	}
}

func TestPlanUpgradeActivateAfter(t *testing.T) {
	env := newTestRuntime(t, "linux", "amd64")
	rt := env.rt
	triple := "x86_64-unknown-linux-gnu"
	writeFile(t, filepath.Join(managedCargoHome(rt), "bin", "rustup"), "rustup", 0o755)

	cases := []struct {
		name             string
		active, selected bool
		want             bool
	}{
		{"selected", false, true, true},
		{"active and selected", true, true, true},
		{"inactive", false, false, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := "stable-" + triple
			inst := managedInstallation(t, env, dir, tc.active, tc.selected)
			plan, err := (&provider{}).PlanUpgrade(testContext(t), rt, inst)
			if err != nil {
				t.Fatalf("PlanUpgrade error: %v", err)
			}
			if plan.ActivateAfter != tc.want {
				t.Errorf("ActivateAfter = %v, want %v", plan.ActivateAfter, tc.want)
			}
		})
	}
}

func TestPlanUpgradeUsesInstallationNameFallback(t *testing.T) {
	env := newTestRuntime(t, "linux", "amd64")
	rt := env.rt
	triple := "x86_64-unknown-linux-gnu"
	managedRustup := managedRustupHome(rt)
	managedCargo := managedCargoHome(rt)
	rustupPath := filepath.Join(managedCargo, "bin", "rustup")
	writeFile(t, rustupPath, "managed rustup", 0o755)
	// The path basename is not a channel name, but Installation.Name is.
	dir := filepath.Join(managedRustup, "toolchains", "renamed-dir")
	writeFile(t, filepath.Join(dir, "bin", "rustc"), "rustc", 0o755)
	inst := domain.Installation{
		ID:       testInstallationID(dir),
		Provider: providerID,
		Name:     "stable-" + triple,
		Version:  "1.85.0",
		Path:     dir,
		Source:   sourceManaged,
		Managed:  true,
		Details:  map[string]string{"rustupHome": managedRustup, "cargoHome": managedCargo},
	}
	plan, err := (&provider{}).PlanUpgrade(testContext(t), rt, inst)
	if err != nil {
		t.Fatalf("PlanUpgrade error: %v", err)
	}
	if !strings.Contains(plan.Title, "stable-"+triple) {
		t.Errorf("title = %q, want channel from Installation.Name", plan.Title)
	}
	var updateRun core.ExecRequest
	baseRun := versionRunFn(map[string]string{
		filepath.Join(dir, "bin", "rustc"): "rustc 1.86.0 (new 2025-03-01)\n",
	})
	env.exec.runFn = func(ctx context.Context, req core.ExecRequest) (core.ExecResult, error) {
		if core.SamePath(req.Command, rustupPath) {
			updateRun = req
			return core.ExecResult{}, nil
		}
		return baseRun(ctx, req)
	}
	if _, err := plan.Apply(testContext(t), &testReporter{}); err != nil {
		t.Fatalf("Apply error: %v", err)
	}
	if strings.Join(updateRun.Args, " ") != "update stable" {
		t.Errorf("update args = %v, want [update stable]", updateRun.Args)
	}
	if plan.Target.Version != "1.86.0" {
		t.Errorf("target version = %q", plan.Target.Version)
	}
}

func TestPlanUpgradeDatedChannel(t *testing.T) {
	env := newTestRuntime(t, "linux", "amd64")
	rt := env.rt
	triple := "x86_64-unknown-linux-gnu"
	writeFile(t, filepath.Join(managedCargoHome(rt), "bin", "rustup"), "rustup", 0o755)
	inst := managedInstallation(t, env, "nightly-2025-01-02-"+triple, false, false)
	plan, err := (&provider{}).PlanUpgrade(testContext(t), rt, inst)
	if err != nil {
		t.Fatalf("PlanUpgrade error: %v", err)
	}
	var updateArgs []string
	env.exec.runFn = func(ctx context.Context, req core.ExecRequest) (core.ExecResult, error) {
		if len(req.Args) >= 2 && req.Args[0] == "update" {
			updateArgs = req.Args
			return core.ExecResult{}, nil
		}
		return versionRunFn(nil)(ctx, req)
	}
	if _, err := plan.Apply(testContext(t), &testReporter{}); err != nil {
		t.Fatalf("Apply error: %v", err)
	}
	if strings.Join(updateArgs, " ") != "update nightly-2025-01-02" {
		t.Errorf("update args = %v", updateArgs)
	}
}

func TestPlanUpgradeSystemRustup(t *testing.T) {
	env := newTestRuntime(t, "linux", "amd64")
	rt := env.rt
	triple := "x86_64-unknown-linux-gnu"
	systemRustup := systemRustupHome(rt)
	systemCargo := systemCargoHome(rt)
	dir := createToolchain(t, systemRustup, "beta-"+triple, "linux")
	rustupPath := filepath.Join(systemCargo, "bin", "rustup")
	writeFile(t, rustupPath, "system rustup", 0o755)
	inst := domain.Installation{
		ID:         testInstallationID(dir),
		Provider:   providerID,
		Name:       "beta-" + triple,
		Version:    "1.86.0-beta",
		Path:       dir,
		Executable: filepath.Join(dir, "bin", "rustc"),
		Source:     sourceRustup,
		Managed:    false,
		Active:     true,
		Activation: &domain.Activation{
			PathDirs: []string{filepath.Join(systemCargo, "bin")},
			Env: map[string]string{
				"RUSTUP_HOME":      systemRustup,
				"CARGO_HOME":       systemCargo,
				"RUSTUP_TOOLCHAIN": "beta-" + triple,
			},
		},
		Details: map[string]string{"rustupHome": systemRustup, "cargoHome": systemCargo},
	}
	env.exec.setLookPath("rustup", rustupPath)
	plan, err := (&provider{}).PlanUpgrade(testContext(t), rt, inst)
	if err != nil {
		t.Fatalf("PlanUpgrade error: %v", err)
	}
	if !plan.ActivateAfter {
		t.Errorf("ActivateAfter = false, want true")
	}
	var updateRun core.ExecRequest
	baseRun := versionRunFn(nil)
	env.exec.runFn = func(ctx context.Context, req core.ExecRequest) (core.ExecResult, error) {
		if core.SamePath(req.Command, rustupPath) {
			updateRun = req
			return core.ExecResult{}, nil
		}
		return baseRun(ctx, req)
	}
	if _, err := plan.Apply(testContext(t), &testReporter{}); err != nil {
		t.Fatalf("Apply error: %v", err)
	}
	if strings.Join(updateRun.Args, " ") != "update beta" {
		t.Errorf("args = %v", updateRun.Args)
	}
	if got, _ := envLookup(updateRun.Env, "RUSTUP_HOME"); got != systemRustup {
		t.Errorf("RUSTUP_HOME = %q, want %q", got, systemRustup)
	}
	if got, _ := envLookup(updateRun.Env, "CARGO_HOME"); got != systemCargo {
		t.Errorf("CARGO_HOME = %q, want %q", got, systemCargo)
	}
}

func TestPlanUpgradeSystemRustupFallsBackToCargoBin(t *testing.T) {
	env := newTestRuntime(t, "linux", "amd64")
	rt := env.rt
	triple := "x86_64-unknown-linux-gnu"
	systemRustup := systemRustupHome(rt)
	systemCargo := systemCargoHome(rt)
	dir := createToolchain(t, systemRustup, "stable-"+triple, "linux")
	rustupPath := filepath.Join(systemCargo, "bin", "rustup")
	writeFile(t, rustupPath, "system rustup", 0o755)
	inst := domain.Installation{
		ID:       testInstallationID(dir),
		Provider: providerID,
		Name:     "stable-" + triple,
		Path:     dir,
		Source:   sourceRustup,
		Details:  map[string]string{"rustupHome": systemRustup, "cargoHome": systemCargo},
	}
	plan, err := (&provider{}).PlanUpgrade(testContext(t), rt, inst)
	if err != nil {
		t.Fatalf("PlanUpgrade error: %v", err)
	}
	env.exec.runFn = func(ctx context.Context, req core.ExecRequest) (core.ExecResult, error) {
		if core.SamePath(req.Command, rustupPath) {
			return core.ExecResult{}, nil
		}
		return versionRunFn(nil)(ctx, req)
	}
	if _, err := plan.Apply(testContext(t), &testReporter{}); err != nil {
		t.Fatalf("Apply error: %v", err)
	}
	runs := env.exec.recordedRuns()
	if len(runs) == 0 || !core.SamePath(runs[0].Command, rustupPath) {
		t.Fatalf("first run = %+v, want fallback cargo bin rustup %q", runs, rustupPath)
	}
}

func TestPlanUpgradeRefusals(t *testing.T) {
	env := newTestRuntime(t, "linux", "amd64")
	rt := env.rt
	triple := "x86_64-unknown-linux-gnu"
	writeFile(t, filepath.Join(managedCargoHome(rt), "bin", "rustup"), "rustup", 0o755)
	p := &provider{}

	pinned := managedInstallation(t, env, "1.85.0-"+triple, false, false)
	if _, err := p.PlanUpgrade(testContext(t), rt, pinned); err == nil ||
		!strings.Contains(err.Error(), "固定版本") || !strings.Contains(err.Error(), "安装") {
		t.Errorf("pinned error = %v", err)
	}

	custom := managedInstallation(t, env, "stable-custom", false, false)
	if _, err := p.PlanUpgrade(testContext(t), rt, custom); err == nil || !strings.Contains(err.Error(), "不会原地升级") {
		t.Errorf("custom error = %v", err)
	}

	standalone := managedInstallation(t, env, "stable-"+triple, false, false)
	standalone.Source = sourcePath
	if _, err := p.PlanUpgrade(testContext(t), rt, standalone); err == nil ||
		!strings.Contains(err.Error(), "独立安装") || !strings.Contains(err.Error(), "不支持原地升级") {
		t.Errorf("standalone error = %v", err)
	}

	unknown := managedInstallation(t, env, "stable-"+triple, false, false)
	unknown.Source = "vendor"
	if _, err := p.PlanUpgrade(testContext(t), rt, unknown); err == nil || !strings.Contains(err.Error(), "不支持原地升级") {
		t.Errorf("unknown source error = %v", err)
	}

	noPath := managedInstallation(t, env, "stable-"+triple, false, false)
	noPath.Path = ""
	if _, err := p.PlanUpgrade(testContext(t), rt, noPath); err == nil {
		t.Errorf("missing path should error")
	}

	// Managed rustup binary missing.
	envNoRustup := newTestRuntime(t, "linux", "amd64")
	instNoRustup := managedInstallation(t, envNoRustup, "stable-"+triple, false, false)
	if _, err := p.PlanUpgrade(testContext(t), envNoRustup.rt, instNoRustup); err == nil || !strings.Contains(err.Error(), "未找到 Lambda 托管的 rustup") {
		t.Errorf("missing managed rustup error = %v", err)
	}

	// System source with no rustup anywhere.
	envNoSystemRustup := newTestRuntime(t, "linux", "amd64")
	sysDir := createToolchain(t, systemRustupHome(envNoSystemRustup.rt), "stable-"+triple, "linux")
	sysInst := domain.Installation{
		ID: testInstallationID(sysDir), Provider: providerID, Name: "stable-" + triple,
		Path: sysDir, Source: sourceRustup,
		Details: map[string]string{"rustupHome": systemRustupHome(envNoSystemRustup.rt), "cargoHome": systemCargoHome(envNoSystemRustup.rt)},
	}
	if _, err := p.PlanUpgrade(testContext(t), envNoSystemRustup.rt, sysInst); err == nil || !strings.Contains(err.Error(), "未找到 rustup") {
		t.Errorf("missing system rustup error = %v", err)
	}

	// Context cancellation and unsupported platform.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := p.PlanUpgrade(ctx, rt, pinned); err == nil {
		t.Errorf("canceled context should error")
	}
	badPlatform := newTestRuntime(t, "freebsd", "amd64")
	if _, err := p.PlanUpgrade(testContext(t), badPlatform.rt, pinned); err == nil {
		t.Errorf("unsupported platform should error")
	}
}

func TestPlanUpgradeApplyFailures(t *testing.T) {
	env := newTestRuntime(t, "linux", "amd64")
	rt := env.rt
	triple := "x86_64-unknown-linux-gnu"
	managedCargo := managedCargoHome(rt)
	rustupPath := filepath.Join(managedCargo, "bin", "rustup")
	writeFile(t, rustupPath, "rustup", 0o755)
	inst := managedInstallation(t, env, "stable-"+triple, false, false)

	t.Run("rustup command fails", func(t *testing.T) {
		plan, err := (&provider{}).PlanUpgrade(testContext(t), rt, inst)
		if err != nil {
			t.Fatalf("PlanUpgrade error: %v", err)
		}
		env.exec.runFn = func(ctx context.Context, req core.ExecRequest) (core.ExecResult, error) {
			return core.ExecResult{ExitCode: 1, Stderr: "failed to sync channel"}, context.DeadlineExceeded
		}
		_, err = plan.Apply(testContext(t), &testReporter{})
		if err == nil || !strings.Contains(err.Error(), "升级 Rust 工具链失败") || !strings.Contains(err.Error(), "failed to sync channel") {
			t.Fatalf("Apply error = %v", err)
		}
		// A failed update must not replace Target or report success.
		if plan.Target.Version != "1.85.0" {
			t.Errorf("target version changed on failure: %q", plan.Target.Version)
		}
	})

	t.Run("rustc missing after update", func(t *testing.T) {
		plan, err := (&provider{}).PlanUpgrade(testContext(t), rt, inst)
		if err != nil {
			t.Fatalf("PlanUpgrade error: %v", err)
		}
		env.exec.runFn = func(ctx context.Context, req core.ExecRequest) (core.ExecResult, error) {
			_ = os.Remove(filepath.Join(inst.Path, "bin", "rustc"))
			return core.ExecResult{}, nil
		}
		_, err = plan.Apply(testContext(t), &testReporter{})
		if err == nil || !strings.Contains(err.Error(), "升级后校验失败") {
			t.Fatalf("Apply error = %v, want verification error", err)
		}
	})

	t.Run("canceled apply", func(t *testing.T) {
		// Restore rustc for this subtest.
		createToolchain(t, managedRustupHome(rt), "stable-"+triple, "linux")
		plan, err := (&provider{}).PlanUpgrade(testContext(t), rt, inst)
		if err != nil {
			t.Fatalf("PlanUpgrade error: %v", err)
		}
		before := len(env.exec.recordedRuns())
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if _, err := plan.Apply(ctx, &testReporter{}); err == nil {
			t.Fatalf("Apply error = nil, want canceled")
		}
		if len(env.exec.recordedRuns()) != before {
			t.Errorf("canceled apply executed commands")
		}
	})
}
