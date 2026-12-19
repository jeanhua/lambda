package engine

import (
	"context"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
	"github.com/jeanhua/lambda/internal/planner"
	"github.com/jeanhua/lambda/internal/platform"
	"github.com/jeanhua/lambda/internal/store"
)

const msvcCaptureTimeout = 20 * time.Second

// PlanDoctorFix builds a previewable optimization plan for the given doctor
// findings. An empty findingIDs selects every automatic fix (one-click
// optimization). Manual findings produce a manual plan that documents the
// commands the user has to run themselves.
func (e *Engine) PlanDoctorFix(ctx context.Context, findingIDs []string) (domain.Plan, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return domain.Plan{}, err
	}
	report, err := e.Doctor(ctx)
	if err != nil {
		return domain.Plan{}, err
	}
	byID := make(map[string]domain.Finding, len(report.Findings))
	for _, f := range report.Findings {
		byID[f.ID] = f
	}

	requested := len(findingIDs) > 0
	selected := make([]domain.Finding, 0, len(report.Findings))
	if requested {
		seen := map[string]bool{}
		var missing []string
		for _, raw := range findingIDs {
			id := strings.TrimSpace(raw)
			if id == "" || seen[id] {
				continue
			}
			seen[id] = true
			f, ok := byID[id]
			if !ok {
				missing = append(missing, id)
				continue
			}
			selected = append(selected, f)
		}
		if len(missing) > 0 {
			return domain.Plan{}, fmt.Errorf("诊断项已过期或不存在：%s；请刷新诊断后重试", strings.Join(missing, "、"))
		}
		if len(selected) == 0 {
			return domain.Plan{}, fmt.Errorf("未选择任何诊断项")
		}
	} else {
		for _, f := range report.Findings {
			if f.Fix != nil && f.Fix.Automatic && f.Fix.Kind != domain.FixKindManual {
				selected = append(selected, f)
			}
		}
		if len(selected) == 0 {
			return domain.Plan{}, fmt.Errorf("当前没有可自动优化的诊断问题")
		}
	}

	var manual []domain.Finding
	var unsupported []string
	for _, f := range selected {
		if f.Fix == nil {
			if len(f.Commands) > 0 {
				manual = append(manual, f)
			} else {
				unsupported = append(unsupported, nonEmpty(f.Title, f.ID))
			}
			continue
		}
		if !f.Fix.Automatic || f.Fix.Kind == domain.FixKindManual {
			manual = append(manual, f)
		}
	}
	if len(unsupported) > 0 {
		return domain.Plan{}, fmt.Errorf("以下诊断项没有可用的优化方案：%s", strings.Join(unsupported, "、"))
	}
	if len(manual) > 0 {
		if len(manual) == len(selected) {
			return e.manualDoctorPlan(selected)
		}
		titles := make([]string, 0, len(manual))
		for _, f := range manual {
			titles = append(titles, nonEmpty(f.Title, f.ID))
		}
		return domain.Plan{}, fmt.Errorf("手动优化项需要单独处理：%s", strings.Join(titles, "、"))
	}

	return e.planAutomaticDoctorFix(ctx, selected, !requested)
}

func nonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

// manualDoctorPlan packages commands from manual doctor findings into a
// non-executable plan for preview and copy/paste.
func (e *Engine) manualDoctorPlan(findings []domain.Finding) (domain.Plan, error) {
	var commands []string
	seen := map[string]bool{}
	var titles, summaries []string
	provider := ""
	if len(findings) == 1 {
		provider = findings[0].Provider
	}
	for _, f := range findings {
		var cmds []string
		if f.Fix != nil && len(f.Fix.Commands) > 0 {
			cmds = f.Fix.Commands
		} else {
			cmds = f.Commands
		}
		if len(cmds) == 0 {
			return domain.Plan{}, fmt.Errorf("诊断项「%s」没有可执行的手动优化命令", nonEmpty(f.Title, f.ID))
		}
		for _, c := range cmds {
			c = strings.TrimSpace(c)
			if c == "" || seen[c] {
				continue
			}
			seen[c] = true
			commands = append(commands, c)
		}
		titles = append(titles, nonEmpty(f.Title, f.ID))
		summary := ""
		if f.Fix != nil {
			summary = strings.TrimSpace(f.Fix.Summary)
		}
		if summary == "" {
			summary = strings.TrimSpace(f.Suggestion)
		}
		if summary != "" {
			summaries = append(summaries, summary)
		}
	}
	title := "手动优化：" + findings[0].Title
	if len(findings) > 1 {
		title = fmt.Sprintf("手动优化 %d 项诊断问题", len(findings))
	}
	summary := strings.Join(summaries, "；")
	if summary == "" {
		summary = "以下优化需要你手动执行命令，Lambda 不会自动修改系统或用户环境。"
	}
	plan := domain.Plan{
		Provider:          provider,
		Operation:         "doctor.optimize",
		Title:             title,
		Summary:           summary,
		Warnings:          []string{"该优化需要你在终端中手动执行命令，Lambda 不会自动提权或修改系统。"},
		TargetDescription: strings.Join(titles, "；"),
	}
	return e.registerPlan(planner.ManualPlan(plan, commands, summary)), nil
}

// planAutomaticDoctorFix combines automatic fixes into a single executable
// plan. Structural fixes (activate/deactivate) are applied to the model first
// so later environment fixes can detect conflicts against the final
// selections.
func (e *Engine) planAutomaticDoctorFix(ctx context.Context, selected []domain.Finding, lenient bool) (domain.Plan, error) {
	state := e.Store.Snapshot()
	expectedActivation := state.Activation
	expectedSelections := cloneSelections(state.Selections)
	expectedRoots := append([]string{}, state.Settings.WorkspaceRoots...)

	windows := strings.EqualFold(e.Runtime.GOOS, "windows")
	selections := cloneSelections(state.Selections)
	extras := extrasFromState(state)
	roots := append([]string{}, expectedRoots...)

	var steps []domain.PlanStep
	var warnings []string
	appliedTitles := []string{}
	skipped := 0
	envTouched := false
	workspaceChanged := false
	explicitUnset := []string{}

	skip := func(format string, args ...any) {
		skipped++
		warnings = append(warnings, fmt.Sprintf(format, args...))
	}
	fail := func(format string, args ...any) (domain.Plan, error) {
		return domain.Plan{}, fmt.Errorf(format, args...)
	}
	riskOf := func(fix domain.FindingFix) string {
		if r := strings.TrimSpace(fix.Risk); r != "" {
			return r
		}
		return "low"
	}
	stepTitleOf := func(f domain.Finding, fix domain.FindingFix) string {
		if l := strings.TrimSpace(fix.Label); l != "" {
			return l
		}
		if t := strings.TrimSpace(f.Title); t != "" {
			return t
		}
		return "优化诊断问题"
	}
	descriptionOf := func(f domain.Finding, fix domain.FindingFix) string {
		desc := strings.TrimSpace(fix.Summary)
		if desc == "" {
			desc = strings.TrimSpace(f.Suggestion)
		}
		title := strings.TrimSpace(f.Title)
		if title == "" {
			return desc
		}
		if desc == "" {
			return title
		}
		return title + "：" + desc
	}
	providerOf := func(f domain.Finding, fix domain.FindingFix) string {
		if p := strings.TrimSpace(fix.Provider); p != "" {
			return p
		}
		return strings.TrimSpace(f.Provider)
	}
	addExtraPath := func(raw string) bool {
		d := strings.Trim(strings.TrimSpace(raw), `"`)
		if d == "" {
			return false
		}
		key := core.CanonicalPath(d)
		for _, existing := range extras.Path {
			if core.CanonicalPath(strings.Trim(strings.TrimSpace(existing), `"`)) == key {
				return false
			}
		}
		extras.Path = append(extras.Path, d)
		return true
	}
	selectionEnvOwner := func(key string) (string, string, bool) {
		for _, pid := range e.sortedProviderIDs(selections) {
			inst, ok := selections[pid]
			if !ok {
				continue
			}
			act := activationFor(inst)
			if act == nil || len(act.Env) == 0 {
				continue
			}
			if _, v, ok := envMapGet(act.Env, key, windows); ok {
				return pid, v, true
			}
		}
		return "", "", false
	}
	record := func(f domain.Finding, step domain.PlanStep) {
		appliedTitles = append(appliedTitles, nonEmpty(f.Title, step.Title))
		steps = append(steps, step)
	}

	// Pass 1: structural selection changes.
	for _, f := range selected {
		fix := f.Fix
		if fix == nil {
			return e.unsupportedFix(f)
		}
		switch fix.Kind {
		case domain.FixKindActivate:
			provider := providerOf(f, *fix)
			if provider == "" || strings.TrimSpace(fix.InstallationID) == "" {
				if lenient {
					skip("跳过「%s」：缺少工具链或安装标识", nonEmpty(f.Title, f.ID))
					continue
				}
				return fail("诊断项「%s」缺少工具链或安装标识", nonEmpty(f.Title, f.ID))
			}
			inst, err := e.findInstallation(ctx, provider, fix.InstallationID)
			if err != nil {
				if lenient {
					skip("跳过「%s」：%v", nonEmpty(f.Title, f.ID), err)
					continue
				}
				return fail("无法准备优化「%s」：%v", nonEmpty(f.Title, f.ID), err)
			}
			act := activationFor(inst)
			if act == nil {
				if lenient {
					skip("跳过「%s」：该安装不支持自动激活", nonEmpty(f.Title, f.ID))
					continue
				}
				return fail("安装 %s 未提供可用的激活环境，无法自动激活", displayInstallation(inst))
			}
			instCopy := cloneInstallation(inst)
			instCopy.Provider = provider
			if instCopy.ID == "" {
				instCopy.ID = core.InstallationID(provider, core.CanonicalPath(instCopy.Path))
			}
			instCopy.Activation = act
			instCopy.Selected = true
			instCopy.Active = false
			selections[provider] = instCopy
			envTouched = true
			record(f, planner.Step(
				stepTitleOf(f, *fix),
				"activate",
				instCopy.Path,
				riskOf(*fix),
				descriptionOf(f, *fix),
			))
		case domain.FixKindDeactivate:
			provider := providerOf(f, *fix)
			old, ok := selections[provider]
			if !ok || strings.TrimSpace(old.ID) == "" {
				if lenient {
					skip("跳过「%s」：工具链 %s 当前没有激活记录", nonEmpty(f.Title, f.ID), provider)
					continue
				}
				return fail("工具链 %s 当前没有激活记录", provider)
			}
			delete(selections, provider)
			envTouched = true
			record(f, planner.Step(
				stepTitleOf(f, *fix),
				"deactivate",
				old.Path,
				riskOf(*fix),
				descriptionOf(f, *fix),
			))
		}
	}

	// Pass 2: workspace, environment and MSVC fixes in selection order.
	for _, f := range selected {
		fix := f.Fix
		if fix == nil {
			continue
		}
		switch fix.Kind {
		case domain.FixKindActivate, domain.FixKindDeactivate, domain.FixKindManual:
			continue
		case domain.FixKindWorkspaceRemove:
			root := strings.Trim(strings.TrimSpace(fix.WorkspaceRoot), `"`)
			if root == "" {
				if lenient {
					skip("跳过「%s」：工作区路径为空", nonEmpty(f.Title, f.ID))
					continue
				}
				return fail("诊断项「%s」缺少工作区路径", nonEmpty(f.Title, f.ID))
			}
			filtered := make([]string, 0, len(roots))
			removed := false
			for _, existing := range roots {
				if existing == root || core.SamePath(existing, root) {
					removed = true
					continue
				}
				filtered = append(filtered, existing)
			}
			if !removed {
				if lenient {
					skip("跳过「%s」：工作区目录 %s 不在当前设置中", nonEmpty(f.Title, f.ID), root)
					continue
				}
				return fail("工作区目录 %s 不在当前设置中，请刷新诊断后重试", root)
			}
			roots = filtered
			workspaceChanged = true
			record(f, planner.Step(
				stepTitleOf(f, *fix),
				"config",
				root,
				riskOf(*fix),
				descriptionOf(f, *fix),
			))
		case domain.FixKindEnv:
			fixChanged := false
			var details []string
			for _, raw := range fix.PathAdd {
				d := strings.Trim(strings.TrimSpace(raw), `"`)
				if d == "" {
					continue
				}
				if addExtraPath(d) {
					fixChanged = true
					envTouched = true
					details = append(details, d)
				}
			}
			setKeys := make([]string, 0, len(fix.EnvSet))
			for k := range fix.EnvSet {
				setKeys = append(setKeys, k)
			}
			sort.Strings(setKeys)
			for _, rawKey := range setKeys {
				key := strings.TrimSpace(rawKey)
				if key == "" {
					continue
				}
				value := fix.EnvSet[rawKey]
				if owner, ownerVal, ok := selectionEnvOwner(key); ok {
					if ownerVal != value {
						msg := fmt.Sprintf("环境变量 %s 由已激活的工具链 %s 管理，无法通过诊断优化修改", key, owner)
						if lenient {
							skip("跳过「%s」：%s", nonEmpty(f.Title, f.ID), msg)
							continue
						}
						return fail("%s", msg)
					}
					// The active selection already provides the desired value;
					// re-applying the environment keeps registry and overlay in sync.
					fixChanged = true
					envTouched = true
					details = append(details, key+"="+value+"（由激活项提供）")
					continue
				}
				envMapSet(extras.Env, key, value, windows)
				fixChanged = true
				envTouched = true
				details = append(details, key+"="+value)
			}
			for _, rawKey := range fix.EnvUnset {
				key := strings.TrimSpace(rawKey)
				if key == "" {
					continue
				}
				if strings.EqualFold(key, "PATH") {
					msg := "不能移除 PATH 环境变量"
					if lenient {
						skip("跳过「%s」：%s", nonEmpty(f.Title, f.ID), msg)
						continue
					}
					return fail("%s", msg)
				}
				if owner, _, ok := selectionEnvOwner(key); ok {
					msg := fmt.Sprintf("环境变量 %s 由已激活的工具链 %s 管理，无法移除", key, owner)
					if lenient {
						skip("跳过「%s」：%s", nonEmpty(f.Title, f.ID), msg)
						continue
					}
					return fail("%s", msg)
				}
				removedExtra := envMapDelete(extras.Env, key, windows)
				addedUnset := false
				found := false
				for _, u := range explicitUnset {
					if envKeysEqual(u, key, windows) {
						found = true
						break
					}
				}
				if !found {
					explicitUnset = append(explicitUnset, key)
					addedUnset = true
				}
				if removedExtra || addedUnset {
					fixChanged = true
					envTouched = true
					details = append(details, "移除 "+key)
				}
			}
			if !fixChanged {
				if lenient {
					skip("跳过「%s」：目标配置已生效或无需修改", nonEmpty(f.Title, f.ID))
					continue
				}
				return fail("诊断项「%s」当前无需修改，请刷新诊断后重试", nonEmpty(f.Title, f.ID))
			}
			record(f, planner.Step(
				stepTitleOf(f, *fix),
				"env",
				strings.Join(details, "; "),
				riskOf(*fix),
				descriptionOf(f, *fix),
			))
		case domain.FixKindMsvcEnv:
			cap, err := captureMSVCEnvironment(ctx, e.Runtime, fix.Vcvars)
			if err != nil {
				if lenient {
					skip("跳过「%s」（%s）：%v", stepTitleOf(f, *fix), nonEmpty(f.Title, f.ID), err)
					continue
				}
				return fail("无法准备 MSVC 环境优化：%v", err)
			}
			msvcChanged := false
			var appliedKeys []string
			keys := make([]string, 0, len(cap.Env))
			for k := range cap.Env {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, key := range keys {
				value := cap.Env[key]
				if owner, ownerVal, ok := selectionEnvOwner(key); ok {
					if ownerVal != value {
						msg := fmt.Sprintf("环境变量 %s 由已激活的工具链 %s 管理，无法写入 MSVC 环境", key, owner)
						if lenient {
							skip("跳过「%s」中的 %s：%s", nonEmpty(f.Title, f.ID), key, msg)
							continue
						}
						return fail("%s", msg)
					}
					msvcChanged = true
					envTouched = true
					appliedKeys = append(appliedKeys, key+"（由激活项提供）")
					continue
				}
				envMapSet(extras.Env, key, value, windows)
				msvcChanged = true
				envTouched = true
				appliedKeys = append(appliedKeys, key)
			}
			var addedDirs []string
			for _, raw := range cap.PathDirs {
				d := strings.Trim(strings.TrimSpace(raw), `"`)
				if d == "" {
					continue
				}
				if addExtraPath(d) {
					msvcChanged = true
					envTouched = true
					addedDirs = append(addedDirs, d)
				}
			}
			if !msvcChanged {
				if lenient {
					skip("跳过「%s」：vcvars 未提供可应用的 MSVC 环境变量", nonEmpty(f.Title, f.ID))
					continue
				}
				return fail("vcvars 未提供可应用的 MSVC 环境变量")
			}
			record(f, planner.Step(
				stepTitleOf(f, *fix),
				"env",
				strings.TrimSpace(fix.Vcvars),
				riskOf(*fix),
				descriptionOf(f, *fix),
			))
			if len(appliedKeys) > 0 {
				steps = append(steps, planner.Step(
					"写入 MSVC 环境变量",
					"env",
					strings.Join(appliedKeys, ", "),
					riskOf(*fix),
					"写入当前用户环境变量（不修改系统级配置）；旧值保存在环境备份 JSON 中。",
				))
			}
			if len(addedDirs) > 0 {
				steps = append(steps, planner.Step(
					"前置 MSVC 工具目录到用户 PATH",
					"env",
					strings.Join(addedDirs, "; "),
					riskOf(*fix),
					"新开的终端和应用可以直接运行 cl.exe 与相关构建工具。",
				))
			}
		default:
			msg := fmt.Sprintf("不支持的优化类型 %q", fix.Kind)
			if lenient {
				skip("跳过「%s」：%s", nonEmpty(f.Title, f.ID), msg)
				continue
			}
			return fail("诊断项「%s」：%s", nonEmpty(f.Title, f.ID), msg)
		}
	}

	if len(appliedTitles) == 0 {
		if len(warnings) > 0 {
			return fail("没有可应用的优化：%s", strings.Join(warnings, "；"))
		}
		return fail("没有可应用的优化操作")
	}

	envChanged := envTouched ||
		!stringSlicesEqual(extras.Path, expectedActivation.ExtraPath) ||
		!stringMapsEqual(extras.Env, expectedActivation.ExtraEnv) ||
		!selectionsEquivalent(selections, expectedSelections)

	title := fmt.Sprintf("优化 %d 项诊断问题", len(appliedTitles))
	summary := fmt.Sprintf("应用 %d 项诊断优化：%s", len(appliedTitles), strings.Join(appliedTitles, "、"))
	provider := ""
	if len(selected) == 1 && len(appliedTitles) == 1 {
		provider = selected[0].Provider
		title = "优化：" + nonEmpty(selected[0].Title, selected[0].ID)
		summary = strings.TrimSpace(selected[0].Suggestion)
		if selected[0].Fix != nil && strings.TrimSpace(selected[0].Fix.Summary) != "" {
			summary = strings.TrimSpace(selected[0].Fix.Summary)
		}
		if summary == "" {
			summary = appliedTitles[0]
		}
	}

	var update platform.EnvUpdate
	if envChanged {
		proposed := state
		proposed.Activation.ExtraPath = append([]string{}, extras.Path...)
		proposed.Activation.ExtraEnv = cloneStringMap(extras.Env)
		update = e.computeEnvUpdate(proposed, selections)
		for _, key := range explicitUnset {
			if _, _, stillSet := envMapGet(update.Set, key, windows); stillSet {
				// A later fix set this key; the set takes precedence over a
				// stale unset request.
				continue
			}
			dup := false
			for _, existing := range update.Unset {
				if envKeysEqual(existing, key, windows) {
					dup = true
					break
				}
			}
			if !dup {
				update.Unset = append(update.Unset, key)
			}
		}
		sort.Strings(update.Unset)
		update.Reason = title
	}

	allWarnings := append([]string{}, warnings...)
	if envChanged {
		allWarnings = append(allWarnings,
			"修改用户环境变量后，已打开的终端和应用需要重新启动才能读取新值。",
			"不会自动提升权限，也不会修改系统级环境变量；变更前的值保存在环境备份中。",
		)
	}
	if workspaceChanged {
		allWarnings = append(allWarnings, "工作区优化仅修改 Lambda 设置，不会删除磁盘上的任何目录或文件。")
	}
	if len(allWarnings) == 0 {
		allWarnings = []string{"仅修改 Lambda 管理的配置，不会删除磁盘上的用户文件。"}
	}
	if envChanged {
		steps = append(steps, planner.Step(
			"写入环境备份",
			"backup",
			"DataDir/env-backups",
			"low",
			"修改前保存原始用户 PATH 与环境变量的 JSON 备份，便于手动恢复。",
		))
	}
	if workspaceChanged {
		steps = append(steps, planner.Step(
			"保存工作区设置",
			"config",
			"state.json",
			"low",
			"从 Lambda 设置中移除不可用的工作区路径。",
		))
	}

	plan := planner.New(domain.Plan{
		Provider:          provider,
		Operation:         "doctor.optimize",
		Title:             title,
		Summary:           summary,
		Warnings:          allWarnings,
		RequiresRestart:   envChanged,
		TargetDescription: strings.Join(appliedTitles, "；"),
		Steps:             steps,
	}, func(ctx context.Context, rep planner.Reporter) (domain.PlanResult, error) {
		if err := ctx.Err(); err != nil {
			return domain.PlanResult{}, err
		}
		e.activationMu.Lock()
		defer e.activationMu.Unlock()
		cur := e.Store.Snapshot()
		if !doctorStateMatches(cur, expectedActivation, expectedSelections, expectedRoots, workspaceChanged) {
			return domain.PlanResult{}, fmt.Errorf("Lambda 的工具链与环境状态已发生变化，请重新生成优化方案")
		}
		var applyRes platform.EnvApplyResult
		if envChanged {
			if err := ctx.Err(); err != nil {
				return domain.PlanResult{}, err
			}
			rep.Progress(20, "正在备份并更新用户环境...")
			var err error
			applyRes, err = e.Env.Apply(ctx, e.Runtime.Paths, update)
			if err != nil {
				return domain.PlanResult{}, fmt.Errorf("更新用户环境失败: %w", err)
			}
		}
		rep.Progress(65, "正在保存设置与激活状态...")
		now := e.Runtime.NowTime()
		err := e.Store.Mutate(func(st *store.State) error {
			if !doctorStateMatches(*st, expectedActivation, expectedSelections, expectedRoots, workspaceChanged) {
				return fmt.Errorf("Lambda 的工具链与环境状态已发生变化，请重新生成优化方案")
			}
			if envChanged {
				st.Selections = cloneSelections(selections)
				st.Activation.PathPrefix = append([]string{}, update.PathPrepend...)
				st.Activation.Env = cloneStringMap(update.Set)
				st.Activation.ExtraPath = append([]string{}, extras.Path...)
				st.Activation.ExtraEnv = cloneStringMap(extras.Env)
				st.Activation.UpdatedAt = now
				st.Activation.BackupPath = applyRes.BackupPath
				st.Activation.ShellRCPath = applyRes.ShellRCPath
				st.Activation.EnvFile = applyRes.EnvFile
			}
			if workspaceChanged {
				st.Settings.WorkspaceRoots = append([]string{}, roots...)
			}
			return nil
		})
		if err != nil {
			if envChanged && applyRes.BackupPath != "" {
				return domain.PlanResult{}, fmt.Errorf("用户环境已更新，但保存状态失败（原始环境备份: %s）: %w", applyRes.BackupPath, err)
			}
			return domain.PlanResult{}, err
		}
		if envChanged {
			snap := e.Store.Snapshot()
			e.applyRuntimeEnvLocked(snap, update, applyRes.AppliedPath)
		}

		changed := []string{}
		outputs := map[string]string{
			"optimized": strconv.Itoa(len(appliedTitles)),
		}
		if skipped > 0 {
			outputs["skipped"] = strconv.Itoa(skipped)
		}
		if workspaceChanged {
			outputs["workspaceRoots"] = strconv.Itoa(len(roots))
		}
		for _, p := range []string{applyRes.BackupPath, applyRes.EnvFile, applyRes.ShellRCPath} {
			if strings.TrimSpace(p) != "" {
				changed = append(changed, p)
			}
		}
		if applyRes.BackupPath != "" {
			outputs["backup"] = applyRes.BackupPath
		}
		if applyRes.EnvFile != "" {
			outputs["envFile"] = applyRes.EnvFile
		}
		if applyRes.ShellRCPath != "" {
			outputs["shellRc"] = applyRes.ShellRCPath
		}
		for i, note := range applyRes.Notes {
			rep.Log("info", note)
			outputs[fmt.Sprintf("note%d", i+1)] = note
		}
		rep.Progress(90, "正在刷新 Lambda 运行环境...")
		message := "已优化：" + appliedTitles[0]
		if len(appliedTitles) > 1 {
			message = fmt.Sprintf("已完成 %d 项诊断优化", len(appliedTitles))
		}
		if skipped > 0 {
			message += fmt.Sprintf("；另有 %d 项已跳过", skipped)
		}
		rep.Progress(100, message)
		return domain.PlanResult{Message: message, ChangedPaths: changed, Outputs: outputs}, nil
	})
	return e.registerPlan(plan), nil
}

func (e *Engine) unsupportedFix(f domain.Finding) (domain.Plan, error) {
	return domain.Plan{}, fmt.Errorf("诊断项「%s」没有可用的优化方案", nonEmpty(f.Title, f.ID))
}

// doctorStateMatches checks that the snapshot still equals the state the plan
// was built against, preventing stale plans from clobbering concurrent edits.
func doctorStateMatches(cur store.State, expectedActivation store.ActivationState, expectedSelections map[string]domain.Installation, expectedRoots []string, workspaceChanged bool) bool {
	if !stringSlicesEqual(cur.Activation.PathPrefix, expectedActivation.PathPrefix) ||
		!stringMapsEqual(cur.Activation.Env, expectedActivation.Env) ||
		!stringSlicesEqual(cur.Activation.ExtraPath, expectedActivation.ExtraPath) ||
		!stringMapsEqual(cur.Activation.ExtraEnv, expectedActivation.ExtraEnv) ||
		!selectionsEquivalent(cur.Selections, expectedSelections) {
		return false
	}
	if workspaceChanged && !stringSlicesEqual(cur.Settings.WorkspaceRoots, expectedRoots) {
		return false
	}
	return true
}

func selectionsEquivalent(a, b map[string]domain.Installation) bool {
	if len(a) != len(b) {
		return false
	}
	for pid, ia := range a {
		ib, ok := b[pid]
		if !ok {
			return false
		}
		if ia.ID != ib.ID || ia.Path != ib.Path || ia.Version != ib.Version || ia.Provider != ib.Provider {
			return false
		}
		if !activationEquivalent(ia.Activation, ib.Activation) {
			return false
		}
	}
	return true
}

func activationEquivalent(a, b *domain.Activation) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return stringSlicesEqual(a.PathDirs, b.PathDirs) && stringMapsEqual(a.Env, b.Env)
}

func envKeysEqual(a, b string, windows bool) bool {
	if windows {
		return strings.EqualFold(a, b)
	}
	return a == b
}

// msvcCapture holds the environment variables and PATH directories added by
// Visual Studio's vcvars batch script.
type msvcCapture struct {
	Env      map[string]string
	PathDirs []string
}

// msvcCaptureEnvKeys is the whitelist of vcvars variables persisted to the
// user environment. Everything else in `set` output (temporary vars, secrets
// injected by user profiles) is intentionally discarded.
var msvcCaptureEnvKeys = []string{
	"INCLUDE",
	"LIB",
	"LIBPATH",
	"EXTERNAL_INCLUDE",
	"VCINSTALLDIR",
	"VCToolsInstallDir",
	"VCToolsVersion",
	"VSINSTALLDIR",
	"VisualStudioVersion",
	"VSCMD_VER",
	"DevEnvDir",
	"WindowsSdkDir",
	"WindowsSDKVersion",
	"WindowsSDKLibVersion",
	"WindowsSdkBinPath",
	"WindowsSdkVerBinPath",
	"UniversalCRTSdkDir",
	"UCRTVersion",
	"ExtensionSdkDir",
	"FrameworkDir",
	"FrameworkVersion",
	"FrameworkVersion64",
	"MSBuildSDKsPath",
	"MSBuildExtensionsPath",
	"MSBuildToolsPath",
	"VCTargetsPath",
	"Platform",
}

// captureMSVCEnvironment runs vcvars in cmd.exe with UTF-16 output and parses
// the resulting environment. A Windows-only raw command line is used because
// nested quoting of batch script paths does not survive Go's standard
// argument escaping.
func captureMSVCEnvironment(ctx context.Context, rt *core.Runtime, vcvars string) (msvcCapture, error) {
	vcvars = strings.Trim(strings.TrimSpace(vcvars), `"`)
	if vcvars == "" {
		return msvcCapture{}, fmt.Errorf("vcvars 脚本路径为空")
	}
	if rt == nil {
		return msvcCapture{}, fmt.Errorf("运行时不可用")
	}
	if !strings.EqualFold(rt.GOOS, "windows") {
		return msvcCapture{}, fmt.Errorf("MSVC 环境配置仅支持 Windows")
	}
	if strings.ContainsAny(vcvars, "\"\r\n") {
		return msvcCapture{}, fmt.Errorf("vcvars 路径包含非法字符")
	}
	switch strings.ToLower(filepath.Ext(vcvars)) {
	case ".bat", ".cmd":
	default:
		return msvcCapture{}, fmt.Errorf("vcvars 脚本必须是 .bat 或 .cmd 文件：%s", vcvars)
	}
	info, err := os.Stat(vcvars)
	if err != nil {
		return msvcCapture{}, fmt.Errorf("未找到 MSVC 环境脚本 %s: %w", vcvars, err)
	}
	if info.IsDir() {
		return msvcCapture{}, fmt.Errorf("MSVC 环境脚本路径是目录：%s", vcvars)
	}
	line := `cmd.exe /u /d /s /c "call "` + vcvars + `" >nul && set"`
	cctx, cancel := context.WithTimeout(ctx, msvcCaptureTimeout)
	defer cancel()
	res, err := rt.Exec.Run(cctx, core.ExecRequest{
		Command:        "cmd.exe",
		RawCommandLine: line,
		Timeout:        msvcCaptureTimeout,
	})
	if err != nil {
		msg := strings.TrimSpace(res.Stderr)
		if msg == "" {
			msg = err.Error()
		}
		return msvcCapture{}, fmt.Errorf("执行 %s 失败: %s", filepath.Base(vcvars), msg)
	}
	if len(res.Stdout) > 4<<20 {
		return msvcCapture{}, fmt.Errorf("vcvars 输出过大（%d 字节）", len(res.Stdout))
	}
	cap, err := parseMSVCEnvironment(res.Stdout, rt.Getenv("PATH"))
	if err != nil {
		return msvcCapture{}, err
	}
	return cap, nil
}

// parseMSVCEnvironment parses the `set` output captured from cmd.exe /u.
// fallbackPath is used as the pre-vcvars PATH when __VSCMD_PREINIT_PATH is
// absent.
func parseMSVCEnvironment(output, fallbackPath string) (msvcCapture, error) {
	text := decodeMSVCOutput(output)
	values := map[string]string{}
	for _, rawLine := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		line := strings.TrimRight(rawLine, "\r")
		if line == "" {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok || key == "" || strings.HasPrefix(key, "=") {
			continue
		}
		values[strings.ToLower(key)] = value
	}
	pathValue, ok := values["path"]
	if !ok || strings.TrimSpace(pathValue) == "" {
		return msvcCapture{}, fmt.Errorf("vcvars 输出中缺少 PATH")
	}
	baseValue := fallbackPath
	if pre, ok := values["__vscmd_preinit_path"]; ok && strings.TrimSpace(pre) != "" {
		baseValue = pre
	}
	baseSet := map[string]bool{}
	for _, dir := range splitWindowsPath(baseValue) {
		baseSet[core.CanonicalPath(dir)] = true
	}
	var pathDirs []string
	seen := map[string]bool{}
	for _, dir := range splitWindowsPath(pathValue) {
		key := core.CanonicalPath(dir)
		if baseSet[key] || seen[key] {
			continue
		}
		seen[key] = true
		pathDirs = append(pathDirs, dir)
	}
	env := map[string]string{}
	for _, canonical := range msvcCaptureEnvKeys {
		value, ok := values[strings.ToLower(canonical)]
		if !ok || strings.TrimSpace(value) == "" {
			continue
		}
		env[canonical] = value
	}
	if len(env) == 0 && len(pathDirs) == 0 {
		return msvcCapture{}, fmt.Errorf("vcvars 未返回 MSVC 环境变量")
	}
	return msvcCapture{Env: env, PathDirs: pathDirs}, nil
}

func splitWindowsPath(value string) []string {
	var out []string
	for _, raw := range strings.Split(value, ";") {
		dir := strings.TrimSpace(raw)
		dir = strings.Trim(dir, `"`)
		dir = strings.TrimSpace(dir)
		if dir == "" {
			continue
		}
		out = append(out, dir)
	}
	return out
}

// decodeMSVCOutput decodes UTF-16LE output produced by cmd.exe /u, falling
// back to the raw string when the output is not UTF-16LE.
func decodeMSVCOutput(raw string) string {
	if raw == "" {
		return ""
	}
	b := []byte(raw)
	bom := len(b) >= 2 && b[0] == 0xFF && b[1] == 0xFE
	if !bom && !looksLikeUTF16LE(b) {
		return raw
	}
	if bom {
		b = b[2:]
	}
	if len(b)%2 == 1 {
		b = b[:len(b)-1]
	}
	u := make([]uint16, len(b)/2)
	for i := range u {
		u[i] = binary.LittleEndian.Uint16(b[2*i:])
	}
	return string(utf16.Decode(u))
}

func looksLikeUTF16LE(b []byte) bool {
	if len(b) < 4 || len(b)%2 != 0 {
		return false
	}
	sample := len(b)
	if sample > 4096 {
		sample = 4096
	}
	pairs := sample / 2
	zeros := 0
	for i := 0; i < pairs; i++ {
		if b[2*i+1] == 0 {
			zeros++
		}
	}
	return zeros*2 >= pairs
}
