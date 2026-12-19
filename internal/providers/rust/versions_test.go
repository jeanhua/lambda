package rust

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func overrideStableManifestURL(t *testing.T, url string) {
	t.Helper()
	old := rustStableManifestURL
	rustStableManifestURL = url
	t.Cleanup(func() { rustStableManifestURL = old })
}

func TestListVersionsManifestSuccess(t *testing.T) {
	env := newTestRuntime(t, "linux", "amd64")
	var requests atomic.Int32
	manifest := `date = "2025-02-20"
[pkg.rust]
version = "1.85.0 (4d91de4e4 2025-02-17)"
[pkg.rust.target.x86_64-unknown-linux-gnu]
available = true
`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("method = %s, want GET", r.Method)
		}
		requests.Add(1)
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write([]byte(manifest))
	}))
	t.Cleanup(server.Close)
	overrideStableManifestURL(t, server.URL)

	options, err := (&provider{}).ListVersions(testContext(t), env.rt)
	if err != nil {
		t.Fatalf("ListVersions error: %v", err)
	}
	if requests.Load() != 1 {
		t.Errorf("requests = %d, want 1", requests.Load())
	}
	if len(options) != 4 {
		t.Fatalf("options = %d, want 4: %+v", len(options), options)
	}
	stable := options[0]
	if stable.Version != "stable" || !stable.Latest || stable.Prerelease {
		t.Errorf("stable option = %+v", stable)
	}
	if !strings.Contains(stable.Label, "1.85.0") {
		t.Errorf("stable label = %q, want version hint", stable.Label)
	}
	if stable.ReleaseDate != "2025-02-20" {
		t.Errorf("stable release date = %q", stable.ReleaseDate)
	}
	exact := options[1]
	if exact.Version != "1.85.0" || exact.Latest || exact.Prerelease {
		t.Errorf("exact option = %+v", exact)
	}
	if exact.ReleaseDate != "2025-02-20" || !strings.Contains(exact.Label, "1.85.0") {
		t.Errorf("exact option = %+v", exact)
	}
	beta := options[2]
	if beta.Version != "beta" || !beta.Prerelease || beta.Latest {
		t.Errorf("beta option = %+v", beta)
	}
	nightly := options[3]
	if nightly.Version != "nightly" || !nightly.Prerelease || nightly.Latest {
		t.Errorf("nightly option = %+v", nightly)
	}
}

func TestListVersionsFallbacks(t *testing.T) {
	cases := []struct {
		name    string
		handler http.HandlerFunc
	}{
		{
			name: "http error",
			handler: func(w http.ResponseWriter, r *http.Request) {
				http.Error(w, "boom", http.StatusInternalServerError)
			},
		},
		{
			name: "invalid toml",
			handler: func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write([]byte("this is not = = toml"))
			},
		},
		{
			name: "missing version",
			handler: func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write([]byte("date = \"2025-02-20\"\n[pkg.rust]\n"))
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := newTestRuntime(t, "linux", "amd64")
			server := httptest.NewServer(tc.handler)
			t.Cleanup(server.Close)
			overrideStableManifestURL(t, server.URL)

			options, err := (&provider{}).ListVersions(testContext(t), env.rt)
			if err != nil {
				t.Fatalf("ListVersions error = %v, want nil fallback", err)
			}
			if len(options) != 3 {
				t.Fatalf("options = %d, want 3: %+v", len(options), options)
			}
			wantVersions := []string{"stable", "beta", "nightly"}
			for i, want := range wantVersions {
				if options[i].Version != want {
					t.Errorf("options[%d].Version = %q, want %q", i, options[i].Version, want)
				}
			}
			if !options[0].Latest || options[0].Label != "stable" || options[0].ReleaseDate != "" {
				t.Errorf("fallback stable option = %+v", options[0])
			}
			if !options[1].Prerelease || !options[2].Prerelease {
				t.Errorf("beta/nightly should be prerelease: %+v", options)
			}
		})
	}
}

func TestListVersionsNetworkErrorFallsBack(t *testing.T) {
	env := newTestRuntime(t, "linux", "amd64")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	url := server.URL
	server.Close()
	overrideStableManifestURL(t, url)

	options, err := (&provider{}).ListVersions(testContext(t), env.rt)
	if err != nil {
		t.Fatalf("ListVersions error = %v, want nil fallback", err)
	}
	if len(options) != 3 || options[0].Version != "stable" {
		t.Fatalf("fallback options = %+v", options)
	}
}

func TestListVersionsContextCanceled(t *testing.T) {
	env := newTestRuntime(t, "linux", "amd64")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	options, err := (&provider{}).ListVersions(ctx, env.rt)
	if err == nil {
		t.Fatalf("ListVersions error = nil, want context.Canceled; options=%+v", options)
	}
	if !strings.Contains(err.Error(), "canceled") {
		t.Errorf("error = %v, want context canceled", err)
	}
}
