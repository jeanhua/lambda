package java

import (
	"context"
	"os"
	"path/filepath"
	"strings"

	"github.com/jeanhua/lambda/internal/config"
	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
)

func mavenSettingsPath(rt *core.Runtime) string {
	return filepath.Join(rt.Paths.Home, ".m2", "settings.xml")
}

// mavenRepositoryDir resolves the effective Maven local repository from the
// user's settings.xml, falling back to the conventional ~/.m2/repository.
func mavenRepositoryDir(rt *core.Runtime) string {
	path, err := effectiveMavenRepositoryDir(rt)
	if err != nil || strings.TrimSpace(path) == "" {
		return filepath.Join(rt.Paths.Home, ".m2", "repository")
	}
	return path
}

func effectiveMavenRepositoryDir(rt *core.Runtime) (string, error) {
	content := ""
	settings := mavenSettingsPath(rt)
	if b, err := os.ReadFile(settings); err == nil {
		content = string(b)
	} else if !os.IsNotExist(err) {
		return "", err
	}
	path, err := config.MavenLocalRepository(rt.Paths.Home, content)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(path) == "" {
		return filepath.Join(rt.Paths.Home, ".m2", "repository"), nil
	}
	return filepath.Clean(path), nil
}

func mavenRepositoryLocation(rt *core.Runtime) domain.StorageLocation {
	path := mavenRepositoryDir(rt)
	_, statErr := os.Stat(path)
	return domain.StorageLocation{
		ID:           core.LocationID(providerID, "cache", path),
		Provider:     providerID,
		Kind:         "cache",
		Name:         "Maven 本地仓库",
		Description:  "Maven 下载的依赖与插件缓存（默认 ~/.m2/repository，可由 settings.xml 的 localRepository 覆盖）；清理后下次构建会重新下载，也可迁移到其他目录。",
		Path:         path,
		Cleanable:    true,
		Relocatable:  true,
		RelocateKind: "maven.repository",
		Risk:         "medium",
		Exists:       statErr == nil,
	}
}

// StorageLocations reports the Maven and Gradle caches associated with Java
// development. Sizes are measured by the engine's storage scanner.
func (p *Provider) StorageLocations(ctx context.Context, rt *core.Runtime) ([]domain.StorageLocation, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	home := rt.Paths.Home
	locations := make([]domain.StorageLocation, 0, 2)
	locations = append(locations, mavenRepositoryLocation(rt))

	gradlePath := filepath.Join(home, ".gradle", "caches")
	_, statErr := os.Stat(gradlePath)
	locations = append(locations, domain.StorageLocation{
		ID:          core.LocationID(providerID, "cache", gradlePath),
		Provider:    providerID,
		Kind:        "cache",
		Name:        "Gradle 依赖缓存",
		Description: "Gradle 下载的依赖与构建缓存；清理后下次构建会重新下载。",
		Path:        gradlePath,
		Cleanable:   true,
		Risk:        "low",
		Exists:      statErr == nil,
	})
	return locations, nil
}
