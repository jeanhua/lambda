package rust

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
	"github.com/jeanhua/lambda/internal/planner"
)

type crates2File struct {
	Installs map[string]crates2Install `json:"installs"`
}

type crates2Install struct {
	Bins []string `json:"bins"`
}

type installedCrate struct {
	Name    string
	Version string
	Bins    []string
	Key     string
}

type cargoRuntime struct {
	cargoHome  string
	rustupHome string
	cargoBin   string
	toolchain  string // exported as RUSTUP_TOOLCHAIN only when a selection applies
	selected   bool
}

func crates2Path(cargoHome string) string {
	return filepath.Join(cargoHome, ".crates2.json")
}

// readCrates2 parses <cargoHome>/.crates2.json. A missing file yields no
// installed crates and no error.
func readCrates2(cargoHome string) ([]installedCrate, error) {
	if strings.TrimSpace(cargoHome) == "" {
		return nil, nil
	}
	path := crates2Path(cargoHome)
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("读取 %s 失败: %w", path, err)
	}
	if strings.TrimSpace(string(data)) == "" {
		return nil, nil
	}
	var doc crates2File
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("解析 %s 失败: %w", path, err)
	}
	keys := make([]string, 0, len(doc.Installs))
	for key := range doc.Installs {
		keys = append(keys, key)
	}
	sort.Strings(keys)

	crates := make([]installedCrate, 0, len(keys))
	for _, key := range keys {
		fields := strings.Fields(key)
		if len(fields) < 2 {
			continue
		}
		name, version := fields[0], fields[1]
		if err := validateCrateName(name); err != nil {
			continue
		}
		meta := doc.Installs[key]
		crates = append(crates, installedCrate{
			Name:    name,
			Version: version,
			Bins:    append([]string(nil), meta.Bins...),
			Key:     key,
		})
	}
	return crates, nil
}

func packagePathFromCrate(cargoHome string, crate installedCrate) string {
	binDir := filepath.Join(cargoHome, "bin")
	for _, raw := range crate.Bins {
		bin := strings.TrimSpace(raw)
		if bin == "" {
			continue
		}
		candidate := filepath.Join(binDir, bin)
		if core.SamePath(candidate, binDir) || !core.IsWithin(binDir, candidate) {
			continue
		}
		return candidate
	}
	return filepath.Join(binDir, crate.Name)
}

func installationCargoHome(rt *core.Runtime, inst domain.Installation) string {
	if inst.Details != nil {
		if v := strings.TrimSpace(inst.Details["cargoHome"]); v != "" {
			return v
		}
	}
	if inst.Activation != nil {
		if v := strings.TrimSpace(inst.Activation.Env["CARGO_HOME"]); v != "" {
			return v
		}
	}
	if inst.Source == sourceManaged || inst.Managed {
		return managedCargoHome(rt)
	}
	return systemCargoHome(rt)
}

func installationRustupHome(rt *core.Runtime, inst domain.Installation) string {
	if inst.Details != nil {
		if v := strings.TrimSpace(inst.Details["rustupHome"]); v != "" {
			return v
		}
	}
	if inst.Activation != nil {
		if v := strings.TrimSpace(inst.Activation.Env["RUSTUP_HOME"]); v != "" {
			return v
		}
	}
	if inst.Source == sourceManaged || inst.Managed {
		return managedRustupHome(rt)
	}
	return systemRustupHome(rt)
}

// selectedToolchainName returns the toolchain name a selected installation
// contributes as RUSTUP_TOOLCHAIN. Standalone PATH installations are not
// managed by rustup and therefore never export RUSTUP_TOOLCHAIN.
func selectedToolchainName(rt *core.Runtime, sel domain.Installation) string {
	if sel.Source == sourcePath {
		return ""
	}
	if v := strings.TrimSpace(sel.Name); v != "" {
		return v
	}
	if v := strings.TrimSpace(sel.Details["toolchain"]); v != "" {
		return v
	}
	if sel.Activation != nil {
		if v := strings.TrimSpace(sel.Activation.Env["RUSTUP_TOOLCHAIN"]); v != "" {
			return v
		}
	}
	return strings.TrimSpace(rt.Getenv("RUSTUP_TOOLCHAIN"))
}

func cargoBinaryFor(rt *core.Runtime, cargoHome string) string {
	if strings.TrimSpace(cargoHome) != "" {
		if exe, ok := findExecutable(filepath.Join(cargoHome, "bin"), "cargo", rt.GOOS); ok {
			return exe
		}
	}
	if p, err := rt.Exec.LookPath("cargo"); err == nil && strings.TrimSpace(p) != "" {
		return strings.TrimSpace(p)
	}
	return ""
}

// resolveCargoRuntime chooses the Cargo home and binary used for global
// packages: the selected Rust installation first, then PATH proxies, then the
// default cargo home.
func resolveCargoRuntime(rt *core.Runtime) cargoRuntime {
	defaultCargo := systemCargoHome(rt)
	defaultRustup := systemRustupHome(rt)

	if sel, ok := rt.Selected(providerID); ok {
		cargoHome := installationCargoHome(rt, sel)
		rustupHome := installationRustupHome(rt, sel)
		if cargoHome == "" {
			cargoHome = defaultCargo
		}
		if rustupHome == "" {
			rustupHome = defaultRustup
		}
		toolchain := selectedToolchainName(rt, sel)
		return cargoRuntime{
			cargoHome:  cargoHome,
			rustupHome: rustupHome,
			cargoBin:   cargoBinaryFor(rt, cargoHome),
			toolchain:  toolchain,
			selected:   true,
		}
	}

	cargoHome := defaultCargo
	rustupHome := defaultRustup
	cargoPath, err := rt.Exec.LookPath("cargo")
	cargoPath = strings.TrimSpace(cargoPath)
	if err == nil && cargoPath != "" {
		if core.IsWithin(filepath.Join(managedCargoHome(rt), "bin"), cargoPath) {
			cargoHome = managedCargoHome(rt)
			rustupHome = managedRustupHome(rt)
		} else if core.IsWithin(filepath.Join(defaultCargo, "bin"), cargoPath) {
			cargoHome = defaultCargo
			rustupHome = defaultRustup
		}
	}
	return cargoRuntime{
		cargoHome:  cargoHome,
		rustupHome: rustupHome,
		cargoBin:   cargoBinaryFor(rt, cargoHome),
	}
}

func resolvePackageCargoRuntime(rt *core.Runtime, pkg domain.GlobalPackage) cargoRuntime {
	base := resolveCargoRuntime(rt)
	home := strings.TrimSpace(pkg.Runtime)
	if home == "" {
		return base
	}
	if core.SamePath(home, base.cargoHome) {
		return base
	}
	r := cargoRuntime{
		cargoHome: home,
		cargoBin:  cargoBinaryFor(rt, home),
	}
	if core.SamePath(home, managedCargoHome(rt)) {
		r.rustupHome = managedRustupHome(rt)
	} else {
		r.rustupHome = systemRustupHome(rt)
	}
	if sel, ok := rt.Selected(providerID); ok && core.SamePath(installationCargoHome(rt, sel), home) {
		r.rustupHome = installationRustupHome(rt, sel)
		r.toolchain = selectedToolchainName(rt, sel)
		r.selected = true
	}
	return r
}

func packageCommandEnv(rt *core.Runtime, runtime cargoRuntime) []string {
	extra := map[string]string{"CARGO_HOME": runtime.cargoHome}
	if strings.TrimSpace(runtime.rustupHome) != "" {
		extra["RUSTUP_HOME"] = runtime.rustupHome
	}
	if runtime.selected && strings.TrimSpace(runtime.toolchain) != "" {
		extra["RUSTUP_TOOLCHAIN"] = runtime.toolchain
	}
	base := rt.BaseEnv()
	filtered := make([]string, 0, len(base)+len(extra))
	for _, kv := range base {
		key, _, _ := strings.Cut(kv, "=")
		if strings.EqualFold(key, "RUSTUP_TOOLCHAIN") ||
			strings.EqualFold(key, "RUSTUP_HOME") ||
			strings.EqualFold(key, "CARGO_HOME") {
			continue
		}
		filtered = append(filtered, kv)
	}
	return core.MergeEnv(filtered, extra)
}

// GlobalPackages implements core.PackageManager. It reads installed tools from
// <cargoHome>/.crates2.json.
func (p *provider) GlobalPackages(ctx context.Context, rt *core.Runtime) ([]domain.GlobalPackage, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	runtime := resolveCargoRuntime(rt)
	crates, err := readCrates2(runtime.cargoHome)
	if err != nil {
		return nil, err
	}
	installID := ""
	if sel, ok := rt.Selected(providerID); ok {
		if selCargo := installationCargoHome(rt, sel); selCargo != "" && core.SamePath(selCargo, runtime.cargoHome) {
			installID = sel.ID
		}
	}
	packages := make([]domain.GlobalPackage, 0, len(crates))
	for _, crate := range crates {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		pkgPath := packagePathFromCrate(runtime.cargoHome, crate)
		packages = append(packages, domain.GlobalPackage{
			ID:             core.PackageID(providerID, managerCargo, crate.Name, crate.Version, pkgPath),
			Provider:       providerID,
			Manager:        managerCargo,
			Name:           crate.Name,
			Version:        crate.Version,
			Path:           pkgPath,
			Runtime:        runtime.cargoHome,
			InstallationID: installID,
		})
	}
	return packages, nil
}

func validatePackageAction(pkg domain.GlobalPackage) error {
	if pkg.Provider != providerID {
		return fmt.Errorf("只能管理 Rust 提供方的全局工具（收到 provider=%q）", pkg.Provider)
	}
	if pkg.Manager != managerCargo {
		return fmt.Errorf("只能管理 Cargo 安装的全局工具（收到 manager=%q）", pkg.Manager)
	}
	if err := validateCrateName(pkg.Name); err != nil {
		return fmt.Errorf("拒绝不安全的 Cargo 工具名称 %q", pkg.Name)
	}
	return nil
}

// PlanUninstallPackage plans "cargo uninstall <name>".
func (p *provider) PlanUninstallPackage(ctx context.Context, rt *core.Runtime, pkg domain.GlobalPackage) (*planner.Plan, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := validatePackageAction(pkg); err != nil {
		return nil, err
	}
	runtime := resolvePackageCargoRuntime(rt, pkg)
	if runtime.cargoBin == "" {
		return nil, fmt.Errorf("未找到 cargo 可执行文件；请确认 Cargo 主目录（%s）或 PATH 中存在 cargo。", runtime.cargoHome)
	}
	env := packageCommandEnv(rt, runtime)
	cratesPath := crates2Path(runtime.cargoHome)

	steps := []domain.PlanStep{
		planner.Step("卸载 Cargo 全局工具", "remove", runtime.cargoBin, "medium", fmt.Sprintf("运行 cargo uninstall %s（CARGO_HOME=%s）。", pkg.Name, runtime.cargoHome)),
		planner.Step("校验卸载结果", "verify", cratesPath, "low", fmt.Sprintf("确认 %s 中不再记录工具 %s。", cratesPath, pkg.Name)),
	}
	warnings := []string{
		fmt.Sprintf("卸载会删除 %s 对应的可执行文件；若正在使用该工具，请先关闭相关进程。", pkg.Name),
	}
	targetDesc := strings.TrimSpace(pkg.Path)
	if targetDesc == "" {
		targetDesc = runtime.cargoHome
	}

	return planner.New(domain.Plan{
		Provider:          providerID,
		Operation:         "package.uninstall",
		Title:             fmt.Sprintf("卸载 Cargo 全局工具（%s）", pkg.Name),
		Summary:           fmt.Sprintf("运行 cargo uninstall %s，从 Cargo 主目录 %s 移除该全局工具。", pkg.Name, runtime.cargoHome),
		Warnings:          warnings,
		Steps:             steps,
		Destructive:       true,
		TargetDescription: targetDesc,
	}, func(ctx context.Context, rep planner.Reporter) (domain.PlanResult, error) {
		if err := ctx.Err(); err != nil {
			return domain.PlanResult{}, err
		}
		rep.Progress(5, fmt.Sprintf("正在卸载 Cargo 全局工具 %s...", pkg.Name))
		res, runErr := rt.Exec.Run(ctx, core.ExecRequest{
			Command: runtime.cargoBin,
			Args:    []string{"uninstall", pkg.Name},
			Env:     env,
			Timeout: packageUninstallTimeout,
		})
		if runErr != nil {
			return domain.PlanResult{}, fmt.Errorf("卸载 Cargo 全局工具 %s 失败: %s", pkg.Name, describeExecError(res, runErr))
		}
		rep.Progress(85, "正在校验卸载结果...")
		crates, err := readCrates2(runtime.cargoHome)
		if err != nil {
			return domain.PlanResult{}, fmt.Errorf("卸载后校验失败: %w", err)
		}
		for _, crate := range crates {
			if crate.Name == pkg.Name {
				return domain.PlanResult{}, fmt.Errorf("卸载命令已执行，但 %s 中仍然记录工具 %s（版本 %s）", cratesPath, pkg.Name, crate.Version)
			}
		}
		rep.Progress(100, fmt.Sprintf("Cargo 全局工具 %s 已卸载", pkg.Name))
		changed := make([]string, 0, 2)
		if strings.TrimSpace(pkg.Path) != "" {
			changed = append(changed, pkg.Path)
		}
		changed = append(changed, cratesPath)
		return domain.PlanResult{
			Message:      fmt.Sprintf("Cargo 全局工具 %s 已卸载", pkg.Name),
			Outputs:      map[string]string{"package": pkg.Name, "cargoHome": runtime.cargoHome},
			ChangedPaths: changed,
		}, nil
	}), nil
}

// PlanUpgradePackage plans "cargo install --force <name>".
func (p *provider) PlanUpgradePackage(ctx context.Context, rt *core.Runtime, pkg domain.GlobalPackage) (*planner.Plan, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := validatePackageAction(pkg); err != nil {
		return nil, err
	}
	runtime := resolvePackageCargoRuntime(rt, pkg)
	if runtime.cargoBin == "" {
		return nil, fmt.Errorf("未找到 cargo 可执行文件；请确认 Cargo 主目录（%s）或 PATH 中存在 cargo。", runtime.cargoHome)
	}
	env := packageCommandEnv(rt, runtime)
	cratesPath := crates2Path(runtime.cargoHome)

	steps := []domain.PlanStep{
		planner.Step("重新编译并安装 Cargo 全局工具", "install", runtime.cargoBin, "medium", fmt.Sprintf("运行 cargo install --force %s（CARGO_HOME=%s），重新下载依赖并本地编译。", pkg.Name, runtime.cargoHome)),
		planner.Step("校验升级结果", "verify", cratesPath, "low", fmt.Sprintf("确认 %s 中仍记录工具 %s。", cratesPath, pkg.Name)),
	}
	warnings := []string{
		"升级需要重新下载依赖并在本机编译，可能耗时数分钟甚至更久，期间 CPU 与磁盘占用较高。",
		fmt.Sprintf("--force 会覆盖 %s 已安装的可执行文件。", pkg.Name),
	}
	targetDesc := strings.TrimSpace(pkg.Path)
	if targetDesc == "" {
		targetDesc = runtime.cargoHome
	}

	return planner.New(domain.Plan{
		Provider:          providerID,
		Operation:         "package.upgrade",
		Title:             fmt.Sprintf("升级 Cargo 全局工具（%s）", pkg.Name),
		Summary:           fmt.Sprintf("运行 cargo install --force %s，重新编译并覆盖安装到 %s。", pkg.Name, runtime.cargoHome),
		Warnings:          warnings,
		Steps:             steps,
		TargetDescription: targetDesc,
	}, func(ctx context.Context, rep planner.Reporter) (domain.PlanResult, error) {
		if err := ctx.Err(); err != nil {
			return domain.PlanResult{}, err
		}
		rep.Progress(5, fmt.Sprintf("正在重新编译并安装 Cargo 全局工具 %s...", pkg.Name))
		res, runErr := rt.Exec.Run(ctx, core.ExecRequest{
			Command: runtime.cargoBin,
			Args:    []string{"install", "--force", pkg.Name},
			Env:     env,
			Timeout: packageInstallTimeout,
		})
		if runErr != nil {
			return domain.PlanResult{}, fmt.Errorf("升级 Cargo 全局工具 %s 失败: %s", pkg.Name, describeExecError(res, runErr))
		}
		rep.Progress(90, "正在校验升级结果...")
		crates, err := readCrates2(runtime.cargoHome)
		if err != nil {
			return domain.PlanResult{}, fmt.Errorf("升级后校验失败: %w", err)
		}
		found := false
		for _, crate := range crates {
			if crate.Name == pkg.Name {
				found = true
				break
			}
		}
		if !found {
			return domain.PlanResult{}, fmt.Errorf("升级命令已执行，但未在 %s 中找到工具 %s 的记录", cratesPath, pkg.Name)
		}
		rep.Progress(100, fmt.Sprintf("Cargo 全局工具 %s 已升级", pkg.Name))
		changed := make([]string, 0, 2)
		if strings.TrimSpace(pkg.Path) != "" {
			changed = append(changed, pkg.Path)
		}
		changed = append(changed, cratesPath)
		return domain.PlanResult{
			Message:      fmt.Sprintf("Cargo 全局工具 %s 已升级", pkg.Name),
			Outputs:      map[string]string{"package": pkg.Name, "cargoHome": runtime.cargoHome},
			ChangedPaths: changed,
		}, nil
	}), nil
}
