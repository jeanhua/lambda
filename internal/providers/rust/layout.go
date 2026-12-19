package rust

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
)

const (
	probeTimeout            = 6 * time.Second
	installTimeout          = 30 * time.Minute
	upgradeTimeout          = 30 * time.Minute
	uninstallTimeout        = 10 * time.Minute
	packageInstallTimeout   = 60 * time.Minute
	packageUninstallTimeout = 10 * time.Minute

	maxChecksumBytes = 64 << 10
	maxManifestBytes = 12 << 20

	rustupInitEstimatedBytes int64 = 9 << 20
	toolchainDiskEstimate    int64 = 1500 << 20
)

// hostTriple maps the host OS/architecture to the Rust target triple rustup
// uses in toolchain directory names.
func hostTriple(goos, goarch string) (string, error) {
	switch goos + "/" + goarch {
	case "windows/amd64":
		return "x86_64-pc-windows-msvc", nil
	case "windows/arm64":
		return "aarch64-pc-windows-msvc", nil
	case "linux/amd64":
		return "x86_64-unknown-linux-gnu", nil
	case "linux/arm64":
		return "aarch64-unknown-linux-gnu", nil
	case "darwin/amd64":
		return "x86_64-apple-darwin", nil
	case "darwin/arm64":
		return "aarch64-apple-darwin", nil
	default:
		return "", fmt.Errorf("不支持的平台：%s/%s（无法确定 Rust 宿主三元组）", goos, goarch)
	}
}

func exeName(base, goos string) string {
	if goos == "windows" {
		return base + ".exe"
	}
	return base
}

// findExecutable locates an executable inside dir. On Windows the .exe variant
// is preferred, and the extensionless name is accepted as a fallback so
// hand-crafted test layouts remain discoverable.
func findExecutable(dir, base, goos string) (string, bool) {
	names := []string{base, base + ".exe"}
	if goos == "windows" {
		names = []string{base + ".exe", base}
	}
	for _, name := range names {
		p := filepath.Join(dir, name)
		if info, err := os.Stat(p); err == nil && !info.IsDir() {
			return p, true
		}
	}
	return "", false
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

func managedRootFor(rt *core.Runtime) string {
	return filepath.Join(rt.Paths.ManagedDir, providerID)
}

func managedRustupHome(rt *core.Runtime) string {
	return filepath.Join(managedRootFor(rt), "rustup")
}

func managedCargoHome(rt *core.Runtime) string {
	return filepath.Join(managedRootFor(rt), "cargo")
}

func systemRustupHome(rt *core.Runtime) string {
	if v := strings.TrimSpace(rt.Getenv("RUSTUP_HOME")); v != "" {
		return v
	}
	return filepath.Join(rt.Paths.Home, ".rustup")
}

func systemCargoHome(rt *core.Runtime) string {
	if v := strings.TrimSpace(rt.Getenv("CARGO_HOME")); v != "" {
		return v
	}
	return filepath.Join(rt.Paths.Home, ".cargo")
}

// userCargoHome returns the user's own Cargo home from Lambda overrides or the
// process environment, ignoring any selected installation's Activation overlay.
func userCargoHome(rt *core.Runtime) string {
	defaultHome := filepath.Join(rt.Paths.Home, ".cargo")
	if overrides := rt.Overrides(); overrides != nil {
		if v, ok := overrides["CARGO_HOME"]; ok {
			if trimmed := strings.TrimSpace(v); trimmed != "" {
				return trimmed
			}
			return defaultHome
		}
	}
	for _, kv := range rt.BaseEnv() {
		key, val, ok := strings.Cut(kv, "=")
		if ok && strings.EqualFold(key, "CARGO_HOME") {
			if trimmed := strings.TrimSpace(val); trimmed != "" {
				return trimmed
			}
			return defaultHome
		}
	}
	return defaultHome
}

// targetCargoHome resolves the default Cargo home used for config and storage
// targets. A selected managed installation exports CARGO_HOME through its
// Activation env; that overlay must not hide the user's own default Cargo home.
func targetCargoHome(rt *core.Runtime) string {
	home := systemCargoHome(rt)
	if core.SamePath(home, managedCargoHome(rt)) {
		if user := userCargoHome(rt); !core.SamePath(user, managedCargoHome(rt)) {
			return user
		}
	}
	return home
}

// userRustupHome returns the user's own Rustup home from Lambda overrides or
// the process environment, ignoring any selected installation's overlay.
func userRustupHome(rt *core.Runtime) string {
	defaultHome := filepath.Join(rt.Paths.Home, ".rustup")
	if overrides := rt.Overrides(); overrides != nil {
		if v, ok := overrides["RUSTUP_HOME"]; ok {
			if trimmed := strings.TrimSpace(v); trimmed != "" {
				return trimmed
			}
			return defaultHome
		}
	}
	for _, kv := range rt.BaseEnv() {
		key, val, ok := strings.Cut(kv, "=")
		if ok && strings.EqualFold(key, "RUSTUP_HOME") {
			if trimmed := strings.TrimSpace(val); trimmed != "" {
				return trimmed
			}
			return defaultHome
		}
	}
	return defaultHome
}

// targetRustupHome resolves the default Rustup home used for config and
// storage targets, ignoring a selected managed installation's env overlay.
func targetRustupHome(rt *core.Runtime) string {
	home := systemRustupHome(rt)
	if core.SamePath(home, managedRustupHome(rt)) {
		if user := userRustupHome(rt); !core.SamePath(user, managedRustupHome(rt)) {
			return user
		}
	}
	return home
}

// mergeEnvOverlay returns the process environment with extra entries overlaid,
// replacing case-insensitive duplicates so Windows variables do not appear twice.
func mergeEnvOverlay(rt *core.Runtime, extra map[string]string) []string {
	if len(extra) == 0 {
		return nil
	}
	base := rt.BaseEnv()
	filtered := make([]string, 0, len(base)+len(extra))
	for _, kv := range base {
		key, _, _ := strings.Cut(kv, "=")
		skip := false
		for k := range extra {
			if strings.EqualFold(key, k) {
				skip = true
				break
			}
		}
		if !skip {
			filtered = append(filtered, kv)
		}
	}
	return core.MergeEnv(filtered, extra)
}

// rustupCommandEnv builds the environment for rustup-init and rustup commands.
// It only overrides RUSTUP_HOME/CARGO_HOME and drops any inherited
// RUSTUP_TOOLCHAIN so the command targets the requested toolchain/channel.
func rustupCommandEnv(rt *core.Runtime, rustupHome, cargoHome string) []string {
	base := rt.BaseEnv()
	filtered := make([]string, 0, len(base)+2)
	for _, kv := range base {
		key, _, _ := strings.Cut(kv, "=")
		if strings.EqualFold(key, "RUSTUP_TOOLCHAIN") ||
			strings.EqualFold(key, "RUSTUP_HOME") ||
			strings.EqualFold(key, "CARGO_HOME") {
			continue
		}
		filtered = append(filtered, kv)
	}
	return core.MergeEnv(filtered, map[string]string{
		"RUSTUP_HOME": rustupHome,
		"CARGO_HOME":  cargoHome,
	})
}

var (
	nightlyToolchainRe = regexp.MustCompile(`^nightly-(\d{4})-(\d{2})-(\d{2})$`)
	versionToolchainRe = regexp.MustCompile(`^(\d+)\.(\d+)(?:\.(\d+))?$`)
)

// normalizeToolchainArg validates and normalizes a user supplied toolchain
// argument. Empty, "latest" and "lts" resolve to "stable".
func normalizeToolchainArg(raw string) (string, error) {
	arg := strings.ToLower(strings.TrimSpace(raw))
	switch arg {
	case "", "latest", "lts":
		return "stable", nil
	case "stable", "beta", "nightly":
		return arg, nil
	}
	if m := nightlyToolchainRe.FindStringSubmatch(arg); m != nil {
		if _, err := time.Parse("2006-01-02", m[1]+"-"+m[2]+"-"+m[3]); err != nil {
			return "", fmt.Errorf("无效的 nightly 日期 %q：请使用有效的 nightly-YYYY-MM-DD 日期", raw)
		}
		return arg, nil
	}
	if versionToolchainRe.MatchString(arg) {
		return arg, nil
	}
	return "", fmt.Errorf("无效的 Rust 工具链版本 %q；支持 stable、beta、nightly、nightly-YYYY-MM-DD、X.Y 或 X.Y.Z", raw)
}

// canonicalToolchainVersion converts a two-part X.Y version to X.Y.0 because
// rustup resolves partial versions to their full release before naming the
// toolchain directory.
func canonicalToolchainVersion(arg string) string {
	if m := versionToolchainRe.FindStringSubmatch(arg); m != nil && m[3] == "" {
		return m[1] + "." + m[2] + ".0"
	}
	return arg
}

func toolchainDirName(arg, triple string) string {
	return canonicalToolchainVersion(arg) + "-" + triple
}

var (
	exactChannelRe  = regexp.MustCompile(`^(stable|beta|nightly)$`)
	datedChannelRe  = regexp.MustCompile(`^(stable|beta|nightly)-(\d{4})-(\d{2})-(\d{2})$`)
	channelPrefixRe = regexp.MustCompile(`^(nightly-\d{4}-\d{2}-\d{2}|stable|beta|nightly)-`)
)

func isUpgradableChannel(channel string) bool {
	channel = strings.TrimSpace(channel)
	if exactChannelRe.MatchString(channel) {
		return true
	}
	if m := datedChannelRe.FindStringSubmatch(channel); m != nil {
		_, err := time.Parse("2006-01-02", m[2]+"-"+m[3]+"-"+m[4])
		return err == nil
	}
	return false
}

// channelFromDirName extracts the rustup channel from a toolchain directory
// name such as "stable-x86_64-pc-windows-msvc". When the directory belongs to
// another host triple, a conservative prefix match is used as a fallback.
func channelFromDirName(dirName, triple string) string {
	dirName = strings.TrimSpace(dirName)
	if dirName == "" {
		return ""
	}
	if triple != "" && strings.HasSuffix(dirName, "-"+triple) {
		return strings.TrimSuffix(dirName, "-"+triple)
	}
	if m := channelPrefixRe.FindStringSubmatch(dirName); len(m) == 2 {
		rest := dirName[len(m[0]):]
		if rest != "" && strings.Contains(rest, "-") {
			return m[1]
		}
	}
	return ""
}

func readDefaultToolchain(settingsPath string) string {
	data, err := os.ReadFile(settingsPath)
	if err != nil {
		return ""
	}
	return parseDefaultToolchain(string(data))
}

// parseDefaultToolchain performs a minimal parse of rustup's settings.toml to
// find the top-level default_toolchain value.
func parseDefaultToolchain(content string) string {
	for _, raw := range strings.Split(content, "\n") {
		line := strings.TrimSpace(strings.TrimSuffix(raw, "\r"))
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "[") {
			continue
		}
		key, val, ok := strings.Cut(line, "=")
		if !ok || strings.TrimSpace(key) != "default_toolchain" {
			continue
		}
		val = strings.TrimSpace(val)
		if val == "" {
			continue
		}
		if val[0] == '"' {
			if end := strings.IndexByte(val[1:], '"'); end >= 0 {
				return val[1 : 1+end]
			}
		}
		if val[0] == '\'' {
			if end := strings.IndexByte(val[1:], '\''); end >= 0 {
				return val[1 : 1+end]
			}
		}
		if idx := strings.IndexAny(val, " \t#"); idx >= 0 {
			val = val[:idx]
		}
		if val = strings.TrimSpace(val); val != "" {
			return val
		}
	}
	return ""
}

var (
	crateNameRe        = regexp.MustCompile(`^[A-Za-z0-9_.][A-Za-z0-9_.-]*$`)
	toolchainDirNameRe = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)
)

func validateCrateName(name string) error {
	if name == "" || name == "." || name == ".." || !crateNameRe.MatchString(name) {
		return fmt.Errorf("无效的 Crate 名称 %q", name)
	}
	return nil
}

func validateToolchainDirName(name string) error {
	if name == "" || name == "." || name == ".." || strings.HasPrefix(name, "-") || !toolchainDirNameRe.MatchString(name) {
		return fmt.Errorf("无效的工具链目录名称 %q", name)
	}
	return nil
}

// parseSHA256Checksum extracts the first 64 hex character digest from a
// checksum file (plain hex, "<hex>  <file>", or "SHA256 (<file>) = <hex>").
func parseSHA256Checksum(data []byte) (string, error) {
	text := strings.TrimSpace(string(data))
	if text == "" {
		return "", fmt.Errorf("校验和内容为空")
	}
	for _, field := range strings.Fields(text) {
		field = strings.TrimPrefix(field, "sha256:")
		if len(field) == 64 && isHexString(field) {
			return strings.ToLower(field), nil
		}
	}
	if len(text) >= 64 && isHexString(text[:64]) {
		return strings.ToLower(text[:64]), nil
	}
	return "", fmt.Errorf("无法解析 SHA-256 校验和")
}

func isHexString(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F') {
			continue
		}
		return false
	}
	return true
}

func installationDetail(inst *domain.Installation, key string) string {
	if inst == nil || inst.Details == nil {
		return ""
	}
	return strings.TrimSpace(inst.Details[key])
}

func installationLabel(inst domain.Installation) string {
	if strings.TrimSpace(inst.Name) != "" {
		return inst.Name
	}
	if strings.TrimSpace(inst.Path) != "" {
		return inst.Path
	}
	return inst.ID
}
