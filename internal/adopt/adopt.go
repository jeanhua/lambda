// Package adopt provides the shared planning and execution logic used by
// providers to import an existing external installation into Lambda's managed
// directory.
package adopt

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
	"github.com/jeanhua/lambda/internal/fsutil"
	"github.com/jeanhua/lambda/internal/planner"
)

// Options describes a provider-specific adoption operation. Build validates
// the paths and produces a plan whose Apply closure copies the installation
// into a temporary directory under ManagedRoot, verifies the copy, atomically
// renames it into TargetPath, and optionally removes the source.
type Options struct {
	Provider string
	// Name is stored as the managed installation's display name.
	Name string
	// Label is used in plan titles and result messages. Empty falls back to Name.
	Label string
	// Version and RawVersion are stored on the managed installation.
	Version    string
	RawVersion string

	SourcePath  string
	ManagedRoot string
	TargetPath  string
	// ExecutableRel is the expected executable path relative to both the source
	// and target installation roots (for example "bin/go" or "bin/go.exe").
	ExecutableRel string

	Activation *domain.Activation
	Details    map[string]string
	Notes      []string
	Warnings   []string
	ExtraSteps []domain.PlanStep

	RemoveSource            bool
	RemoveSourceDescription string
	CopyDescription         string

	// CopyFn optionally replaces the default full-directory copy into staging.
	CopyFn func(ctx context.Context, src, staging string, rep planner.Reporter) error
	// VerifyFn performs provider-specific verification in addition to checking
	// ExecutableRel exists in the staged or committed target directory.
	VerifyFn func(root string) error
	// AfterCommit runs after the managed target has been moved into place and
	// verified, but before the source is optionally removed. If it fails, the
	// helper removes the newly created target directory and reports the error.
	AfterCommit func(ctx context.Context, target string, rep planner.Reporter) error
	// RemoveSourceFn optionally replaces deletion of the source directory.
	RemoveSourceFn func(ctx context.Context, src string, rep planner.Reporter) error
	// MeasureSize optionally replaces the default directory size measurement.
	MeasureSize func(ctx context.Context, src string) (int64, error)
	// ExtraOutputs are merged into the successful PlanResult Outputs.
	ExtraOutputs map[string]string
}

const (
	sourceManaged = "managed"
	operationID   = "adopt"
)

// RelativeExecutable returns the executable path relative to root. It rejects
// executables outside root so providers never copy a directory that does not
// actually contain the detected executable.
func RelativeExecutable(root, exe string) (string, error) {
	root = strings.TrimSpace(root)
	exe = strings.TrimSpace(exe)
	if root == "" {
		return "", errors.New("缺少安装目录路径")
	}
	if exe == "" {
		return "", errors.New("缺少可执行文件路径")
	}
	rootAbs, err := filepath.Abs(root)
	if err != nil {
		return "", fmt.Errorf("无效的安装目录路径 %q: %w", root, err)
	}
	exeAbs, err := filepath.Abs(exe)
	if err != nil {
		return "", fmt.Errorf("无效的可执行文件路径 %q: %w", exe, err)
	}
	rel, err := filepath.Rel(filepath.Clean(rootAbs), filepath.Clean(exeAbs))
	if err != nil {
		return "", fmt.Errorf("可执行文件 %s 不在安装目录 %s 内: %w", exe, root, err)
	}
	rel = filepath.Clean(rel)
	if rel == "." || rel == ".." || filepath.IsAbs(rel) || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("可执行文件 %s 不在安装目录 %s 内", exe, root)
	}
	return rel, nil
}

// Build validates opts and returns an executable adoption plan. Planning is
// strictly read-only: it checks existing paths and measures size only.
func Build(ctx context.Context, rt *core.Runtime, opts Options) (*planner.Plan, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if rt == nil {
		return nil, errors.New("缺少运行时")
	}
	opts.Provider = strings.TrimSpace(opts.Provider)
	if opts.Provider == "" {
		return nil, errors.New("缺少 provider 信息")
	}
	if strings.TrimSpace(rt.Paths.ManagedDir) == "" {
		return nil, errors.New("未配置 Lambda 托管目录")
	}
	opts.Name = strings.TrimSpace(opts.Name)
	if opts.Name == "" {
		opts.Name = opts.Provider
	}
	opts.Label = strings.TrimSpace(opts.Label)
	if opts.Label == "" {
		opts.Label = opts.Name
	}
	opts.Version = strings.TrimSpace(opts.Version)
	if opts.Version == "" {
		return nil, errors.New("缺少有效版本号，无法转入托管")
	}

	source, managedRoot, target, rel, err := validatePaths(rt, opts)
	if err != nil {
		return nil, err
	}
	if err := ensureTargetAbsent(target); err != nil {
		return nil, err
	}
	if err := ensureDirOrAbsent(managedRoot); err != nil {
		return nil, err
	}
	if err := verifyExecutable(source, rel, nil); err != nil {
		return nil, fmt.Errorf("原安装目录校验失败: %w", err)
	}
	var size int64
	if opts.MeasureSize != nil {
		size, err = opts.MeasureSize(ctx, source)
	} else {
		stats, measureErr := fsutil.MeasureDir(ctx, source)
		size, err = stats.Bytes, measureErr
	}
	if err != nil {
		return nil, fmt.Errorf("计算原安装目录占用失败: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	label := opts.Label
	warnings := append([]string(nil), opts.Warnings...)
	if opts.RemoveSource {
		warnings = append(warnings,
			fmt.Sprintf("转入托管会先将原安装目录完整复制到 %s，校验通过后永久删除原安装目录 %s；删除后无法恢复。", target, source),
		)
	} else {
		warnings = append(warnings,
			fmt.Sprintf("转入托管会将原安装目录完整复制到 %s，并占用额外磁盘空间；原安装目录保持不变。", target),
		)
	}

	copyDesc := strings.TrimSpace(opts.CopyDescription)
	if copyDesc == "" {
		copyDesc = fmt.Sprintf("先将 %s 完整复制到 %s 下的暂存目录，校验通过后原子重命名为 %s。", source, managedRoot, target)
	}
	steps := []domain.PlanStep{
		planner.Step("复制到托管目录", "copy", target, "medium", copyDesc),
		planner.Step("校验托管副本", "verify", target, "low",
			fmt.Sprintf("确认托管副本中 %s 存在且为可执行文件。", filepath.ToSlash(rel))),
	}
	steps = append(steps, opts.ExtraSteps...)
	if opts.RemoveSource {
		removeDesc := strings.TrimSpace(opts.RemoveSourceDescription)
		if removeDesc == "" {
			removeDesc = fmt.Sprintf("永久删除原安装目录 %s，此操作不可撤销。", source)
		}
		steps = append(steps, planner.Step("删除原安装目录", "delete", source, "high", removeDesc))
	}

	activation := cloneActivation(opts.Activation)
	details := cloneMap(opts.Details)
	notes := append([]string(nil), opts.Notes...)
	targetExe := filepath.Join(target, rel)
	targetInst := &domain.Installation{
		ID:         core.InstallationID(opts.Provider, core.CanonicalPath(target)),
		Provider:   opts.Provider,
		Name:       opts.Name,
		Version:    opts.Version,
		RawVersion: strings.TrimSpace(opts.RawVersion),
		Path:       target,
		Executable: targetExe,
		Source:     sourceManaged,
		Managed:    true,
		Activation: activation,
		Details:    details,
		Notes:      notes,
	}

	plan := domain.Plan{
		Provider:           opts.Provider,
		Operation:          operationID,
		Title:              fmt.Sprintf("将 %s 转入 Lambda 托管", label),
		Summary:            fmt.Sprintf("将 %s 从 %s 复制到 Lambda 托管目录 %s，并登记为受管安装。", label, source, target),
		Warnings:           warnings,
		Steps:              steps,
		Destructive:        opts.RemoveSource,
		EstimatedDiskBytes: size,
		TargetDescription:  target,
		CreatedAt:          rt.NowTime(),
	}

	apply := func(ctx context.Context, rep planner.Reporter) (domain.PlanResult, error) {
		if rep == nil {
			rep = planner.NopReporter{}
		}
		if ctx == nil {
			ctx = context.Background()
		}
		if err := ctx.Err(); err != nil {
			return domain.PlanResult{}, err
		}
		// Re-check the same safety invariants immediately before mutating.
		srcNow, rootNow, targetNow, relNow, err := validatePaths(rt, opts)
		if err != nil {
			return domain.PlanResult{}, err
		}
		if err := verifyExecutable(srcNow, relNow, nil); err != nil {
			return domain.PlanResult{}, fmt.Errorf("原安装目录校验失败: %w", err)
		}
		if err := ensureTargetAbsent(targetNow); err != nil {
			return domain.PlanResult{}, err
		}
		if err := ensureDirOrAbsent(rootNow); err != nil {
			return domain.PlanResult{}, err
		}
		if err := os.MkdirAll(rootNow, 0o755); err != nil {
			return domain.PlanResult{}, fmt.Errorf("创建 Lambda 托管目录失败: %w", err)
		}
		staging, err := newStagingPath(rootNow, filepath.Base(targetNow))
		if err != nil {
			return domain.PlanResult{}, err
		}
		var keepStaging bool
		defer func() {
			if !keepStaging {
				_ = fsutil.SafeRemoveAll(staging)
			}
		}()

		rep.Progress(2, fmt.Sprintf("正在准备复制 %s 到托管目录", label))
		copyProgress := func(copied int64) {
			if size <= 0 {
				rep.Progress(-1, "正在复制到托管目录")
				return
			}
			pct := 5 + int(copied*70/size)
			if pct < 5 {
				pct = 5
			}
			if pct > 78 {
				pct = 78
			}
			rep.Progress(pct, "正在复制到托管目录")
		}
		if opts.CopyFn != nil {
			if err := opts.CopyFn(ctx, srcNow, staging, rep); err != nil {
				if ctx.Err() != nil {
					return domain.PlanResult{}, ctx.Err()
				}
				return domain.PlanResult{}, fmt.Errorf("复制原安装目录失败: %w", err)
			}
			rep.Progress(78, "复制完成，正在校验托管副本")
		} else {
			if err := fsutil.CopyDir(ctx, srcNow, staging, copyProgress); err != nil {
				if ctx.Err() != nil {
					return domain.PlanResult{}, ctx.Err()
				}
				return domain.PlanResult{}, fmt.Errorf("复制原安装目录失败: %w", err)
			}
			rep.Progress(82, "复制完成，正在校验托管副本")
		}
		if err := ctx.Err(); err != nil {
			return domain.PlanResult{}, err
		}
		if err := verifyExecutable(staging, relNow, opts.VerifyFn); err != nil {
			return domain.PlanResult{}, fmt.Errorf("托管副本校验失败: %w", err)
		}
		if err := ensureTargetAbsent(targetNow); err != nil {
			return domain.PlanResult{}, err
		}
		if err := os.Rename(staging, targetNow); err != nil {
			if _, statErr := os.Lstat(targetNow); statErr == nil {
				return domain.PlanResult{}, fmt.Errorf("目标目录已存在，无法转入托管: %s", targetNow)
			}
			return domain.PlanResult{}, fmt.Errorf("移动到托管目录失败: %w", err)
		}
		keepStaging = true
		if err := verifyExecutable(targetNow, relNow, opts.VerifyFn); err != nil {
			_ = fsutil.SafeRemoveAll(targetNow)
			return domain.PlanResult{}, fmt.Errorf("转入托管后校验失败: %w", err)
		}
		if opts.AfterCommit != nil {
			rep.Progress(86, "正在准备托管环境")
			if err := opts.AfterCommit(ctx, targetNow, rep); err != nil {
				_ = fsutil.SafeRemoveAll(targetNow)
				return domain.PlanResult{}, fmt.Errorf("准备托管环境失败: %w", err)
			}
		}
		rep.Log("info", fmt.Sprintf("%s 已复制到托管目录 %s", label, targetNow))

		removedSource := false
		cleanupWarning := ""
		if opts.RemoveSource {
			rep.Progress(90, "正在删除原安装目录")
			removeFn := opts.RemoveSourceFn
			if removeFn == nil {
				removeFn = removeWholeSource
			}
			if err := removeFn(ctx, srcNow, rep); err != nil {
				if ctx.Err() != nil {
					return domain.PlanResult{}, ctx.Err()
				}
				rep.Log("warn", fmt.Sprintf("删除原安装目录失败: %v", err))
				cleanupWarning = fmt.Sprintf("警告：删除原安装目录失败（%v），请手动清理 %s", err, srcNow)
			} else {
				removedSource = true
			}
		}

		changed := []string{targetNow}
		if removedSource {
			changed = append(changed, srcNow)
		}
		outputs := map[string]string{
			"version":    opts.Version,
			"path":       targetNow,
			"executable": filepath.Join(targetNow, relNow),
			"source":     srcNow,
		}
		for k, v := range opts.ExtraOutputs {
			if strings.TrimSpace(k) != "" {
				outputs[k] = v
			}
		}
		message := fmt.Sprintf("%s 已转入 Lambda 托管（%s）", label, targetNow)
		if removedSource {
			message = fmt.Sprintf("%s 已转入 Lambda 托管（%s），原安装目录已删除", label, targetNow)
		}
		if cleanupWarning != "" {
			message += "；" + cleanupWarning
		}
		rep.Progress(100, fmt.Sprintf("%s 已转入托管", label))
		return domain.PlanResult{
			Message:      message,
			Outputs:      outputs,
			ChangedPaths: changed,
		}, nil
	}
	result := planner.New(plan, apply)
	result.Target = targetInst
	return result, nil
}

func removeWholeSource(ctx context.Context, src string, rep planner.Reporter) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := fsutil.SafeRemoveAll(src); err != nil {
		return err
	}
	if _, err := os.Lstat(src); err == nil {
		return fmt.Errorf("删除后目录仍然存在: %s", src)
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("校验原目录删除结果失败: %w", err)
	}
	return nil
}

func validatePaths(rt *core.Runtime, opts Options) (source, managedRoot, target, rel string, err error) {
	source, err = core.ValidateAdoptSourcePath(rt, opts.SourcePath)
	if err != nil {
		return "", "", "", "", err
	}
	managedDir := strings.TrimSpace(rt.Paths.ManagedDir)
	if managedDir == "" {
		return "", "", "", "", errors.New("未配置 Lambda 托管目录")
	}
	managedDirAbs, err := filepath.Abs(managedDir)
	if err != nil {
		return "", "", "", "", fmt.Errorf("无效的 Lambda 托管目录 %q: %w", managedDir, err)
	}
	managedDirAbs = filepath.Clean(managedDirAbs)

	managedRoot, err = absClean(opts.ManagedRoot)
	if err != nil {
		return "", "", "", "", fmt.Errorf("无效的托管根目录: %w", err)
	}
	if !core.IsWithin(managedDirAbs, managedRoot) || core.SamePath(managedDirAbs, managedRoot) {
		return "", "", "", "", fmt.Errorf("托管根目录不在 Lambda 托管目录内: %s", managedRoot)
	}
	target, err = absClean(opts.TargetPath)
	if err != nil {
		return "", "", "", "", fmt.Errorf("无效的托管目标目录: %w", err)
	}
	if core.SamePath(managedDirAbs, target) || !core.IsWithin(managedDirAbs, target) {
		return "", "", "", "", fmt.Errorf("目标目录不在 Lambda 托管目录内: %s", target)
	}
	if core.SamePath(managedRoot, target) || !core.SamePath(filepath.Dir(target), managedRoot) {
		return "", "", "", "", fmt.Errorf("目标目录必须是托管根目录的直接子目录: %s", target)
	}
	rel, err = cleanRelative(opts.ExecutableRel)
	if err != nil {
		return "", "", "", "", err
	}
	if core.IsWithin(source, target) || core.IsWithin(target, source) {
		return "", "", "", "", fmt.Errorf("原安装目录 %s 与托管目标目录 %s 不能互相包含", source, target)
	}
	return source, managedRoot, target, rel, nil
}

func absClean(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", errors.New("路径为空")
	}
	if !filepath.IsAbs(raw) {
		return "", fmt.Errorf("路径必须是绝对路径: %s", raw)
	}
	clean := filepath.Clean(raw)
	if filepath.Dir(clean) == clean {
		return "", fmt.Errorf("路径不能是磁盘根目录: %s", clean)
	}
	return clean, nil
}

func cleanRelative(rel string) (string, error) {
	rel = strings.TrimSpace(rel)
	if rel == "" {
		return "", errors.New("缺少可执行文件相对路径")
	}
	clean := filepath.Clean(filepath.FromSlash(rel))
	if clean == "." || clean == ".." || filepath.IsAbs(clean) || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("可执行文件相对路径无效: %q", rel)
	}
	return clean, nil
}

func verifyExecutable(root, rel string, extra func(root string) error) error {
	exe := filepath.Join(root, rel)
	info, err := os.Stat(exe)
	if err != nil {
		return fmt.Errorf("未找到可执行文件 %s: %w", exe, err)
	}
	if info.IsDir() {
		return fmt.Errorf("%s 不是文件", exe)
	}
	if extra != nil {
		if err := extra(root); err != nil {
			return err
		}
	}
	return nil
}

func ensureTargetAbsent(target string) error {
	if _, err := os.Lstat(target); err == nil {
		return fmt.Errorf("托管目标目录已存在，无法转入: %s", target)
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("检查托管目标目录失败: %w", err)
	}
	return nil
}

func ensureDirOrAbsent(root string) error {
	info, err := os.Lstat(root)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("检查托管根目录失败: %w", err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("托管根目录不能是符号链接: %s", root)
	}
	if !info.IsDir() {
		return fmt.Errorf("托管根目录不是目录: %s", root)
	}
	return nil
}

func newStagingPath(parent, base string) (string, error) {
	if base == "" || base == "." || base == string(filepath.Separator) {
		base = "install"
	}
	for i := 0; i < 32; i++ {
		b := make([]byte, 4)
		if _, err := rand.Read(b); err != nil {
			return "", fmt.Errorf("生成暂存目录名失败: %w", err)
		}
		candidate := filepath.Join(parent, "."+base+".adopt-"+hex.EncodeToString(b))
		if _, err := os.Lstat(candidate); err == nil {
			continue
		} else if !os.IsNotExist(err) {
			return "", fmt.Errorf("检查暂存目录失败: %w", err)
		}
		return candidate, nil
	}
	return "", errors.New("无法生成唯一的暂存目录名")
}

func cloneActivation(in *domain.Activation) *domain.Activation {
	if in == nil {
		return nil
	}
	out := *in
	out.PathDirs = append([]string(nil), in.PathDirs...)
	out.Notes = append([]string(nil), in.Notes...)
	if in.Env != nil {
		out.Env = make(map[string]string, len(in.Env))
		for k, v := range in.Env {
			out.Env[k] = v
		}
	}
	return &out
}

func cloneMap(in map[string]string) map[string]string {
	if in == nil {
		return nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}
