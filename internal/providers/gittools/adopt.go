package gittools

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/jeanhua/lambda/internal/adopt"
	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
	"github.com/jeanhua/lambda/internal/planner"
)

var _ core.Adopter = (*Provider)(nil)

// PlanAdopt plans copying an existing non-managed Git-related installation
// into Lambda's managed directory.
func (p *Provider) PlanAdopt(ctx context.Context, rt *core.Runtime, inst domain.Installation, req domain.AdoptRequest) (*planner.Plan, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if rt == nil {
		return nil, fmt.Errorf("缺少运行时")
	}
	if inst.Provider != "" && inst.Provider != p.spec.id {
		return nil, fmt.Errorf("无法转入其他提供方的安装")
	}
	if inst.Managed {
		return nil, fmt.Errorf("该 %s 安装已由 Lambda 托管: %s", p.spec.name, inst.Path)
	}
	version := normalizeRequestedVersion(inst.Version)
	if version == "" || version == unknownVer {
		return nil, fmt.Errorf("无法确定有效的 %s 版本号（%q），不能转入托管", p.spec.name, inst.Version)
	}
	if err := validateVersion(version); err != nil {
		return nil, fmt.Errorf("无法确定有效的 %s 版本号，不能转入托管: %w", p.spec.name, err)
	}
	root, err := managedRootFor(rt, p.spec.id)
	if err != nil {
		return nil, err
	}
	goos := goosOf(rt)
	rel, err := adopt.RelativeExecutable(inst.Path, inst.Executable)
	if err != nil {
		if exe := firstExecutableInRoot(p.spec.id, goos, inst.Path); exe != "" {
			rel, err = adopt.RelativeExecutable(inst.Path, exe)
		}
	}
	if err != nil {
		return nil, fmt.Errorf("无法定位 %s 可执行文件: %w", p.spec.command, err)
	}
	target := filepath.Join(root, safeDirName(version))
	targetExe := filepath.Join(target, rel)
	label := strings.TrimSpace(p.spec.name + " " + version)
	var warnings []string
	if p.spec.id == domain.ProviderGit && isWindows(goos) {
		warnings = append(warnings, "转入托管会完整复制整个 Git 目录；原安装若包含 Git Bash、凭据助手或自定义配置，也会一并复制。")
	}
	return adopt.Build(ctx, rt, adopt.Options{
		Provider:      p.spec.id,
		Name:          p.spec.name,
		Label:         label,
		Version:       version,
		RawVersion:    inst.RawVersion,
		SourcePath:    inst.Path,
		ManagedRoot:   root,
		TargetPath:    target,
		ExecutableRel: rel,
		Activation:    activationFor(p.spec, target, targetExe),
		Warnings:      warnings,
		RemoveSource:  req.RemoveSource,
	})
}
