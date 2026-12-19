package rust

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jeanhua/lambda/internal/core"
)

type fakeExec struct {
	mu        sync.Mutex
	lookPaths map[string]string
	runs      []core.ExecRequest
	runFn     func(ctx context.Context, req core.ExecRequest) (core.ExecResult, error)
}

func newFakeExec() *fakeExec {
	return &fakeExec{lookPaths: map[string]string{}}
}

func (f *fakeExec) setLookPath(name, path string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lookPaths[name] = path
}

func (f *fakeExec) LookPath(file string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if p, ok := f.lookPaths[file]; ok && p != "" {
		return p, nil
	}
	return "", fmt.Errorf("executable file not found in PATH: %s", file)
}

func (f *fakeExec) Run(ctx context.Context, req core.ExecRequest) (core.ExecResult, error) {
	f.mu.Lock()
	f.runs = append(f.runs, req)
	fn := f.runFn
	f.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return core.ExecResult{ExitCode: -1}, err
	}
	if fn != nil {
		return fn(ctx, req)
	}
	return core.ExecResult{ExitCode: 127, Stderr: "unexpected command"}, fmt.Errorf("unexpected command: %s %v", req.Command, req.Args)
}

func (f *fakeExec) recordedRuns() []core.ExecRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]core.ExecRequest(nil), f.runs...)
}

type testEnv struct {
	rt    *core.Runtime
	exec  *fakeExec
	root  string
	paths core.Paths
}

func newTestRuntime(t *testing.T, goos, goarch string) *testEnv {
	t.Helper()
	root := t.TempDir()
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
	}
	if err := os.MkdirAll(paths.Home, 0o755); err != nil {
		t.Fatal(err)
	}
	ex := newFakeExec()
	rt := core.NewRuntime(paths, ex, &http.Client{Timeout: 10 * time.Second}, "test")
	rt.GOOS = goos
	rt.GOARCH = goarch
	rt.Now = func() time.Time { return time.Date(2025, 2, 20, 12, 0, 0, 0, time.UTC) }
	env := &testEnv{rt: rt, exec: ex, root: root, paths: paths}
	env.setEnv(nil)
	return env
}

// setEnv replaces Lambda's environment overlay while blocking the real
// machine's RUSTUP_HOME/CARGO_HOME/RUSTUP_TOOLCHAIN values.
func (e *testEnv) setEnv(values map[string]string) {
	overrides := map[string]string{
		"RUSTUP_HOME":      "",
		"CARGO_HOME":       "",
		"RUSTUP_TOOLCHAIN": "",
	}
	for k, v := range values {
		overrides[k] = v
	}
	e.rt.SetOverrides(overrides)
}

func writeFile(t *testing.T, path, content string, perm os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), perm); err != nil {
		t.Fatal(err)
	}
}

func createToolchain(t *testing.T, rustupHome, dirName, goos string) string {
	t.Helper()
	dir := filepath.Join(rustupHome, "toolchains", dirName)
	writeFile(t, filepath.Join(dir, "bin", exeName("rustc", goos)), "fake rustc", 0o755)
	return dir
}

func coreSamePath(a, b string) bool {
	return core.SamePath(a, b)
}

func testInstallationID(path string) string {
	return core.InstallationID(providerID, core.CanonicalPath(path))
}

func baseCommandName(cmd string) string {
	return strings.TrimSuffix(strings.ToLower(filepath.Base(cmd)), ".exe")
}

func versionOutputFor(cmd string) (string, bool) {
	switch baseCommandName(cmd) {
	case "rustc":
		return "rustc 1.85.0 (4d91de4e4 2025-02-17)\n", true
	case "cargo":
		return "cargo 1.85.0 (4d91de4e4 2025-02-17)\n", true
	case "rustup":
		return "rustup 1.27.1 (54dd3d00f 2024-04-24)\n", true
	case "rustfmt":
		return "rustfmt 1.8.0-stable (4d91de4e4 2025-02-17)\n", true
	case "cargo-clippy", "clippy-driver":
		return "clippy 0.1.85 (4d91de4e4 2025-02-17)\n", true
	}
	return "", false
}

// versionRunFn answers --version probes, preferring exact path overrides.
func versionRunFn(overrides map[string]string) func(context.Context, core.ExecRequest) (core.ExecResult, error) {
	return func(ctx context.Context, req core.ExecRequest) (core.ExecResult, error) {
		if len(req.Args) == 1 && req.Args[0] == "--version" {
			for p, out := range overrides {
				if core.SamePath(p, req.Command) {
					return core.ExecResult{Stdout: out}, nil
				}
			}
			if out, ok := versionOutputFor(req.Command); ok {
				return core.ExecResult{Stdout: out}, nil
			}
		}
		return core.ExecResult{ExitCode: 1, Stderr: "unexpected command"}, fmt.Errorf("unexpected command: %s %v", req.Command, req.Args)
	}
}

func envLookup(env []string, key string) (string, bool) {
	for _, kv := range env {
		k, v, ok := strings.Cut(kv, "=")
		if ok && strings.EqualFold(k, key) {
			return v, true
		}
	}
	return "", false
}

func envContainsKey(env []string, key string) bool {
	_, ok := envLookup(env, key)
	return ok
}

type testReporter struct {
	progresses []int
	messages   []string
}

func (r *testReporter) Progress(percent int, message string) {
	r.progresses = append(r.progresses, percent)
	r.messages = append(r.messages, message)
}

func (r *testReporter) Log(string, string) {}

func testContext(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	return ctx
}
