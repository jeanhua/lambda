package uv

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
	if strings.EqualFold(v, os.DevNull) {
		return true
	}
	return strings.EqualFold(v, "/dev/null") || strings.EqualFold(v, "nul")
}

// uvConfigPath resolves uv's user-level configuration file:
//   - UV_CONFIG_FILE overrides everything (a null device disables config);
//   - Windows uses %APPDATA%\uv\uv.toml;
//   - Unix uses $XDG_CONFIG_HOME/uv/uv.toml, then ~/.config/uv/uv.toml.
func uvConfigPath(rt *core.Runtime) (path string, disabled bool) {
	if rt == nil {
		return "", false
	}
	if override := strings.TrimSpace(rt.Getenv("UV_CONFIG_FILE")); override != "" {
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
		return filepath.Join(cleanAbs(base), "uv", "uv.toml"), false
	}
	if xdg := strings.TrimSpace(rt.Getenv("XDG_CONFIG_HOME")); xdg != "" {
		return filepath.Join(cleanAbs(xdg), "uv", "uv.toml"), false
	}
	if home == "" {
		return "", false
	}
	return filepath.Join(cleanAbs(home), ".config", "uv", "uv.toml"), false
}

// ConfigTargets implements core.ConfigSource and exposes the user-level uv
// mirror configuration even when uv is not installed.
func (p *Provider) ConfigTargets(ctx context.Context, rt *core.Runtime) ([]*config.Target, error) {
	if rt == nil {
		return nil, fmt.Errorf("缺少运行时")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	path, disabled := uvConfigPath(rt)
	if disabled {
		return nil, nil
	}
	if path == "" {
		return nil, fmt.Errorf("无法确定 uv 配置文件路径：HOME 与 APPDATA 均未设置")
	}
	hooks := config.UVConfigHooks{Getenv: rt.Getenv}
	return []*config.Target{config.NewUVTarget(path, rt.HTTP, hooks)}, nil
}
