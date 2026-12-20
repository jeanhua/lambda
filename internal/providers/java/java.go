// Package java implements the Java / JDK toolchain provider. Managed
// installations use Eclipse Temurin builds published by Adoptium, while
// detection also discovers system, SDKMAN and PATH installations.
package java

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
	providerID             = domain.ProviderJava
	providerName           = "Java / JDK"
	defaultAdoptiumBaseURL = "https://api.adoptium.net"

	sourceManaged  = "managed"
	sourcePath     = "path"
	sourceJavaHome = "JAVA_HOME"
	sourceSDKMAN   = "sdkman"
	sourceSystem   = "system"
	sourceCustom   = "custom"

	probeTimeout = 5 * time.Second
	toolTimeout  = 6 * time.Second
)

var (
	_ core.Provider      = (*Provider)(nil)
	_ core.VersionLister = (*Provider)(nil)
	_ core.Installer     = (*Provider)(nil)
	_ core.ConfigSource  = (*Provider)(nil)
	_ core.StorageSource = (*Provider)(nil)
	_ core.Diagnoser     = (*Provider)(nil)
)

// Provider implements the Java / JDK toolchain provider.
type Provider struct {
	// BaseURL overrides the Adoptium API origin. New sets the production
	// endpoint; tests point this field at an httptest server.
	BaseURL string
}

// New creates the Java / JDK provider backed by the public Adoptium API.
func New() core.Provider {
	return &Provider{BaseURL: defaultAdoptiumBaseURL}
}

// Info returns provider metadata.
func (p *Provider) Info() domain.ProviderInfo {
	return domain.ProviderInfo{
		ID:          providerID,
		Name:        providerName,
		Description: "管理 Eclipse Temurin (Adoptium) JDK 的检测、安装、升级与卸载，并提供 Maven 镜像配置与 Maven / Gradle 缓存清理。",
		Homepage:    "https://adoptium.net/",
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

func (p *Provider) apiBase() string {
	base := strings.TrimSpace(p.BaseURL)
	if base == "" {
		base = defaultAdoptiumBaseURL
	}
	return strings.TrimRight(base, "/")
}

func goosOf(rt *core.Runtime) string {
	if rt != nil && strings.TrimSpace(rt.GOOS) != "" {
		return strings.ToLower(strings.TrimSpace(rt.GOOS))
	}
	return runtime.GOOS
}

func goarchOf(rt *core.Runtime) string {
	if rt != nil && strings.TrimSpace(rt.GOARCH) != "" {
		return strings.ToLower(strings.TrimSpace(rt.GOARCH))
	}
	return runtime.GOARCH
}

// exeName appends the platform executable suffix.
func exeName(goos, name string) string {
	if strings.EqualFold(goos, "windows") {
		return name + ".exe"
	}
	return name
}

// javaExecutable returns <home>/bin/java(.exe) for the host OS.
func javaExecutable(home string) string {
	return javaExecutableFor(runtime.GOOS, home)
}

// javaExecutableFor returns <home>/bin/java(.exe) for goos.
func javaExecutableFor(goos, home string) string {
	return filepath.Join(home, "bin", exeName(goos, "java"))
}

func toolExecutable(goos, home, tool string) string {
	return filepath.Join(home, "bin", exeName(goos, tool))
}

func hasJavaExecutable(goos, home string) bool {
	if strings.TrimSpace(home) == "" {
		return false
	}
	info, err := os.Stat(javaExecutableFor(goos, home))
	return err == nil && !info.IsDir()
}

// jdkHomeLooksValid accepts either bin/java or bin/java.exe regardless of the
// runtime GOOS; it is used for diagnostics on paths that may originate from
// another environment or test fixture.
func jdkHomeLooksValid(home string) bool {
	if strings.TrimSpace(home) == "" {
		return false
	}
	for _, name := range []string{"java", "java.exe"} {
		info, err := os.Stat(filepath.Join(home, "bin", name))
		if err == nil && !info.IsDir() {
			return true
		}
	}
	return false
}

func managedRootDir(rt *core.Runtime) (string, error) {
	if rt == nil || strings.TrimSpace(rt.Paths.ManagedDir) == "" {
		return "", fmt.Errorf("未配置受管目录（ManagedDir）")
	}
	return filepath.Join(rt.Paths.ManagedDir, "java"), nil
}

func archiveCacheDir(rt *core.Runtime) (string, error) {
	if rt == nil || strings.TrimSpace(rt.Paths.DownloadsDir) == "" {
		return "", fmt.Errorf("未配置下载目录（DownloadsDir）")
	}
	return filepath.Join(rt.Paths.DownloadsDir, "java"), nil
}

func activationFor(home string) *domain.Activation {
	return &domain.Activation{
		PathDirs: []string{filepath.Join(home, "bin")},
		Env:      map[string]string{"JAVA_HOME": home},
		Notes:    []string{"将 JAVA_HOME 指向 JDK 根目录，并把其 bin 目录加入 PATH。"},
	}
}

var (
	leadingDigitsRe = regexp.MustCompile(`^([0-9]+)`)
	versionAllowed  = regexp.MustCompile(`^[A-Za-z0-9._+-]+$`)
	prefixVersionRe = regexp.MustCompile(`^[0-9]+(?:\.[0-9]+)*$`)

	ltsMajors = map[int]bool{8: true, 11: true, 17: true, 21: true, 25: true}
)

// normalizeVersion strips surrounding quotes and leading "jdk-"/"v" markers
// while keeping build metadata such as "21.0.5+11".
func normalizeVersion(v string) string {
	v = strings.TrimSpace(v)
	v = strings.Trim(v, `"'`)
	for {
		lower := strings.ToLower(v)
		switch {
		case strings.HasPrefix(lower, "jdk-"):
			v = strings.TrimSpace(v[4:])
		case strings.HasPrefix(lower, "jdk") && len(v) >= 4 && v[3] >= '0' && v[3] <= '9':
			// Adoptium asset release names for JDK 8 use "jdk8u432-b06".
			v = v[3:]
		case len(v) >= 2 && (v[0] == 'v' || v[0] == 'V') && v[1] >= '0' && v[1] <= '9':
			v = v[1:]
		default:
			return strings.TrimSpace(v)
		}
	}
}

// validateVersionString allows only letters, digits and . _ + - and rejects
// path traversal sequences.
func validateVersionString(v string) error {
	if v == "" {
		return fmt.Errorf("版本号不能为空")
	}
	if strings.Contains(v, "..") {
		return fmt.Errorf("版本号 %q 不能包含 \"..\"", v)
	}
	if !versionAllowed.MatchString(v) {
		return fmt.Errorf("版本号 %q 包含非法字符（仅允许字母、数字和 . _ + -）", v)
	}
	return nil
}

func majorOf(version string) (int, error) {
	m := leadingDigitsRe.FindStringSubmatch(strings.TrimSpace(version))
	if len(m) != 2 {
		return 0, fmt.Errorf("版本号 %q 缺少主版本号", version)
	}
	n, err := strconv.Atoi(m[1])
	if err != nil {
		return 0, fmt.Errorf("解析版本号 %q 的主版本失败: %w", version, err)
	}
	return n, nil
}

func isLTSVersion(v string) bool {
	major, err := majorOf(v)
	return err == nil && ltsMajors[major]
}

// safeDirName replaces characters outside [A-Za-z0-9+._-] with '_'.
func safeDirName(version string) string {
	var b strings.Builder
	for _, r := range version {
		if isSafeFileRune(r) {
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

func isSafeFileRune(r rune) bool {
	return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') ||
		(r >= '0' && r <= '9') || r == '+' || r == '.' || r == '_' || r == '-'
}

func stripBuildMetadata(v string) string {
	if idx := strings.IndexByte(v, '+'); idx >= 0 {
		return v[:idx]
	}
	return v
}

// versionEquivalent treats "21.0.5" and "21.0.5+11" as the same release line
// (SemVer ignores build metadata for precedence).
func versionEquivalent(a, b string) bool {
	na, nb := normalizeVersion(a), normalizeVersion(b)
	if na == "" || nb == "" {
		return false
	}
	if strings.EqualFold(na, nb) {
		return true
	}
	return strings.EqualFold(stripBuildMetadata(na), stripBuildMetadata(nb))
}

// resolveCanonicalPath makes path absolute and resolves symlinks when the
// path exists.
func resolveCanonicalPath(path string) string {
	path = strings.TrimSpace(path)
	if path == "" {
		return ""
	}
	clean := filepath.Clean(path)
	if abs, err := filepath.Abs(clean); err == nil {
		clean = abs
	}
	if resolved, err := filepath.EvalSymlinks(clean); err == nil {
		clean = resolved
	}
	return filepath.Clean(clean)
}

// homeFromJavaExecutable derives the JDK home from <home>/bin/java(.exe),
// resolving symlinks such as /usr/bin/java when possible.
func homeFromJavaExecutable(path string) string {
	path = strings.TrimSpace(path)
	if path == "" {
		return ""
	}
	clean := resolveCanonicalPath(path)
	binDir := filepath.Dir(clean)
	if !strings.EqualFold(filepath.Base(binDir), "bin") {
		return ""
	}
	home := filepath.Dir(binDir)
	if home == "." || home == string(filepath.Separator) || home == filepath.VolumeName(home)+string(filepath.Separator) {
		return ""
	}
	return filepath.Clean(home)
}

// isManagedPath mirrors the managed-directory check, also resolving symlinked
// roots on platforms such as macOS where temp directories are symlinks.
func isManagedPath(rt *core.Runtime, path string) bool {
	if rt == nil || strings.TrimSpace(rt.Paths.ManagedDir) == "" || strings.TrimSpace(path) == "" {
		return false
	}
	if core.IsWithin(rt.Paths.ManagedDir, path) {
		return true
	}
	return core.IsWithin(resolveCanonicalPath(rt.Paths.ManagedDir), resolveCanonicalPath(path))
}

func selectedJDKHome(rt *core.Runtime) string {
	if rt == nil {
		return ""
	}
	sel, ok := rt.Selected(providerID)
	if !ok {
		return ""
	}
	if path := strings.TrimSpace(sel.Path); path != "" {
		return path
	}
	if sel.Activation != nil {
		if home := strings.TrimSpace(sel.Activation.Env["JAVA_HOME"]); home != "" {
			return home
		}
	}
	return ""
}

// lookPathTool resolves a tool via the injected executor, trying common
// Windows script suffixes when the plain lookup fails.
func lookPathTool(rt *core.Runtime, name string) string {
	if rt == nil || rt.Exec == nil || strings.TrimSpace(name) == "" {
		return ""
	}
	if path, err := rt.LookPath(name); err == nil && strings.TrimSpace(path) != "" {
		return strings.TrimSpace(path)
	}
	if goosOf(rt) == "windows" {
		for _, ext := range []string{".exe", ".cmd", ".bat"} {
			if path, err := rt.LookPath(name + ext); err == nil && strings.TrimSpace(path) != "" {
				return strings.TrimSpace(path)
			}
		}
	}
	return ""
}

// prependJDKEnv returns a copy of base with jdkHome/bin prepended to PATH and
// JAVA_HOME set to jdkHome. Existing PATH and JAVA_HOME keys are replaced in
// place, preserving Windows key casing.
func prependJDKEnv(base []string, goos, jdkHome string) []string {
	env := append([]string(nil), base...)
	jdkHome = strings.TrimSpace(jdkHome)
	if jdkHome == "" {
		return env
	}
	binDir := filepath.Join(jdkHome, "bin")
	sep := string(os.PathListSeparator)
	windows := strings.EqualFold(goos, "windows")
	match := func(key, want string) bool {
		if windows {
			return strings.EqualFold(key, want)
		}
		return key == want
	}
	pathIndex := -1
	pathKey := "PATH"
	javaHomeIndex := -1
	javaHomeKey := "JAVA_HOME"
	for i, kv := range env {
		key, _, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		if match(key, "PATH") {
			pathIndex = i
			pathKey = key
		}
		if match(key, "JAVA_HOME") {
			javaHomeIndex = i
			javaHomeKey = key
		}
	}
	newPath := binDir
	if pathIndex >= 0 {
		_, oldValue, _ := strings.Cut(env[pathIndex], "=")
		if strings.TrimSpace(oldValue) != "" {
			newPath = binDir + sep + oldValue
		}
		env[pathIndex] = pathKey + "=" + newPath
	} else {
		env = append(env, "PATH="+newPath)
	}
	if javaHomeIndex >= 0 {
		env[javaHomeIndex] = javaHomeKey + "=" + jdkHome
	} else {
		env = append(env, "JAVA_HOME="+jdkHome)
	}
	return env
}

func envWithJDK(rt *core.Runtime, jdkHome string) []string {
	base := rt.BaseEnv()
	if strings.TrimSpace(jdkHome) == "" {
		return base
	}
	return prependJDKEnv(base, goosOf(rt), jdkHome)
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

func formatBool(v bool) string {
	return strconv.FormatBool(v)
}

// Lookup helpers used by diagnostics and version resolution.

var javaVersionQuotedRe = regexp.MustCompile(`version\s+"([^"]+)"`)
var javaVersionOpenJDKRe = regexp.MustCompile(`(?i)openjdk\s+([0-9][^\s]*)`)

// parseJavaVersionOutput extracts a version from `java -version` output.
func parseJavaVersionOutput(output string) (version, raw string, ok bool) {
	raw = firstNonEmptyLine(output)
	if m := javaVersionQuotedRe.FindStringSubmatch(output); len(m) == 2 {
		if v := normalizeVersion(m[1]); v != "" {
			return v, raw, true
		}
	}
	if m := javaVersionOpenJDKRe.FindStringSubmatch(output); len(m) == 2 {
		if v := normalizeVersion(m[1]); v != "" {
			return v, raw, true
		}
	}
	return "", raw, false
}

// runJavaVersion executes `<home>/bin/java -version` with a 5s timeout and
// parses the combined stderr/stdout even when the command exits non-zero.
func runJavaVersion(ctx context.Context, rt *core.Runtime, goos, home string) (version, raw string, ok bool) {
	if rt == nil || rt.Exec == nil || strings.TrimSpace(home) == "" {
		return "", "", false
	}
	res, _ := rt.Exec.Run(ctx, core.ExecRequest{
		Command: javaExecutableFor(goos, home),
		Args:    []string{"-version"},
		Timeout: probeTimeout,
	})
	version, raw, ok = parseJavaVersionOutput(combineOutput(res.Stdout, res.Stderr))
	if !ok {
		return "", raw, false
	}
	return version, raw, true
}
