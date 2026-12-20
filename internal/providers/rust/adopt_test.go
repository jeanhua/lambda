package rust

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
	"github.com/jeanhua/lambda/internal/planner"
)

func TestPlanAdoptRustupToolchain(t *testing.T) {
	env := newTestRuntime(t, "linux", "amd64")
	ctx := context.Background()
	toolchain := "stable-x86_64-unknown-linux-gnu"
	extRoot := filepath.Join(env.root, "external-rustup")
	extCargo := filepath.Join(env.root, "external-cargo")
	rustupSrc := filepath.Join(extCargo, "bin", "rustup")
	writeFile(t, rustupSrc, "external-rustup-binary", 0o755)
	source := filepath.Join(extRoot, "toolchains", toolchain)
	writeFile(t, filepath.Join(source, "bin", "rustc"), "rustc-binary", 0o755)
	writeFile(t, filepath.Join(source, "bin", "cargo"), "cargo-binary", 0o755)
	settingsPath := filepath.Join(extRoot, "settings.toml")
	writeFile(t, settingsPath, "default_toolchain = \""+toolchain+"\"\n", 0o644)
	env.setEnv(map[string]string{"CARGO_HOME": extCargo})

	inst := domain.Installation{
		ID:         "rust-external",
		Provider:   providerID,
		Name:       "Rust " + toolchain,
		Version:    "1.80.0",
		Path:       source,
		Executable: filepath.Join(source, "bin", "rustc"),
		Source:     sourceRustup,
		Details: map[string]string{
			"toolchain": toolchain,
			"cargoHome": extCargo,
		},
	}
	adopter, ok := New().(core.Adopter)
	if !ok {
		t.Fatal("rust provider does not implement core.Adopter")
	}
	managedRustup := managedRustupHome(env.rt)
	managedCargo := managedCargoHome(env.rt)
	target := filepath.Join(managedRustup, "toolchains", toolchain)
	cargoBin := filepath.Join(managedCargo, "bin")

	plan, err := adopter.PlanAdopt(ctx, env.rt, inst, domain.AdoptRequest{RemoveSource: true, Activate: true})
	if err != nil {
		t.Fatalf("PlanAdopt: %v", err)
	}
	if plan.Target == nil || !core.SamePath(plan.Target.Path, target) {
		t.Fatalf("target = %+v, want %s", plan.Target, target)
	}
	if !plan.Destructive {
		t.Fatal("RemoveSource plan must be destructive")
	}
	if plan.Target.Activation == nil || len(plan.Target.Activation.PathDirs) != 1 || !core.SamePath(plan.Target.Activation.PathDirs[0], cargoBin) {
		t.Fatalf("activation = %+v", plan.Target.Activation)
	}
	if plan.Target.Activation.Env["RUSTUP_HOME"] != managedRustup ||
		plan.Target.Activation.Env["CARGO_HOME"] != managedCargo ||
		plan.Target.Activation.Env["RUSTUP_TOOLCHAIN"] != toolchain {
		t.Fatalf("activation env = %v", plan.Target.Activation.Env)
	}
	if plan.Target.Details["toolchain"] != toolchain {
		t.Fatalf("details = %v", plan.Target.Details)
	}
	warnings := strings.Join(plan.Warnings, "\n")
	if !strings.Contains(warnings, "独立的 RUSTUP_HOME") || !strings.Contains(warnings, "settings.toml") {
		t.Fatalf("warnings = %v", plan.Warnings)
	}
	if len(plan.Steps) < 3 {
		t.Fatalf("expected rustup proxy preparation step in %d steps", len(plan.Steps))
	}
	// Planning must be strictly read-only.
	if _, err := os.Lstat(target); !os.IsNotExist(err) {
		t.Fatalf("planning created target: %v", err)
	}
	if _, err := os.Lstat(cargoBin); !os.IsNotExist(err) {
		t.Fatalf("planning created managed cargo bin: %v", err)
	}

	res, err := plan.Apply(ctx, planner.NopReporter{})
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if res.Outputs["toolchain"] != toolchain || !core.SamePath(res.Outputs["rustupHome"], managedRustup) ||
		!core.SamePath(res.Outputs["cargoHome"], managedCargo) || res.Outputs["externalRustup"] == "" {
		t.Fatalf("outputs = %v", res.Outputs)
	}
	if _, err := os.Stat(filepath.Join(target, "bin", "rustc")); err != nil {
		t.Fatalf("managed rustc missing: %v", err)
	}
	if _, err := os.Stat(filepath.Join(cargoBin, "rustup")); err != nil {
		t.Fatalf("managed rustup missing: %v", err)
	}
	for _, proxy := range []string{"cargo", "rustc", "rustdoc", "rustfmt", "cargo-clippy", "clippy-driver", "cargo-miri"} {
		if _, err := os.Stat(filepath.Join(cargoBin, proxy)); err != nil {
			t.Fatalf("managed proxy %s missing: %v", proxy, err)
		}
	}
	if _, err := os.Lstat(source); !os.IsNotExist(err) {
		t.Fatalf("source should be removed: %v", err)
	}
	if _, err := os.Stat(rustupSrc); err != nil {
		t.Fatalf("external rustup should remain: %v", err)
	}
	if data, err := os.ReadFile(settingsPath); err != nil || !strings.Contains(string(data), toolchain) {
		t.Fatalf("external settings should remain untouched: %q, %v", string(data), err)
	}
}

func TestPlanAdoptRustupPreservesExistingManagedProxy(t *testing.T) {
	env := newTestRuntime(t, "linux", "amd64")
	ctx := context.Background()
	toolchain := "1.81.0-x86_64-unknown-linux-gnu"
	extCargo := filepath.Join(env.root, "external-cargo")
	writeFile(t, filepath.Join(extCargo, "bin", "rustup"), "external-rustup", 0o755)
	source := filepath.Join(env.root, "external-rustup", "toolchains", toolchain)
	writeFile(t, filepath.Join(source, "bin", "rustc"), "rustc", 0o755)
	env.setEnv(map[string]string{"CARGO_HOME": extCargo})

	managedCargo := managedCargoHome(env.rt)
	existing := filepath.Join(managedCargo, "bin", "cargo")
	writeFile(t, existing, "custom-managed-cargo", 0o755)
	inst := domain.Installation{
		ID:         "rust-external-2",
		Provider:   providerID,
		Version:    "1.81.0",
		Path:       source,
		Executable: filepath.Join(source, "bin", "rustc"),
		Source:     sourceRustup,
		Details: map[string]string{
			"toolchain": toolchain,
			"cargoHome": extCargo,
		},
	}
	adopter := New().(core.Adopter)
	plan, err := adopter.PlanAdopt(ctx, env.rt, inst, domain.AdoptRequest{})
	if err != nil {
		t.Fatalf("PlanAdopt: %v", err)
	}
	if _, err := plan.Apply(ctx, planner.NopReporter{}); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if data, err := os.ReadFile(existing); err != nil || string(data) != "custom-managed-cargo" {
		t.Fatalf("existing managed proxy overwritten: %q, %v", string(data), err)
	}
	if _, err := os.Stat(filepath.Join(managedCargo, "bin", "rustc")); err != nil {
		t.Fatalf("proxy rustc missing: %v", err)
	}
	if _, err := os.Stat(source); err != nil {
		t.Fatalf("source should remain without RemoveSource: %v", err)
	}
}

func TestPlanAdoptRustupRejectsInvalid(t *testing.T) {
	env := newTestRuntime(t, "linux", "amd64")
	ctx := context.Background()
	toolchain := "stable-x86_64-unknown-linux-gnu"
	extCargo := filepath.Join(env.root, "external-cargo")
	writeFile(t, filepath.Join(extCargo, "bin", "rustup"), "rustup", 0o755)
	source := filepath.Join(env.root, "external-rustup", "toolchains", toolchain)
	writeFile(t, filepath.Join(source, "bin", "rustc"), "rustc", 0o755)
	env.setEnv(map[string]string{"CARGO_HOME": extCargo})
	adopter := New().(core.Adopter)
	base := domain.Installation{
		Provider:   providerID,
		Version:    "1.80.0",
		Path:       source,
		Executable: filepath.Join(source, "bin", "rustc"),
		Source:     sourceRustup,
		Details:    map[string]string{"toolchain": toolchain, "cargoHome": extCargo},
	}

	standalone := base
	standalone.Source = sourcePath
	if _, err := adopter.PlanAdopt(ctx, env.rt, standalone, domain.AdoptRequest{}); err == nil || !strings.Contains(err.Error(), "仅支持转入由 rustup 管理") {
		t.Fatalf("standalone error = %v", err)
	}
	managed := base
	managed.Managed = true
	if _, err := adopter.PlanAdopt(ctx, env.rt, managed, domain.AdoptRequest{}); err == nil || !strings.Contains(err.Error(), "已由 Lambda 托管") {
		t.Fatalf("managed error = %v", err)
	}
	noVersion := base
	noVersion.Version = ""
	if _, err := adopter.PlanAdopt(ctx, env.rt, noVersion, domain.AdoptRequest{}); err == nil || !strings.Contains(err.Error(), "无法确定 Rust 工具链") {
		t.Fatalf("missing version error = %v", err)
	}
	mismatch := base
	mismatch.Details = map[string]string{"toolchain": "nightly-x86_64-unknown-linux-gnu", "cargoHome": extCargo}
	if _, err := adopter.PlanAdopt(ctx, env.rt, mismatch, domain.AdoptRequest{}); err == nil || !strings.Contains(err.Error(), "不一致") {
		t.Fatalf("toolchain mismatch error = %v", err)
	}
	badName := base
	badName.Details = map[string]string{"toolchain": "bad/name", "cargoHome": extCargo}
	if _, err := adopter.PlanAdopt(ctx, env.rt, badName, domain.AdoptRequest{}); err == nil || !strings.Contains(err.Error(), "无效的工具链目录名称") {
		t.Fatalf("invalid toolchain error = %v", err)
	}

	// Target conflict must be detected during planning.
	conflictTarget := filepath.Join(managedRustupHome(env.rt), "toolchains", toolchain)
	writeFile(t, filepath.Join(conflictTarget, "bin", "rustc"), "existing", 0o755)
	if _, err := adopter.PlanAdopt(ctx, env.rt, base, domain.AdoptRequest{}); err == nil || !strings.Contains(err.Error(), "已存在") {
		t.Fatalf("target conflict error = %v", err)
	}
}

func TestPlanAdoptRustupMissingRustup(t *testing.T) {
	env := newTestRuntime(t, "linux", "amd64")
	ctx := context.Background()
	toolchain := "stable-x86_64-unknown-linux-gnu"
	extCargo := filepath.Join(env.root, "empty-cargo")
	source := filepath.Join(env.root, "external-rustup", "toolchains", toolchain)
	writeFile(t, filepath.Join(source, "bin", "rustc"), "rustc", 0o755)
	env.setEnv(map[string]string{"CARGO_HOME": extCargo})
	inst := domain.Installation{
		Provider: providerID,
		Version:  "1.80.0",
		Path:     source,
		Source:   sourceRustup,
		Details:  map[string]string{"toolchain": toolchain, "cargoHome": extCargo},
	}
	adopter := New().(core.Adopter)
	if _, err := adopter.PlanAdopt(ctx, env.rt, inst, domain.AdoptRequest{}); err == nil || !strings.Contains(err.Error(), "未找到外部 rustup 可执行文件") {
		t.Fatalf("missing rustup error = %v", err)
	}
}
