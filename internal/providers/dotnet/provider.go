// Package dotnet implements the .NET / .NET SDK toolchain provider for
// Lambda.
//
// Detection discovers managed, PATH, DOTNET_ROOT, common and manually
// configured installations. Installation uses official dotnet release
// metadata (releases-index.json and per-channel releases.json) with SHA-512
// verification.
package dotnet

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
)

const (
	providerID   = domain.ProviderDotnet
	providerName = ".NET"

	managedSubdir   = "dotnet"
	downloadsSubdir = "dotnet"

	sourceManaged    = "managed"
	sourcePath       = "path"
	sourceDotnetRoot = "DOTNET_ROOT"
	sourceSystem     = "system"
	sourceCustom     = "custom"

	versionProbeTimeout = 5 * time.Second
	unknownVersion      = "未知"
)

// Provider implements the .NET toolchain provider. ReleasesIndexURL may be
// overridden in tests or for mirrors.
type Provider struct {
	ReleasesIndexURL string
}

// New creates the .NET provider backed by the official release metadata.
func New() core.Provider {
	return &Provider{ReleasesIndexURL: ReleaseIndexURL}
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
		Description: "管理 .NET SDK 的检测、安装、升级、卸载、NuGet 镜像配置、环境诊断，以及 NuGet 缓存清理。",
		Homepage:    "https://dotnet.microsoft.com/",
		Category:    domain.CategoryToolchain,
		Ecosystem:   "dotnet",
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

func effectiveGOOS(rt *core.Runtime) string {
	if rt != nil && strings.TrimSpace(rt.GOOS) != "" {
		return strings.ToLower(strings.TrimSpace(rt.GOOS))
	}
	return strings.ToLower(runtime.GOOS)
}

func effectiveGOARCH(rt *core.Runtime) string {
	if rt != nil && strings.TrimSpace(rt.GOARCH) != "" {
		return strings.ToLower(strings.TrimSpace(rt.GOARCH))
	}
	return strings.ToLower(runtime.GOARCH)
}

func managedRoot(rt *core.Runtime) string {
	return filepath.Join(rt.Paths.ManagedDir, managedSubdir)
}

func managedInstallPath(rt *core.Runtime, version string) string {
	return filepath.Join(managedRoot(rt), version)
}

func downloadsPath(rt *core.Runtime) string {
	return filepath.Join(rt.Paths.DownloadsDir, downloadsSubdir)
}

func exeName(base, goos string) string {
	if isWindows(goos) {
		return base + ".exe"
	}
	return base
}

func isWindows(goos string) bool {
	return strings.EqualFold(strings.TrimSpace(goos), "windows")
}

func isRegularFile(path string) bool {
	if strings.TrimSpace(path) == "" {
		return false
	}
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

func dirExists(path string) bool {
	if strings.TrimSpace(path) == "" {
		return false
	}
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

func cleanAbs(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if abs, err := filepath.Abs(raw); err == nil {
		return filepath.Clean(abs)
	}
	return filepath.Clean(raw)
}

func canonicalKey(path string) string {
	path = cleanAbs(path)
	if path == "" {
		return ""
	}
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		path = resolved
	}
	return core.CanonicalPath(path)
}

func resolveCanonicalPath(path string) string {
	path = cleanAbs(path)
	if path == "" {
		return ""
	}
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		return resolved
	}
	return path
}

// dotnetExecutablePath returns the conventional executable path for a .NET
// root directory.
func dotnetExecutablePath(root, goos string) string {
	return filepath.Join(root, exeName("dotnet", goos))
}

func dotnetExecutableCandidates(root, goos string) []string {
	return []string{
		filepath.Join(root, exeName("dotnet", goos)),
		filepath.Join(root, "bin", exeName("dotnet", goos)),
	}
}

// findDotnetExecutable locates the dotnet host executable under root.
func findDotnetExecutable(root, goos string) string {
	for _, candidate := range dotnetExecutableCandidates(root, goos) {
		if isRegularFile(candidate) {
			return candidate
		}
	}
	return ""
}

func rootFromDotnetExecutable(exe, goos string) string {
	exe = cleanAbs(exe)
	if exe == "" {
		return ""
	}
	dir := filepath.Dir(exe)
	if strings.EqualFold(filepath.Base(dir), "bin") {
		return filepath.Dir(dir)
	}
	return dir
}

func dotnetActivation(root, exe string) *domain.Activation {
	binDir := ""
	if strings.TrimSpace(exe) != "" {
		binDir = filepath.Dir(exe)
	}
	if binDir == "" || binDir == "." {
		binDir = root
	}
	return &domain.Activation{
		PathDirs: []string{binDir},
		Env:      map[string]string{"DOTNET_ROOT": root},
		Notes:    []string{"将 DOTNET_ROOT 指向 .NET 根目录，并把 dotnet 可执行文件目录加入 PATH。"},
	}
}

func displayName(version string) string {
	if strings.TrimSpace(version) == "" || version == unknownVersion {
		return providerName + " SDK"
	}
	return ".NET SDK " + version
}

func formatBool(v bool) string {
	if v {
		return "true"
	}
	return "false"
}

var errNoRuntime = errors.New("缺少运行时")

func lookPathTool(rt *core.Runtime, name string) string {
	if rt == nil || rt.Exec == nil {
		return ""
	}
	p, err := rt.LookPath(name)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(p)
}
