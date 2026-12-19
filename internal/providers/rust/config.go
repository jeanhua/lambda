package rust

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/jeanhua/lambda/internal/config"
	"github.com/jeanhua/lambda/internal/core"
)

// ConfigTargets implements core.ConfigSource. It exposes Rustup default
// toolchain settings and Cargo mirror config for the default user homes and
// for Lambda's managed homes.
func (p *provider) ConfigTargets(ctx context.Context, rt *core.Runtime) ([]*config.Target, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	managedCargo := managedCargoHome(rt)
	systemCargo := targetCargoHome(rt)
	managedRustup := managedRustupHome(rt)
	systemRustup := targetRustupHome(rt)

	selectedManaged := false
	if sel, ok := rt.Selected(providerID); ok {
		selectedCargo := installationCargoHome(rt, sel)
		if selectedCargo != "" && core.SamePath(selectedCargo, managedCargo) {
			selectedManaged = true
		}
		if rh := installationDetail(&sel, "rustupHome"); rh != "" && core.SamePath(rh, managedRustup) {
			selectedManaged = true
		}
		if sel.Activation != nil {
			if rh := strings.TrimSpace(sel.Activation.Env["RUSTUP_HOME"]); rh != "" && core.SamePath(rh, managedRustup) {
				selectedManaged = true
			}
		}
	}

	includeManaged := selectedManaged || dirExists(managedCargo) || dirExists(managedRustup) || hasManagedToolchains(rt)

	var userTargets []*config.Target
	if !core.SamePath(systemRustup, managedRustup) {
		userTargets = append(userTargets, config.NewRustupTarget(
			config.TargetRustupUser,
			"Rustup 配置（默认）",
			fmt.Sprintf("管理默认 Rustup 主目录（%s）的 settings.toml 默认工具链，影响系统 rustup 与直接使用 Rust/Cargo 的终端。", systemRustup),
			systemRustup,
		))
	}
	if !core.SamePath(systemCargo, managedCargo) {
		userTargets = append(userTargets, config.NewCargoTarget(
			config.TargetCargoUser,
			"Cargo 配置（默认）",
			fmt.Sprintf("管理默认 Cargo 主目录（%s）的 crates.io 镜像配置，影响系统 rustup 与直接使用 Cargo 的项目。", systemCargo),
			systemCargo,
			rt.HTTP,
		))
	}

	var managedTargets []*config.Target
	if includeManaged {
		managedTargets = append(managedTargets, config.NewRustupTarget(
			config.TargetRustupManaged,
			"Rustup 配置（Lambda 托管）",
			fmt.Sprintf("管理 Lambda 托管 Rustup 主目录（%s）的 settings.toml 默认工具链，仅影响 Lambda 激活的托管工具链。", managedRustup),
			managedRustup,
		))
		managedTargets = append(managedTargets, config.NewCargoTarget(
			config.TargetCargoManaged,
			"Cargo 配置（Lambda 托管）",
			fmt.Sprintf("管理 Lambda 托管 Cargo 主目录（%s）的 crates.io 镜像配置，仅影响 Lambda 激活的托管工具链。", managedCargo),
			managedCargo,
			rt.HTTP,
		))
	}

	targets := make([]*config.Target, 0, len(userTargets)+len(managedTargets))
	if selectedManaged {
		targets = append(targets, managedTargets...)
		targets = append(targets, userTargets...)
	} else {
		targets = append(targets, userTargets...)
		targets = append(targets, managedTargets...)
	}
	return targets, nil
}

func hasManagedToolchains(rt *core.Runtime) bool {
	toolchainsRoot := filepath.Join(managedRustupHome(rt), "toolchains")
	entries, err := os.ReadDir(toolchainsRoot)
	if err != nil {
		return false
	}
	for _, entry := range entries {
		info, statErr := os.Stat(filepath.Join(toolchainsRoot, entry.Name()))
		if statErr == nil && info.IsDir() {
			return true
		}
	}
	return false
}
