package flutter

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
)

// pubCacheDir resolves Dart pub's cache directory: PUB_CACHE wins, Windows
// defaults to %LOCALAPPDATA%\Pub\Cache and other platforms to ~/.pub-cache.
func pubCacheDir(rt *core.Runtime) string {
	if rt == nil {
		return ""
	}
	if v := strings.TrimSpace(strings.Trim(rt.Getenv("PUB_CACHE"), `"`)); v != "" {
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
		return filepath.Join(local, "Pub", "Cache")
	}
	if home == "" {
		return ""
	}
	return filepath.Join(home, ".pub-cache")
}

func pubCacheLocation(rt *core.Runtime) domain.StorageLocation {
	path := pubCacheDir(rt)
	_, statErr := os.Stat(path)
	return domain.StorageLocation{
		ID:           core.LocationID(providerID, "cache", core.CanonicalPath(path)),
		Provider:     providerID,
		Kind:         "cache",
		Name:         "pub 缓存",
		Description:  "pub 下载的依赖包与全局激活的包（可通过 PUB_CACHE 配置）；清理后下次安装会重新下载，已全局激活的命令需要重新激活。",
		Path:         path,
		Cleanable:    true,
		Relocatable:  true,
		RelocateKind: "env:PUB_CACHE",
		Risk:         "low",
		Exists:       path != "" && statErr == nil,
	}
}

// StorageLocations reports the pub cache directory. Sizes and existence are
// measured by the engine's storage scanner.
func (p *Provider) StorageLocations(ctx context.Context, rt *core.Runtime) ([]domain.StorageLocation, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if rt == nil {
		return nil, fmt.Errorf("缺少运行时")
	}
	if pubCacheDir(rt) == "" {
		return nil, fmt.Errorf("无法确定 pub 缓存目录：HOME 与 PUB_CACHE 均未设置")
	}
	return []domain.StorageLocation{pubCacheLocation(rt)}, nil
}
