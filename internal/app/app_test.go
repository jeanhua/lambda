package app

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestNewWithIsolatedHome(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, "portable")
	t.Setenv("LAMBDA_HOME", home)

	a, err := New(Options{Version: "9.9.9", Commit: "deadbeef", BuildDate: "2026-12-19T00:00:00Z"})
	if err != nil {
		t.Fatalf("app.New: %v", err)
	}
	info := a.Info()
	if info.Name != Name || info.Identifier != Identifier {
		t.Fatalf("unexpected identity: %+v", info)
	}
	if info.Version != "9.9.9" || info.Commit != "deadbeef" || info.BuildDate != "2026-12-19T00:00:00Z" {
		t.Fatalf("version metadata not propagated: %+v", info)
	}
	if !strings.HasPrefix(info.Paths.ConfigDir, home) || !strings.HasPrefix(info.Paths.DataDir, home) {
		t.Fatalf("expected paths under LAMBDA_HOME %q, got %+v", home, info.Paths)
	}
	if a.Registry == nil || a.Engine == nil || a.Runtime == nil || a.Store == nil {
		t.Fatalf("app graph incomplete: %+v", a)
	}
	if got := len(a.Engine.Providers()); got != 5 {
		t.Fatalf("expected 5 providers registered, got %d", got)
	}
}

func TestNewDefaultVersionFallback(t *testing.T) {
	t.Setenv("LAMBDA_HOME", t.TempDir())
	a, err := New(Options{})
	if err != nil {
		t.Fatalf("app.New: %v", err)
	}
	if a.Info().Version != "dev" {
		t.Fatalf("expected fallback version dev, got %q", a.Info().Version)
	}
}
