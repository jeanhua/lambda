package python

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/jeanhua/lambda/internal/config"
	"github.com/jeanhua/lambda/internal/planner"
)

func TestConfigTargetsExposePipConfig(t *testing.T) {
	exec := &fakeExecutor{look: map[string]string{}}
	rt, paths := newTestRuntime(t, exec, nil)
	rt.SetOverrides(map[string]string{
		"PIP_CONFIG_FILE": "",
		"APPDATA":         "",
		"AppData":         "",
		"XDG_CONFIG_HOME": "",
	})
	rt.GOOS = "windows"
	p := &Provider{ReleasesURL: "http://invalid.invalid/releases"}

	targets, err := p.ConfigTargets(context.Background(), rt)
	if err != nil {
		t.Fatalf("ConfigTargets: %v", err)
	}
	if len(targets) != 1 {
		t.Fatalf("got %d targets, want 1", len(targets))
	}
	target := targets[0]
	wantPath := filepath.Join(paths.Home, "AppData", "Roaming", "pip", "pip.ini")
	if target.Info.ID != config.TargetPipConfig || target.Info.Provider != "python" {
		t.Errorf("target info = %+v", target.Info)
	}
	if target.Info.Path != wantPath {
		t.Errorf("default pip path = %q, want %q", target.Info.Path, wantPath)
	}
	if target.Info.Name == "" || target.Info.Description == "" || len(target.Info.Fields) == 0 || len(target.Info.Presets) == 0 {
		t.Errorf("target info incomplete: %+v", target.Info)
	}
	if target.Read == nil || target.PlanWrite == nil || target.Test == nil {
		t.Fatal("target callbacks incomplete")
	}
	state, err := target.State(context.Background())
	if err != nil {
		t.Fatalf("State: %v", err)
	}
	if state.Exists || state.Values["index-url"] != config.DefaultPipIndexURL || state.ActivePreset != "official" {
		t.Errorf("default state = %+v", state)
	}
	if _, err := os.Stat(wantPath); !os.IsNotExist(err) {
		t.Errorf("reading state must not create pip config: %v", err)
	}

	// APPDATA overrides the fallback Roaming directory.
	customAppData := filepath.Join(tempDir(t), "roaming")
	rt.SetOverrides(map[string]string{"PIP_CONFIG_FILE": "", "APPDATA": customAppData, "XDG_CONFIG_HOME": ""})
	targets, err = p.ConfigTargets(context.Background(), rt)
	if err != nil {
		t.Fatalf("ConfigTargets (APPDATA): %v", err)
	}
	if want := filepath.Join(customAppData, "pip", "pip.ini"); targets[0].Info.Path != want {
		t.Errorf("APPDATA pip path = %q, want %q", targets[0].Info.Path, want)
	}

	// Applying a preset writes to the resolved path and round-trips.
	mirror := "https://pypi.tuna.tsinghua.edu.cn/simple"
	plan, err := targets[0].PlanWrite(context.Background(), map[string]string{"index-url": mirror})
	if err != nil {
		t.Fatalf("PlanWrite: %v", err)
	}
	if len(plan.SnapshotPaths) != 1 || plan.SnapshotPaths[0] != filepath.Join(customAppData, "pip", "pip.ini") {
		t.Errorf("snapshot paths = %v", plan.SnapshotPaths)
	}
	if _, err := plan.Apply(context.Background(), planner.NopReporter{}); err != nil {
		t.Fatalf("apply: %v", err)
	}
	state, err = targets[0].State(context.Background())
	if err != nil || !state.Exists || state.Values["index-url"] != mirror || state.ActivePreset != "tsinghua" {
		t.Errorf("state after apply = %+v err=%v", state, err)
	}
}

func TestConfigTargetsPipConfigPaths(t *testing.T) {
	exec := &fakeExecutor{look: map[string]string{}}
	rt, paths := newTestRuntime(t, exec, nil)
	p := &Provider{ReleasesURL: "http://invalid.invalid/releases"}
	ctx := context.Background()

	rt.GOOS = "linux"
	rt.SetOverrides(map[string]string{"PIP_CONFIG_FILE": "", "XDG_CONFIG_HOME": ""})
	targets, err := p.ConfigTargets(ctx, rt)
	if err != nil {
		t.Fatalf("ConfigTargets (linux default): %v", err)
	}
	modern := filepath.Join(paths.Home, ".config", "pip", "pip.conf")
	if targets[0].Info.Path != modern {
		t.Fatalf("linux default pip path = %q, want %q", targets[0].Info.Path, modern)
	}
	legacy := filepath.Join(paths.Home, ".pip", "pip.conf")
	writeTestFile(t, legacy, "[global]\nindex-url = https://old.example/simple\n")
	targets, err = p.ConfigTargets(ctx, rt)
	if err != nil {
		t.Fatalf("ConfigTargets (linux legacy): %v", err)
	}
	if targets[0].Info.Path != legacy {
		t.Errorf("linux legacy pip path = %q, want %q", targets[0].Info.Path, legacy)
	}
	writeTestFile(t, modern, "[global]\nindex-url = https://new.example/simple\n")
	targets, err = p.ConfigTargets(ctx, rt)
	if err != nil {
		t.Fatalf("ConfigTargets (linux both): %v", err)
	}
	if targets[0].Info.Path != modern {
		t.Errorf("linux modern pip path = %q, want %q", targets[0].Info.Path, modern)
	}
	xdg := filepath.Join(tempDir(t), "xdg")
	rt.SetOverrides(map[string]string{"PIP_CONFIG_FILE": "", "XDG_CONFIG_HOME": xdg})
	targets, err = p.ConfigTargets(ctx, rt)
	if err != nil {
		t.Fatalf("ConfigTargets (xdg): %v", err)
	}
	if want := filepath.Join(xdg, "pip", "pip.conf"); targets[0].Info.Path != want {
		t.Errorf("xdg pip path = %q, want %q", targets[0].Info.Path, want)
	}

	override := filepath.Join(tempDir(t), "custom", "pip.conf")
	rt.SetOverrides(map[string]string{"PIP_CONFIG_FILE": override, "XDG_CONFIG_HOME": ""})
	targets, err = p.ConfigTargets(ctx, rt)
	if err != nil {
		t.Fatalf("ConfigTargets (PIP_CONFIG_FILE): %v", err)
	}
	if targets[0].Info.Path != override {
		t.Errorf("PIP_CONFIG_FILE pip path = %q, want %q", targets[0].Info.Path, override)
	}

	rt.SetOverrides(map[string]string{"PIP_CONFIG_FILE": "/dev/null"})
	targets, err = p.ConfigTargets(ctx, rt)
	if err != nil {
		t.Fatalf("ConfigTargets (devnull): %v", err)
	}
	if len(targets) != 0 {
		t.Errorf("devnull PIP_CONFIG_FILE should disable target, got %+v", targets)
	}

	rt.GOOS = "windows"
	rt.SetOverrides(map[string]string{"PIP_CONFIG_FILE": "NUL"})
	targets, err = p.ConfigTargets(ctx, rt)
	if err != nil {
		t.Fatalf("ConfigTargets (NUL): %v", err)
	}
	if len(targets) != 0 {
		t.Errorf("NUL PIP_CONFIG_FILE should disable target, got %+v", targets)
	}

	if _, err := p.ConfigTargets(ctx, nil); err == nil {
		t.Error("nil runtime should error")
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := p.ConfigTargets(canceled, rt); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled ConfigTargets error = %v, want context.Canceled", err)
	}
	if len(exec.look) != 0 {
		t.Errorf("unexpected executor usage: %+v", exec)
	}
}
