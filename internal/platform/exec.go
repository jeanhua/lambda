package platform

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/jeanhua/lambda/internal/core"
)

// RealExecutor runs child processes directly without a shell (batch files on
// Windows are handled explicitly by the platform-specific command builder).
type RealExecutor struct{}

// ExitError wraps a non-zero process exit with captured output.
type ExitError struct {
	Code   int
	Stderr string
	Err    error
}

func (e *ExitError) Error() string {
	msg := strings.TrimSpace(e.Stderr)
	if msg == "" && e.Err != nil {
		msg = e.Err.Error()
	}
	if msg == "" {
		msg = fmt.Sprintf("exit status %d", e.Code)
	}
	return msg
}

func (e *ExitError) Unwrap() error { return e.Err }

// LookPath resolves an executable using the current process PATH.
func (RealExecutor) LookPath(file string) (string, error) {
	return exec.LookPath(file)
}

// Run executes req.Command with args, capturing stdout/stderr. Non-zero exits
// return the captured result together with *ExitError.
func (RealExecutor) Run(ctx context.Context, req core.ExecRequest) (core.ExecResult, error) {
	res := core.ExecResult{}
	if strings.TrimSpace(req.Command) == "" {
		return res, fmt.Errorf("empty command")
	}
	if req.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, req.Timeout)
		defer cancel()
	}
	path := req.Command
	if !strings.ContainsAny(req.Command, `/\`) {
		found, err := exec.LookPath(req.Command)
		if err != nil {
			return res, fmt.Errorf("找不到可执行文件 %q: %w", req.Command, err)
		}
		path = found
	} else if !filepath.IsAbs(path) {
		if abs, err := filepath.Abs(path); err == nil {
			path = abs
		}
	}
	start := time.Now()
	var cmd *exec.Cmd
	var cleanup func()
	var err error
	if req.RawCommandLine != "" {
		cmd, cleanup, err = newRawCommand(ctx, req.RawCommandLine)
	} else {
		cmd, cleanup, err = newPlatformCommand(ctx, path, req.Args)
	}
	if err != nil {
		return res, err
	}
	if cleanup != nil {
		defer cleanup()
	}
	if req.Dir != "" {
		cmd.Dir = req.Dir
	}
	if len(req.Env) > 0 {
		cmd.Env = req.Env
	} else {
		cmd.Env = os.Environ()
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	// A cancelled parent context should not leave child processes running.
	cmd.WaitDelay = 2 * time.Second
	runErr := cmd.Run()
	res.Stdout = stdout.String()
	res.Stderr = stderr.String()
	res.Duration = time.Since(start)
	if runErr == nil {
		return res, nil
	}
	var exitErr *exec.ExitError
	if errors.As(runErr, &exitErr) {
		res.ExitCode = exitErr.ExitCode()
		return res, &ExitError{Code: res.ExitCode, Stderr: res.Stderr, Err: runErr}
	}
	res.ExitCode = -1
	if ctx.Err() != nil {
		return res, ctx.Err()
	}
	return res, runErr
}
