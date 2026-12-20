package fetch

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ulikunitz/xz"
)

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func TestDownloadFileSHA512(t *testing.T) {
	ctx := context.Background()
	payload := []byte(strings.Repeat("maven-archive-", 2048))
	sum := sha512.Sum512(payload)
	expected := hex.EncodeToString(sum[:])
	hits := 0
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		_, _ = w.Write(payload)
	}))
	defer ts.Close()
	dest := filepath.Join(t.TempDir(), "maven.zip")
	if err := DownloadFile(ctx, ts.Client(), ts.URL, dest, DownloadOptions{ExpectedSHA512: strings.ToUpper(expected)}); err != nil {
		t.Fatalf("DownloadFile SHA-512: %v", err)
	}
	if hits != 1 {
		t.Fatalf("hits = %d, want 1", hits)
	}
	if err := DownloadFile(ctx, ts.Client(), ts.URL, dest, DownloadOptions{ExpectedSHA512: expected}); err != nil {
		t.Fatalf("cached download: %v", err)
	}
	if hits != 1 {
		t.Fatalf("valid cached file should skip download, hits = %d", hits)
	}
	if _, err := SHA512File(dest); err != nil {
		t.Fatalf("SHA512File: %v", err)
	}
	other := strings.Repeat("0", 128)
	if err := DownloadFile(ctx, ts.Client(), ts.URL, filepath.Join(t.TempDir(), "bad.zip"), DownloadOptions{ExpectedSHA512: other}); err == nil || !strings.Contains(err.Error(), "SHA-512") {
		t.Fatalf("expected SHA-512 mismatch error, got %v", err)
	}
}

func TestGetBytesAndJSON(t *testing.T) {
	ctx := context.Background()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ok":
			if r.Header.Get("User-Agent") == "" {
				t.Errorf("missing user agent")
			}
			_, _ = w.Write([]byte(`{"name":"lambda","n":3}`))
		case "/big":
			_, _ = w.Write(bytes.Repeat([]byte("x"), 2048))
		case "/missing":
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer ts.Close()

	data, err := GetBytes(ctx, ts.Client(), ts.URL+"/ok", 1024)
	if err != nil || string(data) != `{"name":"lambda","n":3}` {
		t.Fatalf("GetBytes = %q, %v", data, err)
	}
	var out struct {
		Name string `json:"name"`
		N    int    `json:"n"`
	}
	if err := GetJSON(ctx, ts.Client(), ts.URL+"/ok", 1024, &out); err != nil || out.Name != "lambda" || out.N != 3 {
		t.Fatalf("GetJSON = %+v, %v", out, err)
	}
	if _, err := GetBytes(ctx, ts.Client(), ts.URL+"/big", 1024); err == nil || !strings.Contains(err.Error(), "超过限制") {
		t.Fatalf("expected size limit error, got %v", err)
	}
	var statusErr *HTTPStatusError
	if _, err := GetBytes(ctx, ts.Client(), ts.URL+"/missing", 1024); !errors.As(err, &statusErr) || statusErr.StatusCode != 404 {
		t.Fatalf("expected HTTP 404 error, got %v", err)
	}
	if err := GetJSON(ctx, ts.Client(), ts.URL+"/ok", 1024, &out); err != nil {
		t.Fatalf("second JSON: %v", err)
	}
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("not-json"))
	}))
	defer bad.Close()
	if err := GetJSON(ctx, bad.Client(), bad.URL, 1024, &out); err == nil || !strings.Contains(err.Error(), "解析 JSON") {
		t.Fatalf("expected JSON parse error, got %v", err)
	}
}

func TestGetBytesRetriesTransientFailures(t *testing.T) {
	oldBase, oldMax := retryBaseDelay, retryMaxDelay
	retryBaseDelay = time.Millisecond
	retryMaxDelay = 2 * time.Millisecond
	defer func() {
		retryBaseDelay, retryMaxDelay = oldBase, oldMax
	}()

	hits := 0
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		if hits <= 2 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		_, _ = w.Write([]byte("ok"))
	}))
	defer ts.Close()
	data, err := GetBytes(context.Background(), ts.Client(), ts.URL, 1024)
	if err != nil || string(data) != "ok" {
		t.Fatalf("GetBytes retry = %q, %v", data, err)
	}
	if hits != 3 {
		t.Fatalf("hits = %d, want 3", hits)
	}

	hits = 0
	alwaysFail := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer alwaysFail.Close()
	if _, err := GetBytes(context.Background(), alwaysFail.Client(), alwaysFail.URL, 1024); err == nil || !strings.Contains(err.Error(), "502") {
		t.Fatalf("expected HTTP 502 error, got %v", err)
	}
	if hits != maxRetries+1 {
		t.Fatalf("hits after retries = %d, want %d", hits, maxRetries+1)
	}

	hits = 0
	notFound := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		w.WriteHeader(http.StatusNotFound)
	}))
	defer notFound.Close()
	if _, err := GetBytes(context.Background(), notFound.Client(), notFound.URL, 1024); err == nil {
		t.Fatal("expected HTTP 404 error")
	}
	if hits != 1 {
		t.Fatalf("404 should not be retried, hits = %d", hits)
	}
}

func TestDownloadFileRetriesTransientHTTPError(t *testing.T) {
	oldBase, oldMax := retryBaseDelay, retryMaxDelay
	retryBaseDelay = time.Millisecond
	retryMaxDelay = 2 * time.Millisecond
	defer func() {
		retryBaseDelay, retryMaxDelay = oldBase, oldMax
	}()

	payload := []byte(strings.Repeat("retry-", 512))
	sum := sha256Hex(payload)
	hits := 0
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		if hits == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		_, _ = w.Write(payload)
	}))
	defer ts.Close()
	dest := filepath.Join(t.TempDir(), "artifact.bin")
	if err := DownloadFile(context.Background(), ts.Client(), ts.URL, dest, DownloadOptions{ExpectedSHA256: sum}); err != nil {
		t.Fatalf("DownloadFile retry: %v", err)
	}
	if hits != 2 {
		t.Fatalf("hits = %d, want 2", hits)
	}
	got, err := os.ReadFile(dest)
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("downloaded content mismatch: %q, %v", got, err)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func fakeHTTPResponse(code int, body string) *http.Response {
	return &http.Response{
		StatusCode: code,
		Status:     fmt.Sprintf("%d %s", code, http.StatusText(code)),
		Header:     make(http.Header),
		Body:       io.NopCloser(strings.NewReader(body)),
	}
}

func resetGitHubProxyState(t *testing.T) {
	t.Helper()
	githubProxyMu.Lock()
	githubProxyUntil = time.Time{}
	githubProxyMu.Unlock()
	t.Cleanup(func() {
		githubProxyMu.Lock()
		githubProxyUntil = time.Time{}
		githubProxyMu.Unlock()
	})
}

func TestRequestCandidatesUsesGitHubProxyWithCooldown(t *testing.T) {
	resetGitHubProxyState(t)
	t.Setenv("LAMBDA_GITHUB_PROXY", "https://proxy.test/")

	got := requestCandidates("https://api.github.com/repos/a/b/tags")
	want := []string{
		"https://api.github.com/repos/a/b/tags",
		"https://proxy.test/https://api.github.com/repos/a/b/tags",
	}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("candidates = %v, want %v", got, want)
	}
	if other := requestCandidates("https://nodejs.org/dist/index.json"); len(other) != 1 || other[0] != "https://nodejs.org/dist/index.json" {
		t.Fatalf("non-GitHub candidates = %v", other)
	}

	markGitHubDirectFailure()
	got = requestCandidates("https://github.com/cli/cli/releases/download/v1/tool.zip")
	want = []string{
		"https://proxy.test/https://github.com/cli/cli/releases/download/v1/tool.zip",
		"https://github.com/cli/cli/releases/download/v1/tool.zip",
	}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("degraded candidates = %v, want %v", got, want)
	}

	t.Setenv("LAMBDA_GITHUB_PROXY", "off")
	if got := requestCandidates("https://api.github.com/repos/a/b/tags"); len(got) != 1 || got[0] != "https://api.github.com/repos/a/b/tags" {
		t.Fatalf("disabled proxy candidates = %v", got)
	}
}

func TestGetBytesFallsBackToGitHubProxy(t *testing.T) {
	oldBase, oldMax := retryBaseDelay, retryMaxDelay
	retryBaseDelay = time.Millisecond
	retryMaxDelay = 2 * time.Millisecond
	defer func() {
		retryBaseDelay, retryMaxDelay = oldBase, oldMax
	}()
	resetGitHubProxyState(t)
	t.Setenv("LAMBDA_GITHUB_PROXY", "https://proxy.test")

	var directHits, proxyHits int
	client := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch req.URL.Host {
		case "api.github.com":
			directHits++
			return fakeHTTPResponse(http.StatusForbidden, ""), nil
		case "proxy.test":
			proxyHits++
			if !strings.Contains(req.URL.Path, "https://api.github.com/") {
				t.Errorf("proxy path = %q", req.URL.Path)
			}
			return fakeHTTPResponse(http.StatusOK, `{"ok":true}`), nil
		default:
			return nil, fmt.Errorf("unexpected host %s", req.URL.Host)
		}
	})}

	data, err := GetBytes(context.Background(), client, "https://api.github.com/repos/a/b/tags?per_page=1", 1024)
	if err != nil || string(data) != `{"ok":true}` {
		t.Fatalf("GetBytes via proxy = %q, %v", data, err)
	}
	if directHits != 1 || proxyHits != 1 {
		t.Fatalf("hits direct=%d proxy=%d, want 1/1", directHits, proxyHits)
	}

	// Within the cooldown subsequent GitHub requests use the proxy directly.
	if _, err := GetBytes(context.Background(), client, "https://api.github.com/repos/a/b/releases", 1024); err != nil {
		t.Fatalf("second GetBytes via proxy: %v", err)
	}
	if directHits != 1 || proxyHits != 2 {
		t.Fatalf("hits after degraded request direct=%d proxy=%d, want 1/2", directHits, proxyHits)
	}

	// A successful direct request after the cooldown clears degradation.
	resetGitHubProxyState(t)
	directHits, proxyHits = 0, 0
	directOK := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.URL.Host != "api.github.com" {
			return nil, fmt.Errorf("unexpected host %s", req.URL.Host)
		}
		directHits++
		return fakeHTTPResponse(http.StatusOK, "direct"), nil
	})}
	if data, err := GetBytes(context.Background(), directOK, "https://api.github.com/repos/a/b/tags", 1024); err != nil || string(data) != "direct" {
		t.Fatalf("direct GetBytes = %q, %v", data, err)
	}
	if proxyHits != 0 {
		t.Fatalf("proxy hits = %d, want 0", proxyHits)
	}
}

func TestDownloadFileFallsBackToGitHubProxy(t *testing.T) {
	oldBase, oldMax := retryBaseDelay, retryMaxDelay
	retryBaseDelay = time.Millisecond
	retryMaxDelay = 2 * time.Millisecond
	defer func() {
		retryBaseDelay, retryMaxDelay = oldBase, oldMax
	}()
	resetGitHubProxyState(t)
	t.Setenv("LAMBDA_GITHUB_PROXY", "https://proxy.test")

	payload := []byte(strings.Repeat("github-asset-", 256))
	sum := sha256Hex(payload)
	var directHits, proxyHits int
	client := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch req.URL.Host {
		case "github.com":
			directHits++
			return nil, fmt.Errorf("dial tcp: connection blocked")
		case "proxy.test":
			proxyHits++
			if !strings.Contains(req.URL.Path, "https://github.com/cli/cli/") {
				t.Errorf("proxy path = %q", req.URL.Path)
			}
			return fakeHTTPResponse(http.StatusOK, string(payload)), nil
		default:
			return nil, fmt.Errorf("unexpected host %s", req.URL.Host)
		}
	})}
	dest := filepath.Join(t.TempDir(), "tool.zip")
	rawURL := "https://github.com/cli/cli/releases/download/v1.0.0/tool.zip"
	if err := DownloadFile(context.Background(), client, rawURL, dest, DownloadOptions{ExpectedSHA256: sum}); err != nil {
		t.Fatalf("DownloadFile via proxy: %v", err)
	}
	if directHits != 1 || proxyHits != 1 {
		t.Fatalf("hits direct=%d proxy=%d, want 1/1", directHits, proxyHits)
	}
	got, err := os.ReadFile(dest)
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("downloaded content mismatch: %d bytes, %v", len(got), err)
	}
}

func TestDownloadFileChecksumOverwriteAndSkip(t *testing.T) {
	ctx := context.Background()
	payload := []byte(strings.Repeat("lambda-download-", 4096))
	sum := sha256Hex(payload)
	hits := 0
	failNext := false
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		if failNext {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		_, _ = w.Write(payload)
	}))
	defer ts.Close()
	dest := filepath.Join(t.TempDir(), "downloads", "artifact.bin")

	var lastDone, lastTotal int64
	calls := 0
	err := DownloadFile(ctx, ts.Client(), ts.URL+"/artifact", dest, DownloadOptions{
		ExpectedSHA256: strings.ToUpper(sum),
		Progress: func(done, total int64) {
			calls++
			lastDone, lastTotal = done, total
		},
	})
	if err != nil {
		t.Fatalf("DownloadFile: %v", err)
	}
	got, _ := os.ReadFile(dest)
	if !bytes.Equal(got, payload) {
		t.Fatalf("downloaded content mismatch")
	}
	if calls == 0 || lastDone != int64(len(payload)) || lastTotal != int64(len(payload)) {
		t.Fatalf("progress calls=%d last=%d/%d", calls, lastDone, lastTotal)
	}
	if hits != 1 {
		t.Fatalf("expected 1 HTTP hit, got %d", hits)
	}
	// Second call skips the network when the cached file matches.
	skipped := false
	if err := DownloadFile(ctx, ts.Client(), ts.URL+"/artifact", dest, DownloadOptions{
		ExpectedSHA256: sum,
		Progress:       func(done, total int64) { skipped = done == int64(len(payload)) && total == int64(len(payload)) },
	}); err != nil || hits != 1 || !skipped {
		t.Fatalf("skip download failed: err=%v hits=%d skipped=%v", err, hits, skipped)
	}
	// A corrupted cached file is re-downloaded and replaced.
	if err := os.WriteFile(dest, []byte("corrupt"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := DownloadFile(ctx, ts.Client(), ts.URL+"/artifact", dest, DownloadOptions{ExpectedSHA256: sum}); err != nil {
		t.Fatalf("replace corrupted cache: %v", err)
	}
	if got, _ := os.ReadFile(dest); !bytes.Equal(got, payload) {
		t.Fatalf("corrupted cache was not replaced")
	}
	// Checksum mismatch must fail and not leave a destination or temp file.
	dest2 := filepath.Join(t.TempDir(), "bad.bin")
	if err := DownloadFile(ctx, ts.Client(), ts.URL+"/artifact", dest2, DownloadOptions{ExpectedSHA256: strings.Repeat("0", 64)}); err == nil || !strings.Contains(err.Error(), "SHA-256") {
		t.Fatalf("expected checksum error, got %v", err)
	}
	if _, err := os.Stat(dest2); !os.IsNotExist(err) {
		t.Fatalf("failed download left destination behind: %v", err)
	}
	entries, _ := os.ReadDir(filepath.Dir(dest2))
	if len(entries) != 0 {
		t.Fatalf("failed download left temp files: %v", entries)
	}
	// HTTP errors propagate and leave no destination.
	failNext = true
	dest3 := filepath.Join(t.TempDir(), "http-error.bin")
	if err := DownloadFile(ctx, ts.Client(), ts.URL+"/artifact", dest3, DownloadOptions{}); err == nil || !strings.Contains(err.Error(), "502") {
		t.Fatalf("expected HTTP error, got %v", err)
	}
	if _, err := os.Stat(dest3); !os.IsNotExist(err) {
		t.Fatalf("HTTP error left destination behind: %v", err)
	}
	// Expected size mismatch is rejected.
	failNext = false
	dest4 := filepath.Join(t.TempDir(), "size.bin")
	if err := DownloadFile(ctx, ts.Client(), ts.URL+"/artifact", dest4, DownloadOptions{ExpectedSize: int64(len(payload)) + 5}); err == nil {
		t.Fatalf("expected size mismatch error")
	}
}

func makeZip(t *testing.T, files map[string]string, symlinks map[string]string) string {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, content := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = w.Write([]byte(content))
	}
	for name, target := range symlinks {
		h := &zip.FileHeader{Name: name}
		h.SetMode(os.ModeSymlink | 0o777)
		w, err := zw.CreateHeader(h)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = w.Write([]byte(target))
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "archive.zip")
	if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func makeTarGz(t *testing.T, files map[string]string, symlinks map[string]string, dirs []string) string {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, d := range dirs {
		if err := tw.WriteHeader(&tar.Header{Name: d, Typeflag: tar.TypeDir, Mode: 0o755}); err != nil {
			t.Fatal(err)
		}
	}
	for name, content := range files {
		if err := tw.WriteHeader(&tar.Header{Name: name, Typeflag: tar.TypeReg, Mode: 0o644, Size: int64(len(content))}); err != nil {
			t.Fatal(err)
		}
		_, _ = tw.Write([]byte(content))
	}
	for name, target := range symlinks {
		if err := tw.WriteHeader(&tar.Header{Name: name, Typeflag: tar.TypeSymlink, Linkname: target, Mode: 0o777}); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "archive.tar.gz")
	if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestExtractArchiveZipAndTar(t *testing.T) {
	ctx := context.Background()
	// Zip with strip=1 and a safe internal symlink.
	zipPath := makeZip(t, map[string]string{
		"root/bin/tool.txt":        "tool",
		"root/share/data/file.txt": "data",
		"README.md":                "top",
	}, map[string]string{
		"root/bin/link.txt": "tool.txt",
	})
	dest := filepath.Join(t.TempDir(), "zip-out")
	if err := ExtractArchive(ctx, zipPath, dest, 1, nil); err != nil {
		t.Fatalf("extract zip: %v", err)
	}
	if got, _ := os.ReadFile(filepath.Join(dest, "bin", "tool.txt")); string(got) != "tool" {
		t.Fatalf("zip tool content = %q", got)
	}
	if got, _ := os.ReadFile(filepath.Join(dest, "share", "data", "file.txt")); string(got) != "data" {
		t.Fatalf("zip data content = %q", got)
	}
	if _, err := os.Stat(filepath.Join(dest, "README.md")); !os.IsNotExist(err) {
		t.Fatalf("strip=1 should drop top-level README (err=%v)", err)
	}
	// Non-empty destination is rejected.
	if err := ExtractArchive(ctx, zipPath, dest, 0, nil); err == nil || !strings.Contains(err.Error(), "非空") {
		t.Fatalf("expected non-empty dest error, got %v", err)
	}

	// Tar.gz with directories, files and a safe relative symlink.
	tarPath := makeTarGz(t, map[string]string{
		"pkg/README": "hello",
		"pkg/sub/x":  "x",
	}, map[string]string{
		"pkg/sub/up": "../README",
	}, []string{"pkg/", "pkg/sub/"})
	destTar := filepath.Join(t.TempDir(), "tar-out")
	if err := ExtractArchive(ctx, tarPath, destTar, 1, nil); err != nil {
		t.Fatalf("extract tar.gz: %v", err)
	}
	if got, _ := os.ReadFile(filepath.Join(destTar, "README")); string(got) != "hello" {
		t.Fatalf("tar README = %q", got)
	}
	if got, _ := os.ReadFile(filepath.Join(destTar, "sub", "up")); string(got) != "hello" {
		t.Fatalf("tar symlink did not resolve within archive: %q", got)
	}
	// Unsupported extension.
	badExt := filepath.Join(t.TempDir(), "file.rar")
	_ = os.WriteFile(badExt, []byte("x"), 0o644)
	if err := ExtractArchive(ctx, badExt, filepath.Join(t.TempDir(), "out"), 0, nil); err == nil || !strings.Contains(err.Error(), "不支持") {
		t.Fatalf("expected unsupported format error, got %v", err)
	}
	if err := ExtractArchive(ctx, tarPath, filepath.Join(t.TempDir(), "out2"), -1, nil); err == nil {
		t.Fatalf("expected negative strip error")
	}
}

func makeTarXz(t *testing.T, files map[string]string) string {
	t.Helper()
	var buf bytes.Buffer
	xw, err := xz.NewWriter(&buf)
	if err != nil {
		t.Fatal(err)
	}
	tw := tar.NewWriter(xw)
	for name, content := range files {
		if err := tw.WriteHeader(&tar.Header{Name: name, Typeflag: tar.TypeReg, Mode: 0o644, Size: int64(len(content))}); err != nil {
			t.Fatal(err)
		}
		_, _ = tw.Write([]byte(content))
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := xw.Close(); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "archive.tar.xz")
	if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestExtractArchiveTarXz(t *testing.T) {
	ctx := context.Background()
	path := makeTarXz(t, map[string]string{
		"flutter/bin/flutter":     "stub-flutter",
		"flutter/bin/cache/a.txt": "data",
	})
	dest := filepath.Join(t.TempDir(), "out")
	if err := ExtractArchive(ctx, path, dest, 1, nil); err != nil {
		t.Fatalf("extract tar.xz: %v", err)
	}
	if got, _ := os.ReadFile(filepath.Join(dest, "bin", "flutter")); string(got) != "stub-flutter" {
		t.Fatalf("flutter stub = %q", got)
	}
	if got, _ := os.ReadFile(filepath.Join(dest, "bin", "cache", "a.txt")); string(got) != "data" {
		t.Fatalf("cache data = %q", got)
	}
}

func TestExtractArchiveRejectsTraversalAndEscapingLinks(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name string
		path string
	}{
		{"zip traversal", makeZip(t, map[string]string{"root/../../evil.txt": "evil", "root/ok.txt": "ok"}, nil)},
		{"zip absolute", makeZip(t, map[string]string{"/abs/evil.txt": "evil"}, nil)},
		{"zip symlink escape", makeZip(t, map[string]string{"root/ok.txt": "ok"}, map[string]string{"root/link": "../../outside"})},
		{"zip symlink absolute", makeZip(t, map[string]string{"root/ok.txt": "ok"}, map[string]string{"root/link": "/etc/passwd"})},
		{"tar traversal", makeTarGz(t, map[string]string{"root/../../evil.txt": "evil"}, nil, nil)},
		{"tar symlink escape", makeTarGz(t, map[string]string{"root/ok.txt": "ok"}, map[string]string{"root/link": "../../outside"}, nil)},
	}
	for i, tc := range cases {
		dest := filepath.Join(t.TempDir(), "out")
		err := ExtractArchive(ctx, tc.path, dest, 0, nil)
		if err == nil {
			t.Fatalf("%s: expected error, got nil", tc.name)
		}
		// Nothing should be written outside dest.
		parent := filepath.Dir(dest)
		if _, statErr := os.Stat(filepath.Join(parent, "evil.txt")); statErr == nil {
			t.Fatalf("%s: evil file escaped to %s", tc.name, filepath.Join(parent, "evil.txt"))
		}
		_ = i
	}
}
