package engine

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
	"github.com/jeanhua/lambda/internal/domain"
	"github.com/jeanhua/lambda/internal/fsutil"
	"github.com/jeanhua/lambda/internal/planner"
)

type goRelocateUpdate struct {
	key         string
	oldValue    string
	newValue    string
	envOverride bool
	oldEnvValue string
}

type relocateSpec struct {
	location            domain.StorageLocation
	src                 string
	dest                string
	size                int64
	removeOld           bool
	configKind          string
	envKey              string
	goBinary            string
	goUpdates           []goRelocateUpdate
	goEnvPath           string
	npmrcPath           string
	oldNPMRC            string
	npmrcExists         bool
	newNPMRC            string
	mavenSettingsPath   string
	oldMavenSettings    string
	mavenSettingsExists bool
	newMavenSettings    string
}

func (e *Engine) runCommand(ctx context.Context, timeout time.Duration, name string, args ...string) (core.ExecResult, error) {
	req := core.ExecRequest{Command: name, Args: args, Timeout: timeout, Env: e.Runtime.EffectiveEnv()}
	return e.Runtime.Exec.Run(ctx, req)
}

func goRelocateKey(kind string) string {
	switch kind {
	case "go.modcache":
		return "GOMODCACHE"
	case "go.cache":
		return "GOCACHE"
	case "go.gobin":
		return "GOBIN"
	case "go.gopath":
		return "GOPATH"
	default:
		return ""
	}
}

func (e *Engine) findGoBinary() (string, error) {
	if snap := e.Store.Snapshot(); snap.Selections != nil {
		if sel, ok := snap.Selections[domain.ProviderGo]; ok && strings.TrimSpace(sel.Executable) != "" {
			if info, err := os.Stat(sel.Executable); err == nil && !info.IsDir() {
				return sel.Executable, nil
			}
		}
	}
	if p, err := e.Runtime.Exec.LookPath("go"); err == nil && strings.TrimSpace(p) != "" {
		return p, nil
	}
	return "", fmt.Errorf("未找到 go 可执行文件，无法更新 go env 配置")
}

// checkRelocateDestination allows a destination that does not exist yet or an
// existing empty directory; a non-empty directory, file or symlink is refused.
func checkRelocateDestination(dest string) error {
	info, err := os.Lstat(dest)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("无法检查目标路径: %w", err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("目标路径不能是符号链接: %s", dest)
	}
	if !info.IsDir() {
		return fmt.Errorf("目标路径已存在且不是目录: %s", dest)
	}
	entries, err := os.ReadDir(dest)
	if err != nil {
		return fmt.Errorf("无法读取目标目录 %s: %w", dest, err)
	}
	if len(entries) > 0 {
		return fmt.Errorf("目标目录已存在且不为空，请选择一个空目录或尚不存在的路径: %s", dest)
	}
	return nil
}

func validateRelocationDestination(dest, src string, paths core.Paths) error {
	if strings.TrimSpace(dest) == "" {
		return fmt.Errorf("目标路径不能为空")
	}
	if strings.TrimSpace(src) == "" {
		return fmt.Errorf("源路径不能为空")
	}
	clean := filepath.Clean(dest)
	if !filepath.IsAbs(clean) {
		return fmt.Errorf("目标路径必须是绝对路径: %s", dest)
	}
	if clean == "." || clean == string(filepath.Separator) || clean == filepath.VolumeName(clean)+string(filepath.Separator) {
		return fmt.Errorf("目标路径不能是根目录")
	}
	protected := []string{paths.Home, paths.DataDir, paths.ConfigDir, paths.ManagedDir, paths.CacheDir}
	for _, pr := range protected {
		if strings.TrimSpace(pr) == "" {
			continue
		}
		if core.IsWithin(clean, pr) {
			return fmt.Errorf("目标路径 %s 不能是用户主目录或 Lambda 管理目录的上级/本身", clean)
		}
	}
	for _, in := range []string{paths.DataDir, paths.ConfigDir, paths.ManagedDir, paths.CacheDir} {
		if strings.TrimSpace(in) == "" {
			continue
		}
		if core.IsWithin(in, clean) {
			return fmt.Errorf("目标路径 %s 不能位于 Lambda 自身目录内", clean)
		}
	}
	srcAbs, err := filepath.Abs(src)
	if err == nil {
		srcAbs = filepath.Clean(srcAbs)
		if core.IsWithin(srcAbs, clean) || core.IsWithin(clean, srcAbs) {
			return fmt.Errorf("目标路径 %s 与源目录 %s 不能互相包含或相同", clean, srcAbs)
		}
	}
	return nil
}

// PlanRelocate builds a plan that copies a relocatable directory to a new
// destination and updates the owning tool's configuration (go env or .npmrc).
// LocationID selects a scanned storage location; alternatively Provider and
// EnvKey resolve a location through a provider without a full scan (used by the
// Go toolchain detail page for GOPATH/GOBIN/GOCACHE/GOMODCACHE). Toolchain and
// Lambda data directories are never touched.
func (e *Engine) PlanRelocate(ctx context.Context, req domain.RelocateRequest) (domain.Plan, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return domain.Plan{}, err
	}
	req.LocationID = strings.TrimSpace(req.LocationID)
	req.Provider = strings.TrimSpace(req.Provider)
	req.EnvKey = strings.TrimSpace(req.EnvKey)
	var loc *domain.StorageLocation
	if req.LocationID != "" {
		locs, _ := e.collectLocations(ctx)
		for i := range locs {
			if locs[i].ID == req.LocationID {
				loc = &locs[i]
				break
			}
		}
		if loc == nil {
			return domain.Plan{}, fmt.Errorf("存储位置不存在或已变化: %s（请重新扫描）", req.LocationID)
		}
	} else if req.Provider != "" && req.EnvKey != "" {
		p, err := e.requireProvider(req.Provider)
		if err != nil {
			return domain.Plan{}, err
		}
		resolver, ok := p.(core.RelocationResolver)
		if !ok {
			return domain.Plan{}, fmt.Errorf("工具链 %s 不支持按环境变量解析迁移位置", req.Provider)
		}
		resolved, found, err := resolver.ResolveRelocation(ctx, e.Runtime, req.EnvKey)
		if err != nil {
			return domain.Plan{}, err
		}
		if !found {
			return domain.Plan{}, fmt.Errorf("工具链 %s 不支持迁移环境变量 %s", req.Provider, req.EnvKey)
		}
		if strings.TrimSpace(resolved.Path) != "" {
			resolved.Path = filepath.Clean(resolved.Path)
		}
		if _, err := os.Stat(resolved.Path); err == nil {
			resolved.Exists = true
		} else {
			resolved.Exists = false
		}
		if resolved.Provider == "" {
			resolved.Provider = req.Provider
		}
		if resolved.ID == "" {
			resolved.ID = core.LocationID(resolved.Provider, resolved.Kind, core.CanonicalPath(resolved.Path))
		}
		loc = &resolved
	} else {
		return domain.Plan{}, fmt.Errorf("存储位置 ID 不能为空")
	}
	if !loc.Relocatable {
		return domain.Plan{}, fmt.Errorf("存储位置「%s」不支持迁移", loc.Name)
	}
	if !loc.Exists {
		return domain.Plan{}, fmt.Errorf("源缓存目录不存在: %s", loc.Path)
	}
	roots := e.Store.Snapshot().Settings.WorkspaceRoots
	if err := e.validateCleanupLocation(*loc, roots); err != nil {
		return domain.Plan{}, fmt.Errorf("源目录安全校验失败: %w", err)
	}
	src, err := filepath.Abs(loc.Path)
	if err != nil {
		return domain.Plan{}, err
	}
	src = filepath.Clean(src)
	info, err := os.Lstat(src)
	if err != nil {
		return domain.Plan{}, fmt.Errorf("无法访问源目录: %w", err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return domain.Plan{}, fmt.Errorf("暂不支持迁移符号链接目录: %s", src)
	}
	if !info.IsDir() {
		return domain.Plan{}, fmt.Errorf("源路径不是目录: %s", src)
	}
	if strings.TrimSpace(req.Destination) == "" {
		return domain.Plan{}, fmt.Errorf("请指定迁移目标目录")
	}
	if !filepath.IsAbs(strings.TrimSpace(req.Destination)) {
		return domain.Plan{}, fmt.Errorf("目标路径必须是绝对路径: %s", req.Destination)
	}
	destAbs, err := filepath.Abs(strings.TrimSpace(req.Destination))
	if err != nil {
		return domain.Plan{}, fmt.Errorf("无效的目标路径 %q: %w", req.Destination, err)
	}
	dest := filepath.Clean(destAbs)
	if err := validateRelocationDestination(dest, src, e.Runtime.Paths); err != nil {
		return domain.Plan{}, err
	}
	if err := checkRelocateDestination(dest); err != nil {
		return domain.Plan{}, err
	}
	stats, err := fsutil.MeasureDir(ctx, src)
	if err != nil {
		return domain.Plan{}, fmt.Errorf("计算源目录占用失败: %w", err)
	}

	spec := relocateSpec{
		location:  *loc,
		src:       src,
		dest:      dest,
		size:      stats.Bytes,
		removeOld: req.RemoveOld,
	}
	var configStep domain.PlanStep
	var extraSteps []domain.PlanStep
	var snapshotPaths []string
	var snapshotTargetID, snapshotReason string
	var extraWarnings []string
	switch loc.RelocateKind {
	case "go.modcache", "go.cache", "go.gobin", "go.gopath":
		spec.configKind = loc.RelocateKind
		goKey := goRelocateKey(loc.RelocateKind)
		spec.goBinary, err = e.findGoBinary()
		if err != nil {
			return domain.Plan{}, err
		}
		envRes, err := e.runCommand(ctx, 10*time.Second, spec.goBinary, "env", "GOENV")
		if err == nil {
			envPath := strings.TrimSpace(envRes.Stdout)
			if envPath != "" && !strings.EqualFold(envPath, "off") && filepath.IsAbs(envPath) {
				spec.goEnvPath = envPath
				snapshotPaths = []string{envPath}
				snapshotTargetID = config.TargetGoEnv
				snapshotReason = "迁移 Go 目录前自动备份 go env 配置"
			}
		}
		oldRes, err := e.runCommand(ctx, 10*time.Second, spec.goBinary, "env", goKey)
		if err != nil {
			stderr := strings.TrimSpace(oldRes.Stderr)
			return domain.Plan{}, fmt.Errorf("读取当前 go env %s 失败: %v: %s", goKey, err, stderr)
		}
		oldValue := strings.TrimSpace(oldRes.Stdout)
		if goKey == "GOPATH" {
			if parts := filepath.SplitList(oldValue); len(parts) > 1 {
				return domain.Plan{}, fmt.Errorf("GOPATH 当前包含多个目录（%s），暂不支持自动迁移；请先在 Go 配置中改为单个目录", oldValue)
			}
		}
		envVal := strings.TrimSpace(e.Runtime.Getenv(goKey))
		spec.goUpdates = append(spec.goUpdates, goRelocateUpdate{
			key:         goKey,
			oldValue:    oldValue,
			newValue:    dest,
			envOverride: envVal != "",
			oldEnvValue: envVal,
		})
		if goKey == "GOPATH" {
			// When nested caches/tools live inside the old GOPATH, move their
			// configured paths to the matching location under the new root.
			for _, otherKey := range []string{"GOMODCACHE", "GOCACHE", "GOBIN"} {
				otherRes, err := e.runCommand(ctx, 10*time.Second, spec.goBinary, "env", otherKey)
				if err != nil {
					stderr := strings.TrimSpace(otherRes.Stderr)
					return domain.Plan{}, fmt.Errorf("读取当前 go env %s 失败: %v: %s", otherKey, err, stderr)
				}
				otherVal := strings.TrimSpace(otherRes.Stdout)
				if otherVal == "" || strings.EqualFold(otherVal, "off") {
					continue
				}
				if !core.IsWithin(src, otherVal) || core.SamePath(src, otherVal) {
					continue
				}
				rel, relErr := filepath.Rel(src, filepath.Clean(otherVal))
				if relErr != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
					continue
				}
				newVal := filepath.Join(dest, rel)
				if core.SamePath(otherVal, newVal) {
					continue
				}
				otherEnvVal := strings.TrimSpace(e.Runtime.Getenv(otherKey))
				spec.goUpdates = append(spec.goUpdates, goRelocateUpdate{
					key:         otherKey,
					oldValue:    otherVal,
					newValue:    newVal,
					envOverride: otherEnvVal != "",
					oldEnvValue: otherEnvVal,
				})
			}
		}
		var assignments []string
		var overrideKeys []string
		for _, u := range spec.goUpdates {
			assignments = append(assignments, fmt.Sprintf("%s=%s", u.key, u.newValue))
			if u.envOverride {
				overrideKeys = append(overrideKeys, u.key)
			}
		}
		detail := fmt.Sprintf("执行 go env -w %s 并回读校验；失败时恢复原值并清理新位置副本。", strings.Join(assignments, "、"))
		if len(overrideKeys) > 0 {
			detail += fmt.Sprintf(" 检测到环境变量覆盖（%s），将同步更新当前用户环境变量。", strings.Join(overrideKeys, "、"))
			extraSteps = append(extraSteps, planner.Step(
				"同步用户环境变量",
				"env",
				strings.Join(overrideKeys, ", "),
				"low",
				"检测到同名环境变量覆盖 go env 配置，将更新当前用户环境变量（不修改系统级配置）；已打开的终端需要重新启动才能生效。",
			))
			extraWarnings = append(extraWarnings, fmt.Sprintf(
				"检测到环境变量覆盖：%s。将同步更新当前用户环境变量（不修改系统级配置）；已打开的终端需要重新启动才能生效。",
				strings.Join(overrideKeys, "、"),
			))
		}
		if goKey == "GOBIN" || goKey == "GOPATH" {
			extraWarnings = append(extraWarnings, "如 PATH 中手动包含旧目录，请在迁移后同步更新 PATH；Lambda 管理的 PATH 项不受影响。")
		}
		configStep = planner.Step(
			"更新 Go 环境配置",
			"config",
			valueOr(spec.goEnvPath, "go env"),
			"low",
			detail,
		)
	case "npm.cache", "npm.prefix":
		spec.configKind = loc.RelocateKind
		configKey := "cache"
		envKeys := []string{"npm_config_cache", "NPM_CONFIG_CACHE"}
		stepDetailFmt := "在 .npmrc 中设置 cache=%s，保留其他配置项（包括认证信息）；写入前校验文件未被其他程序修改。"
		snapshotReasonText := "迁移 npm 缓存前自动备份 .npmrc"
		if loc.RelocateKind == "npm.prefix" {
			configKey = "prefix"
			envKeys = []string{"npm_config_prefix", "NPM_CONFIG_PREFIX"}
			stepDetailFmt = "在 .npmrc 中设置 prefix=%s，保留其他配置项（包括认证信息）；写入前校验文件未被其他程序修改。"
			snapshotReasonText = "迁移 npm 全局工具目录前自动备份 .npmrc"
			extraWarnings = append(extraWarnings, "如 PATH 中手动包含旧 npm 全局工具目录，请在迁移后同步更新 PATH；Lambda 管理的 PATH 项不受影响。")
		}
		for _, key := range envKeys {
			if v := strings.TrimSpace(e.Runtime.Getenv(key)); v != "" {
				return domain.Plan{}, fmt.Errorf("环境变量 %s 已设置为 %s，会覆盖 .npmrc 中的 %s 配置；请先移除该环境变量后再迁移", key, v, configKey)
			}
		}
		npmrc := strings.TrimSpace(e.Runtime.Getenv("NPM_CONFIG_USERCONFIG"))
		if npmrc == "" {
			npmrc = filepath.Join(e.Runtime.Paths.Home, ".npmrc")
		}
		absNpmrc, err := filepath.Abs(npmrc)
		if err != nil {
			return domain.Plan{}, fmt.Errorf("无效的 npm 配置路径 %q: %w", npmrc, err)
		}
		spec.npmrcPath = filepath.Clean(absNpmrc)
		oldBytes, err := os.ReadFile(spec.npmrcPath)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return domain.Plan{}, fmt.Errorf("读取 %s 失败: %w", spec.npmrcPath, err)
		}
		if err == nil {
			spec.npmrcExists = true
			spec.oldNPMRC = string(oldBytes)
		}
		destValue := dest
		spec.newNPMRC = config.UpdateKeyValueLines(spec.oldNPMRC, []config.KeyUpdate{{Key: configKey, Value: &destValue}})
		configStep = planner.Step(
			"更新 npm 用户配置",
			"config",
			spec.npmrcPath,
			"low",
			fmt.Sprintf(stepDetailFmt, dest),
		)
		snapshotPaths = []string{spec.npmrcPath}
		snapshotTargetID = config.TargetNPMUser
		snapshotReason = snapshotReasonText
	case "maven.repository":
		spec.configKind = loc.RelocateKind
		settingsPath := filepath.Join(e.Runtime.Paths.Home, ".m2", "settings.xml")
		absSettings, err := filepath.Abs(settingsPath)
		if err != nil {
			return domain.Plan{}, fmt.Errorf("无效的 Maven 配置路径 %q: %w", settingsPath, err)
		}
		spec.mavenSettingsPath = filepath.Clean(absSettings)
		oldBytes, err := os.ReadFile(spec.mavenSettingsPath)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return domain.Plan{}, fmt.Errorf("读取 %s 失败: %w", spec.mavenSettingsPath, err)
		}
		if err == nil {
			spec.mavenSettingsExists = true
			spec.oldMavenSettings = string(oldBytes)
		}
		newContent, err := config.SetMavenLocalRepository(spec.oldMavenSettings, dest)
		if err != nil {
			return domain.Plan{}, err
		}
		spec.newMavenSettings = newContent
		configStep = planner.Step(
			"更新 Maven 用户配置",
			"config",
			spec.mavenSettingsPath,
			"low",
			fmt.Sprintf("在 settings.xml 中设置 localRepository=%s，保留镜像与其他配置；写入前校验文件未被其他程序修改。", dest),
		)
		snapshotPaths = []string{spec.mavenSettingsPath}
		snapshotTargetID = config.TargetMavenSettings
		snapshotReason = "迁移 Maven 本地仓库前自动备份 settings.xml"
	default:
		if strings.HasPrefix(loc.RelocateKind, "env:") {
			envKey := strings.TrimSpace(strings.TrimPrefix(loc.RelocateKind, "env:"))
			if !isValidUserEnvKey(envKey) || strings.EqualFold(envKey, "PATH") {
				return domain.Plan{}, fmt.Errorf("存储位置「%s」的迁移类型 %q 无效", loc.Name, loc.RelocateKind)
			}
			spec.configKind = loc.RelocateKind
			spec.envKey = envKey
			snap := e.Store.Snapshot()
			if owner, val, ok := e.selectionEnvOwner(snap.Selections, envKey); ok {
				if strings.TrimSpace(val) != "" && !core.SamePath(val, src) && !core.IsWithin(src, val) {
					return domain.Plan{}, fmt.Errorf("环境变量 %s 由已激活的工具链 %s 管理（%s），与要迁移的目录 %s 不一致；请先移除该激活或迁移对应目录", envKey, owner, val, src)
				}
			}
			configStep = planner.Step(
				"更新用户环境变量",
				"env",
				envKey,
				"low",
				fmt.Sprintf("将当前用户环境变量 %s 设置为 %s，并同步更新已激活工具链中位于旧目录的路径；不修改系统级配置；失败时回滚环境变量并清理新位置副本。", envKey, dest),
			)
			extraWarnings = append(extraWarnings, fmt.Sprintf("将更新当前用户环境变量 %s（不修改系统级配置）；已打开的终端需要重新启动才能生效。", envKey))
		} else {
			return domain.Plan{}, fmt.Errorf("存储位置「%s」的迁移类型 %q 暂不支持自动迁移", loc.Name, loc.RelocateKind)
		}
	}

	steps := []domain.PlanStep{
		planner.Step(
			"复制数据到新位置",
			"copy",
			dest,
			"low",
			fmt.Sprintf("约 %s；先复制到同目录临时路径，完成后原子移动到目标位置。", formatBytesSimple(stats.Bytes)),
		),
		configStep,
	}
	steps = append(steps, extraSteps...)
	warnings := []string{
		"迁移前请关闭正在使用该目录的程序，避免复制过程中数据被改写。",
		"复制完成后会更新工具配置；如配置更新失败，新位置副本会被清理，原目录保持不变。",
	}
	warnings = append(warnings, extraWarnings...)
	if req.RemoveOld {
		steps = append(steps, planner.Step("删除旧目录", "delete", src, "medium", "仅在复制与配置校验都成功后删除旧目录。"))
		warnings = append(warnings, "已选择删除旧目录：配置验证成功后将永久删除旧目录，新位置未验证前不会删除旧数据。")
	} else {
		steps = append(steps, planner.Step("保留旧目录", "keep", src, "low", "旧数据不会被自动删除；请在确认新位置工作正常后自行清理。"))
	}

	titlePrefix := "迁移缓存: "
	if loc.Kind != "cache" {
		titlePrefix = "迁移目录: "
	}
	plan := planner.New(domain.Plan{
		Provider:           loc.Provider,
		Operation:          "deps.relocate",
		Title:              titlePrefix + loc.Name,
		Summary:            fmt.Sprintf("将「%s」从 %s 迁移到 %s，并更新对应工具配置。", loc.Name, src, dest),
		Steps:              steps,
		Warnings:           warnings,
		Destructive:        req.RemoveOld,
		EstimatedDiskBytes: stats.Bytes,
		TargetDescription:  dest,
	}, func(ctx context.Context, rep planner.Reporter) (domain.PlanResult, error) {
		return e.applyRelocate(ctx, spec, rep)
	})
	if strings.HasPrefix(loc.RelocateKind, "env:") {
		plan.RequiresRestart = true
	}
	plan.SnapshotPaths = snapshotPaths
	plan.SnapshotTargetID = snapshotTargetID
	plan.SnapshotReason = snapshotReason
	return e.registerPlan(plan), nil
}

func valueOr(v, fallback string) string {
	if strings.TrimSpace(v) == "" {
		return fallback
	}
	return v
}

func (e *Engine) copyToNewDestination(ctx context.Context, src, dest string, total int64, progress func(percent int)) error {
	parent := filepath.Dir(dest)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return fmt.Errorf("创建目标父目录失败: %w", err)
	}
	staging := dest + ".lambda-partial-" + randomSuffix(3)
	if _, err := os.Lstat(staging); err == nil {
		return fmt.Errorf("临时目录已存在: %s", staging)
	}
	lastPercent := -1
	err := fsutil.CopyDir(ctx, src, staging, func(copied int64) {
		if progress == nil {
			return
		}
		pct := 0
		if total > 0 {
			pct = int(copied * 100 / total)
			if pct > 100 {
				pct = 100
			}
		}
		if pct != lastPercent {
			lastPercent = pct
			progress(pct)
		}
	})
	if err != nil {
		_ = fsutil.SafeRemoveAll(staging)
		return fmt.Errorf("复制数据失败: %w", err)
	}
	if err := ctx.Err(); err != nil {
		_ = fsutil.SafeRemoveAll(staging)
		return err
	}
	removedEmptyDest := false
	if info, err := os.Lstat(dest); err == nil {
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			_ = fsutil.SafeRemoveAll(staging)
			return fmt.Errorf("目标路径在复制期间被创建且不是目录: %s", dest)
		}
		entries, readErr := os.ReadDir(dest)
		if readErr != nil {
			_ = fsutil.SafeRemoveAll(staging)
			return fmt.Errorf("无法读取目标目录 %s: %w", dest, readErr)
		}
		if len(entries) > 0 {
			_ = fsutil.SafeRemoveAll(staging)
			return fmt.Errorf("目标路径在复制期间被创建且不为空: %s", dest)
		}
		// os.Rename cannot replace an existing empty directory on Windows.
		if rmErr := os.Remove(dest); rmErr != nil {
			_ = fsutil.SafeRemoveAll(staging)
			return fmt.Errorf("无法移除空目标目录 %s: %w", dest, rmErr)
		}
		removedEmptyDest = true
	} else if !errors.Is(err, os.ErrNotExist) {
		_ = fsutil.SafeRemoveAll(staging)
		return fmt.Errorf("无法检查目标路径: %w", err)
	}
	if err := os.Rename(staging, dest); err != nil {
		_ = fsutil.SafeRemoveAll(staging)
		if removedEmptyDest {
			_ = os.MkdirAll(dest, 0o755)
		}
		return fmt.Errorf("将复制结果移动到 %s 失败: %w", dest, err)
	}
	return nil
}

func (e *Engine) cleanupRelocateCopy(dest string) error {
	if err := fsutil.SafeRemoveAll(dest); err != nil {
		return fmt.Errorf("清理新位置副本 %s 失败: %w", dest, err)
	}
	return nil
}

func (e *Engine) writeGoEnvValue(ctx context.Context, goBinary, key, value string) error {
	var args []string
	if strings.TrimSpace(value) == "" {
		args = []string{"env", "-u", key}
	} else {
		args = []string{"env", "-w", key + "=" + value}
	}
	res, err := e.runCommand(ctx, 20*time.Second, goBinary, args...)
	if err != nil {
		msg := strings.TrimSpace(res.Stderr)
		if msg == "" {
			msg = strings.TrimSpace(res.Stdout)
		}
		if msg == "" {
			msg = err.Error()
		}
		return fmt.Errorf("执行 go %s 失败: %v: %s", strings.Join(args, " "), err, msg)
	}
	return nil
}

func (e *Engine) revertGoUpdates(spec relocateSpec, applied []goRelocateUpdate) error {
	var errs []string
	for i := len(applied) - 1; i >= 0; i-- {
		u := applied[i]
		if err := e.writeGoEnvValue(context.Background(), spec.goBinary, u.key, u.oldValue); err != nil {
			errs = append(errs, fmt.Sprintf("恢复 %s 失败: %v", u.key, err))
		}
	}
	if len(errs) > 0 {
		return fmt.Errorf("%s", strings.Join(errs, "；"))
	}
	return nil
}

func (e *Engine) revertRelocateUserEnv(spec relocateSpec) error {
	set := map[string]string{}
	var unset []string
	for _, u := range spec.goUpdates {
		if !u.envOverride {
			continue
		}
		if strings.TrimSpace(u.oldEnvValue) != "" {
			set[u.key] = u.oldEnvValue
		} else {
			unset = append(unset, u.key)
		}
	}
	if len(set) == 0 && len(unset) == 0 {
		return nil
	}
	if e.Runtime.UserEnv == nil {
		return fmt.Errorf("当前运行环境不支持修改用户环境变量")
	}
	_, err := e.Runtime.UserEnv(context.Background(), core.UserEnvUpdate{
		Set:    set,
		Unset:  unset,
		Reason: "回滚 Go 目录迁移的环境变量",
	})
	return err
}

func (e *Engine) applyRelocate(ctx context.Context, spec relocateSpec, rep planner.Reporter) (domain.PlanResult, error) {
	if err := ctx.Err(); err != nil {
		return domain.PlanResult{}, err
	}
	if err := checkRelocateDestination(spec.dest); err != nil {
		return domain.PlanResult{}, err
	}
	info, err := os.Lstat(spec.src)
	if err != nil {
		return domain.PlanResult{}, fmt.Errorf("源目录不可用: %w", err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return domain.PlanResult{}, fmt.Errorf("源路径不再是普通目录: %s", spec.src)
	}
	rep.Progress(2, "正在复制缓存数据...")
	if err := e.copyToNewDestination(ctx, spec.src, spec.dest, spec.size, func(pct int) {
		rep.Progress(2+pct*68/100, "正在复制缓存数据...")
	}); err != nil {
		return domain.PlanResult{}, err
	}
	changed := []string{spec.dest}
	configPath := ""

	switch spec.configKind {
	case "go.modcache", "go.cache", "go.gobin", "go.gopath":
		rep.Progress(74, "正在更新 go env 配置...")
		var applied []goRelocateUpdate
		for _, u := range spec.goUpdates {
			if err := e.writeGoEnvValue(ctx, spec.goBinary, u.key, u.newValue); err != nil {
				rbErr := e.revertGoUpdates(spec, applied)
				cleanErr := e.cleanupRelocateCopy(spec.dest)
				msg := err.Error()
				if rbErr != nil {
					msg += fmt.Sprintf("；回滚 go env 失败：%v", rbErr)
				}
				if cleanErr != nil {
					msg += fmt.Sprintf("；%v", cleanErr)
				} else {
					msg += "（新位置副本已清理，原目录未受影响）"
				}
				return domain.PlanResult{}, fmt.Errorf("%s", msg)
			}
			applied = append(applied, u)
		}
		envSet := map[string]string{}
		for _, u := range spec.goUpdates {
			if u.envOverride {
				envSet[u.key] = u.newValue
			}
		}
		envChanged := false
		var envChangedPaths []string
		if len(envSet) > 0 {
			if e.Runtime.UserEnv == nil {
				rbErr := e.revertGoUpdates(spec, applied)
				cleanErr := e.cleanupRelocateCopy(spec.dest)
				msg := "检测到环境变量覆盖，但当前运行环境不支持修改用户环境变量"
				if rbErr != nil {
					msg += fmt.Sprintf("；回滚 go env 失败：%v", rbErr)
				}
				if cleanErr != nil {
					msg += fmt.Sprintf("；%v", cleanErr)
				} else {
					msg += "（已恢复原配置并清理新位置副本）"
				}
				return domain.PlanResult{}, fmt.Errorf("%s", msg)
			}
			rep.Progress(80, "正在更新用户环境变量...")
			paths, err := e.Runtime.UserEnv(ctx, core.UserEnvUpdate{
				Set:    envSet,
				Reason: "迁移 " + spec.location.Name,
			})
			if err != nil {
				rbErr := e.revertGoUpdates(spec, applied)
				cleanErr := e.cleanupRelocateCopy(spec.dest)
				msg := fmt.Sprintf("更新用户环境变量失败: %v", err)
				if rbErr != nil {
					msg += fmt.Sprintf("；回滚 go env 失败：%v", rbErr)
				}
				if cleanErr != nil {
					msg += fmt.Sprintf("；%v", cleanErr)
				} else {
					msg += "（已恢复原配置并清理新位置副本）"
				}
				return domain.PlanResult{}, fmt.Errorf("%s", msg)
			}
			envChanged = true
			envChangedPaths = append(envChangedPaths, paths...)
		}
		var failedKey, failedWant, failedDetail string
		for _, u := range spec.goUpdates {
			check, err := e.runCommand(ctx, 15*time.Second, spec.goBinary, "env", u.key)
			got := strings.TrimSpace(check.Stdout)
			ok := err == nil && got != "" && (core.SamePath(got, u.newValue) || strings.EqualFold(got, u.newValue))
			if !ok {
				failedKey = u.key
				failedWant = u.newValue
				if err != nil {
					failedDetail = err.Error()
				} else if got == "" {
					failedDetail = "(空)"
				} else {
					failedDetail = got
				}
				break
			}
		}
		if failedKey != "" {
			var parts []string
			if rbErr := e.revertGoUpdates(spec, applied); rbErr != nil {
				parts = append(parts, "回滚 go env 失败："+rbErr.Error())
			}
			if envChanged {
				if rbErr := e.revertRelocateUserEnv(spec); rbErr != nil {
					parts = append(parts, "回滚用户环境变量失败："+rbErr.Error())
				}
			}
			if cleanErr := e.cleanupRelocateCopy(spec.dest); cleanErr != nil {
				parts = append(parts, cleanErr.Error())
			}
			if len(parts) > 0 {
				return domain.PlanResult{}, fmt.Errorf("go env 配置校验失败（%s 期望 %s，实际 %s）；恢复过程中出现问题：%s", failedKey, failedWant, failedDetail, strings.Join(parts, "；"))
			}
			return domain.PlanResult{}, fmt.Errorf("go env 配置校验失败（%s 期望 %s，实际 %s）；已恢复原配置并清理新位置副本", failedKey, failedWant, failedDetail)
		}
		configPath = spec.goEnvPath
		if configPath != "" {
			changed = append(changed, configPath)
		}
		for _, p := range envChangedPaths {
			if strings.TrimSpace(p) != "" {
				changed = append(changed, p)
			}
		}
	case "npm.cache", "npm.prefix":
		rep.Progress(74, "正在更新 npm 用户配置...")
		curBytes, readErr := os.ReadFile(spec.npmrcPath)
		curExists := readErr == nil
		if readErr != nil && !errors.Is(readErr, os.ErrNotExist) {
			rbErr := e.cleanupRelocateCopy(spec.dest)
			if rbErr != nil {
				return domain.PlanResult{}, fmt.Errorf("读取 %s 失败: %v；同时%v", spec.npmrcPath, readErr, rbErr)
			}
			return domain.PlanResult{}, fmt.Errorf("读取 %s 失败: %w（新位置副本已清理）", spec.npmrcPath, readErr)
		}
		cur := ""
		if curExists {
			cur = string(curBytes)
		}
		if cur != spec.oldNPMRC || curExists != spec.npmrcExists {
			rbErr := e.cleanupRelocateCopy(spec.dest)
			if rbErr != nil {
				return domain.PlanResult{}, fmt.Errorf("配置文件 %s 在生成迁移方案后已被修改，请重新生成方案；同时%v", spec.npmrcPath, rbErr)
			}
			return domain.PlanResult{}, fmt.Errorf("配置文件 %s 在生成迁移方案后已被修改，请重新生成迁移方案（新位置副本已清理）", spec.npmrcPath)
		}
		perm := os.FileMode(0o644)
		if curExists {
			if fi, err := os.Stat(spec.npmrcPath); err == nil {
				perm = fi.Mode().Perm()
			}
		}
		if err := fsutil.AtomicWriteFile(spec.npmrcPath, []byte(spec.newNPMRC), perm); err != nil {
			rbErr := e.cleanupRelocateCopy(spec.dest)
			if rbErr != nil {
				return domain.PlanResult{}, fmt.Errorf("写入 %s 失败: %v；同时%v", spec.npmrcPath, err, rbErr)
			}
			return domain.PlanResult{}, fmt.Errorf("写入 %s 失败: %w（新位置副本已清理）", spec.npmrcPath, err)
		}
		gotBytes, err := os.ReadFile(spec.npmrcPath)
		if err != nil || string(gotBytes) != spec.newNPMRC {
			detail := "内容不一致"
			if err != nil {
				detail = err.Error()
			}
			return domain.PlanResult{}, fmt.Errorf("npm 配置校验失败（%s）；新数据已复制到 %s，请检查配置或重新生成迁移方案", detail, spec.dest)
		}
		configPath = spec.npmrcPath
		changed = append(changed, configPath)
	case "maven.repository":
		rep.Progress(74, "正在更新 Maven 用户配置...")
		curBytes, readErr := os.ReadFile(spec.mavenSettingsPath)
		curExists := readErr == nil
		if readErr != nil && !errors.Is(readErr, os.ErrNotExist) {
			rbErr := e.cleanupRelocateCopy(spec.dest)
			if rbErr != nil {
				return domain.PlanResult{}, fmt.Errorf("读取 %s 失败: %v；同时%v", spec.mavenSettingsPath, readErr, rbErr)
			}
			return domain.PlanResult{}, fmt.Errorf("读取 %s 失败: %w（新位置副本已清理）", spec.mavenSettingsPath, readErr)
		}
		cur := ""
		if curExists {
			cur = string(curBytes)
		}
		if cur != spec.oldMavenSettings || curExists != spec.mavenSettingsExists {
			rbErr := e.cleanupRelocateCopy(spec.dest)
			if rbErr != nil {
				return domain.PlanResult{}, fmt.Errorf("配置文件 %s 在生成迁移方案后已被修改，请重新生成方案；同时%v", spec.mavenSettingsPath, rbErr)
			}
			return domain.PlanResult{}, fmt.Errorf("配置文件 %s 在生成迁移方案后已被修改，请重新生成方案（新位置副本已清理）", spec.mavenSettingsPath)
		}
		perm := os.FileMode(0o644)
		if curExists {
			if fi, err := os.Stat(spec.mavenSettingsPath); err == nil {
				perm = fi.Mode().Perm()
			}
		}
		if err := fsutil.AtomicWriteFile(spec.mavenSettingsPath, []byte(spec.newMavenSettings), perm); err != nil {
			rbErr := e.cleanupRelocateCopy(spec.dest)
			if rbErr != nil {
				return domain.PlanResult{}, fmt.Errorf("写入 %s 失败: %v；同时%v", spec.mavenSettingsPath, err, rbErr)
			}
			return domain.PlanResult{}, fmt.Errorf("写入 %s 失败: %w（新位置副本已清理）", spec.mavenSettingsPath, err)
		}
		gotBytes, err := os.ReadFile(spec.mavenSettingsPath)
		if err != nil || string(gotBytes) != spec.newMavenSettings {
			detail := "内容不一致"
			if err != nil {
				detail = err.Error()
			}
			restoreErr := error(nil)
			if spec.mavenSettingsExists {
				restoreErr = fsutil.AtomicWriteFile(spec.mavenSettingsPath, []byte(spec.oldMavenSettings), perm)
			} else if rmErr := os.Remove(spec.mavenSettingsPath); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
				restoreErr = rmErr
			}
			cleanErr := e.cleanupRelocateCopy(spec.dest)
			parts := []string{fmt.Sprintf("Maven 配置校验失败（%s）", detail)}
			if restoreErr != nil {
				parts = append(parts, fmt.Sprintf("恢复原配置失败: %v", restoreErr))
			} else {
				parts = append(parts, "已恢复原配置")
			}
			if cleanErr != nil {
				parts = append(parts, cleanErr.Error())
			} else {
				parts = append(parts, "已清理新位置副本")
			}
			return domain.PlanResult{}, fmt.Errorf("%s", strings.Join(parts, "；"))
		}
		changed = append(changed, spec.mavenSettingsPath)
	default:
		if strings.HasPrefix(spec.configKind, "env:") {
			rep.Progress(80, "正在更新用户环境变量...")
			envPaths, rollback, err := e.applyRelocatedEnv(ctx, spec.location.Provider, spec.envKey, spec.src, spec.dest, "迁移 "+spec.location.Name)
			if err != nil {
				cleanErr := e.cleanupRelocateCopy(spec.dest)
				msg := err.Error()
				if cleanErr != nil {
					msg += "；" + cleanErr.Error()
				} else {
					msg += "（新位置副本已清理）"
				}
				return domain.PlanResult{}, fmt.Errorf("%s", msg)
			}
			got := strings.TrimSpace(e.Runtime.Getenv(spec.envKey))
			if !core.SamePath(got, spec.dest) && !strings.EqualFold(got, spec.dest) {
				msg := fmt.Sprintf("环境变量 %s 校验失败（期望 %s，实际 %s）", spec.envKey, spec.dest, got)
				if rollback != nil {
					if rbErr := rollback(context.Background()); rbErr != nil {
						msg += "；回滚失败：" + rbErr.Error()
					} else {
						msg += "；已恢复原环境变量与工具链选择"
					}
				}
				if cleanErr := e.cleanupRelocateCopy(spec.dest); cleanErr != nil {
					msg += "；" + cleanErr.Error()
				} else {
					msg += "并清理新位置副本"
				}
				return domain.PlanResult{}, fmt.Errorf("%s", msg)
			}
			for _, p := range envPaths {
				if strings.TrimSpace(p) != "" {
					changed = append(changed, p)
				}
			}
			break
		}
		rbErr := e.cleanupRelocateCopy(spec.dest)
		if rbErr != nil {
			return domain.PlanResult{}, fmt.Errorf("不支持的迁移类型 %q；同时%v", spec.configKind, rbErr)
		}
		return domain.PlanResult{}, fmt.Errorf("不支持的迁移类型 %q（新位置副本已清理）", spec.configKind)
	}

	msg := fmt.Sprintf("已将「%s」迁移到 %s（约 %s）", spec.location.Name, spec.dest, formatBytesSimple(spec.size))
	if spec.removeOld {
		rep.Progress(92, "正在删除旧缓存目录...")
		if err := fsutil.SafeRemoveAll(spec.src); err != nil {
			rep.Log("warn", fmt.Sprintf("新位置已生效，但删除旧目录 %s 失败: %v；请手动清理。", spec.src, err))
			msg += "；旧目录未能完全删除，请手动检查"
		} else {
			changed = append(changed, spec.src)
			msg += "，并已删除旧目录"
		}
	}
	rep.Progress(100, msg)
	return domain.PlanResult{Message: msg, ChangedPaths: changed}, nil
}
