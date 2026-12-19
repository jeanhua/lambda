package java

import (
	"context"
	"net/http"
	"strings"
	"testing"
)

func TestListVersionsFromAdoptium(t *testing.T) {
	srv := newAdoptiumServer(t)
	srv.setReleaseNames(
		"jdk-25.0.1+8",
		"jdk-26.0.1+2",
		"jdk-21.0.5+11",
		"jdk-17.0.13+11",
		"jdk-8.0.432+6",
	)
	p := &Provider{BaseURL: srv.URL() + "/"}
	fake := newFakeExecutor()
	rt, _, _ := newTestRuntime(t, fake)
	rt.GOOS = "linux"
	rt.GOARCH = "amd64"
	rt.HTTP = srv.srv.Client()

	options, err := p.ListVersions(context.Background(), rt)
	if err != nil {
		t.Fatalf("ListVersions error: %v", err)
	}
	wantVersions := []string{"25.0.1+8", "26.0.1+2", "21.0.5+11", "17.0.13+11", "8.0.432+6"}
	if len(options) != len(wantVersions) {
		t.Fatalf("len(options) = %d, want %d", len(options), len(wantVersions))
	}
	for i, want := range wantVersions {
		if options[i].Version != want {
			t.Errorf("options[%d].Version = %q, want %q", i, options[i].Version, want)
		}
		if options[i].Latest != (i == 0) {
			t.Errorf("options[%d].Latest = %v, want %v", i, options[i].Latest, i == 0)
		}
		if options[i].Label == "" || !strings.Contains(options[i].Label, want) {
			t.Errorf("options[%d].Label = %q, want it to mention %q", i, options[i].Label, want)
		}
	}
	wantLTS := []bool{true, false, true, true, true}
	for i, want := range wantLTS {
		if options[i].LTS != want {
			t.Errorf("options[%d].LTS = %v, want %v", i, options[i].LTS, want)
		}
	}

	reqs := srv.requestsWithPathSuffix("/v3/info/release_names")
	if len(reqs) != 1 {
		t.Fatalf("release_names requests = %d, want 1", len(reqs))
	}
	q := reqs[0].Query
	wantQuery := map[string]string{
		"architecture": "x64",
		"heap_size":    "normal",
		"image_type":   "jdk",
		"jvm_impl":     "hotspot",
		"os":           "linux",
		"page":         "0",
		"page_size":    "60",
		"project":      "jdk",
		"release_type": "ga",
		"semver":       "true",
		"sort_order":   "DESC",
		"vendor":       "eclipse",
	}
	for k, want := range wantQuery {
		if got := q.Get(k); got != want {
			t.Errorf("query %s = %q, want %q", k, got, want)
		}
	}
}

func TestListVersionsPlatformParameters(t *testing.T) {
	cases := []struct {
		name  string
		goos  string
		arch  string
		osVal string
		aVal  string
	}{
		{"windows amd64", "windows", "amd64", "windows", "x64"},
		{"darwin arm64", "darwin", "arm64", "mac", "aarch64"},
		{"linux 386", "linux", "386", "linux", "x86"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := newAdoptiumServer(t)
			srv.setReleaseNames("jdk-21.0.5+11")
			p := &Provider{BaseURL: srv.URL()}
			rt, _, _ := newTestRuntime(t, newFakeExecutor())
			rt.GOOS = tc.goos
			rt.GOARCH = tc.arch
			rt.HTTP = srv.srv.Client()
			options, err := p.ListVersions(context.Background(), rt)
			if err != nil {
				t.Fatalf("ListVersions error: %v", err)
			}
			if len(options) != 1 || options[0].Version != "21.0.5+11" {
				t.Fatalf("options = %+v", options)
			}
			q := srv.requestsWithPathSuffix("/v3/info/release_names")[0].Query
			if q.Get("os") != tc.osVal || q.Get("architecture") != tc.aVal {
				t.Errorf("os=%q arch=%q, want %q %q", q.Get("os"), q.Get("architecture"), tc.osVal, tc.aVal)
			}
		})
	}
}

func TestListVersionsErrors(t *testing.T) {
	t.Run("non-200", func(t *testing.T) {
		srv := newAdoptiumServer(t)
		srv.setReleaseNamesRaw(http.StatusServiceUnavailable, `{"error":"down"}`)
		p := &Provider{BaseURL: srv.URL()}
		rt, _, _ := newTestRuntime(t, newFakeExecutor())
		rt.HTTP = srv.srv.Client()
		_, err := p.ListVersions(context.Background(), rt)
		if err == nil {
			t.Fatal("expected error for non-200 response")
		}
		if !strings.Contains(err.Error(), "获取 Adoptium 版本列表失败") || !strings.Contains(err.Error(), "503") {
			t.Errorf("error = %v, want descriptive 503 message", err)
		}
	})

	t.Run("invalid JSON", func(t *testing.T) {
		srv := newAdoptiumServer(t)
		srv.setReleaseNamesRaw(http.StatusOK, `{"release_names": [`)
		p := &Provider{BaseURL: srv.URL()}
		rt, _, _ := newTestRuntime(t, newFakeExecutor())
		rt.HTTP = srv.srv.Client()
		_, err := p.ListVersions(context.Background(), rt)
		if err == nil {
			t.Fatal("expected error for invalid JSON")
		}
		if !strings.Contains(err.Error(), "解析 Adoptium 版本列表失败") {
			t.Errorf("error = %v, want JSON parse message", err)
		}
	})

	t.Run("empty list", func(t *testing.T) {
		srv := newAdoptiumServer(t)
		srv.setReleaseNames()
		p := &Provider{BaseURL: srv.URL()}
		rt, _, _ := newTestRuntime(t, newFakeExecutor())
		rt.HTTP = srv.srv.Client()
		options, err := p.ListVersions(context.Background(), rt)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if options == nil || len(options) != 0 {
			t.Errorf("options = %#v, want empty non-nil slice", options)
		}
	})

	t.Run("cancelled context", func(t *testing.T) {
		srv := newAdoptiumServer(t)
		srv.setReleaseNames("jdk-21.0.5+11")
		p := &Provider{BaseURL: srv.URL()}
		rt, _, _ := newTestRuntime(t, newFakeExecutor())
		rt.HTTP = srv.srv.Client()
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if _, err := p.ListVersions(ctx, rt); err == nil {
			t.Fatal("expected error for cancelled context")
		}
	})
}

func TestListVersionsAcceptsReleasesField(t *testing.T) {
	srv := newAdoptiumServer(t)
	srv.setReleaseNamesRaw(http.StatusOK, `{"releases":["jdk-27.0.1.1+4","jdk-27.0.1.0.2+1","jdk-25.0.1+8","jdk-25.0.1+8","jdk-21.0.5+11"]}`)
	p := &Provider{BaseURL: srv.URL()}
	rt, _, _ := newTestRuntime(t, newFakeExecutor())
	rt.GOOS = "windows"
	rt.GOARCH = "amd64"
	rt.HTTP = srv.srv.Client()

	options, err := p.ListVersions(context.Background(), rt)
	if err != nil {
		t.Fatalf("ListVersions error: %v", err)
	}
	want := []string{"27.0.1.1+4", "27.0.1.0.2+1", "25.0.1+8", "21.0.5+11"}
	if len(options) != len(want) {
		t.Fatalf("options = %+v, want %v", options, want)
	}
	for i, version := range want {
		if options[i].Version != version {
			t.Errorf("options[%d].Version = %q, want %q", i, options[i].Version, version)
		}
		if options[i].Latest != (i == 0) {
			t.Errorf("options[%d].Latest = %v, want %v", i, options[i].Latest, i == 0)
		}
		if !strings.Contains(options[i].Label, version) {
			t.Errorf("options[%d].Label = %q, want it to mention %q", i, options[i].Label, version)
		}
	}
	wantLTS := []bool{false, false, true, true}
	for i, wantFlag := range wantLTS {
		if options[i].LTS != wantFlag {
			t.Errorf("options[%d].LTS = %v, want %v", i, options[i].LTS, wantFlag)
		}
	}
}

func TestReleaseNamesDeduplicatesAndNormalizes(t *testing.T) {
	srv := newAdoptiumServer(t)
	srv.setReleaseNames("jdk-21.0.5+11", "21.0.5+11", "jdk-17.0.13+11", "v21.0.4+7")
	p := &Provider{BaseURL: srv.URL()}
	rt, _, _ := newTestRuntime(t, newFakeExecutor())
	rt.HTTP = srv.srv.Client()
	options, err := p.ListVersions(context.Background(), rt)
	if err != nil {
		t.Fatalf("ListVersions error: %v", err)
	}
	want := []string{"21.0.5+11", "17.0.13+11", "21.0.4+7"}
	if len(options) != len(want) {
		t.Fatalf("options = %+v", options)
	}
	for i := range want {
		if options[i].Version != want[i] {
			t.Errorf("options[%d] = %q, want %q", i, options[i].Version, want[i])
		}
	}
	if !options[0].Latest || options[1].Latest || options[2].Latest {
		t.Errorf("Latest flags wrong: %+v", options)
	}
}
