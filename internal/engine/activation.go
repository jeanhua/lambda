package engine

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
	"github.com/jeanhua/lambda/internal/planner"
	"github.com/jeanhua/lambda/internal/platform"
	"github.com/jeanhua/lambda/internal/store"
)

// activationExtras are user-level PATH/env entries managed by Lambda that are
// not owned by a selected installation (for example doctor optimizations).
type activationExtras struct {
	Path []string
	Env  map[string]string
}

func extrasFromState(st store.State) activationExtras {
	return activationExtras{
		Path: append([]string{}, st.Activation.ExtraPath...),
		Env:  cloneStringMap(st.Activation.ExtraEnv),
	}
}

func stringMapsEqual(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if bv, ok := b[k]; !ok || bv != v {
			return false
		}
	}
	return true
}

func activationUsable(a *domain.Activation) bool {
	if a == nil {
		return false
	}
	for _, d := range a.PathDirs {
		if strings.TrimSpace(d) != "" {
			return true
		}
	}
	return len(a.Env) > 0
}

// activationFor returns the activation spec of an installation, synthesizing
// a PATH-only activation for installations that have an executable but did not
// declare one (system MSVC toolchains need vcvars and are never synthesized).
func activationFor(inst domain.Installation) *domain.Activation {
	if activationUsable(inst.Activation) {
		return inst.Activation
	}
	if inst.Executable != "" && inst.Source != "msvc" {
		dir := filepath.Dir(inst.Executable)
		if dir != "" && dir != "." {
			return &domain.Activation{PathDirs: []string{dir}}
		}
	}
	return nil
}

func cloneInstallation(inst domain.Installation) domain.Installation {
	out := inst
	if inst.Activation != nil {
		act := *inst.Activation
		act.PathDirs = append([]string(nil), inst.Activation.PathDirs...)
		act.Notes = append([]string(nil), inst.Activation.Notes...)
		if inst.Activation.Env != nil {
			act.Env = make(map[string]string, len(inst.Activation.Env))
			for k, v := range inst.Activation.Env {
				act.Env[k] = v
			}
		}
		out.Activation = &act
	}
	if inst.Details != nil {
		out.Details = make(map[string]string, len(inst.Details))
		for k, v := range inst.Details {
			out.Details[k] = v
		}
	}
	out.Notes = append([]string(nil), inst.Notes...)
	return out
}

func cloneSelections(in map[string]domain.Installation) map[string]domain.Installation {
	out := make(map[string]domain.Installation, len(in))
	for k, v := range in {
		out[k] = cloneInstallation(v)
	}
	return out
}

func cloneStringMap(in map[string]string) map[string]string {
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func displayInstallation(inst domain.Installation) string {
	name := strings.TrimSpace(inst.Name)
	if name == "" {
		name = inst.Provider
	}
	if strings.TrimSpace(inst.Version) != "" {
		return name + " " + inst.Version
	}
	return name
}

// computeEnvUpdate derives the complete user environment overlay from the
// desired selections and doctor-managed extras: PATH entries are ordered by
// provider registration order followed by extras, Lambda's previous entries
// are removed and stale environment keys are unset.
func (e *Engine) computeEnvUpdate(state store.State, selections map[string]domain.Installation) platform.EnvUpdate {
	windows := strings.EqualFold(e.Runtime.GOOS, "windows")
	var paths []string
	seenPath := map[string]bool{}
	addPath := func(raw string) {
		d := strings.TrimSpace(raw)
		if d == "" {
			return
		}
		key := core.CanonicalPath(d)
		if seenPath[key] {
			return
		}
		seenPath[key] = true
		paths = append(paths, d)
	}
	set := map[string]string{}
	// Extras are applied first so a selected installation always wins when
	// both manage the same environment key.
	for k, v := range state.Activation.ExtraEnv {
		if strings.TrimSpace(k) == "" {
			continue
		}
		envMapSet(set, k, v, windows)
	}
	for _, pid := range e.sortedProviderIDs(selections) {
		inst, ok := selections[pid]
		if !ok {
			continue
		}
		act := activationFor(inst)
		if act == nil {
			continue
		}
		for _, d := range act.PathDirs {
			addPath(d)
		}
		keys := make([]string, 0, len(act.Env))
		for k := range act.Env {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if strings.TrimSpace(k) == "" {
				continue
			}
			envMapSet(set, k, act.Env[k], windows)
		}
	}
	for _, d := range state.Activation.ExtraPath {
		addPath(d)
	}
	var unset []string
	for k := range state.Activation.Env {
		if _, _, stillSet := envMapGet(set, k, windows); !stillSet {
			unset = append(unset, k)
		}
	}
	sort.Strings(unset)
	return platform.EnvUpdate{
		PathPrepend:  paths,
		PreviousPath: append([]string{}, state.Activation.PathPrefix...),
		Set:          set,
		Unset:        unset,
	}
}

// envMapGet resolves key in m, honoring the case-insensitive environment key
// semantics of Windows when windows is true.
func envMapGet(m map[string]string, key string, windows bool) (string, string, bool) {
	if m == nil {
		return "", "", false
	}
	if v, ok := m[key]; ok {
		return key, v, true
	}
	if !windows {
		return "", "", false
	}
	for k, v := range m {
		if strings.EqualFold(k, key) {
			return k, v, true
		}
	}
	return "", "", false
}

// envMapSet stores key in m, replacing differently-cased variants on Windows.
func envMapSet(m map[string]string, key, value string, windows bool) {
	if m == nil {
		return
	}
	if windows {
		for k := range m {
			if k != key && strings.EqualFold(k, key) {
				delete(m, k)
			}
		}
	}
	m[key] = value
}

// envMapDelete removes key from m and reports whether anything was removed.
func envMapDelete(m map[string]string, key string, windows bool) bool {
	if m == nil {
		return false
	}
	removed := false
	if windows {
		for k := range m {
			if strings.EqualFold(k, key) {
				delete(m, k)
				removed = true
			}
		}
		return removed
	}
	if _, ok := m[key]; ok {
		delete(m, key)
		return true
	}
	return false
}

// mergeRuntimePath applies the same ordering rules as the platform env
// applier to the current process PATH so providers immediately observe the
// environment Lambda just wrote.
func mergeRuntimePath(base string, previousManaged, newManaged []string) string {
	prev := map[string]bool{}
	for _, p := range previousManaged {
		p = strings.TrimSpace(p)
		if p != "" {
			prev[core.CanonicalPath(p)] = true
		}
	}
	var rest []string
	seen := map[string]bool{}
	for _, p := range filepath.SplitList(base) {
		p = strings.Trim(strings.TrimSpace(p), `"`)
		if p == "" {
			continue
		}
		key := core.CanonicalPath(p)
		if prev[key] || seen[key] {
			continue
		}
		seen[key] = true
		rest = append(rest, p)
	}
	var out []string
	added := map[string]bool{}
	for _, p := range newManaged {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		key := core.CanonicalPath(p)
		if added[key] || seen[key] {
			continue
		}
		added[key] = true
		out = append(out, p)
	}
	return strings.Join(append(out, rest...), string(os.PathListSeparator))
}

// applyRuntimeEnvLocked refreshes Runtime's in-memory env overlay after the
// user environment was updated. Unset keys are masked transiently for the
// lifetime of this process; values come from the state overlay, managed
// selection env and the applied update.
func (e *Engine) applyRuntimeEnvLocked(state store.State, update platform.EnvUpdate, appliedPath string) {
	if e.envMask == nil {
		e.envMask = map[string]bool{}
	}
	for _, k := range update.Unset {
		if strings.TrimSpace(k) == "" {
			continue
		}
		if _, stillSet := update.Set[k]; !stillSet {
			e.envMask[k] = true
		}
	}
	for k := range update.Set {
		delete(e.envMask, k)
	}
	ov := cloneStringMap(state.EnvOverrides)
	for k := range e.envMask {
		if _, exists := ov[k]; exists {
			continue
		}
		if _, set := update.Set[k]; set {
			continue
		}
		ov[k] = ""
	}
	for k, v := range update.Set {
		if _, exists := ov[k]; exists {
			continue
		}
		ov[k] = v
	}
	if len(update.PathPrepend) > 0 || len(update.PreviousPath) > 0 || appliedPath != "" {
		pathValue := appliedPath
		if pathValue == "" {
			base := e.Runtime.Getenv("PATH")
			if base == "" {
				base = e.Runtime.Getenv("Path")
			}
			pathValue = mergeRuntimePath(base, update.PreviousPath, update.PathPrepend)
		}
		for k := range ov {
			if strings.EqualFold(k, "PATH") {
				delete(ov, k)
			}
		}
		if pathValue != "" {
			ov["PATH"] = pathValue
		}
	}
	e.Runtime.SetSelections(state.Selections)
	e.Runtime.SetOverrides(ov)
}

func stringSlicesEqual(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func (e *Engine) commitActivationLocked(ctx context.Context, selections map[string]domain.Installation, extras activationExtras, update platform.EnvUpdate, rep planner.Reporter, message string) (domain.PlanResult, error) {
	if err := ctx.Err(); err != nil {
		return domain.PlanResult{}, err
	}
	rep.Progress(20, "正在备份并更新用户环境...")
	applyRes, err := e.Env.Apply(ctx, e.Runtime.Paths, update)
	if err != nil {
		return domain.PlanResult{}, fmt.Errorf("更新用户环境失败: %w", err)
	}
	rep.Progress(70, "正在保存激活状态...")
	now := e.Runtime.NowTime()
	err = e.Store.Mutate(func(st *store.State) error {
		st.Selections = cloneSelections(selections)
		st.Activation.PathPrefix = append([]string{}, update.PathPrepend...)
		st.Activation.Env = cloneStringMap(update.Set)
		st.Activation.ExtraPath = append([]string{}, extras.Path...)
		st.Activation.ExtraEnv = cloneStringMap(extras.Env)
		st.Activation.UpdatedAt = now
		st.Activation.BackupPath = applyRes.BackupPath
		st.Activation.ShellRCPath = applyRes.ShellRCPath
		st.Activation.EnvFile = applyRes.EnvFile
		return nil
	})
	if err != nil {
		return domain.PlanResult{}, fmt.Errorf("用户环境已更新，但保存激活状态失败（原始环境备份: %s）: %w", applyRes.BackupPath, err)
	}
	snap := e.Store.Snapshot()
	e.applyRuntimeEnvLocked(snap, update, applyRes.AppliedPath)

	changed := []string{}
	for _, p := range []string{applyRes.BackupPath, applyRes.EnvFile, applyRes.ShellRCPath} {
		if strings.TrimSpace(p) != "" {
			changed = append(changed, p)
		}
	}
	outputs := map[string]string{}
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
	rep.Progress(100, message)
	return domain.PlanResult{Message: message, ChangedPaths: changed, Outputs: outputs}, nil
}

// PlanActivate builds a previewable plan that makes an installation the
// active Lambda selection by updating the user's PATH and environment.
func (e *Engine) PlanActivate(ctx context.Context, provider, installationID string) (domain.Plan, error) {
	if _, err := e.requireProvider(provider); err != nil {
		return domain.Plan{}, err
	}
	inst, err := e.findInstallation(ctx, provider, installationID)
	if err != nil {
		return domain.Plan{}, err
	}
	act := activationFor(inst)
	if act == nil {
		msg := "该安装不支持自动激活"
		if inst.Activation != nil && len(inst.Activation.Notes) > 0 {
			msg += "：" + strings.Join(inst.Activation.Notes, "；")
		} else if len(inst.Notes) > 0 {
			msg += "：" + strings.Join(inst.Notes, "；")
		}
		return domain.Plan{}, fmt.Errorf("%s", msg)
	}
	state := e.Store.Snapshot()
	selections := cloneSelections(state.Selections)
	instCopy := cloneInstallation(inst)
	if instCopy.Provider == "" {
		instCopy.Provider = provider
	}
	if instCopy.ID == "" {
		instCopy.ID = core.InstallationID(instCopy.Provider, core.CanonicalPath(instCopy.Path))
	}
	instCopy.Activation = act
	instCopy.Selected = true
	instCopy.Active = false
	selections[provider] = instCopy

	update := e.computeEnvUpdate(state, selections)
	update.Reason = "激活 " + displayInstallation(instCopy)
	extras := extrasFromState(state)
	expectedPrev := append([]string{}, state.Activation.PathPrefix...)
	old, hadOld := state.Selections[provider]
	oldID := ""
	if hadOld {
		oldID = old.ID
	}

	var steps []domain.PlanStep
	if hadOld && old.ID != instCopy.ID {
		steps = append(steps, planner.Step("替换当前选择", "activate", old.Path, "low",
			fmt.Sprintf("当前激活的是 %s，将切换到 %s", displayInstallation(old), displayInstallation(instCopy))))
	}
	if len(update.PreviousPath) > 0 {
		steps = append(steps, planner.Step("移除旧的 Lambda PATH 项", "env", strings.Join(update.PreviousPath, "; "), "low",
			"仅移除上一次激活时由 Lambda 前置的目录，其他 PATH 项保持不变。"))
	}
	for _, d := range update.PathPrepend {
		steps = append(steps, planner.Step("前置到用户 PATH", "env", d, "low", "新开的终端和应用会优先使用该目录中的可执行文件。"))
	}
	envKeys := make([]string, 0, len(update.Set))
	for k := range update.Set {
		envKeys = append(envKeys, k)
	}
	sort.Strings(envKeys)
	for _, k := range envKeys {
		steps = append(steps, planner.Step("设置用户环境变量 "+k, "env", k+"="+update.Set[k], "low", "写入当前用户的环境变量（不修改系统级配置，不自动提权）。"))
	}
	if len(update.Unset) > 0 {
		steps = append(steps, planner.Step("移除不再需要的用户环境变量", "env", strings.Join(update.Unset, ", "), "medium",
			"旧值会记录在环境备份中；如该变量原本由你手动设置，可从备份恢复。"))
	}
	steps = append(steps, planner.Step("写入环境备份", "backup", "DataDir/env-backups", "low",
		"修改前先保存原始 PATH 和变量值的 JSON 备份，便于手动恢复。"))

	title := "激活 " + displayInstallation(instCopy)
	if hadOld && old.ID == instCopy.ID {
		title = "重新应用激活：" + displayInstallation(instCopy)
	}
	plan := planner.New(domain.Plan{
		Provider:          provider,
		Operation:         "activate",
		Title:             title,
		Summary:           fmt.Sprintf("将 %s（%s）设为 Lambda 当前选择，并更新用户级 PATH 与环境变量。", displayInstallation(instCopy), instCopy.Path),
		Steps:             steps,
		Warnings:          []string{"修改用户环境变量后，已打开的终端和应用需要重新启动才能读取新值。", "不会自动提升权限，也不会修改系统级环境变量。"},
		RequiresRestart:   true,
		TargetDescription: instCopy.Path,
	}, func(ctx context.Context, rep planner.Reporter) (domain.PlanResult, error) {
		e.activationMu.Lock()
		defer e.activationMu.Unlock()
		cur := e.Store.Snapshot()
		if !stringSlicesEqual(cur.Activation.PathPrefix, expectedPrev) ||
			!stringSlicesEqual(cur.Activation.ExtraPath, extras.Path) ||
			!stringMapsEqual(cur.Activation.ExtraEnv, extras.Env) {
			return domain.PlanResult{}, fmt.Errorf("Lambda 的环境激活状态已发生变化，请重新生成激活方案")
		}
		curID := ""
		if sel, ok := cur.Selections[provider]; ok {
			curID = sel.ID
		}
		if curID != oldID {
			return domain.PlanResult{}, fmt.Errorf("工具链 %s 的当前选择已变化，请重新生成激活方案", provider)
		}
		return e.commitActivationLocked(ctx, selections, extras, update, rep, "已激活 "+displayInstallation(instCopy))
	})
	return e.registerPlan(plan), nil
}

// PlanDeactivate builds a plan that removes a provider's selection and its
// managed PATH/env entries.
func (e *Engine) PlanDeactivate(ctx context.Context, provider string) (domain.Plan, error) {
	if _, err := e.requireProvider(provider); err != nil {
		return domain.Plan{}, err
	}
	state := e.Store.Snapshot()
	old, ok := state.Selections[provider]
	if !ok || old.ID == "" {
		return domain.Plan{}, fmt.Errorf("工具链 %s 当前没有在 Lambda 中激活", provider)
	}
	selections := cloneSelections(state.Selections)
	delete(selections, provider)
	update := e.computeEnvUpdate(state, selections)
	update.Reason = "取消激活 " + displayInstallation(old)
	extras := extrasFromState(state)
	expectedPrev := append([]string{}, state.Activation.PathPrefix...)

	var steps []domain.PlanStep
	if len(update.PreviousPath) > 0 {
		steps = append(steps, planner.Step("移除 Lambda 管理的 PATH 项", "env", strings.Join(update.PreviousPath, "; "), "low",
			"从用户 PATH 中移除此前前置的目录，其余路径保持原有顺序。"))
	}
	for _, d := range update.PathPrepend {
		steps = append(steps, planner.Step("保留其他已激活工具链的 PATH", "env", d, "low", "剩余选择的环境变量会重新应用。"))
	}
	for _, k := range update.Unset {
		steps = append(steps, planner.Step("移除用户环境变量 "+k, "env", k, "medium", "旧值保存在环境备份中。"))
	}
	steps = append(steps, planner.Step("写入环境备份并保存状态", "backup", "DataDir/env-backups", "low", "修改前保存原始用户环境。"))

	plan := planner.New(domain.Plan{
		Provider:          provider,
		Operation:         "deactivate",
		Title:             "取消激活 " + displayInstallation(old),
		Summary:           fmt.Sprintf("取消 Lambda 对 %s（%s）的激活，恢复用户环境到未激活该项的状态。", displayInstallation(old), old.Path),
		Steps:             steps,
		Warnings:          []string{"取消激活后，新终端可能回退到系统默认版本或不包含该工具链；已打开的终端需要重启。"},
		RequiresRestart:   true,
		TargetDescription: old.Path,
	}, func(ctx context.Context, rep planner.Reporter) (domain.PlanResult, error) {
		e.activationMu.Lock()
		defer e.activationMu.Unlock()
		cur := e.Store.Snapshot()
		if !stringSlicesEqual(cur.Activation.PathPrefix, expectedPrev) ||
			!stringSlicesEqual(cur.Activation.ExtraPath, extras.Path) ||
			!stringMapsEqual(cur.Activation.ExtraEnv, extras.Env) {
			return domain.PlanResult{}, fmt.Errorf("Lambda 的环境激活状态已发生变化，请重新生成取消激活方案")
		}
		curSel, exists := cur.Selections[provider]
		if !exists || curSel.ID != old.ID {
			return domain.PlanResult{}, fmt.Errorf("工具链 %s 的当前选择已变化，请重新生成取消激活方案", provider)
		}
		return e.commitActivationLocked(ctx, selections, extras, update, rep, "已取消激活 "+displayInstallation(old))
	})
	return e.registerPlan(plan), nil
}

// activateInstallation is invoked by the engine after an install/upgrade plan
// finishes. The caller must not hold activationMu.
func (e *Engine) activateInstallation(ctx context.Context, inst domain.Installation, rep planner.Reporter) error {
	if strings.TrimSpace(inst.Provider) == "" {
		return fmt.Errorf("安装缺少 provider 信息，无法激活")
	}
	act := activationFor(inst)
	if act == nil {
		return fmt.Errorf("安装未提供可用的激活环境")
	}
	e.activationMu.Lock()
	defer e.activationMu.Unlock()
	state := e.Store.Snapshot()
	instCopy := cloneInstallation(inst)
	if instCopy.ID == "" {
		instCopy.ID = core.InstallationID(instCopy.Provider, core.CanonicalPath(instCopy.Path))
	}
	instCopy.Activation = act
	instCopy.Selected = true
	instCopy.Active = false
	selections := cloneSelections(state.Selections)
	selections[instCopy.Provider] = instCopy
	update := e.computeEnvUpdate(state, selections)
	update.Reason = "激活 " + displayInstallation(instCopy)
	extras := extrasFromState(state)
	_, err := e.commitActivationLocked(ctx, selections, extras, update, rep, "已激活 "+displayInstallation(instCopy))
	if err != nil {
		return err
	}
	return nil
}
