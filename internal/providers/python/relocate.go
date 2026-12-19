package python

import (
	"context"
	"fmt"
	"strings"

	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
)

var _ core.RelocationResolver = (*Provider)(nil)

// ResolveRelocation resolves pip's cache directory for relocation from the
// toolchain detail card key (pipCache) or PIP_CACHE_DIR.
func (p *Provider) ResolveRelocation(ctx context.Context, rt *core.Runtime, key string) (domain.StorageLocation, bool, error) {
	if err := ctx.Err(); err != nil {
		return domain.StorageLocation{}, false, err
	}
	if rt == nil {
		return domain.StorageLocation{}, false, fmt.Errorf("缺少运行时")
	}
	switch strings.ToLower(strings.TrimSpace(key)) {
	case "pipcache", "pip.cache", "pip_cache_dir", "pipcachedir":
		return pipCacheLocation(rt), true, nil
	default:
		return domain.StorageLocation{}, false, nil
	}
}
