package gittools

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jeanhua/lambda/internal/domain"
)

func TestParseToolVersionOutput(t *testing.T) {
	cases := []struct {
		name     string
		id       string
		output   string
		want     string
		wantRaw  string
		wantGood bool
	}{
		{
			name:     "git windows build 2",
			id:       domain.ProviderGit,
			output:   "git version 2.56.1.windows.2\r\n",
			want:     "2.56.1.2",
			wantRaw:  "git version 2.56.1.windows.2",
			wantGood: true,
		},
		{
			name:     "git windows first build",
			id:       domain.ProviderGit,
			output:   "git version 2.47.1.windows.1\n",
			want:     "2.47.1",
			wantRaw:  "git version 2.47.1.windows.1",
			wantGood: true,
		},
		{
			name:     "git unix",
			id:       domain.ProviderGit,
			output:   "git version 2.43.0\n",
			want:     "2.43.0",
			wantRaw:  "git version 2.43.0",
			wantGood: true,
		},
		{
			name:     "git apple",
			id:       domain.ProviderGit,
			output:   "git version 2.39.5 (Apple Git-154)\n",
			want:     "2.39.5",
			wantRaw:  "git version 2.39.5 (Apple Git-154)",
			wantGood: true,
		},
		{
			name:     "gh",
			id:       domain.ProviderGitHubCLI,
			output:   "gh version 2.108.0 (2025-10-01)\nhttps://github.com/cli/cli/releases/tag/v2.108.0\n",
			want:     "2.108.0",
			wantRaw:  "gh version 2.108.0 (2025-10-01)",
			wantGood: true,
		},
		{
			name:     "git lfs",
			id:       domain.ProviderGitLFS,
			output:   "git-lfs/3.8.1 (GitHub; windows amd64; go 1.24.3)\n",
			want:     "3.8.1",
			wantRaw:  "git-lfs/3.8.1 (GitHub; windows amd64; go 1.24.3)",
			wantGood: true,
		},
		{
			name:   "empty",
			id:     domain.ProviderGit,
			output: "",
		},
		{
			name:    "garbage",
			id:      domain.ProviderGitHubCLI,
			output:  "command not found",
			wantRaw: "command not found",
		},
		{
			name:    "unknown provider",
			id:      "other",
			output:  "git version 2.43.0",
			wantRaw: "git version 2.43.0",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			version, raw, ok := parseToolVersionOutput(tc.id, tc.output)
			if ok != tc.wantGood {
				t.Fatalf("ok = %v, want %v (version=%q raw=%q)", ok, tc.wantGood, version, raw)
			}
			if version != tc.want {
				t.Errorf("version = %q, want %q", version, tc.want)
			}
			if raw != tc.wantRaw {
				t.Errorf("raw = %q, want %q", raw, tc.wantRaw)
			}
		})
	}
}

func TestCompareVersionsAndPrerelease(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"2.56.1.2", "2.56.1.1", 1},
		{"2.56.1", "2.56.1.1", -1},
		{"2.57.0", "2.56.1.2", 1},
		{"2.56.1.2", "2.56.1.2", 0},
		{"v2.108.0", "2.108.0", 0},
		{"2.10.0", "2.9.0", 1},
		{"2.9.0", "2.10.0", -1},
		{"2.109.0-rc.1", "2.108.0", 1},
		{"2.109.0-rc.1", "2.109.0", -1},
		{"2026.10.16", "2026.09.30", 1},
	}
	for _, tc := range cases {
		got := compareVersions(tc.a, tc.b)
		if (got < 0) != (tc.want < 0) || (got > 0) != (tc.want > 0) {
			t.Errorf("compareVersions(%q, %q) = %d, want sign %d", tc.a, tc.b, got, tc.want)
		}
	}

	prereleases := []string{"2.47.0-rc0", "2.47.0-rc.1", "2.0.0-beta1", "3.0.0-rc-1", "1.0.0-alpha", "2.0.0-SNAPSHOT"}
	for _, v := range prereleases {
		if !isPrereleaseVersion(v) {
			t.Errorf("isPrereleaseVersion(%q) = false", v)
		}
	}
	for _, v := range []string{"2.56.1.2", "3.8.1", "2.108.0", "2.56.1", "2026.10.16"} {
		if isPrereleaseVersion(v) {
			t.Errorf("isPrereleaseVersion(%q) = true", v)
		}
	}
}

func TestParseChecksumHelpers(t *testing.T) {
	hash := strings.Repeat("a", 64)
	other := strings.Repeat("b", 64)

	ghContent := "# comment\n" + hash + "  gh_2.108.0_windows_amd64.zip\n" + other + "  gh_2.108.0_linux_amd64.tar.gz\n"
	if got, ok := parseChecksumForFile(ghContent, "gh_2.108.0_windows_amd64.zip"); !ok || got != hash {
		t.Errorf("gh checksum = %q, %v", got, ok)
	}
	if got, ok := parseChecksumForFile(ghContent, "gh_2.108.0_linux_amd64.tar.gz"); !ok || got != other {
		t.Errorf("gh checksum other = %q, %v", got, ok)
	}
	if _, ok := parseChecksumForFile(ghContent, "missing.zip"); ok {
		t.Error("found checksum for missing file")
	}

	lfsContent := "-----BEGIN PGP SIGNED MESSAGE-----\nHash: SHA256\n\n" +
		hash + " *git-lfs-linux-amd64-v3.8.1.tar.gz\r\n" +
		other + " *git-lfs-windows-amd64-v3.8.1.zip\n" +
		"-----BEGIN PGP SIGNATURE-----\n\n" +
		strings.Repeat("c", 64) + "\n" +
		"-----END PGP SIGNATURE-----\n"
	if got, ok := parseChecksumForFile(lfsContent, "git-lfs-linux-amd64-v3.8.1.tar.gz"); !ok || got != hash {
		t.Errorf("lfs checksum = %q, %v", got, ok)
	}
	if got, ok := parseChecksumForFile(lfsContent, "git-lfs-windows-amd64-v3.8.1.zip"); !ok || got != other {
		t.Errorf("lfs checksum windows = %q, %v", got, ok)
	}

	body := "## Assets\n\n| Asset | SHA-256 |\n| --- | --- |\n" +
		"| [MinGit-2.56.1.2-64-bit.zip](https://example.invalid) | " + hash + " |\n" +
		"| MinGit-2.56.1.2-arm64.zip | " + other + " |\n" +
		"| MinGit-2.56.1.2-64-bit.zip.sha256 | " + other + " |\n"
	if got, ok := parseGitForWindowsChecksum(body, "MinGit-2.56.1.2-64-bit.zip"); !ok || got != hash {
		t.Errorf("git for windows checksum = %q, %v", got, ok)
	}
	if got, ok := parseGitForWindowsChecksum(body, "MinGit-2.56.1.2-arm64.zip"); !ok || got != other {
		t.Errorf("git for windows arm64 checksum = %q, %v", got, ok)
	}
	if _, ok := parseGitForWindowsChecksum(body, "MinGit-2.56.1.2-32-bit.zip"); ok {
		t.Error("found checksum for absent asset")
	}
}

func TestResolveVersionOptionAndGitForWindowsRelease(t *testing.T) {
	options := []domain.VersionOption{
		{Version: "2.109.0-rc.1", Prerelease: true},
		{Version: "2.108.0", Latest: true},
		{Version: "2.107.1"},
	}
	for _, requested := range []string{"", "latest", "LATEST", "v2.108.0", "2.108.0"} {
		opt, err := resolveVersionOption(options, requested)
		if err != nil {
			t.Fatalf("resolveVersionOption(%q): %v", requested, err)
		}
		if opt.Version != "2.108.0" {
			t.Errorf("resolveVersionOption(%q) = %+v, want 2.108.0", requested, opt)
		}
	}
	if opt, err := resolveVersionOption(options, "2.107.1"); err != nil || opt.Version != "2.107.1" {
		t.Errorf("resolveVersionOption exact = %+v, %v", opt, err)
	}
	if _, err := resolveVersionOption(options, "9.9.9"); err == nil || !strings.Contains(err.Error(), "不支持的版本") {
		t.Errorf("resolveVersionOption unknown error = %v", err)
	}
	if _, err := resolveVersionOption(nil, "latest"); err == nil {
		t.Error("expected error for empty options")
	}

	releases := []gitForWindowsRelease{
		{Tag: "v2.56.1.windows.2", Version: "2.56.1.2"},
		{Tag: "v2.56.1.windows.1", Version: "2.56.1"},
		{Tag: "v2.55.0.windows.1", Version: "2.55.0"},
	}
	for _, requested := range []string{"", "latest", "2.56.1.2", "v2.56.1.2", "2.56.1.windows.2", "v2.56.1.windows.2"} {
		rel, err := resolveGitForWindowsRelease(releases, requested)
		if err != nil {
			t.Fatalf("resolveGitForWindowsRelease(%q): %v", requested, err)
		}
		if rel.Version != "2.56.1.2" {
			t.Errorf("resolveGitForWindowsRelease(%q) = %+v, want 2.56.1.2", requested, rel)
		}
	}
	if rel, err := resolveGitForWindowsRelease(releases, "2.56.1"); err != nil || rel.Tag != "v2.56.1.windows.1" {
		t.Errorf("resolveGitForWindowsRelease(2.56.1) = %+v, %v", rel, err)
	}
	if _, err := resolveGitForWindowsRelease(releases, "2.1.0"); err == nil || !strings.Contains(err.Error(), "不支持的 Git 版本") {
		t.Errorf("unknown release error = %v", err)
	}
}

func TestListGitHubTagVersions(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/cli/cli/tags":
			_, _ = w.Write([]byte(`[
				{"name":"v2.108.0"},
				{"name":"v2.107.1"},
				{"name":"v2.109.0-rc.1"},
				{"name":"nightly"},
				{"name":"v2.108.0"},
				{"name":"2.106.0"}
			]`))
		case "/repos/git-lfs/git-lfs/tags":
			_, _ = w.Write([]byte(`[
				{"name":"v3.8.1"},
				{"name":"v3.8.0"},
				{"name":"v3.9.0-rc.1"}
			]`))
		case "/repos/git/git/tags":
			_, _ = w.Write([]byte(`[
				{"name":"v2.56.1"},
				{"name":"v2.56.0"},
				{"name":"v2.57.0-rc1"}
			]`))
		case "/repos/cli/empty/tags":
			_, _ = w.Write([]byte(`[{"name":"not-a-version"}]`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	rt, _ := newTestRuntime(t, &fakeExecutor{})
	rt.HTTP = srv.Client()

	gh := NewGitHubCLI()
	gh.APIBaseURL = srv.URL
	options, err := gh.ListVersions(context.Background(), rt)
	if err != nil {
		t.Fatalf("gh ListVersions: %v", err)
	}
	if len(options) != 4 {
		t.Fatalf("gh options = %+v", options)
	}
	wantOrder := []string{"2.109.0-rc.1", "2.108.0", "2.107.1", "2.106.0"}
	for i, want := range wantOrder {
		if options[i].Version != want {
			t.Errorf("option[%d] = %q, want %q", i, options[i].Version, want)
		}
	}
	if !options[0].Prerelease || options[0].Latest || options[0].Label == "" {
		t.Errorf("prerelease option = %+v", options[0])
	}
	if !options[1].Latest || options[1].Prerelease {
		t.Errorf("latest option = %+v", options[1])
	}
	for _, opt := range options[2:] {
		if opt.Latest {
			t.Errorf("unexpected extra latest option: %+v", opt)
		}
	}

	lfs := NewGitLFS()
	lfs.APIBaseURL = srv.URL
	lfsOptions, err := lfs.ListVersions(context.Background(), rt)
	if err != nil {
		t.Fatalf("lfs ListVersions: %v", err)
	}
	if len(lfsOptions) != 3 || lfsOptions[0].Version != "3.9.0-rc.1" || !lfsOptions[0].Prerelease || !lfsOptions[1].Latest || lfsOptions[1].Version != "3.8.1" {
		t.Errorf("lfs options = %+v", lfsOptions)
	}

	rt.GOOS = "linux"
	git := NewGit()
	git.APIBaseURL = srv.URL
	gitOptions, err := git.ListVersions(context.Background(), rt)
	if err != nil {
		t.Fatalf("git ListVersions: %v", err)
	}
	if len(gitOptions) != 3 || gitOptions[0].Version != "2.57.0-rc1" || gitOptions[1].Version != "2.56.1" || !gitOptions[1].Latest {
		t.Errorf("git options = %+v", gitOptions)
	}

	empty := NewGitHubCLI()
	empty.APIBaseURL = srv.URL
	// Point the repo name to the empty fixture through a custom transport-like
	// path: use ListVersions against a server that only returns invalid tags.
	emptySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`[{"name":"not-a-version"}]`))
	}))
	defer emptySrv.Close()
	rt.HTTP = emptySrv.Client()
	empty.APIBaseURL = emptySrv.URL
	if _, err := empty.ListVersions(context.Background(), rt); err == nil {
		t.Error("expected error when no valid versions are returned")
	}
}

func TestListGitForWindowsReleases(t *testing.T) {
	hash := strings.Repeat("a", 64)
	tags, err := json.Marshal([]map[string]string{
		{"name": "v2.56.1.windows.2"},
		{"name": "v2.56.1.windows.1"},
		{"name": "v2.55.0.windows.1"},
		{"name": "v2.57.0-rc.1.windows.1"},
		{"name": "v2.58.0.windows.0"},
		{"name": "v2.56.1.windows.2"},
		{"name": "main"},
	})
	if err != nil {
		t.Fatal(err)
	}
	var gotQuery string
	var releaseHits int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/git-for-windows/git/tags":
			gotQuery = r.URL.RawQuery
			_, _ = w.Write(tags)
		case "/repos/git-for-windows/git/releases/tags/v2.56.1.windows.2":
			releaseHits++
			_, _ = fmt.Fprintf(w, `{"tag_name":"v2.56.1.windows.2","body":%q,"draft":false,"prerelease":false,"published_at":"2026-10-15T12:00:00Z"}`, "MinGit-2.56.1.2-64-bit.zip | "+hash)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	rt, _ := newTestRuntime(t, &fakeExecutor{})
	rt.GOOS = "windows"
	rt.HTTP = srv.Client()
	p := NewGit()
	p.APIBaseURL = srv.URL

	options, err := p.ListVersions(context.Background(), rt)
	if err != nil {
		t.Fatalf("ListVersions: %v", err)
	}
	if !strings.Contains(gotQuery, "per_page=100") || !strings.Contains(gotQuery, "page=1") {
		t.Errorf("query = %q", gotQuery)
	}
	if releaseHits != 0 {
		t.Errorf("listing versions should not fetch release details, got %d", releaseHits)
	}
	want := []struct {
		version string
		latest  bool
	}{
		{"2.56.1.2", true},
		{"2.56.1", false},
		{"2.55.0", false},
	}
	if len(options) != len(want) {
		t.Fatalf("options = %+v", options)
	}
	for i, w := range want {
		if options[i].Version != w.version || options[i].Latest != w.latest || options[i].Prerelease {
			t.Errorf("option[%d] = %+v, want %+v", i, options[i], w)
		}
	}

	fetched, err := p.fetchGitForWindowsReleases(context.Background(), rt)
	if err != nil {
		t.Fatalf("fetchGitForWindowsReleases: %v", err)
	}
	if len(fetched) != 3 || fetched[0].Tag != "v2.56.1.windows.2" || fetched[0].Version != "2.56.1.2" {
		t.Errorf("fetched releases = %+v", fetched)
	}
	detail, err := p.fetchGitForWindowsRelease(context.Background(), rt, "v2.56.1.windows.2")
	if err != nil {
		t.Fatalf("fetchGitForWindowsRelease: %v", err)
	}
	if detail.Tag != "v2.56.1.windows.2" || detail.Version != "2.56.1.2" || !strings.Contains(detail.Body, hash) || detail.PublishedAt != "2026-10-15" {
		t.Errorf("release detail = %+v", detail)
	}
	if releaseHits != 1 {
		t.Errorf("release detail hits = %d, want 1", releaseHits)
	}

	badSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	}))
	defer badSrv.Close()
	rt.HTTP = badSrv.Client()
	p.APIBaseURL = badSrv.URL
	if _, err := p.fetchGitForWindowsReleases(context.Background(), rt); err == nil {
		t.Error("expected error when tags endpoint fails")
	}
	if _, err := p.fetchGitForWindowsRelease(context.Background(), rt, "v2.56.1.windows.2"); err == nil || !strings.Contains(err.Error(), "发布信息") {
		t.Errorf("release detail HTTP error = %v", err)
	}
}

func TestGitForWindowsVersionNormalization(t *testing.T) {
	cases := []struct {
		base  string
		build int
		want  string
	}{
		{"2.47.1", 1, "2.47.1"},
		{"2.56.1", 2, "2.56.1.2"},
		{"2.56.1", 10, "2.56.1.10"},
	}
	for _, tc := range cases {
		if got := gitForWindowsVersion(tc.base, tc.build); got != tc.want {
			t.Errorf("gitForWindowsVersion(%s, %d) = %q, want %q", tc.base, tc.build, got, tc.want)
		}
	}
}

func TestVersionFromDirName(t *testing.T) {
	cases := map[string]string{
		"2.56.1.2":               "2.56.1.2",
		"git-2.47.1":             "2.47.1",
		"gh_2.108.0":             "2.108.0",
		"git-lfs-3.8.1":          "3.8.1",
		"v1.2.3":                 "1.2.3",
		"current":                "",
		"git":                    "",
		strings.Repeat("x", 100): "",
	}
	for name, want := range cases {
		if got := versionFromDirName(name); got != want {
			t.Errorf("versionFromDirName(%q) = %q, want %q", name, got, want)
		}
	}
}

func TestFetchChecksumMissingFile(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprint(w, strings.Repeat("a", 64)+"  other-file.zip\n")
	}))
	defer srv.Close()
	rt, _ := newTestRuntime(t, &fakeExecutor{})
	rt.HTTP = srv.Client()
	p := NewGitHubCLI()
	if _, err := p.fetchChecksumForFile(context.Background(), rt, srv.URL+"/checksums.txt", "wanted.zip"); err == nil || !strings.Contains(err.Error(), "未找到") {
		t.Errorf("expected missing checksum error, got %v", err)
	}

	notFound := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	}))
	defer notFound.Close()
	rt.HTTP = notFound.Client()
	if _, err := p.fetchChecksumForFile(context.Background(), rt, notFound.URL+"/missing", "wanted.zip"); err == nil {
		t.Error("expected HTTP error for checksum file")
	}
}
