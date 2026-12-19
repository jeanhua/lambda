package golang

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
)

func TestProviderInfo(t *testing.T) {
	p := New()
	info := p.Info()
	if info.ID != "go" {
		t.Fatalf("ID = %q, want go", info.ID)
	}
	if info.Name != "Go" {
		t.Fatalf("Name = %q, want Go", info.Name)
	}
	if !strings.Contains(info.Description, "Go") || info.Description == "" {
		t.Fatalf("Description = %q, want Chinese Go description", info.Description)
	}
	wantCaps := map[string]bool{
		domain.CapDetect:    true,
		domain.CapVersions:  true,
		domain.CapInstall:   true,
		domain.CapUpgrade:   true,
		domain.CapUninstall: true,
		domain.CapActivate:  true,
		domain.CapConfig:    true,
		domain.CapStorage:   true,
		domain.CapDoctor:    true,
	}
	for _, cap := range info.Capabilities {
		delete(wantCaps, cap)
	}
	if len(wantCaps) != 0 {
		t.Fatalf("missing capabilities: %v", wantCaps)
	}
	if _, ok := p.(core.VersionLister); !ok {
		t.Fatal("provider does not implement VersionLister")
	}
	if _, ok := p.(core.Installer); !ok {
		t.Fatal("provider does not implement Installer")
	}
	if _, ok := p.(core.ConfigSource); !ok {
		t.Fatal("provider does not implement ConfigSource")
	}
	if _, ok := p.(core.StorageSource); !ok {
		t.Fatal("provider does not implement StorageSource")
	}
	if _, ok := p.(core.Diagnoser); !ok {
		t.Fatal("provider does not implement Diagnoser")
	}
}

func TestVersionHelpers(t *testing.T) {
	normalizeCases := map[string]string{
		"go1.24.2":      "1.24.2",
		"1.24.2":        "1.24.2",
		"  GO1.24.2 ":   "1.24.2",
		"go1.25rc1":     "1.25rc1",
		"gofoo":         "gofoo",
		"":              "",
		"go1.24.2 \r\n": "1.24.2",
	}
	for in, want := range normalizeCases {
		if got := NormalizeVersion(in); got != want {
			t.Errorf("NormalizeVersion(%q) = %q, want %q", in, got, want)
		}
	}

	validVersions := []string{"1.24.2", "go1.24.2", "1.25rc1", "1.24.2-1_2", "1", "1.26-20250101-abc"}
	for _, v := range validVersions {
		if err := ValidateVersion(v); err != nil {
			t.Errorf("ValidateVersion(%q) unexpected error: %v", v, err)
		}
	}
	invalidVersions := []string{"", ".", "..", "../1.24.2", "1.24/2", "1.24 2", "1.24;rm", ".hidden", "-1.2", "_x", "1.2\\3"}
	for _, v := range invalidVersions {
		if err := ValidateVersion(v); err == nil {
			t.Errorf("ValidateVersion(%q) = nil, want error", v)
		}
	}

	parseCases := []struct {
		out        string
		wantRaw    string
		wantNorm   string
		wantParsed bool
	}{
		{"go version go1.24.2 windows/amd64\n", "go1.24.2", "1.24.2", true},
		{"go version go1.25rc1 linux/arm64", "go1.25rc1", "1.25rc1", true},
		{"go version devel go1.26-abcdef windows/amd64", "go1.26-abcdef", "1.26-abcdef", true},
		{"go version go1.24.2 X:boringcrypto linux/amd64", "go1.24.2", "1.24.2", true},
		{"go1.24.2", "go1.24.2", "1.24.2", true},
		{"", "", "", false},
		{"go version unknown", "", "", false},
		{"not go output", "", "", false},
	}
	for _, tc := range parseCases {
		raw, norm, ok := ParseGoVersion(tc.out)
		if ok != tc.wantParsed || raw != tc.wantRaw || norm != tc.wantNorm {
			t.Errorf("ParseGoVersion(%q) = (%q, %q, %v), want (%q, %q, %v)",
				tc.out, raw, norm, ok, tc.wantRaw, tc.wantNorm, tc.wantParsed)
		}
	}

	compareCases := []struct {
		a, b string
		want int
	}{
		{"1.24.2", "1.24.2", 0},
		{"go1.25", "1.25", 0},
		{"1.24.10", "1.24.2", 1},
		{"1.9.0", "1.24.0", -1},
		{"1.24", "1.24.0", 0},
		{"1.25", "1.25rc1", 1},
		{"1.25rc1", "1.25", -1},
		{"1.25rc2", "1.25rc1", 1},
		{"1.26.0", "1.25rc1", 1},
		{"1.24.0.1", "1.24", 1},
	}
	for _, tc := range compareCases {
		got := CompareVersions(tc.a, tc.b)
		if (got < 0 && tc.want >= 0) || (got > 0 && tc.want <= 0) || (got == 0 && tc.want != 0) {
			t.Errorf("CompareVersions(%q, %q) = %d, want sign %d", tc.a, tc.b, got, tc.want)
		}
	}
}

func TestListVersionsFiltersPlatformAndStable(t *testing.T) {
	zipData := makeGoZip(t, "1.24.2")
	onlyLinux := Release{
		Version: "go1.23.5",
		Stable:  true,
		Files: []ReleaseFile{
			{Filename: "go1.23.5.linux-amd64.tar.gz", OS: "linux", Arch: "amd64", Version: "go1.23.5", SHA256: strings.Repeat("a", 64), Size: 10, Kind: "archive"},
		},
	}
	winOnly := testWindowsRelease("1.22.0", zipData, true)
	winOnly.Files = []ReleaseFile{
		{Filename: "go1.22.0.windows-amd64.zip", OS: "windows", Arch: "amd64", Version: "go1.22.0", SHA256: strings.Repeat("b", 64), Size: 10, Kind: "archive"},
	}
	sourceOnly := Release{
		Version: "go1.20.0",
		Stable:  true,
		Files: []ReleaseFile{
			{Filename: "go1.20.0.src.tar.gz", OS: "", Arch: "", Version: "go1.20.0", SHA256: strings.Repeat("c", 64), Size: 10, Kind: "source"},
		},
	}
	releases := []Release{
		testWindowsRelease("1.25rc1", zipData, false),
		testWindowsRelease("1.24.2", zipData, true),
		testWindowsRelease("1.24.1", zipData, true),
		onlyLinux,
		winOnly,
		testWindowsRelease("1.21.0-beta1", zipData, false),
		sourceOnly,
	}
	rs := newReleaseServer(t, releases, nil)
	rt := newTestRuntime(t, nil, rs.server.Client())
	p := rs.listProvider()

	options, err := p.ListVersions(context.Background(), rt)
	if err != nil {
		t.Fatalf("ListVersions: %v", err)
	}
	wantWindows := []string{"1.24.2", "1.24.1", "1.22.0"}
	if len(options) != len(wantWindows) {
		t.Fatalf("windows options = %+v, want versions %v", options, wantWindows)
	}
	for i, want := range wantWindows {
		opt := options[i]
		if opt.Version != want {
			t.Errorf("option[%d].Version = %q, want %q", i, opt.Version, want)
		}
		if opt.Label != "go"+want {
			t.Errorf("option[%d].Label = %q, want go%s", i, opt.Label, want)
		}
		if opt.Latest != (i == 0) {
			t.Errorf("option[%d].Latest = %v, want %v", i, opt.Latest, i == 0)
		}
		if opt.Prerelease {
			t.Errorf("option[%d].Prerelease = true for stable release", i)
		}
	}

	rt.GOOS = "linux"
	rt.GOARCH = "amd64"
	linuxOpts, err := p.ListVersions(context.Background(), rt)
	if err != nil {
		t.Fatalf("ListVersions linux: %v", err)
	}
	wantLinux := []string{"1.24.2", "1.24.1", "1.23.5"}
	if len(linuxOpts) != len(wantLinux) {
		t.Fatalf("linux options = %+v, want versions %v", linuxOpts, wantLinux)
	}
	for i, want := range wantLinux {
		if linuxOpts[i].Version != want {
			t.Errorf("linux option[%d].Version = %q, want %q", i, linuxOpts[i].Version, want)
		}
	}
	if !linuxOpts[0].Latest || linuxOpts[1].Latest || linuxOpts[2].Latest {
		t.Errorf("linux Latest flags wrong: %+v", linuxOpts)
	}

	rt.GOOS = "windows"
	rt.GOARCH = "arm64"
	empty, err := p.ListVersions(context.Background(), rt)
	if err != nil {
		t.Fatalf("ListVersions unsupported arch: %v", err)
	}
	if empty == nil {
		t.Fatal("ListVersions returned nil slice, want non-nil empty slice")
	}
	if len(empty) != 0 {
		t.Fatalf("unsupported arch options = %+v, want empty", empty)
	}
}

func TestFetchReleaseVariants(t *testing.T) {
	ctx := context.Background()
	zipData := makeGoZip(t, "1.24.2")
	releases := []Release{
		testWindowsRelease("1.25rc1", zipData, false),
		testWindowsRelease("1.24.2", zipData, true),
		testWindowsRelease("1.23.5", zipData, true),
	}
	rs := newReleaseServer(t, releases, nil)
	rt := newTestRuntime(t, nil, rs.server.Client())
	p := rs.provider()

	latest, err := p.FetchRelease(ctx, rt, "")
	if err != nil {
		t.Fatalf("FetchRelease empty: %v", err)
	}
	if latest.Version != "go1.24.2" {
		t.Fatalf("latest = %q, want go1.24.2", latest.Version)
	}
	latest, err = p.FetchRelease(ctx, rt, "latest")
	if err != nil || latest.Version != "go1.24.2" {
		t.Fatalf("FetchRelease latest = (%q, %v), want go1.24.2", latest.Version, err)
	}
	for _, input := range []string{"1.24.2", "go1.24.2", " GO1.24.2 "} {
		rel, err := p.FetchRelease(ctx, rt, input)
		if err != nil {
			t.Fatalf("FetchRelease(%q): %v", input, err)
		}
		if rel.Version != "go1.24.2" {
			t.Errorf("FetchRelease(%q).Version = %q, want go1.24.2", input, rel.Version)
		}
	}
	pre, err := p.FetchRelease(ctx, rt, "go1.25rc1")
	if err != nil {
		t.Fatalf("FetchRelease exact prerelease: %v", err)
	}
	if pre.Version != "go1.25rc1" {
		t.Fatalf("prerelease version = %q, want go1.25rc1", pre.Version)
	}

	before := rs.ReleaseHits()
	if _, err := p.FetchRelease(ctx, rt, "../1.24.2"); err == nil || !strings.Contains(err.Error(), "无效") {
		t.Fatalf("invalid version error = %v, want 无效", err)
	}
	if _, err := p.FetchRelease(ctx, rt, "1.24.2;rm"); err == nil {
		t.Fatal("FetchRelease accepted shell metacharacters")
	}
	if rs.ReleaseHits() != before {
		t.Fatalf("invalid versions triggered %d HTTP requests, want 0", rs.ReleaseHits()-before)
	}

	if _, err := p.FetchRelease(ctx, rt, "1.99.0"); err == nil || !strings.Contains(err.Error(), "未找到") {
		t.Fatalf("missing version error = %v, want 未找到", err)
	}

	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := p.FetchRelease(canceled, rt, "1.24.2"); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled FetchRelease error = %v, want context.Canceled", err)
	}

	failing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	defer failing.Close()
	badProvider := &Provider{ReleasesURL: failing.URL}
	if _, err := badProvider.FetchRelease(ctx, rt, "1.24.2"); err == nil || !strings.Contains(err.Error(), "获取 Go 版本列表失败") {
		t.Fatalf("HTTP failure error = %v, want 获取 Go 版本列表失败", err)
	}
}

func TestResolveInstallRelease(t *testing.T) {
	ctx := context.Background()
	zipData := makeGoZip(t, "1.24.2")
	releases := []Release{
		testWindowsRelease("1.24.2", zipData, true),
	}
	rs := newReleaseServer(t, releases, map[string][]byte{
		"go1.24.2.windows-amd64.zip": zipData,
	})
	rt := newTestRuntime(t, nil, rs.server.Client())
	p := rs.provider()
	p.DownloadBaseURL = rs.server.URL + "/dl" // no trailing slash

	res, err := p.resolveInstallRelease(ctx, rt, "latest")
	if err != nil {
		t.Fatalf("resolveInstallRelease latest: %v", err)
	}
	if res.Version != "1.24.2" || res.RawVersion != "go1.24.2" {
		t.Fatalf("resolved versions = (%q, %q), want (1.24.2, go1.24.2)", res.Version, res.RawVersion)
	}
	if res.File.Filename != "go1.24.2.windows-amd64.zip" {
		t.Fatalf("filename = %q", res.File.Filename)
	}
	if res.URL != rs.server.URL+"/dl/go1.24.2.windows-amd64.zip" {
		t.Fatalf("URL = %q", res.URL)
	}
	wantArchive := filepath.Join(rt.Paths.DownloadsDir, "go", "go1.24.2.windows-amd64.zip")
	if res.ArchivePath != wantArchive {
		t.Fatalf("ArchivePath = %q, want %q", res.ArchivePath, wantArchive)
	}
	if res.File.SHA256 != sha256Hex(zipData) || res.File.Size != int64(len(zipData)) {
		t.Fatalf("checksum/size mismatch: %+v", res.File)
	}

	exact, err := p.resolveInstallRelease(ctx, rt, "go1.24.2")
	if err != nil || exact.Version != res.Version {
		t.Fatalf("resolve exact = (%+v, %v)", exact, err)
	}

	before := rs.ReleaseHits()
	if _, err := p.resolveInstallRelease(ctx, rt, "bad/version"); err == nil || !strings.Contains(err.Error(), "无效") {
		t.Fatalf("invalid version error = %v", err)
	}
	if rs.ReleaseHits() != before {
		t.Fatalf("invalid version should not hit network")
	}

	if _, err := p.resolveInstallRelease(ctx, rt, "9.9.9"); err == nil || !strings.Contains(err.Error(), "未找到") {
		t.Fatalf("missing version error = %v", err)
	}

	rt.GOARCH = "riscv64"
	if _, err := p.resolveInstallRelease(ctx, rt, "1.24.2"); err == nil || !strings.Contains(err.Error(), "没有适用于") {
		t.Fatalf("unsupported platform error = %v", err)
	}
	rt.GOARCH = "amd64"

	// Malicious upstream filename must be rejected.
	evilReleases := []Release{{
		Version: "go1.24.2",
		Stable:  true,
		Files: []ReleaseFile{{
			Filename: "../evil.zip", OS: "windows", Arch: "amd64", Version: "go1.24.2",
			SHA256: strings.Repeat("a", 64), Size: 10, Kind: "archive",
		}},
	}}
	evilRS := newReleaseServer(t, evilReleases, nil)
	evilRT := newTestRuntime(t, nil, evilRS.server.Client())
	if _, err := evilRS.provider().resolveInstallRelease(ctx, evilRT, "1.24.2"); err == nil || !strings.Contains(err.Error(), "文件名无效") {
		t.Fatalf("evil filename error = %v, want 文件名无效", err)
	}
}
