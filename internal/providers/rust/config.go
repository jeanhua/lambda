package rust

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"github.com/jeanhua/lambda/internal/config"
	"github.com/jeanhua/lambda/internal/core"
)

// ConfigTargets implements core.ConfigSource. It exposes Cargo mirror config
// for the default cargo home and for Lambda's managed cargo home.
func (p *provider) ConfigTargets(ctx context.Context, rt *core.Runtime) ([]*config.Target, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	managedCargo := managedCargoHome(rt)
	systemCargo := targetCargoHome(rt)

	selectedManaged := false
	if sel, ok := rt.Selected(providerID); ok {
		selectedCargo := installationCargoHome(rt, sel)
		if selectedCargo != "" && core.SamePath(selectedCargo, managedCargo) {
			selectedManaged = true
		}
	}

	includeManaged := selectedManaged || dirExists(managedCargo) || hasManagedToolchains(rt)

	var userTarget, managedTarget *config.Target
	if !core.SamePath(systemCargo, managedCargo) {
		userTarget = config.NewCargoTarget(
			config.TargetCargoUser,
			"Cargo 配置（默认）",
			fmt.Sprintf("管理默认 Cargo 主目录（%s）的 crates.io 镜像配置，影响系统 rustup 与直接使用 Cargo 的项目。", systemCargo),
			systemCargo,
			rt.HTTP,
		)
	}
	if includeManaged {
		managedTarget = config.NewCargoTarget(
			config.TargetCargoManaged,
			"Cargo 配置（Lambda 托管）",
			fmt.Sprintf("管理 Lambda 托管 Cargo 主目录（%s）的 crates.io 镜像配置，仅影响 Lambda 激活的托管工具链。", managedCargo),
			managedCargo,
			rt.HTTP,
		)
	}

	targets := make([]*config.Target, 0, 2)
	if selectedManaged {
		if managedTarget != nil {
			targets = append(targets, managedTarget)
		}
		if userTarget != nil {
			targets = append(targets, userTarget)
		}
	} else {
		if userTarget != nil {
			targets = append(targets, userTarget)
		}
		if managedTarget != nil {
			targets = append(targets, managedTarget)
		}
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
