package engine

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/jeanhua/lambda/internal/config"
	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
	"github.com/jeanhua/lambda/internal/fsutil"
	"github.com/jeanhua/lambda/internal/planner"
)

func (e *Engine) configTargets(ctx context.Context) ([]*config.Target, []string) {
	var out []*config.Target
	var warnings []string
	seen := map[string]bool{}
	for _, p := range e.Registry.Providers() {
		cs, ok := p.(core.ConfigSource)
		if !ok {
			continue
		}
		targets, err := cs.ConfigTargets(ctx, e.Runtime)
		if err != nil {
			warnings = append(warnings, fmt.Sprintf("%s 配置目标枚举失败: %v", p.Info().Name, err))
			continue
		}
		for _, t := range targets {
			if t == nil || strings.TrimSpace(t.Info.ID) == "" {
				continue
			}
			if seen[t.Info.ID] {
				warnings = append(warnings, fmt.Sprintf("配置目标 %s 重复，已忽略后者", t.Info.ID))
				continue
			}
			seen[t.Info.ID] = true
			if t.Info.Provider == "" {
				t.Info.Provider = p.Info().ID
			}
			out = append(out, t)
		}
	}
	return out, warnings
}

func (e *Engine) findConfigTarget(ctx context.Context, targetID string) (*config.Target, error) {
	targetID = strings.TrimSpace(targetID)
	if targetID == "" {
		return nil, fmt.Errorf("配置目标 ID 不能为空")
	}
	targets, _ := e.configTargets(ctx)
	for _, t := range targets {
		if t.Info.ID == targetID {
			return t, nil
		}
	}
	return nil, fmt.Errorf("未找到配置目标 %q（相关工具链可能尚未安装）", targetID)
}

// ConfigList returns every discovered configuration target with its field
// schema and presets, enabling dynamic GUI forms without provider-specific UI.
func (e *Engine) ConfigList(ctx context.Context) ([]domain.ConfigTargetInfo, error) {
	targets, _ := e.configTargets(ctx)
	out := make([]domain.ConfigTargetInfo, 0, len(targets))
	for _, t := range targets {
		out = append(out, t.Info)
	}
	return out, nil
}

// ConfigState reads the current effective values of a target.
func (e *Engine) ConfigState(ctx context.Context, targetID string) (domain.ConfigState, error) {
	t, err := e.findConfigTarget(ctx, targetID)
	if err != nil {
		return domain.ConfigState{}, err
	}
	return t.State(ctx)
}

// PlanConfigSet builds a plan that merges a preset and/or custom values and
// validates them without modifying any file.
func (e *Engine) PlanConfigSet(ctx context.Context, req domain.ConfigSetRequest) (domain.Plan, error) {
	t, err := e.findConfigTarget(ctx, req.TargetID)
	if err != nil {
		return domain.Plan{}, err
	}
	allowed := map[string]bool{}
	for _, f := range t.Info.Fields {
		allowed[f.Key] = true
	}
	for k := range req.Values {
		if !allowed[k] {
			return domain.Plan{}, fmt.Errorf("配置目标 %s 不存在配置项 %q", req.TargetID, k)
		}
	}
	state, err := t.State(ctx)
	if err != nil {
		return domain.Plan{}, err
	}
	desired, err := config.MergePreset(state.Values, t.Info.Presets, req.PresetID, req.Values)
	if err != nil {
		return domain.Plan{}, err
	}
	plan, err := t.PlanWrite(ctx, desired)
	if err != nil {
		return domain.Plan{}, err
	}
	if plan == nil {
		return domain.Plan{}, fmt.Errorf("配置目标 %s 未返回写入方案", req.TargetID)
	}
	if plan.Provider == "" {
		plan.Provider = t.Info.Provider
	}
	if plan.Operation == "" {
		plan.Operation = "config.apply"
	}
	if plan.Title == "" {
		plan.Title = "应用配置: " + t.Info.Name
	}
	if plan.TargetDescription == "" {
		plan.TargetDescription = t.Info.Path
	}
	if len(plan.SnapshotPaths) == 0 && strings.TrimSpace(t.Info.Path) != "" {
		plan.SnapshotPaths = []string{t.Info.Path}
	}
	plan.SnapshotTargetID = t.Info.ID
	if plan.SnapshotReason == "" {
		plan.SnapshotReason = "应用配置前自动备份"
	}
	return e.registerPlan(plan), nil
}

// ConfigTest probes connectivity for a configuration target.
func (e *Engine) ConfigTest(ctx context.Context, req domain.ConfigTestRequest) (domain.ConnectivityResult, error) {
	t, err := e.findConfigTarget(ctx, req.TargetID)
	if err != nil {
		return domain.ConnectivityResult{}, err
	}
	res := t.TestValues(ctx, req.Values)
	if res.TargetID == "" {
		res.TargetID = t.Info.ID
	}
	if res.TestedAt.IsZero() {
		res.TestedAt = e.Runtime.NowTime()
	}
	return res, nil
}

// ConfigSnapshots lists snapshots newest first, optionally filtered by target.
func (e *Engine) ConfigSnapshots(ctx context.Context, targetID string) ([]domain.ConfigSnapshot, error) {
	list, err := e.Snapshots.List(targetID)
	if err != nil {
		return nil, err
	}
	if list == nil {
		list = []domain.ConfigSnapshot{}
	}
	return list, nil
}

// PlanRestoreSnapshot builds a plan that restores a configuration file from a
// snapshot. The restore itself takes a fresh snapshot first.
func (e *Engine) PlanRestoreSnapshot(ctx context.Context, snapshotID string) (domain.Plan, error) {
	meta, content, mode, err := e.Snapshots.Read(snapshotID)
	if err != nil {
		return domain.Plan{}, err
	}
	if strings.TrimSpace(meta.Path) == "" {
		return domain.Plan{}, fmt.Errorf("快照 %s 没有关联的文件路径", snapshotID)
	}
	path := meta.Path
	var steps []domain.PlanStep
	if meta.Missing {
		steps = append(steps, planner.Step("移除当前文件", "config", path, "medium", "快照生成时该文件不存在；恢复将删除后来创建的文件。"))
	} else {
		steps = append(steps, planner.Step("恢复配置内容", "config", path, "low", fmt.Sprintf("从快照 %s 恢复 %d 字节内容，保留原文件权限。", meta.ID, len(content))))
	}
	steps = append(steps, planner.Step("恢复前自动快照当前文件", "backup", path, "low", "当前内容会先保存到快照区，恢复操作本身也可以撤销。"))

	plan := planner.New(domain.Plan{
		Provider:          meta.Provider,
		Operation:         "config.restore",
		Title:             "恢复配置快照 " + meta.ID,
		Summary:           fmt.Sprintf("将 %s 恢复到 %s 的快照状态。", path, meta.CreatedAt.Format("2006-01-02 15:04:05")),
		Steps:             steps,
		Warnings:          []string{"恢复会覆盖当前配置文件，请确认没有未保存的手动修改。"},
		Destructive:       false,
		TargetDescription: path,
	}, func(ctx context.Context, rep planner.Reporter) (domain.PlanResult, error) {
		if err := ctx.Err(); err != nil {
			return domain.PlanResult{}, err
		}
		rep.Progress(20, "正在恢复配置...")
		if meta.Missing {
			if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
				return domain.PlanResult{}, fmt.Errorf("移除文件失败: %w", err)
			}
			if _, err := os.Stat(path); err == nil {
				return domain.PlanResult{}, fmt.Errorf("恢复失败：文件 %s 仍然存在", path)
			} else if !errors.Is(err, os.ErrNotExist) {
				return domain.PlanResult{}, err
			}
		} else {
			perm := mode
			if perm == 0 {
				perm = 0o644
			}
			if err := fsutil.AtomicWriteFile(path, content, perm); err != nil {
				return domain.PlanResult{}, fmt.Errorf("写入配置失败: %w", err)
			}
			got, err := os.ReadFile(path)
			if err != nil {
				return domain.PlanResult{}, fmt.Errorf("回读配置失败: %w", err)
			}
			if !bytes.Equal(got, content) {
				return domain.PlanResult{}, fmt.Errorf("恢复后回读校验失败")
			}
		}
		rep.Progress(100, "快照已恢复")
		return domain.PlanResult{Message: "已恢复配置快照 " + meta.ID, ChangedPaths: []string{path}}, nil
	})
	plan.SnapshotPaths = []string{path}
	plan.SnapshotReason = "恢复快照前自动备份"
	plan.SnapshotTargetID = meta.TargetID
	return e.registerPlan(plan), nil
}

// ConfigExport collects current configuration values into a portable bundle.
// Sensitive fields are blanked unless includeSecrets is true.
func (e *Engine) ConfigExport(ctx context.Context, includeSecrets bool) (domain.ConfigExport, error) {
	targets, _ := e.configTargets(ctx)
	out := domain.ConfigExport{
		SchemaVersion:  1,
		AppVersion:     e.Runtime.AppVersion,
		ExportedAt:     e.Runtime.NowTime(),
		IncludeSecrets: includeSecrets,
		Targets:        []domain.ConfigExportTarget{},
	}
	for _, t := range targets {
		st, err := t.State(ctx)
		if err != nil {
			continue
		}
		values := make(map[string]string, len(st.Values))
		for k, v := range st.Values {
			values[k] = v
		}
		if !includeSecrets {
			for _, f := range t.Info.Fields {
				if f.Sensitive {
					values[f.Key] = ""
				}
			}
		}
		out.Targets = append(out.Targets, domain.ConfigExportTarget{
			TargetID: t.Info.ID,
			Provider: t.Info.Provider,
			Values:   values,
		})
	}
	return out, nil
}

// PlanConfigImport validates an exported bundle and builds one combined plan
// that applies all known targets, snapshotting each file before writing.
func (e *Engine) PlanConfigImport(ctx context.Context, bundle domain.ConfigExport) (domain.Plan, error) {
	if bundle.SchemaVersion > 1 {
		return domain.Plan{}, fmt.Errorf("不支持的导出包版本 %d", bundle.SchemaVersion)
	}
	if len(bundle.Targets) == 0 {
		return domain.Plan{}, fmt.Errorf("导入包中没有配置目标")
	}
	localTargets, _ := e.configTargets(ctx)
	localByID := map[string]*config.Target{}
	for _, t := range localTargets {
		localByID[t.Info.ID] = t
	}
	var subplans []*planner.Plan
	var combinedSteps []domain.PlanStep
	var warnings []string
	for _, bt := range bundle.Targets {
		id := strings.TrimSpace(bt.TargetID)
		if id == "" {
			continue
		}
		local, ok := localByID[id]
		if !ok {
			warnings = append(warnings, fmt.Sprintf("配置目标 %s 在本机不存在，已跳过", id))
			continue
		}
		state, err := local.State(ctx)
		if err != nil {
			return domain.Plan{}, fmt.Errorf("读取配置目标 %s 当前配置失败: %w", id, err)
		}
		fields := map[string]domain.ConfigField{}
		for _, f := range local.Info.Fields {
			fields[f.Key] = f
		}
		desired := make(map[string]string, len(state.Values))
		for k, v := range state.Values {
			desired[k] = v
		}
		for k, v := range bt.Values {
			f, known := fields[k]
			if !known {
				warnings = append(warnings, fmt.Sprintf("目标 %s 的配置项 %q 在本机不存在，已忽略", id, k))
				continue
			}
			if f.Sensitive && strings.TrimSpace(v) == "" {
				// Blank sensitive values in export bundles mean "not exported"; keep local value.
				continue
			}
			desired[k] = v
		}
		sp, err := local.PlanWrite(ctx, desired)
		if err != nil {
			if strings.Contains(err.Error(), "没有变化") {
				continue
			}
			return domain.Plan{}, fmt.Errorf("生成配置目标 %s 的导入方案失败: %w", id, err)
		}
		if sp == nil {
			continue
		}
		if len(sp.SnapshotPaths) == 0 && strings.TrimSpace(local.Info.Path) != "" {
			sp.SnapshotPaths = []string{local.Info.Path}
		}
		if sp.SnapshotTargetID == "" {
			sp.SnapshotTargetID = local.Info.ID
		}
		if sp.SnapshotReason == "" {
			sp.SnapshotReason = "导入配置前自动备份"
		}
		subplans = append(subplans, sp)
		combinedSteps = append(combinedSteps, planner.Step("导入配置: "+local.Info.Name, "config", local.Info.Path, "low", sp.Summary))
		for _, s := range sp.Steps {
			st := s
			st.Title = local.Info.Name + "：" + s.Title
			combinedSteps = append(combinedSteps, st)
		}
	}
	if len(subplans) == 0 {
		if len(warnings) > 0 {
			return domain.Plan{}, fmt.Errorf("没有需要应用的配置变更（%s）", strings.Join(warnings, "；"))
		}
		return domain.Plan{}, fmt.Errorf("没有需要应用的配置变更")
	}
	warnings = append(warnings, "导入的配置可能需要重启相关工具或新开终端后生效。")
	subCopy := append([]*planner.Plan(nil), subplans...)
	plan := planner.New(domain.Plan{
		Provider:          "config",
		Operation:         "config.import",
		Title:             fmt.Sprintf("导入配置（%d 个目标）", len(subCopy)),
		Summary:           fmt.Sprintf("将导入包中的配置应用到本机 %d 个配置目标，写入前自动为每个文件创建快照。", len(subCopy)),
		Steps:             combinedSteps,
		Warnings:          warnings,
		TargetDescription: fmt.Sprintf("%d 个配置目标", len(subCopy)),
	}, func(ctx context.Context, rep planner.Reporter) (domain.PlanResult, error) {
		total := len(subCopy)
		changed := []string{}
		for i, sp := range subCopy {
			if err := ctx.Err(); err != nil {
				return domain.PlanResult{}, err
			}
			from := i * 100 / total
			to := (i + 1) * 100 / total
			rep.Progress(from, "正在导入: "+sp.Title)
			for _, pth := range sp.SnapshotPaths {
				if strings.TrimSpace(pth) == "" {
					continue
				}
				targetID := sp.SnapshotTargetID
				if targetID == "" {
					targetID = "config"
				}
				reason := sp.SnapshotReason
				if reason == "" {
					reason = "导入配置前自动备份"
				}
				if _, err := e.Snapshots.Create(targetID, pth, reason); err != nil {
					return domain.PlanResult{}, fmt.Errorf("为 %s 创建快照失败: %w", pth, err)
				}
			}
			sr := &scaledReporter{base: rep, from: from, to: to}
			res, err := sp.Apply(ctx, sr)
			if err != nil {
				return domain.PlanResult{}, fmt.Errorf("导入 %s 失败: %w", sp.Title, err)
			}
			changed = append(changed, res.ChangedPaths...)
		}
		rep.Progress(100, "配置导入完成")
		return domain.PlanResult{
			Message:      fmt.Sprintf("已导入 %d 个配置目标", total),
			ChangedPaths: changed,
		}, nil
	})
	return e.registerPlan(plan), nil
}

// scaledReporter maps a sub-plan's 0-100 progress into a segment of the
// parent task's range while forwarding log lines unchanged.
type scaledReporter struct {
	base     planner.Reporter
	from, to int
}

func (s *scaledReporter) Progress(percent int, message string) {
	if percent < 0 {
		percent = 0
	}
	if percent > 100 {
		percent = 100
	}
	s.base.Progress(s.from+(s.to-s.from)*percent/100, message)
}

func (s *scaledReporter) Log(level, message string) {
	s.base.Log(level, message)
}

var _ planner.Reporter = (*scaledReporter)(nil)
