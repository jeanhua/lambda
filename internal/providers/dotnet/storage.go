package dotnet

import (
	"context"
	"os"
	"path/filepath"
	"strings"

	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
)

func nugetPackagesLocation(rt *core.Runtime) (domain.StorageLocation, bool) {
	path := filepath.Clean(nugetPackagesDir(rt))
	if path == "" || path == "." {
		return domain.StorageLocation{}, false
	}
	_, statErr := os.Stat(path)
	return domain.StorageLocation{
		ID:           core.LocationID(providerID, "cache", core.CanonicalPath(path)),
		Provider:     providerID,
		Kind:         "cache",
		Name:         "NuGet 全局包缓存",
		Description:  "NuGet 还原下载的全局包缓存（默认 ~/.nuget/packages，可由 NUGET_PACKAGES 覆盖）；清理后下次还原会重新下载，也可迁移到其他目录。",
		Path:         path,
		Cleanable:    true,
		Relocatable:  true,
		RelocateKind: "env:NUGET_PACKAGES",
		Risk:         "medium",
		Exists:       statErr == nil,
	}, true
}

func nugetHTTPCacheLocation(rt *core.Runtime) (domain.StorageLocation, bool) {
	path := filepath.Clean(nugetHTTPCacheDir(rt))
	if path == "" || path == "." {
		return domain.StorageLocation{}, false
	}
	_, statErr := os.Stat(path)
	return domain.StorageLocation{
		ID:           core.LocationID(providerID, "cache", core.CanonicalPath(path)),
		Provider:     providerID,
		Kind:         "cache",
		Name:         "NuGet HTTP 缓存",
		Description:  "NuGet 客户端 HTTP 响应缓存（可由 NUGET_HTTP_CACHE_PATH 覆盖）；可安全清理，清理后下次还原会重新请求源，也可迁移到其他目录。",
		Path:         path,
		Cleanable:    true,
		Relocatable:  true,
		RelocateKind: "env:NUGET_HTTP_CACHE_PATH",
		Risk:         "low",
		Exists:       statErr == nil,
	}, true
}

// StorageLocations reports NuGet caches associated with .NET development.
// Sizes and existence are measured by the engine's storage scanner.
func (p *Provider) StorageLocations(ctx context.Context, rt *core.Runtime) ([]domain.StorageLocation, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if rt == nil {
		return nil, errNoRuntime
	}
	locations := make([]domain.StorageLocation, 0, 2)
	seen := map[string]bool{}
	for _, build := range []func(*core.Runtime) (domain.StorageLocation, bool){nugetPackagesLocation, nugetHTTPCacheLocation} {
		loc, ok := build(rt)
		if !ok {
			continue
		}
		key := core.CanonicalPath(loc.Path)
		if seen[key] {
			continue
		}
		seen[key] = true
		locations = append(locations, loc)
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
	if override := strings.TrimSpace(rt.Getenv("NUGET_HTTP_CACHE_PATH")); override != "" {
		return cleanAbs(override)
	}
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
