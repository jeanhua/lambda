package java

import (
	"context"
	"fmt"
	"strings"

	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
)

var _ core.RelocationResolver = (*Provider)(nil)

// ResolveRelocation resolves the effective Maven local repository for
// relocation from the toolchain detail card key (mavenRepository) or
// maven.repository.
func (p *Provider) ResolveRelocation(ctx context.Context, rt *core.Runtime, key string) (domain.StorageLocation, bool, error) {
	if err := ctx.Err(); err != nil {
		return domain.StorageLocation{}, false, err
	}
	if rt == nil {
		return domain.StorageLocation{}, false, fmt.Errorf("缺少运行时")
	}
	switch strings.ToLower(strings.TrimSpace(key)) {
	case "mavenrepository", "maven.repository", "maven_repository", "m2repository", "m2_repository", "localrepository":
		if _, err := effectiveMavenRepositoryDir(rt); err != nil {
			return domain.StorageLocation{}, false, fmt.Errorf("解析 Maven 本地仓库配置失败: %w", err)
		}
		return mavenRepositoryLocation(rt), true, nil
	default:
		return domain.StorageLocation{}, false, nil
	}
}
