// Package rust implements the Rust toolchain provider backed by rustup and Cargo.
package rust

import (
	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
)

const (
	providerID   = domain.ProviderRust
	providerName = "Rust"

	sourceManaged = "managed"
	sourceRustup  = "rustup"
	sourcePath    = "path"
	sourceCustom  = "custom"

	managerCargo = "cargo"
)

type provider struct{}

// New creates the Rust provider.
func New() core.Provider { return &provider{} }

var (
	_ core.Provider       = (*provider)(nil)
	_ core.VersionLister  = (*provider)(nil)
	_ core.Installer      = (*provider)(nil)
	_ core.ConfigSource   = (*provider)(nil)
	_ core.StorageSource  = (*provider)(nil)
	_ core.PackageManager = (*provider)(nil)
	_ core.Diagnoser      = (*provider)(nil)
)

// Info implements core.Provider.
func (p *provider) Info() domain.ProviderInfo {
	return domain.ProviderInfo{
		ID:          providerID,
		Name:        providerName,
		Description: "管理 Rust 工具链（rustup）、Cargo 镜像配置、全局工具与缓存。",
		Homepage:    "https://www.rust-lang.org/",
		Capabilities: []string{
			domain.CapDetect,
			domain.CapVersions,
			domain.CapInstall,
			domain.CapUpgrade,
			domain.CapUninstall,
			domain.CapActivate,
			domain.CapAdopt,
			domain.CapConfig,
			domain.CapStorage,
			domain.CapGlobalPackages,
			domain.CapDoctor,
		},
	}
}
