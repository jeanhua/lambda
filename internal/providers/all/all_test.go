package all

import (
	"testing"

	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
)

func TestProvidersReturnsFreshInstances(t *testing.T) {
	a := Providers()
	b := Providers()
	if len(a) != 16 || len(b) != 16 {
		t.Fatalf("expected 16 built-in providers, got %d and %d", len(a), len(b))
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
	for _, id := range []string{
		domain.ProviderGo, domain.ProviderRust, domain.ProviderNode, domain.ProviderJava, domain.ProviderPython, domain.ProviderUV, domain.ProviderFlutter, domain.ProviderDotnet, domain.ProviderCPP,
		domain.ProviderMaven, domain.ProviderGradle, domain.ProviderCMake, domain.ProviderVcpkg,
		domain.ProviderGit, domain.ProviderGitHubCLI, domain.ProviderGitLFS,
	} {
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
	if len(infos) != 16 {
		t.Fatalf("expected 16 registered providers, got %d", len(infos))
	}
	capsByID := map[string]map[string]bool{}
	for _, info := range infos {
		hasDetect := false
		set := map[string]bool{}
		for _, cap := range info.Capabilities {
			set[cap] = true
			if cap == domain.CapDetect {
				hasDetect = true
			}
		}
		capsByID[info.ID] = set
		if !hasDetect {
			t.Errorf("provider %s lacks detect capability: %v", info.ID, info.Capabilities)
		}
		if _, ok := reg.Get(info.ID); !ok {
			t.Errorf("provider %s not retrievable from registry", info.ID)
		}
	}
	for _, id := range []string{domain.ProviderMaven, domain.ProviderGradle, domain.ProviderCMake, domain.ProviderVcpkg} {
		caps := capsByID[id]
		for _, want := range []string{domain.CapVersions, domain.CapInstall, domain.CapUpgrade, domain.CapUninstall, domain.CapDoctor} {
			if !caps[want] {
				t.Errorf("build tool %s lacks capability %q: %v", id, want, caps)
			}
		}
		if id == domain.ProviderGradle {
			if !caps[domain.CapConfig] {
				t.Errorf("gradle should expose config capability: %v", caps)
			}
		} else if caps[domain.CapConfig] {
			t.Errorf("build tool %s should not expose config capability: %v", id, caps)
		}
	}
	for _, id := range []string{domain.ProviderGit, domain.ProviderGitHubCLI, domain.ProviderGitLFS} {
		caps := capsByID[id]
		for _, want := range []string{domain.CapVersions, domain.CapInstall, domain.CapUpgrade, domain.CapUninstall, domain.CapDoctor} {
			if !caps[want] {
				t.Errorf("git tool %s lacks capability %q: %v", id, want, caps)
			}
		}
		if caps[domain.CapConfig] {
			t.Errorf("git tool %s should not expose config capability: %v", id, caps)
		}
	}
	for _, info := range infos {
		switch info.ID {
		case domain.ProviderGit, domain.ProviderGitHubCLI, domain.ProviderGitLFS:
			if info.Category != domain.CategoryVCS || info.Ecosystem != "git" {
				t.Errorf("git tool %s has unexpected category/ecosystem: %+v", info.ID, info)
			}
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
