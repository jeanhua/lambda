package node

import (
	"context"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/jeanhua/lambda/internal/config"
	"github.com/jeanhua/lambda/internal/core"
)

const pnpmVersionProbeTimeout = 4 * time.Second

// pnpmConfigDir resolves pnpm's global configuration directory using the same
// rules as pnpm itself: PNPM_CONFIG_HOME overrides XDG_CONFIG_HOME and the
// platform defaults on every platform.
func pnpmConfigDir(rt *core.Runtime) string {
	if rt == nil {
		return ""
	}
	if pnpmHome := strings.TrimSpace(rt.Getenv("PNPM_CONFIG_HOME")); pnpmHome != "" {
		if normalizeGOOS(rt.GOOS) == "windows" {
			pnpmHome = expandWindowsEnvValue(rt, pnpmHome)
		}
		if pnpmHome = strings.TrimSpace(pnpmHome); pnpmHome != "" {
			return pnpmHome
		}
	}
	if xdg := strings.TrimSpace(rt.Getenv("XDG_CONFIG_HOME")); xdg != "" {
		return filepath.Join(xdg, "pnpm")
	}
	switch normalizeGOOS(rt.GOOS) {
	case "windows":
		if base := localAppDataDir(rt); base != "" {
			return filepath.Join(base, "pnpm", "config")
		}
	case "darwin":
		if home := strings.TrimSpace(rt.Paths.Home); home != "" {
			return filepath.Join(home, "Library", "Preferences", "pnpm")
		}
	default:
		if home := strings.TrimSpace(rt.Paths.Home); home != "" {
			return filepath.Join(home, ".config", "pnpm")
		}
	}
	return ""
}

func isWindowsEnvName(name string) bool {
	if name == "" || strings.HasPrefix(name, " ") || strings.HasSuffix(name, " ") {
		return false
	}
	for _, r := range name {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case r == '_' || r == '.' || r == '(' || r == ')' || r == ' ' || r == '-':
		default:
			return false
		}
	}
	return true
}

func lookupRuntimeEnv(rt *core.Runtime, name string) (string, bool) {
	if rt == nil {
		return "", false
	}
	for k, v := range rt.Overrides() {
		if strings.EqualFold(k, name) {
			return v, true
		}
	}
	if v := rt.Getenv(name); v != "" {
		return v, true
	}
	if upper := strings.ToUpper(name); upper != name {
		if v := rt.Getenv(upper); v != "" {
			return v, true
		}
	}
	return "", false
}

func hasWindowsEnvPlaceholder(value string) bool {
	for i := 0; i < len(value); {
		if value[i] != '%' {
			i++
			continue
		}
		rel := strings.IndexByte(value[i+1:], '%')
		if rel < 0 {
			return false
		}
		end := i + 1 + rel
		if isWindowsEnvName(value[i+1 : end]) {
			return true
		}
		i++
	}
	return false
}

// expandWindowsEnvValue expands %NAME% references the way Windows tools such
// as pnpm do for directory environment variables. Unresolved references fall
// back to an empty result so callers can use the platform default.
func expandWindowsEnvValue(rt *core.Runtime, value string) string {
	for pass := 0; pass < 16; pass++ {
		var b strings.Builder
		changed := false
		for i := 0; i < len(value); {
			if value[i] != '%' {
				b.WriteByte(value[i])
				i++
				continue
			}
			rel := strings.IndexByte(value[i+1:], '%')
			if rel < 0 {
				b.WriteString(value[i:])
				break
			}
			end := i + 1 + rel
			name := value[i+1 : end]
			if !isWindowsEnvName(name) {
				b.WriteByte('%')
				i++
				continue
			}
			if replacement, ok := lookupRuntimeEnv(rt, name); ok {
				b.WriteString(replacement)
				changed = true
			} else {
				b.WriteString(value[i : end+1])
			}
			i = end + 1
		}
		next := b.String()
		if !changed || next == value {
			if hasWindowsEnvPlaceholder(next) {
				return ""
			}
			return next
		}
		value = next
	}
	if hasWindowsEnvPlaceholder(value) {
		return ""
	}
	return value
}

func parseMajorVersion(output string) int {
	for _, line := range strings.Split(output, "\n") {
		v := strings.TrimSpace(line)
		v = strings.TrimPrefix(strings.TrimPrefix(v, "v"), "V")
		end := 0
		for end < len(v) && v[end] >= '0' && v[end] <= '9' {
			end++
		}
		if end == 0 {
			continue
		}
		if major, err := strconv.Atoi(v[:end]); err == nil {
			return major
		}
	}
	return 0
}

// probePNPMMajor asks the installed pnpm for its version. It is only used when
// no pnpm config file exists yet, to choose between legacy `rc` (<=10) and the
// modern auth.ini layout. Probe failures fall back to the modern layout.
func probePNPMMajor(ctx context.Context, rt *core.Runtime) int {
	if rt == nil || rt.Exec == nil || ctx.Err() != nil {
		return 0
	}
	command, err := lookPathTool(rt, "pnpm")
	if err != nil || strings.TrimSpace(command) == "" {
		return 0
	}
	probeCtx, cancel := context.WithTimeout(ctx, pnpmVersionProbeTimeout)
	defer cancel()
	res, runErr := rt.Exec.Run(probeCtx, core.ExecRequest{
		Command: command,
		Args:    []string{"--version"},
		Timeout: pnpmVersionProbeTimeout,
	})
	if runErr != nil && strings.TrimSpace(res.Stdout) == "" {
		return 0
	}
	return parseMajorVersion(res.Stdout)
}

// ConfigTargets exposes the user-level npmrc and pnpm global registry targets.
// Both configurations are shared by managed and system Node.js installations.
func (p *Provider) ConfigTargets(ctx context.Context, rt *core.Runtime) ([]*config.Target, error) {
	if rt == nil {
		return nil, fmt.Errorf("缺少运行时")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	npmrcPath := strings.TrimSpace(rt.Getenv("NPM_CONFIG_USERCONFIG"))
	if npmrcPath == "" {
		npmrcPath = filepath.Join(rt.Paths.Home, ".npmrc")
	}
	targets := []*config.Target{config.NewNPMTarget(npmrcPath, rt.HTTP)}
	if dir := pnpmConfigDir(rt); dir != "" {
		major := 0
		if !config.PNPMConfigFilesExist(dir) {
			major = probePNPMMajor(ctx, rt)
		}
		pnpmPath := config.ChoosePNPMConfigFileForMajor(dir, major)
		targets = append(targets, config.NewPNPMTarget(pnpmPath, rt.HTTP))
	}
	return targets, nil
}
