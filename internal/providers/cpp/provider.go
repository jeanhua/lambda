// Package cpp implements the C / C++ toolchain provider.
//
// C and C++ toolchains are system-level software: they are installed, updated
// and removed through operating-system package managers (Visual Studio Build
// Tools, winget, Homebrew, apt, dnf, pacman). This provider therefore detects
// local installations read-only and generates either package-manager plans
// (winget on Windows, Homebrew on macOS) or explicit manual plans with the
// commands the user must run. It never deletes system files on its own.
package cpp

import (
	"context"
	"fmt"
	"runtime"
	"strings"
	"time"

	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
	"github.com/jeanhua/lambda/internal/planner"
)

const providerID = domain.ProviderCPP

var (
	_ core.Provider      = (*Provider)(nil)
	_ core.VersionLister = (*Provider)(nil)
	_ core.Installer     = (*Provider)(nil)
	_ core.Diagnoser     = (*Provider)(nil)
)

// Provider implements the C / C++ toolchain provider.
type Provider struct {
	// goos overrides the target operating system so planning branches are
	// testable on every host. Empty means rt.GOOS (falling back to runtime.GOOS).
	goos string
	// env overrides system environment lookup (such as ProgramFiles) in tests.
	// When nil, rt.Getenv is used.
	env func(string) string
	// vswherePath overrides automatic vswhere.exe discovery in tests.
	vswherePath string
}

// New creates the C / C++ toolchain provider.
func New() core.Provider { return &Provider{} }

// NewWithGOOS creates a provider targeting an explicit operating system. It is
// primarily useful for tests and cross-platform planning.
func NewWithGOOS(goos string) *Provider { return &Provider{goos: goos} }

func (p *Provider) osName(rt *core.Runtime) string {
	if p.goos != "" {
		return p.goos
	}
	if rt != nil && rt.GOOS != "" {
		return rt.GOOS
	}
	return runtime.GOOS
}

// getenv resolves system environment variables such as ProgramFiles through
// the runtime overlay, never bypassing it with os.Getenv.
func (p *Provider) getenv(rt *core.Runtime, key string) string {
	if p.env != nil {
		return p.env(key)
	}
	if rt != nil {
		return rt.Getenv(key)
	}
	return ""
}

// Info implements core.Provider.
func (p *Provider) Info() domain.ProviderInfo {
	return domain.ProviderInfo{
		ID:          providerID,
		Name:        "C / C++ 工具链",
		Description: "检测系统 C / C++ 编译器与构建工具（GCC、Clang、MSVC、CMake、Ninja 等），并通过系统包管理器或手动指引安装、升级和卸载。",
		Homepage:    "https://isocpp.org/",
		Capabilities: []string{
			domain.CapDetect,
			domain.CapVersions,
			domain.CapInstall,
			domain.CapUpgrade,
			domain.CapUninstall,
			domain.CapActivate,
			domain.CapDoctor,
		},
	}
}

func nowTime(rt *core.Runtime) time.Time {
	if rt != nil {
		return rt.NowTime()
	}
	return time.Now()
}

// stampPlan records CreatedAt using the runtime clock so plans are
// deterministic under the injected clock.
func stampPlan(rt *core.Runtime, plan *planner.Plan) *planner.Plan {
	if plan != nil {
		plan.CreatedAt = nowTime(rt)
	}
	return plan
}

func lookPath(rt *core.Runtime, name string) string {
	if rt == nil || rt.Exec == nil {
		return ""
	}
	found, err := rt.Exec.LookPath(name)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(found)
}

// runExec runs a read-only probe command with a hard timeout. The returned
// result is populated even when the command exits non-zero, which is common
// for cl.exe without arguments.
func runExec(ctx context.Context, rt *core.Runtime, command string, args []string, timeout time.Duration) core.ExecResult {
	if rt == nil || rt.Exec == nil {
		return core.ExecResult{ExitCode: -1}
	}
	probeCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	res, _ := rt.Exec.Run(probeCtx, core.ExecRequest{
		Command: command,
		Args:    append([]string(nil), args...),
		Timeout: timeout,
	})
	return res
}

func ensureRuntime(rt *core.Runtime) error {
	if rt == nil {
		return fmt.Errorf("运行时不可用")
	}
	return nil
}
