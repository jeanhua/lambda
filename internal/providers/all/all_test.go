package all

import (
	"testing"

	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
)

func TestProvidersReturnsFreshInstances(t *testing.T) {
	a := Providers()
	b := Providers()
	if len(a) != 5 || len(b) != 5 {
		t.Fatalf("expected 5 built-in providers, got %d and %d", len(a), len(b))
	}
	if a[0] == b[0] {
		t.Fatalf("Providers must return fresh provider instances")
	}
	seen := map[string]bool{}
	for _, p := range a {
		info := p.Info()
		if info.ID == "" || info.Name == "" {
			t.Fatalf("provider has empty identity: %+v", info)
		}
		if seen[info.ID] {
			t.Fatalf("duplicate provider id %q", info.ID)
		}
		seen[info.ID] = true
	}
	for _, id := range []string{domain.ProviderGo, domain.ProviderRust, domain.ProviderNode, domain.ProviderJava, domain.ProviderCPP} {
		if !seen[id] {
			t.Errorf("missing built-in provider %q", id)
		}
	}
}

func TestRegisterPopulatesRegistry(t *testing.T) {
	reg := core.NewRegistry()
	if err := Register(reg); err != nil {
		t.Fatalf("Register: %v", err)
	}
	infos := reg.Infos()
	if len(infos) != 5 {
		t.Fatalf("expected 5 registered providers, got %d", len(infos))
	}
	for _, info := range infos {
		hasDetect := false
		for _, cap := range info.Capabilities {
			if cap == domain.CapDetect {
				hasDetect = true
			}
		}
		if !hasDetect {
			t.Errorf("provider %s lacks detect capability: %v", info.ID, info.Capabilities)
		}
		if _, ok := reg.Get(info.ID); !ok {
			t.Errorf("provider %s not retrievable from registry", info.ID)
		}
	}
	// Registering the same set again must report duplicate IDs.
	if err := Register(reg); err == nil {
		t.Fatalf("expected duplicate registration error")
	}
}

func TestRegisterRejectsNilRegistry(t *testing.T) {
	if err := Register(nil); err == nil {
		t.Fatalf("expected error for nil registry")
	}
}
