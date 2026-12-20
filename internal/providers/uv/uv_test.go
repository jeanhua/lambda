package uv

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
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
)

var testNow = time.Date(2026, 12, 18, 1, 2, 3, 0, time.UTC)

type fakeExecutor struct {
	look map[string]string
	run  func(context.Context, core.ExecRequest) (core.ExecResult, error)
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
		return f.run(ctx, req)
	}
	return core.ExecResult{ExitCode: 1}, fmt.Errorf("unexpected command: %s %v", req.Command, req.Args)
}

func execKey(command string, args ...string) string {
	return command + "|" + strings.Join(args, " ")
}

func outputHandler(outputs map[string]string) func(context.Context, core.ExecRequest) (core.ExecResult, error) {
	return func(_ context.Context, req core.ExecRequest) (core.ExecResult, error) {
		if out, ok := outputs[execKey(req.Command, req.Args...)]; ok {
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
	root := resolveCanonicalPath(t.TempDir())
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
	rt.SetOverrides(hermeticTestEnv(nil))
	return rt, paths
}

// hermeticTestEnv returns the environment overrides that shield tests from the
// real process environment, optionally layering extra values on top.
func hermeticTestEnv(extra map[string]string) map[string]string {
	values := map[string]string{
		"HOME":                     "",
		"APPDATA":                  "",
		"AppData":                  "",
		"LOCALAPPDATA":             "",
		"LocalAppData":             "",
		"XDG_CONFIG_HOME":          "",
		"XDG_CACHE_HOME":           "",
		"UV_CONFIG_FILE":           "",
		"UV_CACHE_DIR":             "",
		"UV_INSTALL_DIR":           "",
		"UV_DEFAULT_INDEX":         "",
		"UV_INDEX_URL":             "",
		"UV_PYTHON_INSTALL_MIRROR": "",
	}
	for k, v := range extra {
		values[k] = v
	}
	return values
}

func setTestEnv(rt *core.Runtime, values map[string]string) {
	merged := rt.Overrides()
	for k, v := range values {
		merged[k] = v
	}
	rt.SetOverrides(merged)
}

func makeUVZip(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, content := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatalf("zip create %s: %v", name, err)
		}
		if _, err := w.Write([]byte(content)); err != nil {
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

func makeFakeArchive(t *testing.T, files map[string]string) (data []byte, sum string) {
	t.Helper()
	data = makeUVZip(t, files)
	return data, sha256Hex(data)
}

func newReleaseServer(t *testing.T, archive []byte, sum string, assetName string, downloadHits *int32) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	var srv *httptest.Server
	mux.HandleFunc("/releases", func(w http.ResponseWriter, r *http.Request) {
		releases := []githubRelease{{
			TagName:     "v0.14.0",
			PublishedAt: "2026-12-17T00:00:00Z",
			Assets: []githubAsset{{
				Name:               assetName,
				BrowserDownloadURL: srv.URL + "/download/" + assetName,
				Digest:             "sha256:" + sum,
				Size:               int64(len(archive)),
			}},
		}}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(releases)
	})
	mux.HandleFunc("/download/", func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, ".sha256") {
			w.Write([]byte(sum + "  " + assetName + "\n"))
			return
		}
		if archive != nil {
			if downloadHits != nil {
				atomic.AddInt32(downloadHits, 1)
			}
			_, _ = w.Write(archive)
			return
		}
		http.NotFound(w, r)
	})
	srv = httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func TestDetectManagedPathEnvAndScanDir(t *testing.T) {
	exec := &fakeExecutor{look: map[string]string{}}
	rt, paths := newTestRuntime(t, exec, nil)

	managedDir := filepath.Join(paths.ManagedDir, "uv", "0.14.0")
	managedExe := filepath.Join(managedDir, "uv.exe")
	writeTestFile(t, managedExe, "stub-uv-014")
	writeTestFile(t, filepath.Join(managedDir, "uvx.exe"), "stub-uvx")

	pathRoot := filepath.Join(resolveCanonicalPath(t.TempDir()), "path-uv")
	pathExe := filepath.Join(pathRoot, "uv.exe")
	writeTestFile(t, pathExe, "stub-uv-013")
	exec.look["uv"] = pathExe

	envRoot := filepath.Join(resolveCanonicalPath(t.TempDir()), "env-uv")
	envExe := filepath.Join(envRoot, "uv.exe")
	writeTestFile(t, envExe, "stub-uv-012")
	setTestEnv(rt, map[string]string{"UV_INSTALL_DIR": envRoot})

	customParent := resolveCanonicalPath(t.TempDir())
	customRoot := filepath.Join(customParent, "custom-uv")
	customExe := filepath.Join(customRoot, "uv.exe")
	writeTestFile(t, customExe, "stub-uv-011")
	rt.SetScanDirs(map[string][]string{providerID: {customParent}})

	exec.run = outputHandler(map[string]string{
		execKey(managedExe, "--version"): "uv 0.14.0 (abc123 2026-12-17)\n",
		execKey(pathExe, "--version"):    "uv 0.13.10 (def456 2026-11-01)\n",
		execKey(envExe, "--version"):     "uv 0.12.0 (ghi789 2026-10-01)\n",
		execKey(customExe, "--version"):  "uv 0.11.0 (jkl012 2026-09-01)\n",
	})

	det, err := (&Provider{ReleasesURL: "http://invalid.invalid/releases"}).Detect(context.Background(), rt)
	if err != nil {
		t.Fatalf("Detect: %v", err)
	}
	if !det.Found || len(det.Installations) != 4 {
		t.Fatalf("Found=%v installations=%d: %+v", det.Found, len(det.Installations), det.Installations)
	}
	if !det.ScannedAt.Equal(testNow) {
		t.Errorf("ScannedAt = %v", det.ScannedAt)
	}
	var active, managed, pathInst, custom, envInst *domain.Installation
	for i := range det.Installations {
		inst := &det.Installations[i]
		if inst.Active {
			active = inst
		}
		if inst.Managed {
			managed = inst
		}
		switch inst.Source {
		case sourcePath:
			pathInst = inst
		case sourceCustom:
			custom = inst
		case sourceInstallDir:
			envInst = inst
		}
	}
	if active == nil || active.Source != sourcePath || active.Version != "0.13.10" || active.Path != resolveCanonicalPath(pathRoot) {
		t.Fatalf("active = %+v", active)
	}
	if det.ActiveID != active.ID {
		t.Errorf("ActiveID = %q, want %q", det.ActiveID, active.ID)
	}
	if managed == nil || managed.Version != "0.14.0" || !managed.Managed || managed.Source != sourceManaged {
		t.Fatalf("managed = %+v", managed)
	}
	if managed.Executable != resolveCanonicalPath(managedExe) {
		t.Errorf("managed executable = %q", managed.Executable)
	}
	if pathInst == nil || pathInst.Managed {
		t.Fatalf("path installation = %+v", pathInst)
	}
	if envInst == nil || envInst.Version != "0.12.0" || envInst.Source != sourceInstallDir {
		t.Fatalf("env installation = %+v", envInst)
	}
	if custom == nil || custom.Version != "0.11.0" || custom.Source != sourceCustom {
		t.Fatalf("custom installation = %+v", custom)
	}
	if len(managed.Activation.PathDirs) != 1 || !core.SamePath(managed.Activation.PathDirs[0], managedDir) {
		t.Fatalf("activation = %+v", managed.Activation)
	}
	if det.Details["pathUV"] != resolveCanonicalPath(pathExe) || det.Details["uvInstallDir"] != cleanAbs(envRoot) || det.Details["uvInstallDirValid"] != "true" {
		t.Fatalf("details = %+v", det.Details)
	}
	if det.Details["activeVersion"] != "0.13.10" {
		t.Errorf("activeVersion detail = %q", det.Details["activeVersion"])
	}
	wantCache := filepath.Join(paths.Home, "AppData", "Local", "uv", "cache")
	if !core.SamePath(det.Details["uvCache"], wantCache) {
		t.Errorf("uvCache detail = %q, want %q", det.Details["uvCache"], wantCache)
	}
	if len(det.Issues) != 0 {
		t.Errorf("unexpected issues: %v", det.Issues)
	}
}

func TestDetectVersionFallbackAndInvalidInstallDir(t *testing.T) {
	exec := &fakeExecutor{look: map[string]string{}}
	rt, paths := newTestRuntime(t, exec, nil)
	managedDir := filepath.Join(paths.ManagedDir, "uv", "0.15.0")
	managedExe := filepath.Join(managedDir, "uv.exe")
	writeTestFile(t, managedExe, "stub")
	invalidDir := filepath.Join(t.TempDir(), "missing")
	setTestEnv(rt, map[string]string{"UV_INSTALL_DIR": invalidDir})

	det, err := (&Provider{}).Detect(context.Background(), rt)
	if err != nil {
		t.Fatalf("Detect: %v", err)
	}
	if len(det.Installations) != 1 {
		t.Fatalf("installations = %+v", det.Installations)
	}
	inst := det.Installations[0]
	if inst.Version != "0.15.0" || len(inst.Notes) == 0 || !strings.Contains(strings.Join(inst.Notes, " "), "目录名") {
		t.Fatalf("fallback installation = %+v", inst)
	}
	if det.Details["uvInstallDirValid"] != "false" {
		t.Fatalf("uvInstallDirValid = %q", det.Details["uvInstallDirValid"])
	}
	if len(det.Issues) == 0 || !strings.Contains(strings.Join(det.Issues, " "), "UV_INSTALL_DIR") {
		t.Fatalf("issues = %v", det.Issues)
	}
	findings, err := (&Provider{}).Diagnose(context.Background(), rt, det)
	if err != nil {
		t.Fatalf("Diagnose: %v", err)
	}
	foundInvalid := false
	for _, f := range findings {
		if f.ID == "uv.install-dir.invalid" && f.Severity == "warning" {
			foundInvalid = true
		}
	}
	if !foundInvalid {
		t.Fatalf("expected uv.install-dir.invalid finding: %+v", findings)
	}

	emptyExec := &fakeExecutor{look: map[string]string{}}
	emptyRT, _ := newTestRuntime(t, emptyExec, nil)
	emptyDet, err := (&Provider{}).Detect(context.Background(), emptyRT)
	if err != nil {
		t.Fatalf("Detect empty: %v", err)
	}
	if emptyDet.Found || len(emptyDet.Installations) != 0 {
		t.Fatalf("expected no installations, got %+v", emptyDet)
	}
	emptyFindings, err := (&Provider{}).Diagnose(context.Background(), emptyRT, emptyDet)
	if err != nil {
		t.Fatalf("Diagnose empty: %v", err)
	}
	if len(emptyFindings) == 0 || emptyFindings[0].ID != "uv.not_found" {
		t.Fatalf("findings = %+v", emptyFindings)
	}
}

func TestDetectPathMismatchFinding(t *testing.T) {
	exec := &fakeExecutor{look: map[string]string{}}
	rt, paths := newTestRuntime(t, exec, nil)
	managedDir := filepath.Join(paths.ManagedDir, "uv", "0.14.0")
	managedExe := filepath.Join(managedDir, "uv.exe")
	writeTestFile(t, managedExe, "stub-014")
	pathDir := filepath.Join(resolveCanonicalPath(t.TempDir()), "other-uv")
	pathExe := filepath.Join(pathDir, "uv.exe")
	writeTestFile(t, pathExe, "stub-013")
	exec.look["uv"] = pathExe
	exec.run = outputHandler(map[string]string{
		execKey(managedExe, "--version"): "uv 0.14.0\n",
		execKey(pathExe, "--version"):    "uv 0.13.0\n",
	})
	selected := domain.Installation{
		ID:         core.InstallationID(providerID, core.CanonicalPath(managedDir)),
		Provider:   providerID,
		Version:    "0.14.0",
		Path:       managedDir,
		Executable: managedExe,
		Managed:    true,
		Activation: uvActivation(managedDir, managedExe),
	}
	rt.SetSelected(providerID, selected)
	det, err := (&Provider{}).Detect(context.Background(), rt)
	if err != nil {
		t.Fatalf("Detect: %v", err)
	}
	findings, err := (&Provider{}).Diagnose(context.Background(), rt, det)
	if err != nil {
		t.Fatalf("Diagnose: %v", err)
	}
	var mismatch *domain.Finding
	for i := range findings {
		if findings[i].ID == "uv.path-mismatch" {
			mismatch = &findings[i]
		}
	}
	if mismatch == nil || mismatch.Fix == nil || mismatch.Fix.Kind != domain.FixKindActivate || mismatch.Fix.InstallationID != selected.ID {
		t.Fatalf("mismatch finding = %+v; all=%+v", mismatch, findings)
	}
}

func TestHostAssetNamesAndListVersions(t *testing.T) {
	cases := []struct {
		goos, arch, want string
	}{
		{"windows", "amd64", "uv-x86_64-pc-windows-msvc.zip"},
		{"windows", "arm64", "uv-aarch64-pc-windows-msvc.zip"},
		{"windows", "386", "uv-i686-pc-windows-msvc.zip"},
		{"linux", "amd64", "uv-x86_64-unknown-linux-gnu.tar.gz"},
		{"linux", "arm64", "uv-aarch64-unknown-linux-gnu.tar.gz"},
		{"linux", "386", "uv-i686-unknown-linux-gnu.tar.gz"},
		{"linux", "arm", "uv-armv7-unknown-linux-gnueabihf.tar.gz"},
		{"darwin", "amd64", "uv-x86_64-apple-darwin.tar.gz"},
		{"darwin", "arm64", "uv-aarch64-apple-darwin.tar.gz"},
	}
	for _, tc := range cases {
		got, err := hostAssetName(tc.goos, tc.arch)
		if err != nil || got != tc.want {
			t.Errorf("hostAssetName(%s,%s) = %q, %v; want %q", tc.goos, tc.arch, got, err, tc.want)
		}
	}
	if _, err := hostAssetName("plan9", "mips"); err == nil {
		t.Error("expected unsupported platform error")
	}

	assetName := "uv-x86_64-pc-windows-msvc.zip"
	hex := strings.Repeat("a", 64)
	hex2 := strings.Repeat("b", 64)
	var srv *httptest.Server
	mux := http.NewServeMux()
	mux.HandleFunc("/releases", func(w http.ResponseWriter, r *http.Request) {
		releases := []githubRelease{
			{TagName: "v0.15.0rc1", PublishedAt: "2026-12-19T00:00:00Z", Assets: []githubAsset{{Name: assetName, BrowserDownloadURL: srv.URL + "/download/rc", Digest: "sha256:" + hex}}},
			{TagName: "v0.14.0", PublishedAt: "2026-12-17T00:00:00Z", Assets: []githubAsset{{Name: assetName, BrowserDownloadURL: srv.URL + "/download/014", Digest: "sha256:" + hex}}},
			{TagName: "v0.14.0", Draft: true, Assets: []githubAsset{{Name: assetName, BrowserDownloadURL: srv.URL + "/download/draft"}}},
			{TagName: "0.13.10", PublishedAt: "2026-11-20T00:00:00Z", Assets: []githubAsset{{Name: assetName, BrowserDownloadURL: srv.URL + "/download/01310", SHA256: hex2}}},
			{TagName: "v0.13.9", PublishedAt: "2026-11-01T00:00:00Z", Assets: []githubAsset{{Name: assetName, BrowserDownloadURL: srv.URL + "/download/0139"}}},
			{TagName: "v0.12.0", Assets: []githubAsset{{Name: "other-asset.zip", BrowserDownloadURL: srv.URL + "/download/other"}}},
		}
		_ = json.NewEncoder(w).Encode(releases)
	})
	mux.HandleFunc("/download/0139.sha256", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(strings.Repeat("c", 64) + "  " + assetName + "\n"))
	})
	srv = httptest.NewServer(mux)
	defer srv.Close()

	rt, _ := newTestRuntime(t, &fakeExecutor{look: map[string]string{}}, srv.Client())
	p := &Provider{ReleasesURL: srv.URL + "/releases"}
	options, err := p.ListVersions(context.Background(), rt)
	if err != nil {
		t.Fatalf("ListVersions: %v", err)
	}
	if len(options) != 4 {
		t.Fatalf("options = %+v", options)
	}
	wantVersions := []string{"0.15.0rc1", "0.14.0", "0.13.10", "0.13.9"}
	for i, want := range wantVersions {
		if options[i].Version != want {
			t.Fatalf("option %d = %+v, want %s", i, options[i], want)
		}
	}
	if !options[0].Prerelease || options[0].Latest || !strings.Contains(options[0].Label, "预发布") {
		t.Errorf("prerelease option = %+v", options[0])
	}
	if !options[1].Latest || options[1].Prerelease || options[1].ReleaseDate != "2026-12-17" {
		t.Errorf("stable option = %+v", options[1])
	}
	if options[2].Latest {
		t.Errorf("only newest stable should be marked latest: %+v", options)
	}

	res, err := p.resolveRelease(context.Background(), rt, "")
	if err != nil || res.Version != "0.14.0" || res.SHA256 != hex {
		t.Fatalf("resolve latest = %+v err=%v", res, err)
	}
	res, err = p.resolveRelease(context.Background(), rt, "0.12" /* no match */)
	if err == nil || !strings.Contains(err.Error(), "未找到可安装的 uv 版本") {
		t.Fatalf("expected missing version error, got %+v err=%v", res, err)
	}
	res, err = p.resolveRelease(context.Background(), rt, "0.13")
	if err != nil || res.Version != "0.13.10" || res.SHA256 != hex2 {
		t.Fatalf("resolve prefix = %+v err=%v", res, err)
	}
	res, err = p.resolveRelease(context.Background(), rt, "v0.13.9")
	if err != nil || res.Version != "0.13.9" || res.SHA256 != strings.Repeat("c", 64) {
		t.Fatalf("resolve checksum fallback = %+v err=%v", res, err)
	}
	res, err = p.resolveRelease(context.Background(), rt, "0.15.0rc1")
	if err != nil || !res.Prerelease {
		t.Fatalf("resolve prerelease = %+v err=%v", res, err)
	}
}

func TestProviderInfoCapabilities(t *testing.T) {
	info := (&Provider{}).Info()
	want := []string{
		domain.CapDetect,
		domain.CapVersions,
		domain.CapInstall,
		domain.CapUpgrade,
		domain.CapUninstall,
		domain.CapActivate,
		domain.CapAdopt,
		domain.CapConfig,
		domain.CapStorage,
		domain.CapGlobalPackages,
		domain.CapDoctor,
	}
	if strings.Join(info.Capabilities, ",") != strings.Join(want, ",") {
		t.Fatalf("capabilities = %v, want %v", info.Capabilities, want)
	}
	if info.ID != providerID || info.Name != providerName || info.Category != domain.CategoryTool || info.Ecosystem != "python" {
		t.Fatalf("info = %+v", info)
	}
}

func TestTruncateTextRuneBoundary(t *testing.T) {
	s := strings.Repeat("中", 200)
	got := truncateText(s, 400)
	if !utf8.ValidString(got) || strings.ContainsRune(got, utf8.RuneError) {
		t.Fatalf("truncateText produced invalid UTF-8: %q", got)
	}
	if want := strings.Repeat("中", 133) + "..."; got != want {
		t.Fatalf("truncateText = %q (len %d), want %q", got, len(got), want)
	}
	if truncateText("中文", 1) != "..." {
		t.Fatalf("truncateText multibyte max=1 = %q", truncateText("中文", 1))
	}
	if ascii := strings.Repeat("a", 10); truncateText(ascii, 10) != ascii {
		t.Fatal("truncateText should preserve input within limit")
	}
}

func TestFetchReleasesPaginates(t *testing.T) {
	assetName := "uv-x86_64-pc-windows-msvc.zip"
	hexSum := strings.Repeat("d", 64)
	var pages []string
	var srv *httptest.Server
	mux := http.NewServeMux()
	mux.HandleFunc("/releases", func(w http.ResponseWriter, r *http.Request) {
		page := r.URL.Query().Get("page")
		pages = append(pages, page)
		if r.URL.Query().Get("per_page") != "100" {
			t.Errorf("per_page = %q", r.URL.Query().Get("per_page"))
		}
		var releases []githubRelease
		switch page {
		case "", "1":
			for i := 0; i < 100; i++ {
				releases = append(releases, githubRelease{TagName: fmt.Sprintf("v0.99.%d", i)})
			}
		case "2":
			releases = append(releases, githubRelease{
				TagName:     "v0.1.39",
				PublishedAt: "2024-11-01T00:00:00Z",
				Assets: []githubAsset{{
					Name:               assetName,
					BrowserDownloadURL: srv.URL + "/download/" + assetName,
					Digest:             "sha256:" + hexSum,
					Size:               10,
				}},
			})
		default:
			t.Errorf("unexpected page %q", page)
		}
		_ = json.NewEncoder(w).Encode(releases)
	})
	srv = httptest.NewServer(mux)
	defer srv.Close()
	rt, _ := newTestRuntime(t, &fakeExecutor{look: map[string]string{}}, srv.Client())
	p := &Provider{ReleasesURL: srv.URL + "/releases"}
	res, err := p.resolveRelease(context.Background(), rt, "0.1.39")
	if err != nil || res.Version != "0.1.39" || res.SHA256 != hexSum {
		t.Fatalf("resolveRelease old version = %+v err=%v", res, err)
	}
	if len(pages) != 2 || pages[0] != "1" || pages[1] != "2" {
		t.Fatalf("requested pages = %v", pages)
	}
	options, err := p.ListVersions(context.Background(), rt)
	if err != nil || len(options) != 1 || options[0].Version != "0.1.39" {
		t.Fatalf("ListVersions = %+v err=%v", options, err)
	}

	// A server that repeats the same full page must not loop until the page cap.
	repeatCalls := 0
	repeatSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		repeatCalls++
		releases := make([]githubRelease, 100)
		for i := range releases {
			releases[i] = githubRelease{TagName: fmt.Sprintf("v0.99.%d", i)}
		}
		_ = json.NewEncoder(w).Encode(releases)
	}))
	defer repeatSrv.Close()
	repeatRT, _ := newTestRuntime(t, &fakeExecutor{look: map[string]string{}}, repeatSrv.Client())
	releases, err := (&Provider{ReleasesURL: repeatSrv.URL}).fetchReleases(context.Background(), repeatRT)
	if err != nil || len(releases) != 100 || repeatCalls != 2 {
		t.Fatalf("repeated page fetch: releases=%d calls=%d err=%v", len(releases), repeatCalls, err)
	}
}

func TestResolveReleaseChecksumFailure(t *testing.T) {
	assetName := "uv-x86_64-pc-windows-msvc.zip"
	var srv *httptest.Server
	mux := http.NewServeMux()
	mux.HandleFunc("/releases", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode([]githubRelease{{
			TagName: "v0.14.0",
			Assets:  []githubAsset{{Name: assetName, BrowserDownloadURL: srv.URL + "/download/" + assetName}},
		}})
	})
	mux.HandleFunc("/download/", func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	})
	srv = httptest.NewServer(mux)
	defer srv.Close()
	rt, _ := newTestRuntime(t, &fakeExecutor{look: map[string]string{}}, srv.Client())
	_, err := (&Provider{ReleasesURL: srv.URL + "/releases"}).resolveRelease(context.Background(), rt, "")
	if err == nil || !strings.Contains(err.Error(), "SHA-256") {
		t.Fatalf("expected checksum error, got %v", err)
	}
}

func TestResolveRelocationRejectsMissingCacheDir(t *testing.T) {
	rt, _ := newTestRuntime(t, &fakeExecutor{look: map[string]string{}}, nil)
	rt.Paths.Home = ""
	rt.GOOS = "windows"
	rt.SetOverrides(hermeticTestEnv(nil))
	loc, ok, err := (&Provider{}).ResolveRelocation(context.Background(), rt, "uvCache")
	if err == nil || ok || loc.Path != "" {
		t.Fatalf("ResolveRelocation without cache dir = %+v ok=%v err=%v", loc, ok, err)
	}
	if !strings.Contains(err.Error(), "无法确定 uv 缓存目录") {
		t.Fatalf("error should explain missing cache directory: %v", err)
	}
	if _, err := (&Provider{}).StorageLocations(context.Background(), rt); err == nil {
		t.Fatal("StorageLocations should reject missing cache directory")
	}

	rt.GOOS = "linux"
	rt.SetOverrides(hermeticTestEnv(nil))
	if _, ok, err := (&Provider{}).ResolveRelocation(context.Background(), rt, "uvCache"); err == nil || ok || !strings.Contains(err.Error(), "无法确定 uv 缓存目录") {
		t.Fatalf("ResolveRelocation linux without cache dir: ok=%v err=%v", ok, err)
	}

	loc = uvCacheLocation(rt)
	if loc.Exists || loc.Path != "" {
		t.Fatalf("empty location = %+v", loc)
	}
}

func TestParseUVToolList(t *testing.T) {
	out := `black v24.2.0 (/tmp/tools/black)
- black (/tmp/bin/black)
- blackd (/tmp/bin/blackd)
flask v3.0.2 (/tmp/tools/flask)
broken line
- orphan (/tmp/bin/orphan)
bad vnot-a-version (/tmp/tools/bad)
`
	tools := parseUVToolList(out)
	if len(tools) != 2 {
		t.Fatalf("tools = %+v", tools)
	}
	if tools[0].Name != "black" || tools[0].Version != "24.2.0" || tools[0].Path != cleanAbs("/tmp/tools/black") {
		t.Fatalf("black = %+v", tools[0])
	}
	if tools[1].Name != "flask" || tools[1].Version != "3.0.2" {
		t.Fatalf("flask = %+v", tools[1])
	}
}

func TestStorageAndRelocationAndConfigPath(t *testing.T) {
	rt, paths := newTestRuntime(t, &fakeExecutor{look: map[string]string{}}, nil)
	cache := filepath.Join(paths.Home, "AppData", "Local", "uv", "cache")
	loc, err := (&Provider{}).StorageLocations(context.Background(), rt)
	if err != nil || len(loc) != 1 {
		t.Fatalf("StorageLocations = %+v err=%v", loc, err)
	}
	if loc[0].Provider != providerID || loc[0].Kind != "cache" || loc[0].RelocateKind != "env:UV_CACHE_DIR" || !loc[0].Cleanable || !loc[0].Relocatable || loc[0].Path != cache {
		t.Fatalf("location = %+v", loc[0])
	}
	override := filepath.Join(resolveCanonicalPath(t.TempDir()), "custom-cache")
	setTestEnv(rt, map[string]string{"UV_CACHE_DIR": override})
	for _, key := range []string{"uvCache", "uv.cache", "UV_CACHE_DIR", "uvcachedir"} {
		got, ok, err := (&Provider{}).ResolveRelocation(context.Background(), rt, key)
		if err != nil || !ok || got.Path != cleanAbs(override) {
			t.Fatalf("ResolveRelocation(%q) = %+v, %v, %v", key, got, ok, err)
		}
	}
	if _, ok, err := (&Provider{}).ResolveRelocation(context.Background(), rt, "other"); err != nil || ok {
		t.Fatalf("ResolveRelocation(other) ok=%v err=%v", ok, err)
	}

	rt.GOOS = "linux"
	rt.SetOverrides(hermeticTestEnv(map[string]string{"XDG_CACHE_HOME": filepath.Join(t.TempDir(), "cache-home")}))
	locs, err := (&Provider{}).StorageLocations(context.Background(), rt)
	if err != nil || len(locs) != 1 {
		t.Fatalf("linux StorageLocations = %+v err=%v", locs, err)
	}
	if !strings.HasSuffix(filepath.Clean(locs[0].Path), filepath.Join("cache-home", "uv")) {
		t.Errorf("linux cache path = %q", locs[0].Path)
	}

	targets, err := (&Provider{}).ConfigTargets(context.Background(), rt)
	if err != nil || len(targets) != 1 {
		t.Fatalf("ConfigTargets linux = %+v err=%v", targets, err)
	}
	if targets[0].Info.ID != "uv.config" || targets[0].Info.Provider != providerID || targets[0].Info.Path != filepath.Join(paths.Home, ".config", "uv", "uv.toml") {
		t.Fatalf("linux config target = %+v", targets[0].Info)
	}

	rt.GOOS = "windows"
	setTestEnv(rt, map[string]string{"APPDATA": filepath.Join(t.TempDir(), "roaming")})
	targets, err = (&Provider{}).ConfigTargets(context.Background(), rt)
	if err != nil || len(targets) != 1 {
		t.Fatalf("ConfigTargets windows = %+v err=%v", targets, err)
	}
	if !strings.HasSuffix(targets[0].Info.Path, filepath.Join("roaming", "uv", "uv.toml")) {
		t.Fatalf("windows config path = %q", targets[0].Info.Path)
	}
	setTestEnv(rt, map[string]string{"UV_CONFIG_FILE": "NUL"})
	targets, err = (&Provider{}).ConfigTargets(context.Background(), rt)
	if err != nil || len(targets) != 0 {
		t.Fatalf("null UV_CONFIG_FILE targets = %+v err=%v", targets, err)
	}
}
