package uv

import (
	"context"
	"fmt"
	"strings"

	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
)

// ResolveRelocation resolves uv's cache directory for relocation from the
// toolchain detail card key (uvCache) or UV_CACHE_DIR.
func (p *Provider) ResolveRelocation(ctx context.Context, rt *core.Runtime, key string) (domain.StorageLocation, bool, error) {
	if err := ctx.Err(); err != nil {
		return domain.StorageLocation{}, false, err
	}
	if rt == nil {
		return domain.StorageLocation{}, false, fmt.Errorf("缺少运行时")
	}
	switch strings.ToLower(strings.TrimSpace(key)) {
	case "uvcache", "uv.cache", "uv_cache_dir", "uvcachedir":
		if uvCacheDir(rt) == "" {
			return domain.StorageLocation{}, false, fmt.Errorf("无法确定 uv 缓存目录：HOME 与 LOCALAPPDATA 均未设置")
		}
		return uvCacheLocation(rt), true, nil
	default:
		return domain.StorageLocation{}, false, nil
	}
}
