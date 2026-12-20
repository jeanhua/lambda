package rust

import (
	"strings"
	"testing"

	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
)

func TestProviderInfo(t *testing.T) {
	p := New()
	if p == nil {
		t.Fatal("New() returned nil")
	}
	if providerID != "rust" || providerName != "Rust" {
		t.Errorf("constants providerID=%q providerName=%q", providerID, providerName)
	}
	info := p.Info()
	if info.ID != "rust" {
		t.Errorf("ID = %q, want rust", info.ID)
	}
	if info.Name != "Rust" {
		t.Errorf("Name = %q, want Rust", info.Name)
	}
	if strings.TrimSpace(info.Description) == "" {
		t.Errorf("Description is empty")
	}
	if info.Homepage == "" {
		t.Errorf("Homepage is empty")
	}
	wantCaps := []string{
		domain.CapDetect,
		domain.CapVersions,
		domain.CapInstall,
		domain.CapUpgrade,
		domain.CapUninstall,
		domain.CapActivate,
		domain.CapAdopt,
		domain.CapConfig,
		domain.CapStorage,
		domain.CapGlobalPackages,
		domain.CapDoctor,
	}
	caps := make(map[string]bool, len(info.Capabilities))
	for _, cap := range info.Capabilities {
		caps[cap] = true
	}
	for _, want := range wantCaps {
		if !caps[want] {
			t.Errorf("Info.Capabilities missing %q: %v", want, info.Capabilities)
		}
	}
	if len(info.Capabilities) != len(wantCaps) {
		t.Errorf("Info.Capabilities = %v, want %d entries", info.Capabilities, len(wantCaps))
	}
}

func TestProviderImplementsOptionalInterfaces(t *testing.T) {
	p := New()
	if _, ok := p.(core.VersionLister); !ok {
		t.Error("provider does not implement VersionLister")
	}
	if _, ok := p.(core.Installer); !ok {
		t.Error("provider does not implement Installer")
	}
	if _, ok := p.(core.Adopter); !ok {
		t.Error("provider does not implement Adopter")
	}
	if _, ok := p.(core.ConfigSource); !ok {
		t.Error("provider does not implement ConfigSource")
	}
	if _, ok := p.(core.StorageSource); !ok {
		t.Error("provider does not implement StorageSource")
	}
	if _, ok := p.(core.PackageManager); !ok {
		t.Error("provider does not implement PackageManager")
	}
	if _, ok := p.(core.Diagnoser); !ok {
		t.Error("provider does not implement Diagnoser")
	}
}
