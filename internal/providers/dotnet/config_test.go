package dotnet

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/jeanhua/lambda/internal/config"
	"github.com/jeanhua/lambda/internal/planner"
)

func TestConfigTargetsExposeNuGetConfig(t *testing.T) {
	exec := &fakeExecutor{look: map[string]string{}}
	rt, paths := newTestRuntime(t, exec, nil)
	rt.SetOverrides(map[string]string{"APPDATA": "", "AppData": ""})
	rt.GOOS = "windows"
	p := &Provider{ReleasesIndexURL: "http://invalid.invalid/"}

	targets, err := p.ConfigTargets(context.Background(), rt)
	if err != nil {
		t.Fatalf("ConfigTargets: %v", err)
	}
	if len(targets) != 1 {
		t.Fatalf("got %d targets, want 1", len(targets))
	}
	target := targets[0]
	wantPath := filepath.Join(paths.Home, "AppData", "Roaming", "NuGet", "NuGet.Config")
	if target.Info.ID != config.TargetNuGetConfig || target.Info.Provider != "dotnet" {
		t.Errorf("target info = %+v", target.Info)
	}
	if target.Info.Path != wantPath {
		t.Errorf("default NuGet.Config path = %q, want %q", target.Info.Path, wantPath)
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
	if state.Exists || state.Values["url"] != config.DefaultNuGetSource || state.ActivePreset != "official" {
		t.Errorf("default state = %+v", state)
	}
	if _, err := os.Stat(wantPath); !os.IsNotExist(err) {
		t.Errorf("reading state must not create NuGet.Config: %v", err)
	}

	// APPDATA overrides the fallback Roaming directory.
	customAppData := filepath.Join(tempDir(t), "roaming")
	rt.SetOverrides(map[string]string{"APPDATA": customAppData})
	targets, err = p.ConfigTargets(context.Background(), rt)
	if err != nil {
		t.Fatalf("ConfigTargets (APPDATA): %v", err)
	}
	wantCustom := filepath.Join(customAppData, "NuGet", "NuGet.Config")
	if targets[0].Info.Path != wantCustom {
		t.Errorf("APPDATA NuGet.Config path = %q, want %q", targets[0].Info.Path, wantCustom)
	}

	mirror := "https://repo.huaweicloud.com/repository/nuget/v3/index.json"
	plan, err := targets[0].PlanWrite(context.Background(), map[string]string{"url": mirror})
	if err != nil {
		t.Fatalf("PlanWrite: %v", err)
	}
	if len(plan.SnapshotPaths) != 1 || plan.SnapshotPaths[0] != wantCustom {
		t.Errorf("snapshot paths = %v", plan.SnapshotPaths)
	}
	if _, err := plan.Apply(context.Background(), planner.NopReporter{}); err != nil {
		t.Fatalf("apply: %v", err)
	}
	state, err = targets[0].State(context.Background())
	if err != nil || !state.Exists || state.Values["url"] != mirror || state.ActivePreset != "huawei" {
		t.Errorf("state after apply = %+v err=%v", state, err)
	}

	// Non-Windows uses ~/.nuget/NuGet/NuGet.Config.
	rt.GOOS = "linux"
	rt.SetOverrides(map[string]string{"APPDATA": ""})
	targets, err = p.ConfigTargets(context.Background(), rt)
	if err != nil {
		t.Fatalf("ConfigTargets (linux): %v", err)
	}
	if want := filepath.Join(paths.Home, ".nuget", "NuGet", "NuGet.Config"); targets[0].Info.Path != want {
		t.Errorf("linux NuGet.Config path = %q, want %q", targets[0].Info.Path, want)
	}

	if _, err := p.ConfigTargets(context.Background(), nil); err == nil {
		t.Error("nil runtime should error")
	}
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := p.ConfigTargets(canceled, rt); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled ConfigTargets error = %v, want context.Canceled", err)
	}
}
