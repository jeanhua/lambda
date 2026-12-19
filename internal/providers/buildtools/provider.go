// Package buildtools implements Lambda providers for ecosystem build and
// package tools that complement language toolchains: Apache Maven, Gradle,
// CMake and vcpkg.
package buildtools

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
)

const (
	defaultMavenMetadataURL = "https://repo1.maven.org/maven2/org/apache/maven/apache-maven/maven-metadata.xml"
	defaultMavenDistBaseURL = "https://dlcdn.apache.org"
	defaultMavenArchiveURL  = "https://archive.apache.org/dist"

	defaultGradleBaseURL = "https://services.gradle.org"

	defaultGitHubAPIBaseURL  = "https://api.github.com"
	defaultCMakeDownloadBase = "https://github.com/Kitware/CMake/releases/download"
	defaultVcpkgGitURL       = "https://github.com/microsoft/vcpkg.git"

	probeTimeout       = 8 * time.Second
	checksumTimeout    = 30 * time.Second
	versionFetchWindow = 25 * time.Second
	gitTimeout         = 10 * time.Minute
	bootstrapTimeout   = 15 * time.Minute
	uninstallTimeout   = 30 * time.Second

	sourceManaged = "managed"
	sourcePath    = "path"
	sourceCommon  = "common"
	unknownVer    = "未知"
)

type toolSpec struct {
	id           string
	name         string
	description  string
	homepage     string
	ecosystem    string
	command      string
	envVars      []string
	defaultEnv   string
	versionArgs  []string
	activateBin  bool
	requiresJava bool
}

var (
	_ core.Provider      = (*Provider)(nil)
	_ core.VersionLister = (*Provider)(nil)
	_ core.Installer     = (*Provider)(nil)
	_ core.Diagnoser     = (*Provider)(nil)
)

// Provider implements one build tool provider. The zero value is not useful;
// construct instances with NewMaven, NewGradle, NewCMake or NewVcpkg.
type Provider struct {
	spec toolSpec

	// BaseURL is the primary version API location. For Maven it is the full
	// maven-metadata.xml URL; for Gradle it is the services.gradle.org origin;
	// for CMake and vcpkg it is the GitHub API origin.
	BaseURL string
	// DistBaseURL and ArchiveBaseURL are the primary and archive distribution
	// origins used when fetching Maven archives.
	DistBaseURL    string
	ArchiveBaseURL string
	// DownloadBaseURL is the GitHub release download origin for CMake assets.
	DownloadBaseURL string
	// GitURL is the repository cloned by vcpkg installations.
	GitURL string
}

func newBaseProvider(spec toolSpec) *Provider {
	return &Provider{spec: spec}
}

func mavenSpec() toolSpec {
	return toolSpec{
		id:           domain.ProviderMaven,
		name:         "Apache Maven",
		description:  "管理 Apache Maven 构建工具的检测、安装、升级与卸载，安装包来自 Apache 官方发行渠道并校验 SHA-512。",
		homepage:     "https://maven.apache.org/",
		ecosystem:    domain.ProviderJava,
		command:      "mvn",
		envVars:      []string{"MAVEN_HOME", "M2_HOME"},
		defaultEnv:   "MAVEN_HOME",
		versionArgs:  []string{"-version"},
		activateBin:  true,
		requiresJava: true,
	}
}

func gradleSpec() toolSpec {
	return toolSpec{
		id:           domain.ProviderGradle,
		name:         "Gradle",
		description:  "管理 Gradle 构建工具的检测、安装、升级与卸载，并提供 Maven Central 镜像的初始化脚本配置。",
		homepage:     "https://gradle.org/",
		ecosystem:    domain.ProviderJava,
		command:      "gradle",
		envVars:      []string{"GRADLE_HOME"},
		defaultEnv:   "GRADLE_HOME",
		versionArgs:  []string{"--version"},
		activateBin:  true,
		requiresJava: true,
	}
}

func cmakeSpec() toolSpec {
	return toolSpec{
		id:          domain.ProviderCMake,
		name:        "CMake",
		description: "管理 CMake 构建工具的检测、安装、升级与卸载，安装包来自 Kitware 官方 GitHub 发布并校验 SHA-256。",
		homepage:    "https://cmake.org/",
		ecosystem:   domain.ProviderCPP,
		command:     "cmake",
		versionArgs: []string{"--version"},
		activateBin: true,
	}
}

func vcpkgSpec() toolSpec {
	return toolSpec{
		id:          domain.ProviderVcpkg,
		name:        "vcpkg",
		description: "管理 C/C++ 包管理器 vcpkg 的检测、安装、升级与卸载，通过官方 Git 仓库标签与提交校验获取源码。",
		homepage:    "https://vcpkg.io/",
		ecosystem:   domain.ProviderCPP,
		command:     "vcpkg",
		envVars:     []string{"VCPKG_ROOT"},
		defaultEnv:  "VCPKG_ROOT",
		versionArgs: []string{"version"},
		activateBin: false,
	}
}

// NewMaven creates the Apache Maven provider.
func NewMaven() *Provider {
	p := newBaseProvider(mavenSpec())
	p.BaseURL = defaultMavenMetadataURL
	p.DistBaseURL = defaultMavenDistBaseURL
	p.ArchiveBaseURL = defaultMavenArchiveURL
	return p
}

// NewGradle creates the Gradle provider (which also exposes Gradle mirror
// configuration through ConfigSource).
func NewGradle() *GradleProvider {
	p := newBaseProvider(gradleSpec())
	p.BaseURL = defaultGradleBaseURL
	return &GradleProvider{Provider: p}
}

// NewCMake creates the CMake provider.
func NewCMake() *Provider {
	p := newBaseProvider(cmakeSpec())
	p.BaseURL = defaultGitHubAPIBaseURL
	p.DownloadBaseURL = defaultCMakeDownloadBase
	return p
}

// NewVcpkg creates the vcpkg provider.
func NewVcpkg() *Provider {
	p := newBaseProvider(vcpkgSpec())
	p.BaseURL = defaultGitHubAPIBaseURL
	p.GitURL = defaultVcpkgGitURL
	return p
}

// Info returns provider metadata.
func (p *Provider) Info() domain.ProviderInfo {
	return domain.ProviderInfo{
		ID:          p.spec.id,
		Name:        p.spec.name,
		Description: p.spec.description,
		Homepage:    p.spec.homepage,
		Category:    domain.CategoryTool,
		Ecosystem:   p.spec.ecosystem,
	}
}

// GradleProvider extends Provider with Gradle configuration targets so the
// ConfigSource capability is advertised only for Gradle.
type GradleProvider struct {
	*Provider
}

func goosOf(rt *core.Runtime) string {
	if rt != nil && strings.TrimSpace(rt.GOOS) != "" {
		return normalizeGOOS(rt.GOOS)
	}
	return normalizeGOOS(runtime.GOOS)
}

func goarchOf(rt *core.Runtime) string {
	if rt != nil && strings.TrimSpace(rt.GOARCH) != "" {
		return strings.ToLower(strings.TrimSpace(rt.GOARCH))
	}
	return strings.ToLower(runtime.GOARCH)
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

func isWindows(goos string) bool {
	return normalizeGOOS(goos) == "windows"
}

func exeName(name, goos string) string {
	if isWindows(goos) {
		return name + ".exe"
	}
	return name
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
	if isWindows(goos) {
		switch id {
		case domain.ProviderMaven:
			return []string{filepath.Join("bin", "mvn.cmd"), filepath.Join("bin", "mvn.bat"), filepath.Join("bin", "mvn")}
		case domain.ProviderGradle:
			return []string{filepath.Join("bin", "gradle.bat"), filepath.Join("bin", "gradle.cmd"), filepath.Join("bin", "gradle")}
		case domain.ProviderCMake:
			return []string{filepath.Join("bin", "cmake.exe")}
		case domain.ProviderVcpkg:
			return []string{"vcpkg.exe", "vcpkg.cmd", "vcpkg.bat"}
		}
		return nil
	}
	switch id {
	case domain.ProviderMaven:
		return []string{filepath.Join("bin", "mvn")}
	case domain.ProviderGradle:
		return []string{filepath.Join("bin", "gradle")}
	case domain.ProviderCMake:
		return []string{filepath.Join("bin", "cmake")}
	case domain.ProviderVcpkg:
		return []string{"vcpkg"}
	}
	return nil
}

func executableCandidatesInRoot(id, goos, root string) []string {
	rels := executableRelCandidates(id, goos)
	out := make([]string, 0, len(rels))
	for _, rel := range rels {
		out = append(out, filepath.Join(root, rel))
	}
	return out
}

func firstExecutableInRoot(id, goos, root string) string {
	for _, candidate := range executableCandidatesInRoot(id, goos, root) {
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
	if id == domain.ProviderVcpkg {
		return dir
	}
	if strings.EqualFold(filepath.Base(dir), "bin") {
		return filepath.Dir(dir)
	}
	return dir
}

func activationFor(spec toolSpec, root, exe string) *domain.Activation {
	pathDir := root
	if spec.activateBin && strings.TrimSpace(exe) != "" {
		pathDir = filepath.Dir(exe)
	}
	if strings.TrimSpace(pathDir) == "" {
		pathDir = root
	}
	notes := []string{"将可执行文件目录加入用户 PATH。"}
	if spec.defaultEnv != "" {
		notes = append(notes, fmt.Sprintf("设置 %s 指向安装根目录。", spec.defaultEnv))
	}
	act := &domain.Activation{PathDirs: []string{pathDir}, Notes: notes}
	if spec.defaultEnv != "" {
		act.Env = map[string]string{spec.defaultEnv: root}
	}
	return act
}

func combineOutput(stdout, stderr string) string {
	switch {
	case stdout == "":
		return stderr
	case stderr == "":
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

func describeExecError(res core.ExecResult, err error) string {
	if err == nil {
		return ""
	}
	msg := strings.TrimSpace(combineOutput(res.Stdout, res.Stderr))
	if msg == "" {
		msg = err.Error()
	}
	if len(msg) > 800 {
		msg = msg[:800] + "…"
	}
	return msg
}

func majorSegment(version string) string {
	v := strings.TrimSpace(version)
	end := 0
	for end < len(v) && v[end] >= '0' && v[end] <= '9' {
		end++
	}
	return v[:end]
}

func leadingMajor(version string) (int, error) {
	seg := majorSegment(version)
	if seg == "" {
		return 0, fmt.Errorf("无法解析版本号 %q 的主版本", version)
	}
	return strconv.Atoi(seg)
}

// runtimeCommandEnv overlays Lambda's managed environment on the process
// environment so version probes see selected toolchains (for example JAVA_HOME).
func runtimeCommandEnv(rt *core.Runtime) []string {
	if rt == nil {
		return nil
	}
	base := rt.BaseEnv()
	extra := map[string]string{}
	for k, v := range rt.Overrides() {
		extra[k] = v
	}
	if sel, ok := rt.Selected(domain.ProviderJava); ok && sel.Activation != nil {
		for k, v := range sel.Activation.Env {
			if _, exists := extra[k]; !exists {
				extra[k] = v
			}
		}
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

func withContextTimeout(ctx context.Context, fallback time.Duration) (context.Context, context.CancelFunc) {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithTimeout(ctx, fallback)
}
