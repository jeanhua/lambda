package flutter

import (
	"context"
	"fmt"
	"strings"

	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
)

// ResolveRelocation resolves the pub cache directory from the toolchain
// detail card key (pubCache) or PUB_CACHE.
func (p *Provider) ResolveRelocation(ctx context.Context, rt *core.Runtime, key string) (domain.StorageLocation, bool, error) {
	if err := ctx.Err(); err != nil {
		return domain.StorageLocation{}, false, err
	}
	if rt == nil {
		return domain.StorageLocation{}, false, fmt.Errorf("缺少运行时")
	}
	switch strings.ToLower(strings.TrimSpace(key)) {
	case "pubcache", "pub.cache", "pub_cache", "pub_cache_dir", "pubcachedir":
		if pubCacheDir(rt) == "" {
			return domain.StorageLocation{}, false, fmt.Errorf("无法确定 pub 缓存目录：HOME 与 PUB_CACHE 均未设置")
		}
		return pubCacheLocation(rt), true, nil
	default:
		return domain.StorageLocation{}, false, nil
	}
}
