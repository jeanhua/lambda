package java

import (
	"context"
	"path/filepath"

	"github.com/jeanhua/lambda/internal/config"
	"github.com/jeanhua/lambda/internal/core"
)

// ConfigTargets exposes the user-level Maven settings.xml mirror target even
// when Maven itself is not installed.
func (p *Provider) ConfigTargets(ctx context.Context, rt *core.Runtime) ([]*config.Target, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	settingsPath := filepath.Join(rt.Paths.Home, ".m2", "settings.xml")
	return []*config.Target{
		config.NewMavenTarget(settingsPath, rt.HTTP),
	}, nil
}
