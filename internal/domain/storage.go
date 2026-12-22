package domain

import "time"

// StorageLocation describes a directory whose size can be inspected and,
// when Cleanable is true, whose contents can be cleaned.
type StorageLocation struct {
	ID           string    `json:"id"`
	Provider     string    `json:"provider"`
	Kind         string    `json:"kind"` // cache, tools, artifact
	Name         string    `json:"name"`
	Description  string    `json:"description,omitempty"`
	Path         string    `json:"path"`
	Cleanable    bool      `json:"cleanable"`
	Relocatable  bool      `json:"relocatable,omitempty"`
	RelocateKind string    `json:"relocateKind,omitempty"` // go.modcache, go.cache, go.gobin, go.gopath, npm.cache, npm.prefix, cargo.home, maven.repository, or env:<ENV_KEY>
	Risk         string    `json:"risk,omitempty"`         // low, medium, high
	Exists       bool      `json:"exists"`
	SizeBytes    int64     `json:"sizeBytes,omitempty"`
	FileCount    int64     `json:"fileCount,omitempty"`
	LastModified time.Time `json:"lastModified,omitempty"`
	ScanError    string    `json:"scanError,omitempty"`
}

// GlobalPackage is a globally installed tool package.
type GlobalPackage struct {
	ID             string `json:"id"`
	Provider       string `json:"provider"`
	Manager        string `json:"manager"` // npm, cargo, go, pub
	Name           string `json:"name"`
	Version        string `json:"version"`
	Path           string `json:"path,omitempty"`
	Runtime        string `json:"runtime,omitempty"`
	InstallationID string `json:"installationId,omitempty"`
	SizeBytes      int64  `json:"sizeBytes,omitempty"`
	// LatestVersion is the newest version reported by the package registry
	// when Lambda could determine it (currently npm global packages). It is
	// empty when update status is unknown.
	LatestVersion string `json:"latestVersion,omitempty"`
	// Outdated reports whether LatestVersion is known to be newer than
	// Version. It is only meaningful when LatestVersion is non-empty.
	Outdated bool `json:"outdated,omitempty"`
}

// StorageReport is the result of a storage scan.
type StorageReport struct {
	ScannedAt     time.Time         `json:"scannedAt"`
	Locations     []StorageLocation `json:"locations"`
	Packages      []GlobalPackage   `json:"packages"`
	TotalBytes    int64             `json:"totalBytes"`
	CacheBytes    int64             `json:"cacheBytes"`
	ToolsBytes    int64             `json:"toolsBytes"`
	ArtifactBytes int64             `json:"artifactBytes"`
	PackageBytes  int64             `json:"packageBytes"`
	DurationMS    int64             `json:"durationMs"`
	Warnings      []string          `json:"warnings,omitempty"`
}

// CleanupRequest asks to remove selected storage locations.
type CleanupRequest struct {
	IDs  []string `json:"ids"`
	Mode string   `json:"mode"` // quarantine, permanent
}

// QuarantineRecord describes an item moved into Lambda's quarantine area.
type QuarantineRecord struct {
	ID             string    `json:"id"`
	Provider       string    `json:"provider,omitempty"`
	Name           string    `json:"name,omitempty"`
	OriginalPath   string    `json:"originalPath"`
	QuarantinePath string    `json:"quarantinePath"`
	SizeBytes      int64     `json:"sizeBytes,omitempty"`
	CreatedAt      time.Time `json:"createdAt"`
}

// RestoreRequest restores a quarantined directory to its original path.
type RestoreRequest struct {
	ID string `json:"id"`
}

// RelocateRequest copies a relocatable cache to a new directory and updates
// the related tool configuration after verification. LocationID selects a
// storage location from a scan; alternatively Provider and EnvKey resolve a
// location directly through a provider (for example Go's GOPATH).
type RelocateRequest struct {
	LocationID  string `json:"locationId"`
	Provider    string `json:"provider,omitempty"`
	EnvKey      string `json:"envKey,omitempty"`
	Destination string `json:"destination"`
	RemoveOld   bool   `json:"removeOld,omitempty"`
}

// UserEnvSetRequest asks Lambda to set or clear one user-level environment
// variable (never a system-level variable). An empty Value removes the key.
type UserEnvSetRequest struct {
	Key    string `json:"key"`
	Value  string `json:"value"`
	Reason string `json:"reason,omitempty"`
}

// PackageActionRequest identifies one or more global packages for removal or
// upgrade. PackageID addresses a single package; PackageIDs selects multiple
// packages for a batch action.
type PackageActionRequest struct {
	PackageID  string   `json:"packageId"`
	PackageIDs []string `json:"packageIds,omitempty"`
}

// Settings holds user-editable application settings persisted in state.
type Settings struct {
	WorkspaceRoots []string            `json:"workspaceRoots"`
	ScanDirs       map[string][]string `json:"scanDirs,omitempty"`
}

// SettingsView combines settings with read-only environment information.
type SettingsView struct {
	WorkspaceRoots []string            `json:"workspaceRoots"`
	ScanDirs       map[string][]string `json:"scanDirs,omitempty"`
	Paths          AppPaths            `json:"paths"`
	Platform       string              `json:"platform"`
	Portable       bool                `json:"portable,omitempty"`
	DataDirCustom  bool                `json:"dataDirCustom,omitempty"`
	DefaultDataDir string              `json:"defaultDataDir,omitempty"`
}

// DataDirChangeRequest asks Lambda to switch its data directory and
// optionally migrate existing data to the new location.
type DataDirChangeRequest struct {
	Destination string `json:"destination"`
	Migrate     bool   `json:"migrate,omitempty"`
	RemoveOld   bool   `json:"removeOld,omitempty"`
}

// Local data categories that can be wiped through PlanClearData. Each
// category maps to a dedicated subdirectory of Lambda's data directory or to
// persisted preference fields; managed toolchains, active selections and user
// environment modifications are never cleared.
const (
	ClearDataTasks      = "tasks"
	ClearDataSnapshots  = "snapshots"
	ClearDataQuarantine = "quarantine"
	ClearDataDownloads  = "downloads"
	ClearDataSettings   = "settings"
)

// ClearDataRequest selects the local data categories to permanently clear.
type ClearDataRequest struct {
	Categories []string `json:"categories"`
}

// Finding fix kinds shared by providers and the doctor optimizer.
const (
	FixKindEnv             = "env"
	FixKindActivate        = "activate"
	FixKindDeactivate      = "deactivate"
	FixKindMsvcEnv         = "msvc-env"
	FixKindWorkspaceRemove = "workspace.remove"
	FixKindManual          = "manual"
)

// FindingFix describes the remediation offered for a diagnostic finding. The
// engine turns fixes into an executable plan (or a manual command plan) that
// is previewed and applied like every other mutation in Lambda.
type FindingFix struct {
	Label          string            `json:"label"`
	Summary        string            `json:"summary,omitempty"`
	Automatic      bool              `json:"automatic"`
	Kind           string            `json:"kind"`
	Risk           string            `json:"risk,omitempty"`
	PathAdd        []string          `json:"pathAdd,omitempty"`
	EnvSet         map[string]string `json:"envSet,omitempty"`
	EnvUnset       []string          `json:"envUnset,omitempty"`
	Provider       string            `json:"provider,omitempty"`
	InstallationID string            `json:"installationId,omitempty"`
	WorkspaceRoot  string            `json:"workspaceRoot,omitempty"`
	Vcvars         string            `json:"vcvars,omitempty"`
	Commands       []string          `json:"commands,omitempty"`
}

// Finding is one diagnostic result produced by the doctor.
type Finding struct {
	ID         string      `json:"id"`
	Severity   string      `json:"severity"` // error, warning, info
	Provider   string      `json:"provider,omitempty"`
	Title      string      `json:"title"`
	Detail     string      `json:"detail,omitempty"`
	Suggestion string      `json:"suggestion,omitempty"`
	Commands   []string    `json:"commands,omitempty"`
	Fix        *FindingFix `json:"fix,omitempty"`
}

// DoctorSummary counts findings by severity.
type DoctorSummary struct {
	Errors   int `json:"errors"`
	Warnings int `json:"warnings"`
	Infos    int `json:"infos"`
}

// DoctorReport is the output of a health check.
type DoctorReport struct {
	GeneratedAt time.Time     `json:"generatedAt"`
	Findings    []Finding     `json:"findings"`
	Summary     DoctorSummary `json:"summary"`
}
