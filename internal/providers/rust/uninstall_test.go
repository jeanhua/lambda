package rust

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

func TestPlanUninstallManagedSuccess(t *testing.T) {
	env := newTestRuntime(t, "linux", "amd64")
	rt := env.rt
	triple := "x86_64-unknown-linux-gnu"
	managedCargo := managedCargoHome(rt)
	managedRustup := managedRustupHome(rt)
	rustupPath := filepath.Join(managedCargo, "bin", "rustup")
	writeFile(t, rustupPath, "managed rustup", 0o755)
	inst := managedInstallation(t, env, "1.84.0-"+triple, false, false)

	plan, err := (&provider{}).PlanUninstall(testContext(t), rt, inst)
	if err != nil {
		t.Fatalf("PlanUninstall error: %v", err)
	}
	if plan.Provider != providerID || plan.Operation != "uninstall" {
		t.Errorf("provider=%q operation=%q", plan.Provider, plan.Operation)
	}
	if !plan.Destructive {
		t.Errorf("Destructive = false, want true")
	}
	if !strings.Contains(plan.Title, "1.84.0-"+triple) {
		t.Errorf("title = %q", plan.Title)
	}
	if len(plan.Steps) != 2 {
		t.Errorf("steps = %d, want 2", len(plan.Steps))
	}
	if len(plan.Warnings) == 0 {
		t.Errorf("warnings empty")
	}
	if plan.Target != nil {
		t.Errorf("uninstall Target = %+v, want nil", plan.Target)
	}
	if plan.ActivateAfter {
		t.Errorf("uninstall ActivateAfter = true")
	}
	if plan.TargetDescription != inst.Path {
		t.Errorf("TargetDescription = %q", plan.TargetDescription)
	}
	if len(env.exec.recordedRuns()) != 0 {
		t.Errorf("PlanUninstall must not execute commands: %+v", env.exec.recordedRuns())
	}

	var uninstallRun core.ExecRequest
	env.exec.runFn = func(ctx context.Context, req core.ExecRequest) (core.ExecResult, error) {
		uninstallRun = req
		if err := os.RemoveAll(inst.Path); err != nil {
			return core.ExecResult{ExitCode: 1, Stderr: err.Error()}, err
		}
		return core.ExecResult{ExitCode: 0}, nil
	}
	rep := &testReporter{}
	result, err := plan.Apply(testContext(t), rep)
	if err != nil {
		t.Fatalf("Apply error: %v", err)
	}
	if uninstallRun.Command == "" {
		t.Fatal("rustup was not executed")
	}
	if !core.SamePath(uninstallRun.Command, rustupPath) {
		t.Errorf("command = %q, want %q", uninstallRun.Command, rustupPath)
	}
	wantArgs := []string{"toolchain", "uninstall", "1.84.0-" + triple}
	if strings.Join(uninstallRun.Args, " ") != strings.Join(wantArgs, " ") {
		t.Errorf("args = %v, want %v", uninstallRun.Args, wantArgs)
	}
	if uninstallRun.Timeout != uninstallTimeout {
		t.Errorf("timeout = %v, want %v", uninstallRun.Timeout, uninstallTimeout)
	}
	if got := envLookupMust(t, uninstallRun.Env, "RUSTUP_HOME"); got != managedRustup {
		t.Errorf("RUSTUP_HOME = %q", got)
	}
	if got := envLookupMust(t, uninstallRun.Env, "CARGO_HOME"); got != managedCargo {
		t.Errorf("CARGO_HOME = %q", got)
	}
	if envContainsKey(uninstallRun.Env, "RUSTUP_TOOLCHAIN") {
		t.Errorf("uninstall env must not contain RUSTUP_TOOLCHAIN: %v", uninstallRun.Env)
	}
	if _, statErr := os.Stat(inst.Path); !os.IsNotExist(statErr) {
		t.Errorf("toolchain dir should be gone, stat err = %v", statErr)
	}
	if !strings.Contains(result.Message, "1.84.0-"+triple) || result.Outputs["toolchain"] != "1.84.0-"+triple {
		t.Errorf("result = %+v", result)
	}
	if len(result.ChangedPaths) != 1 || !core.SamePath(result.ChangedPaths[0], inst.Path) {
		t.Errorf("ChangedPaths = %v", result.ChangedPaths)
	}
	if len(rep.progresses) == 0 || rep.progresses[len(rep.progresses)-1] != 100 {
		t.Errorf("progresses = %v", rep.progresses)
	}
}

func TestPlanUninstallRefusals(t *testing.T) {
	env := newTestRuntime(t, "linux", "amd64")
	rt := env.rt
	triple := "x86_64-unknown-linux-gnu"
	p := &provider{}
	base := managedInstallation(t, env, "stable-"+triple, false, false)

	active := base
	active.Active = true
	if _, err := p.PlanUninstall(testContext(t), rt, active); err == nil || !strings.Contains(err.Error(), "当前激活") {
		t.Errorf("active error = %v", err)
	}

	// System rustup toolchains produce a manual rustup command.
	systemHome := filepath.Join(env.paths.Home, ".rustup")
	systemDir := createToolchain(t, systemHome, "stable-"+triple, "linux")
	system := domain.Installation{
		ID:       testInstallationID(systemDir),
		Provider: providerID,
		Name:     "stable-" + triple,
		Version:  "1.85.0",
		Path:     systemDir,
		Source:   sourceRustup,
		Managed:  false,
		Details: map[string]string{
			"toolchain":  "stable-" + triple,
			"rustupHome": systemHome,
			"cargoHome":  filepath.Join(env.paths.Home, ".cargo"),
		},
	}
	systemPlan, err := p.PlanUninstall(testContext(t), rt, system)
	if err != nil {
		t.Fatalf("system PlanUninstall: %v", err)
	}
	if !systemPlan.Manual || !systemPlan.Destructive || len(systemPlan.Commands) != 1 {
		t.Fatalf("system manual plan = %+v", systemPlan.Plan)
	}
	if !strings.Contains(systemPlan.Commands[0], "rustup toolchain uninstall") ||
		!strings.Contains(systemPlan.Commands[0], "RUSTUP_HOME=") ||
		!strings.Contains(systemPlan.Commands[0], "stable-"+triple) {
		t.Errorf("system command = %q", systemPlan.Commands[0])
	}
	if _, err := systemPlan.Apply(testContext(t), &testReporter{}); err == nil {
		t.Fatal("system manual plan Apply should fail")
	} else {
		var me planner.ErrManualAction
		if !errors.As(err, &me) {
			t.Errorf("Apply error = %T %v, want ErrManualAction", err, err)
		}
	}
	if _, statErr := os.Stat(systemDir); statErr != nil {
		t.Errorf("system uninstall manual plan must not delete dir: %v", statErr)
	}
	if len(env.exec.recordedRuns()) != 0 {
		t.Errorf("manual system plan must not execute commands: %+v", env.exec.recordedRuns())
	}

	// Standalone PATH installations produce a manual directory removal command.
	standaloneHome := filepath.Join(t.TempDir(), "standalone-rust")
	writeFile(t, filepath.Join(standaloneHome, "bin", "rustc"), "rustc", 0o755)
	standalone := domain.Installation{
		ID:       testInstallationID(standaloneHome),
		Provider: providerID,
		Name:     "独立安装（PATH）",
		Path:     standaloneHome,
		Source:   sourcePath,
		Managed:  false,
	}
	standalonePlan, err := p.PlanUninstall(testContext(t), rt, standalone)
	if err != nil {
		t.Fatalf("standalone PlanUninstall: %v", err)
	}
	if !standalonePlan.Manual || len(standalonePlan.Commands) != 1 ||
		standalonePlan.Commands[0] != core.ManualRemoveCommand(rt.GOOS, standaloneHome) {
		t.Errorf("standalone manual plan = %+v", standalonePlan.Plan)
	}
	if _, statErr := os.Stat(standaloneHome); statErr != nil {
		t.Errorf("standalone manual plan must not delete dir: %v", statErr)
	}

	notManagedFlag := base
	notManagedFlag.Managed = false
	if _, err := p.PlanUninstall(testContext(t), rt, notManagedFlag); err == nil || !strings.Contains(err.Error(), "托管目录内") {
		t.Errorf("managed=false inside managed root error = %v", err)
	}

	outside := base
	outside.Path = filepath.Join(env.root, "outside", "stable-"+triple)
	if _, err := p.PlanUninstall(testContext(t), rt, outside); err == nil || !strings.Contains(err.Error(), "托管目录之外") {
		t.Errorf("outside error = %v", err)
	}

	emptyPath := base
	emptyPath.Path = ""
	if _, err := p.PlanUninstall(testContext(t), rt, emptyPath); err == nil {
		t.Errorf("empty path should error")
	}

	for _, structural := range []string{
		managedRootFor(rt),
		managedRustupHome(rt),
		managedCargoHome(rt),
		filepath.Join(managedRustupHome(rt), "toolchains"),
	} {
		inst := base
		inst.Path = structural
		if _, err := p.PlanUninstall(testContext(t), rt, inst); err == nil || !strings.Contains(err.Error(), "托管目录本身") {
			t.Errorf("structural %q error = %v", structural, err)
		}
	}

	badName := base
	badName.Path = filepath.Join(managedRustupHome(rt), "toolchains", "-badname")
	badName.Name = "-badname"
	if _, err := p.PlanUninstall(testContext(t), rt, badName); err == nil {
		t.Errorf("invalid toolchain name should error")
	}
	badPathName := base
	badPathName.Path = filepath.Join(managedRustupHome(rt), "toolchains", "-badname")
	badPathName.Name = ""
	if _, err := p.PlanUninstall(testContext(t), rt, badPathName); err == nil {
		t.Errorf("invalid toolchain path basename should error when name is empty")
	}

	if len(env.exec.recordedRuns()) != 0 {
		t.Errorf("refusals must not execute commands: %+v", env.exec.recordedRuns())
	}
}

func TestPlanUninstallUsesInstallationName(t *testing.T) {
	env := newTestRuntime(t, "linux", "amd64")
	rt := env.rt
	triple := "x86_64-unknown-linux-gnu"
	writeFile(t, filepath.Join(managedCargoHome(rt), "bin", "rustup"), "rustup", 0o755)
	dir := filepath.Join(managedRootFor(rt), "relocated", "random-dir")
	writeFile(t, filepath.Join(dir, "bin", "rustc"), "rustc", 0o755)
	inst := domain.Installation{
		ID:       testInstallationID(dir),
		Provider: providerID,
		Name:     "stable-" + triple,
		Path:     dir,
		Source:   sourceManaged,
		Managed:  true,
	}
	plan, err := (&provider{}).PlanUninstall(testContext(t), rt, inst)
	if err != nil {
		t.Fatalf("PlanUninstall error: %v", err)
	}
	var runReq core.ExecRequest
	env.exec.runFn = func(ctx context.Context, req core.ExecRequest) (core.ExecResult, error) {
		runReq = req
		_ = os.RemoveAll(dir)
		return core.ExecResult{}, nil
	}
	if _, err := plan.Apply(testContext(t), &testReporter{}); err != nil {
		t.Fatalf("Apply error: %v", err)
	}
	if strings.Join(runReq.Args, " ") != "toolchain uninstall stable-"+triple {
		t.Errorf("args = %v, want toolchain name from Installation.Name", runReq.Args)
	}
	if _, statErr := os.Stat(dir); !os.IsNotExist(statErr) {
		t.Errorf("relocated toolchain dir should be removed")
	}
}

func TestPlanUninstallApplyFailureAndRetry(t *testing.T) {
	env := newTestRuntime(t, "linux", "amd64")
	rt := env.rt
	triple := "x86_64-unknown-linux-gnu"
	writeFile(t, filepath.Join(managedCargoHome(rt), "bin", "rustup"), "rustup", 0o755)
	inst := managedInstallation(t, env, "stable-"+triple, false, false)

	plan, err := (&provider{}).PlanUninstall(testContext(t), rt, inst)
	if err != nil {
		t.Fatalf("PlanUninstall error: %v", err)
	}
	env.exec.runFn = func(ctx context.Context, req core.ExecRequest) (core.ExecResult, error) {
		return core.ExecResult{ExitCode: 1, Stderr: "error: toolchain is in use"}, context.DeadlineExceeded
	}
	_, err = plan.Apply(testContext(t), &testReporter{})
	if err == nil || !strings.Contains(err.Error(), "卸载 Rust 工具链") || !strings.Contains(err.Error(), "toolchain is in use") {
		t.Fatalf("Apply error = %v", err)
	}
	if _, statErr := os.Stat(inst.Path); statErr != nil {
		t.Errorf("failed uninstall must leave toolchain dir intact: %v", statErr)
	}

	// Retry succeeds once rustup actually removes the directory.
	env.exec.runFn = func(ctx context.Context, req core.ExecRequest) (core.ExecResult, error) {
		_ = os.RemoveAll(inst.Path)
		return core.ExecResult{}, nil
	}
	if _, err := plan.Apply(testContext(t), &testReporter{}); err != nil {
		t.Fatalf("retry Apply error: %v", err)
	}
	if _, statErr := os.Stat(inst.Path); !os.IsNotExist(statErr) {
		t.Errorf("toolchain dir should be removed after retry")
	}
}

func TestPlanUninstallApplyVerificationFailure(t *testing.T) {
	env := newTestRuntime(t, "linux", "amd64")
	rt := env.rt
	triple := "x86_64-unknown-linux-gnu"
	writeFile(t, filepath.Join(managedCargoHome(rt), "bin", "rustup"), "rustup", 0o755)
	inst := managedInstallation(t, env, "beta-"+triple, false, false)

	plan, err := (&provider{}).PlanUninstall(testContext(t), rt, inst)
	if err != nil {
		t.Fatalf("PlanUninstall error: %v", err)
	}
	env.exec.runFn = func(ctx context.Context, req core.ExecRequest) (core.ExecResult, error) {
		// Command claims success but the directory is still present.
		return core.ExecResult{}, nil
	}
	_, err = plan.Apply(testContext(t), &testReporter{})
	if err == nil || !strings.Contains(err.Error(), "工具链目录仍然存在") {
		t.Fatalf("Apply error = %v, want directory-still-exists error", err)
	}

	env.exec.runFn = func(ctx context.Context, req core.ExecRequest) (core.ExecResult, error) {
		_ = os.RemoveAll(inst.Path)
		return core.ExecResult{}, nil
	}
	if _, err := plan.Apply(testContext(t), &testReporter{}); err != nil {
		t.Fatalf("retry Apply error: %v", err)
	}
}

func TestPlanUninstallContextCanceled(t *testing.T) {
	env := newTestRuntime(t, "linux", "amd64")
	rt := env.rt
	triple := "x86_64-unknown-linux-gnu"
	writeFile(t, filepath.Join(managedCargoHome(rt), "bin", "rustup"), "rustup", 0o755)
	inst := managedInstallation(t, env, "stable-"+triple, false, false)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := (&provider{}).PlanUninstall(ctx, rt, inst); err == nil {
		t.Fatal("canceled plan should error")
	}

	plan, err := (&provider{}).PlanUninstall(testContext(t), rt, inst)
	if err != nil {
		t.Fatalf("PlanUninstall error: %v", err)
	}
	if _, err := plan.Apply(ctx, &testReporter{}); err == nil {
		t.Fatal("canceled apply should error")
	}
	if len(env.exec.recordedRuns()) != 0 {
		t.Errorf("canceled uninstall executed commands: %+v", env.exec.recordedRuns())
	}
}

func TestPlanUninstallWindowsUsesExe(t *testing.T) {
	env := newTestRuntime(t, "windows", "amd64")
	rt := env.rt
	triple := "x86_64-pc-windows-msvc"
	writeFile(t, filepath.Join(managedCargoHome(rt), "bin", "rustup.exe"), "rustup", 0o755)
	inst := managedInstallation(t, env, "stable-"+triple, false, false)
	inst.Name = "stable-" + triple
	plan, err := (&provider{}).PlanUninstall(testContext(t), rt, inst)
	if err != nil {
		t.Fatalf("PlanUninstall error: %v", err)
	}
	var cmd string
	env.exec.runFn = func(ctx context.Context, req core.ExecRequest) (core.ExecResult, error) {
		cmd = req.Command
		_ = os.RemoveAll(inst.Path)
		return core.ExecResult{}, nil
	}
	if _, err := plan.Apply(testContext(t), &testReporter{}); err != nil {
		t.Fatalf("Apply error: %v", err)
	}
	if !strings.HasSuffix(cmd, "rustup.exe") {
		t.Errorf("command = %q, want rustup.exe", cmd)
	}
}
