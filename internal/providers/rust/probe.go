package rust

import (
	"context"
	"regexp"
	"strings"

	"github.com/jeanhua/lambda/internal/core"
)

var rustcVersionRe = regexp.MustCompile(`^rustc\s+(\S+)`)

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	return strings.TrimSpace(strings.TrimSuffix(s, "\r"))
}

// parseRustcVersion parses "rustc 1.85.0 (hash date)" into "1.85.0".
func parseRustcVersion(line string) string {
	m := rustcVersionRe.FindStringSubmatch(firstLine(line))
	if len(m) == 2 {
		return m[1]
	}
	return ""
}

// parseVersionOutput returns the version token (second field of the first line)
// for outputs such as "cargo 1.85.0 (...)" or "rustup 1.27.1 (...)".
func parseVersionOutput(output string) string {
	line := firstLine(output)
	if line == "" {
		return ""
	}
	fields := strings.Fields(line)
	if len(fields) < 2 {
		return ""
	}
	return fields[1]
}

// probeRustcVersion runs "<rustc> --version" and parses its first line. Output
// is parsed even when the command exits non-zero.
func probeRustcVersion(ctx context.Context, rt *core.Runtime, exe string) (version, raw string) {
	res, _ := rt.Exec.Run(ctx, core.ExecRequest{
		Command: exe,
		Args:    []string{"--version"},
		Timeout: probeTimeout,
	})
	raw = firstLine(res.Stdout)
	if raw == "" {
		raw = firstLine(res.Stderr)
	}
	return parseRustcVersion(raw), raw
}

// probeCommandVersion runs "<exe> --version" with an optional environment and
// parses generic tool version output. Non-zero exits are tolerated when the
// output is still useful.
func probeCommandVersion(ctx context.Context, rt *core.Runtime, exe string, env []string) string {
	res, _ := rt.Exec.Run(ctx, core.ExecRequest{
		Command: exe,
		Args:    []string{"--version"},
		Env:     env,
		Timeout: probeTimeout,
	})
	if v := parseVersionOutput(res.Stdout); v != "" {
		return v
	}
	return parseVersionOutput(res.Stderr)
}

func describeExecError(res core.ExecResult, err error) string {
	if err == nil {
		return ""
	}
	out := strings.TrimSpace(res.Stderr)
	if out == "" {
		out = strings.TrimSpace(res.Stdout)
	}
	if out == "" {
		return truncateText(err.Error(), 4000)
	}
	if strings.Contains(err.Error(), out) {
		return truncateText(err.Error(), 4000)
	}
	return truncateText(err.Error()+": "+out, 4000)
}

func truncateText(s string, maxRunes int) string {
	r := []rune(s)
	if maxRunes <= 0 || len(r) <= maxRunes {
		return s
	}
	return string(r[:maxRunes]) + "…（输出已截断）"
}
