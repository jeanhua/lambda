package node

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

// PlanAdopt plans copying an existing non-managed Node.js installation into
// Lambda's managed directory.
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
		return nil, fmt.Errorf("该安装已由 Lambda 托管: %s", inst.Path)
	}
	if strings.TrimSpace(rt.Paths.ManagedDir) == "" {
		return nil, fmt.Errorf("未配置 Lambda 托管目录")
	}
	goos := normalizeGOOS(rt.GOOS)
	version := normalizeNodeVersion(inst.Version)
	if !strictVersionRe.MatchString(version) {
		return nil, fmt.Errorf("无法确定有效的 Node.js 版本号（%q），不能转入托管", inst.Version)
	}
	target := filepath.Join(managedRoot(rt), version)
	relExe := "node.exe"
	if !isWindows(goos) {
		relExe = filepath.Join("bin", "node")
	}
	return adopt.Build(ctx, rt, adopt.Options{
		Provider:      providerID,
		Name:          nodeDisplayName,
		Label:         "Node.js v" + version,
		Version:       version,
		RawVersion:    inst.RawVersion,
		SourcePath:    inst.Path,
		ManagedRoot:   managedRoot(rt),
		TargetPath:    target,
		ExecutableRel: relExe,
		Activation:    activationFor(target, goos),
		RemoveSource:  req.RemoveSource,
	})
}
