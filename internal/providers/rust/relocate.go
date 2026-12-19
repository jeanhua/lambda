package rust

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
)

var _ core.RelocationResolver = (*provider)(nil)

func rustHomeLocation(kind, name, desc, path, envKey string) domain.StorageLocation {
	path = filepath.Clean(path)
	return domain.StorageLocation{
		ID:           core.LocationID(providerID, kind, core.CanonicalPath(path)),
		Provider:     providerID,
		Kind:         kind,
		Name:         name,
		Description:  desc,
		Path:         path,
		Cleanable:    false,
		Relocatable:  true,
		RelocateKind: "env:" + envKey,
		Risk:         "medium",
		Exists:       dirExists(path),
	}
}

// ResolveRelocation resolves the user Cargo/Rustup home for relocation from a
// toolchain detail card key or an environment variable name. Lambda-managed
// homes live under the managed directory and are rejected.
func (p *provider) ResolveRelocation(ctx context.Context, rt *core.Runtime, key string) (domain.StorageLocation, bool, error) {
	if err := ctx.Err(); err != nil {
		return domain.StorageLocation{}, false, err
	}
	if rt == nil {
		return domain.StorageLocation{}, false, fmt.Errorf("缺少运行时")
	}
	norm := strings.ToLower(strings.TrimSpace(key))
	switch norm {
	case "managedcargohome", "cargo.managed":
		return domain.StorageLocation{}, false, fmt.Errorf("Lambda 托管的 Cargo 主目录由 Lambda 管理，不支持迁移")
	case "managedrustuphome", "rustup.managed":
		return domain.StorageLocation{}, false, fmt.Errorf("Lambda 托管的 Rustup 主目录由 Lambda 管理，不支持迁移")
	case "cargohome", "cargo_home", "systemcargohome", "system_cargo_home":
		path := targetCargoHome(rt)
		if core.IsWithin(rt.Paths.ManagedDir, path) {
			return domain.StorageLocation{}, false, fmt.Errorf("Cargo 主目录位于 Lambda 托管目录内，不支持迁移: %s", path)
		}
		loc := rustHomeLocation("home", "Cargo 主目录（CARGO_HOME）",
			"Cargo 工具链、registry 缓存和全局工具所在的主目录；迁移后会自动写入当前用户环境变量 CARGO_HOME，并同步已激活的 Rust 工具链路径。",
			path, "CARGO_HOME")
		return loc, true, nil
	case "rustuphome", "rustup_home", "systemrustuphome", "system_rustup_home":
		path := targetRustupHome(rt)
		if core.IsWithin(rt.Paths.ManagedDir, path) {
			return domain.StorageLocation{}, false, fmt.Errorf("Rustup 主目录位于 Lambda 托管目录内，不支持迁移: %s", path)
		}
		loc := rustHomeLocation("home", "Rustup 主目录（RUSTUP_HOME）",
			"rustup 工具链、代理与 settings.toml 所在的主目录；迁移后会自动写入当前用户环境变量 RUSTUP_HOME，并同步已激活的 Rust 工具链路径。",
			path, "RUSTUP_HOME")
		return loc, true, nil
	default:
		return domain.StorageLocation{}, false, nil
	}
}
