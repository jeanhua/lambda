// Package flutter implements the Flutter / Dart toolchain provider for Lambda.
//
// It detects Flutter SDK installations (which bundle the Dart SDK and pub),
// lists and installs official Flutter releases, manages pub mirrors and the
// pub cache, manages globally activated pub packages, and diagnoses common
// Flutter environment issues.
package flutter

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
)

const (
	providerID   = domain.ProviderFlutter
	providerName = "Flutter / Dart"

	managedSubdir   = "flutter"
	downloadsSubdir = "flutter"

	sourceManaged     = "managed"
	sourcePath        = "path"
	sourceFlutterRoot = "FLUTTER_ROOT"
	sourceCustom      = "custom"
	sourceSystem      = "system"

	unknownVersion = "未知"

	// DefaultReleasesBase is the official Flutter release storage endpoint.
	DefaultReleasesBase = "https://storage.googleapis.com/flutter_infra_release/releases"
)

// Provider implements every optional provider interface for Flutter.
type Provider struct {
	ReleasesBaseURL string
}

// New returns the Flutter provider using the official release storage.
func New() core.Provider {
	return &Provider{ReleasesBaseURL: DefaultReleasesBase}
}

// NewWithBase returns a Flutter provider that reads release metadata from a
// custom base URL (for example a mirror or an httptest server).
func NewWithBase(base string) *Provider {
	return &Provider{ReleasesBaseURL: strings.TrimSpace(base)}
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

// Info describes the provider to the CLI and GUI.
func (p *Provider) Info() domain.ProviderInfo {
	return domain.ProviderInfo{
		ID:          providerID,
		Name:        providerName,
		Description: "管理 Flutter SDK 与内置 Dart SDK/pub 的检测、安装、升级、卸载、pub 镜像配置、pub 缓存清理、全局 pub 包与环境诊断。",
		Homepage:    "https://flutter.dev/",
		Category:    domain.CategoryToolchain,
		Ecosystem:   "flutter",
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

func normalizeGOOS(goos string) string {
	goos = strings.ToLower(strings.TrimSpace(goos))
	if goos == "" {
		goos = runtime.GOOS
	}
	return goos
}

func effectiveGOOS(rt *core.Runtime) string {
	if rt != nil && strings.TrimSpace(rt.GOOS) != "" {
		return normalizeGOOS(rt.GOOS)
	}
	return normalizeGOOS(runtime.GOOS)
}

func effectiveGOARCH(rt *core.Runtime) string {
	if rt != nil && strings.TrimSpace(rt.GOARCH) != "" {
		return strings.ToLower(strings.TrimSpace(rt.GOARCH))
	}
	return strings.ToLower(runtime.GOARCH)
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

func cleanAbs(p string) string {
	p = strings.TrimSpace(strings.Trim(p, `"`))
	if p == "" {
		return ""
	}
	if abs, err := filepath.Abs(p); err == nil {
		p = abs
	}
	return filepath.Clean(p)
}

func resolveCanonicalPath(p string) string {
	p = cleanAbs(p)
	if p == "" {
		return ""
	}
	if resolved, err := filepath.EvalSymlinks(p); err == nil {
		return filepath.Clean(resolved)
	}
	return p
}

func canonicalKey(p string) string {
	p = resolveCanonicalPath(p)
	if p == "" {
		return ""
	}
	return core.CanonicalPath(p)
}

func isRegularFile(p string) bool {
	if strings.TrimSpace(p) == "" {
		return false
	}
	info, err := os.Stat(p)
	return err == nil && !info.IsDir()
}

func dirExists(p string) bool {
	if strings.TrimSpace(p) == "" {
		return false
	}
	info, err := os.Stat(p)
	return err == nil && info.IsDir()
}

// flutterExecutableCandidates returns the Flutter launcher candidates for an
// SDK root on the given platform, in priority order.
func flutterExecutableCandidates(root, goos string) []string {
	if isWindows(goos) {
		return []string{
			filepath.Join(root, "bin", "flutter.bat"),
			filepath.Join(root, "bin", "flutter.cmd"),
			filepath.Join(root, "bin", "flutter.exe"),
			filepath.Join(root, "bin", "flutter"),
		}
	}
	return []string{
		filepath.Join(root, "bin", "flutter"),
		filepath.Join(root, "bin", "flutter.sh"),
	}
}

// flutterExecutablePath returns the conventional Flutter launcher path.
func flutterExecutablePath(root, goos string) string {
	if isWindows(goos) {
		return filepath.Join(root, "bin", "flutter.bat")
	}
	return filepath.Join(root, "bin", "flutter")
}

// findFlutterExecutable locates the Flutter launcher under root.
func findFlutterExecutable(root, goos string) string {
	for _, candidate := range flutterExecutableCandidates(root, goos) {
		if isRegularFile(candidate) {
			return candidate
		}
	}
	return ""
}

// isFlutterRoot reports whether root contains a Flutter launcher.
func isFlutterRoot(root, goos string) bool {
	return strings.TrimSpace(root) != "" && findFlutterExecutable(root, goos) != ""
}

// flutterBinDir returns the directory that must be added to PATH.
func flutterBinDir(root string) string {
	return filepath.Join(root, "bin")
}

func flutterActivation(root string) *domain.Activation {
	return &domain.Activation{
		PathDirs: []string{flutterBinDir(root)},
		Notes:    []string{"将 Flutter SDK 的 bin 目录加入 PATH，flutter、dart 与 pub（dart pub）随即可用。"},
	}
}

// rootFromFlutterExecutable derives the SDK root from a Flutter launcher.
func rootFromFlutterExecutable(exe string) string {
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

// dartExecutableCandidates returns the Dart CLI candidates for a Flutter SDK
// root, preferring the bundled Dart SDK binary over the wrapper script.
func dartExecutableCandidates(root, goos string) []string {
	sdkBin := filepath.Join(root, "bin", "cache", "dart-sdk", "bin")
	if isWindows(goos) {
		return []string{
			filepath.Join(sdkBin, "dart.exe"),
			filepath.Join(root, "bin", "dart.bat"),
			filepath.Join(root, "bin", "dart"),
		}
	}
	return []string{
		filepath.Join(sdkBin, "dart"),
		filepath.Join(root, "bin", "dart"),
	}
}

func findDartExecutable(root, goos string) string {
	for _, candidate := range dartExecutableCandidates(root, goos) {
		if isRegularFile(candidate) {
			return candidate
		}
	}
	return ""
}

func dartSDKDir(root string) string {
	return filepath.Join(root, "bin", "cache", "dart-sdk")
}

type flutterVersionInfo struct {
	Version     string
	RawVersion  string
	Channel     string
	DartVersion string
}

type flutterVersionJSON struct {
	FrameworkVersion string `json:"frameworkVersion"`
	Channel          string `json:"channel"`
	DartSDKVersion   string `json:"dartSdkVersion"`
}

// readFlutterVersion reads version metadata from SDK files without executing
// Flutter (which may write lock files or download artifacts on first run).
func readFlutterVersion(root string) (flutterVersionInfo, bool) {
	root = cleanAbs(root)
	if root == "" {
		return flutterVersionInfo{}, false
	}
	info := flutterVersionInfo{}
	// Newer Flutter SDKs write bin/cache/flutter.version.json.
	if b, err := os.ReadFile(filepath.Join(root, "bin", "cache", "flutter.version.json")); err == nil {
		var parsed flutterVersionJSON
		if json.Unmarshal(b, &parsed) == nil {
			info.DartVersion = NormalizeVersion(parsed.DartSDKVersion)
			info.Channel = strings.TrimSpace(parsed.Channel)
			raw := strings.TrimSpace(parsed.FrameworkVersion)
			v := NormalizeVersion(raw)
			if hasVersionShape(v) {
				info.Version = v
				info.RawVersion = raw
				if info.DartVersion == "" {
					info.DartVersion = readDartSDKVersion(root)
				}
				return info, true
			}
		}
	}
	if v := readDartSDKVersion(root); v != "" {
		info.DartVersion = v
	}
	// Older SDKs and extracted archives carry a plain `version` file.
	for _, name := range []string{filepath.Join(root, "version"), filepath.Join(root, "bin", "cache", "version")} {
		if b, err := os.ReadFile(name); err == nil {
			raw := firstNonEmptyLine(string(b))
			v := NormalizeVersion(raw)
			if hasVersionShape(v) {
				info.Version = v
				info.RawVersion = raw
				if info.DartVersion == "" {
					info.DartVersion = readDartSDKVersion(root)
				}
				return info, true
			}
		}
	}
	// Fall back to a version-shaped directory name (for example Lambda's
	// managed installs are named after the release version).
	if b := filepath.Base(root); b != "" {
		v := NormalizeVersion(b)
		if hasVersionShape(v) {
			info.Version = v
			info.RawVersion = b
			if info.DartVersion == "" {
				info.DartVersion = readDartSDKVersion(root)
			}
			return info, true
		}
	}
	if info.DartVersion != "" {
		return info, false
	}
	return flutterVersionInfo{}, false
}

// readDartSDKVersion reads the bundled Dart SDK version from
// bin/cache/dart-sdk/version or the Flutter version metadata.
func readDartSDKVersion(root string) string {
	root = cleanAbs(root)
	if root == "" {
		return ""
	}
	if b, err := os.ReadFile(filepath.Join(dartSDKDir(root), "version")); err == nil {
		if v := NormalizeVersion(firstNonEmptyLine(string(b))); hasVersionShape(v) {
			return v
		}
	}
	if b, err := os.ReadFile(filepath.Join(root, "bin", "cache", "flutter.version.json")); err == nil {
		var parsed flutterVersionJSON
		if json.Unmarshal(b, &parsed) == nil {
			if v := NormalizeVersion(parsed.DartSDKVersion); hasVersionShape(v) {
				return v
			}
		}
	}
	return ""
}

func hasVersionShape(v string) bool {
	if v == "" || v[0] < '0' || v[0] > '9' || !strings.Contains(v, ".") {
		return false
	}
	return ValidateVersion(v) == nil
}

func displayName(version string) string {
	if version == "" || version == unknownVersion {
		return "Flutter"
	}
	return "Flutter " + version
}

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

func lastNonEmptyLine(s string) string {
	lines := strings.Split(s, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if v := strings.TrimSpace(lines[i]); v != "" {
			return v
		}
	}
	return ""
}

func truncateText(s string, max int) string {
	s = strings.TrimSpace(s)
	if max <= 0 || len(s) <= max {
		return s
	}
	return s[:max] + "..."
}

func commandFailureDetail(res core.ExecResult) string {
	detail := firstNonEmpty(res.Stderr, res.Stdout)
	if detail == "" {
		return "无输出"
	}
	return truncateText(detail, 400)
}

func reportProgress(rep interface{ Progress(int, string) }, percent int, message string) {
	if rep != nil {
		rep.Progress(percent, message)
	}
}

func prependPathEnv(rt *core.Runtime, dir string, extra map[string]string) []string {
	base := rt.EffectiveEnv()
	sep := ":"
	if isWindows(effectiveGOOS(rt)) {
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
		if isWindows(effectiveGOOS(rt)) {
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

// isWithinPath reports whether path is inside root, also comparing resolved
// paths so symlinked or short-form roots (macOS /var -> /private/var, Windows
// 8.3 temp paths) still match detected installation paths.
func isWithinPath(root, path string) bool {
	if strings.TrimSpace(root) == "" || strings.TrimSpace(path) == "" {
		return false
	}
	if core.IsWithin(root, path) {
		return true
	}
	return core.IsWithin(resolveCanonicalPath(root), resolveCanonicalPath(path))
}

func isManagedFlutter(rt *core.Runtime, root string) bool {
	if rt == nil || strings.TrimSpace(rt.Paths.ManagedDir) == "" || strings.TrimSpace(root) == "" {
		return false
	}
	if !isWithinPath(rt.Paths.ManagedDir, root) {
		return false
	}
	return !core.SamePath(root, managedRoot(rt))
}

// lookPathTool resolves a tool on PATH. On Windows it also tries .bat/.cmd/.exe
// suffixes when the executor does not apply PATHEXT.
func lookPathTool(rt *core.Runtime, name string) string {
	if rt == nil || rt.Exec == nil {
		return ""
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return ""
	}
	p, err := rt.LookPath(name)
	if (err != nil || strings.TrimSpace(p) == "") && isWindows(effectiveGOOS(rt)) && !strings.Contains(name, ".") {
		suffixes := []string{".bat", ".cmd", ".exe"}
		if name == "flutter" {
			suffixes = []string{".bat", ".cmd", ".exe"}
		}
		for _, suffix := range suffixes {
			if found, e := rt.LookPath(name + suffix); e == nil && strings.TrimSpace(found) != "" {
				p, err = found, nil
				break
			}
		}
	}
	if err != nil {
		return ""
	}
	return cleanAbs(p)
}

func readSubdirNames(dir string) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() && !strings.HasPrefix(entry.Name(), ".") {
			names = append(names, entry.Name())
		}
	}
	return names
}

// resolveRuntimeError is returned when no Flutter runtime can be resolved.
func resolveRuntimeError() error {
	return &runtimeMissingError{}
}

type runtimeMissingError struct{}

func (*runtimeMissingError) Error() string { return "未找到 Flutter/Dart 运行时" }

// ctxErr returns ctx.Err() if the context is canceled.
func ctxErr(ctx context.Context) error {
	if ctx == nil {
		return nil
	}
	return ctx.Err()
}
