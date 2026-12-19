package golang

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/jeanhua/lambda/internal/config"
	"github.com/jeanhua/lambda/internal/core"
)

const defaultRunnerTimeout = 30 * time.Second

// ConfigTargets exposes the `go env` module proxy target. The binary used is
// Lambda's selected Go when it still exists, otherwise `go` on PATH, otherwise
// the newest managed installation.
func (p *Provider) ConfigTargets(ctx context.Context, rt *core.Runtime) ([]*config.Target, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if rt == nil {
		return nil, nil
	}
	binary := chooseGoExecutable(rt)
	if binary == "" || rt.Exec == nil {
		return nil, nil
	}
	hooks := config.GoEnvHooks{Getenv: rt.Getenv}
	if rt.UserEnv != nil {
		hooks.UpdateUserEnv = func(ctx context.Context, set map[string]string, unset []string, reason string) ([]string, error) {
			return rt.UserEnv(ctx, core.UserEnvUpdate{Set: set, Unset: unset, Reason: reason})
		}
	}
	target, err := config.NewGoTarget(binary, newCommandRunner(rt), rt.HTTP, hooks)
	if err != nil {
		return nil, fmt.Errorf("创建 Go 配置目标失败: %w", err)
	}
	return []*config.Target{target}, nil
}

func newCommandRunner(rt *core.Runtime) config.CommandRunner {
	return func(ctx context.Context, name string, args []string, env map[string]string, timeout time.Duration) (string, string, error) {
		if timeout <= 0 {
			timeout = defaultRunnerTimeout
		}
		req := core.ExecRequest{
			Command: name,
			Args:    append([]string(nil), args...),
			Timeout: timeout,
		}
		if rt == nil || rt.Exec == nil {
			return "", "", errors.New("缺少命令执行器")
		}
		if len(env) > 0 || len(rt.EnvOverlay()) > 0 {
			base := rt.EffectiveEnv()
			if len(env) > 0 {
				base = core.MergeEnv(base, env)
			}
			req.Env = base
		}
		res, err := rt.Exec.Run(ctx, req)
		return res.Stdout, res.Stderr, err
	}
}

// chooseGoExecutable picks the binary used for go env queries: Lambda's
// selected installation (only when the file exists), the PATH-resolved go, or
// the newest managed version.
func chooseGoExecutable(rt *core.Runtime) string {
	if rt == nil {
		return ""
	}
	goos := effectiveGOOS(rt)
	if inst, ok := rt.Selected(providerID); ok {
		exe := strings.TrimSpace(inst.Executable)
		if exe == "" && strings.TrimSpace(inst.Path) != "" {
			exe = goExePath(strings.TrimSpace(inst.Path), goos)
		}
		if exe != "" && isRegularFile(exe) {
			return exe
		}
	}
	if rt.Exec != nil {
		if found, err := rt.Exec.LookPath("go"); err == nil {
			if found = strings.TrimSpace(found); found != "" {
				return found
			}
		}
	}
	return newestManagedExecutable(rt)
}

func newestManagedExecutable(rt *core.Runtime) string {
	root := managedRoot(rt)
	entries, err := os.ReadDir(root)
	if err != nil {
		return ""
	}
	goos := effectiveGOOS(rt)
	bestExe, bestVersion, bestName := "", "", ""
	for _, entry := range entries {
		if !entry.IsDir() || strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		home := filepath.Join(root, entry.Name())
		exe := goExePath(home, goos)
		if !isRegularFile(exe) {
			continue
		}
		version := managedVersionQuick(home)
		if version == "" {
			version = entry.Name()
		}
		if bestExe == "" {
			bestExe, bestVersion, bestName = exe, version, entry.Name()
			continue
		}
		cmp := CompareVersions(version, bestVersion)
		if cmp > 0 || (cmp == 0 && entry.Name() > bestName) {
			bestExe, bestVersion, bestName = exe, version, entry.Name()
		}
	}
	return bestExe
}

func managedVersionQuick(home string) string {
	if _, version, ok := readVersionFile(home); ok {
		return version
	}
	if _, version, ok := parseVersionToken(filepath.Base(home)); ok {
		return version
	}
	return ""
}
