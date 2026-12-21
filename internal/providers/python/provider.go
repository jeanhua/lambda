// Package python implements the Python toolchain provider for Lambda.
//
// It discovers managed, PATH, environment and common Python installations,
// lists and installs standalone CPython builds (python-build-standalone),
// exposes pip cache storage locations and reports common environment issues.
package python

import (
	"context"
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
	providerID   = domain.ProviderPython
	providerName = "Python"

	managedSubdir   = "python"
	downloadsSubdir = "python"

	sourceManaged    = "managed"
	sourcePath       = "path"
	sourcePythonHome = "PYTHONHOME"
	sourceSystem     = "system"
	sourceCustom     = "custom"

	versionProbeTimeout = 5 * time.Second
	unknownVersion      = "未知"
)

// Provider implements the Python provider. ReleasesURL may be overridden in
// tests or for mirrors; an empty value falls back to the official endpoint.
type Provider struct {
	ReleasesURL string
}

// New creates the Python provider.
func New() core.Provider {
	return &Provider{ReleasesURL: ReleaseURL}
}

var (
	_ core.Provider       = (*Provider)(nil)
	_ core.VersionLister  = (*Provider)(nil)
	_ core.Installer      = (*Provider)(nil)
	_ core.ConfigSource   = (*Provider)(nil)
	_ core.StorageSource  = (*Provider)(nil)
	_ core.PackageManager = (*Provider)(nil)
	_ core.Diagnoser      = (*Provider)(nil)
)

// Info returns provider metadata.
func (p *Provider) Info() domain.ProviderInfo {
	return domain.ProviderInfo{
		ID:          providerID,
		Name:        providerName,
		Description: "管理 Python 工具链的检测、安装、升级、卸载、pip 镜像配置、pip 全局包管理、环境诊断与 pip 缓存清理。",
		Homepage:    "https://www.python.org/",
		Category:    domain.CategoryToolchain,
		Ecosystem:   "python",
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
	if goos == "windows" {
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

// pythonExecutablePath returns the conventional Python executable location
// for an installation root.
func pythonExecutablePath(root, goos string) string {
	if isWindows(goos) {
		return filepath.Join(root, "python.exe")
	}
	return filepath.Join(root, "bin", "python3")
}

func pythonExecutableCandidates(root, goos string) []string {
	if isWindows(goos) {
		return []string{
			filepath.Join(root, "python.exe"),
			filepath.Join(root, "bin", "python.exe"),
		}
	}
	return []string{
		filepath.Join(root, "bin", "python3"),
		filepath.Join(root, "bin", "python"),
		filepath.Join(root, "python3"),
		filepath.Join(root, "python"),
	}
}

// findPythonExecutable locates a Python executable under root.
func findPythonExecutable(root, goos string) string {
	for _, candidate := range pythonExecutableCandidates(root, goos) {
		if isRegularFile(candidate) {
			return candidate
		}
	}
	return ""
}

// rootFromPythonExecutable derives the installation root from an executable.
// A trailing "bin" directory is stripped on all platforms so Unix layouts
// resolve to the prefix containing bin/.
func rootFromPythonExecutable(exe, goos string) string {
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

func pythonActivation(root, exe string) *domain.Activation {
	binDir := ""
	if strings.TrimSpace(exe) != "" {
		binDir = filepath.Dir(exe)
	}
	if binDir == "" || binDir == "." {
		if isWindows(effectivePlatformGOOS()) {
			binDir = root
		} else {
			binDir = filepath.Join(root, "bin")
		}
	}
	return &domain.Activation{
		PathDirs: []string{binDir},
		Notes:    []string{"将 Python 可执行文件目录加入 PATH；不设置 PYTHONHOME，避免影响虚拟环境。"},
	}
}

func effectivePlatformGOOS() string {
	return runtime.GOOS
}

func displayName(version string) string {
	if strings.TrimSpace(version) == "" || version == unknownVersion {
		return providerName
	}
	return providerName + " " + version
}

func ctxErr(ctx context.Context) error {
	if ctx == nil {
		return nil
	}
	return ctx.Err()
}

var errNoRuntime = errors.New("缺少运行时")
