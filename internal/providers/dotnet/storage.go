package dotnet

import (
	"context"
	"os"
	"path/filepath"
	"strings"

	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
)

// StorageLocations reports NuGet caches associated with .NET development.
// Sizes and existence are measured by the engine's storage scanner.
func (p *Provider) StorageLocations(ctx context.Context, rt *core.Runtime) ([]domain.StorageLocation, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if rt == nil {
		return nil, errNoRuntime
	}
	specs := []struct {
		path        string
		name        string
		description string
		risk        string
	}{
		{
			path:        nugetPackagesDir(rt),
			name:        "NuGet 全局包缓存",
			description: "NuGet 还原下载的全局包缓存（默认 ~/.nuget/packages，可由 NUGET_PACKAGES 覆盖）；清理后下次还原会重新下载。",
			risk:        "medium",
		},
		{
			path:        nugetHTTPCacheDir(rt),
			name:        "NuGet HTTP 缓存",
			description: "NuGet 客户端 HTTP 响应缓存，可安全清理；清理后下次还原会重新请求源。",
			risk:        "low",
		},
	}
	seen := map[string]bool{}
	locations := make([]domain.StorageLocation, 0, len(specs))
	for _, spec := range specs {
		path := filepath.Clean(spec.path)
		if path == "" || path == "." {
			continue
		}
		key := core.CanonicalPath(path)
		if seen[key] {
			continue
		}
		seen[key] = true
		_, statErr := os.Stat(path)
		locations = append(locations, domain.StorageLocation{
			ID:          core.LocationID(providerID, "cache", key),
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

func nugetPackagesDir(rt *core.Runtime) string {
	if override := strings.TrimSpace(rt.Getenv("NUGET_PACKAGES")); override != "" {
		return cleanAbs(override)
	}
	home := strings.TrimSpace(rt.Paths.Home)
	if home == "" {
		return ""
	}
	return filepath.Join(home, ".nuget", "packages")
}

func nugetHTTPCacheDir(rt *core.Runtime) string {
	home := strings.TrimSpace(rt.Paths.Home)
	switch effectiveGOOS(rt) {
	case "windows":
		local := strings.TrimSpace(rt.Getenv("LOCALAPPDATA"))
		if local == "" {
			local = strings.TrimSpace(rt.Getenv("LocalAppData"))
		}
		if local == "" && home != "" {
			local = filepath.Join(home, "AppData", "Local")
		}
		return filepath.Join(local, "NuGet", "v3-cache")
	case "darwin":
		return filepath.Join(home, "Library", "Caches", "NuGet", "v3-cache")
	default:
		data := strings.TrimSpace(rt.Getenv("XDG_DATA_HOME"))
		if data == "" && home != "" {
			data = filepath.Join(home, ".local", "share")
		}
		return filepath.Join(data, "NuGet", "v3-cache")
	}
}
