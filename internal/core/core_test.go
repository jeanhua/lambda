package core

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/jeanhua/lambda/internal/config"
	"github.com/jeanhua/lambda/internal/domain"
	"github.com/jeanhua/lambda/internal/planner"
)

type plainProvider struct{ id string }

func (p plainProvider) Info() domain.ProviderInfo { return domain.ProviderInfo{ID: p.id, Name: p.id} }
func (p plainProvider) Detect(context.Context, *Runtime) (domain.Detection, error) {
	return domain.Detection{Provider: p.id}, nil
}

type fullProvider struct{ plainProvider }

func (fullProvider) ListVersions(context.Context, *Runtime) ([]domain.VersionOption, error) {
	return nil, nil
}
func (fullProvider) PlanInstall(context.Context, *Runtime, domain.InstallRequest) (*planner.Plan, error) {
	return nil, nil
}
func (fullProvider) PlanUpgrade(context.Context, *Runtime, domain.Installation) (*planner.Plan, error) {
	return nil, nil
}
func (fullProvider) PlanUninstall(context.Context, *Runtime, domain.Installation) (*planner.Plan, error) {
	return nil, nil
}
func (fullProvider) ConfigTargets(context.Context, *Runtime) ([]*config.Target, error) {
	return nil, nil
}
func (fullProvider) StorageLocations(context.Context, *Runtime) ([]domain.StorageLocation, error) {
	return nil, nil
}
func (fullProvider) GlobalPackages(context.Context, *Runtime) ([]domain.GlobalPackage, error) {
	return nil, nil
}
func (fullProvider) PlanUninstallPackage(context.Context, *Runtime, domain.GlobalPackage) (*planner.Plan, error) {
	return nil, nil
}
func (fullProvider) PlanUpgradePackage(context.Context, *Runtime, domain.GlobalPackage) (*planner.Plan, error) {
	return nil, nil
}
func (fullProvider) Diagnose(context.Context, *Runtime, domain.Detection) ([]domain.Finding, error) {
	return nil, nil
}

func TestRegistry(t *testing.T) {
	reg := NewRegistry()
	if err := reg.Register(nil); err == nil {
		t.Fatalf("nil provider must fail")
	}
	if err := reg.Register(plainProvider{id: ""}); err == nil {
		t.Fatalf("empty ID must fail")
	}
	if err := reg.Register(plainProvider{id: "plain"}); err != nil {
		t.Fatalf("register plain: %v", err)
	}
	if err := reg.Register(fullProvider{plainProvider{id: "full"}}); err != nil {
		t.Fatalf("register full: %v", err)
	}
	if err := reg.Register(plainProvider{id: "plain"}); err == nil {
		t.Fatalf("duplicate ID must fail")
	}
	if _, ok := reg.Get("full"); !ok {
		t.Fatalf("Get(full) failed")
	}
	if _, ok := reg.Get("missing"); ok {
		t.Fatalf("Get(missing) should fail")
	}
	infos := reg.Infos()
	if len(infos) != 2 || infos[0].ID != "plain" || infos[1].ID != "full" {
		t.Fatalf("unexpected infos: %+v", infos)
	}
	if !reflect.DeepEqual(infos[0].Capabilities, []string{domain.CapDetect, domain.CapActivate}) {
		t.Fatalf("plain caps = %v", infos[0].Capabilities)
	}
	wantFull := []string{
		domain.CapDetect, domain.CapActivate, domain.CapVersions,
		domain.CapInstall, domain.CapUpgrade, domain.CapUninstall,
		domain.CapConfig, domain.CapStorage, domain.CapGlobalPackages, domain.CapDoctor,
	}
	if !reflect.DeepEqual(infos[1].Capabilities, wantFull) {
		t.Fatalf("full caps = %v, want %v", infos[1].Capabilities, wantFull)
	}
	providers := reg.Providers()
	providers[0] = nil
	if reg.Providers()[0] == nil {
		t.Fatalf("Providers must return a copy")
	}
}

func TestRuntimeEnvPrecedenceAndSelections(t *testing.T) {
	t.Setenv("LAMBDA_TEST_KEY", "os-value")
	rt := NewRuntime(Paths{Home: "/tmp/home"}, nil, nil, "1.2.3")
	if rt.HTTP == nil || rt.Exec == nil || rt.AppVersion != "1.2.3" || rt.Now == nil {
		t.Fatalf("runtime defaults missing: %+v", rt)
	}
	if got := rt.Getenv("LAMBDA_TEST_KEY"); got != "os-value" {
		t.Fatalf("os env = %q", got)
	}
	rt.SetSelected("go", domain.Installation{
		ID: "go:1",
		Activation: &domain.Activation{
			PathDirs: []string{"/go/bin"},
			Env:      map[string]string{"LAMBDA_TEST_KEY": "selected"},
		},
	})
	if got := rt.Getenv("LAMBDA_TEST_KEY"); got != "selected" {
		t.Fatalf("selected env = %q", got)
	}
	if sel, ok := rt.Selected("go"); !ok || sel.ID != "go:1" {
		t.Fatalf("Selected(go) = %+v, %v", sel, ok)
	}
	if _, ok := rt.Selected("rust"); ok {
		t.Fatalf("unexpected rust selection")
	}
	rt.SetOverrides(map[string]string{"LAMBDA_TEST_KEY": "override"})
	if got := rt.Getenv("LAMBDA_TEST_KEY"); got != "override" {
		t.Fatalf("override env = %q", got)
	}
	ov := rt.Overrides()
	ov["LAMBDA_TEST_KEY"] = "mutated"
	if rt.Overrides()["LAMBDA_TEST_KEY"] != "override" {
		t.Fatalf("Overrides must return a copy")
	}
	// Empty override still shadows os/selection values.
	rt.SetOverrides(map[string]string{"LAMBDA_TEST_KEY": ""})
	if got := rt.Getenv("LAMBDA_TEST_KEY"); got != "" {
		t.Fatalf("empty override should shadow, got %q", got)
	}
	rt.SetOverrides(nil)
	rt.ClearSelected("go")
	if got := rt.Getenv("LAMBDA_TEST_KEY"); got != "os-value" {
		t.Fatalf("after clearing selection env = %q", got)
	}
	rt.SetSelections(map[string]domain.Installation{
		"a": {ID: "a:1", Activation: &domain.Activation{Env: map[string]string{"LAMBDA_TEST_KEY": "a"}}},
	})
	if got := rt.Getenv("LAMBDA_TEST_KEY"); got != "a" {
		t.Fatalf("SetSelections env = %q", got)
	}
	rt.SetSelections(nil)
	if _, ok := rt.Selected("a"); ok {
		t.Fatalf("SetSelections(nil) should clear selections")
	}
	rt.SetSelected("b", domain.Installation{ID: "b:1"})
	if got := rt.Getenv("LAMBDA_TEST_KEY"); got != "os-value" {
		t.Fatalf("selection without activation should not change env, got %q", got)
	}
}

func TestResolveInstallRoot(t *testing.T) {
	root := t.TempDir()
	paths := Paths{
		Home:          filepath.Join(root, "home"),
		ConfigDir:     filepath.Join(root, "config"),
		DataDir:       filepath.Join(root, "data"),
		CacheDir:      filepath.Join(root, "cache"),
		ManagedDir:    filepath.Join(root, "data", "toolchains"),
		DownloadsDir:  filepath.Join(root, "cache", "downloads"),
		SnapshotsDir:  filepath.Join(root, "data", "snapshots"),
		QuarantineDir: filepath.Join(root, "data", "quarantine"),
		TasksDir:      filepath.Join(root, "data", "tasks"),
	}
	rt := NewRuntime(paths, nil, nil, "test")
	defaultRoot := filepath.Join(paths.ManagedDir, "go")

	if got, custom, err := ResolveInstallRoot(rt, "", defaultRoot); err != nil || custom || got != filepath.Clean(defaultRoot) {
		t.Fatalf("blank root = %q custom=%v err=%v", got, custom, err)
	}
	if got, custom, err := ResolveInstallRoot(rt, "  "+defaultRoot+string(filepath.Separator)+"  ", defaultRoot); err != nil || custom || got != filepath.Clean(defaultRoot) {
		t.Fatalf("default root = %q custom=%v err=%v", got, custom, err)
	}

	customDir := filepath.Join(root, "custom", "go")
	if got, custom, err := ResolveInstallRoot(rt, customDir, defaultRoot); err != nil || !custom || got != filepath.Clean(customDir) {
		t.Fatalf("custom root = %q custom=%v err=%v", got, custom, err)
	}

	filePath := filepath.Join(root, "file.txt")
	if err := os.WriteFile(filePath, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	rootPath := filepath.VolumeName(root) + string(filepath.Separator)
	cases := []struct {
		name      string
		requested string
	}{
		{"relative", filepath.Join("relative", "go")},
		{"volume root", rootPath},
		{"protected home", paths.Home},
		{"protected data", paths.DataDir},
		{"protected managed", paths.ManagedDir},
		{"protected cache", paths.CacheDir},
		{"file", filePath},
		{"nested in default", filepath.Join(defaultRoot, "custom")},
		{"WindowsApps", filepath.Join(root, "AppData", "Local", "Microsoft", "WindowsApps")},
	}
	for _, tc := range cases {
		if _, _, err := ResolveInstallRoot(rt, tc.requested, defaultRoot); err == nil {
			t.Errorf("%s: expected error for %q", tc.name, tc.requested)
		}
	}
	if warning := CustomInstallRootWarning(customDir); !strings.Contains(warning, customDir) || !strings.Contains(warning, "手动清理") {
		t.Fatalf("unexpected warning: %s", warning)
	}
}

func TestValidateManualUninstallPathAndCommands(t *testing.T) {
	root := t.TempDir()
	paths := Paths{
		Home:          filepath.Join(root, "home"),
		ConfigDir:     filepath.Join(root, "config"),
		DataDir:       filepath.Join(root, "data"),
		CacheDir:      filepath.Join(root, "cache"),
		ManagedDir:    filepath.Join(root, "data", "toolchains"),
		DownloadsDir:  filepath.Join(root, "cache", "downloads"),
		SnapshotsDir:  filepath.Join(root, "data", "snapshots"),
		QuarantineDir: filepath.Join(root, "data", "quarantine"),
		TasksDir:      filepath.Join(root, "data", "tasks"),
	}
	rt := NewRuntime(paths, nil, nil, "test")
	customDir := filepath.Join(root, "custom-go")
	if err := os.MkdirAll(customDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if got, err := ValidateManualUninstallPath(rt, customDir); err != nil || got != customDir {
		t.Fatalf("valid path = (%q, %v)", got, err)
	}
	filePath := filepath.Join(root, "file.txt")
	if err := os.WriteFile(filePath, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	rootPath := filepath.VolumeName(root) + string(filepath.Separator)
	cases := []struct {
		name string
		raw  string
	}{
		{"empty", "  "},
		{"relative", filepath.Join("relative", "go")},
		{"volume root", rootPath},
		{"protected home", paths.Home},
		{"protected managed", paths.ManagedDir},
		{"inside managed", filepath.Join(paths.ManagedDir, "go", "1.24.0")},
		{"file", filePath},
	}
	for _, tc := range cases {
		if _, err := ValidateManualUninstallPath(rt, tc.raw); err == nil {
			t.Errorf("%s: expected error for %q", tc.name, tc.raw)
		}
	}
	var broadPath string
	if runtime.GOOS == "windows" {
		broadPath = filepath.Join(filepath.VolumeName(root)+string(filepath.Separator), "Windows")
	} else {
		broadPath = "/usr"
	}
	if _, err := ValidateManualUninstallPath(rt, broadPath); err == nil || !strings.Contains(err.Error(), "系统目录") {
		t.Errorf("broad system path %q error = %v, want system directory rejection", broadPath, err)
	}

	winPath := filepath.Join(root, "it's here")
	winCmd := ManualRemoveCommand("windows", winPath)
	if !strings.HasPrefix(winCmd, "Remove-Item -LiteralPath '") || !strings.Contains(winCmd, "''") || !strings.HasSuffix(winCmd, "' -Recurse -Force") {
		t.Errorf("windows command = %q", winCmd)
	}
	unixCmd := ManualRemoveCommand("linux", "/opt/it's here")
	if unixCmd != `rm -rf -- '/opt/it'\''s here'` {
		t.Errorf("unix command = %q", unixCmd)
	}
	if got := ManualShellQuote("darwin", "a b"); got != "'a b'" {
		t.Errorf("darwin quote = %q", got)
	}
}

func TestIsBroadSystemDirWindows(t *testing.T) {
	rejected := []string{
		`C:\Windows`,
		`C:\Windows\System32`,
		`D:\Windows\Temp`,
		`C:\Program Files\WindowsApps`,
		`C:\Program Files\WindowsApps\PythonSoftwareFoundation.Python.3.12_qbz5n2kfra8p0`,
		`C:\Users\22077\AppData\Local\Microsoft\WindowsApps`,
		`C:\Users\22077\AppData\Local\Microsoft\WindowsApps\PythonSoftwareFoundation.Python.3.12_qbz5n2kfra8p0`,
		`C:\Users\22077\AppData`,
		`C:\Users\22077\AppData\Local`,
		`C:\Users\22077\AppData\Roaming`,
		`C:\Users\22077\AppData\Local\Microsoft`,
		`C:\Users\22077\AppData\Local\Programs`,
		`C:\Program Files`,
		`C:\ProgramData`,
		`C:\Users`,
	}
	for _, path := range rejected {
		if !isBroadSystemDir("windows", path) {
			t.Errorf("expected broad system directory rejection for %q", path)
		}
	}
	allowed := []string{
		`D:\environment\python`,
		`C:\Program Files\Python312`,
		`C:\Program Files\Go`,
		`C:\Users\22077\AppData\Local\Programs\Python\Python312`,
	}
	for _, path := range allowed {
		if isBroadSystemDir("windows", path) {
			t.Errorf("unexpected broad system directory rejection for %q", path)
		}
	}
	if !IsWindowsAppsPath(`C:\Users\22077\AppData\Local\Microsoft\WindowsApps`) || IsWindowsAppsPath(`C:\Users\22077\AppData\Local\Programs\Python\Python312`) {
		t.Errorf("IsWindowsAppsPath classification is wrong")
	}
}

func TestValidateManualUninstallPathRejectsSharedWindowsDirs(t *testing.T) {
	root := t.TempDir()
	rt := NewRuntime(Paths{Home: filepath.Join(root, "home")}, nil, nil, "test")
	rt.GOOS = "windows"
	rejected := []string{
		filepath.Join(root, "AppData", "Local", "Microsoft", "WindowsApps"),
		filepath.Join(root, "AppData", "Local", "Microsoft", "WindowsApps", "Some.Package"),
		filepath.Join(root, "AppData", "Local", "Microsoft"),
		filepath.Join(root, "AppData", "Local", "Programs"),
		filepath.Join(root, "AppData", "Local"),
		filepath.Join(root, "AppData"),
	}
	for _, raw := range rejected {
		if _, err := ValidateManualUninstallPath(rt, raw); err == nil {
			t.Errorf("expected rejection for shared path %q", raw)
		} else if !strings.Contains(err.Error(), "系统目录") {
			t.Errorf("error for %q = %v, want system directory rejection", raw, err)
		}
	}
	allowed := filepath.Join(root, "AppData", "Local", "Programs", "Python", "Python312")
	if got, err := ValidateManualUninstallPath(rt, allowed); err != nil || got != allowed {
		t.Errorf("dedicated install path = (%q, %v), want allowed", got, err)
	}
}

func TestMergeEnv(t *testing.T) {
	base := []string{"A=1", "B=2", "A=3", "NOEQ"}
	merged := MergeEnv(base, map[string]string{"B": "override", "C": "new"})
	counts := map[string]int{}
	values := map[string]string{}
	for _, kv := range merged {
		k, v, ok := strings.Cut(kv, "=")
		counts[k]++
		if ok {
			values[k] = v
		}
	}
	if counts["A"] != 1 || values["A"] != "1" || values["B"] != "override" || values["C"] != "new" || counts["NOEQ"] != 1 {
		t.Fatalf("unexpected merged env: %v (%v)", merged, counts)
	}
	if len(merged) != 4 {
		t.Fatalf("merged len = %d: %v", len(merged), merged)
	}
	same := MergeEnv(base, nil)
	if len(same) != len(base) || &same[0] != &base[0] {
		t.Fatalf("MergeEnv with empty extra should return base unchanged")
	}
}

func TestIDsPathsAndLocks(t *testing.T) {
	root := t.TempDir()
	inside := filepath.Join(root, "sub", "file")
	if !IsWithin(root, inside) || !IsWithin(root, root) {
		t.Fatalf("IsWithin should accept descendants and equal paths")
	}
	if IsWithin(root, filepath.Dir(root)) || IsWithin(root, root+"-sibling") {
		t.Fatalf("IsWithin accepted parent/sibling")
	}
	if !SamePath(filepath.Join(root, "a", "..", "b"), filepath.Join(root, "b")) {
		t.Fatalf("SamePath failed for cleaned equivalent paths")
	}
	if SamePath("", root) || SamePath("", "") {
		t.Fatalf("SamePath with empty path must be false")
	}
	t.Chdir(filepath.Dir(root))
	if !SamePath(filepath.Base(root), root) {
		t.Fatalf("SamePath should resolve relative paths against cwd")
	}
	if runtime.GOOS == "windows" {
		if CanonicalPath("C:/Temp/Mixed/Case") != CanonicalPath("c:\\temp\\mixed\\case") {
			t.Fatalf("Windows CanonicalPath should be case-insensitive")
		}
	}

	id1 := InstallationID("go", "/opt/go/1.25")
	id2 := InstallationID("go", "/opt/go/1.25")
	if id1 != id2 || !strings.HasPrefix(id1, "go:") || id1 == InstallationID("go", "/opt/go/1.26") || id1 == InstallationID("rust", "/opt/go/1.25") {
		t.Fatalf("unexpected InstallationID behavior: %q %q", id1, id2)
	}
	locID := LocationID("go", "cache", "/home/u/go/pkg/mod")
	if !strings.HasPrefix(locID, "go:cache:") || locID == LocationID("go", "cache", "/home/u/go/pkg/mod2") {
		t.Fatalf("unexpected LocationID: %q", locID)
	}
	pkgID := PackageID("node", "npm", "typescript", "5.5.0", "/usr/lib/node_modules/typescript")
	if !strings.HasPrefix(pkgID, "node:npm:typescript:") || pkgID == PackageID("node", "npm", "typescript", "5.4.0", "/usr/lib/node_modules/typescript") {
		t.Fatalf("unexpected PackageID: %q", pkgID)
	}

	rt := NewRuntime(Paths{}, nil, nil, "test")
	l1 := rt.DownloadLock("/cache/a.zip")
	l2 := rt.DownloadLock("/cache/a.zip")
	l3 := rt.DownloadLock("/cache/b.zip")
	if l1 != l2 || l1 == l3 {
		t.Fatalf("DownloadLock must return the same mutex per path")
	}
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = rt.DownloadLock("/cache/a.zip")
			_ = rt.Getenv("ANY")
			rt.SetOverrides(map[string]string{"X": "1"})
		}()
	}
	wg.Wait()

	ap := Paths{ConfigDir: "c", DataDir: "d"}.AppPaths()
	if ap.ConfigDir != "c" || ap.DataDir != "d" {
		t.Fatalf("AppPaths = %+v", ap)
	}
}

func TestRuntimeEffectiveEnvOverlay(t *testing.T) {
	t.Setenv("LAMBDA_TEST_OVERLAY_A", "process-a")
	t.Setenv("LAMBDA_TEST_OVERLAY_B", "process-b")
	t.Setenv("LAMBDA_TEST_OVERLAY_C", "process-c")
	rt := NewRuntime(Paths{Home: t.TempDir()}, NoopExecutor{}, nil, "test")
	rt.SetSelected("fake", domain.Installation{
		ID: "fake:1",
		Activation: &domain.Activation{
			PathDirs: []string{"/bin"},
			Env: map[string]string{
				"LAMBDA_TEST_OVERLAY_A": "selection-a",
				"LAMBDA_TEST_OVERLAY_B": "selection-b",
			},
		},
	})
	rt.SetOverrides(map[string]string{
		"LAMBDA_TEST_OVERLAY_B": "override-b",
		"LAMBDA_TEST_OVERLAY_C": "",
		"LAMBDA_TEST_OVERLAY_D": "override-d",
	})
	overlay := rt.EnvOverlay()
	if overlay["LAMBDA_TEST_OVERLAY_A"] != "selection-a" ||
		overlay["LAMBDA_TEST_OVERLAY_B"] != "override-b" ||
		overlay["LAMBDA_TEST_OVERLAY_C"] != "" ||
		overlay["LAMBDA_TEST_OVERLAY_D"] != "override-d" {
		t.Fatalf("EnvOverlay = %+v", overlay)
	}
	overlay["LAMBDA_TEST_OVERLAY_A"] = "mutated"
	if rt.EnvOverlay()["LAMBDA_TEST_OVERLAY_A"] != "selection-a" {
		t.Fatalf("EnvOverlay must return a copy")
	}
	env := map[string]string{}
	for _, kv := range rt.EffectiveEnv() {
		k, v, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		env[k] = v
	}
	if env["LAMBDA_TEST_OVERLAY_A"] != "selection-a" ||
		env["LAMBDA_TEST_OVERLAY_B"] != "override-b" ||
		env["LAMBDA_TEST_OVERLAY_D"] != "override-d" {
		t.Fatalf("EffectiveEnv = %+v", env)
	}
	if _, ok := env["LAMBDA_TEST_OVERLAY_C"]; ok {
		t.Fatalf("empty overlay value must remove variable from EffectiveEnv: %+v", env)
	}
	base := map[string]string{}
	for _, kv := range rt.BaseEnv() {
		if k, v, ok := strings.Cut(kv, "="); ok {
			base[k] = v
		}
	}
	if base["LAMBDA_TEST_OVERLAY_B"] != "process-b" {
		t.Fatalf("BaseEnv must stay the unmodified process environment: %q", base["LAMBDA_TEST_OVERLAY_B"])
	}
}

func TestRuntimeUserEnvUpdaterField(t *testing.T) {
	rt := NewRuntime(Paths{Home: t.TempDir()}, NoopExecutor{}, nil, "test")
	called := false
	rt.UserEnv = func(ctx context.Context, update UserEnvUpdate) ([]string, error) {
		called = true
		if update.Set["GOPATH"] != "/new" || len(update.Unset) != 1 || update.Unset[0] != "GOBIN" || update.Reason != "test" {
			t.Errorf("unexpected update: %+v", update)
		}
		return []string{"/env-file"}, nil
	}
	paths, err := rt.UserEnv(context.Background(), UserEnvUpdate{Set: map[string]string{"GOPATH": "/new"}, Unset: []string{"GOBIN"}, Reason: "test"})
	if err != nil || !called || len(paths) != 1 || paths[0] != "/env-file" {
		t.Fatalf("UserEnv call = (%v, %v), called=%v", paths, err, called)
	}
}
