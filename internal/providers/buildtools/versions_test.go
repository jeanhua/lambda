package buildtools

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestCompareVersions(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"3.9.9", "3.9.10", -1},
		{"3.10.0", "3.9.11", 1},
		{"3.9.9", "3.9.9", 0},
		{"4.0.0-rc-7", "3.9.11", 1},
		{"3.9.11", "3.9.11-rc-1", 1},
		{"9.9.4", "10.0.0-rc-1", -1},
		{"2026.10.16", "2026.09.30", 1},
		{"2026.10.16", "2026.10.16", 0},
		{"v1.2.3", "1.2.3", 0},
		{"1.0", "1.0.0", -1},
	}
	for _, tc := range cases {
		got := compareVersions(tc.a, tc.b)
		if (got < 0) != (tc.want < 0) || (got > 0) != (tc.want > 0) {
			t.Errorf("compareVersions(%q, %q) = %d, want sign %d", tc.a, tc.b, got, tc.want)
		}
	}
}

func TestVersionParsingHelpers(t *testing.T) {
	prereleases := []string{"4.0.0-rc-7", "3.9.0-beta-1", "3.9.0-M1", "1.0.0-alpha1", "2.0.0-SNAPSHOT", "9.10.0-rc-1"}
	for _, v := range prereleases {
		if !isPrereleaseVersion(v) {
			t.Errorf("isPrereleaseVersion(%q) = false", v)
		}
	}
	for _, v := range []string{"3.9.11", "9.9.4", "4.5.2", "2026.10.16", "3.9.9.1"} {
		if isPrereleaseVersion(v) {
			t.Errorf("isPrereleaseVersion(%q) = true", v)
		}
	}
	outputs := []struct {
		id, output, want, wantRaw string
	}{
		{"maven", "Apache Maven 3.9.9 (abcdef)\nMaven home: /opt/maven\n", "3.9.9", "Apache Maven 3.9.9 (abcdef)"},
		{"gradle", "\n------------------------------------------------------------\nGradle 9.9.4\n------------------------------------------------------------\n", "9.9.4", "Gradle 9.9.4"},
		{"cmake", "cmake version 4.5.2\n\nCMake suite maintained by Kitware.", "4.5.2", "cmake version 4.5.2"},
		{"vcpkg", "vcpkg package management program version 2025-04-16-abc123\n\nSee LICENSE.txt.", "2025-04-16-abc123", "vcpkg package management program version 2025-04-16-abc123"},
	}
	for _, tc := range outputs {
		version, raw, ok := parseToolVersionOutput(tc.id, tc.output)
		if !ok || version != tc.want {
			t.Errorf("parseToolVersionOutput(%s) = %q, %v; want %q", tc.id, version, ok, tc.want)
		}
		if raw != tc.wantRaw {
			t.Errorf("parseToolVersionOutput(%s) raw = %q, want %q", tc.id, raw, tc.wantRaw)
		}
	}
}

func TestParseChecksumHelpers(t *testing.T) {
	hash512 := strings.Repeat("a", 128)
	if got := parseDigestContent(hash512+"\n", 128); got != hash512 {
		t.Errorf("parseDigestContent bare = %q", got)
	}
	if got := parseDigestContent("SHA512 (file.zip) = "+hash512+"\n", 128); got != hash512 {
		t.Errorf("parseDigestContent prefixed = %q", got)
	}
	hash256 := strings.Repeat("b", 64)
	if got := parseDigestContent("*"+hash256+"  gradle.zip\n", 64); got != hash256 {
		t.Errorf("parseDigestContent star = %q", got)
	}
	content := "# comment\n" + hash256 + "  cmake-4.5.2-linux-x86_64.tar.gz\n" + strings.Repeat("c", 64) + "  other.zip\n"
	if got, ok := parseChecksumForFile(content, "cmake-4.5.2-linux-x86_64.tar.gz"); !ok || got != hash256 {
		t.Errorf("parseChecksumForFile = %q, %v", got, ok)
	}
	if _, ok := parseChecksumForFile(content, "missing.zip"); ok {
		t.Error("parseChecksumForFile found missing file")
	}
}

func TestListMavenVersions(t *testing.T) {
	rt, _ := newTestRuntime(t, &fakeExecutor{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/metadata.xml" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(`<?xml version="1.0"?>
<metadata>
  <groupId>org.apache.maven</groupId>
  <versioning>
    <latest>4.0.0-rc-7</latest>
    <release>4.0.0-rc-7</release>
    <versions>
      <version>3.9.9</version>
      <version>3.9.11</version>
      <version>4.0.0-rc-7</version>
      <version>3.9.10</version>
      <version>3.9.9</version>
    </versions>
  </versioning>
</metadata>`))
	}))
	defer srv.Close()
	rt.HTTP = srv.Client()
	p := NewMaven()
	p.BaseURL = srv.URL + "/metadata.xml"
	options, err := p.ListVersions(context.Background(), rt)
	if err != nil {
		t.Fatalf("ListVersions: %v", err)
	}
	if len(options) != 4 {
		t.Fatalf("got %d versions: %+v", len(options), options)
	}
	if options[0].Version != "4.0.0-rc-7" || !options[0].Prerelease || options[0].Latest {
		t.Errorf("first option = %+v", options[0])
	}
	var latest string
	for _, opt := range options {
		if opt.Latest {
			latest = opt.Version
		}
	}
	if latest != "3.9.11" {
		t.Errorf("latest stable = %q, want 3.9.11 (options=%+v)", latest, options)
	}
}

func TestListGradleVersions(t *testing.T) {
	rt, _ := newTestRuntime(t, &fakeExecutor{})
	body := `[
		{"version":"9.10.0-rc-1","buildTime":"20261001000000+0000","activeRc":true,"released":true,"rcFor":"9.10"},
		{"version":"9.9.4","buildTime":"20260915000000+0000","current":true,"released":true,"final":true},
		{"version":"9.9.3","buildTime":"20260820000000+0000","released":true},
		{"version":"9.11.0-rc-1","buildTime":"20261010000000+0000","activeRc":false,"released":false,"rcFor":"9.11"},
		{"version":"9.12.0-20261010","buildTime":"20261010000000+0000","snapshot":true},
		{"version":"9.12.0-20261010","buildTime":"20261010000000+0000","nightly":true},
		{"version":"9.8.0","buildTime":"20260701000000+0000","broken":true,"released":true}
	]`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/versions/all" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()
	rt.HTTP = srv.Client()
	p := NewGradle()
	p.BaseURL = srv.URL
	options, err := p.ListVersions(context.Background(), rt)
	if err != nil {
		t.Fatalf("ListVersions: %v", err)
	}
	if len(options) != 3 {
		t.Fatalf("got %d versions: %+v", len(options), options)
	}
	byVersion := map[string]int{}
	for i, opt := range options {
		byVersion[opt.Version] = i
	}
	if _, ok := byVersion["9.12.0-20261010"]; ok {
		t.Error("snapshot/nightly/broken entries must be filtered")
	}
	if _, ok := byVersion["9.8.0"]; ok {
		t.Error("broken release must be filtered")
	}
	if _, ok := byVersion["9.11.0-rc-1"]; ok {
		t.Error("inactive unreleased rc must be filtered")
	}
	rc := options[byVersion["9.10.0-rc-1"]]
	if !rc.Prerelease || rc.ReleaseDate != "2026-10-01" {
		t.Errorf("rc option = %+v", rc)
	}
	current := options[byVersion["9.9.4"]]
	if !current.Latest || current.ReleaseDate != "2026-09-15" {
		t.Errorf("current option = %+v", current)
	}
}

func TestListCMakeVersions(t *testing.T) {
	rt, _ := newTestRuntime(t, &fakeExecutor{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/Kitware/CMake/tags" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(`[
			{"name":"v4.5.2"},
			{"name":"v4.6.0-rc1"},
			{"name":"v4.5.1"},
			{"name":"nightly"},
			{"name":"v4.5.2"}
		]`))
	}))
	defer srv.Close()
	rt.HTTP = srv.Client()
	p := NewCMake()
	p.BaseURL = srv.URL
	options, err := p.ListVersions(context.Background(), rt)
	if err != nil {
		t.Fatalf("ListVersions: %v", err)
	}
	if len(options) != 3 {
		t.Fatalf("got %d versions: %+v", len(options), options)
	}
	latest := ""
	for _, opt := range options {
		if opt.Version == "4.6.0-rc1" && !opt.Prerelease {
			t.Errorf("rc option not marked prerelease: %+v", opt)
		}
		if opt.Latest {
			latest = opt.Version
		}
	}
	if latest != "4.5.2" {
		t.Errorf("latest = %q, want 4.5.2", latest)
	}
}

func TestListCMakeVersionsPaginates(t *testing.T) {
	rt, _ := newTestRuntime(t, &fakeExecutor{})
	page1 := make([]string, 0, 100)
	for i := 0; i < 100; i++ {
		page1 = append(page1, fmt.Sprintf(`{"name":"v4.5.%d"}`, i))
	}
	page2 := `[{"name":"v3.28.3"},{"name":"v3.28.2"}]`
	var pages []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/Kitware/CMake/tags" {
			http.NotFound(w, r)
			return
		}
		pages = append(pages, r.URL.Query().Get("page"))
		if r.URL.Query().Get("page") == "1" {
			_, _ = w.Write([]byte("[" + strings.Join(page1, ",") + "]"))
			return
		}
		_, _ = w.Write([]byte(page2))
	}))
	defer srv.Close()
	rt.HTTP = srv.Client()
	p := NewCMake()
	p.BaseURL = srv.URL
	options, err := p.ListVersions(context.Background(), rt)
	if err != nil {
		t.Fatalf("ListVersions: %v", err)
	}
	found := map[string]bool{}
	for _, opt := range options {
		found[opt.Version] = true
	}
	if !found["3.28.3"] || !found["3.28.2"] {
		t.Errorf("older page versions missing: %+v", options)
	}
	if len(pages) != 2 || pages[0] != "1" || pages[1] != "2" {
		t.Errorf("requested pages = %v, want [1 2]", pages)
	}
}

func TestListVcpkgVersions(t *testing.T) {
	rt, _ := newTestRuntime(t, &fakeExecutor{})
	shaOld := strings.Repeat("a", 40)
	shaNew := strings.Repeat("b", 40)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/microsoft/vcpkg/tags" {
			http.NotFound(w, r)
			return
		}
		_, _ = fmt.Fprintf(w, `[
			{"name":"2026.10.16","commit":{"sha":"%s"}},
			{"name":"2026.09.30","commit":{"sha":"%s"}},
			{"name":"2025.04.16"},
			{"name":"nightly"}
		]`, shaNew, shaOld)
	}))
	defer srv.Close()
	rt.HTTP = srv.Client()
	p := NewVcpkg()
	p.BaseURL = srv.URL
	options, err := p.ListVersions(context.Background(), rt)
	if err != nil {
		t.Fatalf("ListVersions: %v", err)
	}
	if len(options) != 2 {
		t.Fatalf("got %d versions: %+v", len(options), options)
	}
	if options[0].Version != "2026.10.16" || !options[0].Latest || options[0].ReleaseDate != "2026-10-16" {
		t.Errorf("first option = %+v", options[0])
	}
	if options[1].Version != "2026.09.30" || options[1].Latest {
		t.Errorf("second option = %+v", options[1])
	}
}
