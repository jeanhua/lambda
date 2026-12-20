// Package uv implements the uv provider for Lambda.
//
// It discovers managed, PATH, UV_INSTALL_DIR and common uv installations,
// installs official release archives with SHA-256 verification, manages the
// user-level uv.toml mirror configuration and uv cache storage, manages
// global uv tools (`uv tool`) and diagnoses common environment issues.
package uv

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
	"github.com/jeanhua/lambda/internal/planner"
)

const (
	providerID   = domain.ProviderUV
	providerName = "uv"

	managedSubdir   = "uv"
	downloadsSubdir = "uv"

	sourceManaged    = "managed"
	sourcePath       = "path"
	sourceInstallDir = "UV_INSTALL_DIR"
	sourceCustom     = "custom"
	sourceLocal      = "local"
	sourceCargo      = "cargo"
	sourceScoop      = "scoop"
	sourceHomebrew   = "homebrew"
	sourceSystem     = "system"
	sourcePipx       = "pipx"

	versionProbeTimeout = 5 * time.Second
	unknownVersion      = "未知"
)

// Provider implements the uv provider. ReleasesURL may be overridden in tests
// or for mirrors; an empty value falls back to the official endpoint.
type Provider struct {
	ReleasesURL string
}

// New creates the uv provider.
func New() core.Provider {
	return &Provider{ReleasesURL: ReleaseURL}
}

var (
	_ core.Provider           = (*Provider)(nil)
	_ core.VersionLister      = (*Provider)(nil)
	_ core.Installer          = (*Provider)(nil)
	_ core.ConfigSource       = (*Provider)(nil)
	_ core.StorageSource      = (*Provider)(nil)
	_ core.RelocationResolver = (*Provider)(nil)
	_ core.PackageManager     = (*Provider)(nil)
	_ core.Diagnoser          = (*Provider)(nil)
)

// Info returns provider metadata.
func (p *Provider) Info() domain.ProviderInfo {
	return domain.ProviderInfo{
		ID:          providerID,
		Name:        providerName,
		Description: "管理 uv（Astral 的 Python 包与项目管理器）的检测、安装、升级、卸载、镜像配置、缓存清理与迁移、全局工具管理和环境诊断。",
		Homepage:    "https://github.com/astral-sh/uv",
		Category:    domain.CategoryTool,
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

func normalizeGOOS(v string) string {
	v = strings.ToLower(strings.TrimSpace(v))
	switch v {
	case "win", "win32", "windows":
		return "windows"
	case "mac", "macos", "darwin":
		return "darwin"
	default:
		return v
	}
}

func normalizeGOARCH(arch string) string {
	switch strings.ToLower(strings.TrimSpace(arch)) {
	case "x86_64", "x64", "amd64":
		return "amd64"
	case "aarch64", "arm64":
		return "arm64"
	case "x86", "i386", "i686", "386":
		return "386"
	case "armv7", "armv7l", "arm":
		return "arm"
	default:
		return strings.ToLower(strings.TrimSpace(arch))
	}
}

func effectiveGOOS(rt *core.Runtime) string {
	if rt != nil && strings.TrimSpace(rt.GOOS) != "" {
		return normalizeGOOS(rt.GOOS)
	}
	return normalizeGOOS(runtime.GOOS)
}

func effectiveGOARCH(rt *core.Runtime) string {
	if rt != nil && strings.TrimSpace(rt.GOARCH) != "" {
		return normalizeGOARCH(rt.GOARCH)
	}
	return normalizeGOARCH(runtime.GOARCH)
}

func isWindows(goos string) bool {
	return normalizeGOOS(goos) == "windows"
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

// isManagedUVPath reports whether root is a direct version directory under
// Lambda's managed uv root (<ManagedDir>/uv). Custom roots elsewhere are never
// treated as managed, even when they live inside ManagedDir.
func isManagedUVPath(rt *core.Runtime, root string) bool {
	if rt == nil || strings.TrimSpace(rt.Paths.ManagedDir) == "" || strings.TrimSpace(root) == "" {
		return false
	}
	managedBase := canonicalKey(rt.Paths.ManagedDir)
	providerRoot := canonicalKey(managedRoot(rt))
	target := canonicalKey(root)
	if managedBase == "" || providerRoot == "" || target == "" {
		return false
	}
	if !core.IsWithin(managedBase, target) || !core.IsWithin(providerRoot, target) {
		return false
	}
	return filepath.Dir(target) == providerRoot && target != providerRoot
}

func isManagedUV(rt *core.Runtime, root string) bool {
	return isManagedUVPath(rt, root)
}

func isManagedUVInstall(rt *core.Runtime, inst domain.Installation) bool {
	if rt == nil || !inst.Managed || strings.TrimSpace(inst.Path) == "" {
		return false
	}
	return isManagedUVPath(rt, inst.Path)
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

func resolveCanonicalPath(path string) string {
	path = cleanAbs(path)
	if path == "" {
		return ""
	}
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		return filepath.Clean(resolved)
	}
	return path
}

// resolvePathPrefix resolves symlinks on the longest existing prefix of path
// and re-appends the remaining components, so paths that do not exist yet share
// the same identity they will have once created.
func resolvePathPrefix(path string) string {
	path = cleanAbs(path)
	if path == "" {
		return ""
	}
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		return filepath.Clean(resolved)
	}
	var tail []string
	cur := path
	for {
		parent := filepath.Dir(cur)
		if parent == cur {
			return path
		}
		tail = append(tail, filepath.Base(cur))
		cur = parent
		if resolved, err := filepath.EvalSymlinks(cur); err == nil {
			for i := len(tail) - 1; i >= 0; i-- {
				resolved = filepath.Join(resolved, tail[i])
			}
			return filepath.Clean(resolved)
		}
	}
}

// canonicalKey returns a canonical identity for path: symlinks on the longest
// existing prefix are resolved and case is normalized on Windows. Installation
// IDs, managed checks and selection matching must all use this rule so paths
// reached through a symlink, junction or short name compare equal.
func canonicalKey(path string) string {
	resolved := resolvePathPrefix(path)
	if resolved == "" {
		return ""
	}
	return core.CanonicalPath(resolved)
}

func isUVPathWithin(root, path string) bool {
	rootKey, pathKey := canonicalKey(root), canonicalKey(path)
	if rootKey == "" || pathKey == "" {
		return false
	}
	return core.IsWithin(rootKey, pathKey)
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

func uvExeName(goos string) string {
	if isWindows(goos) {
		return "uv.exe"
	}
	return "uv"
}

func isUVExeName(name string) bool {
	return strings.EqualFold(name, "uv") || strings.EqualFold(name, "uv.exe")
}

// uvExecutablePath returns the conventional uv executable path for an
// installation root.
func uvExecutablePath(root, goos string) string {
	return filepath.Join(root, uvExeName(goos))
}

func uvExecutableCandidates(root, goos string) []string {
	name := uvExeName(goos)
	return []string{
		filepath.Join(root, name),
		filepath.Join(root, "bin", name),
	}
}

// findUVExecutable locates a uv executable under root.
func findUVExecutable(root, goos string) string {
	for _, candidate := range uvExecutableCandidates(root, goos) {
		if isRegularFile(candidate) {
			return candidate
		}
	}
	return ""
}

// uvActivation returns the activation metadata for a uv installation. uv and
// its companion tools (uvx, uvw) share one directory, so prepending the
// executable directory exposes both uv and uvx.
func uvActivation(root, exe string) *domain.Activation {
	pathDir := ""
	if strings.TrimSpace(exe) != "" {
		pathDir = filepath.Dir(exe)
	}
	if pathDir == "" || pathDir == "." {
		pathDir = root
	}
	if strings.TrimSpace(pathDir) == "" {
		return nil
	}
	return &domain.Activation{
		PathDirs: []string{pathDir},
		Notes:    []string{"将 uv 可执行文件目录加入用户 PATH；uvx 等同目录组件会一并可用。"},
	}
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

func firstNonEmptyLine(s string) string {
	for _, line := range strings.Split(s, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			return line
		}
	}
	return ""
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

func truncateText(s string, max int) string {
	s = strings.TrimSpace(s)
	if max <= 0 || len(s) <= max {
		return s
	}
	cut := max
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	if cut == 0 {
		return "..."
	}
	return s[:cut] + "..."
}

func commandFailureDetail(res core.ExecResult) string {
	detail := firstNonEmpty(res.Stderr, res.Stdout)
	if detail == "" {
		return "无输出"
	}
	return truncateText(detail, 400)
}

func reportProgress(rep planner.Reporter, percent int, message string) {
	if rep != nil {
		rep.Progress(percent, message)
	}
}

func reportLog(rep planner.Reporter, level, message string) {
	if rep != nil {
		rep.Log(level, message)
	}
}

// lookPathUV resolves uv on PATH. On Windows it also tries .exe suffixes as a
// fallback for executors that do not apply PATHEXT.
func lookPathUV(rt *core.Runtime, name string) string {
	if rt == nil || rt.Exec == nil {
		return ""
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return ""
	}
	names := []string{name}
	if isWindows(effectiveGOOS(rt)) && !strings.Contains(name, ".") {
		names = append(names, name+".exe")
	}
	for _, candidate := range names {
		found, err := rt.LookPath(candidate)
		if err != nil {
			continue
		}
		found = strings.TrimSpace(found)
		if found == "" {
			continue
		}
		found = resolveCanonicalPath(found)
		if isWindows(effectiveGOOS(rt)) && core.IsWindowsAppsPath(found) {
			continue
		}
		return found
	}
	return ""
}

// resolvePathUV resolves the uv executable on PATH together with its install
// root (the directory containing uv).
func resolvePathUV(rt *core.Runtime, goos string) (exe, root string) {
	found := lookPathUV(rt, "uv")
	if found == "" || !isRegularFile(found) {
		return "", ""
	}
	if isWindows(goos) && core.IsWindowsAppsPath(found) {
		return "", ""
	}
	return found, filepath.Dir(found)
}

// prependPathEnv overlays Lambda's managed environment on the process
// environment and prepends dir to PATH.
func prependPathEnv(rt *core.Runtime, dir string, extra map[string]string) []string {
	if rt == nil {
		return nil
	}
	osName := effectiveGOOS(rt)
	base := rt.EffectiveEnv()
	sep := ":"
	if isWindows(osName) {
		sep = ";"
	}
	pathKey := "PATH"
	current := ""
	baseFound := false
	base = append([]string(nil), base...)
	for i, kv := range base {
		k, v, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		match := k == "PATH"
		if isWindows(osName) {
			match = strings.EqualFold(k, "PATH")
		}
		if match {
			pathKey, current, baseFound = k, v, true
			base = append(base[:i], base[i+1:]...)
			break
		}
	}
	overlay := map[string]string{}
	for k, v := range extra {
		if strings.EqualFold(k, "PATH") {
			current = v
			if !baseFound {
				pathKey = k
				baseFound = true
			}
			continue
		}
		overlay[k] = v
	}
	if d := strings.TrimSpace(dir); d != "" {
		if current == "" {
			current = d
		} else {
			current = d + sep + current
		}
	}
	if current != "" || baseFound {
		overlay[pathKey] = current
	}
	return core.MergeEnv(base, overlay)
}
