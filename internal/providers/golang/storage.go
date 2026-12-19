package golang

import (
	"context"
	"errors"
	"path/filepath"
	"strings"

	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
)

var _ core.RelocationResolver = (*Provider)(nil)

// probeGoStorageEnv asks the selected/PATH/newest go binary for storage-related
// environment values. It mirrors the fallbacks used by StorageLocations.
func probeGoStorageEnv(ctx context.Context, rt *core.Runtime) (map[string]string, error) {
	env := map[string]string{}
	if exe := chooseGoExecutable(rt); exe != "" && rt.Exec != nil {
		req := core.ExecRequest{
			Command: exe,
			Args:    []string{"env", "-json", "GOMODCACHE", "GOCACHE", "GOPATH", "GOBIN"},
			Timeout: envProbeTimeout,
		}
		if len(rt.EnvOverlay()) > 0 {
			req.Env = rt.EffectiveEnv()
		}
		res, _ := rt.Exec.Run(ctx, req)
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		// Parse the JSON even when the command exited non-zero.
		parsed := parseEnvJSON(res.Stdout)
		if parsed == nil {
			parsed = parseEnvJSON(res.Stderr)
		}
		if parsed != nil {
			env = parsed
		}
	}
	return env, nil
}

// goStoragePaths derives the effective Go cache/tool directories from probed
// go env values plus conventional defaults under the user's home directory.
func goStoragePaths(rt *core.Runtime, env map[string]string) (gopath, modCache, buildCache, gobin string) {
	home := strings.TrimSpace(rt.Paths.Home)
	defaultGopath := filepath.Join(home, "go")
	gopath = firstPathEntry(env["GOPATH"])
	if gopath == "" {
		gopath = defaultGopath
	}
	modCache = strings.TrimSpace(env["GOMODCACHE"])
	if modCache == "" {
		modCache = filepath.Join(gopath, "pkg", "mod")
	}
	buildCache = strings.TrimSpace(env["GOCACHE"])
	if buildCache == "" || strings.EqualFold(buildCache, "off") {
		buildCache = defaultGoBuildCache(rt)
	}
	gobin = strings.TrimSpace(env["GOBIN"])
	if gobin == "" {
		gobin = filepath.Join(gopath, "bin")
	}
	gopath = filepath.Clean(gopath)
	modCache = filepath.Clean(modCache)
	buildCache = filepath.Clean(buildCache)
	gobin = filepath.Clean(gobin)
	return gopath, modCache, buildCache, gobin
}

func goModCacheLocation(modCache string) domain.StorageLocation {
	return domain.StorageLocation{
		ID:           core.LocationID(providerID, "cache", core.CanonicalPath(modCache)),
		Provider:     providerID,
		Kind:         "cache",
		Name:         "Go 模块缓存",
		Description:  "已下载的 Go 模块源码缓存（GOMODCACHE）；清理后下次构建会按需重新下载。",
		Path:         modCache,
		Cleanable:    true,
		Relocatable:  true,
		RelocateKind: "go.modcache",
		Risk:         "medium",
		Exists:       pathExists(modCache),
	}
}

func goBuildCacheLocation(buildCache string) domain.StorageLocation {
	return domain.StorageLocation{
		ID:           core.LocationID(providerID, "cache", core.CanonicalPath(buildCache)),
		Provider:     providerID,
		Kind:         "cache",
		Name:         "Go 构建缓存",
		Description:  "Go 编译与测试缓存（GOCACHE）；清理后可释放空间，后续构建会重新生成。",
		Path:         buildCache,
		Cleanable:    true,
		Relocatable:  true,
		RelocateKind: "go.cache",
		Risk:         "low",
		Exists:       pathExists(buildCache),
	}
}

func goToolsLocation(gobin string) domain.StorageLocation {
	return domain.StorageLocation{
		ID:           core.LocationID(providerID, "tools", core.CanonicalPath(gobin)),
		Provider:     providerID,
		Kind:         "tools",
		Name:         "Go 工具二进制",
		Description:  "通过 go install 安装的命令行工具（GOBIN 或 GOPATH/bin）；Lambda 不会清理此目录，可迁移到其他位置。",
		Path:         gobin,
		Cleanable:    false,
		Relocatable:  true,
		RelocateKind: "go.gobin",
		Risk:         "medium",
		Exists:       pathExists(gobin),
	}
}

func goPathLocation(gopath string) domain.StorageLocation {
	return domain.StorageLocation{
		ID:           core.LocationID(providerID, "workspace", core.CanonicalPath(gopath)),
		Provider:     providerID,
		Kind:         "workspace",
		Name:         "Go 工作区（GOPATH）",
		Description:  "Go 工作区根目录（GOPATH）；迁移后会自动同步其中包含的 GOMODCACHE、GOCACHE、GOBIN 子目录（若它们位于旧 GOPATH 内）。",
		Path:         gopath,
		Cleanable:    false,
		Relocatable:  true,
		RelocateKind: "go.gopath",
		Risk:         "medium",
		Exists:       pathExists(gopath),
	}
}

// StorageLocations reports the Go module cache, build cache and tool binary
// directory. It queries the selected/PATH/newest go binary when available and
// falls back to the conventional defaults under the user's home directory.
func (p *Provider) StorageLocations(ctx context.Context, rt *core.Runtime) ([]domain.StorageLocation, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if rt == nil {
		return nil, errors.New("缺少运行时")
	}
	env, err := probeGoStorageEnv(ctx, rt)
	if err != nil {
		return nil, err
	}
	_, modCache, buildCache, gobin := goStoragePaths(rt, env)
	return []domain.StorageLocation{
		goModCacheLocation(modCache),
		goBuildCacheLocation(buildCache),
		goToolsLocation(gobin),
	}, nil
}

// ResolveRelocation resolves a Go storage location directly from an
// environment key (GOMODCACHE, GOCACHE, GOBIN or GOPATH). GOPATH is not
// included in StorageLocations because its contents overlap the cache/tools
// directories, but it can still be configured and relocated from the Go
// toolchain detail page.
func (p *Provider) ResolveRelocation(ctx context.Context, rt *core.Runtime, key string) (domain.StorageLocation, bool, error) {
	if err := ctx.Err(); err != nil {
		return domain.StorageLocation{}, false, err
	}
	if rt == nil {
		return domain.StorageLocation{}, false, errors.New("缺少运行时")
	}
	key = strings.ToUpper(strings.TrimSpace(key))
	switch key {
	case "GOMODCACHE", "GOCACHE", "GOBIN", "GOPATH":
	default:
		return domain.StorageLocation{}, false, nil
	}
	env, err := probeGoStorageEnv(ctx, rt)
	if err != nil {
		return domain.StorageLocation{}, false, err
	}
	gopath, modCache, buildCache, gobin := goStoragePaths(rt, env)
	if key == "GOCACHE" && strings.EqualFold(strings.TrimSpace(env["GOCACHE"]), "off") {
		return domain.StorageLocation{}, false, errors.New("GOCACHE 已设置为 off，无需迁移构建缓存目录")
	}
	switch key {
	case "GOMODCACHE":
		return goModCacheLocation(modCache), true, nil
	case "GOCACHE":
		return goBuildCacheLocation(buildCache), true, nil
	case "GOBIN":
		return goToolsLocation(gobin), true, nil
	default:
		return goPathLocation(gopath), true, nil
	}
}

func defaultGoBuildCache(rt *core.Runtime) string {
	home := strings.TrimSpace(rt.Paths.Home)
	switch effectiveGOOS(rt) {
	case "windows":
		base := strings.Trim(strings.TrimSpace(rt.Getenv("LOCALAPPDATA")), `"`)
		if base == "" {
			base = filepath.Join(home, "AppData", "Local")
		}
		return filepath.Join(base, "go-build")
	case "darwin":
		return filepath.Join(home, "Library", "Caches", "go-build")
	default:
		if xdg := strings.Trim(strings.TrimSpace(rt.Getenv("XDG_CACHE_HOME")), `"`); xdg != "" {
			return filepath.Join(xdg, "go-build")
		}
		return filepath.Join(home, ".cache", "go-build")
	}
}
