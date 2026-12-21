package cli

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jeanhua/lambda/internal/domain"
)

// runCLI executes the root command with an isolated portable data home and
// captures everything written to stdout/stderr. Tests only use read-only or
// temp-directory commands.
func runCLI(t *testing.T, args ...string) (string, error) {
	t.Helper()
	root := t.TempDir()
	t.Setenv("LAMBDA_HOME", filepath.Join(root, "portable"))
	t.Setenv("LAMBDA_USER_HOME", filepath.Join(root, "user"))
	// Isolate home and tool caches so storage scans never walk real user data.
	home := filepath.Join(root, "home")
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(root, "xdg-config"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(root, "xdg-data"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(root, "xdg-cache"))
	t.Setenv("GOPATH", filepath.Join(home, "go"))
	t.Setenv("GOMODCACHE", filepath.Join(home, "go", "pkg", "mod"))
	t.Setenv("GOCACHE", filepath.Join(home, ".cache", "go-build"))
	t.Setenv("CARGO_HOME", filepath.Join(home, ".cargo"))
	t.Setenv("RUSTUP_HOME", filepath.Join(home, ".rustup"))
	t.Setenv("npm_config_cache", filepath.Join(home, ".npm"))
	// Isolate PATH so provider discovery never runs real system tools (npm,
	// pnpm, go, ...). Those inherit the temporary HOME and may keep writing
	// logs or update checks after exiting, racing with TempDir cleanup.
	emptyPath := filepath.Join(root, "empty-path")
	if err := os.MkdirAll(emptyPath, 0o755); err != nil {
		t.Fatalf("create empty path dir: %v", err)
	}
	t.Setenv("PATH", emptyPath)
	t.Setenv("Path", emptyPath)

	outFile, err := os.CreateTemp(root, "cli-out-*")
	if err != nil {
		t.Fatalf("create capture file: %v", err)
	}
	oldOut, oldErr := os.Stdout, os.Stderr
	os.Stdout, os.Stderr = outFile, outFile
	defer func() {
		os.Stdout, os.Stderr = oldOut, oldErr
	}()

	cmd := NewRootCommand("1.2.3", "abc123", "2026-12-19T00:00:00Z")
	cmd.SetArgs(args)
	runErr := cmd.ExecuteContext(context.Background())
	_ = outFile.Sync()
	if _, err := outFile.Seek(0, 0); err != nil {
		t.Fatalf("seek capture: %v", err)
	}
	data, err := os.ReadFile(outFile.Name())
	if err != nil {
		t.Fatalf("read capture: %v", err)
	}
	_ = outFile.Close()
	return string(data), runErr
}

func TestVersionJSON(t *testing.T) {
	out, err := runCLI(t, "version", "--json")
	if err != nil {
		t.Fatalf("version: %v\n%s", err, out)
	}
	var info domain.AppInfo
	if err := json.Unmarshal([]byte(out), &info); err != nil {
		t.Fatalf("decode AppInfo: %v\n%s", err, out)
	}
	if info.Name != "Lambda" || info.Version != "1.2.3" || info.Commit != "abc123" {
		t.Fatalf("unexpected info: %+v", info)
	}
	if info.Identifier != "cn.jeanhua.lambda" {
		t.Fatalf("identifier = %q", info.Identifier)
	}
	if info.BuildDate != "2026-12-19T00:00:00Z" {
		t.Fatalf("build date = %q", info.BuildDate)
	}
	if info.Paths.DataDir == "" || info.Paths.ConfigDir == "" {
		t.Fatalf("paths missing: %+v", info.Paths)
	}
}

func TestProvidersJSON(t *testing.T) {
	out, err := runCLI(t, "providers", "--json")
	if err != nil {
		t.Fatalf("providers: %v\n%s", err, out)
	}
	var infos []domain.ProviderInfo
	if err := json.Unmarshal([]byte(out), &infos); err != nil {
		t.Fatalf("decode providers: %v\n%s", err, out)
	}
	if len(infos) != 16 {
		t.Fatalf("expected 16 providers, got %d", len(infos))
	}
	got := map[string]bool{}
	for _, info := range infos {
		got[info.ID] = true
		if len(info.Capabilities) == 0 {
			t.Errorf("provider %s has no capabilities", info.ID)
		}
	}
	for _, id := range []string{"go", "rust", "node", "java", "python", "uv", "flutter", "dotnet", "cpp", "maven", "gradle", "cmake", "vcpkg", "git", "gh", "git-lfs"} {
		if !got[id] {
			t.Errorf("missing provider %s", id)
		}
	}
}

func TestSettingsWorkspaceAddRemoveJSON(t *testing.T) {
	work := t.TempDir()
	// Add and remove within a single isolated home so state persists across runs.
	root := t.TempDir()
	t.Setenv("LAMBDA_HOME", filepath.Join(root, "portable"))
	t.Setenv("LAMBDA_USER_HOME", filepath.Join(root, "user"))

	run := func(args ...string) (string, error) {
		outFile, err := os.CreateTemp(root, "cli-out-*")
		if err != nil {
			t.Fatalf("create capture: %v", err)
		}
		oldOut, oldErr := os.Stdout, os.Stderr
		os.Stdout, os.Stderr = outFile, outFile
		cmd := NewRootCommand("1.2.3", "", "")
		cmd.SetArgs(args)
		runErr := cmd.ExecuteContext(context.Background())
		os.Stdout, os.Stderr = oldOut, oldErr
		data, _ := os.ReadFile(outFile.Name())
		_ = outFile.Close()
		return string(data), runErr
	}

	out, err := run("settings", "show", "--json")
	if err != nil {
		t.Fatalf("settings show: %v\n%s", err, out)
	}
	var empty domain.SettingsView
	if err := json.Unmarshal([]byte(out), &empty); err != nil {
		t.Fatalf("decode settings: %v\n%s", err, out)
	}
	if len(empty.WorkspaceRoots) != 0 {
		t.Fatalf("expected no workspace roots initially, got %v", empty.WorkspaceRoots)
	}

	out, err = run("settings", "workspace", "add", work, "--json")
	if err != nil {
		t.Fatalf("workspace add: %v\n%s", err, out)
	}
	var added domain.SettingsView
	if err := json.Unmarshal([]byte(out), &added); err != nil {
		t.Fatalf("decode added: %v\n%s", err, out)
	}
	if len(added.WorkspaceRoots) != 1 {
		t.Fatalf("expected 1 workspace root, got %v", added.WorkspaceRoots)
	}

	out, err = run("settings", "workspace", "remove", work, "--json")
	if err != nil {
		t.Fatalf("workspace remove: %v\n%s", err, out)
	}
	var removed domain.SettingsView
	if err := json.Unmarshal([]byte(out), &removed); err != nil {
		t.Fatalf("decode removed: %v\n%s", err, out)
	}
	if len(removed.WorkspaceRoots) != 0 {
		t.Fatalf("expected workspace roots cleared, got %v", removed.WorkspaceRoots)
	}
}

func TestTaskListAndDepsScanJSON(t *testing.T) {
	out, err := runCLI(t, "task", "list", "--json")
	if err != nil {
		t.Fatalf("task list: %v\n%s", err, out)
	}
	var tasks []domain.Task
	if err := json.Unmarshal([]byte(out), &tasks); err != nil {
		t.Fatalf("decode tasks: %v\n%s", err, out)
	}
	if len(tasks) != 0 {
		t.Fatalf("expected empty task list, got %d", len(tasks))
	}

	out, err = runCLI(t, "deps", "scan", "--json")
	if err != nil {
		t.Fatalf("deps scan: %v\n%s", err, out)
	}
	var report domain.StorageReport
	if err := json.Unmarshal([]byte(out), &report); err != nil {
		t.Fatalf("decode storage report: %v\n%s", err, out)
	}
	if report.ScannedAt.IsZero() {
		t.Fatalf("expected scannedAt to be set: %+v", report)
	}
}

func TestScanProviderAndUnknownProvider(t *testing.T) {
	out, err := runCLI(t, "scan", "--provider", "go", "--json")
	if err != nil {
		t.Fatalf("scan provider go: %v\n%s", err, out)
	}
	var det domain.Detection
	if err := json.Unmarshal([]byte(out), &det); err != nil {
		t.Fatalf("decode detection: %v\n%s", err, out)
	}
	if det.Provider != "go" {
		t.Fatalf("detection provider = %q", det.Provider)
	}
	if det.ScannedAt.IsZero() {
		t.Fatalf("expected scannedAt to be set")
	}

	if _, err := runCLI(t, "scan", "--provider", "does-not-exist"); err == nil {
		t.Fatalf("expected error for unknown provider")
	} else if !strings.Contains(err.Error(), "未注册") {
		t.Fatalf("unexpected error text: %v", err)
	}
}

func TestReadOnlyPlanningErrors(t *testing.T) {
	if _, err := runCLI(t, "deps", "clean", "no-such-location"); err == nil {
		t.Fatalf("expected error for unknown cleanup location")
	}
	if _, err := runCLI(t, "config", "show", "no-such-target", "--json"); err == nil {
		t.Fatalf("expected error for unknown config target")
	}
	out, err := runCLI(t, "config", "list", "--json")
	if err != nil {
		t.Fatalf("config list: %v\n%s", err, out)
	}
	var targets []domain.ConfigTargetInfo
	if err := json.Unmarshal([]byte(out), &targets); err != nil {
		t.Fatalf("decode targets: %v\n%s", err, out)
	}
}

func TestSettingsClearDataDryRunJSON(t *testing.T) {
	out, err := runCLI(t, "settings", "clear-data", "downloads", "settings", "--dry-run", "--json")
	if err != nil {
		t.Fatalf("clear-data dry-run: %v\n%s", err, out)
	}
	var plan domain.Plan
	if err := json.Unmarshal([]byte(out), &plan); err != nil {
		t.Fatalf("decode plan: %v\n%s", err, out)
	}
	if plan.Operation != "settings.clear-data" || !plan.Destructive {
		t.Fatalf("unexpected plan: %+v", plan)
	}
	if len(plan.Steps) != 2 {
		t.Fatalf("steps = %d, want 2: %+v", len(plan.Steps), plan.Steps)
	}

	out, err = runCLI(t, "settings", "clear-data", "--all", "--dry-run", "--json")
	if err != nil {
		t.Fatalf("clear-data --all dry-run: %v\n%s", err, out)
	}
	plan = domain.Plan{}
	if err := json.Unmarshal([]byte(out), &plan); err != nil {
		t.Fatalf("decode plan: %v\n%s", err, out)
	}
	if len(plan.Steps) != 5 {
		t.Fatalf("--all steps = %d, want 5", len(plan.Steps))
	}

	if _, err := runCLI(t, "settings", "clear-data", "bogus", "--dry-run"); err == nil || !strings.Contains(err.Error(), "未知的清空类别") {
		t.Fatalf("unknown category error = %v", err)
	}
	if _, err := runCLI(t, "settings", "clear-data", "--dry-run"); err == nil || !strings.Contains(err.Error(), "至少选择一个") {
		t.Fatalf("empty category error = %v", err)
	}
}

func TestParseRelocateLocation(t *testing.T) {
	cases := []struct {
		arg      string
		wantID   string
		wantProv string
		wantEnv  string
	}{
		{"go:cache:abc123", "go:cache:abc123", "", ""},
		{"go:GOPATH", "", "go", "GOPATH"},
		{" go:GOBIN ", "", "go", "GOBIN"},
		{"npm.cache:xyz", "npm.cache:xyz", "", ""},
		{"", "", "", ""},
		{":GOPATH", ":GOPATH", "", ""},
		{"go:", "go:", "", ""},
	}
	for _, tc := range cases {
		id, prov, env := parseRelocateLocation(tc.arg)
		if id != tc.wantID || prov != tc.wantProv || env != tc.wantEnv {
			t.Errorf("parseRelocateLocation(%q) = (%q, %q, %q), want (%q, %q, %q)", tc.arg, id, prov, env, tc.wantID, tc.wantProv, tc.wantEnv)
		}
	}
}
