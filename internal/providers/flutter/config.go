package flutter

import (
	"context"
	"fmt"

	"github.com/jeanhua/lambda/internal/config"
	"github.com/jeanhua/lambda/internal/core"
)

// ConfigTargets exposes the pub / Flutter mirror environment target. It is
// independent of installed SDKs because the variables apply to every Dart and
// Flutter installation.
func (p *Provider) ConfigTargets(ctx context.Context, rt *core.Runtime) ([]*config.Target, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if rt == nil {
		return nil, fmt.Errorf("缺少运行时")
	}
	hooks := config.PubEnvHooks{Getenv: rt.Getenv}
	if rt.UserEnv != nil {
		hooks.UpdateUserEnv = func(ctx context.Context, set map[string]string, unset []string, reason string) ([]string, error) {
			return rt.UserEnv(ctx, core.UserEnvUpdate{Set: set, Unset: unset, Reason: reason})
		}
	}
	return []*config.Target{config.NewPubTarget(rt.HTTP, hooks)}, nil
}
