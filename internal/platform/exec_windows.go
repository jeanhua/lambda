//go:build windows

package platform

import (
	"context"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
)

func isBatchFile(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".cmd", ".bat":
		return true
	}
	return false
}

func quoteBatchArg(s string) string {
	if s == "" {
		return `""`
	}
	// Inside double quotes cmd.exe treats & | < > ( ) as literals. Embedded
	// quotes are rare in tool arguments; escape them for the target program.
	s = strings.ReplaceAll(s, `"`, `\"`)
	return `"` + s + `"`
}

// newRawCommand starts a process with an exact Windows command line. The
// caller is responsible for building a valid line (see ExecRequest).
func newRawCommand(ctx context.Context, line string) (*exec.Cmd, func(), error) {
	cmd := exec.CommandContext(ctx, "cmd.exe")
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow: true,
		CmdLine:    line,
	}
	return cmd, nil, nil
}

func newPlatformCommand(ctx context.Context, path string, args []string) (*exec.Cmd, func(), error) {
	if isBatchFile(path) {
		parts := make([]string, 0, len(args)+1)
		parts = append(parts, quoteBatchArg(path))
		for _, a := range args {
			parts = append(parts, quoteBatchArg(a))
		}
		line := strings.Join(parts, " ")
		cmd := exec.CommandContext(ctx, "cmd.exe")
		full := `cmd.exe /d /s /c "` + line + `"`
		cmd.SysProcAttr = &syscall.SysProcAttr{
			HideWindow: true,
			CmdLine:    full,
		}
		return cmd, nil, nil
	}
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	return cmd, nil, nil
}
