package dotnet

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/jeanhua/lambda/internal/core"
)

func TestResolveRelocationNuGetCaches(t *testing.T) {
	ctx := context.Background()
	rt, paths := newTestRuntime(t, &fakeExecutor{}, nil)
	p := &Provider{}
	pkgDir := filepath.Join(paths.Home, "nuget-packages")
	httpDir := filepath.Join(paths.Home, "nuget-http-cache")
	for _, dir := range []string{pkgDir, httpDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	rt.SetOverrides(map[string]string{
		"NUGET_PACKAGES":        pkgDir,
		"NUGET_HTTP_CACHE_PATH": httpDir,
		"LOCALAPPDATA":          "",
		"LocalAppData":          "",
		"DOTNET_ROOT":           "",
		"DOTNET_ROOT_X64":       "",
		"DOTNET_ROOT_ARM64":     "",
		"DOTNET_ROOT_X86":       "",
		"DOTNET_ROOT(x86)":      "",
	})

	for _, key := range []string{"nugetPackages", "nuget.packages", "NUGET_PACKAGES"} {
		loc, ok, err := p.ResolveRelocation(ctx, rt, key)
		if err != nil || !ok {
			t.Fatalf("ResolveRelocation(%s) = (%+v, %v, %v)", key, loc, ok, err)
		}
		if !core.SamePath(loc.Path, pkgDir) || loc.Kind != "cache" || !loc.Relocatable || loc.RelocateKind != "env:NUGET_PACKAGES" || !loc.Cleanable || !loc.Exists {
			t.Errorf("ResolveRelocation(%s) = %+v", key, loc)
		}
		if loc.Provider != providerID || loc.Name == "" || loc.Description == "" {
			t.Errorf("ResolveRelocation(%s) metadata = %+v", key, loc)
		}
	}
	for _, key := range []string{"nugetHTTPCache", "nuget.cache", "NUGET_HTTP_CACHE_PATH"} {
		loc, ok, err := p.ResolveRelocation(ctx, rt, key)
		if err != nil || !ok {
			t.Fatalf("ResolveRelocation(%s) = (%+v, %v, %v)", key, loc, ok, err)
		}
		if !core.SamePath(loc.Path, httpDir) || loc.Kind != "cache" || !loc.Relocatable || loc.RelocateKind != "env:NUGET_HTTP_CACHE_PATH" || !loc.Cleanable || !loc.Exists {
			t.Errorf("ResolveRelocation(%s) = %+v", key, loc)
		}
	}
	locs, err := p.StorageLocations(ctx, rt)
	if err != nil || len(locs) != 2 {
		t.Fatalf("StorageLocations = %+v err=%v", locs, err)
	}
	if !core.SamePath(locs[0].Path, pkgDir) || !locs[0].Relocatable || locs[0].RelocateKind != "env:NUGET_PACKAGES" {
		t.Errorf("StorageLocations[0] = %+v", locs[0])
	}
	if !core.SamePath(locs[1].Path, httpDir) || !locs[1].Relocatable || locs[1].RelocateKind != "env:NUGET_HTTP_CACHE_PATH" {
		t.Errorf("StorageLocations[1] = %+v", locs[1])
	}

	// Defaults when env vars are empty.
	rt.SetOverrides(map[string]string{
		"NUGET_PACKAGES":        "",
		"NUGET_HTTP_CACHE_PATH": "",
		"LOCALAPPDATA":          "",
		"LocalAppData":          "",
	})
	defaultPkg := filepath.Join(paths.Home, ".nuget", "packages")
	defaultHTTP := filepath.Join(paths.Home, "AppData", "Local", "NuGet", "v3-cache")
	if got := nugetPackagesDir(rt); !core.SamePath(got, defaultPkg) {
		t.Errorf("default nugetPackagesDir = %q, want %q", got, defaultPkg)
	}
	if got := nugetHTTPCacheDir(rt); !core.SamePath(got, defaultHTTP) {
		t.Errorf("default nugetHTTPCacheDir = %q, want %q", got, defaultHTTP)
	}

	if _, ok, err := p.ResolveRelocation(ctx, rt, "unknown"); err != nil || ok {
		t.Errorf("ResolveRelocation(unknown) = (%v, %v)", ok, err)
	}
	if _, _, err := p.ResolveRelocation(ctx, nil, "nugetPackages"); err == nil {
		t.Error("ResolveRelocation(nil runtime) should fail")
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, _, err := p.ResolveRelocation(canceled, rt, "nugetPackages"); err == nil {
		t.Error("ResolveRelocation(canceled) should fail")
	}
}
