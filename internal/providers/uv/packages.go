package uv

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
	"github.com/jeanhua/lambda/internal/planner"
)

type uvRuntime struct {
	exe            string
	root           string
	installationID string
	managed        bool
}

func runtimeFromSelectedUV(rt *core.Runtime) (uvRuntime, bool) {
	sel, ok := rt.Selected(providerID)
	if !ok {
		return uvRuntime{}, false
	}
	goos := effectiveGOOS(rt)
	root := cleanAbs(sel.Path)
	exe := cleanAbs(sel.Executable)
	if exe == "" || !isRegularFile(exe) || !isUVExeName(filepath.Base(exe)) {
		if root != "" {
			exe = findUVExecutable(root, goos)
		}
	}
	if exe == "" {
		return uvRuntime{}, false
	}
	exe = resolveCanonicalPath(exe)
	if root == "" {
		root = filepath.Dir(exe)
	}
	root = cleanAbs(root)
	id := strings.TrimSpace(sel.ID)
	if id == "" {
		id = core.InstallationID(providerID, core.CanonicalPath(root))
	}
	return uvRuntime{
		exe:            exe,
		root:           root,
		installationID: id,
		managed:        isManagedUV(rt, root),
	}, true
}

func runtimeFromPathUV(rt *core.Runtime) (uvRuntime, bool) {
	found := lookPathUV(rt, "uv")
	if found == "" || !isRegularFile(found) {
		return uvRuntime{}, false
	}
	exe := resolveCanonicalPath(found)
	if exe == "" {
		return uvRuntime{}, false
	}
	root := cleanAbs(filepath.Dir(exe))
	return uvRuntime{
		exe:            exe,
		root:           root,
		installationID: core.InstallationID(providerID, core.CanonicalPath(root)),
		managed:        isManagedUV(rt, root),
	}, true
}

func runtimeFromManagedUV(rt *core.Runtime) (uvRuntime, bool) {
	if rt == nil || strings.TrimSpace(rt.Paths.ManagedDir) == "" {
		return uvRuntime{}, false
	}
	goos := effectiveGOOS(rt)
	rootDir := managedRoot(rt)
	entries, err := os.ReadDir(rootDir)
	if err != nil {
		return uvRuntime{}, false
	}
	var names []string
	for _, entry := range entries {
		if !entry.IsDir() || strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		names = append(names, entry.Name())
	}
	sortVersionNamesDesc(names)
	for _, name := range names {
		dir := filepath.Join(rootDir, name)
		exe := findUVExecutable(dir, goos)
		if exe == "" {
			continue
		}
		exe = resolveCanonicalPath(exe)
		root := cleanAbs(filepath.Dir(exe))
		if root == "" {
			continue
		}
		return uvRuntime{
			exe:            exe,
			root:           root,
			installationID: core.InstallationID(providerID, core.CanonicalPath(root)),
			managed:        true,
		}, true
	}
	return uvRuntime{}, false
}

// resolveUVRuntime chooses Lambda's selected installation, then PATH, then the
// newest managed installation.
func resolveUVRuntime(ctx context.Context, rt *core.Runtime) (uvRuntime, error) {
	if rt == nil {
		return uvRuntime{}, errNoRuntime
	}
	if err := ctx.Err(); err != nil {
		return uvRuntime{}, err
	}
	if r, ok := runtimeFromSelectedUV(rt); ok {
		return r, nil
	}
	if r, ok := runtimeFromPathUV(rt); ok {
		return r, nil
	}
	if r, ok := runtimeFromManagedUV(rt); ok {
		return r, nil
	}
	return uvRuntime{}, fmt.Errorf("未找到可用的 uv 可执行文件，请先安装 uv 或在 Lambda 中激活")
}

func runUV(ctx context.Context, rt *core.Runtime, runtime uvRuntime, timeout time.Duration, args ...string) (core.ExecResult, error) {
	if strings.TrimSpace(runtime.exe) == "" {
		return core.ExecResult{ExitCode: -1}, fmt.Errorf("未找到 uv 可执行文件")
	}
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	env := prependPathEnv(rt, filepath.Dir(runtime.exe), nil)
	return rt.Exec.Run(ctx, core.ExecRequest{
		Command: runtime.exe,
		Args:    args,
		Env:     env,
		Timeout: timeout,
	})
}

type uvTool struct {
	Name    string
	Version string
	Path    string
}

// parseUVToolList parses `uv tool list --show-paths` output:
//
//	black v24.2.0 (/tmp/tools/black)
//	- black (/tmp/bin/black)
//	- blackd (/tmp/bin/blackd)
func parseUVToolList(stdout string) []uvTool {
	seen := map[string]bool{}
	var out []uvTool
	for _, raw := range strings.Split(stdout, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "-") || strings.EqualFold(line, "No tools installed") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		name := fields[0]
		if !validToolName(name) || seen[name] {
			continue
		}
		verField := fields[1]
		if verField == "" || (verField[0] != 'v' && verField[0] != 'V') {
			continue
		}
		version := NormalizeVersion(verField)
		if !hasVersionShape(version) {
			continue
		}
		pkgPath := ""
		if idx := strings.Index(line, verField); idx >= 0 {
			tail := strings.TrimSpace(line[idx+len(verField):])
			if strings.HasPrefix(tail, "(") && strings.HasSuffix(tail, ")") {
				pkgPath = strings.TrimSpace(tail[1 : len(tail)-1])
			} else if open := strings.Index(tail, " ("); open >= 0 && strings.HasSuffix(tail, ")") {
				pkgPath = strings.TrimSpace(tail[open+2 : len(tail)-1])
			}
		}
		if pkgPath != "" {
			pkgPath = cleanAbs(pkgPath)
		}
		seen[name] = true
		out = append(out, uvTool{Name: name, Version: version, Path: pkgPath})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func listGlobalPackages(ctx context.Context, rt *core.Runtime, runtime uvRuntime) ([]domain.GlobalPackage, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	res, runErr := runUV(ctx, rt, runtime, 30*time.Second, "tool", "list", "--show-paths")
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	stdout := strings.TrimSpace(res.Stdout)
	stderr := strings.TrimSpace(res.Stderr)
	if runErr != nil {
		detail := firstNonEmpty(stderr, stdout, "无输出")
		return nil, fmt.Errorf("读取 uv 全局工具列表失败: %v: %s", runErr, truncateText(detail, 400))
	}
	entries := parseUVToolList(stdout)
	packages := make([]domain.GlobalPackage, 0, len(entries))
	for _, entry := range entries {
		packages = append(packages, domain.GlobalPackage{
			ID:             core.PackageID(providerID, "uv", entry.Name, entry.Version, entry.Path),
			Provider:       providerID,
			Manager:        "uv",
			Name:           entry.Name,
			Version:        entry.Version,
			Path:           entry.Path,
			Runtime:        runtime.root,
			InstallationID: runtime.installationID,
		})
	}
	return packages, nil
}

// GlobalPackages lists global tools installed with `uv tool` for the resolved
// uv runtime.
func (p *Provider) GlobalPackages(ctx context.Context, rt *core.Runtime) ([]domain.GlobalPackage, error) {
	if rt == nil {
		return nil, errNoRuntime
	}
	runtime, err := resolveUVRuntime(ctx, rt)
	if err != nil {
		return nil, err
	}
	packages, err := listGlobalPackages(ctx, rt, runtime)
	if err != nil {
		return nil, err
	}
	return packages, nil
}

func validToolName(name string) bool {
	if name == "" || name == "." || name == ".." || strings.HasPrefix(name, "-") || strings.HasPrefix(name, ".") {
		return false
	}
	if strings.ContainsAny(name, " \t\r\n\\/") {
		return false
	}
	for _, r := range name {
		switch {
		case r >= 'a' && r <= 'z':
		case r >= 'A' && r <= 'Z':
		case r >= '0' && r <= '9':
		case r == '.', r == '_', r == '-', r == '+':
		default:
			return false
		}
	}
	return true
}

func validatePackageForAction(pkg domain.GlobalPackage) error {
	if pkg.Provider != providerID {
		return fmt.Errorf("不是 uv 提供方的全局工具")
	}
	if pkg.Manager != "uv" {
		return fmt.Errorf("仅支持管理 uv tool 全局工具")
	}
	if !validToolName(pkg.Name) {
		return fmt.Errorf("无效的 uv 工具名 %q", pkg.Name)
	}
	return nil
}

func displayVersion(v string) string {
	v = strings.TrimSpace(v)
	if v == "" {
		return "未知版本"
	}
	return v
}

func sameUVVersion(a, b string) bool {
	return strings.EqualFold(strings.TrimSpace(a), strings.TrimSpace(b))
}

func verifyInstalledTool(ctx context.Context, rt *core.Runtime, runtime uvRuntime, name string) (domain.GlobalPackage, error) {
	packages, err := listGlobalPackages(ctx, rt, runtime)
	if err != nil {
		return domain.GlobalPackage{}, fmt.Errorf("无法验证全局 uv 工具 %q: %w", name, err)
	}
	for _, pkg := range packages {
		if pkg.Name == name {
			return pkg, nil
		}
	}
	return domain.GlobalPackage{}, fmt.Errorf("全局 uv 工具 %q 未安装或已被移除", name)
}

func (p *Provider) runtimeForPackage(ctx context.Context, rt *core.Runtime, pkg domain.GlobalPackage) (uvRuntime, error) {
	if err := ctx.Err(); err != nil {
		return uvRuntime{}, err
	}
	if root := cleanAbs(pkg.Runtime); root != "" {
		if exe := findUVExecutable(root, effectiveGOOS(rt)); exe != "" {
			exe = resolveCanonicalPath(exe)
			id := strings.TrimSpace(pkg.InstallationID)
			if id == "" {
				id = core.InstallationID(providerID, core.CanonicalPath(root))
			}
			return uvRuntime{
				exe:            exe,
				root:           root,
				installationID: id,
				managed:        isManagedUV(rt, root),
			}, nil
		}
	}
	if sel, ok := rt.Selected(providerID); ok {
		if r, rok := runtimeFromSelectedUV(rt); rok {
			if pkg.InstallationID == "" || pkg.InstallationID == sel.ID || pkg.InstallationID == r.installationID {
				return r, nil
			}
		}
	}
	if r, ok := runtimeFromPathUV(rt); ok {
		if pkg.InstallationID == "" || pkg.InstallationID == r.installationID {
			return r, nil
		}
	}
	if r, ok := runtimeFromManagedUV(rt); ok {
		if pkg.InstallationID == "" || pkg.InstallationID == r.installationID {
			return r, nil
		}
	}
	return resolveUVRuntime(ctx, rt)
}

// PlanUninstallPackage plans `uv tool uninstall <name>`.
func (p *Provider) PlanUninstallPackage(ctx context.Context, rt *core.Runtime, pkg domain.GlobalPackage) (*planner.Plan, error) {
	if rt == nil {
		return nil, errNoRuntime
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := validatePackageForAction(pkg); err != nil {
		return nil, err
	}
	runtime, err := p.runtimeForPackage(ctx, rt, pkg)
	if err != nil {
		return nil, err
	}
	target, err := verifyInstalledTool(ctx, rt, runtime, pkg.Name)
	if err != nil {
		return nil, err
	}
	steps := []domain.PlanStep{
		planner.Step("卸载全局 uv 工具", "command", "uv tool uninstall "+target.Name, "medium",
			fmt.Sprintf("运行 uv tool uninstall %s，从 uv（%s）移除全局工具 %s@%s 及其可执行文件入口。", target.Name, runtime.root, target.Name, displayVersion(target.Version))),
		planner.Step("验证卸载结果", "verify", target.Path, "low",
			fmt.Sprintf("重新读取 uv tool list --show-paths，确认不再包含 %s。", target.Name)),
	}
	plan := planner.New(domain.Plan{
		Provider:          providerID,
		Operation:         "package.uninstall",
		Title:             fmt.Sprintf("卸载全局 uv 工具 %s", target.Name),
		Summary:           fmt.Sprintf("从 uv（%s）卸载全局工具 %s@%s。", runtime.root, target.Name, displayVersion(target.Version)),
		Steps:             steps,
		Warnings:          []string{"卸载会移除该 uv 全局工具及其可执行文件入口；工具使用的缓存可能保留在 uv 缓存中，可通过存储管理另行清理。"},
		Destructive:       true,
		TargetDescription: fmt.Sprintf("%s@%s (%s)", target.Name, displayVersion(target.Version), target.Path),
	}, func(ctx context.Context, rep planner.Reporter) (domain.PlanResult, error) {
		if err := ctx.Err(); err != nil {
			return domain.PlanResult{}, err
		}
		reportProgress(rep, 5, fmt.Sprintf("正在卸载全局 uv 工具 %s", target.Name))
		res, runErr := runUV(ctx, rt, runtime, 5*time.Minute, "tool", "uninstall", target.Name)
		if runErr != nil {
			return domain.PlanResult{}, fmt.Errorf("卸载全局 uv 工具 %s 失败: %v: %s", target.Name, runErr, commandFailureDetail(res))
		}
		reportProgress(rep, 75, "正在验证卸载结果")
		after, listErr := listGlobalPackages(ctx, rt, runtime)
		if listErr != nil {
			return domain.PlanResult{}, fmt.Errorf("卸载后无法读取 uv 全局工具列表: %w", listErr)
		}
		for _, item := range after {
			if item.Name == target.Name {
				return domain.PlanResult{}, fmt.Errorf("卸载校验失败：uv 仍列出全局工具 %s@%s", item.Name, displayVersion(item.Version))
			}
		}
		reportProgress(rep, 100, "全局 uv 工具已卸载")
		changed := make([]string, 0, 1)
		if strings.TrimSpace(target.Path) != "" {
			changed = append(changed, target.Path)
		}
		return domain.PlanResult{
			Message: fmt.Sprintf("全局 uv 工具 %s 已卸载", target.Name),
			Outputs: map[string]string{
				"package":  target.Name,
				"version":  target.Version,
				"runtime":  runtime.root,
				"verified": "true",
			},
			ChangedPaths: changed,
		}, nil
	})
	return plan, nil
}

// PlanUpgradePackage plans `uv tool upgrade <name>`.
func (p *Provider) PlanUpgradePackage(ctx context.Context, rt *core.Runtime, pkg domain.GlobalPackage) (*planner.Plan, error) {
	if rt == nil {
		return nil, errNoRuntime
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := validatePackageForAction(pkg); err != nil {
		return nil, err
	}
	runtime, err := p.runtimeForPackage(ctx, rt, pkg)
	if err != nil {
		return nil, err
	}
	target, err := verifyInstalledTool(ctx, rt, runtime, pkg.Name)
	if err != nil {
		return nil, err
	}
	if pkg.LatestVersion != "" && !pkg.Outdated && sameUVVersion(target.Version, pkg.LatestVersion) {
		return nil, fmt.Errorf("全局 uv 工具 %s 已是最新版本 %s，无需升级", target.Name, pkg.LatestVersion)
	}
	steps := []domain.PlanStep{
		planner.Step("升级全局 uv 工具", "command", "uv tool upgrade "+target.Name, "low",
			fmt.Sprintf("运行 uv tool upgrade %s，将 %s 从 %s 升级到最新版本（遵循安装时的版本约束）。", target.Name, target.Name, displayVersion(target.Version))),
		planner.Step("验证升级结果", "verify", target.Path, "low",
			fmt.Sprintf("重新读取 uv tool list --show-paths，确认 %s 的版本（如果可用）。", target.Name)),
	}
	plan := planner.New(domain.Plan{
		Provider:          providerID,
		Operation:         "package.upgrade",
		Title:             fmt.Sprintf("升级全局 uv 工具 %s", target.Name),
		Summary:           fmt.Sprintf("将全局 uv 工具 %s 从 %s 升级到最新版本。", target.Name, displayVersion(target.Version)),
		Steps:             steps,
		Warnings:          []string{"升级遵循安装该工具时指定的版本约束；如需更换版本约束，请重新执行 uv tool install。"},
		TargetDescription: fmt.Sprintf("%s@%s (%s)", target.Name, displayVersion(target.Version), target.Path),
	}, func(ctx context.Context, rep planner.Reporter) (domain.PlanResult, error) {
		if err := ctx.Err(); err != nil {
			return domain.PlanResult{}, err
		}
		reportProgress(rep, 5, fmt.Sprintf("正在升级全局 uv 工具 %s", target.Name))
		res, runErr := runUV(ctx, rt, runtime, 10*time.Minute, "tool", "upgrade", target.Name)
		if runErr != nil {
			return domain.PlanResult{}, fmt.Errorf("升级全局 uv 工具 %s 失败: %v: %s", target.Name, runErr, commandFailureDetail(res))
		}
		reportProgress(rep, 80, "正在验证升级结果")
		after, listErr := listGlobalPackages(ctx, rt, runtime)
		newVersion := ""
		if listErr == nil {
			found := false
			for _, item := range after {
				if item.Name == target.Name {
					newVersion = item.Version
					found = true
					break
				}
			}
			if !found {
				return domain.PlanResult{}, fmt.Errorf("升级校验失败：重新读取的全局工具列表中未找到 %s", target.Name)
			}
		}
		reportProgress(rep, 100, "全局 uv 工具升级完成")
		outputs := map[string]string{
			"package":         target.Name,
			"previousVersion": target.Version,
			"runtime":         runtime.root,
		}
		message := fmt.Sprintf("全局 uv 工具 %s 已升级", target.Name)
		if newVersion != "" {
			outputs["version"] = newVersion
			outputs["verified"] = "true"
			switch {
			case target.Version == "":
				message = fmt.Sprintf("全局 uv 工具 %s 已升级到 %s", target.Name, newVersion)
			case newVersion == target.Version:
				message = fmt.Sprintf("全局 uv 工具 %s 已是最新版本 %s", target.Name, newVersion)
			default:
				message = fmt.Sprintf("全局 uv 工具 %s 已升级: %s → %s", target.Name, target.Version, newVersion)
			}
		} else {
			outputs["verified"] = "false"
			message = fmt.Sprintf("全局 uv 工具 %s 已执行升级（未能验证新版本）", target.Name)
		}
		changed := make([]string, 0, 1)
		if strings.TrimSpace(target.Path) != "" {
			changed = append(changed, target.Path)
		}
		return domain.PlanResult{Message: message, Outputs: outputs, ChangedPaths: changed}, nil
	})
	return plan, nil
}
