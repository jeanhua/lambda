package dotnet

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/jeanhua/lambda/internal/config"
	"github.com/jeanhua/lambda/internal/core"
)

// nugetConfigPath resolves the user-level NuGet.Config location:
// %APPDATA%\NuGet\NuGet.Config on Windows and ~/.nuget/NuGet/NuGet.Config
// on other platforms.
func nugetConfigPath(rt *core.Runtime) string {
	if rt == nil {
		return ""
	}
	home := strings.TrimSpace(rt.Paths.Home)
	if isWindows(effectiveGOOS(rt)) {
		base := strings.TrimSpace(rt.Getenv("APPDATA"))
		if base == "" {
			base = strings.TrimSpace(rt.Getenv("AppData"))
		}
		if base == "" && home != "" {
			base = filepath.Join(home, "AppData", "Roaming")
		}
		if base == "" {
			return ""
		}
		return filepath.Join(base, "NuGet", "NuGet.Config")
	}
	if home == "" {
		return ""
	}
	return filepath.Join(home, ".nuget", "NuGet", "NuGet.Config")
}

// ConfigTargets implements core.ConfigSource and exposes the user-level
// NuGet package source mirror configuration even when .NET is not installed.
func (p *Provider) ConfigTargets(ctx context.Context, rt *core.Runtime) ([]*config.Target, error) {
	if rt == nil {
		return nil, fmt.Errorf("缺少运行时")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	path := nugetConfigPath(rt)
	if path == "" {
		return nil, fmt.Errorf("无法确定 NuGet.Config 路径：HOME 与 APPDATA 均未设置")
	}
	return []*config.Target{config.NewNuGetTarget(path, rt.HTTP)}, nil
}
