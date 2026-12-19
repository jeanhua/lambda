//go:build !windows

package platform

import (
	"context"
	"os/exec"
)

func newPlatformCommand(ctx context.Context, path string, args []string) (*exec.Cmd, func(), error) {
	return exec.CommandContext(ctx, path, args...), nil, nil
}
