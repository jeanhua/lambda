// Package domain contains plain data models shared by the core engine,
// CLI, desktop services and generated frontend bindings.
package domain

import "time"

const (
	ProviderGo        = "go"
	ProviderRust      = "rust"
	ProviderNode      = "node"
	ProviderJava      = "java"
	ProviderPython    = "python"
	ProviderUV        = "uv"
	ProviderFlutter   = "flutter"
	ProviderDotnet    = "dotnet"
	ProviderCPP       = "cpp"
	ProviderMaven     = "maven"
	ProviderGradle    = "gradle"
	ProviderCMake     = "cmake"
	ProviderVcpkg     = "vcpkg"
	ProviderGit       = "git"
	ProviderGitHubCLI = "gh"
	ProviderGitLFS    = "git-lfs"
)

// Provider categories distinguish language toolchains from ecosystem tools
// such as build systems and package managers, and from version control and
// developer tools.
const (
	CategoryToolchain = "toolchain"
	CategoryTool      = "tool"
	CategoryVCS       = "vcs"
)

const (
	CapDetect         = "detect"
	CapVersions       = "versions"
	CapInstall        = "install"
	CapUpgrade        = "upgrade"
	CapUninstall      = "uninstall"
	CapActivate       = "activate"
	CapAdopt          = "adopt"
	CapConfig         = "config"
	CapStorage        = "storage"
	CapGlobalPackages = "packages"
	CapDoctor         = "doctor"
)

// ProviderInfo describes a toolchain provider to both the CLI and the GUI.
type ProviderInfo struct {
	ID           string   `json:"id"`
	Name         string   `json:"name"`
	Description  string   `json:"description,omitempty"`
	Homepage     string   `json:"homepage,omitempty"`
	Category     string   `json:"category,omitempty"`
	Ecosystem    string   `json:"ecosystem,omitempty"`
	Capabilities []string `json:"capabilities"`
}

// Activation describes how an installation becomes effective in the user's
// environment. PathDirs are prepended to PATH; Env entries are exported.
type Activation struct {
	PathDirs []string          `json:"pathDirs,omitempty"`
	Env      map[string]string `json:"env,omitempty"`
	Notes    []string          `json:"notes,omitempty"`
}

// Installation is one concrete installation discovered on the machine.
type Installation struct {
	ID         string            `json:"id"`
	Provider   string            `json:"provider"`
	Name       string            `json:"name,omitempty"`
	Version    string            `json:"version"`
	RawVersion string            `json:"rawVersion,omitempty"`
	Path       string            `json:"path"`
	Executable string            `json:"executable,omitempty"`
	Source     string            `json:"source"`
	Managed    bool              `json:"managed"`
	Active     bool              `json:"active"`
	Selected   bool              `json:"selected,omitempty"`
	Activation *Activation       `json:"activation,omitempty"`
	Details    map[string]string `json:"details,omitempty"`
	Notes      []string          `json:"notes,omitempty"`
}

// Tool is a related executable belonging to an ecosystem (package manager,
// compiler, build tool, ...).
type Tool struct {
	ID              string `json:"id"`
	Name            string `json:"name"`
	Kind            string `json:"kind"`
	Version         string `json:"version,omitempty"`
	Path            string `json:"path,omitempty"`
	Provider        string `json:"provider,omitempty"`
	InstallProvider string `json:"installProvider,omitempty"`
	Managed         bool   `json:"managed,omitempty"`
}

// Detection is the read-only result of probing one provider.
type Detection struct {
	Provider      string            `json:"provider"`
	Found         bool              `json:"found"`
	ActiveID      string            `json:"activeId,omitempty"`
	Installations []Installation    `json:"installations"`
	Tools         []Tool            `json:"tools,omitempty"`
	Details       map[string]string `json:"details,omitempty"`
	Issues        []string          `json:"issues,omitempty"`
	Error         string            `json:"error,omitempty"`
	ScannedAt     time.Time         `json:"scannedAt"`
}

// SystemInfo is a summary of the host environment.
type SystemInfo struct {
	OS            string `json:"os"`
	Arch          string `json:"arch"`
	Hostname      string `json:"hostname,omitempty"`
	GoVersion     string `json:"goVersion,omitempty"`
	LambdaVersion string `json:"lambdaVersion,omitempty"`
}

// ScanResult aggregates detections from all registered providers.
type ScanResult struct {
	GeneratedAt time.Time   `json:"generatedAt"`
	System      SystemInfo  `json:"system"`
	Providers   []Detection `json:"providers"`
	Warnings    []string    `json:"warnings,omitempty"`
}

// VersionOption is an installable version advertised by a provider.
type VersionOption struct {
	Version     string `json:"version"`
	Label       string `json:"label,omitempty"`
	Latest      bool   `json:"latest,omitempty"`
	LTS         bool   `json:"lts,omitempty"`
	Prerelease  bool   `json:"prerelease,omitempty"`
	ReleaseDate string `json:"releaseDate,omitempty"`
}

// InstallRequest asks a provider to plan an installation.
type InstallRequest struct {
	Provider string `json:"provider"`
	Version  string `json:"version,omitempty"`
	Activate bool   `json:"activate,omitempty"`
	// InstallRoot optionally overrides the provider installation root
	// directory. Empty uses the default directory under Lambda's managed tree.
	InstallRoot string `json:"installRoot,omitempty"`
}

// AdoptRequest asks a provider to import an existing non-managed installation
// into Lambda's managed directory.
type AdoptRequest struct {
	Provider       string `json:"provider"`
	InstallationID string `json:"installationId"`
	// RemoveSource deletes the original installation directory after the
	// managed copy has been created and verified.
	RemoveSource bool `json:"removeSource,omitempty"`
	// Activate selects the new managed installation after adoption.
	Activate bool `json:"activate,omitempty"`
}

// UpdateInfo is the result of an update check for one provider.
type UpdateInfo struct {
	Provider        string `json:"provider"`
	InstallationID  string `json:"installationId,omitempty"`
	Current         string `json:"current,omitempty"`
	Latest          string `json:"latest,omitempty"`
	LatestLTS       string `json:"latestLts,omitempty"`
	UpdateAvailable bool   `json:"updateAvailable"`
	Error           string `json:"error,omitempty"`
}

// UpdateReport aggregates update checks.
type UpdateReport struct {
	CheckedAt time.Time    `json:"checkedAt"`
	Items     []UpdateInfo `json:"items"`
}

// AppUpdateInfo describes the latest available release of the desktop app
// compared with the running version.
type AppUpdateInfo struct {
	CurrentVersion  string     `json:"currentVersion"`
	LatestVersion   string     `json:"latestVersion,omitempty"`
	UpdateAvailable bool       `json:"updateAvailable"`
	DevBuild        bool       `json:"devBuild,omitempty"`
	ReleaseNotes    string     `json:"releaseNotes,omitempty"`
	ReleaseURL      string     `json:"releaseUrl,omitempty"`
	PublishedAt     *time.Time `json:"publishedAt,omitempty"`
	CheckedAt       *time.Time `json:"checkedAt,omitempty"`
	AssetName       string     `json:"assetName,omitempty"`
	AssetSize       int64      `json:"assetSize,omitempty"`
}

// AppPaths lists the directories Lambda uses.
type AppPaths struct {
	ConfigDir     string `json:"configDir"`
	DataDir       string `json:"dataDir"`
	CacheDir      string `json:"cacheDir"`
	ManagedDir    string `json:"managedDir"`
	DownloadsDir  string `json:"downloadsDir"`
	SnapshotsDir  string `json:"snapshotsDir"`
	QuarantineDir string `json:"quarantineDir"`
	TasksDir      string `json:"tasksDir"`
	StateFile     string `json:"stateFile"`
}

// AppInfo identifies the running application.
type AppInfo struct {
	Name       string   `json:"name"`
	Version    string   `json:"version"`
	Commit     string   `json:"commit,omitempty"`
	BuildDate  string   `json:"buildDate,omitempty"`
	Identifier string   `json:"identifier"`
	GoVersion  string   `json:"goVersion,omitempty"`
	OS         string   `json:"os"`
	Arch       string   `json:"arch"`
	Paths      AppPaths `json:"paths"`
}
