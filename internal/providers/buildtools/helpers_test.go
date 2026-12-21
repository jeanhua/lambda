package buildtools

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/hex"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jeanhua/lambda/internal/core"
)

type fakeExecutor struct {
	mu        sync.Mutex
	lookPaths map[string]string
	runFunc   func(ctx context.Context, req core.ExecRequest) (core.ExecResult, error)
	calls     []core.ExecRequest
}

func (f *fakeExecutor) LookPath(file string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if p, ok := f.lookPaths[file]; ok {
		if p == "" {
			return "", fmt.Errorf("executable file not found in PATH: %s", file)
		}
		return p, nil
	}
	return "", fmt.Errorf("executable file not found in PATH: %s", file)
}

func (f *fakeExecutor) Run(ctx context.Context, req core.ExecRequest) (core.ExecResult, error) {
	f.mu.Lock()
	f.calls = append(f.calls, req)
	fn := f.runFunc
	f.mu.Unlock()
	if fn == nil {
		return core.ExecResult{ExitCode: 1}, fmt.Errorf("unexpected command: %s %v", req.Command, req.Args)
	}
	return fn(ctx, req)
}

func (f *fakeExecutor) Calls() []core.ExecRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]core.ExecRequest(nil), f.calls...)
}

func (f *fakeExecutor) setRun(fn func(ctx context.Context, req core.ExecRequest) (core.ExecResult, error)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.runFunc = fn
}

func newTestRuntime(t *testing.T, exec core.Executor) (*core.Runtime, string) {
	t.Helper()
	base := tempDir(t)
	home := filepath.Join(base, "home")
	paths := core.Paths{
		Home:          home,
		ConfigDir:     filepath.Join(base, "config"),
		DataDir:       filepath.Join(base, "data"),
		CacheDir:      filepath.Join(base, "cache"),
		ManagedDir:    filepath.Join(base, "data", "toolchains"),
		DownloadsDir:  filepath.Join(base, "cache", "downloads"),
		SnapshotsDir:  filepath.Join(base, "data", "snapshots"),
		QuarantineDir: filepath.Join(base, "data", "quarantine"),
		TasksDir:      filepath.Join(base, "data", "tasks"),
		StateFile:     filepath.Join(base, "data", "state.json"),
	}
	for _, dir := range []string{home, paths.ConfigDir, paths.ManagedDir, paths.DownloadsDir, paths.SnapshotsDir, paths.QuarantineDir, paths.TasksDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", dir, err)
		}
	}
	if exec == nil {
		exec = &fakeExecutor{}
	}
	rt := core.NewRuntime(paths, exec, &http.Client{Timeout: 10 * time.Second}, "test")
	rt.GOOS = runtime.GOOS
	rt.GOARCH = runtime.GOARCH
	rt.SetOverrides(map[string]string{
		"HOME":            "",
		"USERPROFILE":     "",
		"XDG_CONFIG_HOME": "",
		"PATH":            "",
		"PATHEXT":         "",
		"MAVEN_HOME":      "",
		"M2_HOME":         "",
		"GRADLE_HOME":     "",
		"VCPKG_ROOT":      "",
		"ProgramFiles":    "",
		"PROGRAMFILES":    "",
		"ProgramW6432":    "",
		"LOCALAPPDATA":    "",
		"SystemDrive":     "",
		"JAVA_HOME":       "",
	})
	return rt, base
}

func overrideEnv(rt *core.Runtime, values map[string]string) {
	all := map[string]string{
		"HOME":            "",
		"USERPROFILE":     "",
		"XDG_CONFIG_HOME": "",
		"PATH":            "",
		"PATHEXT":         "",
		"MAVEN_HOME":      "",
		"M2_HOME":         "",
		"GRADLE_HOME":     "",
		"VCPKG_ROOT":      "",
		"ProgramFiles":    "",
		"PROGRAMFILES":    "",
		"ProgramW6432":    "",
		"LOCALAPPDATA":    "",
		"SystemDrive":     "",
		"JAVA_HOME":       "",
	}
	for k, v := range values {
		all[k] = v
	}
	rt.SetOverrides(all)
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir for %s: %v", path, err)
	}
	if err := os.WriteFile(path, []byte(content), 0o755); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func sha512Hex(data []byte) string {
	sum := sha512.Sum512(data)
	return hex.EncodeToString(sum[:])
}

func makeZipBytes(t *testing.T, files map[string]string) []byte {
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

func makeTarGzBytes(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		data := []byte(files[name])
		hdr := &tar.Header{
			Name:     name,
			Mode:     0o755,
			Size:     int64(len(data)),
			Typeflag: tar.TypeReg,
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatalf("tar header %s: %v", name, err)
		}
		if _, err := tw.Write(data); err != nil {
			t.Fatalf("tar write %s: %v", name, err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("tar close: %v", err)
	}
	if err := gz.Close(); err != nil {
		t.Fatalf("gzip close: %v", err)
	}
	return buf.Bytes()
}

func cleanupStagingDirs(t *testing.T, root string) {
	t.Helper()
	entries, err := os.ReadDir(root)
	if err != nil {
		if os.IsNotExist(err) {
			return
		}
		t.Fatalf("read dir %s: %v", root, err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".staging") {
			t.Errorf("staging directory was not cleaned up: %s", filepath.Join(root, entry.Name()))
		}
	}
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
