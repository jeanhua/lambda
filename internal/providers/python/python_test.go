package python

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
	"github.com/jeanhua/lambda/internal/planner"
)

var testNow = time.Date(2026, 2, 3, 4, 5, 6, 0, time.UTC)

type fakeExecutor struct {
	look map[string]string
	run  func(req core.ExecRequest) (core.ExecResult, error)
}

func (f *fakeExecutor) LookPath(file string) (string, error) {
	if p, ok := f.look[file]; ok && p != "" {
		return p, nil
	}
	return "", fmt.Errorf("executable file not found in PATH: %s", file)
}

func (f *fakeExecutor) Run(ctx context.Context, req core.ExecRequest) (core.ExecResult, error) {
	if err := ctx.Err(); err != nil {
		return core.ExecResult{}, err
	}
	if f.run != nil {
		return f.run(req)
	}
	return core.ExecResult{ExitCode: 1}, fmt.Errorf("unexpected command: %s %v", req.Command, req.Args)
}

func key(command string, args ...string) string {
	return command + "|" + strings.Join(args, " ")
}

func outputHandler(outputs map[string]string) func(core.ExecRequest) (core.ExecResult, error) {
	return func(req core.ExecRequest) (core.ExecResult, error) {
		if out, ok := outputs[key(req.Command, req.Args...)]; ok {
			return core.ExecResult{Stdout: out}, nil
		}
		return core.ExecResult{ExitCode: 1}, fmt.Errorf("unexpected command: %s %v", req.Command, req.Args)
	}
}

func writeTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func newTestRuntime(t *testing.T, exec core.Executor, client *http.Client) (*core.Runtime, core.Paths) {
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
	}
	for _, dir := range []string{paths.Home, paths.DataDir, paths.ManagedDir, paths.DownloadsDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", dir, err)
		}
	}
	rt := core.NewRuntime(paths, exec, client, "test")
	rt.GOOS = "windows"
	rt.GOARCH = "amd64"
	rt.Now = func() time.Time { return testNow }
	rt.SetOverrides(map[string]string{
		"PYTHONHOME":        "",
		"ProgramFiles":      "",
		"PROGRAMFILES":      "",
		"ProgramW6432":      "",
		"ProgramFiles(x86)": "",
		"LOCALAPPDATA":      "",
		"LocalAppData":      "",
		"SystemDrive":       "",
		"XDG_CACHE_HOME":    "",
		"XDG_DATA_HOME":     "",
	})
	return rt, paths
}

func makePythonRoot(t *testing.T, root, goos string, withPip bool) (exe, pip string) {
	t.Helper()
	exe = pythonExecutablePath(root, goos)
	writeTestFile(t, exe, "stub-python")
	if withPip {
		if isWindows(goos) {
			pip = filepath.Join(root, "Scripts", "pip.exe")
		} else {
			pip = filepath.Join(root, "bin", "pip3")
		}
		writeTestFile(t, pip, "stub-pip")
	}
	return exe, pip
}

func makeTarGz(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	dirs := map[string]bool{}
	for name := range files {
		parent := filepath.ToSlash(filepath.Dir(name))
		for parent != "." && parent != "/" && !dirs[parent] {
			dirs[parent] = true
			parent = filepath.ToSlash(filepath.Dir(parent))
		}
	}
	for dir := range dirs {
		if err := tw.WriteHeader(&tar.Header{Name: dir + "/", Mode: 0o755, Typeflag: tar.TypeDir}); err != nil {
			t.Fatalf("tar dir header: %v", err)
		}
	}
	for name, content := range files {
		hdr := &tar.Header{Name: name, Mode: 0o755, Size: int64(len(content)), Typeflag: tar.TypeReg}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatalf("tar header: %v", err)
		}
		if _, err := tw.Write([]byte(content)); err != nil {
			t.Fatalf("tar write: %v", err)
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

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func TestDetectManagedPathAndScanDirWithoutEnv(t *testing.T) {
	exec := &fakeExecutor{look: map[string]string{}}
	rt, paths := newTestRuntime(t, exec, nil)

	managedRootDir := filepath.Join(paths.ManagedDir, "python", "3.12.7")
	managedExe, managedPip := makePythonRoot(t, managedRootDir, "windows", true)
	pathRootDir := filepath.Join(tempDir(t), "path-python")
	pathExe, pathPip := makePythonRoot(t, pathRootDir, "windows", true)
	exec.look["python"] = pathExe

	customParent := tempDir(t)
	customRoot := filepath.Join(customParent, "py311")
	customExe, _ := makePythonRoot(t, customRoot, "windows", false)
	rt.SetScanDirs(map[string][]string{providerID: {customParent}})

	exec.run = outputHandler(map[string]string{
		key(managedExe, "--version"): "Python 3.12.7\n",
		key(pathExe, "--version"):    "Python 3.11.9\n",
		key(customExe, "--version"):  "Python 3.10.13\n",
		key(managedPip, "--version"): "pip 24.2 from " + managedRootDir + " (python 3.12)\n",
		key(pathPip, "--version"):    "pip 24.0 from " + pathRootDir + " (python 3.11)\n",
	})

	p := &Provider{ReleasesURL: "http://invalid.invalid/releases"}
	det, err := p.Detect(context.Background(), rt)
	if err != nil {
		t.Fatalf("Detect: %v", err)
	}
	if !det.Found || len(det.Installations) != 3 {
		t.Fatalf("Found=%v installations=%d: %+v", det.Found, len(det.Installations), det.Installations)
	}
	if !det.ScannedAt.Equal(testNow) {
		t.Errorf("ScannedAt = %v", det.ScannedAt)
	}
	var active, managed, custom *domain.Installation
	for i := range det.Installations {
		inst := &det.Installations[i]
		if inst.Active {
			active = inst
		}
		switch inst.Source {
		case sourceManaged:
			managed = inst
		case sourceCustom:
			custom = inst
		}
	}
	if active == nil || active.Path != resolveCanonicalPath(pathRootDir) || active.Version != "3.11.9" {
		t.Fatalf("active = %+v", active)
	}
	if det.ActiveID != active.ID {
		t.Errorf("ActiveID = %q, want %q", det.ActiveID, active.ID)
	}
	if managed == nil || managed.Version != "3.12.7" || !managed.Managed || managed.Path != resolveCanonicalPath(managedRootDir) {
		t.Fatalf("managed = %+v", managed)
	}
	if managed.Executable != resolveCanonicalPath(managedExe) {
		t.Errorf("managed exe = %q", managed.Executable)
	}
	if managed.Activation == nil || len(managed.Activation.PathDirs) != 1 || managed.Activation.PathDirs[0] != managedRootDir {
		t.Errorf("managed activation = %+v", managed.Activation)
	}
	if custom == nil || custom.Version != "3.10.13" || custom.Source != sourceCustom || custom.Active {
		t.Fatalf("custom = %+v", custom)
	}
	hasPip := false
	for _, tool := range det.Tools {
		if tool.ID == "pip" && tool.Version == "24.0" {
			hasPip = true
		}
	}
	if !hasPip {
		t.Errorf("Tools = %+v, want active pip", det.Tools)
	}
	if det.Details["pipCache"] != pipCacheDir(rt) {
		t.Errorf("Details[pipCache] = %q, want %q", det.Details["pipCache"], pipCacheDir(rt))
	}

	// Without PATH, PYTHONHOME or managed installs, a manual scan directory is still enough.
	exec2 := &fakeExecutor{look: map[string]string{}}
	rt2, _ := newTestRuntime(t, exec2, nil)
	custom2 := filepath.Join(tempDir(t), "nested", "python311")
	custom2Exe, _ := makePythonRoot(t, custom2, "windows", false)
	rt2.SetScanDirs(map[string][]string{providerID: {filepath.Dir(custom2)}})
	exec2.run = outputHandler(map[string]string{key(custom2Exe, "--version"): "Python 3.11.9\n"})
	det2, err := p.Detect(context.Background(), rt2)
	if err != nil {
		t.Fatalf("Detect scan dir: %v", err)
	}
	if !det2.Found || len(det2.Installations) != 1 {
		t.Fatalf("scan-dir-only installations = %+v", det2.Installations)
	}
	if det2.Installations[0].Source != sourceCustom || det2.Installations[0].Version != "3.11.9" {
		t.Errorf("scan-dir installation = %+v", det2.Installations[0])
	}
}

func newReleaseServer(t *testing.T, releasesFn func(baseURL string) []githubRelease, files map[string][]byte) *httptest.Server {
	t.Helper()
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/releases":
			rels := releasesFn(srv.URL)
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(rels)
		default:
			if body, ok := files[r.URL.Path]; ok {
				_, _ = w.Write(body)
				return
			}
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestListVersionsAndResolve(t *testing.T) {
	archive := makeTarGz(t, map[string]string{"python/python.exe": "py"})
	sha := sha256Hex(archive)
	rels := func(base string) []githubRelease {
		asset := func(version, triple string) githubAsset {
			name := "cpython-" + version + "+20241016-" + triple + "-install_only.tar.gz"
			return githubAsset{
				Name:               name,
				BrowserDownloadURL: base + "/files/" + name,
				Digest:             "sha256:" + sha,
				Size:               int64(len(archive)),
			}
		}
		return []githubRelease{
			{
				TagName:     "20241016",
				PublishedAt: "2024-10-16T12:00:00Z",
				Assets: []githubAsset{
					asset("3.13.0rc1", "x86_64-pc-windows-msvc"),
					asset("3.12.7", "x86_64-pc-windows-msvc"),
					asset("3.12.7", "aarch64-unknown-linux-gnu"),
					asset("3.11.9", "x86_64-pc-windows-msvc"),
				},
			},
		}
	}
	var files map[string][]byte
	var srv *httptest.Server
	srv = newReleaseServer(t, rels, files)
	_ = srv
	// Build file map with dynamic names after server exists.
	files = map[string][]byte{}
	for _, rel := range rels(srv.URL) {
		for _, asset := range rel.Assets {
			if strings.HasSuffix(asset.Name, "x86_64-pc-windows-msvc-install_only.tar.gz") {
				files["/files/"+asset.Name] = archive
			}
		}
	}
	srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/releases" {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(rels(srv.URL))
			return
		}
		if body, ok := files[r.URL.Path]; ok {
			_, _ = w.Write(body)
			return
		}
		http.NotFound(w, r)
	})

	exec := &fakeExecutor{look: map[string]string{}}
	rt, _ := newTestRuntime(t, exec, srv.Client())
	p := &Provider{ReleasesURL: srv.URL + "/releases"}

	versions, err := p.ListVersions(context.Background(), rt)
	if err != nil {
		t.Fatalf("ListVersions: %v", err)
	}
	if len(versions) != 3 {
		t.Fatalf("versions = %+v, want 3 host versions", versions)
	}
	if versions[0].Version != "3.13.0rc1" || !versions[0].Prerelease {
		t.Errorf("versions[0] = %+v", versions[0])
	}
	if versions[1].Version != "3.12.7" || !versions[1].Latest || versions[1].Prerelease {
		t.Errorf("versions[1] = %+v, want latest stable", versions[1])
	}
	if versions[1].ReleaseDate != "2024-10-16" {
		t.Errorf("ReleaseDate = %q", versions[1].ReleaseDate)
	}
	if versions[2].Version != "3.11.9" || versions[2].Latest {
		t.Errorf("versions[2] = %+v", versions[2])
	}

	for _, tc := range []struct {
		req  string
		want string
	}{
		{"", "3.12.7"},
		{"latest", "3.12.7"},
		{"3.12", "3.12.7"},
		{"python 3.12.7", "3.12.7"},
		{"3.13.0rc1", "3.13.0rc1"},
	} {
		plan, err := p.PlanInstall(context.Background(), rt, domain.InstallRequest{Version: tc.req})
		if err != nil {
			t.Fatalf("PlanInstall(%q): %v", tc.req, err)
		}
		if plan.Target == nil || plan.Target.Version != tc.want {
			t.Errorf("PlanInstall(%q) target = %+v, want %s", tc.req, plan.Target, tc.want)
		}
	}
	if _, err := p.PlanInstall(context.Background(), rt, domain.InstallRequest{Version: "2.7"}); err == nil {
		t.Errorf("expected error for unknown version")
	}
}

func TestPlanInstallApplyAndChecksumFailure(t *testing.T) {
	archive := makeTarGz(t, map[string]string{
		"python/python.exe":      "stub-python",
		"python/Lib/os.py":       "# os",
		"python/Scripts/pip.exe": "stub-pip",
	})
	goodSHA := sha256Hex(archive)
	bad := []byte("corrupted bytes")
	var srv *httptest.Server
	relFn := func(base string) []githubRelease {
		return []githubRelease{{
			TagName:     "20241016",
			PublishedAt: "2024-10-16T00:00:00Z",
			Assets: []githubAsset{
				{
					Name:               "cpython-3.12.7+20241016-x86_64-pc-windows-msvc-install_only.tar.gz",
					BrowserDownloadURL: base + "/files/good.tar.gz",
					Digest:             "sha256:" + goodSHA,
					Size:               int64(len(archive)),
				},
				{
					Name:               "cpython-3.14.0rc1+20241016-x86_64-pc-windows-msvc-install_only.tar.gz",
					BrowserDownloadURL: base + "/files/bad.tar.gz",
					Digest:             "sha256:" + strings.Repeat("a", 64),
				},
			},
		}}
	}
	srv = newReleaseServer(t, relFn, map[string][]byte{
		"/files/good.tar.gz": archive,
		"/files/bad.tar.gz":  bad,
	})

	exec := &fakeExecutor{look: map[string]string{}}
	rt, paths := newTestRuntime(t, exec, srv.Client())
	p := &Provider{ReleasesURL: srv.URL + "/releases"}

	plan, err := p.PlanInstall(context.Background(), rt, domain.InstallRequest{Version: "", Activate: true})
	if err != nil {
		t.Fatalf("PlanInstall: %v", err)
	}
	target := filepath.Join(paths.ManagedDir, "python", "3.12.7")
	if plan.Target == nil || plan.Target.Path != target {
		t.Fatalf("Target = %+v, want path %s", plan.Target, target)
	}
	if !plan.ActivateAfter {
		t.Errorf("ActivateAfter = false")
	}
	if len(plan.Warnings) == 0 || !strings.Contains(strings.Join(plan.Warnings, "\n"), "激活") {
		t.Errorf("Warnings = %v", plan.Warnings)
	}
	if plan.Target.Executable != filepath.Join(target, "python.exe") {
		t.Errorf("Target.Executable = %q", plan.Target.Executable)
	}
	if plan.Target.Activation == nil || plan.Target.Activation.PathDirs[0] != target {
		t.Errorf("Target.Activation = %+v", plan.Target.Activation)
	}
	if !plan.CreatedAt.Equal(testNow) {
		t.Errorf("CreatedAt = %v", plan.CreatedAt)
	}
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Fatalf("target should not exist after planning")
	}

	res, err := plan.Apply(context.Background(), planner.NopReporter{})
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if res.Message == "" || res.Outputs["version"] != "3.12.7" {
		t.Errorf("result = %+v", res)
	}
	if !isRegularFile(filepath.Join(target, "python.exe")) {
		t.Fatalf("installed executable missing under %s", target)
	}
	if !isRegularFile(filepath.Join(paths.DownloadsDir, "python", "cpython-3.12.7+20241016-x86_64-pc-windows-msvc-install_only.tar.gz")) {
		t.Errorf("cached archive missing")
	}

	if _, err := p.PlanInstall(context.Background(), rt, domain.InstallRequest{Version: "3.12.7"}); err == nil {
		t.Errorf("expected error when target already exists")
	}

	badPlan, err := p.PlanInstall(context.Background(), rt, domain.InstallRequest{Version: "3.14.0rc1"})
	if err != nil {
		t.Fatalf("PlanInstall bad: %v", err)
	}
	badTarget := filepath.Join(paths.ManagedDir, "python", "3.14.0rc1")
	if _, err := badPlan.Apply(context.Background(), planner.NopReporter{}); err == nil || !strings.Contains(err.Error(), "SHA-256") {
		t.Fatalf("bad archive Apply error = %v, want SHA-256 failure", err)
	}
	if _, err := os.Stat(badTarget); !os.IsNotExist(err) {
		t.Errorf("failed install left target directory")
	}
	staging, _ := filepath.Glob(filepath.Join(paths.ManagedDir, "python", ".3.14.0rc1.staging-*"))
	if len(staging) != 0 {
		t.Errorf("staging directories leaked: %v", staging)
	}
	if _, err := os.Stat(filepath.Join(paths.DownloadsDir, "python", "cpython-3.14.0rc1+20241016-x86_64-pc-windows-msvc-install_only.tar.gz")); !os.IsNotExist(err) {
		t.Errorf("corrupted archive should be removed from cache")
	}
}

func TestPlanInstallCustomRoot(t *testing.T) {
	archive := makeTarGz(t, map[string]string{"python/python.exe": "stub-python"})
	sha := sha256Hex(archive)
	relFn := func(base string) []githubRelease {
		return []githubRelease{{
			TagName:     "20241016",
			PublishedAt: "2024-10-16T00:00:00Z",
			Assets: []githubAsset{{
				Name:               "cpython-3.12.7+20241016-x86_64-pc-windows-msvc-install_only.tar.gz",
				BrowserDownloadURL: base + "/files/good.tar.gz",
				Digest:             "sha256:" + sha,
				Size:               int64(len(archive)),
			}},
		}}
	}
	srv := newReleaseServer(t, relFn, map[string][]byte{"/files/good.tar.gz": archive})
	rt, _ := newTestRuntime(t, &fakeExecutor{look: map[string]string{}}, srv.Client())
	p := &Provider{ReleasesURL: srv.URL + "/releases"}
	customRoot := filepath.Join(t.TempDir(), "custom-python")
	target := filepath.Join(customRoot, "3.12.7")

	plan, err := p.PlanInstall(context.Background(), rt, domain.InstallRequest{Version: "3.12.7", InstallRoot: customRoot})
	if err != nil {
		t.Fatalf("PlanInstall: %v", err)
	}
	if plan.Target == nil || plan.Target.Path != target || plan.Target.Managed {
		t.Fatalf("Target = %+v", plan.Target)
	}
	if plan.RegisterScanDir != customRoot {
		t.Errorf("RegisterScanDir = %q, want %q", plan.RegisterScanDir, customRoot)
	}
	if !strings.Contains(strings.Join(plan.Warnings, "\n"), customRoot) {
		t.Errorf("Warnings missing custom root note: %v", plan.Warnings)
	}
	if _, err := os.Stat(customRoot); !os.IsNotExist(err) {
		t.Fatalf("planning must not create custom root: %v", err)
	}
	if _, err := plan.Apply(context.Background(), planner.NopReporter{}); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if !isRegularFile(filepath.Join(target, "python.exe")) {
		t.Fatalf("installed executable missing under %s", target)
	}
	if _, err := os.Stat(filepath.Join(rt.Paths.ManagedDir, "python")); !os.IsNotExist(err) {
		t.Errorf("managed provider root should not be created for custom install: %v", err)
	}
}

func TestUpgradeAndUninstall(t *testing.T) {
	archive := makeTarGz(t, map[string]string{"python/python.exe": "stub"})
	sha := sha256Hex(archive)
	relFn := func(base string) []githubRelease {
		return []githubRelease{{
			TagName:     "20241016",
			PublishedAt: "2024-10-16T00:00:00Z",
			Assets: []githubAsset{{
				Name:               "cpython-3.13.0+20241016-x86_64-pc-windows-msvc-install_only.tar.gz",
				BrowserDownloadURL: base + "/files/good.tar.gz",
				Digest:             "sha256:" + sha,
				Size:               int64(len(archive)),
			}},
		}}
	}
	srv := newReleaseServer(t, relFn, map[string][]byte{"/files/good.tar.gz": archive})
	rt, paths := newTestRuntime(t, &fakeExecutor{look: map[string]string{}}, srv.Client())
	p := &Provider{ReleasesURL: srv.URL + "/releases"}

	oldDir := filepath.Join(paths.ManagedDir, "python", "3.12.7")
	makePythonRoot(t, oldDir, "windows", true)
	inst := domain.Installation{
		Provider: providerID, Version: "3.12.7", Path: oldDir, Managed: true, Active: true, Selected: true,
	}
	up, err := p.PlanUpgrade(context.Background(), rt, inst)
	if err != nil {
		t.Fatalf("PlanUpgrade: %v", err)
	}
	if up.Operation != "upgrade" || up.Target == nil || up.Target.Version != "3.13.0" {
		t.Errorf("upgrade plan = %+v", up.Plan)
	}
	if !up.ActivateAfter {
		t.Errorf("ActivateAfter = false, want true for active install")
	}
	if !strings.Contains(strings.Join(up.Warnings, "\n"), "旧版本") {
		t.Errorf("Warnings = %v", up.Warnings)
	}
	atLatest := inst
	atLatest.Version = "3.13.0"
	if _, err := p.PlanUpgrade(context.Background(), rt, atLatest); !errors.Is(err, ErrAlreadyLatest) {
		t.Errorf("PlanUpgrade latest err = %v, want ErrAlreadyLatest", err)
	}
	notManaged := inst
	notManaged.Managed = false
	if _, err := p.PlanUpgrade(context.Background(), rt, notManaged); err == nil {
		t.Errorf("expected error for non-managed upgrade")
	}

	active := inst
	if _, err := p.PlanUninstall(context.Background(), rt, active); err == nil || !strings.Contains(err.Error(), "激活") {
		t.Errorf("active uninstall err = %v", err)
	}
	nonManaged := domain.Installation{Provider: providerID, Version: "3.12.7", Path: oldDir}
	if _, err := p.PlanUninstall(context.Background(), rt, nonManaged); err == nil {
		t.Errorf("expected error for non-managed uninstall")
	}
	outside := domain.Installation{Provider: providerID, Version: "3.12.7", Path: filepath.Join(tempDir(t), "python"), Managed: true}
	if _, err := p.PlanUninstall(context.Background(), rt, outside); err == nil {
		t.Errorf("expected error for path outside managed root")
	}

	idle := inst
	idle.Active = false
	idle.Selected = false
	un, err := p.PlanUninstall(context.Background(), rt, idle)
	if err != nil {
		t.Fatalf("PlanUninstall: %v", err)
	}
	if !un.Destructive || un.Operation != "uninstall" || !strings.Contains(un.Title, "3.12.7") {
		t.Errorf("uninstall plan = %+v", un.Plan)
	}
	if _, err := un.Apply(context.Background(), planner.NopReporter{}); err != nil {
		t.Fatalf("uninstall Apply: %v", err)
	}
	if _, err := os.Stat(oldDir); !os.IsNotExist(err) {
		t.Errorf("old dir still exists after uninstall")
	}
}

func TestDetectSkipsWindowsAppsAliases(t *testing.T) {
	exec := &fakeExecutor{look: map[string]string{}}
	rt, _ := newTestRuntime(t, exec, nil)
	local := filepath.Join(tempDir(t), "LocalAppData")
	rt.SetOverrides(map[string]string{
		"PYTHONHOME":        "",
		"ProgramFiles":      "",
		"PROGRAMFILES":      "",
		"ProgramW6432":      "",
		"ProgramFiles(x86)": "",
		"LOCALAPPDATA":      local,
		"LocalAppData":      "",
		"SystemDrive":       "",
		"XDG_CACHE_HOME":    "",
		"XDG_DATA_HOME":     "",
	})
	aliasRoot := filepath.Join(local, "Microsoft", "WindowsApps")
	aliasExe := filepath.Join(aliasRoot, "python.exe")
	writeTestFile(t, aliasExe, "store-alias")
	exec.look["python"] = aliasExe
	exec.look["python3"] = aliasExe
	exec.run = outputHandler(map[string]string{key(aliasExe, "--version"): "Python 3.12.5\n"})
	rt.SetScanDirs(map[string][]string{providerID: {aliasRoot}})

	p := &Provider{}
	det, err := p.Detect(context.Background(), rt)
	if err != nil {
		t.Fatalf("Detect: %v", err)
	}
	if det.Found || len(det.Installations) != 0 {
		t.Fatalf("WindowsApps alias must not be detected as an installation: %+v", det.Installations)
	}
	if det.Details["pathPython"] != "" {
		t.Errorf("pathPython = %q, want empty for WindowsApps alias", det.Details["pathPython"])
	}
}

func TestPlanUninstallManualRejectsWindowsApps(t *testing.T) {
	rt, _ := newTestRuntime(t, &fakeExecutor{look: map[string]string{}}, nil)
	p := &Provider{}
	aliasRoot := filepath.Join(tempDir(t), "AppData", "Local", "Microsoft", "WindowsApps")
	writeTestFile(t, filepath.Join(aliasRoot, "python.exe"), "store-alias")
	inst := domain.Installation{
		Provider: providerID,
		Name:     providerName,
		Version:  unknownVersion,
		Path:     aliasRoot,
		Managed:  false,
	}
	plan, err := p.PlanUninstall(context.Background(), rt, inst)
	if err == nil {
		t.Fatalf("expected rejection for WindowsApps path, got plan %+v", plan.Plan)
	}
	if plan != nil {
		t.Fatalf("expected no plan for WindowsApps path, got %+v", plan.Plan)
	}
	if !strings.Contains(err.Error(), "系统目录") {
		t.Errorf("error = %v, want system directory rejection", err)
	}
}

func TestPlanUninstallManualNonManaged(t *testing.T) {
	rt, _ := newTestRuntime(t, &fakeExecutor{look: map[string]string{}}, nil)
	p := &Provider{}
	external := filepath.Join(t.TempDir(), "external-python")
	writeTestFile(t, filepath.Join(external, "python.exe"), "stub-python")
	inst := domain.Installation{
		Provider: providerID,
		Name:     "Python 3.12.7",
		Version:  "3.12.7",
		Path:     external,
		Managed:  false,
		Active:   true,
	}
	plan, err := p.PlanUninstall(context.Background(), rt, inst)
	if err != nil {
		t.Fatalf("PlanUninstall: %v", err)
	}
	if !plan.Manual || !plan.Destructive || plan.Operation != "uninstall" || plan.Provider != providerID {
		t.Errorf("manual plan metadata = %+v", plan.Plan)
	}
	if len(plan.Commands) != 1 || !strings.Contains(plan.Commands[0], external) {
		t.Errorf("Commands = %v", plan.Commands)
	}
	if !strings.Contains(strings.Join(plan.Warnings, "\n"), "激活") {
		t.Errorf("Warnings missing active note: %v", plan.Warnings)
	}
	var me planner.ErrManualAction
	if _, err := plan.Apply(context.Background(), planner.NopReporter{}); !errors.As(err, &me) {
		t.Errorf("Apply error = %v, want ErrManualAction", err)
	}
	if _, err := os.Stat(external); err != nil {
		t.Errorf("manual plan must not delete external dir: %v", err)
	}
}

func TestStorageAndDiagnose(t *testing.T) {
	rt, _ := newTestRuntime(t, &fakeExecutor{look: map[string]string{}}, nil)
	local := filepath.Join(tempDir(t), "local")
	rt.SetOverrides(map[string]string{"LOCALAPPDATA": local})
	p := &Provider{}
	locs, err := p.StorageLocations(context.Background(), rt)
	if err != nil {
		t.Fatalf("StorageLocations: %v", err)
	}
	wantPath := filepath.Join(local, "pip", "Cache")
	if len(locs) != 1 || locs[0].Path != wantPath || !locs[0].Cleanable || locs[0].Risk != "low" {
		t.Fatalf("locations = %+v, want %s", locs, wantPath)
	}
	if locs[0].Exists {
		t.Errorf("Exists = true for missing cache")
	}
	writeTestFile(t, filepath.Join(wantPath, "x"), "x")
	locs, _ = p.StorageLocations(context.Background(), rt)
	if !locs[0].Exists {
		t.Errorf("Exists = false after creating cache")
	}

	badFinding, err := p.Diagnose(context.Background(), rt, domain.Detection{
		Provider: providerID,
		Details:  map[string]string{"pythonHome": "/missing/python", "pythonHomeValid": "false"},
	})
	if err != nil {
		t.Fatalf("Diagnose: %v", err)
	}
	if len(badFinding) < 2 {
		t.Fatalf("findings = %+v, want invalid home and not found", badFinding)
	}
	if !hasFinding(badFinding, "python.pythonhome.invalid", "warning") || !hasFinding(badFinding, "python.not_found", "info") {
		t.Errorf("findings = %+v", badFinding)
	}
	pipFindings, _ := p.Diagnose(context.Background(), rt, domain.Detection{
		Provider:      providerID,
		Found:         true,
		Installations: []domain.Installation{{Path: "/x", Version: "3.12.7"}},
	})
	if !hasFinding(pipFindings, "python.pip.missing", "warning") {
		t.Errorf("expected pip missing warning, got %+v", pipFindings)
	}
	okFindings, _ := p.Diagnose(context.Background(), rt, domain.Detection{
		Provider:      providerID,
		Found:         true,
		Installations: []domain.Installation{{Path: "/x", Version: "3.12.7"}},
		Tools:         []domain.Tool{{ID: "pip"}},
	})
	if len(okFindings) != 0 {
		t.Errorf("expected no findings, got %+v", okFindings)
	}
}

func hasFinding(findings []domain.Finding, id, severity string) bool {
	for _, f := range findings {
		if f.ID == id && f.Severity == severity {
			return true
		}
	}
	return false
}

func TestNormalizeAndCompareVersions(t *testing.T) {
	if got := NormalizeVersion("Python 3.12.7"); got != "3.12.7" {
		t.Errorf("NormalizeVersion = %q", got)
	}
	if got := NormalizeVersion("cpython-3.13.0rc1"); got != "3.13.0rc1" {
		t.Errorf("NormalizeVersion cpython = %q", got)
	}
	if CompareVersions("3.13.0", "3.13.0rc1") <= 0 {
		t.Errorf("final release should be newer than rc")
	}
	if CompareVersions("3.12.7", "3.11.9") <= 0 {
		t.Errorf("3.12.7 should be newer than 3.11.9")
	}
	if !IsPrerelease("3.14.0a1") || IsPrerelease("3.12.7") {
		t.Errorf("IsPrerelease mismatch")
	}
	if got := parseSHA256Digest("sha256:" + strings.Repeat("A", 64)); got != strings.Repeat("a", 64) {
		t.Errorf("parseSHA256Digest = %q", got)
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
