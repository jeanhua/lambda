package java

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
)

var testNow = time.Date(2025, 3, 4, 5, 6, 7, 0, time.UTC)

type runFunc func(core.ExecRequest) (core.ExecResult, error)

// fakeExecutor is a deterministic core.Executor for tests. Run looks up a
// handler by exact command, then by basename and basename without extension.
type fakeExecutor struct {
	mu      sync.Mutex
	lookups map[string]string
	runs    map[string]runFunc
	calls   []core.ExecRequest
}

func newFakeExecutor() *fakeExecutor {
	return &fakeExecutor{
		lookups: map[string]string{},
		runs:    map[string]runFunc{},
	}
}

func (f *fakeExecutor) LookPath(file string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if path, ok := f.lookups[file]; ok {
		return path, nil
	}
	return "", fmt.Errorf("fake lookup: %s not found", file)
}

func (f *fakeExecutor) Run(ctx context.Context, req core.ExecRequest) (core.ExecResult, error) {
	f.mu.Lock()
	f.calls = append(f.calls, req)
	f.mu.Unlock()
	keys := []string{req.Command}
	base := filepath.Base(req.Command)
	if base != req.Command {
		keys = append(keys, base, strings.TrimSuffix(base, filepath.Ext(base)))
	}
	for _, key := range keys {
		if fn, ok := f.runs[key]; ok {
			return fn(req)
		}
	}
	return core.ExecResult{ExitCode: 1}, fmt.Errorf("fake executor: unexpected command %q %v", req.Command, req.Args)
}

func (f *fakeExecutor) setLookPath(name, path string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lookups[name] = path
}

func (f *fakeExecutor) setRun(key string, fn runFunc) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.runs[key] = fn
}

func (f *fakeExecutor) setResult(key string, res core.ExecResult) {
	f.setRun(key, func(core.ExecRequest) (core.ExecResult, error) {
		return res, nil
	})
}

func (f *fakeExecutor) setOutput(key, stdout, stderr string) {
	f.setResult(key, core.ExecResult{Stdout: stdout, Stderr: stderr})
}

func (f *fakeExecutor) callsSnapshot() []core.ExecRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]core.ExecRequest(nil), f.calls...)
}

func newTestRuntime(t *testing.T, fake *fakeExecutor) (*core.Runtime, core.Paths, string) {
	t.Helper()
	root := tempDir(t)
	paths := core.Paths{
		Home:          filepath.Join(root, "home"),
		ConfigDir:     filepath.Join(root, "config"),
		DataDir:       filepath.Join(root, "data"),
		CacheDir:      filepath.Join(root, "cache"),
		ManagedDir:    filepath.Join(root, "managed"),
		DownloadsDir:  filepath.Join(root, "downloads"),
		SnapshotsDir:  filepath.Join(root, "snapshots"),
		QuarantineDir: filepath.Join(root, "quarantine"),
		TasksDir:      filepath.Join(root, "tasks"),
		StateFile:     filepath.Join(root, "data", "state.json"),
		ConfigFile:    filepath.Join(root, "config", "config.json"),
		EnvFile:       filepath.Join(root, "config", "env.sh"),
	}
	rt := core.NewRuntime(paths, fake, nil, "test")
	rt.GOOS = "windows"
	rt.GOARCH = "amd64"
	rt.Now = func() time.Time { return testNow }
	rt.SetOverrides(map[string]string{
		"JAVA_HOME":    "",
		"ProgramFiles": filepath.Join(root, "empty-pf"),
		"PROGRAMFILES": filepath.Join(root, "empty-pf"),
		"ProgramW6432": filepath.Join(root, "empty-pf64"),
		"LOCALAPPDATA": filepath.Join(root, "empty-lad"),
		"LocalAppData": filepath.Join(root, "empty-lad"),
	})
	return rt, paths, root
}

func overrideEnv(rt *core.Runtime, extra map[string]string) {
	values := rt.Overrides()
	for k, v := range extra {
		values[k] = v
	}
	rt.SetOverrides(values)
}

// makeJDKHome creates a fake JDK directory containing bin/java(.exe) and
// returns the symlink-resolved home and executable path.
func makeJDKHome(t *testing.T, home, goos string) (resolvedHome, exe string) {
	t.Helper()
	exeRaw := filepath.Join(home, "bin", exeName(goos, "java"))
	if err := os.MkdirAll(filepath.Dir(exeRaw), 0o755); err != nil {
		t.Fatalf("mkdir jdk bin: %v", err)
	}
	if err := os.WriteFile(exeRaw, []byte("stub-java"), 0o644); err != nil {
		t.Fatalf("write java stub: %v", err)
	}
	resolved := resolveCanonicalPath(home)
	if resolved == "" {
		resolved = home
	}
	return resolved, javaExecutableFor(goos, resolved)
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func envValues(env []string, key string) []string {
	var out []string
	for _, kv := range env {
		k, v, ok := strings.Cut(kv, "=")
		if ok && strings.EqualFold(k, key) {
			out = append(out, v)
		}
	}
	return out
}

type captureReporter struct {
	mu       sync.Mutex
	progress []int
	messages []string
}

func (c *captureReporter) Progress(percent int, message string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.progress = append(c.progress, percent)
	c.messages = append(c.messages, message)
}

func (c *captureReporter) Log(string, string) {}

func (c *captureReporter) snapshot() ([]int, []string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]int(nil), c.progress...), append([]string(nil), c.messages...)
}

func testAdoptiumRelease(releaseName, semver string, pkg adoptiumPackage) adoptiumRelease {
	return adoptiumRelease{
		ReleaseName: releaseName,
		VersionData: adoptiumVersion{Semver: semver},
		Binaries: []adoptiumBinary{{
			OS:           "windows",
			Architecture: "x64",
			ImageType:    "jdk",
			Package:      pkg,
			Version:      adoptiumVersion{Semver: semver},
		}},
	}
}

func mustJSONValue(v any) []byte {
	data, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return data
}

func releaseNamesBody(names ...string) []byte {
	return mustJSONValue(map[string]any{"release_names": names})
}

type recordedRequest struct {
	Path  string
	Query url.Values
}

type adoptiumServer struct {
	t        *testing.T
	srv      *httptest.Server
	mu       sync.Mutex
	requests []recordedRequest
	archives map[string][]byte
	hits     map[string]int
	release  func() (int, []byte)
	assets   func(baseURL, major string) (int, []byte)
}

func newAdoptiumServer(t *testing.T) *adoptiumServer {
	t.Helper()
	s := &adoptiumServer{
		t:        t,
		archives: map[string][]byte{},
		hits:     map[string]int{},
	}
	s.srv = httptest.NewServer(s)
	t.Cleanup(s.srv.Close)
	return s
}

func (s *adoptiumServer) URL() string { return s.srv.URL }

func (s *adoptiumServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	s.requests = append(s.requests, recordedRequest{Path: r.URL.Path, Query: r.URL.Query()})
	releaseFn := s.release
	assetsFn := s.assets
	s.mu.Unlock()

	switch {
	case strings.HasSuffix(r.URL.Path, "/release_names"):
		if releaseFn == nil {
			http.Error(w, "unexpected release_names request", http.StatusNotFound)
			return
		}
		status, body := releaseFn()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write(body)
	case strings.Contains(r.URL.Path, "/v3/assets/feature_releases/"):
		if assetsFn == nil {
			http.Error(w, "unexpected assets request", http.StatusNotFound)
			return
		}
		parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
		major := ""
		if len(parts) >= 4 {
			major = parts[3]
		}
		status, body := assetsFn(s.srv.URL, major)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write(body)
	case strings.HasPrefix(r.URL.Path, "/files/"):
		name := strings.TrimPrefix(r.URL.Path, "/files/")
		s.mu.Lock()
		s.hits[name]++
		data, ok := s.archives[name]
		s.mu.Unlock()
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		_, _ = w.Write(data)
	default:
		http.NotFound(w, r)
	}
}

func (s *adoptiumServer) setReleaseNames(names ...string) {
	s.setReleaseNamesRaw(http.StatusOK, string(releaseNamesBody(names...)))
}

func (s *adoptiumServer) setReleaseNamesRaw(status int, body string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.release = func() (int, []byte) {
		return status, []byte(body)
	}
}

func (s *adoptiumServer) setAssetsFn(fn func(baseURL, major string) (int, []byte)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.assets = fn
}

func (s *adoptiumServer) setAssetsRaw(status int, body string) {
	s.setAssetsFn(func(string, string) (int, []byte) {
		return status, []byte(body)
	})
}

func (s *adoptiumServer) addArchive(name string, data []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.archives[name] = data
}

func (s *adoptiumServer) archiveHits(name string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.hits[name]
}

func (s *adoptiumServer) requestRecords() []recordedRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]recordedRequest(nil), s.requests...)
}

func (s *adoptiumServer) requestsWithPathSuffix(suffix string) []recordedRequest {
	var out []recordedRequest
	for _, req := range s.requestRecords() {
		if strings.HasSuffix(req.Path, suffix) {
			out = append(out, req)
		}
	}
	return out
}

func (s *adoptiumServer) assetRequest(major string) (recordedRequest, bool) {
	suffix := fmt.Sprintf("/v3/assets/feature_releases/%s/ga", major)
	for _, req := range s.requestRecords() {
		if strings.HasSuffix(req.Path, suffix) {
			return req, true
		}
	}
	return recordedRequest{}, false
}

func testJDKZip(t *testing.T, topDir string, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		w, err := zw.Create(topDir + "/" + name)
		if err != nil {
			t.Fatalf("zip create %s: %v", name, err)
		}
		if _, err := w.Write([]byte(files[name])); err != nil {
			t.Fatalf("zip write %s: %v", name, err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zip close: %v", err)
	}
	return buf.Bytes()
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func toolByID(tools []domain.Tool, id string) (domain.Tool, bool) {
	for _, tool := range tools {
		if tool.ID == id {
			return tool, true
		}
	}
	return domain.Tool{}, false
}

// tempDir returns a temporary directory with symlinks (and Windows 8.3 short
// names) resolved so it matches the canonical paths reported by providers.
func tempDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if resolved, err := filepath.EvalSymlinks(dir); err == nil && resolved != "" {
		return resolved
	}
	return dir
}
