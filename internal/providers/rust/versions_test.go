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
	oldReleases := rustReleasesURLs
	rustStableManifestURL = url
	// Keep tests hermetic: only fetch historical releases when a test
	// explicitly provides a release-list URL.
	rustReleasesURLs = nil
	t.Cleanup(func() {
		rustStableManifestURL = old
		rustReleasesURLs = oldReleases
	})
}

func overrideRustReleasesURLs(t *testing.T, urls ...string) {
	t.Helper()
	old := rustReleasesURLs
	rustReleasesURLs = append([]string{}, urls...)
	t.Cleanup(func() { rustReleasesURLs = old })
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

func TestListVersionsWithReleaseList(t *testing.T) {
	env := newTestRuntime(t, "linux", "amd64")
	manifest := `date = "2026-11-27"
[pkg.rust]
version = "1.100.1 (abcdef 2026-11-26)"
`
	releases := "Version 1.100.1 (2026-11-27)\r\n" +
		"body text\r\n" +
		"Version 1.100.0 (2026-11-12)\n" +
		"Version 1.100.1 (2026-11-27)\n" +
		"Version 1.100.0-beta.1 (2026-10-30)\n" +
		"Version 1.99.1 (2026-10-15)\n" +
		"Version 0.10 (2014-04-03)\n" +
		"Version 1.0.0-alpha (2015-01-09)\n"
	manifestSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(manifest))
	}))
	t.Cleanup(manifestSrv.Close)
	releaseSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(releases))
	}))
	t.Cleanup(releaseSrv.Close)
	overrideStableManifestURL(t, manifestSrv.URL)
	overrideRustReleasesURLs(t, releaseSrv.URL)

	options, err := (&provider{}).ListVersions(testContext(t), env.rt)
	if err != nil {
		t.Fatalf("ListVersions error: %v", err)
	}
	wantVersions := []string{"stable", "beta", "nightly", "1.100.1", "1.100.0", "1.99.1"}
	if len(options) != len(wantVersions) {
		t.Fatalf("options = %+v, want %v", options, wantVersions)
	}
	for i, want := range wantVersions {
		if options[i].Version != want {
			t.Errorf("options[%d].Version = %q, want %q", i, options[i].Version, want)
		}
	}
	if !options[0].Latest || !strings.Contains(options[0].Label, "1.100.1") || options[0].ReleaseDate != "2026-11-27" {
		t.Errorf("stable option = %+v", options[0])
	}
	if !options[1].Prerelease || !options[2].Prerelease {
		t.Errorf("beta/nightly should be prerelease: %+v", options[1:3])
	}
	if options[3].Version != "1.100.1" || options[3].ReleaseDate != "2026-11-27" ||
		!strings.Contains(options[3].Label, "当前稳定版") {
		t.Errorf("stable exact option = %+v", options[3])
	}
	if options[4].ReleaseDate != "2026-11-12" || !strings.Contains(options[4].Label, "固定版本") {
		t.Errorf("release 1.100.0 option = %+v", options[4])
	}
	if options[5].Version != "1.99.1" {
		t.Errorf("release 1.99.1 option = %+v", options[5])
	}
}

func TestListVersionsReleaseListFailureFallsBackToLegacyChannels(t *testing.T) {
	env := newTestRuntime(t, "linux", "amd64")
	manifest := `date = "2025-02-20"
[pkg.rust]
version = "1.85.0 (4d91de4e4 2025-02-17)"
`
	manifestSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(manifest))
	}))
	t.Cleanup(manifestSrv.Close)
	releaseSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	t.Cleanup(releaseSrv.Close)
	overrideStableManifestURL(t, manifestSrv.URL)
	overrideRustReleasesURLs(t, releaseSrv.URL)

	options, err := (&provider{}).ListVersions(testContext(t), env.rt)
	if err != nil {
		t.Fatalf("ListVersions error: %v", err)
	}
	want := []string{"stable", "1.85.0", "beta", "nightly"}
	if len(options) != len(want) {
		t.Fatalf("options = %+v, want %v", options, want)
	}
	for i, version := range want {
		if options[i].Version != version {
			t.Errorf("options[%d].Version = %q, want %q", i, options[i].Version, version)
		}
	}
}

func TestParseRustReleases(t *testing.T) {
	text := "Version 1.100.1 (2026-11-27)\r\n\r\n" +
		"blah\r\n" +
		"Version 1.99.0 (2026-10-01)\n" +
		"Version 1.0.0-alpha.2 (2015-02-20)\n" +
		"Version 1.100.1 (2026-11-27)\n" +
		"Version 0.9 (2014-01-09)\n"
	got := parseRustReleases(text)
	if len(got) != 2 {
		t.Fatalf("parseRustReleases = %+v, want 2 releases", got)
	}
	if got[0].Version != "1.100.1" || got[0].Date != "2026-11-27" {
		t.Errorf("got[0] = %+v", got[0])
	}
	if got[1].Version != "1.99.0" || got[1].Date != "2026-10-01" {
		t.Errorf("got[1] = %+v", got[1])
	}
}

func TestRustStableManifestURLsUsesDistServer(t *testing.T) {
	old := rustStableManifestURL
	rustStableManifestURL = defaultRustStableManifestURL
	t.Cleanup(func() { rustStableManifestURL = old })

	env := newTestRuntime(t, "linux", "amd64")
	env.rt.SetOverrides(map[string]string{"RUSTUP_DIST_SERVER": "https://mirrors.tuna.tsinghua.edu.cn/rustup/"})
	urls := rustStableManifestURLs(env.rt)
	if len(urls) != 2 || urls[0] != "https://mirrors.tuna.tsinghua.edu.cn/rustup/dist/channel-rust-stable.toml" ||
		urls[1] != defaultRustStableManifestURL {
		t.Fatalf("urls = %v", urls)
	}
	env.rt.SetOverrides(map[string]string{"RUSTUP_DIST_SERVER": ""})
	urls = rustStableManifestURLs(env.rt)
	if len(urls) != 1 || urls[0] != defaultRustStableManifestURL {
		t.Fatalf("default urls = %v", urls)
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
