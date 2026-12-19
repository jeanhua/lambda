package app

import (
	"net/http"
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
	if got := len(a.Engine.Providers()); got != 12 {
		t.Fatalf("expected 12 providers registered, got %d", got)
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

func TestDefaultHTTPClientUsesProxyResolver(t *testing.T) {
	for _, key := range []string{
		"HTTP_PROXY", "http_proxy", "HTTPS_PROXY", "https_proxy",
		"ALL_PROXY", "all_proxy", "NO_PROXY", "no_proxy", "REQUEST_METHOD",
	} {
		t.Setenv(key, "")
	}
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:7897")

	client := DefaultHTTPClient()
	transport, ok := client.Transport.(*http.Transport)
	if !ok || transport.Proxy == nil {
		t.Fatalf("DefaultHTTPClient transport missing proxy resolver")
	}
	req, err := http.NewRequest(http.MethodGet, "https://go.dev/dl/?mode=json&include=all", nil)
	if err != nil {
		t.Fatal(err)
	}
	proxy, err := transport.Proxy(req)
	if err != nil || proxy == nil || proxy.String() != "http://127.0.0.1:7897" {
		t.Fatalf("transport.Proxy = %v, %v", proxy, err)
	}
}
