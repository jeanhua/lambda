package buildtools

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/jeanhua/lambda/internal/config"
	"github.com/jeanhua/lambda/internal/core"
)

// ConfigTargets implements core.ConfigSource for Gradle only. It exposes the
// dedicated Gradle init script that rewrites Maven Central to a mirror.
func (p *GradleProvider) ConfigTargets(ctx context.Context, rt *core.Runtime) ([]*config.Target, error) {
	if rt == nil {
		return nil, fmt.Errorf("缺少运行时")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	dir := strings.TrimSpace(rt.Getenv("GRADLE_USER_HOME"))
	if dir == "" {
		home := strings.TrimSpace(rt.Paths.Home)
		if home == "" {
			if h, err := os.UserHomeDir(); err == nil {
				home = strings.TrimSpace(h)
			}
		}
		if home == "" {
			return nil, fmt.Errorf("无法确定 Gradle 用户目录：HOME 未设置且 GRADLE_USER_HOME 为空")
		}
		dir = filepath.Join(home, ".gradle")
	} else {
		dir = cleanAbs(dir)
	}
	scriptPath := filepath.Join(dir, "init.d", "lambda-repositories.gradle")
	return []*config.Target{
		config.NewGradleInitTarget(scriptPath, rt.HTTP),
	}, nil
}
