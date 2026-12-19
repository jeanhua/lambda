package node

import (
	"context"
	"fmt"
	"strings"

	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
)

var _ core.RelocationResolver = (*Provider)(nil)

func probeNPMConfigDir(ctx context.Context, rt *core.Runtime, key string) (string, bool) {
	if rt == nil || ctx.Err() != nil {
		return "", false
	}
	nodeRt, err := resolveRuntime(ctx, rt)
	if err != nil {
		return "", false
	}
	res, err := runNPM(ctx, rt, nodeRt, nil, npmPrefixTimeout, "config", "get", key)
	if err != nil {
		return "", false
	}
	value := cleanConfigValue(lastNonEmptyLine(res.Stdout))
	if value == "" || strings.EqualFold(value, "undefined") {
		return "", false
	}
	return cleanAbs(value), true
}

// ResolveRelocation resolves npm's global prefix or cache directory from the
// detail card key (npmPrefix/npmCache) or the corresponding npmrc/env key.
func (p *Provider) ResolveRelocation(ctx context.Context, rt *core.Runtime, key string) (domain.StorageLocation, bool, error) {
	if err := ctx.Err(); err != nil {
		return domain.StorageLocation{}, false, err
	}
	if rt == nil {
		return domain.StorageLocation{}, false, fmt.Errorf("缺少运行时")
	}
	norm := strings.ToLower(strings.TrimSpace(key))
	switch norm {
	case "npmprefix", "npm.prefix", "npm_config_prefix", "prefix":
		path, ok := probeNPMConfigDir(ctx, rt, "prefix")
		if !ok || path == "" {
			return domain.StorageLocation{}, false, fmt.Errorf("无法确定 npm 全局安装目录（prefix），请确认 npm 可用")
		}
		loc := makeStorageLocation(rt, "tools", "npm 全局安装目录（prefix）",
			"npm install -g 安装的全局包与可执行文件目录；迁移后会更新 .npmrc 的 prefix 配置；如 PATH 中手动包含旧目录，请在迁移后同步更新。",
			path, false, true, "npm.prefix", "medium")
		return loc, true, nil
	case "npmcache", "npm.cache", "npm_config_cache", "cache":
		path, ok := probeNPMConfigDir(ctx, rt, "cache")
		if !ok || path == "" {
			path = defaultNPMPCache(rt)
		}
		if path == "" {
			return domain.StorageLocation{}, false, fmt.Errorf("无法确定 npm 缓存目录，请确认 npm 可用")
		}
		loc := makeStorageLocation(rt, "cache", "npm 缓存",
			"npm 下载的包与元数据缓存目录；迁移后会更新 .npmrc 的 cache 配置，清理后下次安装会重新下载，不影响已安装的全局包。",
			path, true, true, "npm.cache", "low")
		return loc, true, nil
	default:
		return domain.StorageLocation{}, false, nil
	}
}
