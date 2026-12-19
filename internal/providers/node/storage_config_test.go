package node

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jeanhua/lambda/internal/config"
	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
)

func TestConfigTargets(t *testing.T) {
	exec := &fakeExecutor{}
	rt, base := newTestRuntime(t, exec)
	p := &Provider{distBase: defaultDistBase}

	targets, err := p.ConfigTargets(context.Background(), rt)
	if err != nil {
		t.Fatalf("ConfigTargets: %v", err)
	}
	if len(targets) != 1 {
		t.Fatalf("got %d targets, want 1", len(targets))
	}
	target := targets[0]
	wantDefault := filepath.Join(rt.Paths.Home, ".npmrc")
	if target.Info.ID != config.TargetNPMUser || target.Info.Provider != domain.ProviderNode {
		t.Errorf("target info = %+v", target.Info)
	}
	if target.Info.Path != wantDefault {
		t.Errorf("default npmrc path = %q, want %q", target.Info.Path, wantDefault)
	}
	if target.Info.Name == "" || len(target.Info.Fields) == 0 {
		t.Errorf("target info incomplete: %+v", target.Info)
	}
	state, err := target.State(context.Background())
	if err != nil {
		t.Fatalf("State: %v", err)
	}
	if state.Exists {
		t.Error("default npmrc should not exist before any write")
	}
	if _, err := os.Stat(wantDefault); !os.IsNotExist(err) {
		t.Errorf("reading config state must not create npmrc: %v", err)
	}

	custom := filepath.Join(base, "custom", "npmrc")
	writeFile(t, custom, "registry=https://registry.npmmirror.com/\n")
	overrideEnv(rt, map[string]string{"NPM_CONFIG_USERCONFIG": custom})
	targets, err = p.ConfigTargets(context.Background(), rt)
	if err != nil {
		t.Fatalf("ConfigTargets (custom): %v", err)
	}
	if targets[0].Info.Path != custom {
		t.Errorf("custom npmrc path = %q, want %q", targets[0].Info.Path, custom)
	}
	state, err = targets[0].State(context.Background())
	if err != nil {
		t.Fatalf("State (custom): %v", err)
	}
	if !state.Exists || state.Values["registry"] != "https://registry.npmmirror.com/" {
		t.Errorf("custom state = %+v", state)
	}
}

func TestStorageLocationsCommands(t *testing.T) {
	exec := &fakeExecutor{}
	rt, base := newTestRuntime(t, exec)
	_, runtimeRoot, npm := setupSelectedRuntime(t, rt, "24.16.0")

	npmCache := filepath.Join(base, "npm-cache")
	pnpmStore := filepath.Join(base, "pnpm-store")
	yarnCache := filepath.Join(base, "yarn-cache")
	for _, dir := range []string{npmCache, pnpmStore, yarnCache} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", dir, err)
		}
	}
	pnpmExe := filepath.Join(base, "bin", "pnpm")
	yarnExe := filepath.Join(base, "bin", "yarn")
	exec.lookPaths = map[string]string{"pnpm": pnpmExe, "yarn": yarnExe}

	var calls []core.ExecRequest
	exec.runFunc = func(ctx context.Context, req core.ExecRequest) (core.ExecResult, error) {
		calls = append(calls, req)
		switch {
		case normCmdPath(req.Command) == normCmdPath(npm) && strings.Join(req.Args, " ") == "config get cache":
			return core.ExecResult{Stdout: npmCache + "\n"}, nil
		case normCmdPath(req.Command) == normCmdPath(pnpmExe) && strings.Join(req.Args, " ") == "store path":
			return core.ExecResult{Stdout: pnpmStore + "\n"}, nil
		case normCmdPath(req.Command) == normCmdPath(yarnExe) && strings.Join(req.Args, " ") == "cache dir":
			return core.ExecResult{Stdout: yarnCache + "\n"}, nil
		default:
			return core.ExecResult{ExitCode: 1}, fmt.Errorf("unexpected command %s %v", req.Command, req.Args)
		}
	}

	p := &Provider{distBase: defaultDistBase}
	locations, err := p.StorageLocations(context.Background(), rt)
	if err != nil {
		t.Fatalf("StorageLocations: %v", err)
	}
	if len(locations) != 3 {
		t.Fatalf("got %d locations: %+v", len(locations), locations)
	}
	wantPaths := []string{npmCache, pnpmStore, yarnCache}
	wantNames := []string{"npm 缓存", "pnpm 存储", "yarn 缓存"}
	wantRisks := []string{"low", "medium", "low"}
	for i := range locations {
		loc := locations[i]
		cleaned := cleanAbs(wantPaths[i])
		if loc.Path != cleaned {
			t.Errorf("location[%d].Path = %q, want %q", i, loc.Path, cleaned)
		}
		if loc.Name != wantNames[i] {
			t.Errorf("location[%d].Name = %q, want %q", i, loc.Name, wantNames[i])
		}
		if loc.Kind != "cache" || loc.Provider != providerID {
			t.Errorf("location[%d] kind/provider = %s/%s", i, loc.Kind, loc.Provider)
		}
		if loc.ID != core.LocationID(providerID, "cache", core.CanonicalPath(cleaned)) {
			t.Errorf("location[%d].ID = %q", i, loc.ID)
		}
		if !loc.Exists || !loc.Cleanable || loc.Risk != wantRisks[i] {
			t.Errorf("location[%d] flags = exists:%v cleanable:%v risk:%q", i, loc.Exists, loc.Cleanable, loc.Risk)
		}
		if loc.SizeBytes != 0 {
			t.Errorf("location[%d].SizeBytes = %d, want 0 for provider", i, loc.SizeBytes)
		}
		if loc.LastModified.IsZero() {
			t.Errorf("location[%d].LastModified is zero", i)
		}
	}
	if !locations[0].Relocatable || locations[0].RelocateKind != "npm.cache" {
		t.Errorf("npm location relocation fields = relocatable:%v kind:%q", locations[0].Relocatable, locations[0].RelocateKind)
	}
	if locations[1].Relocatable || locations[1].RelocateKind != "" {
		t.Errorf("pnpm location should not be relocatable: %+v", locations[1])
	}
	if !strings.Contains(locations[1].Description, "硬链接") {
		t.Errorf("pnpm description should mention hardlinks: %q", locations[1].Description)
	}
	if locations[2].Relocatable || locations[2].RelocateKind != "" {
		t.Errorf("yarn location should not be relocatable: %+v", locations[2])
	}

	if len(calls) != 3 {
		t.Fatalf("got %d tool calls: %+v", len(calls), calls)
	}
	wantBinPrefix := nodeBinDir(runtimeRoot, rt.GOOS) + pathListSeparator(rt.GOOS)
	for _, call := range calls {
		if call.Timeout <= 0 || call.Timeout > 10*time.Second {
			t.Errorf("command %s timeout = %v, want <= 10s probe timeout", call.Args, call.Timeout)
		}
		val, ok := envValue(call.Env, "PATH", rt.GOOS)
		if !ok || !strings.HasPrefix(val, wantBinPrefix) {
			t.Errorf("command %s PATH = %q (found=%v), want prefix %q", call.Args, val, ok, wantBinPrefix)
		}
	}
}

func expectedFallbackPaths(rt *core.Runtime, localDir, xdgDir string) (npm, pnpm, yarn string) {
	home := rt.Paths.Home
	switch normalizeGOOS(rt.GOOS) {
	case "windows":
		return filepath.Join(localDir, "npm-cache"),
			filepath.Join(localDir, "pnpm", "store"),
			filepath.Join(localDir, "Yarn", "Cache")
	case "darwin":
		return filepath.Join(home, ".npm"),
			filepath.Join(home, "Library", "pnpm", "store"),
			filepath.Join(home, "Library", "Caches", "Yarn")
	default:
		return filepath.Join(home, ".npm"),
			filepath.Join(xdgDir, "pnpm", "store"),
			filepath.Join(home, ".cache", "yarn")
	}
}

func TestStorageLocationsFallbacks(t *testing.T) {
	t.Run("defaults and existing fallback dirs", func(t *testing.T) {
		exec := &fakeExecutor{}
		rt, base := newTestRuntime(t, exec)
		localDir := filepath.Join(base, "localappdata")
		xdgDir := filepath.Join(base, "xdgdata")
		overrideEnv(rt, map[string]string{"LOCALAPPDATA": localDir, "XDG_DATA_HOME": xdgDir})
		wantNPM, wantPNPM, wantYarn := expectedFallbackPaths(rt, localDir, xdgDir)

		p := &Provider{distBase: defaultDistBase}
		locations, err := p.StorageLocations(context.Background(), rt)
		if err != nil {
			t.Fatalf("StorageLocations: %v", err)
		}
		if len(locations) != 1 {
			t.Fatalf("expected only npm cache fallback, got %+v", locations)
		}
		if locations[0].Path != cleanAbs(wantNPM) || locations[0].Exists {
			t.Errorf("npm fallback = %+v, want path %q not existing", locations[0], cleanAbs(wantNPM))
		}

		for _, dir := range []string{wantNPM, wantPNPM, wantYarn} {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatalf("mkdir %s: %v", dir, err)
			}
		}
		locations, err = p.StorageLocations(context.Background(), rt)
		if err != nil {
			t.Fatalf("StorageLocations (dirs exist): %v", err)
		}
		if len(locations) != 3 {
			t.Fatalf("expected 3 locations when fallback dirs exist, got %+v", locations)
		}
		wantPaths := []string{cleanAbs(wantNPM), cleanAbs(wantPNPM), cleanAbs(wantYarn)}
		for i, loc := range locations {
			if loc.Path != wantPaths[i] || !loc.Exists {
				t.Errorf("location[%d] = path:%q exists:%v, want path:%q exists:true", i, loc.Path, loc.Exists, wantPaths[i])
			}
		}
	})

	t.Run("tools detected but commands fail", func(t *testing.T) {
		exec := &fakeExecutor{}
		rt, base := newTestRuntime(t, exec)
		localDir := filepath.Join(base, "localappdata")
		xdgDir := filepath.Join(base, "xdgdata")
		overrideEnv(rt, map[string]string{"LOCALAPPDATA": localDir, "XDG_DATA_HOME": xdgDir})
		wantNPM, wantPNPM, wantYarn := expectedFallbackPaths(rt, localDir, xdgDir)

		pnpmExe := filepath.Join(base, "bin", "pnpm")
		yarnExe := filepath.Join(base, "bin", "yarn")
		exec.lookPaths = map[string]string{"pnpm": pnpmExe, "yarn": yarnExe}
		exec.runFunc = func(ctx context.Context, req core.ExecRequest) (core.ExecResult, error) {
			return core.ExecResult{Stderr: "usage error", ExitCode: 1}, errors.New("exit status 1")
		}

		p := &Provider{distBase: defaultDistBase}
		locations, err := p.StorageLocations(context.Background(), rt)
		if err != nil {
			t.Fatalf("StorageLocations: %v", err)
		}
		if len(locations) != 3 {
			t.Fatalf("expected 3 locations when pnpm/yarn detected, got %+v", locations)
		}
		wantPaths := []string{cleanAbs(wantNPM), cleanAbs(wantPNPM), cleanAbs(wantYarn)}
		wantExists := []bool{false, false, false}
		for i, loc := range locations {
			if loc.Path != wantPaths[i] {
				t.Errorf("location[%d].Path = %q, want %q", i, loc.Path, wantPaths[i])
			}
			if loc.Exists != wantExists[i] {
				t.Errorf("location[%d].Exists = %v, want %v", i, loc.Exists, wantExists[i])
			}
		}
		if locations[1].Risk != "medium" || locations[2].Risk != "low" {
			t.Errorf("risks = %q, %q", locations[1].Risk, locations[2].Risk)
		}
	})
}

func TestStorageLocationsDeduplicates(t *testing.T) {
	exec := &fakeExecutor{}
	rt, base := newTestRuntime(t, exec)
	_, _, npm := setupSelectedRuntime(t, rt, "24.16.0")
	shared := filepath.Join(base, "shared-cache")
	if err := os.MkdirAll(shared, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	pnpmExe := filepath.Join(base, "bin", "pnpm")
	exec.lookPaths = map[string]string{"pnpm": pnpmExe}
	exec.runFunc = func(ctx context.Context, req core.ExecRequest) (core.ExecResult, error) {
		switch {
		case normCmdPath(req.Command) == normCmdPath(npm) && strings.Join(req.Args, " ") == "config get cache":
			return core.ExecResult{Stdout: shared + "\n"}, nil
		case normCmdPath(req.Command) == normCmdPath(pnpmExe) && strings.Join(req.Args, " ") == "store path":
			return core.ExecResult{Stdout: shared + "\n"}, nil
		default:
			return core.ExecResult{ExitCode: 1}, fmt.Errorf("unexpected command %s %v", req.Command, req.Args)
		}
	}
	p := &Provider{distBase: defaultDistBase}
	locations, err := p.StorageLocations(context.Background(), rt)
	if err != nil {
		t.Fatalf("StorageLocations: %v", err)
	}
	if len(locations) != 1 {
		t.Fatalf("duplicate paths were not removed: %+v", locations)
	}
	if locations[0].Name != "npm 缓存" || locations[0].Path != cleanAbs(shared) {
		t.Errorf("unexpected kept location: %+v", locations[0])
	}
}
