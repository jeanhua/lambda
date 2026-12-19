//go:build !windows

package platform

import (
	"context"
	"fmt"
	"os/exec"
)

func newPlatformCommand(ctx context.Context, path string, args []string) (*exec.Cmd, func(), error) {
	return exec.CommandContext(ctx, path, args...), nil, nil
}

func newRawCommand(context.Context, string) (*exec.Cmd, func(), error) {
	return nil, nil, fmt.Errorf("RawCommandLine is only supported on Windows")
}
