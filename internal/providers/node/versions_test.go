package node

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const sampleIndexJSON = `[
  {"version":"v22.14.0","date":"2025-02-11","lts":"Jod","security":false,"npm":"10.9.2"},
  {"version":"v25.2.0","date":"2025-11-12","lts":false,"security":false,"npm":"11.6.0"},
  {"version":"v24.16.0","date":"2025-05-20","lts":"Krypton","security":false,"npm":"11.3.0"},
  {"version":"v20.11.0","date":"2024-01-09","lts":"Iron","security":true,"npm":"10.2.4"}
]`

func TestNormalizeAndParseVersion(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"v24.16.0", "24.16.0"},
		{"V24.16.0", "24.16.0"},
		{"  v22.14.0  ", "22.14.0"},
		{"20.11.0", "20.11.0"},
	}
	for _, tc := range cases {
		if got := normalizeNodeVersion(tc.in); got != tc.want {
			t.Errorf("normalizeNodeVersion(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	parseCases := []struct {
		out  string
		want string
		ok   bool
	}{
		{"v24.16.0\n", "24.16.0", true},
		{"24.16.0", "24.16.0", true},
		{"v22.14.0-rc.1\r\n", "22.14.0-rc.1", true},
		{"some warning\nv20.11.0\n", "20.11.0", true},
		{"node version v18.20.0", "18.20.0", true},
		{"", "", false},
		{"not a version", "", false},
		{"v24.16", "", false},
	}
	for _, tc := range parseCases {
		got, ok := parseNodeVersionOutput(tc.out)
		if ok != tc.ok || got != tc.want {
			t.Errorf("parseNodeVersionOutput(%q) = (%q, %v), want (%q, %v)", tc.out, got, ok, tc.want, tc.ok)
		}
	}
	if v := parseToolVersion("10.9.2\n"); v != "10.9.2" {
		t.Errorf("parseToolVersion npm = %q", v)
	}
	if v := parseToolVersion("yarn v1.22.22"); v != "1.22.22" {
		t.Errorf("parseToolVersion yarn = %q", v)
	}
	if v := parseToolVersion("no version here"); v != "" {
		t.Errorf("parseToolVersion invalid = %q", v)
	}
}

func TestVersionComparisonAndSort(t *testing.T) {
	if compareNodeVersions("24.16.0", "22.14.0") <= 0 {
		t.Fatal("24.16.0 should sort above 22.14.0")
	}
	if compareNodeVersions("25.0.0", "25.0.0-rc.1") <= 0 {
		t.Fatal("release should sort above prerelease")
	}
	if compareNodeVersions("25.0.0-rc.10", "25.0.0-rc.2") <= 0 {
		t.Fatal("numeric prerelease identifiers should compare numerically")
	}
	names := []string{"v22.14.0", "v9.11.2", "v24.16.0", "v20.11.0", "current", "v24.0.0-rc.1"}
	sortNamesByVersionDesc(names)
	want := []string{"v24.16.0", "v24.0.0-rc.1", "v22.14.0", "v20.11.0", "v9.11.2", "current"}
	for i := range want {
		if names[i] != want[i] {
			t.Fatalf("sorted names = %v, want %v", names, want)
		}
	}
}

func TestParseShasums(t *testing.T) {
	h1 := strings.Repeat("a", 64)
	h2 := strings.Repeat("B", 64)
	h3 := strings.Repeat("c", 64)
	content := strings.Join([]string{
		"# comment",
		"",
		h1 + "  node-v24.16.0-win-x64.zip",
		h2 + " *node-v24.16.0-linux-x64.tar.gz",
		"short  node-short.zip",
		strings.Repeat("z", 64) + "  node-bad.zip",
		h3 + "\tnode-v24.16.0-darwin-arm64.tar.gz",
	}, "\n")
	sums := parseShasums(content)
	if len(sums) != 3 {
		t.Fatalf("parsed %d checksums, want 3: %v", len(sums), sums)
	}
	if sums["node-v24.16.0-win-x64.zip"] != h1 {
		t.Errorf("win checksum = %q", sums["node-v24.16.0-win-x64.zip"])
	}
	if sums["node-v24.16.0-linux-x64.tar.gz"] != strings.ToLower(h2) {
		t.Errorf("linux checksum = %q, want %q", sums["node-v24.16.0-linux-x64.tar.gz"], strings.ToLower(h2))
	}
	if sums["node-v24.16.0-darwin-arm64.tar.gz"] != h3 {
		t.Errorf("darwin checksum = %q", sums["node-v24.16.0-darwin-arm64.tar.gz"])
	}
	if _, ok := sums["node-bad.zip"]; ok {
		t.Error("invalid hex line should have been ignored")
	}
	got, err := shasumsForFile(content, "node-v24.16.0-win-x64.zip")
	if err != nil || got != h1 {
		t.Fatalf("shasumsForFile = (%q, %v)", got, err)
	}
	if _, err := shasumsForFile(content, "missing.zip"); err == nil {
		t.Fatal("expected error for missing filename")
	}
}

func TestListVersionsHTTP(t *testing.T) {
	var requestedPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestedPath = r.URL.Path
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(sampleIndexJSON))
	}))
	defer srv.Close()

	rt, _ := newTestRuntime(t, &fakeExecutor{})
	rt.HTTP = srv.Client()
	p := newWithBase(srv.URL + "/dist/")
	options, err := p.ListVersions(context.Background(), rt)
	if err != nil {
		t.Fatalf("ListVersions: %v", err)
	}
	if requestedPath != "/dist/index.json" {
		t.Errorf("requested path = %q", requestedPath)
	}
	wantVersions := []string{"25.2.0", "24.16.0", "22.14.0", "20.11.0"}
	wantLTS := []bool{false, true, true, true}
	wantDates := []string{"2025-11-12", "2025-05-20", "2025-02-11", "2024-01-09"}
	if len(options) != len(wantVersions) {
		t.Fatalf("got %d options, want %d", len(options), len(wantVersions))
	}
	for i, want := range wantVersions {
		if options[i].Version != want {
			t.Errorf("options[%d].Version = %q, want %q", i, options[i].Version, want)
		}
		if options[i].LTS != wantLTS[i] {
			t.Errorf("options[%d].LTS = %v, want %v", i, options[i].LTS, wantLTS[i])
		}
		if options[i].ReleaseDate != wantDates[i] {
			t.Errorf("options[%d].ReleaseDate = %q, want %q", i, options[i].ReleaseDate, wantDates[i])
		}
		if options[i].Latest != (i == 0) {
			t.Errorf("options[%d].Latest = %v, want %v", i, options[i].Latest, i == 0)
		}
	}
}

func TestListVersionsHTTPError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	defer srv.Close()

	rt, _ := newTestRuntime(t, &fakeExecutor{})
	rt.HTTP = srv.Client()
	p := newWithBase(srv.URL)
	if _, err := p.ListVersions(context.Background(), rt); err == nil {
		t.Fatal("expected error for HTTP 500")
	}
}

func TestResolveVersion(t *testing.T) {
	options, err := parseVersionIndex([]byte(sampleIndexJSON))
	if err != nil {
		t.Fatalf("parseVersionIndex: %v", err)
	}
	cases := []struct {
		input string
		want  string
	}{
		{"", "24.16.0"},
		{"lts", "24.16.0"},
		{"LTS", "24.16.0"},
		{"latest", "25.2.0"},
		{"24.16.0", "24.16.0"},
		{"v24.16.0", "24.16.0"},
		{"22", "22.14.0"},
		{"v22", "22.14.0"},
		{"24", "24.16.0"},
		{"24.16", "24.16.0"},
		{"25.2", "25.2.0"},
		{"20.11.0", "20.11.0"},
	}
	for _, tc := range cases {
		opt, err := resolveVersion(tc.input, options)
		if err != nil {
			t.Errorf("resolveVersion(%q): unexpected error: %v", tc.input, err)
			continue
		}
		if opt.Version != tc.want {
			t.Errorf("resolveVersion(%q) = %q, want %q", tc.input, opt.Version, tc.want)
		}
	}

	badInputs := []string{"21", "99.0.0", "24; rm -rf /", "latest;echo", "../22", "22 14", "v", "24.16.7", "bad version"}
	for _, input := range badInputs {
		if opt, err := resolveVersion(input, options); err == nil {
			t.Errorf("resolveVersion(%q) unexpectedly resolved to %q", input, opt.Version)
		}
	}

	empty, err := parseVersionIndex([]byte(`[]`))
	if err != nil {
		t.Fatalf("parse empty: %v", err)
	}
	if _, err := resolveVersion("", empty); err == nil {
		t.Error("empty list should not resolve lts")
	}
	if _, err := resolveVersion("latest", empty); err == nil {
		t.Error("empty list should not resolve latest")
	}
}

func TestResolveVersionPrereleaseAndNoLatestFlag(t *testing.T) {
	options, err := parseVersionIndex([]byte(`[
		{"version":"v25.0.0-rc.1","date":"2025-10-01","lts":false},
		{"version":"v24.16.0","date":"2025-05-20","lts":"Krypton"}
	]`))
	if err != nil {
		t.Fatalf("parseVersionIndex: %v", err)
	}
	if options[0].Version != "25.0.0-rc.1" || !options[0].Latest {
		t.Fatalf("expected prerelease first latest, got %+v", options)
	}
	if opt, err := resolveVersion("25.0.0-rc.1", options); err != nil || opt.Version != "25.0.0-rc.1" {
		t.Errorf("exact prerelease resolve = (%+v, %v)", opt, err)
	}
	if opt, err := resolveVersion("25.0.0-rc", options); err != nil || opt.Version != "25.0.0-rc.1" {
		t.Errorf("prefix prerelease resolve = (%+v, %v)", opt, err)
	}
	if opt, err := resolveVersion("24", options); err != nil || opt.Version != "24.16.0" {
		t.Errorf("prefix 24 resolve = (%+v, %v)", opt, err)
	}
}
