package java

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jeanhua/lambda/internal/core"
)

func TestResolveRelocationMavenRepository(t *testing.T) {
	ctx := context.Background()
	rt, paths, _ := newTestRuntime(t, newFakeExecutor())
	p := &Provider{}

	defaultRepo := filepath.Join(paths.Home, ".m2", "repository")
	if err := os.MkdirAll(defaultRepo, 0o755); err != nil {
		t.Fatal(err)
	}
	if got := mavenRepositoryDir(rt); !core.SamePath(got, defaultRepo) {
		t.Errorf("default mavenRepositoryDir = %q, want %q", got, defaultRepo)
	}
	for _, key := range []string{"mavenRepository", "maven.repository", "MAVEN_REPOSITORY", "M2_REPOSITORY"} {
		loc, ok, err := p.ResolveRelocation(ctx, rt, key)
		if err != nil || !ok {
			t.Fatalf("ResolveRelocation(%s) = (%+v, %v, %v)", key, loc, ok, err)
		}
		if !core.SamePath(loc.Path, defaultRepo) || loc.Kind != "cache" || !loc.Relocatable || loc.RelocateKind != "maven.repository" || !loc.Cleanable || !loc.Exists {
			t.Errorf("ResolveRelocation(%s) = %+v", key, loc)
		}
		if loc.Provider != providerID || loc.Name == "" || loc.Description == "" {
			t.Errorf("ResolveRelocation(%s) metadata = %+v", key, loc)
		}
	}
	loc, ok, err := p.ResolveRelocation(ctx, rt, "mavenRepository")
	if err != nil || !ok {
		t.Fatalf("ResolveRelocation = (%+v, %v, %v)", loc, ok, err)
	}
	locs, err := p.StorageLocations(ctx, rt)
	if err != nil || len(locs) != 2 || !core.SamePath(locs[0].Path, defaultRepo) || !locs[0].Relocatable || locs[0].RelocateKind != "maven.repository" {
		t.Fatalf("StorageLocations = %+v err=%v", locs, err)
	}
	if locs[1].Relocatable || locs[1].RelocateKind != "" {
		t.Errorf("Gradle cache should not be relocatable: %+v", locs[1])
	}

	custom := filepath.Join(paths.Home, "custom-m2-repo")
	if err := os.MkdirAll(custom, 0o755); err != nil {
		t.Fatal(err)
	}
	settingsPath := filepath.Join(paths.Home, ".m2", "settings.xml")
	if err := os.WriteFile(settingsPath, []byte(`<settings><localRepository>`+custom+`</localRepository></settings>`), 0o644); err != nil {
		t.Fatal(err)
	}
	loc, ok, err = p.ResolveRelocation(ctx, rt, "maven.repository")
	if err != nil || !ok || !core.SamePath(loc.Path, custom) || !loc.Exists {
		t.Errorf("ResolveRelocation custom = (%+v, %v, %v)", loc, ok, err)
	}
	locs, _ = p.StorageLocations(ctx, rt)
	if !core.SamePath(locs[0].Path, custom) {
		t.Errorf("StorageLocations Maven path = %q, want %q", locs[0].Path, custom)
	}

	if err := os.WriteFile(settingsPath, []byte(`<settings><localRepository>relative</localRepository></settings>`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := p.ResolveRelocation(ctx, rt, "mavenRepository"); err == nil || !strings.Contains(err.Error(), "解析 Maven 本地仓库配置失败") {
		t.Errorf("expected invalid settings error, got %v", err)
	}
	if err := os.WriteFile(settingsPath, []byte(`<settings><localRepository>`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := p.ResolveRelocation(ctx, rt, "mavenRepository"); err == nil || !strings.Contains(err.Error(), "解析 Maven 本地仓库配置失败") {
		t.Errorf("expected malformed XML error, got %v", err)
	}
	if got := mavenRepositoryDir(rt); !core.SamePath(got, defaultRepo) {
		t.Errorf("fallback mavenRepositoryDir = %q, want default %q", got, defaultRepo)
	}

	if _, ok, err := p.ResolveRelocation(ctx, rt, "unknown"); err != nil || ok {
		t.Errorf("ResolveRelocation(unknown) = (%v, %v)", ok, err)
	}
	if _, _, err := p.ResolveRelocation(ctx, nil, "mavenRepository"); err == nil {
		t.Error("ResolveRelocation(nil runtime) should fail")
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, _, err := p.ResolveRelocation(canceled, rt, "mavenRepository"); err == nil {
		t.Error("ResolveRelocation(canceled) should fail")
	}
}
