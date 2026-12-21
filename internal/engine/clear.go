package engine

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
	"github.com/jeanhua/lambda/internal/fsutil"
	"github.com/jeanhua/lambda/internal/planner"
	"github.com/jeanhua/lambda/internal/store"
)

// clearCategoryOrder is the canonical order used for plan steps and
// execution, independent of the order categories appear in the request.
var clearCategoryOrder = []string{
	domain.ClearDataTasks,
	domain.ClearDataSnapshots,
	domain.ClearDataQuarantine,
	domain.ClearDataDownloads,
	domain.ClearDataSettings,
}

type clearCategoryInfo struct {
	title       string
	description string
	stepTitle   string
	risk        string
}

var clearCategoryCatalog = map[string]clearCategoryInfo{
	domain.ClearDataTasks: {
		title:       "任务记录",
		description: "已完成任务的历史记录、日志与方案快照",
		stepTitle:   "清空任务记录",
		risk:        "high",
	},
	domain.ClearDataSnapshots: {
		title:       "配置快照",
		description: "配置修改前自动保存的快照文件，清空后无法恢复历史配置",
		stepTitle:   "清空配置快照",
		risk:        "high",
	},
	domain.ClearDataQuarantine: {
		title:       "隔离区",
		description: "清理时移入隔离区的文件与索引，删除后不可恢复",
		stepTitle:   "清空隔离区",
		risk:        "high",
	},
	domain.ClearDataDownloads: {
		title:       "下载缓存",
		description: "已下载的安装包缓存，后续安装会重新下载",
		stepTitle:   "清空下载缓存",
		risk:        "medium",
	},
	domain.ClearDataSettings: {
		title:       "本地设置",
		description: "工作区根目录与手动检测目录设置",
		stepTitle:   "重置本地设置",
		risk:        "medium",
	},
}

func normalizeClearCategories(input []string) ([]string, error) {
	selected := map[string]bool{}
	for _, raw := range input {
		id := strings.ToLower(strings.TrimSpace(raw))
		if id == "" {
			continue
		}
		if _, ok := clearCategoryCatalog[id]; !ok {
			return nil, fmt.Errorf("未知的清空类别 %q", raw)
		}
		selected[id] = true
	}
	if len(selected) == 0 {
		return nil, fmt.Errorf("请至少选择一个要清空的数据类别")
	}
	out := make([]string, 0, len(selected))
	for _, id := range clearCategoryOrder {
		if selected[id] {
			out = append(out, id)
		}
	}
	return out, nil
}

// clearCategoryPath returns the directory removed for a category, or "" for
// settings which only resets persisted preference fields.
func clearCategoryPath(paths core.Paths, category string) string {
	switch category {
	case domain.ClearDataTasks:
		return paths.TasksDir
	case domain.ClearDataSnapshots:
		return paths.SnapshotsDir
	case domain.ClearDataQuarantine:
		return paths.QuarantineDir
	case domain.ClearDataDownloads:
		return paths.DownloadsDir
	default:
		return ""
	}
}

// resolveClearDir validates that a category directory lives inside Lambda's
// own data/cache tree and cannot expose user or managed toolchain data.
func (e *Engine) resolveClearDir(category string) (string, error) {
	paths := e.Runtime.Paths
	raw := clearCategoryPath(paths, category)
	root := paths.DataDir
	if category == domain.ClearDataDownloads {
		root = paths.CacheDir
	}
	if strings.TrimSpace(raw) == "" {
		return "", fmt.Errorf("待清空目录为空")
	}
	abs, err := filepath.Abs(raw)
	if err != nil {
		return "", fmt.Errorf("无效的清空目录 %q: %w", raw, err)
	}
	clean := filepath.Clean(abs)
	if isRootPath(clean) {
		return "", fmt.Errorf("拒绝清空根目录 %s", clean)
	}
	protected := []string{
		paths.Home,
		paths.ConfigDir,
		paths.DataDir,
		paths.CacheDir,
		paths.ManagedDir,
		paths.StateFile,
		paths.ConfigFile,
		paths.EnvFile,
	}
	for _, p := range protected {
		if strings.TrimSpace(p) == "" {
			continue
		}
		if core.SamePath(clean, p) {
			return "", fmt.Errorf("拒绝清空受保护路径 %s", clean)
		}
		if core.IsWithin(clean, p) {
			return "", fmt.Errorf("拒绝清空包含受保护路径的目录 %s", clean)
		}
	}
	for _, p := range []string{paths.ConfigDir, paths.ManagedDir} {
		if strings.TrimSpace(p) != "" && core.IsWithin(p, clean) {
			return "", fmt.Errorf("拒绝清空 Lambda 配置或托管工具链目录 %s", clean)
		}
	}
	if strings.TrimSpace(root) == "" || core.SamePath(root, clean) || !core.IsWithin(root, clean) {
		return "", fmt.Errorf("清空目录 %s 不在 Lambda 数据目录内，拒绝操作", clean)
	}
	if info, err := os.Lstat(clean); err == nil && info.Mode()&os.ModeSymlink != 0 {
		return "", fmt.Errorf("清空目录 %s 是符号链接，拒绝操作", clean)
	}
	return clean, nil
}

func clearDirectoryContents(ctx context.Context, dir string) error {
	info, err := os.Lstat(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("无法检查目录 %s: %w", dir, err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("目录 %s 是符号链接，拒绝清空", dir)
	}
	if !info.IsDir() {
		return fmt.Errorf("路径不是目录: %s", dir)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return fmt.Errorf("读取目录 %s 失败: %w", dir, err)
	}
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		full := filepath.Join(dir, entry.Name())
		if err := fsutil.SafeRemoveAll(full); err != nil {
			return fmt.Errorf("删除 %s 失败: %w", full, err)
		}
	}
	return nil
}

// PlanClearData builds a destructive plan that permanently wipes the selected
// local data categories. Planning is strictly read-only; all deletion happens
// inside Apply. Managed toolchains, active selections, user environment
// changes and configuration files are never cleared.
func (e *Engine) PlanClearData(ctx context.Context, req domain.ClearDataRequest) (domain.Plan, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return domain.Plan{}, err
	}
	categories, err := normalizeClearCategories(req.Categories)
	if err != nil {
		return domain.Plan{}, err
	}
	selectedSet := map[string]bool{}
	for _, id := range categories {
		selectedSet[id] = true
	}
	if selectedSet[domain.ClearDataTasks] && e.Tasks.ActiveCount() > 0 {
		return domain.Plan{}, fmt.Errorf("当前有正在执行或排队的任务，请等待任务结束后再清空任务记录")
	}
	steps := make([]domain.PlanStep, 0, len(categories))
	titles := make([]string, 0, len(categories))
	changedDirs := make([]string, 0, len(categories))
	for _, category := range categories {
		info := clearCategoryCatalog[category]
		titles = append(titles, info.title)
		desc := info.description
		if category == domain.ClearDataSettings {
			steps = append(steps, planner.Step(info.stepTitle, "reset", e.Runtime.Paths.StateFile, info.risk, desc))
			continue
		}
		dir, err := e.resolveClearDir(category)
		if err != nil {
			return domain.Plan{}, err
		}
		changedDirs = append(changedDirs, dir)
		if category == domain.ClearDataTasks {
			desc += "；正在执行的任务及其记录会保留"
		}
		steps = append(steps, planner.Step(info.stepTitle, "delete", dir, info.risk, desc))
	}
	warnings := []string{"所选数据将从磁盘永久删除，无法通过 Lambda 恢复，请确认后再执行。"}
	if selectedSet[domain.ClearDataTasks] {
		warnings = append(warnings, "清空任务记录会同时删除历史方案快照，之前的任务详情将无法再查看。")
	}
	if selectedSet[domain.ClearDataQuarantine] {
		warnings = append(warnings, "隔离区中的文件是清理时保留的原始数据，清空后无法恢复。")
	}
	if selectedSet[domain.ClearDataSettings] {
		warnings = append(warnings, "重置设置会清空工作区根目录和手动检测目录，不影响已安装工具链与激活环境。")
	}
	summary := fmt.Sprintf("永久清空：%s。", strings.Join(titles, "、"))
	plan := planner.New(domain.Plan{
		Operation:         "settings.clear-data",
		Title:             "清空 Lambda 本地数据",
		Summary:           summary,
		Steps:             steps,
		Warnings:          warnings,
		Destructive:       true,
		TargetDescription: fmt.Sprintf("%d 项本地数据", len(categories)),
	}, func(ctx context.Context, rep planner.Reporter) (domain.PlanResult, error) {
		if ctx == nil {
			ctx = context.Background()
		}
		changed := append([]string{}, changedDirs...)
		total := len(categories)
		for i, category := range categories {
			if err := ctx.Err(); err != nil {
				return domain.PlanResult{ChangedPaths: changed}, err
			}
			info := clearCategoryCatalog[category]
			rep.Progress(5+(i*90)/total, "正在"+info.stepTitle+"...")
			if err := e.clearDataCategory(ctx, category, rep); err != nil {
				return domain.PlanResult{ChangedPaths: changed}, err
			}
			rep.Log("info", "已清空: "+info.title)
		}
		rep.Progress(100, "所选数据已清空")
		return domain.PlanResult{Message: "已清空所选本地数据", ChangedPaths: changed}, nil
	})
	return e.registerPlan(plan), nil
}

func (e *Engine) clearDataCategory(ctx context.Context, category string, rep planner.Reporter) error {
	switch category {
	case domain.ClearDataTasks:
		removed, err := e.Tasks.ClearHistory()
		if err != nil {
			return fmt.Errorf("清空任务记录失败: %w", err)
		}
		rep.Log("info", fmt.Sprintf("已删除 %d 条历史任务记录", removed))
		return nil
	case domain.ClearDataSnapshots:
		dir, err := e.resolveClearDir(category)
		if err != nil {
			return err
		}
		if err := e.Snapshots.Clear(); err != nil {
			return err
		}
		if err := clearDirectoryContents(ctx, dir); err != nil {
			return fmt.Errorf("清空配置快照失败: %w", err)
		}
		return nil
	case domain.ClearDataQuarantine:
		dir, err := e.resolveClearDir(category)
		if err != nil {
			return err
		}
		e.quarantineMu.Lock()
		defer e.quarantineMu.Unlock()
		if err := clearDirectoryContents(ctx, dir); err != nil {
			return fmt.Errorf("清空隔离区失败: %w", err)
		}
		return nil
	case domain.ClearDataDownloads:
		dir, err := e.resolveClearDir(category)
		if err != nil {
			return err
		}
		if err := clearDirectoryContents(ctx, dir); err != nil {
			return fmt.Errorf("清空下载缓存失败: %w", err)
		}
		e.InvalidateDepsCache()
		return nil
	case domain.ClearDataSettings:
		e.activationMu.Lock()
		err := e.Store.Mutate(func(st *store.State) error {
			st.Settings.WorkspaceRoots = []string{}
			st.Settings.ScanDirs = map[string][]string{}
			return nil
		})
		e.activationMu.Unlock()
		if err != nil {
			return fmt.Errorf("重置本地设置失败: %w", err)
		}
		e.Runtime.SetScanDirs(nil)
		e.InvalidateDepsCache()
		return nil
	default:
		return fmt.Errorf("未知的清空类别 %q", category)
	}
}
