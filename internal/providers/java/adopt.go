package java

import (
	"context"
	"fmt"
	"path/filepath"

	"github.com/jeanhua/lambda/internal/adopt"
	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
	"github.com/jeanhua/lambda/internal/planner"
)

var _ core.Adopter = (*Provider)(nil)

// PlanAdopt plans copying an existing non-managed JDK into Lambda's managed
// directory.
func (p *Provider) PlanAdopt(ctx context.Context, rt *core.Runtime, inst domain.Installation, req domain.AdoptRequest) (*planner.Plan, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if rt == nil {
		return nil, fmt.Errorf("缺少运行时")
	}
	if inst.Provider != "" && inst.Provider != providerID {
		return nil, fmt.Errorf("无法转入其他提供方的安装")
	}
	if inst.Managed {
		return nil, fmt.Errorf("该 JDK 已由 Lambda 托管: %s", inst.Path)
	}
	version := normalizeVersion(inst.Version)
	if err := validateVersionString(version); err != nil {
		return nil, fmt.Errorf("无法确定有效的 JDK 版本号，不能转入托管: %w", err)
	}
	root, err := managedRootDir(rt)
	if err != nil {
		return nil, err
	}
	goos := goosOf(rt)
	target := filepath.Join(root, safeDirName(version))
	label := "JDK " + version
	return adopt.Build(ctx, rt, adopt.Options{
		Provider:      providerID,
		Name:          label,
		Label:         label,
		Version:       version,
		RawVersion:    inst.RawVersion,
		SourcePath:    inst.Path,
		ManagedRoot:   root,
		TargetPath:    target,
		ExecutableRel: filepath.Join("bin", exeName(goos, "java")),
		Activation:    activationFor(target),
		RemoveSource:  req.RemoveSource,
	})
}
