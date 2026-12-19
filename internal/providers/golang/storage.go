package golang

import (
	"context"
	"errors"
	"path/filepath"
	"strings"

	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
)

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
	env := map[string]string{}
	if exe := chooseGoExecutable(rt); exe != "" && rt.Exec != nil {
		res, _ := rt.Exec.Run(ctx, core.ExecRequest{
			Command: exe,
			Args:    []string{"env", "-json", "GOMODCACHE", "GOCACHE", "GOPATH", "GOBIN"},
			Timeout: envProbeTimeout,
		})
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

	home := strings.TrimSpace(rt.Paths.Home)
	defaultGopath := filepath.Join(home, "go")
	gopath := firstPathEntry(env["GOPATH"])
	if gopath == "" {
		gopath = defaultGopath
	}
	modCache := strings.TrimSpace(env["GOMODCACHE"])
	if modCache == "" {
		modCache = filepath.Join(gopath, "pkg", "mod")
	}
	buildCache := strings.TrimSpace(env["GOCACHE"])
	if buildCache == "" || strings.EqualFold(buildCache, "off") {
		buildCache = defaultGoBuildCache(rt)
	}
	gobin := strings.TrimSpace(env["GOBIN"])
	if gobin == "" {
		gobin = filepath.Join(gopath, "bin")
	}

	modCache = filepath.Clean(modCache)
	buildCache = filepath.Clean(buildCache)
	gobin = filepath.Clean(gobin)

	locations := []domain.StorageLocation{
		{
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
		},
		{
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
		},
		{
			ID:           core.LocationID(providerID, "tools", core.CanonicalPath(gobin)),
			Provider:     providerID,
			Kind:         "tools",
			Name:         "Go 工具二进制",
			Description:  "通过 go install 安装的命令行工具（GOBIN 或 GOPATH/bin）；Lambda 不会清理此目录。",
			Path:         gobin,
			Cleanable:    false,
			Relocatable:  false,
			RelocateKind: "",
			Risk:         "",
			Exists:       pathExists(gobin),
		},
	}
	return locations, nil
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
