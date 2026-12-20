package core

import (
	"context"

	"github.com/jeanhua/lambda/internal/config"
	"github.com/jeanhua/lambda/internal/domain"
	"github.com/jeanhua/lambda/internal/planner"
)

// Provider is the minimal contract every toolchain adapter implements.
type Provider interface {
	Info() domain.ProviderInfo
	Detect(ctx context.Context, rt *Runtime) (domain.Detection, error)
}

// VersionLister lists installable versions.
type VersionLister interface {
	ListVersions(ctx context.Context, rt *Runtime) ([]domain.VersionOption, error)
}

// Installer plans install, upgrade and uninstall operations.
type Installer interface {
	PlanInstall(ctx context.Context, rt *Runtime, req domain.InstallRequest) (*planner.Plan, error)
	PlanUpgrade(ctx context.Context, rt *Runtime, inst domain.Installation) (*planner.Plan, error)
	PlanUninstall(ctx context.Context, rt *Runtime, inst domain.Installation) (*planner.Plan, error)
}

// Adopter plans importing an existing non-managed installation into Lambda's
// managed directory. Implementations must be read-only while planning; the
// returned plan copies and verifies the installation when applied.
type Adopter interface {
	PlanAdopt(ctx context.Context, rt *Runtime, inst domain.Installation, req domain.AdoptRequest) (*planner.Plan, error)
}

// ConfigSource exposes editable configuration targets.
type ConfigSource interface {
	ConfigTargets(ctx context.Context, rt *Runtime) ([]*config.Target, error)
}

// StorageSource exposes scan-able directories.
type StorageSource interface {
	StorageLocations(ctx context.Context, rt *Runtime) ([]domain.StorageLocation, error)
}

// RelocationResolver resolves a relocatable storage location from a
// provider-specific key (for example a Go environment variable) without
// requiring the location to be enumerated in storage reports.
type RelocationResolver interface {
	ResolveRelocation(ctx context.Context, rt *Runtime, key string) (domain.StorageLocation, bool, error)
}

// PackageManager manages globally installed tools/packages.
type PackageManager interface {
	GlobalPackages(ctx context.Context, rt *Runtime) ([]domain.GlobalPackage, error)
	PlanUninstallPackage(ctx context.Context, rt *Runtime, pkg domain.GlobalPackage) (*planner.Plan, error)
	PlanUpgradePackage(ctx context.Context, rt *Runtime, pkg domain.GlobalPackage) (*planner.Plan, error)
}

// Diagnoser contributes provider-specific findings to the doctor.
type Diagnoser interface {
	Diagnose(ctx context.Context, rt *Runtime, detection domain.Detection) ([]domain.Finding, error)
}
