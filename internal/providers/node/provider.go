// Package node implements the Node.js / npm toolchain provider.
package node

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
)

const (
	providerID      = domain.ProviderNode
	providerName    = "Node.js / npm"
	defaultDistBase = "https://nodejs.org/dist/"
	nodeDisplayName = "Node.js"
)

// Provider implements every optional provider interface for Node.js.
type Provider struct {
	distBase string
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

// New returns the Node.js provider using the official distribution server.
func New() core.Provider {
	return &Provider{distBase: defaultDistBase}
}

// NewWithBase returns a Node.js provider that reads releases from a custom
// distribution base URL (for example a mirror or an httptest server).
func NewWithBase(base string) core.Provider {
	return newWithBase(base)
}

func newWithBase(base string) *Provider {
	return &Provider{distBase: base}
}

func (p *Provider) dist() string {
	base := strings.TrimSpace(p.distBase)
	if base == "" {
		base = defaultDistBase
	}
	if !strings.HasSuffix(base, "/") {
		base += "/"
	}
	return base
}

// Info describes the provider to the CLI and GUI.
func (p *Provider) Info() domain.ProviderInfo {
	return domain.ProviderInfo{
		ID:          providerID,
		Name:        providerName,
		Description: "管理 Node.js 运行时、npm 镜像配置、全局 npm 包与缓存目录。",
		Homepage:    "https://nodejs.org/",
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

func isWindows(goos string) bool {
	return normalizeGOOS(goos) == "windows"
}

// managedRoot is <ManagedDir>/node.
func managedRoot(rt *core.Runtime) string {
	return filepath.Join(rt.Paths.ManagedDir, providerID)
}

// nodeExecutable returns the node binary for a Node.js root directory.
func nodeExecutable(root, goos string) string {
	if isWindows(goos) {
		return filepath.Join(root, "node.exe")
	}
	return filepath.Join(root, "bin", "node")
}

// npmExecutable returns the npm binary belonging to a Node.js root directory.
func npmExecutable(root, goos string) string {
	if isWindows(goos) {
		return filepath.Join(root, "npm.cmd")
	}
	return filepath.Join(root, "bin", "npm")
}

// nodeBinDir returns the directory that must be prepended to PATH.
func nodeBinDir(root, goos string) string {
	if isWindows(goos) {
		return root
	}
	return filepath.Join(root, "bin")
}

// rootFromExecutable derives the installation root from a node executable. A
// trailing "bin" directory is stripped because Unix distributions place the
// binary in <root>/bin.
func rootFromExecutable(exe, goos string) string {
	dir := filepath.Clean(filepath.Dir(exe))
	base := filepath.Base(dir)
	binMatch := base == "bin"
	if isWindows(goos) {
		binMatch = strings.EqualFold(base, "bin")
	}
	if binMatch {
		return filepath.Dir(dir)
	}
	return dir
}

// globalModulesRoot returns the global node_modules directory for an npm prefix.
func globalModulesRoot(prefix, goos string) string {
	if isWindows(goos) {
		return filepath.Join(prefix, "node_modules")
	}
	return filepath.Join(prefix, "lib", "node_modules")
}

func activationFor(root, goos string) *domain.Activation {
	return &domain.Activation{PathDirs: []string{nodeBinDir(root, goos)}}
}

func pathExists(p string) bool {
	if strings.TrimSpace(p) == "" {
		return false
	}
	_, err := os.Stat(p)
	return err == nil
}

func isRegularFile(p string) bool {
	if strings.TrimSpace(p) == "" {
		return false
	}
	info, err := os.Stat(p)
	return err == nil && !info.IsDir()
}

func cleanAbs(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	if abs, err := filepath.Abs(p); err == nil {
		p = abs
	}
	return filepath.Clean(p)
}

func resolveExistingPath(p string) string {
	p = cleanAbs(p)
	if p == "" {
		return ""
	}
	if resolved, err := filepath.EvalSymlinks(p); err == nil {
		return filepath.Clean(resolved)
	}
	return p
}

func canonicalPathKey(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	return core.CanonicalPath(resolveExistingPath(p))
}

func pathListSeparator(goos string) string {
	if isWindows(goos) {
		return ";"
	}
	return ":"
}

func isPathKey(key, goos string) bool {
	if isWindows(goos) {
		return strings.EqualFold(key, "PATH")
	}
	return key == "PATH"
}

// prependPathEnv builds the process environment with dir prepended to PATH
// and extra overlaid on top. It uses core.MergeEnv so duplicate keys are
// replaced instead of appended.
func prependPathEnv(rt *core.Runtime, dir string, extra map[string]string) []string {
	base := rt.BaseEnv()
	key := "PATH"
	current := ""
	baseFound := false
	for _, kv := range base {
		k, v, ok := strings.Cut(kv, "=")
		if !ok || !isPathKey(k, rt.GOOS) {
			continue
		}
		key, current, baseFound = k, v, true
		break
	}
	for k, v := range extra {
		if isPathKey(k, rt.GOOS) {
			current = v
			if !baseFound {
				key = k
			}
		}
	}
	if d := strings.TrimSpace(dir); d != "" {
		sep := pathListSeparator(rt.GOOS)
		if current == "" {
			current = d
		} else {
			current = d + sep + current
		}
	}
	overlay := make(map[string]string, len(extra)+1)
	for k, v := range extra {
		if isPathKey(k, rt.GOOS) {
			continue
		}
		overlay[k] = v
	}
	overlay[key] = current
	return core.MergeEnv(base, overlay)
}

// lookPathTool resolves a tool on PATH. On Windows it also tries .cmd/.exe
// suffixes when the executor does not apply PATHEXT.
func lookPathTool(rt *core.Runtime, name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", fmt.Errorf("可执行文件名称为空")
	}
	path, err := rt.LookPath(name)
	if err != nil && isWindows(rt.GOOS) && !strings.Contains(name, ".") {
		for _, suffix := range []string{".cmd", ".exe"} {
			if p, e := rt.LookPath(name + suffix); e == nil && strings.TrimSpace(p) != "" {
				path, err = p, nil
				break
			}
		}
	}
	if err != nil || strings.TrimSpace(path) == "" {
		if err == nil {
			err = fmt.Errorf("未找到 %s", name)
		}
		return "", err
	}
	path = strings.TrimSpace(path)
	if abs, aerr := filepath.Abs(path); aerr == nil {
		path = abs
	}
	return filepath.Clean(path), nil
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

// cleanConfigValue normalizes a scalar printed by a tool. npm occasionally
// prints "undefined" or "null" for unset settings.
func cleanConfigValue(s string) string {
	v := strings.TrimSpace(s)
	switch strings.ToLower(v) {
	case "", "undefined", "null":
		return ""
	}
	return v
}

func commandFailureDetail(res core.ExecResult) string {
	detail := firstNonEmpty(res.Stderr, res.Stdout)
	if detail == "" {
		return "无输出"
	}
	if len(detail) > 400 {
		detail = detail[:400] + "..."
	}
	return detail
}

func truncateText(s string, max int) string {
	s = strings.TrimSpace(s)
	if max <= 0 || len(s) <= max {
		return s
	}
	return s[:max] + "..."
}
