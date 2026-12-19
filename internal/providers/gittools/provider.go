// Package gittools implements Lambda providers for Git and related developer
// tools: Git itself, GitHub CLI (gh) and Git LFS. Git for Windows is installed
// from the official MinGit portable archive; the other tools and platforms use
// the upstream GitHub release binaries with SHA-256 verification, while Git on
// Linux and macOS is managed through the system package manager via manual
// plans.
package gittools

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
	"github.com/jeanhua/lambda/internal/planner"
)

const (
	defaultGitHubAPIBaseURL      = "https://api.github.com"
	defaultGitDownloadBaseURL    = "https://github.com/git-for-windows/git/releases/download"
	defaultGHDownloadBaseURL     = "https://github.com/cli/cli/releases/download"
	defaultGitLFSDownloadBaseURL = "https://github.com/git-lfs/git-lfs/releases/download"

	probeTimeout       = 8 * time.Second
	versionFetchWindow = 25 * time.Second
	checksumTimeout    = 30 * time.Second
	maxChecksumBytes   = 1 << 20
	maxVersionBytes    = 8 << 20

	sourceManaged = "managed"
	sourcePath    = "path"
	unknownVer    = "未知"
)

type toolSpec struct {
	id          string
	name        string
	description string
	homepage    string
	ecosystem   string
	command     string
	versionArgs []string
}

var (
	_ core.Provider      = (*Provider)(nil)
	_ core.VersionLister = (*Provider)(nil)
	_ core.Installer     = (*Provider)(nil)
	_ core.Diagnoser     = (*Provider)(nil)
)

// Provider implements one Git-related tool adapter. Construct instances with
// NewGit, NewGitHubCLI or NewGitLFS.
type Provider struct {
	spec toolSpec

	// APIBaseURL is the GitHub API origin used to list versions and releases.
	APIBaseURL string
	// DownloadBaseURL is the GitHub release download origin for this tool.
	DownloadBaseURL string
}

func newProvider(spec toolSpec) *Provider {
	return &Provider{spec: spec}
}

func gitSpec() toolSpec {
	return toolSpec{
		id:          domain.ProviderGit,
		name:        "Git",
		description: "管理 Git 版本控制工具的检测、安装、升级与卸载；Windows 使用官方 Git for Windows（MinGit）便携包，Linux/macOS 提供系统包管理器方案。",
		homepage:    "https://git-scm.com/",
		ecosystem:   "git",
		command:     "git",
		versionArgs: []string{"--version"},
	}
}

func gitHubCLISpec() toolSpec {
	return toolSpec{
		id:          domain.ProviderGitHubCLI,
		name:        "GitHub CLI",
		description: "管理 GitHub 官方命令行工具 gh 的检测、安装、升级与卸载，安装包来自 GitHub 官方发布并校验 SHA-256。",
		homepage:    "https://cli.github.com/",
		ecosystem:   "git",
		command:     "gh",
		versionArgs: []string{"--version"},
	}
}

func gitLFSSpec() toolSpec {
	return toolSpec{
		id:          domain.ProviderGitLFS,
		name:        "Git LFS",
		description: "管理 Git Large File Storage 的检测、安装、升级与卸载，安装包来自 GitHub 官方发布并校验 SHA-256。",
		homepage:    "https://git-lfs.com/",
		ecosystem:   "git",
		command:     "git-lfs",
		versionArgs: []string{"--version"},
	}
}

// NewGit creates the Git provider.
func NewGit() *Provider {
	p := newProvider(gitSpec())
	p.APIBaseURL = defaultGitHubAPIBaseURL
	p.DownloadBaseURL = defaultGitDownloadBaseURL
	return p
}

// NewGitHubCLI creates the GitHub CLI (gh) provider.
func NewGitHubCLI() *Provider {
	p := newProvider(gitHubCLISpec())
	p.APIBaseURL = defaultGitHubAPIBaseURL
	p.DownloadBaseURL = defaultGHDownloadBaseURL
	return p
}

// NewGitLFS creates the Git LFS provider.
func NewGitLFS() *Provider {
	p := newProvider(gitLFSSpec())
	p.APIBaseURL = defaultGitHubAPIBaseURL
	p.DownloadBaseURL = defaultGitLFSDownloadBaseURL
	return p
}

// Info returns provider metadata.
func (p *Provider) Info() domain.ProviderInfo {
	return domain.ProviderInfo{
		ID:          p.spec.id,
		Name:        p.spec.name,
		Description: p.spec.description,
		Homepage:    p.spec.homepage,
		Category:    domain.CategoryVCS,
		Ecosystem:   p.spec.ecosystem,
	}
}

func (p *Provider) apiBase() string {
	if base := strings.TrimSpace(p.APIBaseURL); base != "" {
		return strings.TrimRight(base, "/")
	}
	return defaultGitHubAPIBaseURL
}

func (p *Provider) downloadBase() string {
	if base := strings.TrimSpace(p.DownloadBaseURL); base != "" {
		return strings.TrimRight(base, "/")
	}
	switch p.spec.id {
	case domain.ProviderGit:
		return defaultGitDownloadBaseURL
	case domain.ProviderGitHubCLI:
		return defaultGHDownloadBaseURL
	case domain.ProviderGitLFS:
		return defaultGitLFSDownloadBaseURL
	default:
		return ""
	}
}

func goosOf(rt *core.Runtime) string {
	if rt != nil && strings.TrimSpace(rt.GOOS) != "" {
		return normalizeGOOS(rt.GOOS)
	}
	return normalizeGOOS(runtime.GOOS)
}

func goarchOf(rt *core.Runtime) string {
	if rt != nil && strings.TrimSpace(rt.GOARCH) != "" {
		return normalizeGOARCH(rt.GOARCH)
	}
	return normalizeGOARCH(runtime.GOARCH)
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
	default:
		return strings.ToLower(strings.TrimSpace(arch))
	}
}

func isWindows(goos string) bool {
	return normalizeGOOS(goos) == "windows"
}

func exeName(base, goos string) string {
	if isWindows(goos) {
		return base + ".exe"
	}
	return base
}

func managedRootFor(rt *core.Runtime, id string) (string, error) {
	if rt == nil || strings.TrimSpace(rt.Paths.ManagedDir) == "" {
		return "", fmt.Errorf("未配置 Lambda 托管目录（ManagedDir）")
	}
	return filepath.Join(rt.Paths.ManagedDir, id), nil
}

func downloadsRootFor(rt *core.Runtime, id string) (string, error) {
	if rt == nil || strings.TrimSpace(rt.Paths.DownloadsDir) == "" {
		return "", fmt.Errorf("未配置 Lambda 下载缓存目录（DownloadsDir）")
	}
	return filepath.Join(rt.Paths.DownloadsDir, id), nil
}

func cleanAbs(path string) string {
	path = strings.TrimSpace(path)
	if path == "" {
		return ""
	}
	if abs, err := filepath.Abs(path); err == nil {
		path = abs
	}
	return filepath.Clean(path)
}

func resolvePath(path string) string {
	path = cleanAbs(path)
	if path == "" {
		return ""
	}
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		path = filepath.Clean(resolved)
	}
	return path
}

func canonicalKey(path string) string {
	path = strings.TrimSpace(path)
	if path == "" {
		return ""
	}
	return core.CanonicalPath(resolvePath(path))
}

func fileExists(path string) bool {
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

var safeVersionRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]*$`)

func validateVersion(version string) error {
	version = strings.TrimSpace(version)
	if version == "" {
		return fmt.Errorf("版本号不能为空")
	}
	if strings.Contains(version, "..") || !safeVersionRe.MatchString(version) {
		return fmt.Errorf("无效的版本号 %q", version)
	}
	return nil
}

func safeDirName(version string) string {
	var b strings.Builder
	for _, r := range version {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '+' || r == '.' || r == '_' || r == '-' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	out := b.String()
	if out == "" || out == "." || out == ".." || strings.Trim(out, ".") == "" {
		return "_"
	}
	return out
}

func normalizeRequestedVersion(v string) string {
	v = strings.TrimSpace(v)
	v = strings.Trim(v, `"'`)
	for len(v) >= 2 && (v[0] == 'v' || v[0] == 'V') && v[1] >= '0' && v[1] <= '9' {
		v = v[1:]
	}
	return v
}

// executableRelCandidates returns executable paths relative to an
// installation root, most preferred first.
func executableRelCandidates(id, goos string) []string {
	windows := isWindows(goos)
	switch id {
	case domain.ProviderGit:
		if windows {
			return []string{
				filepath.Join("cmd", "git.exe"),
				filepath.Join("bin", "git.exe"),
				filepath.Join("mingw64", "bin", "git.exe"),
				"git.exe",
			}
		}
		return []string{filepath.Join("bin", "git"), "git"}
	case domain.ProviderGitHubCLI:
		if windows {
			return []string{filepath.Join("bin", "gh.exe"), "gh.exe"}
		}
		return []string{filepath.Join("bin", "gh"), "gh"}
	case domain.ProviderGitLFS:
		if windows {
			return []string{
				filepath.Join("bin", "git-lfs.exe"),
				"git-lfs.exe",
				filepath.Join("mingw64", "bin", "git-lfs.exe"),
				filepath.Join("cmd", "git-lfs.exe"),
			}
		}
		return []string{filepath.Join("bin", "git-lfs"), "git-lfs"}
	}
	return nil
}

func firstExecutableInRoot(id, goos, root string) string {
	if strings.TrimSpace(root) == "" {
		return ""
	}
	for _, rel := range executableRelCandidates(id, goos) {
		candidate := filepath.Join(root, rel)
		if fileExists(candidate) {
			return candidate
		}
	}
	return ""
}

// rootFromExecutable derives the installation root from a resolved executable.
func rootFromExecutable(id, goos, exe string) string {
	exe = resolvePath(exe)
	if exe == "" {
		return ""
	}
	dir := filepath.Dir(exe)
	base := strings.ToLower(filepath.Base(dir))
	parent := filepath.Dir(dir)
	if base == "bin" {
		parentBase := strings.ToLower(filepath.Base(parent))
		if id == domain.ProviderGit && (parentBase == "mingw64" || parentBase == "mingw32" || parentBase == "clang64" || parentBase == "ucrt64") {
			return filepath.Dir(parent)
		}
		return parent
	}
	if base == "cmd" {
		return parent
	}
	return dir
}

func activationFor(spec toolSpec, root, exe string) *domain.Activation {
	pathDir := filepath.Dir(exe)
	if strings.TrimSpace(pathDir) == "" || pathDir == "." {
		pathDir = root
	}
	if strings.TrimSpace(pathDir) == "" {
		return nil
	}
	note := fmt.Sprintf("将 %s 可执行文件目录加入用户 PATH。", spec.name)
	if spec.id == domain.ProviderGit {
		note = "将 Git 可执行文件目录加入用户 PATH；Git 会依据自身位置定位其运行组件。"
	}
	return &domain.Activation{PathDirs: []string{pathDir}, Notes: []string{note}}
}

func combineOutput(stdout, stderr string) string {
	switch {
	case strings.TrimSpace(stdout) == "":
		return stderr
	case strings.TrimSpace(stderr) == "":
		return stdout
	default:
		return stdout + "\n" + stderr
	}
}

func firstNonEmptyLine(s string) string {
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(line)
		if line != "" {
			return line
		}
	}
	return ""
}

func lastNonEmptyLine(s string) string {
	lines := strings.Split(s, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if line != "" {
			return line
		}
	}
	return ""
}

// lookPathCommand resolves a command via the injected executor, trying common
// Windows executable suffixes as a fallback.
func lookPathCommand(rt *core.Runtime, name string) string {
	if rt == nil || rt.Exec == nil || strings.TrimSpace(name) == "" {
		return ""
	}
	name = strings.TrimSpace(name)
	try := func(candidate string) string {
		path, err := rt.Exec.LookPath(candidate)
		if err != nil {
			return ""
		}
		path = strings.TrimSpace(path)
		if path == "" {
			return ""
		}
		return cleanAbs(path)
	}
	if path := try(name); path != "" {
		return path
	}
	if isWindows(goosOf(rt)) && !strings.Contains(name, ".") {
		for _, ext := range []string{".exe", ".cmd", ".bat"} {
			if path := try(name + ext); path != "" {
				return path
			}
		}
	}
	return ""
}

func withContextTimeout(ctx context.Context, fallback time.Duration) (context.Context, context.CancelFunc) {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithTimeout(ctx, fallback)
}

func errString(err error) string {
	if err == nil {
		return ""
	}
	return strings.TrimSpace(err.Error())
}

// runtimeCommandEnv overlays Lambda's managed environment on the process
// environment so version probes resolve selected toolchains.
func runtimeCommandEnv(rt *core.Runtime) []string {
	if rt == nil {
		return nil
	}
	base := rt.BaseEnv()
	extra := map[string]string{}
	for k, v := range rt.Overrides() {
		extra[k] = v
	}
	if len(extra) == 0 {
		return base
	}
	windows := isWindows(goosOf(rt))
	index := make(map[string]int, len(base))
	out := make([]string, 0, len(base)+len(extra))
	for _, kv := range base {
		k, _, _ := strings.Cut(kv, "=")
		key := k
		if windows {
			key = strings.ToLower(key)
		}
		if _, dup := index[key]; dup {
			continue
		}
		index[key] = len(out)
		out = append(out, kv)
	}
	for k, v := range extra {
		key := k
		if windows {
			key = strings.ToLower(key)
		}
		if i, ok := index[key]; ok {
			origKey, _, _ := strings.Cut(out[i], "=")
			out[i] = origKey + "=" + v
		} else {
			out = append(out, k+"="+v)
		}
	}
	return out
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
