// Package golang implements the Go toolchain provider for Lambda.
//
// It discovers managed and system Go installations, lists official releases
// from go.dev, installs and upgrades toolchains into Lambda's managed
// directory, exposes `go env` configuration and cache locations, and reports
// common environment problems to the doctor.
package golang

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
)

const (
	providerID   = domain.ProviderGo
	providerName = "Go"

	managedSubdir   = "go"
	downloadsSubdir = "go"
	binDirName      = "bin"
	versionFileName = "VERSION"

	sourceManaged = "managed"
	sourcePath    = "path"
	sourceSystem  = "system"

	versionProbeTimeout = 5 * time.Second
	envProbeTimeout     = 8 * time.Second
)

// Provider implements the Go toolchain provider. The URL fields may be
// overridden for tests or mirrors; zero values fall back to the official
// go.dev endpoints.
type Provider struct {
	ReleasesURL     string
	DownloadBaseURL string
}

// New creates the Go provider.
func New() core.Provider {
	return &Provider{
		ReleasesURL:     ReleasesURL,
		DownloadBaseURL: DownloadBaseURL,
	}
}

var (
	_ core.Provider      = (*Provider)(nil)
	_ core.VersionLister = (*Provider)(nil)
	_ core.Installer     = (*Provider)(nil)
	_ core.ConfigSource  = (*Provider)(nil)
	_ core.StorageSource = (*Provider)(nil)
	_ core.Diagnoser     = (*Provider)(nil)
)

// Info returns provider metadata.
func (p *Provider) Info() domain.ProviderInfo {
	return domain.ProviderInfo{
		ID:          providerID,
		Name:        providerName,
		Description: "管理 Go 工具链的安装、升级、卸载、环境检测、模块代理配置与缓存清理。",
		Homepage:    "https://go.dev/",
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
			domain.CapDoctor,
		},
	}
}

func managedRoot(rt *core.Runtime) string {
	return filepath.Join(rt.Paths.ManagedDir, managedSubdir)
}

func managedInstallPath(rt *core.Runtime, version string) string {
	return filepath.Join(managedRoot(rt), version)
}

func downloadDir(rt *core.Runtime) string {
	return filepath.Join(rt.Paths.DownloadsDir, downloadsSubdir)
}

func executableName(base, goos string) string {
	if goos == "windows" {
		return base + ".exe"
	}
	return base
}

func goExeName(goos string) string {
	return executableName("go", goos)
}

func goExePath(root, goos string) string {
	return filepath.Join(root, binDirName, goExeName(goos))
}

func effectiveGOOS(rt *core.Runtime) string {
	if rt != nil && strings.TrimSpace(rt.GOOS) != "" {
		return strings.TrimSpace(rt.GOOS)
	}
	return runtime.GOOS
}

func effectiveGOARCH(rt *core.Runtime) string {
	if rt != nil && strings.TrimSpace(rt.GOARCH) != "" {
		return strings.TrimSpace(rt.GOARCH)
	}
	return runtime.GOARCH
}

func installName(version string) string {
	if version == "" {
		return providerName
	}
	return providerName + " " + version
}

// managedActivation returns the activation spec for a managed Go root.
func managedActivation(home string) *domain.Activation {
	return &domain.Activation{
		PathDirs: []string{filepath.Join(home, binDirName)},
		Env:      map[string]string{"GOROOT": home},
	}
}

// buildActivation returns an activation spec for a discovered installation.
// GOROOT is only exported when the executable lives in <home>/bin, so that
// shims and odd layouts are not given a misleading GOROOT.
func buildActivation(home, exe string) *domain.Activation {
	home = strings.TrimSpace(home)
	exe = strings.TrimSpace(exe)
	dir := ""
	if exe != "" {
		dir = filepath.Dir(exe)
	}
	if dir == "" && home != "" {
		dir = filepath.Join(home, binDirName)
	}
	if dir == "" {
		return nil
	}
	act := &domain.Activation{PathDirs: []string{dir}}
	if home != "" && core.SamePath(dir, filepath.Join(home, binDirName)) {
		act.Env = map[string]string{"GOROOT": home}
	}
	return act
}

func pathExists(path string) bool {
	if strings.TrimSpace(path) == "" {
		return false
	}
	_, err := os.Stat(path)
	return err == nil
}

func isRegularFile(path string) bool {
	if strings.TrimSpace(path) == "" {
		return false
	}
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

func isDirectChild(parent, child string) bool {
	parent = strings.TrimSpace(parent)
	child = strings.TrimSpace(child)
	if parent == "" || child == "" {
		return false
	}
	return core.SamePath(filepath.Dir(filepath.Clean(child)), filepath.Clean(parent))
}

// resolveHomeKey resolves symlinks and canonicalizes a Go root for dedupe.
func resolveHomeKey(home string) string {
	home = strings.TrimSpace(home)
	if home == "" {
		return ""
	}
	if abs, err := filepath.Abs(home); err == nil {
		home = abs
	}
	if resolved, err := filepath.EvalSymlinks(home); err == nil {
		home = resolved
	}
	return core.CanonicalPath(home)
}

func absPath(path string) string {
	if abs, err := filepath.Abs(path); err == nil {
		return abs
	}
	return filepath.Clean(path)
}

func homeFromExecutable(exe string) string {
	exe = strings.TrimSpace(exe)
	if exe == "" {
		return ""
	}
	return filepath.Dir(filepath.Dir(filepath.Clean(exe)))
}

func selectedExecutable(inst domain.Installation, goos string) string {
	if exe := strings.TrimSpace(inst.Executable); exe != "" {
		return exe
	}
	if root := strings.TrimSpace(inst.Path); root != "" {
		return goExePath(root, goos)
	}
	return ""
}

func copyStringMap(in map[string]string) map[string]string {
	if in == nil {
		return nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func firstPathEntry(list string) string {
	for _, entry := range filepath.SplitList(strings.TrimSpace(list)) {
		entry = strings.Trim(strings.TrimSpace(entry), `"`)
		if entry != "" {
			return entry
		}
	}
	return ""
}
