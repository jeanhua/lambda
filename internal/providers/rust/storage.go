package rust

import (
	"context"
	"fmt"
	"path/filepath"

	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
)

// StorageLocations implements core.StorageSource for the default and managed
// Cargo homes. Sizes are measured by the engine; only descriptors are returned.
func (p *provider) StorageLocations(ctx context.Context, rt *core.Runtime) ([]domain.StorageLocation, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	defaultCargo := targetCargoHome(rt)
	managedCargo := managedCargoHome(rt)

	type cargoHomeSpec struct {
		home  string
		label string
		tag   string
	}
	homes := []cargoHomeSpec{
		{home: defaultCargo, label: "默认 Cargo 主目录"},
	}
	if !core.SamePath(managedCargo, defaultCargo) {
		homes = append(homes, cargoHomeSpec{
			home:  managedCargo,
			label: "Lambda 托管 Cargo 主目录",
			tag:   "（Lambda 托管）",
		})
	}

	locations := make([]domain.StorageLocation, 0, len(homes)*3)
	for _, h := range homes {
		binName := "Cargo 全局工具（bin）"
		if h.tag != "" {
			binName = "Cargo 全局工具（bin，Lambda 托管）"
		}
		specs := []struct {
			subdir    string
			kind      string
			name      string
			desc      string
			cleanable bool
			risk      string
		}{
			{
				subdir:    "registry",
				kind:      "cache",
				name:      "Cargo registry 缓存" + h.tag,
				desc:      fmt.Sprintf("Cargo registry 索引与 crate 下载缓存（位于%s）；清理后下次构建会重新下载依赖。", h.label),
				cleanable: true,
				risk:      "medium",
			},
			{
				subdir:    "git",
				kind:      "cache",
				name:      "Cargo git 缓存" + h.tag,
				desc:      fmt.Sprintf("Cargo Git 依赖缓存（位于%s）；可安全清理，仅会增加后续构建的下载时间。", h.label),
				cleanable: true,
				risk:      "low",
			},
			{
				subdir:    "bin",
				kind:      "tools",
				name:      binName,
				desc:      fmt.Sprintf("通过 cargo install 安装的全局可执行工具（位于%s）；不可由存储清理自动删除，请使用 cargo uninstall 管理。", h.label),
				cleanable: false,
				risk:      "low",
			},
		}
		for _, spec := range specs {
			dir := filepath.Join(h.home, spec.subdir)
			locations = append(locations, domain.StorageLocation{
				ID:          core.LocationID(providerID, spec.kind, core.CanonicalPath(dir)),
				Provider:    providerID,
				Kind:        spec.kind,
				Name:        spec.name,
				Description: spec.desc,
				Path:        dir,
				Cleanable:   spec.cleanable,
				Risk:        spec.risk,
				Exists:      dirExists(dir),
			})
		}
	}
	return locations, nil
}
