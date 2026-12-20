package uv

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/jeanhua/lambda/internal/adopt"
	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
	"github.com/jeanhua/lambda/internal/fsutil"
	"github.com/jeanhua/lambda/internal/planner"
)

var _ core.Adopter = (*Provider)(nil)

// PlanAdopt plans copying an existing non-managed uv installation into
// Lambda's managed directory. Only the known uv component executables are
// copied so adopting from a shared bin directory never pulls in unrelated
// tools.
func (p *Provider) PlanAdopt(ctx context.Context, rt *core.Runtime, inst domain.Installation, req domain.AdoptRequest) (*planner.Plan, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if rt == nil {
		return nil, errNoRuntime
	}
	if inst.Provider != "" && inst.Provider != providerID {
		return nil, fmt.Errorf("无法转入其他提供方的安装")
	}
	if inst.Managed {
		return nil, fmt.Errorf("该 uv 安装已由 Lambda 托管: %s", inst.Path)
	}
	if strings.TrimSpace(rt.Paths.ManagedDir) == "" {
		return nil, fmt.Errorf("未配置 Lambda 托管目录")
	}
	goos := effectiveGOOS(rt)
	version := NormalizeVersion(inst.Version)
	if version == "" || version == unknownVersion {
		return nil, fmt.Errorf("无法确定有效的 uv 版本号（%q），不能转入托管", inst.Version)
	}
	if err := ValidateVersion(version); err != nil {
		return nil, fmt.Errorf("无法确定有效的 uv 版本号，不能转入托管: %w", err)
	}
	rel, err := adopt.RelativeExecutable(inst.Path, inst.Executable)
	if err != nil {
		if exe := findUVExecutable(inst.Path, goos); exe != "" {
			rel, err = adopt.RelativeExecutable(inst.Path, exe)
		}
	}
	if err != nil {
		return nil, fmt.Errorf("无法定位 uv 可执行文件: %w", err)
	}
	if len(findUVComponentFiles(inst.Path, goos)) == 0 {
		return nil, fmt.Errorf("未在 %s 中找到 uv、uvx 或 uvw 组件文件，不能转入托管", inst.Path)
	}
	target := managedInstallPath(rt, version)
	targetExe := filepath.Join(target, rel)
	label := displayName(version)
	dedicated := isDedicatedUVDirectory(inst.Path, goos)
	warnings := []string{}
	if !dedicated {
		warnings = append(warnings,
			"原 uv 安装位于共享目录，转入托管只复制 uv、uvx、uvw 等组件文件，不会复制该目录中的其他工具。",
		)
	}
	copyDesc := fmt.Sprintf("只将原目录 %s 中的 uv、uvx、uvw 等组件文件复制到 %s 的暂存目录，校验后原子重命名为 %s；共享目录中的其他文件不会被复制。", inst.Path, managedRoot(rt), target)
	if dedicated {
		copyDesc = fmt.Sprintf("将原 uv 安装目录 %s 中的 uv、uvx、uvw 等组件文件复制到 %s 下的暂存目录，校验后原子重命名为 %s。", inst.Path, managedRoot(rt), target)
	}
	removeDesc := ""
	if req.RemoveSource {
		if dedicated {
			removeDesc = fmt.Sprintf("原目录仅包含 uv 组件，永久删除原目录 %s，此操作不可撤销。", inst.Path)
		} else {
			removeDesc = fmt.Sprintf("原目录为共享目录，仅永久删除其中的 uv、uvx、uvw 等组件文件（%s），同目录的其他工具保持不变。", inst.Path)
		}
	}
	return adopt.Build(ctx, rt, adopt.Options{
		Provider:                providerID,
		Name:                    label,
		Label:                   label,
		Version:                 version,
		RawVersion:              inst.RawVersion,
		SourcePath:              inst.Path,
		ManagedRoot:             managedRoot(rt),
		TargetPath:              target,
		ExecutableRel:           rel,
		Activation:              uvActivation(target, targetExe),
		Warnings:                warnings,
		RemoveSource:            req.RemoveSource,
		RemoveSourceDescription: removeDesc,
		CopyDescription:         copyDesc,
		RemoveSourceFn: func(ctx context.Context, src string, rep planner.Reporter) error {
			return removeUVSource(ctx, src, goos, rep)
		},
		CopyFn: func(ctx context.Context, src, staging string, rep planner.Reporter) error {
			return copyUVComponents(ctx, src, staging, goos, rep)
		},
		MeasureSize: func(ctx context.Context, src string) (int64, error) {
			return measureUVComponents(ctx, src, goos)
		},
	})
}

func copyUVComponents(ctx context.Context, src, staging, goos string, rep planner.Reporter) error {
	if rep == nil {
		rep = planner.NopReporter{}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	components := findUVComponentFiles(src, goos)
	if len(components) == 0 {
		return fmt.Errorf("未在 %s 中找到 uv 组件文件", src)
	}
	if err := os.MkdirAll(staging, 0o755); err != nil {
		return fmt.Errorf("创建暂存目录失败: %w", err)
	}
	copied := 0
	for _, path := range components {
		if err := ctx.Err(); err != nil {
			return err
		}
		real := resolveCanonicalPath(path)
		info, err := os.Stat(real)
		if err != nil || info.IsDir() {
			if isUVExeName(filepath.Base(path)) {
				return fmt.Errorf("读取 uv 组件文件 %s 失败: %v", path, err)
			}
			continue
		}
		rel, relErr := filepath.Rel(src, path)
		if relErr != nil || rel == "." || rel == ".." || filepath.IsAbs(rel) || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return fmt.Errorf("uv 组件文件 %s 不在安装目录 %s 内", path, src)
		}
		dst := filepath.Join(staging, rel)
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return fmt.Errorf("创建暂存目录失败: %w", err)
		}
		if err := fsutil.CopyFile(real, dst, info.Mode().Perm()); err != nil {
			return fmt.Errorf("复制 uv 组件文件 %s 失败: %w", path, err)
		}
		copied++
	}
	if copied == 0 {
		return fmt.Errorf("未在 %s 中复制到任何 uv 组件文件", src)
	}
	rep.Progress(78, "uv 组件文件复制完成")
	return nil
}

func measureUVComponents(ctx context.Context, src, goos string) (int64, error) {
	var total int64
	for _, path := range findUVComponentFiles(src, goos) {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		real := resolveCanonicalPath(path)
		info, err := os.Stat(real)
		if err != nil || info.IsDir() {
			continue
		}
		total += info.Size()
	}
	return total, nil
}

func removeUVSource(ctx context.Context, src, goos string, rep planner.Reporter) error {
	if rep == nil {
		rep = planner.NopReporter{}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if isDedicatedUVDirectory(src, goos) {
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
	components := findUVComponentFiles(src, goos)
	if len(components) == 0 {
		return fmt.Errorf("未在 %s 中找到 uv 组件文件，拒绝删除共享目录", src)
	}
	for _, path := range components {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := fsutil.SafeRemoveAll(path); err != nil {
			return fmt.Errorf("删除 uv 组件文件 %s 失败: %w", path, err)
		}
		if _, err := os.Lstat(path); err == nil {
			return fmt.Errorf("删除后文件仍然存在: %s", path)
		} else if !os.IsNotExist(err) {
			return fmt.Errorf("校验 uv 组件文件删除结果失败: %w", err)
		}
	}
	return nil
}
