package cpp

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jeanhua/lambda/internal/core"
)

// fakeExecutor is a deterministic core.Executor for provider tests. It maps
// LookPath names to fake paths and commands (by filepath.Base(command)) to
// canned results or errors.
type fakeExecutor struct {
	mu       sync.Mutex
	paths    map[string]string
	lookErrs map[string]error
	runs     map[string]core.ExecResult
	runErrs  map[string]error
	runFunc  func(ctx context.Context, req core.ExecRequest) (core.ExecResult, error)
	calls    []core.ExecRequest
	lookups  []string
}

func newFakeExecutor() *fakeExecutor {
	return &fakeExecutor{
		paths:    map[string]string{},
		lookErrs: map[string]error{},
		runs:     map[string]core.ExecResult{},
		runErrs:  map[string]error{},
	}
}

func (f *fakeExecutor) LookPath(file string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lookups = append(f.lookups, file)
	if err, ok := f.lookErrs[file]; ok {
		return "", err
	}
	if path, ok := f.paths[file]; ok {
		return path, nil
	}
	return "", exec.ErrNotFound
}

func (f *fakeExecutor) Run(ctx context.Context, req core.ExecRequest) (core.ExecResult, error) {
	f.mu.Lock()
	f.calls = append(f.calls, req)
	fn := f.runFunc
	f.mu.Unlock()
	if fn != nil {
		return fn(ctx, req)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	key := runKey(req.Command, req.Args)
	if res, ok := f.runs[key]; ok {
		return res, f.runErrs[key]
	}
	return core.ExecResult{ExitCode: 1}, fmt.Errorf("unexpected command: %s %s", req.Command, strings.Join(req.Args, " "))
}

func (f *fakeExecutor) onPath(name, path string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.paths[name] = path
}

func (f *fakeExecutor) onRun(key string, res core.ExecResult) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.runs[key] = res
}

func (f *fakeExecutor) onRunErr(key string, res core.ExecResult, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.runs[key] = res
	f.runErrs[key] = err
}

func (f *fakeExecutor) setRunFunc(fn func(ctx context.Context, req core.ExecRequest) (core.ExecResult, error)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.runFunc = fn
}

func (f *fakeExecutor) callsCopy() []core.ExecRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]core.ExecRequest(nil), f.calls...)
}

func (f *fakeExecutor) lookupsCopy() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.lookups...)
}

func runKey(command string, args []string) string {
	base := filepath.Base(command)
	if len(args) == 0 {
		return base
	}
	return base + " " + strings.Join(args, " ")
}

// newTestRuntime builds an isolated runtime whose directories all live in a
// temporary directory and whose clock is fixed.
func newTestRuntime(t *testing.T, ex *fakeExecutor, goos string) (*core.Runtime, time.Time) {
	t.Helper()
	root := t.TempDir()
	paths := core.Paths{
		Home:          root,
		ConfigDir:     filepath.Join(root, "config"),
		DataDir:       filepath.Join(root, "data"),
		CacheDir:      filepath.Join(root, "cache"),
		ManagedDir:    filepath.Join(root, "managed"),
		DownloadsDir:  filepath.Join(root, "downloads"),
		SnapshotsDir:  filepath.Join(root, "snapshots"),
		QuarantineDir: filepath.Join(root, "quarantine"),
		TasksDir:      filepath.Join(root, "tasks"),
		StateFile:     filepath.Join(root, "state.json"),
	}
	fixed := time.Date(2025, 3, 4, 5, 6, 7, 0, time.UTC)
	rt := core.NewRuntime(paths, ex, nil, "test")
	rt.GOOS = goos
	rt.GOARCH = "amd64"
	rt.Now = func() time.Time { return fixed }
	return rt, fixed
}

func newTempBin(t *testing.T, names ...string) (string, map[string]string) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "bin")
	out := make(map[string]string, len(names))
	for _, name := range names {
		out[name] = filepath.Join(dir, name)
	}
	return dir, out
}

func writeTestFile(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, []byte("stub"), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}
