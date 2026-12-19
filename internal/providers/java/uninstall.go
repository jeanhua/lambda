package java

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
	"github.com/jeanhua/lambda/internal/fsutil"
	"github.com/jeanhua/lambda/internal/planner"
)

// PlanUninstall prepares removal of a Lambda-managed JDK directory. Only
// direct children of <ManagedDir>/java are accepted and active installations
// are refused. Non-managed installations produce manual uninstall guidance.
func (p *Provider) PlanUninstall(ctx context.Context, rt *core.Runtime, inst domain.Installation) (*planner.Plan, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if rt == nil {
		return nil, fmt.Errorf("缺少运行时")
	}
	if !inst.Managed {
		return p.planManualUninstall(rt, inst)
	}
	if strings.TrimSpace(inst.Path) == "" {
		return nil, fmt.Errorf("JDK 路径为空，无法卸载")
	}
	cleanPath := filepath.Clean(inst.Path)
	if _, ok := managedRelative(rt, cleanPath); !ok {
		return nil, fmt.Errorf("拒绝卸载受管目录之外的路径：%s（仅允许 ManagedDir/java/<version>）", inst.Path)
	}
	name := installationDisplayName(inst, cleanPath)
	if inst.Active {
		return nil, fmt.Errorf("无法卸载当前正在使用的 JDK（%s），请先切换到其他 JDK 版本", name)
	}
	warnings := []string{}
	if inst.Selected {
		warnings = append(warnings, "该 JDK 当前是 Lambda 选中的版本，卸载后请重新选择并激活其他 JDK。")
	}

	apply := func(ctx context.Context, rep planner.Reporter) (domain.PlanResult, error) {
		if rep == nil {
			rep = planner.NopReporter{}
		}
		if err := ctx.Err(); err != nil {
			return domain.PlanResult{}, err
		}
		if _, ok := managedRelative(rt, cleanPath); !ok {
			return domain.PlanResult{}, fmt.Errorf("拒绝卸载受管目录之外的路径：%s", cleanPath)
		}
		rep.Progress(0, "正在删除 JDK 目录")
		if err := fsutil.SafeRemoveAll(cleanPath); err != nil {
			return domain.PlanResult{}, fmt.Errorf("删除 JDK 目录失败: %w", err)
		}
		if _, err := os.Lstat(cleanPath); err == nil {
			return domain.PlanResult{}, fmt.Errorf("卸载校验失败：目录仍然存在 %s", cleanPath)
		} else if !os.IsNotExist(err) {
			return domain.PlanResult{}, fmt.Errorf("卸载校验失败: %w", err)
		}
		rep.Progress(100, "JDK 已卸载")
		return domain.PlanResult{
			Message:      "已卸载 " + name,
			Outputs:      map[string]string{"path": cleanPath},
			ChangedPaths: []string{cleanPath},
		}, nil
	}

	return planner.New(domain.Plan{
		Provider:  providerID,
		Operation: "uninstall",
		Title:     "卸载 " + name,
		Summary:   fmt.Sprintf("从 Lambda 受管目录删除 JDK：%s", cleanPath),
		Warnings:  warnings,
		Steps: []domain.PlanStep{
			planner.Step("删除受管 JDK 目录", "delete", cleanPath, "high", "递归删除该 JDK 的全部文件；此操作不可撤销。"),
			planner.Step("验证目录已移除", "verify", cleanPath, "low", "确认目标目录已不存在。"),
		},
		Destructive:       true,
		TargetDescription: cleanPath,
		CreatedAt:         rt.NowTime(),
	}, apply), nil
}

func (p *Provider) planManualUninstall(rt *core.Runtime, inst domain.Installation) (*planner.Plan, error) {
	target, err := core.ValidateManualUninstallPath(rt, inst.Path)
	if err != nil {
		return nil, err
	}
	name := installationDisplayName(inst, target)
	warnings := []string{
		"该 JDK 不属于 Lambda 托管安装，Lambda 不会自动删除它。",
		"手动卸载会永久删除该目录，且无法恢复；若通过系统包管理器、SDKMAN! 或其他工具安装，建议优先使用对应工具卸载。",
		"卸载不会自动清理 JAVA_HOME、PATH 等环境变量，请按需手动调整。",
	}
	if inst.Selected {
		warnings = append(warnings, "该 JDK 当前是 Lambda 选中的版本，卸载后请重新选择并激活其他 JDK。")
	}
	if inst.Active {
		warnings = append(warnings, "该安装当前处于激活状态，请先切换或取消激活并关闭占用该目录的进程。")
	}
	command := core.ManualRemoveCommand(rt.GOOS, target)
	summary := fmt.Sprintf("该 JDK 安装（%s）位于 Lambda 托管目录之外，Lambda 不会自动删除；请确认路径后手动执行卸载命令。", target)
	return planner.ManualPlan(domain.Plan{
		Provider:          providerID,
		Operation:         "uninstall",
		Title:             "手动卸载 " + name,
		Summary:           summary,
		Warnings:          warnings,
		Destructive:       true,
		TargetDescription: target,
		CreatedAt:         rt.NowTime(),
	}, []string{command}, summary), nil
}

func installationDisplayName(inst domain.Installation, path string) string {
	if name := strings.TrimSpace(inst.Name); name != "" {
		return name
	}
	if version := normalizeVersion(inst.Version); version != "" {
		return "Temurin JDK " + version
	}
	if base := filepath.Base(path); base != "" && base != "." {
		return base
	}
	return "JDK"
}

// managedRelative checks that rawPath is a direct child of
// <ManagedDir>/java and returns its single path component. Both the raw and
// symlink-resolved forms are considered so symlinked roots work correctly.
func managedRelative(rt *core.Runtime, rawPath string) (string, bool) {
	root, err := managedRootDir(rt)
	if err != nil || strings.TrimSpace(rawPath) == "" {
		return "", false
	}
	cleanRaw := filepath.Clean(strings.TrimSpace(rawPath))
	absRaw := cleanRaw
	if abs, err := filepath.Abs(cleanRaw); err == nil {
		absRaw = abs
	}
	roots := []string{root}
	if resolvedRoot := resolveCanonicalPath(root); !core.SamePath(resolvedRoot, root) {
		roots = append(roots, resolvedRoot)
	}
	paths := []string{absRaw}
	if resolvedPath := resolveCanonicalPath(absRaw); !core.SamePath(resolvedPath, absRaw) {
		paths = append(paths, resolvedPath)
	}
	for _, r := range roots {
		for _, p := range paths {
			if !core.IsWithin(r, p) || core.SamePath(r, p) {
				continue
			}
			rel, err := filepath.Rel(r, p)
			if err != nil {
				continue
			}
			if rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
				continue
			}
			if strings.ContainsRune(rel, filepath.Separator) {
				continue
			}
			return rel, true
		}
	}
	return "", false
}
