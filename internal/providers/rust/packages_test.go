package rust

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
)

func writeCrates2(t *testing.T, cargoHome, content string) {
	t.Helper()
	writeFile(t, crates2Path(cargoHome), content, 0o644)
}

func TestReadCrates2(t *testing.T) {
	t.Run("missing file", func(t *testing.T) {
		env := newTestRuntime(t, "linux", "amd64")
		crates, err := readCrates2(systemCargoHome(env.rt))
		if err != nil || len(crates) != 0 {
			t.Fatalf("readCrates2 missing = %v, %v; want empty nil", crates, err)
		}
	})

	t.Run("empty file", func(t *testing.T) {
		env := newTestRuntime(t, "linux", "amd64")
		home := systemCargoHome(env.rt)
		writeCrates2(t, home, "  \n")
		crates, err := readCrates2(home)
		if err != nil || len(crates) != 0 {
			t.Fatalf("readCrates2 empty = %v, %v; want empty nil", crates, err)
		}
	})

	t.Run("invalid json", func(t *testing.T) {
		env := newTestRuntime(t, "linux", "amd64")
		home := systemCargoHome(env.rt)
		writeCrates2(t, home, "{not json")
		if _, err := readCrates2(home); err == nil || !strings.Contains(err.Error(), "解析") {
			t.Fatalf("readCrates2 invalid error = %v", err)
		}
	})

	t.Run("valid entries and filtering", func(t *testing.T) {
		env := newTestRuntime(t, "linux", "amd64")
		home := systemCargoHome(env.rt)
		writeCrates2(t, home, `{
  "installs": {
    "zeta 0.2.0 (registry+https://example.invalid/index)": {"bins": ["zeta", "z"]},
    "single": {"bins": ["nope"]},
    "-evil 1.0.0 (registry+https://example.invalid/index)": {"bins": ["evil"]},
    ".. 1.0.0 (registry+https://example.invalid/index)": {"bins": ["dotdot"]},
    "a/b 1.0.0 (registry+https://example.invalid/index)": {"bins": ["slash"]},
    "alpha 1.2.3 (registry+https://example.invalid/index)": {"bins": ["a"]},
    "no-bins 4.5.6 (registry+https://example.invalid/index)": {}
  }
}`)
		crates, err := readCrates2(home)
		if err != nil {
			t.Fatalf("readCrates2 error: %v", err)
		}
		if len(crates) != 3 {
			t.Fatalf("crates = %+v, want 3 valid entries", crates)
		}
		if crates[0].Name != "alpha" || crates[0].Version != "1.2.3" || len(crates[0].Bins) != 1 || crates[0].Bins[0] != "a" {
			t.Errorf("crates[0] = %+v", crates[0])
		}
		if crates[1].Name != "no-bins" || crates[1].Version != "4.5.6" || len(crates[1].Bins) != 0 {
			t.Errorf("crates[1] = %+v", crates[1])
		}
		if crates[2].Name != "zeta" || crates[2].Version != "0.2.0" || strings.Join(crates[2].Bins, ",") != "zeta,z" {
			t.Errorf("crates[2] = %+v", crates[2])
		}
	})
}

func TestPackagePathFromCrate(t *testing.T) {
	cargoHome := filepath.Join("C:", "cargo-home")
	binDir := filepath.Join(cargoHome, "bin")
	cases := []struct {
		name  string
		crate installedCrate
		want  string
	}{
		{"first bin", installedCrate{Name: "ripgrep", Bins: []string{"rg", "other"}}, filepath.Join(binDir, "rg")},
		{"fallback name", installedCrate{Name: "no-bins"}, filepath.Join(binDir, "no-bins")},
		{"skip escape", installedCrate{Name: "demo", Bins: []string{"../evil", "ok"}}, filepath.Join(binDir, "ok")},
		{"skip dot", installedCrate{Name: "demo", Bins: []string{".", "..", filepath.Join("..", "evil")}}, filepath.Join(binDir, "demo")},
		{"skip empty", installedCrate{Name: "demo", Bins: []string{"  ", "real"}}, filepath.Join(binDir, "real")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := packagePathFromCrate(cargoHome, tc.crate)
			if !core.SamePath(got, tc.want) {
				t.Errorf("packagePathFromCrate = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestGlobalPackagesSelectedRuntime(t *testing.T) {
	env := newTestRuntime(t, "linux", "amd64")
	rt := env.rt
	managedCargo := managedCargoHome(rt)
	managedRustup := managedRustupHome(rt)
	writeCrates2(t, managedCargo, `{
  "installs": {
    "ripgrep 14.1.0 (registry+https://github.com/rust-lang/crates.io-index)": {"bins": ["rg"]},
    "cargo-edit 0.13.0 (registry+https://github.com/rust-lang/crates.io-index)": {"bins": ["cargo-add", "cargo-rm"]},
    "single": {},
    "-evil 1.0.0 (registry+https://github.com/rust-lang/crates.io-index)": {}
  }
}`)
	// Different entries in the default home must be ignored when a selection exists.
	writeCrates2(t, systemCargoHome(rt), `{"installs":{"system-tool 1.0.0 (registry+x)":{"bins":["st"]}}}`)
	sel := domain.Installation{
		ID:       "selected-managed",
		Provider: providerID,
		Name:     "stable-x86_64-unknown-linux-gnu",
		Source:   sourceManaged,
		Managed:  true,
		Details: map[string]string{
			"cargoHome":  managedCargo,
			"rustupHome": managedRustup,
		},
	}
	rt.SetSelected(providerID, sel)

	pkgs, err := (&provider{}).GlobalPackages(testContext(t), rt)
	if err != nil {
		t.Fatalf("GlobalPackages error: %v", err)
	}
	if len(pkgs) != 2 {
		t.Fatalf("packages = %+v, want 2", pkgs)
	}
	want := []struct {
		name, version, bin string
	}{
		{"cargo-edit", "0.13.0", "cargo-add"},
		{"ripgrep", "14.1.0", "rg"},
	}
	for i, w := range want {
		pkg := pkgs[i]
		wantPath := filepath.Join(managedCargo, "bin", w.bin)
		if pkg.Name != w.name || pkg.Version != w.version {
			t.Errorf("packages[%d] = %s@%s, want %s@%s", i, pkg.Name, pkg.Version, w.name, w.version)
		}
		if pkg.Provider != providerID || pkg.Manager != managerCargo {
			t.Errorf("packages[%d] provider/manager = %q/%q", i, pkg.Provider, pkg.Manager)
		}
		if !core.SamePath(pkg.Path, wantPath) {
			t.Errorf("packages[%d].Path = %q, want %q", i, pkg.Path, wantPath)
		}
		if !core.SamePath(pkg.Runtime, managedCargo) {
			t.Errorf("packages[%d].Runtime = %q, want %q", i, pkg.Runtime, managedCargo)
		}
		if pkg.InstallationID != sel.ID {
			t.Errorf("packages[%d].InstallationID = %q, want %q", i, pkg.InstallationID, sel.ID)
		}
		wantID := core.PackageID(providerID, managerCargo, w.name, w.version, wantPath)
		if pkg.ID != wantID {
			t.Errorf("packages[%d].ID = %q, want %q", i, pkg.ID, wantID)
		}
	}
}

func TestGlobalPackagesRuntimeResolution(t *testing.T) {
	t.Run("PATH cargo under managed home", func(t *testing.T) {
		env := newTestRuntime(t, "linux", "amd64")
		rt := env.rt
		managedCargo := managedCargoHome(rt)
		writeCrates2(t, managedCargo, `{"installs":{"mtool 1.0.0 (registry+x)":{"bins":["mtool"]}}}`)
		env.exec.setLookPath("cargo", filepath.Join(managedCargo, "bin", "cargo"))
		pkgs, err := (&provider{}).GlobalPackages(testContext(t), rt)
		if err != nil {
			t.Fatalf("GlobalPackages error: %v", err)
		}
		if len(pkgs) != 1 || !core.SamePath(pkgs[0].Runtime, managedCargo) || pkgs[0].InstallationID != "" {
			t.Fatalf("packages = %+v", pkgs)
		}
	})

	t.Run("PATH cargo under default home", func(t *testing.T) {
		env := newTestRuntime(t, "linux", "amd64")
		rt := env.rt
		defaultCargo := systemCargoHome(rt)
		writeCrates2(t, defaultCargo, `{"installs":{"dtool 2.0.0 (registry+x)":{"bins":["dtool"]}}}`)
		writeCrates2(t, managedCargoHome(rt), `{"installs":{"mtool 1.0.0 (registry+x)":{"bins":["mtool"]}}}`)
		env.exec.setLookPath("cargo", filepath.Join(defaultCargo, "bin", "cargo"))
		pkgs, err := (&provider{}).GlobalPackages(testContext(t), rt)
		if err != nil {
			t.Fatalf("GlobalPackages error: %v", err)
		}
		if len(pkgs) != 1 || pkgs[0].Name != "dtool" || !core.SamePath(pkgs[0].Runtime, defaultCargo) {
			t.Fatalf("packages = %+v", pkgs)
		}
	})

	t.Run("PATH cargo elsewhere falls back to default home", func(t *testing.T) {
		env := newTestRuntime(t, "linux", "amd64")
		rt := env.rt
		defaultCargo := systemCargoHome(rt)
		writeCrates2(t, defaultCargo, `{"installs":{"dtool 2.0.0 (registry+x)":{"bins":["dtool"]}}}`)
		env.exec.setLookPath("cargo", filepath.Join(env.root, "usr", "bin", "cargo"))
		pkgs, err := (&provider{}).GlobalPackages(testContext(t), rt)
		if err != nil {
			t.Fatalf("GlobalPackages error: %v", err)
		}
		if len(pkgs) != 1 || !core.SamePath(pkgs[0].Runtime, defaultCargo) {
			t.Fatalf("packages = %+v", pkgs)
		}
	})

	t.Run("selected managed without details falls back to managed homes", func(t *testing.T) {
		env := newTestRuntime(t, "linux", "amd64")
		rt := env.rt
		managedCargo := managedCargoHome(rt)
		writeCrates2(t, managedCargo, `{"installs":{"mtool 1.0.0 (registry+x)":{"bins":["mtool"]}}}`)
		sel := domain.Installation{
			ID:       "sel-managed",
			Provider: providerID,
			Name:     "stable-x86_64-unknown-linux-gnu",
			Source:   sourceManaged,
			Managed:  true,
		}
		rt.SetSelected(providerID, sel)
		pkgs, err := (&provider{}).GlobalPackages(testContext(t), rt)
		if err != nil {
			t.Fatalf("GlobalPackages error: %v", err)
		}
		if len(pkgs) != 1 || !core.SamePath(pkgs[0].Runtime, managedCargo) || pkgs[0].InstallationID != sel.ID {
			t.Fatalf("packages = %+v", pkgs)
		}
	})

	t.Run("selected system uses system homes", func(t *testing.T) {
		env := newTestRuntime(t, "linux", "amd64")
		rt := env.rt
		defaultCargo := systemCargoHome(rt)
		writeCrates2(t, defaultCargo, `{"installs":{"stool 3.0.0 (registry+x)":{"bins":["stool"]}}}`)
		sel := domain.Installation{
			ID:       "sel-system",
			Provider: providerID,
			Name:     "stable-x86_64-unknown-linux-gnu",
			Source:   sourceRustup,
		}
		rt.SetSelected(providerID, sel)
		pkgs, err := (&provider{}).GlobalPackages(testContext(t), rt)
		if err != nil {
			t.Fatalf("GlobalPackages error: %v", err)
		}
		if len(pkgs) != 1 || !core.SamePath(pkgs[0].Runtime, defaultCargo) || pkgs[0].InstallationID != sel.ID {
			t.Fatalf("packages = %+v", pkgs)
		}
	})

	t.Run("missing crates2 returns empty", func(t *testing.T) {
		env := newTestRuntime(t, "linux", "amd64")
		pkgs, err := (&provider{}).GlobalPackages(testContext(t), env.rt)
		if err != nil {
			t.Fatalf("GlobalPackages error: %v", err)
		}
		if len(pkgs) != 0 {
			t.Fatalf("packages = %+v, want empty", pkgs)
		}
	})

	t.Run("invalid crates2 returns error", func(t *testing.T) {
		env := newTestRuntime(t, "linux", "amd64")
		writeCrates2(t, systemCargoHome(env.rt), "{broken")
		if _, err := (&provider{}).GlobalPackages(testContext(t), env.rt); err == nil {
			t.Fatal("expected parse error")
		}
	})

	t.Run("canceled context", func(t *testing.T) {
		env := newTestRuntime(t, "linux", "amd64")
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if _, err := (&provider{}).GlobalPackages(ctx, env.rt); err == nil {
			t.Fatal("expected context error")
		}
	})
}

func TestPackagePlanValidation(t *testing.T) {
	env := newTestRuntime(t, "linux", "amd64")
	rt := env.rt
	writeFile(t, filepath.Join(systemCargoHome(rt), "bin", "cargo"), "cargo", 0o755)
	env.exec.setLookPath("cargo", filepath.Join(systemCargoHome(rt), "bin", "cargo"))
	base := domain.GlobalPackage{
		ID:       "pkg",
		Provider: providerID,
		Manager:  managerCargo,
		Name:     "ripgrep",
		Version:  "14.1.0",
		Path:     filepath.Join(systemCargoHome(rt), "bin", "rg"),
	}
	p := &provider{}

	badProvider := base
	badProvider.Provider = "npm"
	if _, err := p.PlanUninstallPackage(testContext(t), rt, badProvider); err == nil {
		t.Error("expected provider validation error")
	}
	if _, err := p.PlanUpgradePackage(testContext(t), rt, badProvider); err == nil {
		t.Error("expected provider validation error on upgrade")
	}

	badManager := base
	badManager.Manager = "npm"
	if _, err := p.PlanUninstallPackage(testContext(t), rt, badManager); err == nil {
		t.Error("expected manager validation error")
	}
	if _, err := p.PlanUpgradePackage(testContext(t), rt, badManager); err == nil {
		t.Error("expected manager validation error on upgrade")
	}

	for _, badName := range []string{"", "-rf", "--force", "rip grep", "a/b", "..", "."} {
		pkg := base
		pkg.Name = badName
		if _, err := p.PlanUninstallPackage(testContext(t), rt, pkg); err == nil {
			t.Errorf("uninstall name %q should be rejected", badName)
		}
		if _, err := p.PlanUpgradePackage(testContext(t), rt, pkg); err == nil {
			t.Errorf("upgrade name %q should be rejected", badName)
		}
	}
	if len(env.exec.recordedRuns()) != 0 {
		t.Errorf("validation failures executed commands: %+v", env.exec.recordedRuns())
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := p.PlanUninstallPackage(ctx, rt, base); err == nil {
		t.Error("canceled uninstall plan should error")
	}
	if _, err := p.PlanUpgradePackage(ctx, rt, base); err == nil {
		t.Error("canceled upgrade plan should error")
	}
}

func TestPlanUninstallPackageSuccess(t *testing.T) {
	env := newTestRuntime(t, "linux", "amd64")
	rt := env.rt
	cargoHome := systemCargoHome(rt)
	cargoBin := filepath.Join(cargoHome, "bin", "cargo")
	writeFile(t, cargoBin, "cargo", 0o755)
	writeCrates2(t, cargoHome, `{
  "installs": {
    "ripgrep 14.1.0 (registry+https://github.com/rust-lang/crates.io-index)": {"bins": ["rg"]},
    "fd-find 10.1.0 (registry+https://github.com/rust-lang/crates.io-index)": {"bins": ["fd"]}
  }
}`)
	env.exec.setLookPath("cargo", cargoBin)
	p := &provider{}
	pkgs, err := p.GlobalPackages(testContext(t), rt)
	if err != nil {
		t.Fatalf("GlobalPackages error: %v", err)
	}
	if len(pkgs) != 2 {
		t.Fatalf("packages = %+v", pkgs)
	}
	pkg := pkgs[0]
	for _, candidate := range pkgs {
		if candidate.Name == "ripgrep" {
			pkg = candidate
			break
		}
	}
	if pkg.Name != "ripgrep" {
		t.Fatalf("could not find ripgrep package in %+v", pkgs)
	}

	plan, err := p.PlanUninstallPackage(testContext(t), rt, pkg)
	if err != nil {
		t.Fatalf("PlanUninstallPackage error: %v", err)
	}
	if plan.Provider != providerID || plan.Operation != "package.uninstall" {
		t.Errorf("provider=%q operation=%q", plan.Provider, plan.Operation)
	}
	if !plan.Destructive {
		t.Errorf("Destructive = false, want true")
	}
	if !strings.Contains(plan.Title, "ripgrep") {
		t.Errorf("title = %q", plan.Title)
	}
	if len(plan.Steps) != 2 {
		t.Errorf("steps = %d, want 2", len(plan.Steps))
	}
	if len(plan.Warnings) == 0 {
		t.Errorf("warnings empty")
	}
	if plan.TargetDescription != pkg.Path {
		t.Errorf("TargetDescription = %q, want %q", plan.TargetDescription, pkg.Path)
	}
	if len(env.exec.recordedRuns()) != 0 {
		t.Errorf("plan creation executed commands: %+v", env.exec.recordedRuns())
	}

	var runReq core.ExecRequest
	env.exec.runFn = func(ctx context.Context, req core.ExecRequest) (core.ExecResult, error) {
		runReq = req
		writeCrates2(t, cargoHome, `{"installs":{"fd-find 10.1.0 (registry+https://github.com/rust-lang/crates.io-index)":{"bins":["fd"]}}}`)
		return core.ExecResult{ExitCode: 0}, nil
	}
	rep := &testReporter{}
	result, err := plan.Apply(testContext(t), rep)
	if err != nil {
		t.Fatalf("Apply error: %v", err)
	}
	if !core.SamePath(runReq.Command, cargoBin) {
		t.Errorf("command = %q, want %q", runReq.Command, cargoBin)
	}
	if strings.Join(runReq.Args, " ") != "uninstall ripgrep" {
		t.Errorf("args = %v, want [uninstall ripgrep]", runReq.Args)
	}
	if runReq.Timeout != packageUninstallTimeout {
		t.Errorf("timeout = %v, want %v", runReq.Timeout, packageUninstallTimeout)
	}
	if got := envLookupMust(t, runReq.Env, "CARGO_HOME"); got != cargoHome {
		t.Errorf("CARGO_HOME = %q, want %q", got, cargoHome)
	}
	if got := envLookupMust(t, runReq.Env, "RUSTUP_HOME"); got != systemRustupHome(rt) {
		t.Errorf("RUSTUP_HOME = %q, want %q", got, systemRustupHome(rt))
	}
	if envContainsKey(runReq.Env, "RUSTUP_TOOLCHAIN") {
		t.Errorf("env must not include RUSTUP_TOOLCHAIN without selection: %v", runReq.Env)
	}
	if !strings.Contains(result.Message, "ripgrep") || result.Outputs["package"] != "ripgrep" || result.Outputs["cargoHome"] != cargoHome {
		t.Errorf("result = %+v", result)
	}
	wantChanged := []string{pkg.Path, crates2Path(cargoHome)}
	if len(result.ChangedPaths) != 2 || !core.SamePath(result.ChangedPaths[0], wantChanged[0]) || !core.SamePath(result.ChangedPaths[1], wantChanged[1]) {
		t.Errorf("ChangedPaths = %v, want %v", result.ChangedPaths, wantChanged)
	}
	if len(rep.progresses) == 0 || rep.progresses[len(rep.progresses)-1] != 100 {
		t.Errorf("progresses = %v", rep.progresses)
	}
}

func TestPlanUninstallPackageSelectedEnv(t *testing.T) {
	env := newTestRuntime(t, "linux", "amd64")
	rt := env.rt
	triple := "x86_64-unknown-linux-gnu"
	managedCargo := managedCargoHome(rt)
	managedRustup := managedRustupHome(rt)
	cargoBin := filepath.Join(managedCargo, "bin", "cargo")
	writeFile(t, cargoBin, "managed cargo", 0o755)
	writeCrates2(t, managedCargo, `{"installs":{"ripgrep 14.1.0 (registry+x)":{"bins":["rg"]}}}`)
	sel := domain.Installation{
		ID:       "sel-managed",
		Provider: providerID,
		Name:     "stable-" + triple,
		Path:     filepath.Join(managedRustup, "toolchains", "stable-"+triple),
		Source:   sourceManaged,
		Managed:  true,
		Details:  map[string]string{"cargoHome": managedCargo, "rustupHome": managedRustup},
	}
	rt.SetSelected(providerID, sel)
	p := &provider{}
	pkgs, err := p.GlobalPackages(testContext(t), rt)
	if err != nil {
		t.Fatalf("GlobalPackages error: %v", err)
	}
	if len(pkgs) != 1 {
		t.Fatalf("packages = %+v", pkgs)
	}
	plan, err := p.PlanUninstallPackage(testContext(t), rt, pkgs[0])
	if err != nil {
		t.Fatalf("PlanUninstallPackage error: %v", err)
	}
	var runReq core.ExecRequest
	env.exec.runFn = func(ctx context.Context, req core.ExecRequest) (core.ExecResult, error) {
		runReq = req
		writeCrates2(t, managedCargo, `{"installs":{}}`)
		return core.ExecResult{}, nil
	}
	if _, err := plan.Apply(testContext(t), &testReporter{}); err != nil {
		t.Fatalf("Apply error: %v", err)
	}
	if !core.SamePath(runReq.Command, cargoBin) {
		t.Errorf("command = %q, want %q", runReq.Command, cargoBin)
	}
	if got := envLookupMust(t, runReq.Env, "CARGO_HOME"); got != managedCargo {
		t.Errorf("CARGO_HOME = %q, want %q", got, managedCargo)
	}
	if got := envLookupMust(t, runReq.Env, "RUSTUP_HOME"); got != managedRustup {
		t.Errorf("RUSTUP_HOME = %q, want %q", got, managedRustup)
	}
	if got := envLookupMust(t, runReq.Env, "RUSTUP_TOOLCHAIN"); got != "stable-"+triple {
		t.Errorf("RUSTUP_TOOLCHAIN = %q, want %q", got, "stable-"+triple)
	}
}

func TestPlanUninstallPackageSelectedWithoutSource(t *testing.T) {
	env := newTestRuntime(t, "linux", "amd64")
	rt := env.rt
	triple := "x86_64-unknown-linux-gnu"
	cargoHome := systemCargoHome(rt)
	rustupHome := systemRustupHome(rt)
	cargoBin := filepath.Join(cargoHome, "bin", "cargo")
	writeFile(t, cargoBin, "cargo", 0o755)
	writeCrates2(t, cargoHome, `{"installs":{"ripgrep 14.1.0 (registry+x)":{"bins":["rg"]}}}`)
	// A hand-built selection without Source still contributes RUSTUP_TOOLCHAIN.
	rt.SetSelected(providerID, domain.Installation{
		ID:       "sel-plain",
		Provider: providerID,
		Name:     "stable-" + triple,
		Details:  map[string]string{"cargoHome": cargoHome, "rustupHome": rustupHome},
	})
	p := &provider{}
	pkgs, err := p.GlobalPackages(testContext(t), rt)
	if err != nil {
		t.Fatalf("GlobalPackages error: %v", err)
	}
	if len(pkgs) != 1 || pkgs[0].InstallationID != "sel-plain" {
		t.Fatalf("packages = %+v", pkgs)
	}
	plan, err := p.PlanUninstallPackage(testContext(t), rt, pkgs[0])
	if err != nil {
		t.Fatalf("PlanUninstallPackage error: %v", err)
	}
	var runReq core.ExecRequest
	env.exec.runFn = func(ctx context.Context, req core.ExecRequest) (core.ExecResult, error) {
		runReq = req
		writeCrates2(t, cargoHome, `{"installs":{}}`)
		return core.ExecResult{}, nil
	}
	if _, err := plan.Apply(testContext(t), &testReporter{}); err != nil {
		t.Fatalf("Apply error: %v", err)
	}
	if got := envLookupMust(t, runReq.Env, "CARGO_HOME"); got != cargoHome {
		t.Errorf("CARGO_HOME = %q, want %q", got, cargoHome)
	}
	if got := envLookupMust(t, runReq.Env, "RUSTUP_HOME"); got != rustupHome {
		t.Errorf("RUSTUP_HOME = %q, want %q", got, rustupHome)
	}
	if got := envLookupMust(t, runReq.Env, "RUSTUP_TOOLCHAIN"); got != "stable-"+triple {
		t.Errorf("RUSTUP_TOOLCHAIN = %q, want %q", got, "stable-"+triple)
	}
}

func TestPlanUninstallPackageRuntimeOverride(t *testing.T) {
	env := newTestRuntime(t, "linux", "amd64")
	rt := env.rt
	managedCargo := managedCargoHome(rt)
	cargoBin := filepath.Join(managedCargo, "bin", "cargo")
	writeFile(t, cargoBin, "managed cargo", 0o755)
	writeCrates2(t, managedCargo, `{"installs":{"mtool 1.0.0 (registry+x)":{"bins":["mtool"]}}}`)
	pkg := domain.GlobalPackage{
		ID:       "pkg",
		Provider: providerID,
		Manager:  managerCargo,
		Name:     "mtool",
		Version:  "1.0.0",
		Runtime:  managedCargo,
		Path:     filepath.Join(managedCargo, "bin", "mtool"),
	}
	plan, err := (&provider{}).PlanUninstallPackage(testContext(t), rt, pkg)
	if err != nil {
		t.Fatalf("PlanUninstallPackage error: %v", err)
	}
	var runReq core.ExecRequest
	env.exec.runFn = func(ctx context.Context, req core.ExecRequest) (core.ExecResult, error) {
		runReq = req
		writeCrates2(t, managedCargo, `{"installs":{}}`)
		return core.ExecResult{}, nil
	}
	if _, err := plan.Apply(testContext(t), &testReporter{}); err != nil {
		t.Fatalf("Apply error: %v", err)
	}
	if !core.SamePath(runReq.Command, cargoBin) {
		t.Errorf("command = %q, want %q", runReq.Command, cargoBin)
	}
	if got := envLookupMust(t, runReq.Env, "CARGO_HOME"); got != managedCargo {
		t.Errorf("CARGO_HOME = %q, want %q", got, managedCargo)
	}
	if got := envLookupMust(t, runReq.Env, "RUSTUP_HOME"); got != managedRustupHome(rt) {
		t.Errorf("RUSTUP_HOME = %q, want managed rustup home", got)
	}
	if envContainsKey(runReq.Env, "RUSTUP_TOOLCHAIN") {
		t.Errorf("env must not include RUSTUP_TOOLCHAIN without selection: %v", runReq.Env)
	}
}

func TestPlanUninstallPackageFailures(t *testing.T) {
	env := newTestRuntime(t, "linux", "amd64")
	rt := env.rt
	cargoHome := systemCargoHome(rt)
	cargoBin := filepath.Join(cargoHome, "bin", "cargo")
	writeFile(t, cargoBin, "cargo", 0o755)
	env.exec.setLookPath("cargo", cargoBin)
	pkg := domain.GlobalPackage{
		ID: "pkg", Provider: providerID, Manager: managerCargo,
		Name: "ripgrep", Version: "14.1.0",
		Path: filepath.Join(cargoHome, "bin", "rg"),
	}
	withCrate := `{"installs":{"ripgrep 14.1.0 (registry+x)":{"bins":["rg"]}}}`
	writeCrates2(t, cargoHome, withCrate)

	t.Run("command failure", func(t *testing.T) {
		plan, err := (&provider{}).PlanUninstallPackage(testContext(t), rt, pkg)
		if err != nil {
			t.Fatalf("PlanUninstallPackage error: %v", err)
		}
		env.exec.runFn = func(ctx context.Context, req core.ExecRequest) (core.ExecResult, error) {
			return core.ExecResult{ExitCode: 1, Stderr: "permission denied"}, context.DeadlineExceeded
		}
		_, err = plan.Apply(testContext(t), &testReporter{})
		if err == nil || !strings.Contains(err.Error(), "卸载 Cargo 全局工具 ripgrep 失败") || !strings.Contains(err.Error(), "permission denied") {
			t.Fatalf("Apply error = %v", err)
		}
	})

	t.Run("crate still installed", func(t *testing.T) {
		writeCrates2(t, cargoHome, withCrate)
		plan, err := (&provider{}).PlanUninstallPackage(testContext(t), rt, pkg)
		if err != nil {
			t.Fatalf("PlanUninstallPackage error: %v", err)
		}
		env.exec.runFn = func(ctx context.Context, req core.ExecRequest) (core.ExecResult, error) {
			return core.ExecResult{}, nil // crates2 unchanged
		}
		_, err = plan.Apply(testContext(t), &testReporter{})
		if err == nil || !strings.Contains(err.Error(), "仍然记录工具 ripgrep") {
			t.Fatalf("Apply error = %v, want still-recorded error", err)
		}
	})

	t.Run("crates2 corrupted after uninstall", func(t *testing.T) {
		plan, err := (&provider{}).PlanUninstallPackage(testContext(t), rt, pkg)
		if err != nil {
			t.Fatalf("PlanUninstallPackage error: %v", err)
		}
		env.exec.runFn = func(ctx context.Context, req core.ExecRequest) (core.ExecResult, error) {
			writeCrates2(t, cargoHome, "{bad")
			return core.ExecResult{}, nil
		}
		_, err = plan.Apply(testContext(t), &testReporter{})
		if err == nil || !strings.Contains(err.Error(), "卸载后校验失败") {
			t.Fatalf("Apply error = %v, want verification error", err)
		}
	})

	t.Run("missing cargo binary", func(t *testing.T) {
		emptyEnv := newTestRuntime(t, "linux", "amd64")
		if _, err := (&provider{}).PlanUninstallPackage(testContext(t), emptyEnv.rt, pkg); err == nil || !strings.Contains(err.Error(), "未找到 cargo 可执行文件") {
			t.Fatalf("error = %v, want missing cargo error", err)
		}
		if _, err := (&provider{}).PlanUpgradePackage(testContext(t), emptyEnv.rt, pkg); err == nil || !strings.Contains(err.Error(), "未找到 cargo 可执行文件") {
			t.Fatalf("upgrade error = %v, want missing cargo error", err)
		}
	})

	t.Run("canceled apply", func(t *testing.T) {
		plan, err := (&provider{}).PlanUninstallPackage(testContext(t), rt, pkg)
		if err != nil {
			t.Fatalf("PlanUninstallPackage error: %v", err)
		}
		before := len(env.exec.recordedRuns())
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if _, err := plan.Apply(ctx, &testReporter{}); err == nil {
			t.Fatal("Apply error = nil for canceled context")
		}
		if len(env.exec.recordedRuns()) != before {
			t.Errorf("canceled apply executed commands")
		}
	})
}

func TestPlanUpgradePackageSuccess(t *testing.T) {
	env := newTestRuntime(t, "linux", "amd64")
	rt := env.rt
	cargoHome := systemCargoHome(rt)
	cargoBin := filepath.Join(cargoHome, "bin", "cargo")
	writeFile(t, cargoBin, "cargo", 0o755)
	writeCrates2(t, cargoHome, `{"installs":{"ripgrep 14.1.0 (registry+x)":{"bins":["rg"]}}}`)
	env.exec.setLookPath("cargo", cargoBin)
	pkg := domain.GlobalPackage{
		ID: "pkg", Provider: providerID, Manager: managerCargo,
		Name: "ripgrep", Version: "14.1.0",
		Path: filepath.Join(cargoHome, "bin", "rg"),
	}
	plan, err := (&provider{}).PlanUpgradePackage(testContext(t), rt, pkg)
	if err != nil {
		t.Fatalf("PlanUpgradePackage error: %v", err)
	}
	if plan.Provider != providerID || plan.Operation != "package.upgrade" {
		t.Errorf("provider=%q operation=%q", plan.Provider, plan.Operation)
	}
	if plan.Destructive {
		t.Errorf("upgrade package should not be Destructive")
	}
	if !strings.Contains(plan.Title, "ripgrep") {
		t.Errorf("title = %q", plan.Title)
	}
	if len(plan.Steps) != 2 {
		t.Errorf("steps = %d, want 2", len(plan.Steps))
	}
	warningsJoined := strings.Join(plan.Warnings, "\n")
	if !strings.Contains(warningsJoined, "编译") || !strings.Contains(warningsJoined, "--force") {
		t.Errorf("warnings = %v, want compile time and --force hints", plan.Warnings)
	}
	if plan.TargetDescription != pkg.Path {
		t.Errorf("TargetDescription = %q", plan.TargetDescription)
	}

	var runReq core.ExecRequest
	env.exec.runFn = func(ctx context.Context, req core.ExecRequest) (core.ExecResult, error) {
		runReq = req
		writeCrates2(t, cargoHome, `{"installs":{"ripgrep 14.1.1 (registry+x)":{"bins":["rg"]}}}`)
		return core.ExecResult{ExitCode: 0}, nil
	}
	rep := &testReporter{}
	result, err := plan.Apply(testContext(t), rep)
	if err != nil {
		t.Fatalf("Apply error: %v", err)
	}
	if !core.SamePath(runReq.Command, cargoBin) {
		t.Errorf("command = %q, want %q", runReq.Command, cargoBin)
	}
	if strings.Join(runReq.Args, " ") != "install --force ripgrep" {
		t.Errorf("args = %v, want [install --force ripgrep]", runReq.Args)
	}
	if runReq.Timeout != packageInstallTimeout {
		t.Errorf("timeout = %v, want %v", runReq.Timeout, packageInstallTimeout)
	}
	if got := envLookupMust(t, runReq.Env, "CARGO_HOME"); got != cargoHome {
		t.Errorf("CARGO_HOME = %q", got)
	}
	if got := envLookupMust(t, runReq.Env, "RUSTUP_HOME"); got != systemRustupHome(rt) {
		t.Errorf("RUSTUP_HOME = %q", got)
	}
	if envContainsKey(runReq.Env, "RUSTUP_TOOLCHAIN") {
		t.Errorf("env must not include RUSTUP_TOOLCHAIN without selection")
	}
	if !strings.Contains(result.Message, "ripgrep") || !strings.Contains(result.Message, "升级") {
		t.Errorf("result message = %q", result.Message)
	}
	if result.Outputs["package"] != "ripgrep" || result.Outputs["cargoHome"] != cargoHome {
		t.Errorf("outputs = %v", result.Outputs)
	}
	if len(result.ChangedPaths) != 2 || !core.SamePath(result.ChangedPaths[0], pkg.Path) || !core.SamePath(result.ChangedPaths[1], crates2Path(cargoHome)) {
		t.Errorf("ChangedPaths = %v", result.ChangedPaths)
	}
	if len(rep.progresses) == 0 || rep.progresses[len(rep.progresses)-1] != 100 {
		t.Errorf("progresses = %v", rep.progresses)
	}
}

func TestPlanUpgradePackageSelectedEnvAndFailures(t *testing.T) {
	env := newTestRuntime(t, "linux", "amd64")
	rt := env.rt
	triple := "x86_64-unknown-linux-gnu"
	managedCargo := managedCargoHome(rt)
	managedRustup := managedRustupHome(rt)
	cargoBin := filepath.Join(managedCargo, "bin", "cargo")
	writeFile(t, cargoBin, "managed cargo", 0o755)
	writeCrates2(t, managedCargo, `{"installs":{"ripgrep 14.1.0 (registry+x)":{"bins":["rg"]}}}`)
	sel := domain.Installation{
		ID:       "sel-managed",
		Provider: providerID,
		Name:     "stable-" + triple,
		Path:     filepath.Join(managedRustup, "toolchains", "stable-"+triple),
		Source:   sourceManaged,
		Managed:  true,
		Details:  map[string]string{"cargoHome": managedCargo, "rustupHome": managedRustup},
	}
	rt.SetSelected(providerID, sel)
	pkg := domain.GlobalPackage{
		ID: "pkg", Provider: providerID, Manager: managerCargo,
		Name: "ripgrep", Version: "14.1.0",
		Path: filepath.Join(managedCargo, "bin", "rg"),
	}
	plan, err := (&provider{}).PlanUpgradePackage(testContext(t), rt, pkg)
	if err != nil {
		t.Fatalf("PlanUpgradePackage error: %v", err)
	}
	var runReq core.ExecRequest
	env.exec.runFn = func(ctx context.Context, req core.ExecRequest) (core.ExecResult, error) {
		runReq = req
		return core.ExecResult{}, nil // leaves old entry, still records name
	}
	if _, err := plan.Apply(testContext(t), &testReporter{}); err != nil {
		t.Fatalf("Apply error: %v", err)
	}
	if !core.SamePath(runReq.Command, cargoBin) {
		t.Errorf("command = %q, want %q", runReq.Command, cargoBin)
	}
	if got := envLookupMust(t, runReq.Env, "CARGO_HOME"); got != managedCargo {
		t.Errorf("CARGO_HOME = %q", got)
	}
	if got := envLookupMust(t, runReq.Env, "RUSTUP_HOME"); got != managedRustup {
		t.Errorf("RUSTUP_HOME = %q", got)
	}
	if got := envLookupMust(t, runReq.Env, "RUSTUP_TOOLCHAIN"); got != "stable-"+triple {
		t.Errorf("RUSTUP_TOOLCHAIN = %q", got)
	}

	t.Run("name missing after install", func(t *testing.T) {
		writeCrates2(t, managedCargo, `{"installs":{}}`)
		plan, err := (&provider{}).PlanUpgradePackage(testContext(t), rt, pkg)
		if err != nil {
			t.Fatalf("PlanUpgradePackage error: %v", err)
		}
		env.exec.runFn = func(ctx context.Context, req core.ExecRequest) (core.ExecResult, error) {
			return core.ExecResult{}, nil
		}
		_, err = plan.Apply(testContext(t), &testReporter{})
		if err == nil || !strings.Contains(err.Error(), "未在") || !strings.Contains(err.Error(), "找到工具 ripgrep") {
			t.Fatalf("Apply error = %v, want missing-after-install error", err)
		}
	})

	t.Run("command failure", func(t *testing.T) {
		plan, err := (&provider{}).PlanUpgradePackage(testContext(t), rt, pkg)
		if err != nil {
			t.Fatalf("PlanUpgradePackage error: %v", err)
		}
		env.exec.runFn = func(ctx context.Context, req core.ExecRequest) (core.ExecResult, error) {
			return core.ExecResult{ExitCode: 1, Stderr: "compile error"}, context.DeadlineExceeded
		}
		_, err = plan.Apply(testContext(t), &testReporter{})
		if err == nil || !strings.Contains(err.Error(), "升级 Cargo 全局工具 ripgrep 失败") || !strings.Contains(err.Error(), "compile error") {
			t.Fatalf("Apply error = %v", err)
		}
	})

	t.Run("crates2 corrupted after upgrade", func(t *testing.T) {
		plan, err := (&provider{}).PlanUpgradePackage(testContext(t), rt, pkg)
		if err != nil {
			t.Fatalf("PlanUpgradePackage error: %v", err)
		}
		env.exec.runFn = func(ctx context.Context, req core.ExecRequest) (core.ExecResult, error) {
			writeCrates2(t, managedCargo, "{bad")
			return core.ExecResult{}, nil
		}
		_, err = plan.Apply(testContext(t), &testReporter{})
		if err == nil || !strings.Contains(err.Error(), "升级后校验失败") {
			t.Fatalf("Apply error = %v, want verification error", err)
		}
	})

	t.Run("canceled apply", func(t *testing.T) {
		plan, err := (&provider{}).PlanUpgradePackage(testContext(t), rt, pkg)
		if err != nil {
			t.Fatalf("PlanUpgradePackage error: %v", err)
		}
		before := len(env.exec.recordedRuns())
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if _, err := plan.Apply(ctx, &testReporter{}); err == nil {
			t.Fatal("Apply error = nil for canceled context")
		}
		if len(env.exec.recordedRuns()) != before {
			t.Errorf("canceled apply executed commands")
		}
	})

	t.Run("empty pkg path uses cargo home as target description", func(t *testing.T) {
		writeCrates2(t, managedCargo, `{"installs":{"ripgrep 14.1.0 (registry+x)":{"bins":["rg"]}}}`)
		noPath := pkg
		noPath.Path = ""
		plan, err := (&provider{}).PlanUpgradePackage(testContext(t), rt, noPath)
		if err != nil {
			t.Fatalf("PlanUpgradePackage error: %v", err)
		}
		if !core.SamePath(plan.TargetDescription, managedCargo) {
			t.Errorf("TargetDescription = %q, want %q", plan.TargetDescription, managedCargo)
		}
		env.exec.runFn = func(ctx context.Context, req core.ExecRequest) (core.ExecResult, error) {
			return core.ExecResult{}, nil
		}
		result, err := plan.Apply(testContext(t), &testReporter{})
		if err != nil {
			t.Fatalf("Apply error: %v", err)
		}
		if len(result.ChangedPaths) != 1 || !core.SamePath(result.ChangedPaths[0], crates2Path(managedCargo)) {
			t.Errorf("ChangedPaths = %v", result.ChangedPaths)
		}
	})
}
