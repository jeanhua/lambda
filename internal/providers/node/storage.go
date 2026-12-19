package node

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
)

func localAppDataDir(rt *core.Runtime) string {
	if v := strings.TrimSpace(rt.Getenv("LOCALAPPDATA")); v != "" {
		return v
	}
	if rt.Paths.Home != "" {
		return filepath.Join(rt.Paths.Home, "AppData", "Local")
	}
	return ""
}

func defaultNPMPCache(rt *core.Runtime) string {
	if isWindows(rt.GOOS) {
		if base := localAppDataDir(rt); base != "" {
			return filepath.Join(base, "npm-cache")
		}
		return ""
	}
	if rt.Paths.Home != "" {
		return filepath.Join(rt.Paths.Home, ".npm")
	}
	return ""
}

func defaultPNPMStore(rt *core.Runtime) string {
	switch normalizeGOOS(rt.GOOS) {
	case "windows":
		if base := localAppDataDir(rt); base != "" {
			return filepath.Join(base, "pnpm", "store")
		}
	case "darwin":
		if rt.Paths.Home != "" {
			return filepath.Join(rt.Paths.Home, "Library", "pnpm", "store")
		}
	default:
		dataHome := strings.TrimSpace(rt.Getenv("XDG_DATA_HOME"))
		if dataHome == "" && rt.Paths.Home != "" {
			dataHome = filepath.Join(rt.Paths.Home, ".local", "share")
		}
		if dataHome != "" {
			return filepath.Join(dataHome, "pnpm", "store")
		}
	}
	return ""
}

func defaultYarnCache(rt *core.Runtime) string {
	switch normalizeGOOS(rt.GOOS) {
	case "windows":
		if base := localAppDataDir(rt); base != "" {
			return filepath.Join(base, "Yarn", "Cache")
		}
	case "darwin":
		if rt.Paths.Home != "" {
			return filepath.Join(rt.Paths.Home, "Library", "Caches", "Yarn")
		}
	default:
		if rt.Paths.Home != "" {
			return filepath.Join(rt.Paths.Home, ".cache", "yarn")
		}
	}
	return ""
}

func runToolOutput(ctx context.Context, rt *core.Runtime, runtime nodeRuntime, haveRuntime bool, command string, args []string, timeout time.Duration) (string, bool) {
	if strings.TrimSpace(command) == "" {
		return "", false
	}
	var env []string
	if haveRuntime {
		env = prependPathEnv(rt, runtime.binDir, nil)
	}
	res, err := rt.Exec.Run(ctx, core.ExecRequest{
		Command: command,
		Args:    args,
		Env:     env,
		Timeout: timeout,
	})
	if err != nil {
		return "", false
	}
	out := strings.TrimSpace(res.Stdout)
	if out == "" {
		return "", false
	}
	return out, true
}

func makeStorageLocation(rt *core.Runtime, kind, name, description, path string, cleanable, relocatable bool, relocateKind, risk string) domain.StorageLocation {
	cleaned := cleanAbs(path)
	loc := domain.StorageLocation{
		ID:           core.LocationID(providerID, kind, core.CanonicalPath(cleaned)),
		Provider:     providerID,
		Kind:         kind,
		Name:         name,
		Description:  description,
		Path:         cleaned,
		Cleanable:    cleanable,
		Relocatable:  relocatable,
		RelocateKind: relocateKind,
		Risk:         risk,
	}
	if info, err := os.Stat(cleaned); err == nil {
		loc.Exists = true
		loc.LastModified = info.ModTime()
	} else if !os.IsNotExist(err) {
		loc.ScanError = err.Error()
	}
	return loc
}

// StorageLocations reports the npm, pnpm and yarn cache directories.
func (p *Provider) StorageLocations(ctx context.Context, rt *core.Runtime) ([]domain.StorageLocation, error) {
	if rt == nil {
		return nil, fmt.Errorf("缺少运行时")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	nodeRt, runtimeErr := resolveRuntime(ctx, rt)
	haveRuntime := runtimeErr == nil

	locations := make([]domain.StorageLocation, 0, 3)
	seen := map[string]bool{}
	add := func(loc domain.StorageLocation) {
		if loc.Path == "" {
			return
		}
		key := core.CanonicalPath(loc.Path)
		if seen[key] {
			return
		}
		seen[key] = true
		locations = append(locations, loc)
	}

	// npm cache: prefer the path reported by npm, fall back to platform defaults.
	npmCache := ""
	if haveRuntime {
		if res, err := runNPM(ctx, rt, nodeRt, nil, 8*time.Second, "config", "get", "cache"); err == nil {
			npmCache = cleanConfigValue(lastNonEmptyLine(res.Stdout))
		}
	}
	if npmCache == "" {
		npmCache = defaultNPMPCache(rt)
	}
	add(makeStorageLocation(
		rt,
		"cache",
		"npm 缓存",
		"npm 下载的包与元数据缓存目录；清理后下次安装会重新下载，不影响已安装的全局包。",
		npmCache,
		true,
		true,
		"npm.cache",
		"low",
	))

	// pnpm store: only reported when pnpm is detected or the default store exists.
	pnpmPath, pnpmErr := lookPathTool(rt, "pnpm")
	pnpmFound := pnpmErr == nil && pnpmPath != ""
	pnpmStore := ""
	if pnpmFound {
		if out, ok := runToolOutput(ctx, rt, nodeRt, haveRuntime, pnpmPath, []string{"store", "path"}, 8*time.Second); ok {
			pnpmStore = cleanConfigValue(lastNonEmptyLine(out))
		}
	}
	if pnpmStore == "" {
		pnpmStore = defaultPNPMStore(rt)
	}
	if pnpmFound || pathExists(pnpmStore) {
		add(makeStorageLocation(
			rt,
			"cache",
			"pnpm 存储",
			"pnpm 内容寻址存储目录；项目依赖通过硬链接共享，清理会使使用该存储的项目需要重新安装依赖。",
			pnpmStore,
			true,
			false,
			"",
			"medium",
		))
	}

	// yarn cache: only reported when yarn is detected or the default cache exists.
	yarnPath, yarnErr := lookPathTool(rt, "yarn")
	yarnFound := yarnErr == nil && yarnPath != ""
	yarnCache := ""
	if yarnFound {
		if out, ok := runToolOutput(ctx, rt, nodeRt, haveRuntime, yarnPath, []string{"cache", "dir"}, 8*time.Second); ok {
			yarnCache = cleanConfigValue(lastNonEmptyLine(out))
		}
	}
	if yarnCache == "" {
		yarnCache = defaultYarnCache(rt)
	}
	if yarnFound || pathExists(yarnCache) {
		add(makeStorageLocation(
			rt,
			"cache",
			"yarn 缓存",
			"Yarn 缓存目录；清理后下次安装会重新下载依赖，不影响已有的 node_modules。",
			yarnCache,
			true,
			false,
			"",
			"low",
		))
	}

	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return locations, nil
}
