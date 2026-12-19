package rust

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jeanhua/lambda/internal/config"
	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
)

func assertCargoTarget(t *testing.T, target *config.Target, id, name, cargoHome string) {
	t.Helper()
	if target == nil {
		t.Fatalf("target %s is nil", id)
	}
	if target.Info.ID != id {
		t.Errorf("Info.ID = %q, want %q", target.Info.ID, id)
	}
	if target.Info.Provider != domain.ProviderRust {
		t.Errorf("Info.Provider = %q, want %q", target.Info.Provider, domain.ProviderRust)
	}
	if target.Info.Name != name {
		t.Errorf("Info.Name = %q, want %q", target.Info.Name, name)
	}
	wantPath := filepath.Join(cargoHome, "config.toml")
	if target.Info.Path != wantPath {
		t.Errorf("Info.Path = %q, want %q", target.Info.Path, wantPath)
	}
	if len(target.Info.Fields) == 0 {
		t.Errorf("target %s has no fields", id)
	}
	if len(target.Info.Presets) == 0 {
		t.Errorf("target %s has no presets", id)
	}
	if strings.TrimSpace(target.Info.Description) == "" {
		t.Errorf("target %s has empty description", id)
	}
	if target.Read == nil || target.PlanWrite == nil || target.Test == nil {
		t.Errorf("target %s missing callbacks", id)
	}
}

func assertRustupTarget(t *testing.T, target *config.Target, id, name, rustupHome string) {
	t.Helper()
	if target == nil {
		t.Fatalf("target %s is nil", id)
	}
	if target.Info.ID != id {
		t.Errorf("Info.ID = %q, want %q", target.Info.ID, id)
	}
	if target.Info.Provider != domain.ProviderRust {
		t.Errorf("Info.Provider = %q, want %q", target.Info.Provider, domain.ProviderRust)
	}
	if target.Info.Name != name {
		t.Errorf("Info.Name = %q, want %q", target.Info.Name, name)
	}
	wantPath := filepath.Join(rustupHome, "settings.toml")
	if target.Info.Path != wantPath {
		t.Errorf("Info.Path = %q, want %q", target.Info.Path, wantPath)
	}
	if len(target.Info.Fields) == 0 || len(target.Info.Presets) == 0 {
		t.Errorf("target %s missing fields/presets", id)
	}
	if target.Read == nil || target.PlanWrite == nil || target.Test == nil {
		t.Errorf("target %s missing callbacks", id)
	}
}

func assertTargetIDs(t *testing.T, targets []*config.Target, want ...string) {
	t.Helper()
	if len(targets) != len(want) {
		got := make([]string, len(targets))
		for i, target := range targets {
			got[i] = target.Info.ID
		}
		t.Fatalf("targets = %v, want %v", got, want)
	}
	for i, id := range want {
		if targets[i].Info.ID != id {
			t.Errorf("targets[%d].ID = %q, want %q", i, targets[i].Info.ID, id)
		}
	}
}

func TestConfigTargetsDefaultOnly(t *testing.T) {
	env := newTestRuntime(t, "linux", "amd64")
	rt := env.rt
	targets, err := (&provider{}).ConfigTargets(testContext(t), rt)
	if err != nil {
		t.Fatalf("ConfigTargets error: %v", err)
	}
	assertTargetIDs(t, targets, config.TargetRustupUser, config.TargetCargoUser)
	assertRustupTarget(t, targets[0], config.TargetRustupUser, "Rustup 配置（默认）", systemRustupHome(rt))
	assertCargoTarget(t, targets[1], config.TargetCargoUser, "Cargo 配置（默认）", systemCargoHome(rt))
	state, err := targets[1].State(testContext(t))
	if err != nil {
		t.Fatalf("target State error: %v", err)
	}
	if state.Exists {
		t.Errorf("target State Exists = true for missing config.toml")
	}
	if state.Values["registry"] != "" {
		t.Errorf("target State registry = %q", state.Values["registry"])
	}
}

func TestConfigTargetsManagedCargoExists(t *testing.T) {
	env := newTestRuntime(t, "linux", "amd64")
	rt := env.rt
	managedCargo := managedCargoHome(rt)
	if err := os.MkdirAll(managedCargo, 0o755); err != nil {
		t.Fatal(err)
	}
	targets, err := (&provider{}).ConfigTargets(testContext(t), rt)
	if err != nil {
		t.Fatalf("ConfigTargets error: %v", err)
	}
	assertTargetIDs(t, targets, config.TargetRustupUser, config.TargetCargoUser, config.TargetRustupManaged, config.TargetCargoManaged)
	assertRustupTarget(t, targets[0], config.TargetRustupUser, "Rustup 配置（默认）", systemRustupHome(rt))
	assertCargoTarget(t, targets[1], config.TargetCargoUser, "Cargo 配置（默认）", systemCargoHome(rt))
	assertRustupTarget(t, targets[2], config.TargetRustupManaged, "Rustup 配置（Lambda 托管）", managedRustupHome(rt))
	assertCargoTarget(t, targets[3], config.TargetCargoManaged, "Cargo 配置（Lambda 托管）", managedCargo)
}

func TestConfigTargetsManagedToolchainsWithoutCargoHome(t *testing.T) {
	env := newTestRuntime(t, "linux", "amd64")
	rt := env.rt
	triple := "x86_64-unknown-linux-gnu"
	createToolchain(t, managedRustupHome(rt), "stable-"+triple, "linux")
	if _, err := os.Stat(managedCargoHome(rt)); !os.IsNotExist(err) {
		t.Fatalf("managed cargo home should not exist yet, stat err = %v", err)
	}
	targets, err := (&provider{}).ConfigTargets(testContext(t), rt)
	if err != nil {
		t.Fatalf("ConfigTargets error: %v", err)
	}
	assertTargetIDs(t, targets, config.TargetRustupUser, config.TargetCargoUser, config.TargetRustupManaged, config.TargetCargoManaged)
}

func TestConfigTargetsSelectedManagedFirst(t *testing.T) {
	env := newTestRuntime(t, "linux", "amd64")
	rt := env.rt
	managedCargo := managedCargoHome(rt)
	rt.SetSelected(providerID, domain.Installation{
		ID:       "managed-install",
		Provider: providerID,
		Name:     "stable-x86_64-unknown-linux-gnu",
		Source:   sourceManaged,
		Managed:  true,
		Details: map[string]string{
			"cargoHome":  managedCargo,
			"rustupHome": managedRustupHome(rt),
		},
	})
	// Managed cargo dir intentionally does not exist: selected managed alone includes it.
	targets, err := (&provider{}).ConfigTargets(testContext(t), rt)
	if err != nil {
		t.Fatalf("ConfigTargets error: %v", err)
	}
	assertTargetIDs(t, targets, config.TargetRustupManaged, config.TargetCargoManaged, config.TargetRustupUser, config.TargetCargoUser)
	assertRustupTarget(t, targets[0], config.TargetRustupManaged, "Rustup 配置（Lambda 托管）", managedRustupHome(rt))
	assertCargoTarget(t, targets[1], config.TargetCargoManaged, "Cargo 配置（Lambda 托管）", managedCargo)
	assertRustupTarget(t, targets[2], config.TargetRustupUser, "Rustup 配置（默认）", systemRustupHome(rt))
	assertCargoTarget(t, targets[3], config.TargetCargoUser, "Cargo 配置（默认）", systemCargoHome(rt))
}

func TestConfigTargetsSelectedManagedWithActivationOverlay(t *testing.T) {
	env := newTestRuntime(t, "linux", "amd64")
	rt := env.rt
	managedCargo := managedCargoHome(rt)
	managedRustup := managedRustupHome(rt)
	// Realistic activated installation: Activation.Env exports CARGO_HOME managed.
	rt.SetSelected(providerID, domain.Installation{
		ID:       "managed-activated",
		Provider: providerID,
		Name:     "stable-x86_64-unknown-linux-gnu",
		Source:   sourceManaged,
		Managed:  true,
		Details:  map[string]string{"cargoHome": managedCargo, "rustupHome": managedRustup},
		Activation: &domain.Activation{
			PathDirs: []string{filepath.Join(managedCargo, "bin")},
			Env: map[string]string{
				"RUSTUP_HOME":      managedRustup,
				"CARGO_HOME":       managedCargo,
				"RUSTUP_TOOLCHAIN": "stable-x86_64-unknown-linux-gnu",
			},
		},
	})
	targets, err := (&provider{}).ConfigTargets(testContext(t), rt)
	if err != nil {
		t.Fatalf("ConfigTargets error: %v", err)
	}
	assertTargetIDs(t, targets, config.TargetRustupManaged, config.TargetCargoManaged, config.TargetRustupUser, config.TargetCargoUser)
	assertRustupTarget(t, targets[0], config.TargetRustupManaged, "Rustup 配置（Lambda 托管）", managedRustup)
	assertCargoTarget(t, targets[1], config.TargetCargoManaged, "Cargo 配置（Lambda 托管）", managedCargo)
	assertRustupTarget(t, targets[2], config.TargetRustupUser, "Rustup 配置（默认）", filepath.Join(rt.Paths.Home, ".rustup"))
	assertCargoTarget(t, targets[3], config.TargetCargoUser, "Cargo 配置（默认）", filepath.Join(rt.Paths.Home, ".cargo"))
}

func TestConfigTargetsSelectedManagedWithExplicitEnvHome(t *testing.T) {
	env := newTestRuntime(t, "linux", "amd64")
	rt := env.rt
	managedCargo := managedCargoHome(rt)
	managedRustup := managedRustupHome(rt)
	env.setEnv(map[string]string{"CARGO_HOME": managedCargo})
	if err := os.MkdirAll(managedCargo, 0o755); err != nil {
		t.Fatal(err)
	}
	rt.SetSelected(providerID, domain.Installation{
		ID:       "managed-activated",
		Provider: providerID,
		Name:     "stable-x86_64-unknown-linux-gnu",
		Source:   sourceManaged,
		Managed:  true,
		Details:  map[string]string{"cargoHome": managedCargo, "rustupHome": managedRustup},
		Activation: &domain.Activation{
			PathDirs: []string{filepath.Join(managedCargo, "bin")},
			Env: map[string]string{
				"RUSTUP_HOME":      managedRustup,
				"CARGO_HOME":       managedCargo,
				"RUSTUP_TOOLCHAIN": "stable-x86_64-unknown-linux-gnu",
			},
		},
	})
	targets, err := (&provider{}).ConfigTargets(testContext(t), rt)
	if err != nil {
		t.Fatalf("ConfigTargets error: %v", err)
	}
	assertTargetIDs(t, targets, config.TargetRustupManaged, config.TargetCargoManaged, config.TargetRustupUser)
	assertRustupTarget(t, targets[0], config.TargetRustupManaged, "Rustup 配置（Lambda 托管）", managedRustup)
	assertCargoTarget(t, targets[1], config.TargetCargoManaged, "Cargo 配置（Lambda 托管）", managedCargo)
	assertRustupTarget(t, targets[2], config.TargetRustupUser, "Rustup 配置（默认）", systemRustupHome(rt))
}

func TestConfigTargetsSelectedManagedViaActivationEnv(t *testing.T) {
	env := newTestRuntime(t, "linux", "amd64")
	rt := env.rt
	managedCargo := managedCargoHome(rt)
	rt.SetSelected(providerID, domain.Installation{
		ID:       "managed-install",
		Provider: providerID,
		Name:     "stable-x86_64-unknown-linux-gnu",
		Source:   sourceManaged,
		Managed:  true,
		Activation: &domain.Activation{
			Env: map[string]string{"CARGO_HOME": managedCargo},
		},
	})
	targets, err := (&provider{}).ConfigTargets(testContext(t), rt)
	if err != nil {
		t.Fatalf("ConfigTargets error: %v", err)
	}
	assertTargetIDs(t, targets, config.TargetRustupManaged, config.TargetCargoManaged, config.TargetRustupUser, config.TargetCargoUser)
}

func TestConfigTargetsSelectedSystemKeepsUserFirst(t *testing.T) {
	env := newTestRuntime(t, "linux", "amd64")
	rt := env.rt
	if err := os.MkdirAll(managedCargoHome(rt), 0o755); err != nil {
		t.Fatal(err)
	}
	systemCargo := systemCargoHome(rt)
	rt.SetSelected(providerID, domain.Installation{
		ID:       "system-install",
		Provider: providerID,
		Name:     "stable-x86_64-unknown-linux-gnu",
		Source:   sourceRustup,
		Details:  map[string]string{"cargoHome": systemCargo, "rustupHome": systemRustupHome(rt)},
	})
	targets, err := (&provider{}).ConfigTargets(testContext(t), rt)
	if err != nil {
		t.Fatalf("ConfigTargets error: %v", err)
	}
	assertTargetIDs(t, targets, config.TargetRustupUser, config.TargetCargoUser, config.TargetRustupManaged, config.TargetCargoManaged)
}

func TestConfigTargetsSystemCargoEqualsManaged(t *testing.T) {
	env := newTestRuntime(t, "linux", "amd64")
	rt := env.rt
	managedCargo := managedCargoHome(rt)
	env.setEnv(map[string]string{"CARGO_HOME": managedCargo})
	if err := os.MkdirAll(managedCargo, 0o755); err != nil {
		t.Fatal(err)
	}
	targets, err := (&provider{}).ConfigTargets(testContext(t), rt)
	if err != nil {
		t.Fatalf("ConfigTargets error: %v", err)
	}
	assertTargetIDs(t, targets, config.TargetRustupUser, config.TargetRustupManaged, config.TargetCargoManaged)
	assertRustupTarget(t, targets[0], config.TargetRustupUser, "Rustup 配置（默认）", systemRustupHome(rt))
	assertRustupTarget(t, targets[1], config.TargetRustupManaged, "Rustup 配置（Lambda 托管）", managedRustupHome(rt))
	assertCargoTarget(t, targets[2], config.TargetCargoManaged, "Cargo 配置（Lambda 托管）", managedCargo)
}

func TestConfigTargetsContextCanceled(t *testing.T) {
	env := newTestRuntime(t, "linux", "amd64")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := (&provider{}).ConfigTargets(ctx, env.rt); err == nil {
		t.Fatal("ConfigTargets error = nil for canceled context")
	}
}

func TestStorageLocationsBothHomes(t *testing.T) {
	env := newTestRuntime(t, "linux", "amd64")
	rt := env.rt
	defaultCargo := systemCargoHome(rt)
	managedCargo := managedCargoHome(rt)
	for _, dir := range []string{
		filepath.Join(defaultCargo, "registry"),
		filepath.Join(defaultCargo, "bin"),
		filepath.Join(managedCargo, "git"),
	} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	locations, err := (&provider{}).StorageLocations(testContext(t), rt)
	if err != nil {
		t.Fatalf("StorageLocations error: %v", err)
	}
	if len(locations) != 6 {
		t.Fatalf("locations = %d, want 6: %+v", len(locations), locations)
	}
	type wantSpec struct {
		path      string
		kind      string
		cleanable bool
		risk      string
		exists    bool
		managed   bool
	}
	wants := []wantSpec{
		{filepath.Join(defaultCargo, "registry"), "cache", true, "medium", true, false},
		{filepath.Join(defaultCargo, "git"), "cache", true, "low", false, false},
		{filepath.Join(defaultCargo, "bin"), "tools", false, "low", true, false},
		{filepath.Join(managedCargo, "registry"), "cache", true, "medium", false, true},
		{filepath.Join(managedCargo, "git"), "cache", true, "low", true, true},
		{filepath.Join(managedCargo, "bin"), "tools", false, "low", false, true},
	}
	seenIDs := map[string]bool{}
	for i, want := range wants {
		loc := locations[i]
		if loc.Provider != providerID {
			t.Errorf("locations[%d].Provider = %q", i, loc.Provider)
		}
		if loc.Path != want.path {
			t.Errorf("locations[%d].Path = %q, want %q", i, loc.Path, want.path)
		}
		if loc.Kind != want.kind || loc.Cleanable != want.cleanable || loc.Risk != want.risk {
			t.Errorf("locations[%d] kind=%q cleanable=%v risk=%q, want %+v", i, loc.Kind, loc.Cleanable, loc.Risk, want)
		}
		if loc.Exists != want.exists {
			t.Errorf("locations[%d] Exists = %v, want %v", i, loc.Exists, want.exists)
		}
		wantID := core.LocationID(providerID, want.kind, core.CanonicalPath(want.path))
		if loc.ID != wantID {
			t.Errorf("locations[%d].ID = %q, want %q", i, loc.ID, wantID)
		}
		if seenIDs[loc.ID] {
			t.Errorf("duplicate location ID %q", loc.ID)
		}
		seenIDs[loc.ID] = true
		if !strings.Contains(loc.Name, "Cargo") || strings.TrimSpace(loc.Description) == "" {
			t.Errorf("locations[%d] name=%q description=%q", i, loc.Name, loc.Description)
		}
		hasManagedLabel := strings.Contains(loc.Name, "Lambda 托管") || strings.Contains(loc.Description, "Lambda 托管")
		if hasManagedLabel != want.managed {
			t.Errorf("locations[%d] managed label mismatch: name=%q desc=%q", i, loc.Name, loc.Description)
		}
		if !strings.Contains(loc.Description, "位于") {
			t.Errorf("locations[%d] description should be Chinese: %q", i, loc.Description)
		}
	}
}

func TestStorageLocationsAbsentDirectories(t *testing.T) {
	env := newTestRuntime(t, "linux", "amd64")
	rt := env.rt
	locations, err := (&provider{}).StorageLocations(testContext(t), rt)
	if err != nil {
		t.Fatalf("StorageLocations error: %v", err)
	}
	if len(locations) != 6 {
		t.Fatalf("locations = %d, want 6", len(locations))
	}
	for i, loc := range locations {
		if loc.Exists {
			t.Errorf("locations[%d] (%s) Exists = true for absent dir", i, loc.Path)
		}
		if loc.SizeBytes != 0 || loc.FileCount != 0 {
			t.Errorf("locations[%d] unexpected size/count: %d/%d", i, loc.SizeBytes, loc.FileCount)
		}
	}
}

func TestStorageLocationsSameCargoHome(t *testing.T) {
	env := newTestRuntime(t, "linux", "amd64")
	rt := env.rt
	managedCargo := managedCargoHome(rt)
	env.setEnv(map[string]string{"CARGO_HOME": managedCargo})
	if err := os.MkdirAll(filepath.Join(managedCargo, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	locations, err := (&provider{}).StorageLocations(testContext(t), rt)
	if err != nil {
		t.Fatalf("StorageLocations error: %v", err)
	}
	if len(locations) != 3 {
		t.Fatalf("locations = %d, want 3 when cargo homes are identical", len(locations))
	}
	for i, loc := range locations {
		if !strings.HasPrefix(loc.Path, managedCargo) {
			t.Errorf("locations[%d].Path = %q, want under %q", i, loc.Path, managedCargo)
		}
		if strings.Contains(loc.Name, "Lambda 托管") {
			t.Errorf("locations[%d].Name = %q should not have managed label when homes are same", i, loc.Name)
		}
	}
	if !locations[2].Exists || locations[0].Exists || locations[1].Exists {
		t.Errorf("Exists flags = %v/%v/%v, want false/false/true", locations[0].Exists, locations[1].Exists, locations[2].Exists)
	}
}

func TestStorageLocationsSelectedManagedActivationOverlay(t *testing.T) {
	env := newTestRuntime(t, "linux", "amd64")
	rt := env.rt
	managedCargo := managedCargoHome(rt)
	managedRustup := managedRustupHome(rt)
	rt.SetSelected(providerID, domain.Installation{
		ID:       "managed-activated",
		Provider: providerID,
		Name:     "stable-x86_64-unknown-linux-gnu",
		Source:   sourceManaged,
		Managed:  true,
		Details:  map[string]string{"cargoHome": managedCargo, "rustupHome": managedRustup},
		Activation: &domain.Activation{
			Env: map[string]string{
				"RUSTUP_HOME":      managedRustup,
				"CARGO_HOME":       managedCargo,
				"RUSTUP_TOOLCHAIN": "stable-x86_64-unknown-linux-gnu",
			},
		},
	})
	locations, err := (&provider{}).StorageLocations(testContext(t), rt)
	if err != nil {
		t.Fatalf("StorageLocations error: %v", err)
	}
	if len(locations) != 6 {
		t.Fatalf("locations = %d, want 6 (default user home + managed home)", len(locations))
	}
	defaultCargo := filepath.Join(rt.Paths.Home, ".cargo")
	for i := 0; i < 3; i++ {
		if !strings.HasPrefix(locations[i].Path, defaultCargo) {
			t.Errorf("locations[%d].Path = %q, want under %q", i, locations[i].Path, defaultCargo)
		}
	}
	for i := 3; i < 6; i++ {
		if !strings.HasPrefix(locations[i].Path, managedCargo) {
			t.Errorf("locations[%d].Path = %q, want under %q", i, locations[i].Path, managedCargo)
		}
	}
}

func TestStorageLocationsContextCanceled(t *testing.T) {
	env := newTestRuntime(t, "linux", "amd64")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := (&provider{}).StorageLocations(ctx, env.rt); err == nil {
		t.Fatal("StorageLocations error = nil for canceled context")
	}
}
