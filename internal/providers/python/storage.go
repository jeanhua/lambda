package python

import (
	"context"
	"os"
	"path/filepath"
	"strings"

	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
)

// pipCacheLocation describes pip's cache directory, honoring PIP_CACHE_DIR.
func pipCacheLocation(rt *core.Runtime) domain.StorageLocation {
	path := pipCacheDir(rt)
	_, statErr := os.Stat(path)
	return domain.StorageLocation{
		ID:           core.LocationID(providerID, "cache", core.CanonicalPath(path)),
		Provider:     providerID,
		Kind:         "cache",
		Name:         "pip 缓存",
		Description:  "pip 下载的 wheel 与 HTTP 缓存（可通过 PIP_CACHE_DIR 配置）；清理后下次安装会重新下载，也可迁移到其他目录。",
		Path:         path,
		Cleanable:    true,
		Relocatable:  true,
		RelocateKind: "env:PIP_CACHE_DIR",
		Risk:         "low",
		Exists:       statErr == nil,
	}
}

// StorageLocations reports the pip cache directory. Sizes and existence are
// measured by the engine's storage scanner.
func (p *Provider) StorageLocations(ctx context.Context, rt *core.Runtime) ([]domain.StorageLocation, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if rt == nil {
		return nil, errNoRuntime
	}
	return []domain.StorageLocation{pipCacheLocation(rt)}, nil
}

func pipCacheDir(rt *core.Runtime) string {
	if v := strings.TrimSpace(rt.Getenv("PIP_CACHE_DIR")); v != "" {
		return cleanAbs(v)
	}
	goos := effectiveGOOS(rt)
	home := strings.TrimSpace(rt.Paths.Home)
	switch goos {
	case "windows":
		local := strings.TrimSpace(rt.Getenv("LOCALAPPDATA"))
		if local == "" {
			local = strings.TrimSpace(rt.Getenv("LocalAppData"))
		}
		if local == "" && home != "" {
			local = filepath.Join(home, "AppData", "Local")
		}
		return filepath.Join(local, "pip", "Cache")
	case "darwin":
		return filepath.Join(home, "Library", "Caches", "pip")
	default:
		cache := strings.TrimSpace(rt.Getenv("XDG_CACHE_HOME"))
		if cache == "" {
			cache = filepath.Join(home, ".cache")
		}
		return filepath.Join(cache, "pip")
	}
}
