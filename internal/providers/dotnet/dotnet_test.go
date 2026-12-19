package dotnet

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha512"
	"encoding/base64"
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

func cmdKey(command string, args ...string) string {
	return command + "|" + strings.Join(args, " ")
}

func outputHandler(outputs map[string]string) func(core.ExecRequest) (core.ExecResult, error) {
	return func(req core.ExecRequest) (core.ExecResult, error) {
		if out, ok := outputs[cmdKey(req.Command, req.Args...)]; ok {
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
		"DOTNET_ROOT":       "",
		"DOTNET_ROOT_X64":   "",
		"DOTNET_ROOT_ARM64": "",
		"DOTNET_ROOT_X86":   "",
		"DOTNET_ROOT(x86)":  "",
		"ProgramFiles":      "",
		"PROGRAMFILES":      "",
		"ProgramW6432":      "",
		"ProgramFiles(x86)": "",
		"LOCALAPPDATA":      "",
		"LocalAppData":      "",
		"NUGET_PACKAGES":    "",
		"XDG_DATA_HOME":     "",
		"XDG_CACHE_HOME":    "",
	})
	return rt, paths
}

func makeDotnetRoot(t *testing.T, root, goos string) string {
	t.Helper()
	exe := dotnetExecutablePath(root, goos)
	writeTestFile(t, exe, "stub-dotnet")
	return exe
}

func makeZip(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, content := range files {
		w, err := zw.Create(filepath.ToSlash(name))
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

func sha512Hex(data []byte) string {
	sum := sha512.Sum512(data)
	return hex.EncodeToString(sum[:])
}

func TestDetectManagedPathAndScanDirWithoutEnv(t *testing.T) {
	exec := &fakeExecutor{look: map[string]string{}}
	rt, paths := newTestRuntime(t, exec, nil)

	managedDir := filepath.Join(paths.ManagedDir, "dotnet", "9.0.100")
	managedExe := makeDotnetRoot(t, managedDir, "windows")
	pathDir := filepath.Join(tempDir(t), "path-dotnet")
	pathExe := makeDotnetRoot(t, pathDir, "windows")
	exec.look["dotnet"] = pathExe

	customParent := tempDir(t)
	customDir := filepath.Join(customParent, "dotnet8")
	customExe := makeDotnetRoot(t, customDir, "windows")
	rt.SetScanDirs(map[string][]string{providerID: {customParent}})

	exec.run = outputHandler(map[string]string{
		cmdKey(managedExe, "--version"): "9.0.100\n",
		cmdKey(pathExe, "--version"):    "8.0.404\n",
		cmdKey(customExe, "--version"):  "8.0.100\n",
	})

	p := &Provider{ReleasesIndexURL: "http://invalid.invalid/releases-index.json"}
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
	if active == nil || active.Path != resolveCanonicalPath(pathDir) || active.Version != "8.0.404" {
		t.Fatalf("active = %+v", active)
	}
	if det.ActiveID != active.ID {
		t.Errorf("ActiveID = %q, want %q", det.ActiveID, active.ID)
	}
	if active.Activation == nil || active.Activation.Env["DOTNET_ROOT"] != active.Path ||
		len(active.Activation.PathDirs) != 1 || active.Activation.PathDirs[0] != active.Path {
		t.Errorf("active activation = %+v", active.Activation)
	}
	if managed == nil || !managed.Managed || managed.Version != "9.0.100" || managed.Path != resolveCanonicalPath(managedDir) {
		t.Fatalf("managed = %+v", managed)
	}
	if managed.Executable != resolveCanonicalPath(managedExe) {
		t.Errorf("managed executable = %q", managed.Executable)
	}
	if custom == nil || custom.Version != "8.0.100" || custom.Source != sourceCustom || custom.Active {
		t.Fatalf("custom = %+v", custom)
	}
	if det.Details["pathDotnet"] != resolveCanonicalPath(pathExe) {
		t.Errorf("Details[pathDotnet] = %q", det.Details["pathDotnet"])
	}
	if det.Details["nugetPackages"] != nugetPackagesDir(rt) || det.Details["nugetPackages"] == "" {
		t.Errorf("Details[nugetPackages] = %q, want %q", det.Details["nugetPackages"], nugetPackagesDir(rt))
	}
	if det.Details["nugetHTTPCache"] != nugetHTTPCacheDir(rt) || det.Details["nugetHTTPCache"] == "" {
		t.Errorf("Details[nugetHTTPCache] = %q, want %q", det.Details["nugetHTTPCache"], nugetHTTPCacheDir(rt))
	}

	// Without PATH, DOTNET_ROOT or managed installs, a scan directory is enough.
	exec2 := &fakeExecutor{look: map[string]string{}}
	rt2, _ := newTestRuntime(t, exec2, nil)
	custom2Root := filepath.Join(tempDir(t), "sdk", "dotnet")
	custom2Exe := makeDotnetRoot(t, custom2Root, "windows")
	rt2.SetScanDirs(map[string][]string{providerID: {custom2Root}})
	exec2.run = outputHandler(map[string]string{cmdKey(custom2Exe, "--version"): "9.0.201\n"})
	det2, err := p.Detect(context.Background(), rt2)
	if err != nil {
		t.Fatalf("Detect scan dir: %v", err)
	}
	if !det2.Found || len(det2.Installations) != 1 || det2.Installations[0].Source != sourceCustom || det2.Installations[0].Version != "9.0.201" {
		t.Fatalf("scan-dir-only installations = %+v", det2.Installations)
	}
}

func TestProbeFallbacksAndDOTNETRootDetails(t *testing.T) {
	rt, _ := newTestRuntime(t, &fakeExecutor{look: map[string]string{}}, nil)
	exe := makeDotnetRoot(t, filepath.Join(tempDir(t), "dotnet"), "windows")

	exec := &fakeExecutor{look: map[string]string{}}
	rt.Exec = exec
	exec.run = func(req core.ExecRequest) (core.ExecResult, error) {
		switch {
		case len(req.Args) > 0 && req.Args[0] == "--version":
			return core.ExecResult{ExitCode: 1, Stderr: "no sdk"}, fmt.Errorf("exit 1")
		case len(req.Args) > 0 && req.Args[0] == "--list-sdks":
			return core.ExecResult{Stdout: "9.0.200 [C:\\dotnet\\sdk]\n9.0.300 [C:\\dotnet\\sdk]\n"}, nil
		}
		return core.ExecResult{}, fmt.Errorf("unexpected %v", req.Args)
	}
	_, version, runtimeOnly, ok := probeDotnet(context.Background(), rt, exe)
	if !ok || runtimeOnly || version != "9.0.300" {
		t.Fatalf("list-sdks probe = version %q runtimeOnly %v ok %v", version, runtimeOnly, ok)
	}

	exec.run = func(req core.ExecRequest) (core.ExecResult, error) {
		switch {
		case len(req.Args) > 0 && req.Args[0] == "--version":
			return core.ExecResult{ExitCode: 1}, fmt.Errorf("exit 1")
		case len(req.Args) > 0 && req.Args[0] == "--list-sdks":
			return core.ExecResult{}, nil
		case len(req.Args) > 0 && req.Args[0] == "--list-runtimes":
			return core.ExecResult{Stdout: "Microsoft.AspNetCore.App 8.0.11 [C:\\dotnet\\shared]\nMicrosoft.NETCore.App 8.0.12 [C:\\dotnet\\shared]\n"}, nil
		}
		return core.ExecResult{}, fmt.Errorf("unexpected %v", req.Args)
	}
	_, version, runtimeOnly, ok = probeDotnet(context.Background(), rt, exe)
	if !ok || !runtimeOnly || version != "8.0.12" {
		t.Fatalf("list-runtimes probe = version %q runtimeOnly %v ok %v", version, runtimeOnly, ok)
	}

	// DOTNET_ROOT validation and issues.
	rootEnv := filepath.Join(tempDir(t), "dotnet-root")
	rootExe := makeDotnetRoot(t, rootEnv, "windows")
	exec2 := &fakeExecutor{look: map[string]string{}}
	rt2, _ := newTestRuntime(t, exec2, nil)
	rt2.SetOverrides(map[string]string{"DOTNET_ROOT": rootEnv})
	exec2.run = outputHandler(map[string]string{cmdKey(rootExe, "--version"): "8.0.408\n"})
	det, err := (&Provider{}).Detect(context.Background(), rt2)
	if err != nil {
		t.Fatalf("Detect DOTNET_ROOT: %v", err)
	}
	if det.Details["dotnetRoot"] != rootEnv || det.Details["dotnetRootValid"] != "true" {
		t.Errorf("Details = %+v", det.Details)
	}
	if len(det.Issues) != 0 {
		t.Errorf("Issues = %v", det.Issues)
	}
}

type fakeMetadataServer struct {
	srv      *httptest.Server
	archives map[string][]byte
}

func TestListVersionsAndResolve(t *testing.T) {
	goodArchive := makeZip(t, map[string]string{"dotnet.exe": "stub-dotnet"})
	goodSHA := sha512Hex(goodArchive)
	var fm *fakeMetadataServer
	channels := func() map[string]channelReleases {
		base := fm.srv.URL
		mk := func(version string, urls ...string) sdkEntry {
			files := []sdkFile{}
			if len(urls) > 0 {
				files = append(files, sdkFile{Name: "dotnet-sdk-" + version + "-win-x64.zip", RID: "win-x64", URL: urls[0], Hash: "sha512-" + goodSHA})
			}
			return sdkEntry{Version: version, Files: files}
		}
		return map[string]channelReleases{
			"9.0": {
				ChannelVersion: "9.0", LatestSDK: "9.0.201",
				Releases: []channelRelease{
					{ReleaseVersion: "9.0.4", ReleaseDate: "2025-04-08", SDK: []sdkEntry{mk("9.0.201", base+"/files/sdk.zip")}},
					{ReleaseVersion: "9.0.3", ReleaseDate: "2025-03-11", SDK: []sdkEntry{mk("9.0.200", base+"/files/sdk.zip")}},
				},
			},
			"8.0": {
				ChannelVersion: "8.0", LatestSDK: "8.0.408",
				Releases: []channelRelease{{SDK: []sdkEntry{mk("8.0.408", base+"/files/sdk.zip")}}},
			},
			"10.0": {
				ChannelVersion: "10.0", LatestSDK: "10.0.100-preview.1",
				Releases: []channelRelease{{SDK: []sdkEntry{mk("10.0.100-preview.1", base+"/files/sdk.zip")}}},
			},
		}
	}
	fm = &fakeMetadataServer{archives: map[string][]byte{"/files/sdk.zip": goodArchive}}
	fm.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/releases-index.json":
			base := fm.srv.URL
			idx := releaseIndex{Releases: []channelEntry{
				{ChannelVersion: "10.0", LatestSDK: "10.0.100-preview.1", LatestReleaseDate: "2025-05-01", ReleaseType: "sts", SupportPhase: "preview", ReleasesJSON: base + "/releases/10.0.json"},
				{ChannelVersion: "9.0", LatestSDK: "9.0.201", LatestReleaseDate: "2025-04-08T00:00:00Z", ReleaseType: "sts", SupportPhase: "active", ReleasesJSON: base + "/releases/9.0.json"},
				{ChannelVersion: "8.0", LatestSDK: "8.0.408", LatestReleaseDate: "2025-04-08", ReleaseType: "lts", SupportPhase: "active", ReleasesJSON: base + "/releases/8.0.json"},
			}}
			_ = json.NewEncoder(w).Encode(idx)
		case strings.HasPrefix(r.URL.Path, "/releases/"):
			name := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/releases/"), ".json")
			cr, ok := channels()[name]
			if !ok {
				http.NotFound(w, r)
				return
			}
			_ = json.NewEncoder(w).Encode(cr)
		default:
			if body, ok := fm.archives[r.URL.Path]; ok {
				_, _ = w.Write(body)
				return
			}
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(fm.srv.Close)

	rt, _ := newTestRuntime(t, &fakeExecutor{look: map[string]string{}}, fm.srv.Client())
	p := &Provider{ReleasesIndexURL: fm.srv.URL + "/releases-index.json"}

	versions, err := p.ListVersions(context.Background(), rt)
	if err != nil {
		t.Fatalf("ListVersions: %v", err)
	}
	if len(versions) != 3 {
		t.Fatalf("versions = %+v, want 3", versions)
	}
	if versions[0].Version != "10.0.100-preview.1" || !versions[0].Prerelease || !strings.Contains(versions[0].Label, "预览") {
		t.Errorf("versions[0] = %+v", versions[0])
	}
	if versions[1].Version != "9.0.201" || !versions[1].Latest || versions[1].LTS || versions[1].Prerelease {
		t.Errorf("versions[1] = %+v", versions[1])
	}
	if versions[1].ReleaseDate != "2025-04-08" {
		t.Errorf("ReleaseDate = %q", versions[1].ReleaseDate)
	}
	if versions[2].Version != "8.0.408" || !versions[2].LTS || versions[2].Latest {
		t.Errorf("versions[2] = %+v", versions[2])
	}

	for _, tc := range []struct {
		req  string
		want string
	}{
		{"", "9.0.201"},
		{"latest", "9.0.201"},
		{"lts", "8.0.408"},
		{"9", "9.0.201"},
		{"9.0", "9.0.201"},
		{".NET SDK 8.0", "8.0.408"},
		{"9.0.200", "9.0.200"},
		{"10.0.100-preview.1", "10.0.100-preview.1"},
	} {
		plan, err := p.PlanInstall(context.Background(), rt, domain.InstallRequest{Version: tc.req})
		if err != nil {
			t.Fatalf("PlanInstall(%q): %v", tc.req, err)
		}
		if plan.Target == nil || plan.Target.Version != tc.want {
			t.Errorf("PlanInstall(%q) target = %+v, want %s", tc.req, plan.Target, tc.want)
		}
	}
	if _, err := p.PlanInstall(context.Background(), rt, domain.InstallRequest{Version: "7.0"}); err == nil {
		t.Errorf("expected error for unknown channel")
	}
}

func TestPlanInstallApplyAndFailure(t *testing.T) {
	goodArchive := makeZip(t, map[string]string{
		"dotnet.exe":             "stub-dotnet",
		"sdk/9.0.201/dotnet.dll": "dll",
		"shared/Microsoft.NETCore.App/9.0.4/System.Runtime.dll": "dll",
	})
	goodSHA := sha512Hex(goodArchive)
	bad := []byte("corrupted dotnet archive")
	goodName := "dotnet-sdk-9.0.201-win-x64.zip"
	badName := "dotnet-sdk-9.1.0-preview.1-win-x64.zip"

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/releases-index.json":
			_ = json.NewEncoder(w).Encode(releaseIndex{Releases: []channelEntry{
				{ChannelVersion: "9.0", LatestSDK: "9.0.201", LatestReleaseDate: "2025-04-08", ReleaseType: "sts", SupportPhase: "active", ReleasesJSON: srv.URL + "/releases/9.0.json"},
			}})
		case "/releases/9.0.json":
			_ = json.NewEncoder(w).Encode(channelReleases{
				ChannelVersion: "9.0", LatestSDK: "9.0.201",
				Releases: []channelRelease{{ReleaseVersion: "9.0.4", SDK: []sdkEntry{
					{
						Version: "9.0.201",
						Files:   []sdkFile{{Name: goodName, RID: "win-x64", URL: srv.URL + "/files/good.zip", Hash: "sha512-" + goodSHA}},
					},
					{
						Version: "9.1.0-preview.1",
						Files:   []sdkFile{{Name: badName, RID: "win-x64", URL: srv.URL + "/files/bad.zip", Hash: "sha512-" + strings.Repeat("b", 128)}},
					},
				}}},
			})
		case "/files/good.zip":
			_, _ = w.Write(goodArchive)
		case "/files/bad.zip":
			_, _ = w.Write(bad)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	rt, paths := newTestRuntime(t, &fakeExecutor{look: map[string]string{}}, srv.Client())
	p := &Provider{ReleasesIndexURL: srv.URL + "/releases-index.json"}

	plan, err := p.PlanInstall(context.Background(), rt, domain.InstallRequest{Version: "", Activate: true})
	if err != nil {
		t.Fatalf("PlanInstall: %v", err)
	}
	target := filepath.Join(paths.ManagedDir, "dotnet", "9.0.201")
	if plan.Provider != providerID || plan.Operation != "install" || plan.Target == nil || plan.Target.Path != target {
		t.Fatalf("plan = %+v", plan.Plan)
	}
	if plan.Target.Activation == nil || plan.Target.Activation.Env["DOTNET_ROOT"] != target ||
		plan.Target.Activation.PathDirs[0] != target {
		t.Errorf("Activation = %+v", plan.Target.Activation)
	}
	if !plan.ActivateAfter || len(plan.Warnings) == 0 {
		t.Errorf("ActivateAfter=%v Warnings=%v", plan.ActivateAfter, plan.Warnings)
	}
	if !plan.CreatedAt.Equal(testNow) {
		t.Errorf("CreatedAt = %v", plan.CreatedAt)
	}
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Fatalf("target exists after planning")
	}
	res, err := plan.Apply(context.Background(), planner.NopReporter{})
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if res.Message == "" || res.Outputs["version"] != "9.0.201" {
		t.Errorf("result = %+v", res)
	}
	if !isRegularFile(filepath.Join(target, "dotnet.exe")) {
		t.Fatalf("dotnet.exe missing after install")
	}
	if !isRegularFile(filepath.Join(paths.DownloadsDir, "dotnet", goodName)) {
		t.Errorf("cached archive missing")
	}
	if _, err := p.PlanInstall(context.Background(), rt, domain.InstallRequest{Version: "9.0.201"}); err == nil {
		t.Errorf("expected error when target exists")
	}

	badPlan, err := p.PlanInstall(context.Background(), rt, domain.InstallRequest{Version: "9.1.0-preview.1"})
	if err != nil {
		t.Fatalf("PlanInstall bad: %v", err)
	}
	if _, err := badPlan.Apply(context.Background(), planner.NopReporter{}); err == nil || !strings.Contains(err.Error(), "SHA-512") {
		t.Fatalf("bad Apply err = %v, want SHA-512 failure", err)
	}
	if _, err := os.Stat(filepath.Join(paths.ManagedDir, "dotnet", "9.1.0-preview.1")); !os.IsNotExist(err) {
		t.Errorf("failed install left target directory")
	}
	if _, err := os.Stat(filepath.Join(paths.DownloadsDir, "dotnet", badName)); !os.IsNotExist(err) {
		t.Errorf("corrupted archive should be removed from cache")
	}
	staging, _ := filepath.Glob(filepath.Join(paths.ManagedDir, "dotnet", ".9.1.0-preview.1.staging-*"))
	if len(staging) != 0 {
		t.Errorf("staging leaked: %v", staging)
	}
}

func TestPlanInstallCustomRoot(t *testing.T) {
	archive := makeZip(t, map[string]string{"dotnet.exe": "stub-dotnet"})
	sha := sha512Hex(archive)
	name := "dotnet-sdk-9.0.201-win-x64.zip"
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/releases-index.json":
			_ = json.NewEncoder(w).Encode(releaseIndex{Releases: []channelEntry{
				{ChannelVersion: "9.0", LatestSDK: "9.0.201", ReleaseType: "sts", SupportPhase: "active", ReleasesJSON: srv.URL + "/releases/9.0.json"},
			}})
		case "/releases/9.0.json":
			_ = json.NewEncoder(w).Encode(channelReleases{
				ChannelVersion: "9.0", LatestSDK: "9.0.201",
				Releases: []channelRelease{{ReleaseVersion: "9.0.4", SDK: []sdkEntry{{
					Version: "9.0.201",
					Files:   []sdkFile{{Name: name, RID: "win-x64", URL: srv.URL + "/files/good.zip", Hash: "sha512-" + sha}},
				}}}},
			})
		case "/files/good.zip":
			_, _ = w.Write(archive)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	rt, _ := newTestRuntime(t, &fakeExecutor{look: map[string]string{}}, srv.Client())
	p := &Provider{ReleasesIndexURL: srv.URL + "/releases-index.json"}
	customRoot := filepath.Join(t.TempDir(), "custom-dotnet")
	target := filepath.Join(customRoot, "9.0.201")

	plan, err := p.PlanInstall(context.Background(), rt, domain.InstallRequest{Version: "9.0.201", InstallRoot: customRoot})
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
	if !isRegularFile(filepath.Join(target, "dotnet.exe")) {
		t.Fatalf("installed executable missing under %s", target)
	}
	if _, err := os.Stat(filepath.Join(rt.Paths.ManagedDir, "dotnet")); !os.IsNotExist(err) {
		t.Errorf("managed provider root should not be created for custom install: %v", err)
	}
}

func TestUpgradeAndUninstall(t *testing.T) {
	archive := makeZip(t, map[string]string{"dotnet.exe": "stub"})
	sha := sha512Hex(archive)
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/releases-index.json":
			_ = json.NewEncoder(w).Encode(releaseIndex{Releases: []channelEntry{
				{ChannelVersion: "9.0", LatestSDK: "9.0.201", ReleaseType: "sts", SupportPhase: "active", ReleasesJSON: srv.URL + "/releases/9.0.json"},
			}})
		case "/releases/9.0.json":
			_ = json.NewEncoder(w).Encode(channelReleases{
				ChannelVersion: "9.0", LatestSDK: "9.0.201",
				Releases: []channelRelease{{SDK: []sdkEntry{{
					Version: "9.0.201",
					Files:   []sdkFile{{Name: "dotnet-sdk-9.0.201-win-x64.zip", RID: "win-x64", URL: srv.URL + "/files/sdk.zip", Hash: "sha512-" + sha}},
				}}}},
			})
		case "/files/sdk.zip":
			_, _ = w.Write(archive)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	rt, paths := newTestRuntime(t, &fakeExecutor{look: map[string]string{}}, srv.Client())
	p := &Provider{ReleasesIndexURL: srv.URL + "/releases-index.json"}

	oldDir := filepath.Join(paths.ManagedDir, "dotnet", "9.0.100")
	makeDotnetRoot(t, oldDir, "windows")
	inst := domain.Installation{Provider: providerID, Version: "9.0.100", Path: oldDir, Managed: true, Active: true, Selected: true}

	up, err := p.PlanUpgrade(context.Background(), rt, inst)
	if err != nil {
		t.Fatalf("PlanUpgrade: %v", err)
	}
	if up.Operation != "upgrade" || up.Target == nil || up.Target.Version != "9.0.201" {
		t.Errorf("upgrade plan = %+v", up.Plan)
	}
	if !up.ActivateAfter {
		t.Errorf("ActivateAfter = false, want true")
	}
	if !strings.Contains(strings.Join(up.Warnings, "\n"), "旧版本") {
		t.Errorf("Warnings = %v", up.Warnings)
	}
	latest := inst
	latest.Version = "9.0.201"
	if _, err := p.PlanUpgrade(context.Background(), rt, latest); !errors.Is(err, ErrAlreadyLatest) {
		t.Errorf("latest upgrade err = %v, want ErrAlreadyLatest", err)
	}
	notManaged := inst
	notManaged.Managed = false
	if _, err := p.PlanUpgrade(context.Background(), rt, notManaged); err == nil {
		t.Errorf("expected non-managed upgrade error")
	}

	if _, err := p.PlanUninstall(context.Background(), rt, inst); err == nil || !strings.Contains(err.Error(), "激活") {
		t.Errorf("active uninstall err = %v", err)
	}
	if _, err := p.PlanUninstall(context.Background(), rt, domain.Installation{Provider: providerID, Path: oldDir, Version: "9.0.100"}); err == nil {
		t.Errorf("expected non-managed uninstall error")
	}
	outside := domain.Installation{Provider: providerID, Path: filepath.Join(tempDir(t), "dotnet"), Managed: true, Version: "9.0.100"}
	if _, err := p.PlanUninstall(context.Background(), rt, outside); err == nil {
		t.Errorf("expected outside managed root error")
	}
	idle := inst
	idle.Active = false
	idle.Selected = false
	un, err := p.PlanUninstall(context.Background(), rt, idle)
	if err != nil {
		t.Fatalf("PlanUninstall: %v", err)
	}
	if !un.Destructive || un.Operation != "uninstall" {
		t.Errorf("uninstall plan = %+v", un.Plan)
	}
	if _, err := un.Apply(context.Background(), planner.NopReporter{}); err != nil {
		t.Fatalf("uninstall Apply: %v", err)
	}
	if _, err := os.Stat(oldDir); !os.IsNotExist(err) {
		t.Errorf("oldDir still exists")
	}
}

func TestPlanUninstallManualNonManaged(t *testing.T) {
	rt, _ := newTestRuntime(t, &fakeExecutor{look: map[string]string{}}, nil)
	p := &Provider{}
	external := filepath.Join(t.TempDir(), "external-dotnet")
	writeTestFile(t, filepath.Join(external, "dotnet.exe"), "stub-dotnet")
	inst := domain.Installation{
		Provider: providerID,
		Name:     ".NET SDK 9.0.100",
		Version:  "9.0.100",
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
	if _, err := plan.Apply(context.Background(), planner.NopReporter{}); err == nil {
		t.Errorf("Apply error = %v, want ErrManualAction", err)
	}
	if _, err := os.Stat(external); err != nil {
		t.Errorf("manual plan must not delete external dir: %v", err)
	}
}

func TestChannelReleaseSupportsNewMetadataFormat(t *testing.T) {
	archive := makeZip(t, map[string]string{"dotnet.exe": "stub-dotnet"})
	sha := sha512Hex(archive)
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/releases-index.json":
			_ = json.NewEncoder(w).Encode(releaseIndex{Releases: []channelEntry{{
				ChannelVersion: "11.0", LatestSDK: "11.0.101", LatestReleaseDate: "2026-12-08",
				ReleaseType: "sts", SupportPhase: "active", ReleasesJSON: srv.URL + "/releases/11.0.json",
			}}})
		case "/releases/11.0.json":
			// Mirrors the live 11.0 metadata shape: "sdk" is an object and
			// "sdks" lists every SDK shipped in the release.
			fmt.Fprintf(w, `{
  "channel-version": "11.0",
  "latest-sdk": "11.0.101",
  "releases": [
    {
      "release-date": "2026-12-08",
      "release-version": "11.0.1",
      "sdk": {
        "version": "11.0.101",
        "files": [{"name": "dotnet-sdk-11.0.101-win-x64.zip", "rid": "win-x64", "url": "%s/files/sdk.zip", "hash": "sha512-%s"}]
      },
      "sdks": [
        {"version": "11.0.101", "files": [{"name": "dotnet-sdk-11.0.101-win-x64.zip", "rid": "win-x64", "url": "%s/files/sdk.zip", "hash": "sha512-%s"}]},
        {"version": "11.0.100", "files": [{"name": "dotnet-sdk-11.0.100-win-x64.zip", "rid": "win-x64", "url": "%s/files/sdk.zip", "hash": "sha512-%s"}]}
      ]
    }
  ]
}`, srv.URL, sha, srv.URL, sha, srv.URL, sha)
		case "/files/sdk.zip":
			_, _ = w.Write(archive)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	rt, paths := newTestRuntime(t, &fakeExecutor{look: map[string]string{}}, srv.Client())
	p := &Provider{ReleasesIndexURL: srv.URL + "/releases-index.json"}

	versions, err := p.ListVersions(context.Background(), rt)
	if err != nil {
		t.Fatalf("ListVersions: %v", err)
	}
	if len(versions) != 1 || versions[0].Version != "11.0.101" {
		t.Fatalf("versions = %+v", versions)
	}

	// The exact SDK listed only in the "sdks" array must resolve as well.
	plan, err := p.PlanInstall(context.Background(), rt, domain.InstallRequest{Version: "11.0.100"})
	if err != nil {
		t.Fatalf("PlanInstall 11.0.100: %v", err)
	}
	if plan.Target == nil || plan.Target.Version != "11.0.100" ||
		plan.Target.Path != filepath.Join(paths.ManagedDir, "dotnet", "11.0.100") {
		t.Fatalf("plan target = %+v", plan.Target)
	}
	if _, err := plan.Apply(context.Background(), planner.NopReporter{}); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if !isRegularFile(filepath.Join(paths.ManagedDir, "dotnet", "11.0.100", "dotnet.exe")) {
		t.Fatalf("dotnet.exe missing after install")
	}
}

func TestChannelReleaseUnmarshalFormats(t *testing.T) {
	legacy := []byte(`{"release-version":"8.0.1","sdk":[{"version":"8.0.100"}]}`)
	var lr channelRelease
	if err := json.Unmarshal(legacy, &lr); err != nil {
		t.Fatalf("legacy unmarshal: %v", err)
	}
	if len(lr.SDK) != 1 || lr.SDK[0].Version != "8.0.100" {
		t.Fatalf("legacy SDK = %+v", lr.SDK)
	}

	current := []byte(`{"release-version":"11.0.1","sdk":{"version":"11.0.101"},"sdks":[{"version":"11.0.101"},{"version":"11.0.100"}]}`)
	var cr channelRelease
	if err := json.Unmarshal(current, &cr); err != nil {
		t.Fatalf("current unmarshal: %v", err)
	}
	if len(cr.SDK) != 2 || cr.SDK[0].Version != "11.0.101" || cr.SDK[1].Version != "11.0.100" {
		t.Fatalf("current SDK = %+v", cr.SDK)
	}

	objectOnly := []byte(`{"sdk":{"version":"11.0.101"}}`)
	var or channelRelease
	if err := json.Unmarshal(objectOnly, &or); err != nil {
		t.Fatalf("object unmarshal: %v", err)
	}
	if len(or.SDK) != 1 || or.SDK[0].Version != "11.0.101" {
		t.Fatalf("object SDK = %+v", or.SDK)
	}
}

func TestStorageDiagnoseAndHelpers(t *testing.T) {
	rt, paths := newTestRuntime(t, &fakeExecutor{look: map[string]string{}}, nil)
	local := filepath.Join(tempDir(t), "local")
	rt.SetOverrides(map[string]string{"LOCALAPPDATA": local, "NUGET_PACKAGES": ""})
	p := &Provider{}
	locs, err := p.StorageLocations(context.Background(), rt)
	if err != nil {
		t.Fatalf("StorageLocations: %v", err)
	}
	if len(locs) != 2 {
		t.Fatalf("locations = %+v, want 2", locs)
	}
	wantPackages := filepath.Join(paths.Home, ".nuget", "packages")
	wantHTTP := filepath.Join(local, "NuGet", "v3-cache")
	if locs[0].Path != wantPackages || !locs[0].Cleanable || locs[0].Risk != "medium" {
		t.Errorf("packages location = %+v", locs[0])
	}
	if locs[1].Path != wantHTTP || !locs[1].Cleanable || locs[1].Risk != "low" {
		t.Errorf("http cache location = %+v", locs[1])
	}
	writeTestFile(t, filepath.Join(wantPackages, "x"), "x")
	override := filepath.Join(tempDir(t), "custom-packages")
	rt.SetOverrides(map[string]string{"LOCALAPPDATA": local, "NUGET_PACKAGES": override})
	locs, _ = p.StorageLocations(context.Background(), rt)
	if locs[0].Path != override || locs[0].Exists {
		t.Errorf("overridden packages location = %+v", locs[0])
	}

	findings, err := p.Diagnose(context.Background(), rt, domain.Detection{
		Provider: providerID,
		Details:  map[string]string{"dotnetRoot": "/missing/dotnet", "dotnetRootValid": "false"},
	})
	if err != nil {
		t.Fatalf("Diagnose: %v", err)
	}
	if !hasFinding(findings, "dotnet.dotnet_root.invalid", "warning") || !hasFinding(findings, "dotnet.not_found", "info") {
		t.Errorf("findings = %+v", findings)
	}
	runtimeOnly, _ := p.Diagnose(context.Background(), rt, domain.Detection{
		Provider:      providerID,
		Found:         true,
		Installations: []domain.Installation{{Path: "/x", Version: "8.0.11", Details: map[string]string{"runtimeOnly": "true"}}},
	})
	if !hasFinding(runtimeOnly, "dotnet.runtime_only", "warning") {
		t.Errorf("runtime-only findings = %+v", runtimeOnly)
	}
	sdkFindings, _ := p.Diagnose(context.Background(), rt, domain.Detection{
		Provider:      providerID,
		Found:         true,
		Installations: []domain.Installation{{Path: "/x", Version: "9.0.201"}},
	})
	if len(sdkFindings) != 0 {
		t.Errorf("sdk findings = %+v", sdkFindings)
	}

	if rid, err := hostRID("windows", "amd64"); err != nil || rid != "win-x64" {
		t.Errorf("hostRID windows/amd64 = %q, %v", rid, err)
	}
	if rid, err := hostRID("darwin", "arm64"); err != nil || rid != "osx-arm64" {
		t.Errorf("hostRID darwin/arm64 = %q, %v", rid, err)
	}
	if _, err := hostRID("plan9", "mips"); err == nil {
		t.Errorf("expected unsupported platform error")
	}
	raw := []byte("abc")
	sum := sha512.Sum512(raw)
	if got := NormalizeSHA512("sha512-" + hex.EncodeToString(sum[:])); got != hex.EncodeToString(sum[:]) {
		t.Errorf("NormalizeSHA512 hex = %q", got)
	}
	if got := NormalizeSHA512("sha512-" + base64.StdEncoding.EncodeToString(sum[:])); got != hex.EncodeToString(sum[:]) {
		t.Errorf("NormalizeSHA512 base64 = %q", got)
	}
	if got := NormalizeSHA512("not-a-hash"); got != "" {
		t.Errorf("NormalizeSHA512 invalid = %q", got)
	}
	if got := NormalizeVersion(".NET SDK 9.0.201"); got != "9.0.201" {
		t.Errorf("NormalizeVersion = %q", got)
	}
	if CompareVersions("10.0.100-preview.1", "9.0.201") <= 0 || CompareVersions("9.0.201", "9.0.200") <= 0 {
		t.Errorf("CompareVersions order wrong")
	}
	if CompareVersions("9.0.201", "9.0.201-preview.1") <= 0 {
		t.Errorf("stable should be newer than preview")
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
