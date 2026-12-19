package python

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/jeanhua/lambda/internal/core"
)

func TestResolveRelocationPipCache(t *testing.T) {
	ctx := context.Background()
	rt, paths := newTestRuntime(t, &fakeExecutor{}, nil)
	p := &Provider{ReleasesURL: ReleaseURL}
	defaultDir := pipCacheDir(rt)
	if err := os.MkdirAll(defaultDir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"pipCache", "pip.cache", "PIP_CACHE_DIR", "pipcachedir"} {
		loc, ok, err := p.ResolveRelocation(ctx, rt, key)
		if err != nil || !ok {
			t.Fatalf("ResolveRelocation(%s) = (%+v, %v, %v)", key, loc, ok, err)
		}
		if !core.SamePath(loc.Path, defaultDir) || loc.Kind != "cache" || !loc.Relocatable || loc.RelocateKind != "env:PIP_CACHE_DIR" || !loc.Cleanable || !loc.Exists {
			t.Errorf("ResolveRelocation(%s) = %+v", key, loc)
		}
		if loc.Provider != providerID || loc.Name == "" || loc.Description == "" {
			t.Errorf("ResolveRelocation(%s) metadata = %+v", key, loc)
		}
	}
	locs, err := p.StorageLocations(ctx, rt)
	if err != nil || len(locs) != 1 || !locs[0].Relocatable || locs[0].RelocateKind != "env:PIP_CACHE_DIR" {
		t.Fatalf("StorageLocations = %+v err=%v", locs, err)
	}

	custom := filepath.Join(paths.Home, "custom-pip-cache")
	if err := os.MkdirAll(custom, 0o755); err != nil {
		t.Fatal(err)
	}
	rt.SetOverrides(map[string]string{"PIP_CACHE_DIR": custom, "LOCALAPPDATA": ""})
	if got := pipCacheDir(rt); !core.SamePath(got, custom) {
		t.Errorf("pipCacheDir with PIP_CACHE_DIR = %q, want %q", got, custom)
	}
	loc, ok, err := p.ResolveRelocation(ctx, rt, "pipCache")
	if err != nil || !ok || !core.SamePath(loc.Path, custom) || !loc.Exists {
		t.Errorf("ResolveRelocation custom pipCache = (%+v, %v, %v)", loc, ok, err)
	}
	if _, ok, err := p.ResolveRelocation(ctx, rt, "unknown"); err != nil || ok {
		t.Errorf("ResolveRelocation(unknown) = (%v, %v)", ok, err)
	}
	if _, _, err := p.ResolveRelocation(ctx, nil, "pipCache"); err == nil {
		t.Error("ResolveRelocation(nil runtime) should fail")
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, _, err := p.ResolveRelocation(canceled, rt, "pipCache"); err == nil {
		t.Error("ResolveRelocation(canceled) should fail")
	}
}
