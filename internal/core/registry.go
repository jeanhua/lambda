package core

import (
	"fmt"
	"sync"

	"github.com/jeanhua/lambda/internal/domain"
)

// Registry holds the registered providers in deterministic order.
type Registry struct {
	mu        sync.RWMutex
	providers []Provider
	byID      map[string]Provider
}

// NewRegistry creates an empty registry.
func NewRegistry() *Registry {
	return &Registry{byID: map[string]Provider{}}
}

// Register adds a provider. Duplicate IDs are rejected.
func (r *Registry) Register(p Provider) error {
	if p == nil {
		return fmt.Errorf("provider is nil")
	}
	info := p.Info()
	if info.ID == "" {
		return fmt.Errorf("provider ID must not be empty")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.byID[info.ID]; exists {
		return fmt.Errorf("provider %q already registered", info.ID)
	}
	r.byID[info.ID] = p
	r.providers = append(r.providers, p)
	return nil
}

// MustRegister registers a provider and panics on error.
func (r *Registry) MustRegister(p Provider) {
	if err := r.Register(p); err != nil {
		panic(err)
	}
}

// Get returns a provider by ID.
func (r *Registry) Get(id string) (Provider, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	p, ok := r.byID[id]
	return p, ok
}

// Providers returns registered providers in registration order.
func (r *Registry) Providers() []Provider {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return append([]Provider(nil), r.providers...)
}

// Infos returns provider metadata with computed capability lists.
func (r *Registry) Infos() []domain.ProviderInfo {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]domain.ProviderInfo, 0, len(r.providers))
	for _, p := range r.providers {
		info := p.Info()
		info.Capabilities = capabilitiesFor(p)
		out = append(out, info)
	}
	return out
}

func capabilitiesFor(p Provider) []string {
	caps := []string{domain.CapDetect, domain.CapActivate}
	if _, ok := p.(VersionLister); ok {
		caps = append(caps, domain.CapVersions)
	}
	if _, ok := p.(Installer); ok {
		caps = append(caps, domain.CapInstall, domain.CapUpgrade, domain.CapUninstall)
	}
	if _, ok := p.(Adopter); ok {
		caps = append(caps, domain.CapAdopt)
	}
	if _, ok := p.(ConfigSource); ok {
		caps = append(caps, domain.CapConfig)
	}
	if _, ok := p.(StorageSource); ok {
		caps = append(caps, domain.CapStorage)
	}
	if _, ok := p.(PackageManager); ok {
		caps = append(caps, domain.CapGlobalPackages)
	}
	if _, ok := p.(Diagnoser); ok {
		caps = append(caps, domain.CapDoctor)
	}
	return caps
}
