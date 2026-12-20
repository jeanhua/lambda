// Package core defines the provider SPI, runtime services and registry shared
// by every toolchain integration.
package core

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/jeanhua/lambda/internal/domain"
)

// UserEnvUpdate describes user-level environment variable changes requested
// by a provider plan (for example when a tool's configuration is overridden by
// an OS environment variable). The engine applies it through its platform
// EnvApplier and records an environment backup.
type UserEnvUpdate struct {
	Set    map[string]string
	Unset  []string
	Reason string
}

// UserEnvUpdater applies user-level environment changes on behalf of provider
// plans. Runtime.UserEnv is populated by the engine and nil in tests that do
// not wire one.
type UserEnvUpdater func(ctx context.Context, update UserEnvUpdate) ([]string, error)

// Paths contains every directory Lambda manages. All of them are user-level
// and can be overridden for portable or isolated use via LAMBDA_HOME.
type Paths struct {
	Home          string
	ConfigDir     string
	DataDir       string
	CacheDir      string
	ManagedDir    string
	DownloadsDir  string
	SnapshotsDir  string
	QuarantineDir string
	TasksDir      string
	StateFile     string
	ConfigFile    string
	EnvFile       string

	// Portable is true when LAMBDA_HOME fixes all directories to a portable
	// root. DefaultDataDir is the default data directory before any user
	// override; DataDirCustom reports whether DataDir differs from it.
	Portable       bool
	DataDirCustom  bool
	DefaultDataDir string
}

// AppPaths converts Paths to the serializable DTO used by the UI/CLI.
func (p Paths) AppPaths() domain.AppPaths {
	return domain.AppPaths{
		ConfigDir:     p.ConfigDir,
		DataDir:       p.DataDir,
		CacheDir:      p.CacheDir,
		ManagedDir:    p.ManagedDir,
		DownloadsDir:  p.DownloadsDir,
		SnapshotsDir:  p.SnapshotsDir,
		QuarantineDir: p.QuarantineDir,
		TasksDir:      p.TasksDir,
		StateFile:     p.StateFile,
	}
}

// ExecRequest asks an Executor to run a child process without a shell.
// RawCommandLine is an optional Windows-only escape hatch: when set, the
// command is started with this exact process command line instead of
// Command/Args. It exists for invoking cmd.exe batch scripts whose nested
// quoting cannot survive Go's standard argument escaping.
type ExecRequest struct {
	Command        string
	Args           []string
	Dir            string
	Env            []string
	Timeout        time.Duration
	RawCommandLine string
}

// ExecResult is the captured output of a child process.
type ExecResult struct {
	Stdout   string
	Stderr   string
	ExitCode int
	Duration time.Duration
}

// Executor abstracts process lookup and execution so providers can be tested
// with deterministic fakes.
type Executor interface {
	LookPath(file string) (string, error)
	Run(ctx context.Context, req ExecRequest) (ExecResult, error)
}

// Runtime carries the services passed to providers for each operation. It is
// safe for concurrent use.
type Runtime struct {
	Paths      Paths
	Exec       Executor
	HTTP       *http.Client
	GOOS       string
	GOARCH     string
	AppVersion string
	Now        func() time.Time
	// UserEnv lets provider plans update user-level environment variables
	// through the hosting engine. It may be nil when no engine is attached.
	UserEnv UserEnvUpdater

	mu            sync.RWMutex
	overrides     map[string]string
	selections    map[string]domain.Installation
	scanDirs      map[string][]string
	downloadLocks map[string]*sync.Mutex
}

// NewRuntime creates a Runtime with sensible defaults.
func NewRuntime(paths Paths, exec Executor, httpClient *http.Client, appVersion string) *Runtime {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 60 * time.Second}
	}
	if exec == nil {
		exec = NoopExecutor{}
	}
	return &Runtime{
		Paths:         paths,
		Exec:          exec,
		HTTP:          httpClient,
		GOOS:          runtime.GOOS,
		GOARCH:        runtime.GOARCH,
		AppVersion:    appVersion,
		Now:           time.Now,
		overrides:     map[string]string{},
		selections:    map[string]domain.Installation{},
		scanDirs:      map[string][]string{},
		downloadLocks: map[string]*sync.Mutex{},
	}
}

// NowTime returns the current time using the injectable clock.
func (r *Runtime) NowTime() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

// Getenv resolves an environment variable, preferring Lambda's managed
// overlay so that state changes are visible before a process restart.
func (r *Runtime) Getenv(key string) string {
	r.mu.RLock()
	v, ok := r.overrides[key]
	sel := r.selections
	r.mu.RUnlock()
	if ok {
		return v
	}
	// Activation environment of selected toolchains is treated as an overlay
	// for keys explicitly managed by an installation.
	for _, inst := range sel {
		if inst.Activation != nil {
			if val, exists := inst.Activation.Env[key]; exists {
				return val
			}
		}
	}
	return os.Getenv(key)
}

// Overrides returns a copy of the managed environment overlay.
func (r *Runtime) Overrides() map[string]string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make(map[string]string, len(r.overrides))
	for k, v := range r.overrides {
		out[k] = v
	}
	return out
}

// SetOverrides replaces the managed environment overlay.
func (r *Runtime) SetOverrides(values map[string]string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.overrides = make(map[string]string, len(values))
	for k, v := range values {
		r.overrides[k] = v
	}
}

// SetSelected records the selected installation of a provider.
func (r *Runtime) SetSelected(provider string, inst domain.Installation) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.selections == nil {
		r.selections = map[string]domain.Installation{}
	}
	r.selections[provider] = inst
}

// ClearSelected removes a provider's selection.
func (r *Runtime) ClearSelected(provider string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.selections, provider)
}

// SetSelections replaces all selected installations.
func (r *Runtime) SetSelections(selections map[string]domain.Installation) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.selections = make(map[string]domain.Installation, len(selections))
	for k, v := range selections {
		r.selections[k] = v
	}
}

// Selected returns Lambda's selected installation for a provider, if any.
func (r *Runtime) Selected(provider string) (domain.Installation, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	inst, ok := r.selections[provider]
	return inst, ok
}

// ScanDirs returns the manually configured detection directories for a
// provider (a copy safe for the caller to modify).
func (r *Runtime) ScanDirs(provider string) []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return append([]string(nil), r.scanDirs[provider]...)
}

// SetScanDirs replaces all manually configured detection directories.
func (r *Runtime) SetScanDirs(values map[string][]string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.scanDirs = make(map[string][]string, len(values))
	for k, dirs := range values {
		if len(dirs) == 0 {
			continue
		}
		r.scanDirs[k] = append([]string(nil), dirs...)
	}
}

// BaseEnv returns the current process environment.
func (r *Runtime) BaseEnv() []string {
	return append([]string(nil), os.Environ()...)
}

// EnvOverlay returns the merged runtime environment overlay: selected
// installation activation variables overlaid by explicit runtime overrides.
func (r *Runtime) EnvOverlay() map[string]string {
	r.mu.RLock()
	sel := r.selections
	ov := r.overrides
	r.mu.RUnlock()
	out := map[string]string{}
	for _, inst := range sel {
		if inst.Activation == nil {
			continue
		}
		for k, v := range inst.Activation.Env {
			out[k] = v
		}
	}
	for k, v := range ov {
		out[k] = v
	}
	return out
}

// EffectiveEnv returns the process environment with EnvOverlay applied.
// Overlay entries with empty values remove the corresponding variable from the
// returned environment so child processes observe the same unset state.
func (r *Runtime) EffectiveEnv() []string {
	return r.effectiveEnv(append([]string(nil), os.Environ()...))
}

// effectiveEnv applies the runtime overlay to base.
func (r *Runtime) effectiveEnv(base []string) []string {
	overlay := r.EnvOverlay()
	if len(overlay) == 0 {
		return base
	}
	windows := strings.EqualFold(r.GOOS, "windows")
	keys := make([]string, 0, len(overlay))
	for k := range overlay {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]string, 0, len(base)+len(overlay))
	for _, kv := range base {
		k, _, ok := strings.Cut(kv, "=")
		if !ok {
			out = append(out, kv)
			continue
		}
		skip := false
		for _, okKey := range keys {
			if k == okKey || (windows && strings.EqualFold(k, okKey)) {
				skip = true
				break
			}
		}
		if !skip {
			out = append(out, kv)
		}
	}
	for _, k := range keys {
		v := overlay[k]
		if v == "" {
			continue
		}
		out = append(out, k+"="+v)
	}
	return out
}

// MergeEnv returns base with extra entries overlaid.
func MergeEnv(base []string, extra map[string]string) []string {
	if len(extra) == 0 {
		return base
	}
	index := make(map[string]int, len(base))
	out := make([]string, 0, len(base)+len(extra))
	for _, kv := range base {
		k, _, _ := strings.Cut(kv, "=")
		if _, dup := index[k]; dup {
			continue
		}
		index[k] = len(out)
		out = append(out, kv)
	}
	for k, v := range extra {
		if i, ok := index[k]; ok {
			out[i] = k + "=" + v
		} else {
			out = append(out, k+"="+v)
		}
	}
	return out
}

// DownloadLock returns a mutex guarding a specific cache path.
func (r *Runtime) DownloadLock(path string) *sync.Mutex {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.downloadLocks == nil {
		r.downloadLocks = map[string]*sync.Mutex{}
	}
	m, ok := r.downloadLocks[path]
	if !ok {
		m = &sync.Mutex{}
		r.downloadLocks[path] = m
	}
	return m
}

// NoopExecutor is a do-nothing executor used when commands are unavailable.
type NoopExecutor struct{}

func (NoopExecutor) LookPath(string) (string, error) {
	return "", fmt.Errorf("executor unavailable")
}

func (NoopExecutor) Run(context.Context, ExecRequest) (ExecResult, error) {
	return ExecResult{ExitCode: 1}, fmt.Errorf("executor unavailable")
}

// InstallationID returns a stable ID derived from provider and canonical path.
func InstallationID(provider, canonicalPath string) string {
	return provider + ":" + shortHash(provider+"\x00"+canonicalPath)
}

// LocationID returns a stable ID for a storage location.
func LocationID(provider, kind, canonicalPath string) string {
	return provider + ":" + kind + ":" + shortHash(provider+"\x00"+kind+"\x00"+canonicalPath)
}

// PackageID returns a stable ID for a global package.
func PackageID(provider, manager, name, version, path string) string {
	return provider + ":" + manager + ":" + name + ":" + shortHash(version+"\x00"+path)
}

func shortHash(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:6])
}

// CanonicalPath cleans and resolves a path for IDs and comparisons. On
// Windows paths are lower-cased for stable identity.
func CanonicalPath(path string) string {
	clean := filepath.Clean(path)
	if runtime.GOOS == "windows" {
		clean = strings.ToLower(clean)
	}
	return clean
}

// SamePath reports whether two paths refer to the same cleaned location.
func SamePath(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	aa, errA := filepath.Abs(a)
	bb, errB := filepath.Abs(b)
	if errA == nil {
		a = aa
	}
	if errB == nil {
		b = bb
	}
	if resolved, err := filepath.EvalSymlinks(a); err == nil {
		a = resolved
	}
	if resolved, err := filepath.EvalSymlinks(b); err == nil {
		b = resolved
	}
	return CanonicalPath(a) == CanonicalPath(b)
}

// IsWithin reports whether path is inside root (or equals root).
func IsWithin(root, path string) bool {
	r := CanonicalPath(root)
	p := CanonicalPath(path)
	rel, err := filepath.Rel(r, p)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

// pathWithinResolved reports whether path is inside root (or equals root)
// after resolving symlinks on both paths (or their longest existing prefix).
// Without this, a configured directory reached through a symlinked ancestor
// (e.g. /var -> /private/var on macOS or 8.3 short names on Windows) does not
// string-match the resolved path of an existing target.
func pathWithinResolved(root, path string) bool {
	return IsWithin(resolvePathBestEffort(root), resolvePathBestEffort(path))
}

func resolvePathBestEffort(path string) string {
	clean := filepath.Clean(path)
	if resolved, err := filepath.EvalSymlinks(clean); err == nil {
		return resolved
	}
	var suffix []string
	for cur := clean; ; {
		parent := filepath.Dir(cur)
		if parent == cur {
			return clean
		}
		suffix = append([]string{filepath.Base(cur)}, suffix...)
		cur = parent
		if resolved, err := filepath.EvalSymlinks(cur); err == nil {
			return filepath.Join(append([]string{resolved}, suffix...)...)
		}
	}
}
