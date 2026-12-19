package engine

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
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
