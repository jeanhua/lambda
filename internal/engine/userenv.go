package engine

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
	"github.com/jeanhua/lambda/internal/planner"
	"github.com/jeanhua/lambda/internal/store"
)

// selectionEnvOwner reports whether a currently selected installation provides
// the environment key through its activation spec.
func (e *Engine) selectionEnvOwner(selections map[string]domain.Installation, key string) (string, string, bool) {
	windows := strings.EqualFold(e.Runtime.GOOS, "windows")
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

// applyUserEnvChange updates user-level environment variables on behalf of a
// provider plan (for example when a Go config value is overridden by an OS
// environment variable). It uses the same backup/state/overlay pipeline as
// activation, never touches system-level variables, and refuses keys managed by
// an active toolchain selection.
func (e *Engine) applyUserEnvChange(ctx context.Context, change core.UserEnvUpdate) ([]string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	windows := strings.EqualFold(e.Runtime.GOOS, "windows")

	e.activationMu.Lock()
	defer e.activationMu.Unlock()

	state := e.Store.Snapshot()
	extras := extrasFromState(state)
	changedSomething := false

	var explicitUnset []string
	for _, rawKey := range change.Unset {
		key := strings.TrimSpace(rawKey)
		if key == "" {
			continue
		}
		if strings.EqualFold(key, "PATH") {
			return nil, fmt.Errorf("不能通过该操作移除 PATH 环境变量")
		}
		if owner, _, ok := e.selectionEnvOwner(state.Selections, key); ok {
			return nil, fmt.Errorf("环境变量 %s 由已激活的工具链 %s 管理，无法移除", key, owner)
		}
		if envMapDelete(extras.Env, key, windows) {
			changedSomething = true
		}
		if !envKeysEqualContains(explicitUnset, key, windows) {
			explicitUnset = append(explicitUnset, key)
		}
		changedSomething = true
	}

	setKeys := make([]string, 0, len(change.Set))
	for rawKey := range change.Set {
		setKeys = append(setKeys, rawKey)
	}
	sort.Strings(setKeys)
	for _, rawKey := range setKeys {
		key := strings.TrimSpace(rawKey)
		if key == "" {
			continue
		}
		if strings.EqualFold(key, "PATH") {
			return nil, fmt.Errorf("不能通过该操作修改 PATH 环境变量")
		}
		if owner, _, ok := e.selectionEnvOwner(state.Selections, key); ok {
			return nil, fmt.Errorf("环境变量 %s 由已激活的工具链 %s 管理，无法修改", key, owner)
		}
		value := strings.TrimSpace(change.Set[rawKey])
		if value == "" {
			if envMapDelete(extras.Env, key, windows) {
				changedSomething = true
			}
			if !envKeysEqualContains(explicitUnset, key, windows) {
				explicitUnset = append(explicitUnset, key)
			}
			changedSomething = true
			continue
		}
		envMapSet(extras.Env, key, value, windows)
		changedSomething = true
	}
	if !changedSomething {
		return nil, nil
	}

	proposed := state
	proposed.Activation.ExtraEnv = cloneStringMap(extras.Env)
	update := e.computeEnvUpdate(proposed, proposed.Selections)
	for _, key := range explicitUnset {
		if _, _, stillSet := envMapGet(update.Set, key, windows); stillSet {
			continue
		}
		found := false
		for _, existing := range update.Unset {
			if envKeysEqual(existing, key, windows) {
				found = true
				break
			}
		}
		if !found {
			update.Unset = append(update.Unset, key)
		}
	}
	sort.Strings(update.Unset)
	update.Reason = strings.TrimSpace(change.Reason)
	if update.Reason == "" {
		update.Reason = "更新用户环境变量"
	}

	applyRes, err := e.Env.Apply(ctx, e.Runtime.Paths, update)
	if err != nil {
		return nil, fmt.Errorf("更新用户环境变量失败: %w", err)
	}
	now := e.Runtime.NowTime()
	err = e.Store.Mutate(func(st *store.State) error {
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
		return nil, fmt.Errorf("用户环境变量已更新，但保存状态失败（原始环境备份: %s）: %w", applyRes.BackupPath, err)
	}
	snap := e.Store.Snapshot()
	e.applyRuntimeEnvLocked(snap, update, applyRes.AppliedPath)

	changed := []string{}
	for _, p := range []string{applyRes.BackupPath, applyRes.EnvFile, applyRes.ShellRCPath} {
		if strings.TrimSpace(p) != "" {
			changed = append(changed, p)
		}
	}
	return changed, nil
}

func envKeysEqualContains(keys []string, key string, windows bool) bool {
	for _, existing := range keys {
		if envKeysEqual(existing, key, windows) {
			return true
		}
	}
	return false
}

func isValidUserEnvKey(key string) bool {
	if key == "" {
		return false
	}
	for i := 0; i < len(key); i++ {
		c := key[i]
		if (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || c == '_' {
			continue
		}
		if i > 0 && c >= '0' && c <= '9' {
			continue
		}
		return false
	}
	return true
}

// PlanSetUserEnv builds a plan that sets or clears a single user-level
// environment variable. It never touches system-level variables and refuses
// keys currently owned by an activated installation.
func (e *Engine) PlanSetUserEnv(ctx context.Context, req domain.UserEnvSetRequest) (domain.Plan, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return domain.Plan{}, err
	}
	key := strings.TrimSpace(req.Key)
	if !isValidUserEnvKey(key) {
		return domain.Plan{}, fmt.Errorf("无效的环境变量名称 %q", req.Key)
	}
	if strings.EqualFold(key, "PATH") {
		return domain.Plan{}, fmt.Errorf("不能通过该操作修改 PATH 环境变量")
	}
	value := strings.TrimSpace(req.Value)
	if strings.ContainsAny(value, "\r\n\x00") {
		return domain.Plan{}, fmt.Errorf("环境变量值不能包含换行或空字符")
	}
	windows := strings.EqualFold(e.Runtime.GOOS, "windows")
	snap := e.Store.Snapshot()
	if owner, _, ok := e.selectionEnvOwner(snap.Selections, key); ok {
		return domain.Plan{}, fmt.Errorf("环境变量 %s 由已激活的工具链 %s 管理，请先移除激活或切换工具链后再配置", key, owner)
	}
	_, persisted, hasPersisted := envMapGet(snap.Activation.ExtraEnv, key, windows)
	if value == "" {
		if !hasPersisted {
			_, _, overrideSet := envMapGet(snap.EnvOverrides, key, windows)
			if strings.TrimSpace(e.Runtime.Getenv(key)) == "" && !overrideSet {
				return domain.Plan{}, fmt.Errorf("配置没有变化")
			}
		}
	} else if hasPersisted && strings.TrimSpace(persisted) == value {
		return domain.Plan{}, fmt.Errorf("配置没有变化")
	}

	reason := strings.TrimSpace(req.Reason)
	if reason == "" {
		reason = "配置用户环境变量 " + key
	}
	title := "配置环境变量: " + key
	summary := fmt.Sprintf("将当前用户环境变量 %s 设置为 %s（不修改系统级配置）。", key, value)
	stepDesc := fmt.Sprintf("%s: %q → %q", key, strings.TrimSpace(e.Runtime.Getenv(key)), value)
	if value == "" {
		title = "移除环境变量: " + key
		summary = fmt.Sprintf("从当前用户环境变量中移除 %s（不修改系统级配置）。", key)
		stepDesc = fmt.Sprintf("移除用户环境变量 %s（当前值：%q）", key, strings.TrimSpace(e.Runtime.Getenv(key)))
	}
	plan := planner.New(domain.Plan{
		Provider:          "",
		Operation:         "env.set",
		Title:             title,
		Summary:           summary,
		Warnings:          []string{"将修改当前用户环境变量（不修改系统级配置）；已打开的终端需要重新启动才能生效。"},
		Steps:             []domain.PlanStep{planner.Step("更新用户环境变量", "env", key, "low", stepDesc)},
		RequiresRestart:   true,
		TargetDescription: key,
	}, func(ctx context.Context, rep planner.Reporter) (domain.PlanResult, error) {
		if err := ctx.Err(); err != nil {
			return domain.PlanResult{}, err
		}
		rep.Progress(20, "正在更新用户环境变量...")
		update := core.UserEnvUpdate{Reason: reason}
		if value == "" {
			update.Unset = []string{key}
		} else {
			update.Set = map[string]string{key: value}
		}
		paths, err := e.applyUserEnvChange(ctx, update)
		if err != nil {
			return domain.PlanResult{}, err
		}
		msg := fmt.Sprintf("已将用户环境变量 %s 设置为 %s", key, value)
		if value == "" {
			msg = fmt.Sprintf("已移除用户环境变量 %s", key)
		}
		rep.Progress(100, msg)
		return domain.PlanResult{Message: msg, ChangedPaths: paths}, nil
	})
	return e.registerPlan(plan), nil
}

// applyRelocatedEnv points an environment-keyed storage directory (for
// example CARGO_HOME, RUSTUP_HOME, PIP_CACHE_DIR or NUGET_PACKAGES) at newRoot.
// It updates the matching user environment variable, rewrites paths of the
// selected installation owned by provider and updates the in-process overlay.
// The returned rollback restores the previous user environment and selection
// paths if post-apply verification fails.
func (e *Engine) applyRelocatedEnv(ctx context.Context, provider, envKey, oldRoot, newRoot, reason string) ([]string, func(context.Context) error, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	windows := strings.EqualFold(e.Runtime.GOOS, "windows")
	e.activationMu.Lock()
	prevState := e.Store.Snapshot()
	extras := extrasFromState(prevState)
	selections := cloneSelections(prevState.Selections)
	for pid, inst := range selections {
		if provider != "" && pid != provider {
			continue
		}
		selections[pid] = remapInstallationForDataDir(inst, pid, oldRoot, newRoot)
	}
	envMapSet(extras.Env, envKey, newRoot, windows)

	proposed := prevState
	proposed.Selections = selections
	proposed.Activation.ExtraEnv = cloneStringMap(extras.Env)
	update := e.computeEnvUpdate(proposed, proposed.Selections)
	envMapSet(update.Set, envKey, newRoot, windows)
	filtered := update.Unset[:0]
	for _, k := range update.Unset {
		if envKeysEqual(k, envKey, windows) {
			continue
		}
		filtered = append(filtered, k)
	}
	update.Unset = filtered
	update.Reason = strings.TrimSpace(reason)
	if update.Reason == "" {
		update.Reason = "迁移目录"
	}

	applyRes, err := e.Env.Apply(ctx, e.Runtime.Paths, update)
	if err != nil {
		e.activationMu.Unlock()
		return nil, nil, fmt.Errorf("更新用户环境变量失败: %w", err)
	}
	now := e.Runtime.NowTime()
	if err := e.Store.Mutate(func(st *store.State) error {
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
	}); err != nil {
		e.activationMu.Unlock()
		return nil, nil, fmt.Errorf("用户环境变量已更新，但保存状态失败（原始环境备份: %s）: %w", applyRes.BackupPath, err)
	}
	snap := e.Store.Snapshot()
	e.applyRuntimeEnvLocked(snap, update, applyRes.AppliedPath)
	e.activationMu.Unlock()

	changed := []string{}
	for _, p := range []string{applyRes.BackupPath, applyRes.EnvFile, applyRes.ShellRCPath} {
		if strings.TrimSpace(p) != "" {
			changed = append(changed, p)
		}
	}
	rollback := func(rctx context.Context) error {
		if rctx == nil {
			rctx = context.Background()
		}
		e.activationMu.Lock()
		defer e.activationMu.Unlock()
		restore := e.computeEnvUpdate(prevState, prevState.Selections)
		if _, _, stillSet := envMapGet(restore.Set, envKey, windows); !stillSet {
			if oldKey, oldVal, had := envMapGet(prevState.Activation.Env, envKey, windows); had && strings.TrimSpace(oldVal) != "" {
				envMapSet(restore.Set, oldKey, oldVal, windows)
			} else if !envKeysEqualContains(restore.Unset, envKey, windows) {
				restore.Unset = append(restore.Unset, envKey)
			}
		}
		restore.Reason = "回滚目录迁移的环境变量"
		applyRes2, err := e.Env.Apply(rctx, e.Runtime.Paths, restore)
		if err != nil {
			return fmt.Errorf("回滚用户环境变量失败: %w", err)
		}
		now := e.Runtime.NowTime()
		if err := e.Store.Mutate(func(st *store.State) error {
			st.Selections = cloneSelections(prevState.Selections)
			st.Activation.PathPrefix = append([]string{}, restore.PathPrepend...)
			st.Activation.Env = cloneStringMap(restore.Set)
			st.Activation.ExtraPath = append([]string{}, prevState.Activation.ExtraPath...)
			st.Activation.ExtraEnv = cloneStringMap(prevState.Activation.ExtraEnv)
			st.Activation.UpdatedAt = now
			st.Activation.BackupPath = applyRes2.BackupPath
			st.Activation.ShellRCPath = applyRes2.ShellRCPath
			st.Activation.EnvFile = applyRes2.EnvFile
			return nil
		}); err != nil {
			return fmt.Errorf("回滚状态失败: %w", err)
		}
		snap := e.Store.Snapshot()
		e.applyRuntimeEnvLocked(snap, restore, applyRes2.AppliedPath)
		return nil
	}
	return changed, rollback, nil
}
