package node

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/jeanhua/lambda/internal/config"
	"github.com/jeanhua/lambda/internal/core"
)

// ConfigTargets exposes the user-level npmrc configuration target. The global
// npm configuration is shared by managed and system Node.js installations.
func (p *Provider) ConfigTargets(ctx context.Context, rt *core.Runtime) ([]*config.Target, error) {
	if rt == nil {
		return nil, fmt.Errorf("缺少运行时")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	npmrcPath := strings.TrimSpace(rt.Getenv("NPM_CONFIG_USERCONFIG"))
	if npmrcPath == "" {
		npmrcPath = filepath.Join(rt.Paths.Home, ".npmrc")
	}
	return []*config.Target{config.NewNPMTarget(npmrcPath, rt.HTTP)}, nil
}
