package core

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/jeanhua/lambda/internal/domain"
	"github.com/jeanhua/lambda/internal/planner"
)

type adopterProvider struct{ plainProvider }

func (adopterProvider) PlanAdopt(context.Context, *Runtime, domain.Installation, domain.AdoptRequest) (*planner.Plan, error) {
	return nil, nil
}

func TestRegistryAdoptCapability(t *testing.T) {
	reg := NewRegistry()
	reg.MustRegister(adopterProvider{plainProvider{id: "adoptable"}})
	infos := reg.Infos()
	if len(infos) != 1 || !slices.Contains(infos[0].Capabilities, domain.CapAdopt) {
		t.Fatalf("capabilities = %v, want %s", infos[0].Capabilities, domain.CapAdopt)
	}
}

func TestValidateAdoptSourcePath(t *testing.T) {
	root := t.TempDir()
	paths := Paths{
		Home:       filepath.Join(root, "home"),
		ConfigDir:  filepath.Join(root, "config"),
		DataDir:    filepath.Join(root, "data"),
		CacheDir:   filepath.Join(root, "cache"),
		ManagedDir: filepath.Join(root, "data", "toolchains"),
	}
	rt := NewRuntime(paths, nil, nil, "test")
	rt.GOOS = runtime.GOOS
	for _, dir := range []string{paths.Home, paths.ConfigDir, paths.DataDir, paths.CacheDir, paths.ManagedDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	external := filepath.Join(root, "external-go")
	if err := os.MkdirAll(external, 0o755); err != nil {
		t.Fatal(err)
	}
	if got, err := ValidateAdoptSourcePath(rt, external); err != nil || got != external {
		t.Fatalf("valid path = (%q, %v)", got, err)
	}
	filePath := filepath.Join(root, "file.txt")
	if err := os.WriteFile(filePath, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	windowsApps := filepath.Join(root, "Microsoft", "WindowsApps", "Python")
	if err := os.MkdirAll(windowsApps, 0o755); err != nil {
		t.Fatal(err)
	}
	rootPath := filepath.VolumeName(root) + string(filepath.Separator)
	cases := []struct {
		name string
		raw  string
	}{
		{"empty", "  "},
		{"relative", filepath.Join("relative", "go")},
		{"volume root", rootPath},
		{"protected home", paths.Home},
		{"protected data", paths.DataDir},
		{"protected config", paths.ConfigDir},
		{"protected managed", paths.ManagedDir},
		{"inside managed", filepath.Join(paths.ManagedDir, "go", "1.24.0")},
		{"missing", filepath.Join(root, "does-not-exist")},
		{"file", filePath},
		{"windows apps", windowsApps},
	}
	for _, tc := range cases {
		if _, err := ValidateAdoptSourcePath(rt, tc.raw); err == nil {
			t.Errorf("%s: expected error for %q", tc.name, tc.raw)
		}
	}
	var broadPath string
	if runtime.GOOS == "windows" {
		broadPath = filepath.Join(filepath.VolumeName(root)+string(filepath.Separator), "Windows")
	} else {
		broadPath = "/usr"
	}
	if _, err := ValidateAdoptSourcePath(rt, broadPath); err == nil || !strings.Contains(err.Error(), "系统目录") {
		t.Errorf("broad system path %q error = %v, want system directory rejection", broadPath, err)
	}

	// The source root itself must not be a symlink.
	linkPath := filepath.Join(root, "external-link")
	if err := os.Symlink(external, linkPath); err == nil {
		if _, err := ValidateAdoptSourcePath(rt, linkPath); err == nil || !strings.Contains(err.Error(), "符号链接") {
			t.Errorf("symlink source error = %v, want symlink rejection", err)
		}
	} else {
		t.Logf("symlink not available: %v", err)
	}

	// A non-symlink directory reached through a symlinked parent must be
	// rejected when its resolved location falls inside a protected tree.
	managedChild := filepath.Join(paths.ManagedDir, "smuggled")
	if err := os.MkdirAll(managedChild, 0o755); err != nil {
		t.Fatal(err)
	}
	parentLink := filepath.Join(root, "parent-link")
	if err := os.Symlink(paths.ManagedDir, parentLink); err == nil {
		viaLink := filepath.Join(parentLink, "smuggled")
		if _, err := ValidateAdoptSourcePath(rt, viaLink); err == nil {
			t.Errorf("symlinked parent path %q should be rejected", viaLink)
		}
	}

	// The same must hold when configured paths themselves contain symlinked
	// ancestors (e.g. /var on macOS or 8.3 short paths on Windows runners):
	// literal prefix matching against the configured managed dir is not enough.
	aliasRoot := filepath.Join(root, "alias-root")
	if err := os.Symlink(root, aliasRoot); err == nil {
		aliasPaths := Paths{
			Home:       filepath.Join(aliasRoot, "home"),
			ConfigDir:  filepath.Join(aliasRoot, "config"),
			DataDir:    filepath.Join(aliasRoot, "data"),
			CacheDir:   filepath.Join(aliasRoot, "cache"),
			ManagedDir: filepath.Join(aliasRoot, "data", "toolchains"),
		}
		aliasRT := NewRuntime(aliasPaths, nil, nil, "test")
		aliasRT.GOOS = runtime.GOOS
		if _, err := ValidateAdoptSourcePath(aliasRT, filepath.Join(aliasRoot, "parent-link", "smuggled")); err == nil {
			t.Errorf("symlinked parent path via aliased root %q should be rejected", aliasRoot)
		}
	}
}
