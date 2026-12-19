package dotnet

import (
	"context"
	"fmt"
	"strings"

	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
)

var _ core.RelocationResolver = (*Provider)(nil)

// ResolveRelocation resolves NuGet package or HTTP cache directories for
// relocation from detail card keys or environment variable names.
func (p *Provider) ResolveRelocation(ctx context.Context, rt *core.Runtime, key string) (domain.StorageLocation, bool, error) {
	if err := ctx.Err(); err != nil {
		return domain.StorageLocation{}, false, err
	}
	if rt == nil {
		return domain.StorageLocation{}, false, fmt.Errorf("缺少运行时")
	}
	switch strings.ToLower(strings.TrimSpace(key)) {
	case "nugetpackages", "nuget.packages", "nuget_packages":
		loc, ok := nugetPackagesLocation(rt)
		if !ok {
			return domain.StorageLocation{}, false, fmt.Errorf("无法确定 NuGet 全局包缓存目录")
		}
		return loc, true, nil
	case "nugethttpcache", "nuget.cache", "nuget_http_cache_path":
		loc, ok := nugetHTTPCacheLocation(rt)
		if !ok {
			return domain.StorageLocation{}, false, fmt.Errorf("无法确定 NuGet HTTP 缓存目录")
		}
		return loc, true, nil
	default:
		return domain.StorageLocation{}, false, nil
	}
}
