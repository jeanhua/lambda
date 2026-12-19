package java

import (
	"context"
	"os"
	"path/filepath"

	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
)

// StorageLocations reports the Maven and Gradle caches associated with Java
// development. Sizes are measured by the engine's storage scanner.
func (p *Provider) StorageLocations(ctx context.Context, rt *core.Runtime) ([]domain.StorageLocation, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	home := rt.Paths.Home
	specs := []struct {
		rel         []string
		name        string
		description string
		risk        string
	}{
		{
			rel:         []string{".m2", "repository"},
			name:        "Maven 本地仓库",
			description: "Maven 下载的依赖与插件缓存；清理后下次构建会重新下载，风险中等。",
			risk:        "medium",
		},
		{
			rel:         []string{".gradle", "caches"},
			name:        "Gradle 依赖缓存",
			description: "Gradle 下载的依赖与构建缓存；清理后下次构建会重新下载。",
			risk:        "low",
		},
	}
	locations := make([]domain.StorageLocation, 0, len(specs))
	for _, spec := range specs {
		parts := append([]string{home}, spec.rel...)
		path := filepath.Join(parts...)
		_, statErr := os.Stat(path)
		locations = append(locations, domain.StorageLocation{
			ID:          core.LocationID(providerID, "cache", path),
			Provider:    providerID,
			Kind:        "cache",
			Name:        spec.name,
			Description: spec.description,
			Path:        path,
			Cleanable:   true,
			Risk:        spec.risk,
			Exists:      statErr == nil,
		})
	}
	return locations, nil
}
