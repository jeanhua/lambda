package golang

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jeanhua/lambda/internal/core"
)

type fakeExecutor struct {
	mu      sync.Mutex
	paths   map[string]string
	lookErr error
	runFn   func(ctx context.Context, req core.ExecRequest) (core.ExecResult, error)
	calls   []core.ExecRequest
	lookups []string
}

func (f *fakeExecutor) LookPath(file string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lookups = append(f.lookups, file)
	if f.lookErr != nil {
		return "", f.lookErr
	}
	if p, ok := f.paths[file]; ok {
		return p, nil
	}
	return "", fmt.Errorf("executable file not found: %s", file)
}

func (f *fakeExecutor) Run(ctx context.Context, req core.ExecRequest) (core.ExecResult, error) {
	f.mu.Lock()
	f.calls = append(f.calls, req)
	fn := f.runFn
	f.mu.Unlock()
	if fn != nil {
		return fn(ctx, req)
	}
	return core.ExecResult{ExitCode: 1}, fmt.Errorf("unexpected command: %s %v", req.Command, req.Args)
}

func (f *fakeExecutor) Calls() []core.ExecRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]core.ExecRequest(nil), f.calls...)
}

func (f *fakeExecutor) Lookups() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.lookups...)
}

func newTestRuntime(t *testing.T, exec core.Executor, client *http.Client) *core.Runtime {
	t.Helper()
	base := tempDir(t)
	paths := core.Paths{
		Home:          filepath.Join(base, "home"),
		ConfigDir:     filepath.Join(base, "config"),
		DataDir:       filepath.Join(base, "data"),
		CacheDir:      filepath.Join(base, "cache"),
		ManagedDir:    filepath.Join(base, "toolchains"),
		DownloadsDir:  filepath.Join(base, "downloads"),
		SnapshotsDir:  filepath.Join(base, "snapshots"),
		QuarantineDir: filepath.Join(base, "quarantine"),
		TasksDir:      filepath.Join(base, "tasks"),
		StateFile:     filepath.Join(base, "state.json"),
	}
	for _, dir := range []string{paths.Home, paths.ManagedDir, paths.DownloadsDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", dir, err)
		}
	}
	if exec == nil {
		exec = &fakeExecutor{lookErr: errors.New("go not found")}
	}
	rt := core.NewRuntime(paths, exec, client, "test-version")
	rt.GOOS = "windows"
	rt.GOARCH = "amd64"
	fixed := time.Date(2025, 1, 2, 3, 4, 5, 0, time.UTC)
	rt.Now = func() time.Time { return fixed }
	rt.SetOverrides(map[string]string{
		"GOROOT":         "",
		"GOPATH":         "",
		"ProgramFiles":   "",
		"LOCALAPPDATA":   filepath.Join(base, "localappdata"),
		"XDG_CACHE_HOME": filepath.Join(base, "xdgcache"),
		"PATH":           "",
	})
	return rt
}

func setEnvOverrides(rt *core.Runtime, kv map[string]string) {
	merged := map[string]string{}
	for k, v := range rt.Overrides() {
		merged[k] = v
	}
	for k, v := range kv {
		merged[k] = v
	}
	rt.SetOverrides(merged)
}

func writeTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir for %s: %v", path, err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func mkdirTest(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", path, err)
	}
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func makeZip(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		w, err := zw.Create(name)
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

func makeGoZip(t *testing.T, version string) []byte {
	t.Helper()
	return makeZip(t, map[string]string{
		"go/VERSION":            "go" + version + "\n",
		"go/bin/go.exe":         "fake-go-" + version,
		"go/bin/gofmt.exe":      "fake-gofmt-" + version,
		"go/src/hello/hello.go": "package hello\n",
	})
}

func goEnvJSON(t *testing.T, values map[string]string) string {
	t.Helper()
	data, err := json.Marshal(values)
	if err != nil {
		t.Fatalf("marshal env: %v", err)
	}
	return string(data)
}

func testWindowsRelease(version string, zipBytes []byte, stable bool) Release {
	raw := "go" + version
	sum := sha256Hex(zipBytes)
	return Release{
		Version: raw,
		Stable:  stable,
		Files: []ReleaseFile{
			{Filename: raw + ".src.tar.gz", OS: "", Arch: "", Version: raw, SHA256: strings.Repeat("0", 64), Size: 12, Kind: "source"},
			{Filename: raw + ".windows-amd64.msi", OS: "windows", Arch: "amd64", Version: raw, SHA256: strings.Repeat("1", 64), Size: 34, Kind: "installer"},
			{Filename: raw + ".windows-amd64.zip", OS: "windows", Arch: "amd64", Version: raw, SHA256: sum, Size: int64(len(zipBytes)), Kind: "archive"},
			{Filename: raw + ".linux-amd64.tar.gz", OS: "linux", Arch: "amd64", Version: raw, SHA256: sum, Size: int64(len(zipBytes)), Kind: "archive"},
		},
	}
}

type releaseServer struct {
	server      *httptest.Server
	mu          sync.Mutex
	archives    map[string][]byte
	archiveHits int
	releaseHits int
}

func newReleaseServer(t *testing.T, releases []Release, archives map[string][]byte) *releaseServer {
	t.Helper()
	rs := &releaseServer{archives: archives}
	if rs.archives == nil {
		rs.archives = map[string][]byte{}
	}
	rs.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rs.mu.Lock()
		defer rs.mu.Unlock()
		if strings.HasPrefix(r.URL.Path, "/dl/") {
			name := strings.TrimPrefix(r.URL.Path, "/dl/")
			data, ok := rs.archives[name]
			if !ok {
				http.NotFound(w, r)
				return
			}
			rs.archiveHits++
			w.Header().Set("Content-Type", "application/octet-stream")
			_, _ = w.Write(data)
			return
		}
		if r.URL.Path == "/" || r.URL.Path == "/releases" {
			rs.releaseHits++
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(releases)
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(rs.server.Close)
	return rs
}

func (rs *releaseServer) provider() *Provider {
	return &Provider{
		ReleasesURL:     rs.server.URL + "/?mode=json&include=all",
		DownloadBaseURL: rs.server.URL + "/dl/",
	}
}

func (rs *releaseServer) listProvider() *Provider {
	return &Provider{
		ReleasesURL:     rs.server.URL + "/?mode=json&include=all",
		DownloadBaseURL: rs.server.URL + "/dl/",
	}
}

func (rs *releaseServer) ArchiveHits() int {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	return rs.archiveHits
}

func (rs *releaseServer) ReleaseHits() int {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	return rs.releaseHits
}

type recordingReporter struct {
	progress []int
	messages []string
	logs     []string
}

func (r *recordingReporter) Progress(percent int, message string) {
	r.progress = append(r.progress, percent)
	r.messages = append(r.messages, message)
}

func (r *recordingReporter) Log(level, message string) {
	r.logs = append(r.logs, level+": "+message)
}

func containsHan(s string) bool {
	for _, r := range s {
		if r >= 0x4e00 && r <= 0x9fff {
			return true
		}
	}
	return false
}

func readAllFile(t *testing.T, path string) []byte {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatalf("open %s: %v", path, err)
	}
	defer f.Close()
	data, err := io.ReadAll(f)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return data
}

func managedEntries(t *testing.T, rt *core.Runtime) []string {
	t.Helper()
	entries, err := os.ReadDir(managedRoot(rt))
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		t.Fatalf("read managed root: %v", err)
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

func downloadEntries(t *testing.T, rt *core.Runtime) []string {
	t.Helper()
	entries, err := os.ReadDir(downloadDir(rt))
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		t.Fatalf("read download dir: %v", err)
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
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
