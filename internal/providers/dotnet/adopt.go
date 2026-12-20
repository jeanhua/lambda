package dotnet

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

// PlanAdopt plans copying an existing non-managed .NET installation into
// Lambda's managed directory.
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
		return nil, fmt.Errorf("该 .NET 安装已由 Lambda 托管: %s", inst.Path)
	}
	if strings.TrimSpace(rt.Paths.ManagedDir) == "" {
		return nil, fmt.Errorf("未配置 Lambda 托管目录")
	}
	version := NormalizeVersion(inst.Version)
	if !hasVersionShape(version) {
		return nil, fmt.Errorf("无法确定有效的 .NET SDK 版本号（%q），不能转入托管", inst.Version)
	}
	goos := effectiveGOOS(rt)
	rel, err := adopt.RelativeExecutable(inst.Path, inst.Executable)
	if err != nil {
		if exe := findDotnetExecutable(inst.Path, goos); exe != "" {
			rel, err = adopt.RelativeExecutable(inst.Path, exe)
		}
	}
	if err != nil {
		return nil, fmt.Errorf("无法定位 dotnet 可执行文件: %w", err)
	}
	target := managedInstallPath(rt, version)
	targetExe := filepath.Join(target, rel)
	label := strings.TrimSpace(inst.Name)
	if label == "" {
		label = displayName(version)
	}
	return adopt.Build(ctx, rt, adopt.Options{
		Provider:      providerID,
		Name:          label,
		Label:         label,
		Version:       version,
		RawVersion:    inst.RawVersion,
		SourcePath:    inst.Path,
		ManagedRoot:   managedRoot(rt),
		TargetPath:    target,
		ExecutableRel: rel,
		Activation:    dotnetActivation(target, targetExe),
		RemoveSource:  req.RemoveSource,
	})
}
