package node

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jeanhua/lambda/internal/core"
)

func TestResolveRelocationNPMDirs(t *testing.T) {
	exec := &fakeExecutor{}
	rt, base := newTestRuntime(t, exec)
	env := map[string]string{
		"NPM_CONFIG_USERCONFIG": "",
		"npm_config_prefix":     "",
		"NPM_CONFIG_PREFIX":     "",
		"npm_config_cache":      "",
		"NPM_CONFIG_CACHE":      "",
	}
	overrideEnv(rt, env)
	_, _, npm := setupSelectedRuntime(t, rt, "24.16.0")
	prefix := filepath.Join(base, "npm-global")
	cacheDir := filepath.Join(base, "npm-cache-custom")
	for _, dir := range []string{prefix, cacheDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	exec.runFunc = func(ctx context.Context, req core.ExecRequest) (core.ExecResult, error) {
		if normCmdPath(req.Command) != normCmdPath(npm) {
			return core.ExecResult{ExitCode: 1}, fmt.Errorf("unexpected executable %s", req.Command)
		}
		switch strings.Join(req.Args, " ") {
		case "config get prefix":
			return core.ExecResult{Stdout: prefix + "\n"}, nil
		case "config get cache":
			return core.ExecResult{Stdout: cacheDir + "\n"}, nil
		default:
			return core.ExecResult{ExitCode: 1}, fmt.Errorf("unexpected args %v", req.Args)
		}
	}
	p := &Provider{distBase: defaultDistBase}
	ctx := context.Background()

	for _, key := range []string{"npmPrefix", "npm.prefix", "NPM_CONFIG_PREFIX", "prefix"} {
		loc, ok, err := p.ResolveRelocation(ctx, rt, key)
		if err != nil || !ok {
			t.Fatalf("ResolveRelocation(%s) = (%+v, %v, %v)", key, loc, ok, err)
		}
		if !core.SamePath(loc.Path, prefix) || loc.Kind != "tools" || !loc.Relocatable || loc.RelocateKind != "npm.prefix" || loc.Cleanable || !loc.Exists {
			t.Errorf("ResolveRelocation(%s) = %+v", key, loc)
		}
		if loc.Provider != providerID || loc.Name == "" || loc.Description == "" {
			t.Errorf("ResolveRelocation(%s) metadata = %+v", key, loc)
		}
	}
	for _, key := range []string{"npmCache", "npm.cache", "NPM_CONFIG_CACHE", "cache"} {
		loc, ok, err := p.ResolveRelocation(ctx, rt, key)
		if err != nil || !ok {
			t.Fatalf("ResolveRelocation(%s) = (%+v, %v, %v)", key, loc, ok, err)
		}
		if !core.SamePath(loc.Path, cacheDir) || loc.Kind != "cache" || !loc.Relocatable || loc.RelocateKind != "npm.cache" || !loc.Cleanable || !loc.Exists {
			t.Errorf("ResolveRelocation(%s) = %+v", key, loc)
		}
	}
	if _, ok, err := p.ResolveRelocation(ctx, rt, "unknown"); err != nil || ok {
		t.Errorf("ResolveRelocation(unknown) = (%v, %v)", ok, err)
	}
	if _, _, err := p.ResolveRelocation(ctx, nil, "npmCache"); err == nil {
		t.Error("ResolveRelocation(nil runtime) should fail")
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, _, err := p.ResolveRelocation(canceled, rt, "npmCache"); err == nil {
		t.Error("ResolveRelocation(canceled) should fail")
	}

	// Probe failures: cache falls back to the platform default, prefix errors.
	exec.runFunc = func(ctx context.Context, req core.ExecRequest) (core.ExecResult, error) {
		return core.ExecResult{ExitCode: 1}, fmt.Errorf("probe failed")
	}
	fallback, ok, err := p.ResolveRelocation(ctx, rt, "npmCache")
	if err != nil || !ok || !core.SamePath(fallback.Path, defaultNPMPCache(rt)) {
		t.Errorf("fallback npm cache = (%+v, %v, %v), want %q", fallback, ok, err, defaultNPMPCache(rt))
	}
	if _, _, err := p.ResolveRelocation(ctx, rt, "npmPrefix"); err == nil || !strings.Contains(err.Error(), "无法确定 npm 全局安装目录") {
		t.Errorf("prefix probe failure error = %v", err)
	}
}
