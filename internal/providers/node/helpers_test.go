package node

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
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
	mu         sync.Mutex
	lookPaths  map[string]string
	lookErrors map[string]error
	runFunc    func(ctx context.Context, req core.ExecRequest) (core.ExecResult, error)
	calls      []core.ExecRequest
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
	if err, ok := f.lookErrors[file]; ok {
		return "", err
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

func newTestRuntime(t *testing.T, exec core.Executor) (*core.Runtime, string) {
	t.Helper()
	base := tempDir(t)
	home := filepath.Join(base, "home")
	dataDir := filepath.Join(base, "data")
	cacheDir := filepath.Join(base, "cache")
	paths := core.Paths{
		Home:          home,
		ConfigDir:     filepath.Join(base, "config"),
		DataDir:       dataDir,
		CacheDir:      cacheDir,
		ManagedDir:    filepath.Join(dataDir, "toolchains"),
		DownloadsDir:  filepath.Join(cacheDir, "downloads"),
		SnapshotsDir:  filepath.Join(dataDir, "snapshots"),
		QuarantineDir: filepath.Join(dataDir, "quarantine"),
		TasksDir:      filepath.Join(dataDir, "tasks"),
		StateFile:     filepath.Join(dataDir, "state.json"),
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
		"APPDATA":               "",
		"LOCALAPPDATA":          "",
		"NVM_HOME":              "",
		"NVM_DIR":               "",
		"FNM_DIR":               "",
		"VOLTA_HOME":            "",
		"XDG_DATA_HOME":         "",
		"XDG_CONFIG_HOME":       "",
		"PNPM_CONFIG_HOME":      "",
		"NPM_CONFIG_USERCONFIG": "",
		"ProgramFiles":          "",
		"ProgramFiles(x86)":     "",
	})
	return rt, base
}

func overrideEnv(rt *core.Runtime, values map[string]string) {
	all := map[string]string{
		"APPDATA":               "",
		"LOCALAPPDATA":          "",
		"NVM_HOME":              "",
		"NVM_DIR":               "",
		"FNM_DIR":               "",
		"VOLTA_HOME":            "",
		"XDG_DATA_HOME":         "",
		"XDG_CONFIG_HOME":       "",
		"PNPM_CONFIG_HOME":      "",
		"NPM_CONFIG_USERCONFIG": "",
		"ProgramFiles":          "",
		"ProgramFiles(x86)":     "",
	}
	for k, v := range values {
		all[k] = v
	}
	rt.SetOverrides(all)
}

func envValue(env []string, key string, goos string) (string, bool) {
	for _, kv := range env {
		k, v, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		if isPathKey(key, goos) && isPathKey(k, goos) {
			return v, true
		}
		if k == key {
			return v, true
		}
	}
	return "", false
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

func createNodeRoot(t *testing.T, root, goos string, withNPM bool) (string, string) {
	t.Helper()
	exe := nodeExecutable(root, goos)
	npm := npmExecutable(root, goos)
	writeFile(t, exe, "fake-node")
	if withNPM {
		writeFile(t, npm, "fake-npm")
	}
	return exe, npm
}

func normCmdPath(p string) string {
	p = filepath.Clean(p)
	if runtime.GOOS == "windows" {
		p = strings.ToLower(p)
	}
	return p
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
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

// errExecutor is a convenience for error paths.
var errExecutor = errors.New("executor unavailable")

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
