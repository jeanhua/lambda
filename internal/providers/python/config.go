package python

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/jeanhua/lambda/internal/config"
	"github.com/jeanhua/lambda/internal/core"
)

func isNullDevicePath(value string) bool {
	v := strings.TrimSpace(value)
	if v == "" {
		return false
	}
	if v == os.DevNull || strings.EqualFold(v, os.DevNull) {
		return true
	}
	return strings.EqualFold(v, "/dev/null") || strings.EqualFold(v, "nul")
}

// pipConfigPath resolves pip's user-level configuration file:
//   - PIP_CONFIG_FILE overrides everything (a null device disables config);
//   - Windows uses %APPDATA%\pip\pip.ini;
//   - Unix uses $XDG_CONFIG_HOME/pip/pip.conf, then ~/.config/pip/pip.conf,
//     falling back to the legacy ~/.pip/pip.conf when it already exists.
func pipConfigPath(rt *core.Runtime) (path string, disabled bool) {
	if rt == nil {
		return "", false
	}
	if override := strings.TrimSpace(rt.Getenv("PIP_CONFIG_FILE")); override != "" {
		if isNullDevicePath(override) {
			return "", true
		}
		return cleanAbs(override), false
	}
	goos := effectiveGOOS(rt)
	home := strings.TrimSpace(rt.Paths.Home)
	if isWindows(goos) {
		base := strings.TrimSpace(rt.Getenv("APPDATA"))
		if base == "" {
			base = strings.TrimSpace(rt.Getenv("AppData"))
		}
		if base == "" && home != "" {
			base = filepath.Join(home, "AppData", "Roaming")
		}
		if base == "" {
			return "", false
		}
		return filepath.Join(base, "pip", "pip.ini"), false
	}
	if xdg := strings.TrimSpace(rt.Getenv("XDG_CONFIG_HOME")); xdg != "" {
		return filepath.Join(xdg, "pip", "pip.conf"), false
	}
	if home == "" {
		return "", false
	}
	modern := filepath.Join(home, ".config", "pip", "pip.conf")
	legacy := filepath.Join(home, ".pip", "pip.conf")
	if isRegularFile(modern) || !isRegularFile(legacy) {
		return modern, false
	}
	return legacy, false
}

// ConfigTargets implements core.ConfigSource and exposes the user-level pip
// mirror configuration even when Python is not installed.
func (p *Provider) ConfigTargets(ctx context.Context, rt *core.Runtime) ([]*config.Target, error) {
	if rt == nil {
		return nil, fmt.Errorf("缺少运行时")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	path, disabled := pipConfigPath(rt)
	if disabled {
		return nil, nil
	}
	if path == "" {
		return nil, fmt.Errorf("无法确定 pip 配置文件路径：HOME 与 APPDATA 均未设置")
	}
	return []*config.Target{config.NewPipTarget(path, rt.HTTP)}, nil
}
