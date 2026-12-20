package golang

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"

	"github.com/jeanhua/lambda/internal/adopt"
	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
	"github.com/jeanhua/lambda/internal/planner"
)

var _ core.Adopter = (*Provider)(nil)

// PlanAdopt plans copying an existing non-managed Go installation into
// Lambda's managed directory.
func (p *Provider) PlanAdopt(ctx context.Context, rt *core.Runtime, inst domain.Installation, req domain.AdoptRequest) (*planner.Plan, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if rt == nil {
		return nil, errors.New("缺少运行时")
	}
	if inst.Provider != "" && inst.Provider != providerID {
		return nil, fmt.Errorf("无法转入其他提供方的安装")
	}
	if inst.Managed {
		return nil, fmt.Errorf("该安装已由 Lambda 托管: %s", inst.Path)
	}
	goos := effectiveGOOS(rt)
	version := NormalizeVersion(inst.Version)
	if err := ValidateVersion(version); err != nil {
		return nil, fmt.Errorf("无法确定有效的 Go 版本号，不能转入托管: %w", err)
	}
	target := managedInstallPath(rt, version)
	label := installName(version)
	return adopt.Build(ctx, rt, adopt.Options{
		Provider:      providerID,
		Name:          label,
		Label:         label,
		Version:       version,
		RawVersion:    inst.RawVersion,
		SourcePath:    inst.Path,
		ManagedRoot:   managedRoot(rt),
		TargetPath:    target,
		ExecutableRel: filepath.Join(binDirName, goExeName(goos)),
		Activation:    managedActivation(target),
		RemoveSource:  req.RemoveSource,
		VerifyFn:      func(root string) error { return verifyGoTree(root, goos) },
	})
}
