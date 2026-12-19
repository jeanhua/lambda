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

type relocateSpec struct {
	location    domain.StorageLocation
	src         string
	dest        string
	size        int64
	removeOld   bool
	configKind  string
	goBinary    string
	goKey       string
	goOldValue  string
	goEnvPath   string
	npmrcPath   string
	oldNPMRC    string
	npmrcExists bool
	newNPMRC    string
}

func (e *Engine) runCommand(ctx context.Context, timeout time.Duration, name string, args ...string) (core.ExecResult, error) {
	req := core.ExecRequest{Command: name, Args: args, Timeout: timeout}
	return e.Runtime.Exec.Run(ctx, req)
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

// PlanRelocate builds a plan that copies a relocatable cache directory to a
// new destination and updates the owning tool's configuration (go env or
// .npmrc). Toolchain and Lambda data directories are never touched.
func (e *Engine) PlanRelocate(ctx context.Context, req domain.RelocateRequest) (domain.Plan, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return domain.Plan{}, err
	}
	req.LocationID = strings.TrimSpace(req.LocationID)
	if req.LocationID == "" {
		return domain.Plan{}, fmt.Errorf("存储位置 ID 不能为空")
	}
	locs, _ := e.collectLocations(ctx)
	var loc *domain.StorageLocation
	for i := range locs {
		if locs[i].ID == req.LocationID {
			loc = &locs[i]
			break
		}
	}
	if loc == nil {
		return domain.Plan{}, fmt.Errorf("存储位置不存在或已变化: %s（请重新扫描）", req.LocationID)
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
	if _, err := os.Lstat(dest); err == nil {
		return domain.Plan{}, fmt.Errorf("目标目录已存在，请选择一个尚不存在的路径: %s", dest)
	} else if !errors.Is(err, os.ErrNotExist) {
		return domain.Plan{}, fmt.Errorf("无法检查目标路径: %w", err)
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
	var snapshotPaths []string
	var snapshotTargetID, snapshotReason string
	switch loc.RelocateKind {
	case "go.modcache", "go.cache":
		spec.configKind = loc.RelocateKind
		if loc.RelocateKind == "go.modcache" {
			spec.goKey = "GOMODCACHE"
		} else {
			spec.goKey = "GOCACHE"
		}
		if override := strings.TrimSpace(e.Runtime.Getenv(spec.goKey)); override != "" {
			return domain.Plan{}, fmt.Errorf("环境变量 %s 已设置为 %s，会覆盖 go env 配置；请先移除该环境变量后再迁移", spec.goKey, override)
		}
		goBin, err := e.findGoBinary()
		if err != nil {
			return domain.Plan{}, err
		}
		spec.goBinary = goBin
		envRes, err := e.runCommand(ctx, 10*time.Second, goBin, "env", "GOENV")
		if err == nil {
			envPath := strings.TrimSpace(envRes.Stdout)
			if envPath != "" && !strings.EqualFold(envPath, "off") && filepath.IsAbs(envPath) {
				spec.goEnvPath = envPath
				snapshotPaths = []string{envPath}
				snapshotTargetID = config.TargetGoEnv
				snapshotReason = "迁移 Go 缓存前自动备份 go env 配置"
			}
		}
		oldRes, err := e.runCommand(ctx, 10*time.Second, goBin, "env", spec.goKey)
		if err != nil {
			stderr := strings.TrimSpace(oldRes.Stderr)
			return domain.Plan{}, fmt.Errorf("读取当前 go env %s 失败: %v: %s", spec.goKey, err, stderr)
		}
		spec.goOldValue = strings.TrimSpace(oldRes.Stdout)
		configStep = planner.Step(
			"更新 Go 环境配置",
			"config",
			valueOr(spec.goEnvPath, "go env"),
			"low",
			fmt.Sprintf("执行 go env -w %s=%s 并回读校验；失败时恢复为 %q 并清理新位置副本。", spec.goKey, dest, spec.goOldValue),
		)
	case "npm.cache":
		spec.configKind = loc.RelocateKind
		for _, key := range []string{"npm_config_cache", "NPM_CONFIG_CACHE"} {
			if v := strings.TrimSpace(e.Runtime.Getenv(key)); v != "" {
				return domain.Plan{}, fmt.Errorf("环境变量 %s 已设置为 %s，会覆盖 .npmrc 中的 cache 配置；请先移除该环境变量后再迁移", key, v)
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
		spec.newNPMRC = config.UpdateKeyValueLines(spec.oldNPMRC, []config.KeyUpdate{{Key: "cache", Value: &destValue}})
		configStep = planner.Step(
			"更新 npm 用户配置",
			"config",
			spec.npmrcPath,
			"low",
			fmt.Sprintf("在 .npmrc 中设置 cache=%s，保留其他配置项（包括认证信息）；写入前校验文件未被其他程序修改。", dest),
		)
		snapshotPaths = []string{spec.npmrcPath}
		snapshotTargetID = config.TargetNPMUser
		snapshotReason = "迁移 npm 缓存前自动备份 .npmrc"
	default:
		return domain.Plan{}, fmt.Errorf("存储位置「%s」的迁移类型 %q 暂不支持自动迁移", loc.Name, loc.RelocateKind)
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
	warnings := []string{
		"迁移前请关闭正在使用该缓存的程序，避免复制过程中数据被改写。",
		"复制完成后会更新工具配置；如配置更新失败，新位置副本会被清理，原缓存保持不变。",
	}
	if req.RemoveOld {
		steps = append(steps, planner.Step("删除旧缓存目录", "delete", src, "medium", "仅在复制与配置校验都成功后删除旧目录。"))
		warnings = append(warnings, "已选择删除旧目录：配置验证成功后将永久删除旧缓存，新位置未验证前不会删除旧数据。")
	} else {
		steps = append(steps, planner.Step("保留旧目录", "keep", src, "low", "旧数据不会被自动删除；请在确认新位置工作正常后自行清理。"))
	}

	plan := planner.New(domain.Plan{
		Provider:           loc.Provider,
		Operation:          "deps.relocate",
		Title:              "迁移缓存: " + loc.Name,
		Summary:            fmt.Sprintf("将「%s」从 %s 迁移到 %s，并更新对应工具配置。", loc.Name, src, dest),
		Steps:              steps,
		Warnings:           warnings,
		Destructive:        req.RemoveOld,
		EstimatedDiskBytes: stats.Bytes,
		TargetDescription:  dest,
	}, func(ctx context.Context, rep planner.Reporter) (domain.PlanResult, error) {
		return e.applyRelocate(ctx, spec, rep)
	})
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
	if _, err := os.Lstat(dest); err == nil {
		_ = fsutil.SafeRemoveAll(staging)
		return fmt.Errorf("目标路径在复制期间被创建: %s", dest)
	} else if !errors.Is(err, os.ErrNotExist) {
		_ = fsutil.SafeRemoveAll(staging)
		return fmt.Errorf("无法检查目标路径: %w", err)
	}
	if err := os.Rename(staging, dest); err != nil {
		_ = fsutil.SafeRemoveAll(staging)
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

func (e *Engine) applyRelocate(ctx context.Context, spec relocateSpec, rep planner.Reporter) (domain.PlanResult, error) {
	if err := ctx.Err(); err != nil {
		return domain.PlanResult{}, err
	}
	if _, err := os.Lstat(spec.dest); err == nil {
		return domain.PlanResult{}, fmt.Errorf("目标目录已存在: %s", spec.dest)
	} else if !errors.Is(err, os.ErrNotExist) {
		return domain.PlanResult{}, fmt.Errorf("无法检查目标路径: %w", err)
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
	case "go.modcache", "go.cache":
		rep.Progress(74, "正在更新 go env 配置...")
		res, err := e.runCommand(ctx, 20*time.Second, spec.goBinary, "env", "-w", spec.goKey+"="+spec.dest)
		if err != nil {
			msg := strings.TrimSpace(res.Stderr)
			if msg == "" {
				msg = strings.TrimSpace(res.Stdout)
			}
			rbErr := e.cleanupRelocateCopy(spec.dest)
			if rbErr != nil {
				return domain.PlanResult{}, fmt.Errorf("执行 go env -w 失败: %v: %s；同时%v", err, msg, rbErr)
			}
			return domain.PlanResult{}, fmt.Errorf("执行 go env -w 失败: %v: %s（新位置副本已清理，原缓存未受影响）", err, msg)
		}
		check, err := e.runCommand(ctx, 15*time.Second, spec.goBinary, "env", spec.goKey)
		got := strings.TrimSpace(check.Stdout)
		ok := err == nil && got != "" && core.SamePath(got, spec.dest)
		if !ok {
			// Best-effort revert of go env.
			if spec.goOldValue != "" {
				_, _ = e.runCommand(context.Background(), 15*time.Second, spec.goBinary, "env", "-w", spec.goKey+"="+spec.goOldValue)
			} else {
				_, _ = e.runCommand(context.Background(), 15*time.Second, spec.goBinary, "env", "-u", spec.goKey)
			}
			rbErr := e.cleanupRelocateCopy(spec.dest)
			detail := got
			if err != nil {
				detail = err.Error()
			}
			if rbErr != nil {
				return domain.PlanResult{}, fmt.Errorf("go env 配置校验失败（期望 %s，实际 %s）；已尝试恢复原配置，但%v", spec.dest, detail, rbErr)
			}
			return domain.PlanResult{}, fmt.Errorf("go env 配置校验失败（期望 %s，实际 %s）；已恢复原配置并清理新位置副本", spec.dest, detail)
		}
		configPath = spec.goEnvPath
		if configPath != "" {
			changed = append(changed, configPath)
		}
	case "npm.cache":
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
	default:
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
