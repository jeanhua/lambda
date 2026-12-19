package rust

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
)

func TestResolveRelocationHomes(t *testing.T) {
	ctx := testContext(t)
	env := newTestRuntime(t, "linux", "amd64")
	rt := env.rt
	p := &provider{}

	cargoHome := filepath.Join(rt.Paths.Home, ".cargo")
	rustupHome := filepath.Join(rt.Paths.Home, ".rustup")
	if err := os.MkdirAll(cargoHome, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(rustupHome, 0o755); err != nil {
		t.Fatal(err)
	}

	for _, key := range []string{"cargoHome", "systemCargoHome", "CARGO_HOME"} {
		loc, ok, err := p.ResolveRelocation(ctx, rt, key)
		if err != nil || !ok {
			t.Fatalf("ResolveRelocation(%s) = (%+v, %v, %v)", key, loc, ok, err)
		}
		if !core.SamePath(loc.Path, cargoHome) || !loc.Relocatable || loc.RelocateKind != "env:CARGO_HOME" || !loc.Exists || loc.Cleanable {
			t.Errorf("ResolveRelocation(%s) = %+v", key, loc)
		}
		if loc.Provider != providerID || loc.Kind != "home" || loc.Name == "" || loc.Description == "" {
			t.Errorf("ResolveRelocation(%s) metadata = %+v", key, loc)
		}
	}
	for _, key := range []string{"rustupHome", "systemRustupHome", "RUSTUP_HOME"} {
		loc, ok, err := p.ResolveRelocation(ctx, rt, key)
		if err != nil || !ok {
			t.Fatalf("ResolveRelocation(%s) = (%+v, %v, %v)", key, loc, ok, err)
		}
		if !core.SamePath(loc.Path, rustupHome) || !loc.Relocatable || loc.RelocateKind != "env:RUSTUP_HOME" || !loc.Exists || loc.Cleanable {
			t.Errorf("ResolveRelocation(%s) = %+v", key, loc)
		}
	}

	// Managed home cards are rejected with an explicit error.
	for _, key := range []string{"managedCargoHome", "cargo.managed", "managedRustupHome", "rustup.managed"} {
		if _, ok, err := p.ResolveRelocation(ctx, rt, key); err == nil || ok || !strings.Contains(err.Error(), "不支持迁移") {
			t.Errorf("ResolveRelocation(%s) = (%v, %v), want managed rejection", key, ok, err)
		}
	}
	if _, ok, err := p.ResolveRelocation(ctx, rt, "unknown"); err != nil || ok {
		t.Errorf("ResolveRelocation(unknown) = (%v, %v), want not found", ok, err)
	}
	if _, _, err := p.ResolveRelocation(ctx, nil, "cargoHome"); err == nil {
		t.Errorf("ResolveRelocation(nil) should fail")
	}
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, _, err := p.ResolveRelocation(canceled, rt, "cargoHome"); err == nil {
		t.Errorf("ResolveRelocation(canceled) should fail")
	}
}

func TestResolveRelocationIgnoresManagedActivationOverlay(t *testing.T) {
	ctx := testContext(t)
	env := newTestRuntime(t, "linux", "amd64")
	rt := env.rt
	managedCargo := managedCargoHome(rt)
	managedRustup := managedRustupHome(rt)
	rt.SetSelected(providerID, domain.Installation{
		ID:       "managed-installed",
		Provider: providerID,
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
	// Even though the activation overlay points at managed homes, the resolver
	// targets the user's own default homes.
	loc, ok, err := (&provider{}).ResolveRelocation(ctx, rt, "cargoHome")
	if err != nil || !ok {
		t.Fatalf("ResolveRelocation(cargoHome) = (%+v, %v, %v)", loc, ok, err)
	}
	if !core.SamePath(loc.Path, filepath.Join(rt.Paths.Home, ".cargo")) {
		t.Errorf("cargo resolve path = %q, want user home", loc.Path)
	}
	loc, ok, err = (&provider{}).ResolveRelocation(ctx, rt, "rustupHome")
	if err != nil || !ok || !core.SamePath(loc.Path, filepath.Join(rt.Paths.Home, ".rustup")) {
		t.Errorf("rustup resolve = (%+v, %v, %v), want user .rustup", loc, ok, err)
	}
}
