package uv

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
)

func uvCacheDir(rt *core.Runtime) string {
	if rt == nil {
		return ""
	}
	if v := strings.TrimSpace(rt.Getenv("UV_CACHE_DIR")); v != "" {
		return cleanAbs(v)
	}
	goos := effectiveGOOS(rt)
	home := strings.TrimSpace(rt.Paths.Home)
	if isWindows(goos) {
		local := strings.TrimSpace(rt.Getenv("LOCALAPPDATA"))
		if local == "" {
			local = strings.TrimSpace(rt.Getenv("LocalAppData"))
		}
		if local == "" && home != "" {
			local = filepath.Join(home, "AppData", "Local")
		}
		if local == "" {
			return ""
		}
		return filepath.Join(cleanAbs(local), "uv", "cache")
	}
	if cache := strings.TrimSpace(rt.Getenv("XDG_CACHE_HOME")); cache != "" {
		return filepath.Join(cleanAbs(cache), "uv")
	}
	if home == "" {
		return ""
	}
	return filepath.Join(cleanAbs(home), ".cache", "uv")
}

func uvCacheLocation(rt *core.Runtime) domain.StorageLocation {
	path := uvCacheDir(rt)
	exists := false
	if strings.TrimSpace(path) != "" {
		_, statErr := os.Stat(path)
		exists = statErr == nil
	}
	return domain.StorageLocation{
		ID:           core.LocationID(providerID, "cache", core.CanonicalPath(path)),
		Provider:     providerID,
		Kind:         "cache",
		Name:         "uv 缓存",
		Description:  "uv 下载的 wheel、元数据与构建缓存（可通过 UV_CACHE_DIR 配置）；清理后下次安装会重新下载，也可迁移到其他目录。",
		Path:         path,
		Cleanable:    true,
		Relocatable:  true,
		RelocateKind: "env:UV_CACHE_DIR",
		Risk:         "low",
		Exists:       exists,
	}
}

// StorageLocations reports the uv cache directory. Sizes and existence are
// measured by the engine's storage scanner.
func (p *Provider) StorageLocations(ctx context.Context, rt *core.Runtime) ([]domain.StorageLocation, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if rt == nil {
		return nil, errNoRuntime
	}
	loc := uvCacheLocation(rt)
	if strings.TrimSpace(loc.Path) == "" {
		return nil, fmt.Errorf("无法确定 uv 缓存目录：HOME 与 LOCALAPPDATA 均未设置")
	}
	return []domain.StorageLocation{loc}, nil
}
