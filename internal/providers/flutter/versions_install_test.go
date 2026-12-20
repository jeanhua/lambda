package flutter

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
	"github.com/jeanhua/lambda/internal/planner"
)

func TestCompareVersions(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"3.32.0", "3.31.2", 1},
		{"3.32.0", "3.32.0", 0},
		{"3.9.0", "3.10.0", -1},
		{"3.32.0", "3.32.0-0.1.pre", 1},
		{"3.32.0-0.1.pre", "3.32.0-0.2.pre", -1},
		{"v3.32.1", "3.32.0", 1},
	}
	for _, tc := range cases {
		if got := CompareVersions(tc.a, tc.b); (got > 0) != (tc.want > 0) || (got < 0) != (tc.want < 0) {
			t.Errorf("CompareVersions(%q, %q) = %d, want sign %d", tc.a, tc.b, got, tc.want)
		}
	}
	if got := NormalizeVersion("Flutter 3.32.0"); got != "3.32.0" {
		t.Errorf("NormalizeVersion = %q", got)
	}
	if err := ValidateVersion("../3.32.0"); err == nil {
		t.Error("ValidateVersion accepted traversal")
	}
	if err := ValidateVersion("3.32.0"); err != nil {
		t.Errorf("ValidateVersion: %v", err)
	}
}

type releaseServerState struct {
	mu          sync.Mutex
	doc         flutterReleasesDoc
	archive     []byte
	archivePath string
	releaseHits int
	archiveHits int
}

func newReleaseServer(t *testing.T, doc flutterReleasesDoc, archive []byte, archivePath string) (*httptest.Server, *releaseServerState) {
	t.Helper()
	state := &releaseServerState{doc: doc, archive: archive, archivePath: archivePath}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		state.mu.Lock()
		defer state.mu.Unlock()
		if strings.HasSuffix(r.URL.Path, ".json") && strings.Contains(r.URL.Path, "/releases_") {
			state.releaseHits++
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(state.doc)
			return
		}
		if r.URL.Path == "/dl/"+state.archivePath {
			state.archiveHits++
			w.Header().Set("Content-Type", "application/octet-stream")
			_, _ = w.Write(state.archive)
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(ts.Close)
	return ts, state
}

func singleReleaseDoc(baseURL, goos, version, dartVersion, arch, archivePath, sha, releaseDate string) flutterReleasesDoc {
	platform, _ := releasesPlatformName(goos)
	return flutterReleasesDoc{
		BaseURL: baseURL + "/dl",
		Releases: []flutterRelease{{
			Hash:           "hash-" + version,
			Channel:        "stable",
			Version:        version,
			ReleaseDate:    releaseDate,
			Archive:        "stable/" + platform + "/" + filepath.Base(archivePath),
			SHA256:         sha,
			DartSDKVersion: dartVersion,
			DartSDKArch:    arch,
		}},
	}
}

func TestListVersionsFiltersPlatformChannelAndChecksum(t *testing.T) {
	validSHA := strings.Repeat("a", 64)
	windowsDoc := flutterReleasesDoc{
		BaseURL: "http://placeholder",
		Releases: []flutterRelease{
			{Channel: "stable", Version: "3.32.0", ReleaseDate: "2025-05-14T10:00:00Z", Archive: "stable/windows/flutter_windows_3.32.0-stable.zip", SHA256: validSHA, DartSDKVersion: "3.8.1", DartSDKArch: "x64"},
			{Channel: "stable", Version: "3.31.2", ReleaseDate: "2025-04-01", Archive: "stable/windows/flutter_windows_3.31.2-stable.zip", SHA256: validSHA, DartSDKVersion: "3.7.2", DartSDKArch: "x64"},
			{Channel: "stable", Version: "3.33.0", Archive: "stable/windows/flutter_windows_3.33.0-stable.zip", SHA256: validSHA, DartSDKVersion: "3.9.0", DartSDKArch: "arm64"},
			{Channel: "stable", Version: "3.34.0", Archive: "stable/windows/flutter_windows_3.34.0-stable.zip", SHA256: "", DartSDKVersion: "3.9.1", DartSDKArch: "x64"},
			{Channel: "beta", Version: "3.35.0", Archive: "beta/windows/flutter_windows_3.35.0-beta.zip", SHA256: validSHA, DartSDKVersion: "3.10.0", DartSDKArch: "x64"},
			{Channel: "stable", Version: "3.30.0", Archive: "../evil.zip", SHA256: validSHA, DartSDKVersion: "3.7.0", DartSDKArch: "x64"},
			{Channel: "stable", Version: "3.32.0", Archive: "stable/windows/flutter_windows_3.32.0-stable.zip", SHA256: validSHA, DartSDKVersion: "3.8.1", DartSDKArch: "x64"},
		},
	}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/releases/releases_windows.json" {
			http.NotFound(w, r)
			return
		}
		doc := windowsDoc
		doc.BaseURL = "http://" + r.Host + "/dl"
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(doc)
	}))
	defer ts.Close()

	exec := &fakeExecutor{look: map[string]string{}}
	rt, _ := newTestRuntime(t, exec, ts.Client())
	p := NewWithBase(ts.URL + "/releases")

	options, err := p.ListVersions(context.Background(), rt)
	if err != nil {
		t.Fatalf("ListVersions: %v", err)
	}
	if len(options) != 2 {
		t.Fatalf("options = %+v", options)
	}
	if options[0].Version != "3.32.0" || !options[0].Latest || options[0].Label != "Flutter 3.32.0（Dart 3.8.1）" || options[0].ReleaseDate != "2025-05-14" {
		t.Errorf("option[0] = %+v", options[0])
	}
	if options[1].Version != "3.31.2" || options[1].Latest || options[1].Prerelease {
		t.Errorf("option[1] = %+v", options[1])
	}
	for raw, want := range map[string]string{
		"":               "3.32.0",
		"latest":         "3.32.0",
		"stable":         "3.32.0",
		"3.31":           "3.31.2",
		"Flutter 3.31.2": "3.31.2",
	} {
		res, err := p.resolveInstallRelease(context.Background(), rt, raw)
		if err != nil || res.Version != want {
			t.Errorf("resolveInstallRelease(%q) = %+v err=%v, want %s", raw, res, err, want)
		}
		if res.Version == "3.32.0" {
			wantURL := ts.URL + "/dl/stable/windows/flutter_windows_3.32.0-stable.zip"
			if res.URL != wantURL || res.Filename != "flutter_windows_3.32.0-stable.zip" || res.SHA256 != validSHA {
				t.Errorf("resolved asset = %+v", res)
			}
		}
	}
	if _, err := p.resolveInstallRelease(context.Background(), rt, "beta"); err == nil || !strings.Contains(err.Error(), "stable") {
		t.Errorf("beta error = %v", err)
	}
	if _, err := p.resolveInstallRelease(context.Background(), rt, "9.9.9"); err == nil {
		t.Error("expected unknown version error")
	}

	// Linux arm64 archives use .tar.xz and dart_sdk_arch / filename filtering.
	linuxDoc := flutterReleasesDoc{
		BaseURL: "http://placeholder",
		Releases: []flutterRelease{
			{Channel: "stable", Version: "3.32.0", Archive: "stable/linux/flutter_linux_3.32.0-stable.tar.xz", SHA256: validSHA, DartSDKVersion: "3.8.1", DartSDKArch: "arm64"},
			{Channel: "stable", Version: "3.31.0", Archive: "stable/linux/flutter_linux_3.31.0-stable.tar.xz", SHA256: validSHA, DartSDKVersion: "3.7.2", DartSDKArch: "x64"},
			{Channel: "stable", Version: "3.30.0", Archive: "stable/linux/flutter_linux_3.30.0-stable-arm64.tar.xz", SHA256: validSHA, DartSDKVersion: "3.7.0"},
			{Channel: "stable", Version: "3.29.0", Archive: "stable/linux/flutter_linux_3.29.0-stable.zip", SHA256: validSHA, DartSDKVersion: "3.6.2", DartSDKArch: "arm64"},
		},
	}
	ts2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/releases/releases_linux.json" {
			http.NotFound(w, r)
			return
		}
		linuxDoc.BaseURL = "http://" + r.Host
		_ = json.NewEncoder(w).Encode(linuxDoc)
	}))
	defer ts2.Close()
	rtLinux, _ := newTestRuntime(t, exec, ts2.Client())
	rtLinux.GOOS = "linux"
	rtLinux.GOARCH = "arm64"
	p2 := NewWithBase(ts2.URL + "/releases")
	linuxOptions, err := p2.ListVersions(context.Background(), rtLinux)
	if err != nil {
		t.Fatalf("Linux ListVersions: %v", err)
	}
	if len(linuxOptions) != 2 || linuxOptions[0].Version != "3.32.0" || linuxOptions[1].Version != "3.30.0" {
		t.Fatalf("linux options = %+v", linuxOptions)
	}
	asset, err := p2.resolveInstallRelease(context.Background(), rtLinux, "3.32.0")
	if err != nil || !strings.HasSuffix(asset.Filename, ".tar.xz") || asset.URL != ts2.URL+"/stable/linux/flutter_linux_3.32.0-stable.tar.xz" {
		t.Fatalf("linux asset = %+v err=%v", asset, err)
	}

	rtBadOS, _ := newTestRuntime(t, exec, nil)
	rtBadOS.GOOS = "plan9"
	if _, err := p.ListVersions(context.Background(), rtBadOS); err == nil || !strings.Contains(err.Error(), "不支持的操作系统") {
		t.Errorf("bad OS error = %v", err)
	}
	rtBadArch, _ := newTestRuntime(t, exec, ts.Client())
	rtBadArch.GOARCH = "386"
	if _, err := p.ListVersions(context.Background(), rtBadArch); err == nil || !strings.Contains(err.Error(), "不支持的处理器架构") {
		t.Errorf("bad arch error = %v", err)
	}
	if _, err := p.ListVersions(context.Background(), nil); err == nil {
		t.Error("expected nil runtime error")
	}
	// HTTP failure surfaces as a clear error.
	badClient := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	defer badClient.Close()
	rtHTTPFail, _ := newTestRuntime(t, exec, badClient.Client())
	pFail := NewWithBase(badClient.URL)
	if _, err := pFail.ListVersions(context.Background(), rtHTTPFail); err == nil || !strings.Contains(err.Error(), "获取 Flutter 版本列表失败") {
		t.Errorf("HTTP failure err = %v", err)
	}
}

func TestPlanInstallValidatesReleaseFields(t *testing.T) {
	exec := &fakeExecutor{look: map[string]string{}}
	rt, _ := newTestRuntime(t, exec, nil)
	p := NewWithBase("http://invalid.invalid/releases")
	base := releaseAsset{
		Version:     "3.32.0",
		Filename:    "flutter_windows_3.32.0-stable.zip",
		URL:         "https://example.com/flutter.zip",
		SHA256:      strings.Repeat("a", 64),
		DartVersion: "3.8.1",
	}
	cases := []struct {
		name string
		mod  func(*releaseAsset)
		want string
	}{
		{"bad version", func(r *releaseAsset) { r.Version = "../3.32.0" }, "无效的 Flutter 版本号"},
		{"bad filename", func(r *releaseAsset) { r.Filename = "../evil.zip" }, "文件名无效"},
		{"wrong archive type", func(r *releaseAsset) { r.Filename = "flutter_linux_3.32.0-stable.tar.xz" }, "格式与当前平台不匹配"},
		{"missing URL", func(r *releaseAsset) { r.URL = "" }, "下载地址"},
		{"bad checksum", func(r *releaseAsset) { r.SHA256 = "abc" }, "SHA-256"},
	}
	for _, tc := range cases {
		asset := base
		tc.mod(&asset)
		_, err := p.planInstall(context.Background(), rt, asset, installPlanOptions{Operation: "install", Title: "t"})
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want contains %q", tc.name, err, tc.want)
		}
	}
	if _, err := p.PlanInstall(context.Background(), rt, domain.InstallRequest{Provider: "other"}); err == nil {
		t.Error("expected unsupported provider error")
	}
	if _, err := p.PlanInstall(context.Background(), nil, domain.InstallRequest{}); err == nil {
		t.Error("expected nil runtime error")
	}
}

func TestPlanInstallWindowsApply(t *testing.T) {
	archive := makeZipBytes(t, flutterZipFiles("windows", "3.32.0", "3.8.1"))
	filename := "flutter_windows_3.32.0-stable.zip"
	sha := sha256Hex(archive)
	docPlaceholder := flutterReleasesDoc{}
	ts, state := newReleaseServer(t, docPlaceholder, archive, "stable/windows/"+filename)
	state.doc = singleReleaseDoc(ts.URL, "windows", "3.32.0", "3.8.1", "x64", filename, sha, "2025-05-14T10:00:00Z")

	exec := &fakeExecutor{look: map[string]string{}}
	rt, paths := newTestRuntime(t, exec, ts.Client())
	p := NewWithBase(ts.URL + "/releases")
	plan, err := p.PlanInstall(context.Background(), rt, domain.InstallRequest{Provider: providerID, Version: "3.32.0", Activate: true})
	if err != nil {
		t.Fatalf("PlanInstall: %v", err)
	}
	target := filepath.Join(paths.ManagedDir, "flutter", "3.32.0")
	if plan.Operation != "install" || !strings.Contains(plan.Title, "安装 Flutter 3.32.0") || !plan.ActivateAfter {
		t.Errorf("plan metadata = %+v", plan.Plan)
	}
	if plan.Target == nil || !plan.Target.Managed || plan.Target.Version != "3.32.0" || !core.SamePath(plan.Target.Path, target) {
		t.Fatalf("plan.Target = %+v", plan.Target)
	}
	if plan.Target.Details["dartSdkVersion"] != "3.8.1" {
		t.Errorf("target details = %+v", plan.Target.Details)
	}
	if len(plan.Steps) < 4 || len(plan.Warnings) < 2 {
		t.Errorf("steps/warnings = %+v / %+v", plan.Steps, plan.Warnings)
	}
	if state.archiveHits != 0 {
		t.Fatalf("planning must not download the SDK archive, hits=%d", state.archiveHits)
	}
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Fatalf("planning must not create target: %v", err)
	}

	var progress []int
	rep := planner.FuncReporter{OnProgress: func(percent int, _ string) { progress = append(progress, percent) }}
	res, err := plan.Apply(context.Background(), rep)
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	if state.archiveHits != 1 {
		t.Errorf("archive hits = %d, want 1", state.archiveHits)
	}
	if len(progress) == 0 || progress[len(progress)-1] != 100 {
		t.Errorf("progress = %v", progress)
	}
	wrapper := flutterExecutablePath(target, "windows")
	if _, err := os.Stat(wrapper); err != nil {
		t.Fatalf("installed wrapper missing: %v", err)
	}
	if got, _ := os.ReadFile(filepath.Join(dartSDKDir(target), "version")); strings.TrimSpace(string(got)) != "3.8.1" {
		t.Errorf("installed dart version = %q", got)
	}
	cached := filepath.Join(paths.DownloadsDir, "flutter", filename)
	if _, err := os.Stat(cached); err != nil {
		t.Errorf("archive cache missing: %v", err)
	}
	if res.Outputs["version"] != "3.32.0" || res.Outputs["dartVersion"] != "3.8.1" || !core.SamePath(res.Outputs["path"], target) || !core.SamePath(res.Outputs["executable"], wrapper) {
		t.Errorf("result = %+v", res)
	}
	if !containsString(res.ChangedPaths, target) {
		t.Errorf("changed paths = %v", res.ChangedPaths)
	}
	if !core.SamePath(plan.Target.Executable, wrapper) || plan.Target.Activation == nil || len(plan.Target.Activation.PathDirs) != 1 {
		t.Errorf("plan.Target after apply = %+v", plan.Target)
	}

	// Re-planning for an installed version is rejected before Apply.
	if _, err := p.PlanInstall(context.Background(), rt, domain.InstallRequest{Provider: providerID, Version: "3.32.0"}); err == nil || !strings.Contains(err.Error(), "目标目录已存在") {
		t.Errorf("existing target error = %v", err)
	}

	// Detection finds the managed installation.
	det, err := p.Detect(context.Background(), rt)
	if err != nil {
		t.Fatalf("Detect: %v", err)
	}
	if len(det.Installations) != 1 || det.Installations[0].Version != "3.32.0" || !det.Installations[0].Managed || det.Installations[0].Active {
		t.Fatalf("detection = %+v", det.Installations)
	}
	if det.Installations[0].Details["dartSdkVersion"] != "3.8.1" {
		t.Errorf("detected version details = %+v", det.Installations[0].Details)
	}
}

func TestPlanInstallChecksumFailure(t *testing.T) {
	archive := makeZipBytes(t, flutterZipFiles("windows", "3.32.0", "3.8.1"))
	filename := "flutter_windows_3.32.0-stable.zip"
	badSHA := strings.Repeat("0", 64)
	ts, state := newReleaseServer(t, flutterReleasesDoc{}, archive, "stable/windows/"+filename)
	state.doc = singleReleaseDoc(ts.URL, "windows", "3.32.0", "3.8.1", "x64", filename, badSHA, "2025-05-14T10:00:00Z")
	exec := &fakeExecutor{look: map[string]string{}}
	rt, paths := newTestRuntime(t, exec, ts.Client())
	p := NewWithBase(ts.URL + "/releases")
	plan, err := p.PlanInstall(context.Background(), rt, domain.InstallRequest{Version: "3.32.0"})
	if err != nil {
		t.Fatalf("PlanInstall: %v", err)
	}
	_, err = plan.Apply(context.Background(), planner.NopReporter{})
	if err == nil || !strings.Contains(err.Error(), "SHA-256") {
		t.Fatalf("expected checksum error, got %v", err)
	}
	target := filepath.Join(paths.ManagedDir, "flutter", "3.32.0")
	if _, statErr := os.Stat(target); !os.IsNotExist(statErr) {
		t.Fatalf("target should not exist after failed install: %v", statErr)
	}
	if state.archiveHits != 1 {
		t.Errorf("archive hits = %d", state.archiveHits)
	}
}

func TestPlanInstallLinuxTarXz(t *testing.T) {
	archive := makeTarXzBytes(t, flutterTarXzFiles("linux", "3.32.0", "3.8.1"))
	filename := "flutter_linux_3.32.0-stable.tar.xz"
	ts, state := newReleaseServer(t, flutterReleasesDoc{}, archive, "stable/linux/"+filename)
	state.doc = singleReleaseDoc(ts.URL, "linux", "3.32.0", "3.8.1", "arm64", filename, sha256Hex(archive), "2025-05-14T10:00:00Z")
	exec := &fakeExecutor{look: map[string]string{}}
	rt, paths := newTestRuntime(t, exec, ts.Client())
	rt.GOOS = "linux"
	rt.GOARCH = "arm64"
	p := NewWithBase(ts.URL + "/releases")
	plan, err := p.PlanInstall(context.Background(), rt, domain.InstallRequest{Version: "3.32.0"})
	if err != nil {
		t.Fatalf("PlanInstall: %v", err)
	}
	if _, err := plan.Apply(context.Background(), planner.NopReporter{}); err != nil {
		t.Fatalf("apply: %v", err)
	}
	target := filepath.Join(paths.ManagedDir, "flutter", "3.32.0")
	if _, err := os.Stat(filepath.Join(target, "bin", "flutter")); err != nil {
		t.Fatalf("linux wrapper missing: %v", err)
	}
	if got, _ := os.ReadFile(filepath.Join(dartSDKDir(target), "version")); strings.TrimSpace(string(got)) != "3.8.1" {
		t.Errorf("dart version = %q", got)
	}
	if filepath.Base(plan.Target.Executable) != "flutter" || filepath.Base(filepath.Dir(plan.Target.Executable)) != "bin" {
		t.Errorf("target executable = %q", plan.Target.Executable)
	}
}

func TestPlanUpgradeManaged(t *testing.T) {
	archive := makeZipBytes(t, flutterZipFiles("windows", "3.33.0", "3.9.0"))
	filename := "flutter_windows_3.33.0-stable.zip"
	ts, state := newReleaseServer(t, flutterReleasesDoc{}, archive, "stable/windows/"+filename)
	state.doc = singleReleaseDoc(ts.URL, "windows", "3.33.0", "3.9.0", "x64", filename, sha256Hex(archive), "2025-06-01T00:00:00Z")
	exec := &fakeExecutor{look: map[string]string{}}
	rt, paths := newTestRuntime(t, exec, ts.Client())
	oldRoot := filepath.Join(paths.ManagedDir, "flutter", "3.32.0")
	makeFlutterRoot(t, oldRoot, "windows", "3.32.0", "3.8.1", true)
	oldInst := domain.Installation{
		ID:       core.InstallationID(providerID, core.CanonicalPath(oldRoot)),
		Provider: providerID,
		Version:  "3.32.0",
		Path:     oldRoot,
		Managed:  true,
		Active:   true,
	}
	p := NewWithBase(ts.URL + "/releases")
	plan, err := p.PlanUpgrade(context.Background(), rt, oldInst)
	if err != nil {
		t.Fatalf("PlanUpgrade: %v", err)
	}
	if plan.Operation != "upgrade" || !strings.Contains(plan.Title, "升级 Flutter 到 3.33.0") || !plan.ActivateAfter {
		t.Errorf("plan = %+v", plan.Plan)
	}
	if !containsString(plan.Warnings, "旧版本 3.32.0 将保留") {
		t.Errorf("warnings = %v", plan.Warnings)
	}
	if state.archiveHits != 0 {
		t.Errorf("planning must not download archive, hits=%d", state.archiveHits)
	}
	newRoot := filepath.Join(paths.ManagedDir, "flutter", "3.33.0")
	if plan.Target == nil || !core.SamePath(plan.Target.Path, newRoot) {
		t.Fatalf("target = %+v", plan.Target)
	}
	res, err := plan.Apply(context.Background(), planner.NopReporter{})
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	if res.Outputs["version"] != "3.33.0" || res.Outputs["dartVersion"] != "3.9.0" {
		t.Errorf("result outputs = %+v", res.Outputs)
	}
	if _, err := os.Stat(filepath.Join(newRoot, "bin", "flutter.bat")); err != nil {
		t.Fatalf("new install missing: %v", err)
	}
	if _, err := os.Stat(filepath.Join(oldRoot, "bin", "flutter.bat")); err != nil {
		t.Fatalf("old install should be kept: %v", err)
	}

	// Already latest.
	updated := oldInst
	updated.Version = "3.33.0"
	updated.Path = newRoot
	if _, err := p.PlanUpgrade(context.Background(), rt, updated); !errors.Is(err, ErrAlreadyLatest) {
		t.Errorf("already latest err = %v", err)
	}
	// Non-managed installs cannot be upgraded.
	nonManaged := domain.Installation{Provider: providerID, Version: "3.32.0", Path: t.TempDir(), Managed: false}
	if _, err := p.PlanUpgrade(context.Background(), rt, nonManaged); err == nil || !strings.Contains(err.Error(), "仅支持升级由 Lambda 托管") {
		t.Errorf("non-managed upgrade err = %v", err)
	}
}

func TestPlanUninstallManagedAndManual(t *testing.T) {
	exec := &fakeExecutor{look: map[string]string{}}
	rt, paths := newTestRuntime(t, exec, nil)
	p := NewWithBase("http://invalid.invalid/releases")
	target := filepath.Join(paths.ManagedDir, "flutter", "3.32.0")
	makeFlutterRoot(t, target, "windows", "3.32.0", "3.8.1", true)
	inst := domain.Installation{
		ID:       core.InstallationID(providerID, core.CanonicalPath(target)),
		Provider: providerID,
		Version:  "3.32.0",
		Path:     target,
		Managed:  true,
	}
	plan, err := p.PlanUninstall(context.Background(), rt, inst)
	if err != nil {
		t.Fatalf("PlanUninstall: %v", err)
	}
	if !plan.Destructive || plan.Operation != "uninstall" || !strings.Contains(plan.Title, "卸载 Flutter 3.32.0") {
		t.Errorf("plan = %+v", plan.Plan)
	}
	if plan.Manual {
		t.Error("managed uninstall should not be manual")
	}
	if !containsString(plan.Warnings, "pub 缓存") {
		t.Errorf("warnings = %v", plan.Warnings)
	}
	res, err := plan.Apply(context.Background(), planner.NopReporter{})
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	if !containsString(res.ChangedPaths, target) {
		t.Errorf("changed paths = %v", res.ChangedPaths)
	}
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Fatalf("target should be removed: %v", err)
	}
	// Applying again fails validation because the directory no longer exists? The
	// target path is still validated structurally and removed safely.
	if _, err := plan.Apply(context.Background(), planner.NopReporter{}); err != nil {
		t.Fatalf("second apply should be idempotent: %v", err)
	}

	// Active installation is refused.
	activeTarget := filepath.Join(paths.ManagedDir, "flutter", "3.31.0")
	makeFlutterRoot(t, activeTarget, "windows", "3.31.0", "3.7.2", true)
	active := inst
	active.Path = activeTarget
	active.Version = "3.31.0"
	active.Active = true
	if _, err := p.PlanUninstall(context.Background(), rt, active); err == nil || !strings.Contains(err.Error(), "无法卸载当前激活") {
		t.Errorf("active uninstall err = %v", err)
	}

	// Reject roots, nested paths and paths outside the managed root.
	providerRoot := filepath.Join(paths.ManagedDir, "flutter")
	for name, path := range map[string]string{
		"root":    providerRoot,
		"managed": paths.ManagedDir,
		"nested":  filepath.Join(target, "nested"),
		"outside": t.TempDir(),
		"sibling": filepath.Join(paths.ManagedDir, "other", "1.0.0"),
	} {
		bad := inst
		bad.Path = path
		if _, err := p.PlanUninstall(context.Background(), rt, bad); err == nil {
			t.Errorf("%s path %s should be rejected", name, path)
		}
	}
	empty := inst
	empty.Path = ""
	if _, err := p.PlanUninstall(context.Background(), rt, empty); err == nil {
		t.Error("empty path should be rejected")
	}

	// Non-managed installs produce a manual plan.
	customRoot := filepath.Join(t.TempDir(), "custom-flutter")
	makeFlutterRoot(t, customRoot, "windows", "3.30.0", "3.7.3", true)
	manualInst := domain.Installation{Provider: providerID, Version: "3.30.0", Path: customRoot, Managed: false}
	manual, err := p.PlanUninstall(context.Background(), rt, manualInst)
	if err != nil {
		t.Fatalf("manual PlanUninstall: %v", err)
	}
	if !manual.Manual || !manual.Destructive || len(manual.Commands) != 1 {
		t.Errorf("manual plan = %+v", manual.Plan)
	}
	if !containsString(manual.Warnings, "pub 缓存") || !containsString(manual.Warnings, "FLUTTER_ROOT") {
		t.Errorf("manual warnings = %v", manual.Warnings)
	}
	if !strings.Contains(manual.Commands[0], customRoot) {
		t.Errorf("manual command = %v", manual.Commands)
	}
	if _, err := manual.Apply(context.Background(), planner.NopReporter{}); err == nil {
		t.Error("manual plan Apply should fail")
	}
	if _, err := os.Stat(customRoot); err != nil {
		t.Errorf("manual uninstall must not delete directory: %v", err)
	}
}
