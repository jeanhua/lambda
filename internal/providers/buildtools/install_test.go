package buildtools

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
	"github.com/jeanhua/lambda/internal/planner"
)

func TestMavenInstallPlanAndApplySHA512Fallback(t *testing.T) {
	exec := &fakeExecutor{}
	rt, _ := newTestRuntime(t, exec)
	rt.GOOS = "windows"
	rt.GOARCH = "amd64"
	version := "3.9.9"
	filename := "apache-maven-3.9.9-bin.zip"
	archive := makeZipBytes(t, map[string]string{
		"apache-maven-3.9.9/bin/mvn.cmd": "fake-mvn-cmd",
		"apache-maven-3.9.9/bin/mvn":     "fake-mvn-sh",
		"apache-maven-3.9.9/README.txt":  "readme",
	})
	digest := sha512Hex(archive)
	var archiveRequests int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/metadata.xml":
			_, _ = fmt.Fprintf(w, `<metadata><versioning><versions><version>%s</version></versions></versioning></metadata>`, version)
		case "/archive/maven/maven-3/3.9.9/binaries/" + filename + ".sha512":
			_, _ = w.Write([]byte(digest + "\n"))
		case "/archive/maven/maven-3/3.9.9/binaries/" + filename:
			atomic.AddInt32(&archiveRequests, 1)
			_, _ = w.Write(archive)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	rt.HTTP = srv.Client()
	p := NewMaven()
	p.BaseURL = srv.URL + "/metadata.xml"
	p.DistBaseURL = srv.URL + "/dist"
	p.ArchiveBaseURL = srv.URL + "/archive"

	plan, err := p.PlanInstall(context.Background(), rt, domain.InstallRequest{
		Provider: "maven",
		Version:  version,
		Activate: true,
	})
	if err != nil {
		t.Fatalf("PlanInstall: %v", err)
	}
	targetDir := filepath.Join(rt.Paths.ManagedDir, "maven", version)
	exePath := filepath.Join(targetDir, "bin", "mvn.cmd")
	if plan.Provider != domain.ProviderMaven || plan.Operation != "install" || !plan.ActivateAfter {
		t.Errorf("plan metadata = %+v", plan)
	}
	if plan.Target == nil || plan.Target.Path != targetDir || plan.Target.Executable != exePath {
		t.Fatalf("target = %+v", plan.Target)
	}
	if plan.Target.Source != sourceManaged || !plan.Target.Managed || plan.Target.Active {
		t.Errorf("target flags = %+v", plan.Target)
	}
	if plan.Target.Activation == nil || plan.Target.Activation.Env["MAVEN_HOME"] != targetDir {
		t.Errorf("activation = %+v", plan.Target.Activation)
	}
	if len(plan.Target.Activation.PathDirs) != 1 || plan.Target.Activation.PathDirs[0] != filepath.Join(targetDir, "bin") {
		t.Errorf("activation path dirs = %+v", plan.Target.Activation.PathDirs)
	}
	if len(plan.Warnings) == 0 {
		t.Error("expected JDK warning")
	}
	foundSHA512 := false
	for _, step := range plan.Steps {
		if strings.Contains(step.Title, "SHA-512") {
			foundSHA512 = true
		}
	}
	if !foundSHA512 {
		t.Errorf("steps should mention SHA-512: %+v", plan.Steps)
	}
	if got := atomic.LoadInt32(&archiveRequests); got != 0 {
		t.Errorf("planning must not download archive, got %d requests", got)
	}
	if _, err := os.Stat(targetDir); !os.IsNotExist(err) {
		t.Fatalf("planning must be read-only: %v", err)
	}

	var lastProgress int
	res, err := plan.Apply(context.Background(), planner.FuncReporter{
		OnProgress: func(percent int, message string) {
			if percent >= 0 {
				lastProgress = percent
			}
		},
	})
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if lastProgress != 100 {
		t.Errorf("last progress = %d, want 100", lastProgress)
	}
	if res.Outputs["version"] != version || res.Outputs["path"] != targetDir || res.Outputs["executable"] != exePath {
		t.Errorf("outputs = %+v", res.Outputs)
	}
	if len(res.ChangedPaths) != 1 || res.ChangedPaths[0] != targetDir {
		t.Errorf("changed paths = %+v", res.ChangedPaths)
	}
	data, err := os.ReadFile(exePath)
	if err != nil || string(data) != "fake-mvn-cmd" {
		t.Errorf("installed exe = %q, %v", string(data), err)
	}
	if _, err := os.Stat(filepath.Join(targetDir, "README.txt")); err != nil {
		t.Errorf("README missing: %v", err)
	}
	if _, err := os.Stat(filepath.Join(rt.Paths.DownloadsDir, "maven", filename)); err != nil {
		t.Errorf("archive cache missing: %v", err)
	}
	cleanupStagingDirs(t, filepath.Join(rt.Paths.ManagedDir, "maven"))

	if _, err := p.PlanInstall(context.Background(), rt, domain.InstallRequest{Provider: "maven", Version: version}); err == nil || !strings.Contains(err.Error(), "已安装") {
		t.Errorf("existing version error = %v", err)
	}
}

func TestMavenInstallCustomRoot(t *testing.T) {
	rt, _ := newTestRuntime(t, &fakeExecutor{})
	rt.GOOS = "windows"
	rt.GOARCH = "amd64"
	version := "3.9.9"
	filename := "apache-maven-3.9.9-bin.zip"
	archive := makeZipBytes(t, map[string]string{"apache-maven-3.9.9/bin/mvn.cmd": "fake-mvn-cmd"})
	digest := sha512Hex(archive)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/metadata.xml":
			_, _ = fmt.Fprintf(w, `<metadata><versioning><versions><version>%s</version></versions></versioning></metadata>`, version)
		case "/archive/maven/maven-3/3.9.9/binaries/" + filename + ".sha512":
			_, _ = w.Write([]byte(digest + "\n"))
		case "/archive/maven/maven-3/3.9.9/binaries/" + filename:
			_, _ = w.Write(archive)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	rt.HTTP = srv.Client()
	p := NewMaven()
	p.BaseURL = srv.URL + "/metadata.xml"
	p.DistBaseURL = srv.URL + "/dist"
	p.ArchiveBaseURL = srv.URL + "/archive"
	customRoot := filepath.Join(t.TempDir(), "custom-maven")
	targetDir := filepath.Join(customRoot, version)

	plan, err := p.PlanInstall(context.Background(), rt, domain.InstallRequest{Provider: "maven", Version: version, InstallRoot: customRoot})
	if err != nil {
		t.Fatalf("PlanInstall: %v", err)
	}
	if plan.Target == nil || plan.Target.Path != targetDir || plan.Target.Managed {
		t.Fatalf("target = %+v", plan.Target)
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
	if data, err := os.ReadFile(filepath.Join(targetDir, "bin", "mvn.cmd")); err != nil || string(data) != "fake-mvn-cmd" {
		t.Errorf("installed mvn.cmd = (%q, %v)", string(data), err)
	}
	if _, err := os.Stat(filepath.Join(rt.Paths.ManagedDir, "maven")); !os.IsNotExist(err) {
		t.Errorf("managed provider root should not be created for custom install: %v", err)
	}
}

func TestMavenChecksumMismatchCleansUp(t *testing.T) {
	exec := &fakeExecutor{}
	rt, _ := newTestRuntime(t, exec)
	rt.GOOS = "linux"
	version := "3.9.10"
	filename := "apache-maven-3.9.10-bin.tar.gz"
	archive := makeTarGzBytes(t, map[string]string{
		"apache-maven-3.9.10/bin/mvn": "fake-mvn",
	})
	wrong := strings.Repeat("f", 128)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/metadata.xml":
			_, _ = fmt.Fprintf(w, `<metadata><versioning><versions><version>%s</version></versions></versioning></metadata>`, version)
		case r.URL.Path == "/dist/maven/maven-3/3.9.10/binaries/"+filename+".sha512":
			_, _ = w.Write([]byte(wrong))
		case strings.HasSuffix(r.URL.Path, filename):
			_, _ = w.Write(archive)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	rt.HTTP = srv.Client()
	p := NewMaven()
	p.BaseURL = srv.URL + "/metadata.xml"
	p.DistBaseURL = srv.URL + "/dist"
	p.ArchiveBaseURL = srv.URL + "/archive"
	plan, err := p.PlanInstall(context.Background(), rt, domain.InstallRequest{Provider: "maven", Version: version})
	if err != nil {
		t.Fatalf("PlanInstall: %v", err)
	}
	if _, err := plan.Apply(context.Background(), planner.NopReporter{}); err == nil || !strings.Contains(err.Error(), "SHA-512") {
		t.Fatalf("expected SHA-512 mismatch, got %v", err)
	}
	if _, err := os.Stat(plan.Target.Path); !os.IsNotExist(err) {
		t.Errorf("target dir must not exist after checksum failure: %v", err)
	}
	cleanupStagingDirs(t, filepath.Join(rt.Paths.ManagedDir, "maven"))
}

func TestGradleInstallUpgradeAndUninstall(t *testing.T) {
	exec := &fakeExecutor{}
	rt, _ := newTestRuntime(t, exec)
	rt.GOOS = "linux"
	rt.GOARCH = "amd64"
	makeArchive := func(version string) ([]byte, string) {
		name := "gradle-" + version + "-bin.zip"
		archive := makeZipBytes(t, map[string]string{
			"gradle-" + version + "/bin/gradle": "fake-gradle-" + version,
			"gradle-" + version + "/README.txt": "readme-" + version,
		})
		return archive, name
	}
	archiveNew, fileNew := makeArchive("9.10.0")
	archiveOld, fileOld := makeArchive("9.9.4")
	sumNew := sha256Hex(archiveNew)
	sumOld := sha256Hex(archiveOld)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/versions/all":
			_, _ = w.Write([]byte(`[
				{"version":"9.10.0","buildTime":"20261012000000+0000","current":true,"released":true},
				{"version":"9.9.4","buildTime":"20260915000000+0000","released":true},
				{"version":"9.11.0-rc-1","buildTime":"20261015000000+0000","activeRc":true,"released":true}
			]`))
		case "/distributions/" + fileNew + ".sha256":
			_, _ = w.Write([]byte(sumNew + "  " + fileNew + "\n"))
		case "/distributions/" + fileNew:
			_, _ = w.Write(archiveNew)
		case "/distributions/" + fileOld + ".sha256":
			_, _ = w.Write([]byte(sumOld + "\n"))
		case "/distributions/" + fileOld:
			_, _ = w.Write(archiveOld)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	rt.HTTP = srv.Client()
	p := NewGradle()
	p.BaseURL = srv.URL

	plan, err := p.PlanInstall(context.Background(), rt, domain.InstallRequest{Provider: "gradle", Version: "9.9.4"})
	if err != nil {
		t.Fatalf("PlanInstall: %v", err)
	}
	if !strings.Contains(plan.Steps[0].Title, "解析") {
		t.Errorf("steps = %+v", plan.Steps)
	}
	if len(plan.Warnings) == 0 {
		t.Error("expected JDK warning for Gradle")
	}
	if _, err := plan.Apply(context.Background(), planner.NopReporter{}); err != nil {
		t.Fatalf("Apply install: %v", err)
	}
	oldDir := filepath.Join(rt.Paths.ManagedDir, "gradle", "9.9.4")
	if data, err := os.ReadFile(filepath.Join(oldDir, "bin", "gradle")); err != nil || string(data) != "fake-gradle-9.9.4" {
		t.Errorf("installed gradle = %q, %v", string(data), err)
	}

	inst := domain.Installation{
		ID:         core.InstallationID(domain.ProviderGradle, core.CanonicalPath(oldDir)),
		Provider:   domain.ProviderGradle,
		Name:       "Gradle",
		Version:    "9.9.4",
		Path:       oldDir,
		Executable: filepath.Join(oldDir, "bin", "gradle"),
		Source:     sourceManaged,
		Managed:    true,
	}
	selectedInst := inst
	selectedInst.Selected = true
	upgrade, err := p.PlanUpgrade(context.Background(), rt, selectedInst)
	if err != nil {
		t.Fatalf("PlanUpgrade: %v", err)
	}
	if upgrade.Operation != "upgrade" || !upgrade.ActivateAfter {
		t.Errorf("upgrade metadata = %+v", upgrade)
	}
	if upgrade.Target == nil || upgrade.Target.Version != "9.10.0" {
		t.Fatalf("upgrade target = %+v", upgrade.Target)
	}
	if len(upgrade.Warnings) == 0 || !strings.Contains(upgrade.Summary, "9.9.4") || !strings.Contains(upgrade.Summary, "9.10.0") {
		t.Errorf("upgrade summary/warnings = %q / %v", upgrade.Summary, upgrade.Warnings)
	}
	if _, err := upgrade.Apply(context.Background(), planner.NopReporter{}); err != nil {
		t.Fatalf("Apply upgrade: %v", err)
	}
	newDir := filepath.Join(rt.Paths.ManagedDir, "gradle", "9.10.0")
	if _, err := os.Stat(filepath.Join(newDir, "bin", "gradle")); err != nil {
		t.Errorf("new version missing: %v", err)
	}
	if _, err := os.Stat(oldDir); err != nil {
		t.Errorf("old version should be kept: %v", err)
	}
	latest := inst
	latest.Version = "9.10.0"
	if _, err := p.PlanUpgrade(context.Background(), rt, latest); err == nil || !strings.Contains(err.Error(), "最新") {
		t.Errorf("already latest error = %v", err)
	}

	// Uninstall is only allowed for inactive managed version directories.
	active := inst
	active.Active = true
	if _, err := p.PlanUninstall(context.Background(), rt, active); err == nil || !strings.Contains(err.Error(), "激活") {
		t.Errorf("active uninstall error = %v", err)
	}
	selected := inst
	selected.Selected = true
	if _, err := p.PlanUninstall(context.Background(), rt, selected); err == nil || !strings.Contains(err.Error(), "激活") {
		t.Errorf("selected uninstall error = %v", err)
	}
	uninst, err := p.PlanUninstall(context.Background(), rt, inst)
	if err != nil {
		t.Fatalf("PlanUninstall: %v", err)
	}
	if !uninst.Destructive || uninst.Operation != "uninstall" {
		t.Errorf("uninstall plan = %+v", uninst)
	}
	if _, err := os.Stat(oldDir); err != nil {
		t.Fatalf("planning must not delete: %v", err)
	}
	if _, err := uninst.Apply(context.Background(), planner.NopReporter{}); err != nil {
		t.Fatalf("Apply uninstall: %v", err)
	}
	if _, err := os.Stat(oldDir); !os.IsNotExist(err) {
		t.Errorf("uninstalled dir still exists: %v", err)
	}
}

func TestCMakeInstallAndPlatformValidation(t *testing.T) {
	exec := &fakeExecutor{}
	rt, _ := newTestRuntime(t, exec)
	rt.GOOS = "linux"
	rt.GOARCH = "amd64"
	version := "4.5.2"
	filename := "cmake-4.5.2-linux-x86_64.tar.gz"
	archive := makeTarGzBytes(t, map[string]string{
		"cmake-4.5.2-linux-x86_64/bin/cmake": "fake-cmake",
		"cmake-4.5.2-linux-x86_64/share/x":   "data",
	})
	sum := sha256Hex(archive)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/Kitware/CMake/tags":
			_, _ = w.Write([]byte(`[{"name":"v4.5.2"},{"name":"v4.5.1"}]`))
		case "/dl/v4.5.2/cmake-4.5.2-SHA-256.txt":
			_, _ = fmt.Fprintf(w, "%s  %s\n%s  other.tar.gz\n", sum, filename, strings.Repeat("0", 64))
		case "/dl/v4.5.2/" + filename:
			_, _ = w.Write(archive)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	rt.HTTP = srv.Client()
	p := NewCMake()
	p.BaseURL = srv.URL
	p.DownloadBaseURL = srv.URL + "/dl"

	plan, err := p.PlanInstall(context.Background(), rt, domain.InstallRequest{Provider: "cmake", Version: "4.5.2", Activate: true})
	if err != nil {
		t.Fatalf("PlanInstall: %v", err)
	}
	targetDir := filepath.Join(rt.Paths.ManagedDir, "cmake", version)
	if plan.Target == nil || plan.Target.Version != version || plan.Target.Path != targetDir {
		t.Fatalf("target = %+v", plan.Target)
	}
	if plan.Target.Executable != filepath.Join(targetDir, "bin", "cmake") {
		t.Errorf("executable = %q", plan.Target.Executable)
	}
	if plan.Target.Activation == nil || len(plan.Target.Activation.Env) != 0 {
		t.Errorf("cmake activation env should be empty: %+v", plan.Target.Activation)
	}
	if _, err := plan.Apply(context.Background(), planner.NopReporter{}); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if data, err := os.ReadFile(filepath.Join(targetDir, "bin", "cmake")); err != nil || string(data) != "fake-cmake" {
		t.Errorf("installed cmake = %q, %v", string(data), err)
	}
	cleanupStagingDirs(t, filepath.Join(rt.Paths.ManagedDir, "cmake"))

	// Unsupported platforms fail during planning without network access.
	rt.GOOS = "freebsd"
	if _, err := p.PlanInstall(context.Background(), rt, domain.InstallRequest{Provider: "cmake"}); err == nil || !strings.Contains(err.Error(), "不支持的操作系统") {
		t.Errorf("unsupported OS error = %v", err)
	}
	rt.GOOS = "windows"
	rt.GOARCH = "riscv64"
	if _, err := p.PlanInstall(context.Background(), rt, domain.InstallRequest{Provider: "cmake"}); err == nil || !strings.Contains(err.Error(), "不支持的处理器架构") {
		t.Errorf("unsupported arch error = %v", err)
	}
}

func TestCMakeDarwinBundleInstall(t *testing.T) {
	exec := &fakeExecutor{}
	rt, _ := newTestRuntime(t, exec)
	rt.GOOS = "darwin"
	rt.GOARCH = "arm64"
	version := "4.5.2"
	filename := "cmake-4.5.2-macos-universal.tar.gz"
	archive := makeTarGzBytes(t, map[string]string{
		"cmake-4.5.2-macos-universal/CMake.app/Contents/bin/cmake":  "fake-cmake-macos",
		"cmake-4.5.2-macos-universal/CMake.app/Contents/share/x":    "data",
		"cmake-4.5.2-macos-universal/CMake.app/Contents/Info.plist": "plist",
	})
	sum := sha256Hex(archive)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/Kitware/CMake/tags":
			_, _ = w.Write([]byte(`[{"name":"v4.5.2"}]`))
		case "/dl/v4.5.2/cmake-4.5.2-SHA-256.txt":
			_, _ = fmt.Fprintf(w, "%s  %s\n", sum, filename)
		case "/dl/v4.5.2/" + filename:
			_, _ = w.Write(archive)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	rt.HTTP = srv.Client()
	p := NewCMake()
	p.BaseURL = srv.URL
	p.DownloadBaseURL = srv.URL + "/dl"

	plan, err := p.PlanInstall(context.Background(), rt, domain.InstallRequest{Provider: "cmake", Version: version})
	if err != nil {
		t.Fatalf("PlanInstall: %v", err)
	}
	targetDir := filepath.Join(rt.Paths.ManagedDir, "cmake", version)
	if plan.Target == nil || plan.Target.Executable != filepath.Join(targetDir, "bin", "cmake") {
		t.Fatalf("target = %+v", plan.Target)
	}
	if _, err := plan.Apply(context.Background(), planner.NopReporter{}); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if data, err := os.ReadFile(filepath.Join(targetDir, "bin", "cmake")); err != nil || string(data) != "fake-cmake-macos" {
		t.Errorf("installed cmake = %q, %v", string(data), err)
	}
	if data, err := os.ReadFile(filepath.Join(targetDir, "share", "x")); err != nil || string(data) != "data" {
		t.Errorf("installed share file = %q, %v", string(data), err)
	}
	if _, err := os.Stat(filepath.Join(targetDir, "CMake.app")); !os.IsNotExist(err) {
		t.Errorf("CMake.app bundle wrapper should be flattened, stat err = %v", err)
	}
	cleanupStagingDirs(t, filepath.Join(rt.Paths.ManagedDir, "cmake"))
}

func TestCMakeAssetNames(t *testing.T) {
	cases := []struct {
		goos, goarch, want string
	}{
		{"windows", "amd64", "cmake-4.5.2-windows-x86_64.zip"},
		{"windows", "arm64", "cmake-4.5.2-windows-arm64.zip"},
		{"windows", "386", "cmake-4.5.2-windows-i386.zip"},
		{"linux", "amd64", "cmake-4.5.2-linux-x86_64.tar.gz"},
		{"linux", "arm64", "cmake-4.5.2-linux-aarch64.tar.gz"},
		{"darwin", "amd64", "cmake-4.5.2-macos-universal.tar.gz"},
		{"darwin", "arm64", "cmake-4.5.2-macos-universal.tar.gz"},
	}
	for _, tc := range cases {
		got, err := cmakeAssetName(tc.goos, tc.goarch, "4.5.2")
		if err != nil || got != tc.want {
			t.Errorf("cmakeAssetName(%s,%s) = %q, %v; want %q", tc.goos, tc.goarch, got, err, tc.want)
		}
	}
}

func TestVcpkgInstallFlow(t *testing.T) {
	commit := strings.Repeat("a", 40)
	exec := &fakeExecutor{}
	rt, base := newTestRuntime(t, exec)
	rt.GOOS = "windows"
	rt.GOARCH = "amd64"
	gitPath := filepath.Join(base, "bin", "git.exe")
	writeFile(t, gitPath, "fake-git")
	exec.lookPaths = map[string]string{"git": gitPath}
	var cloned bool
	exec.setRun(func(ctx context.Context, req core.ExecRequest) (core.ExecResult, error) {
		switch filepath.Base(req.Command) {
		case "git.exe":
			if len(req.Args) > 0 && req.Args[0] == "clone" {
				cloned = true
				if req.Args[len(req.Args)-1] == "" {
					t.Error("clone destination missing")
				}
				repoDir := req.Args[len(req.Args)-1]
				writeFile(t, filepath.Join(repoDir, "bootstrap-vcpkg.bat"), "@echo off\n")
				return core.ExecResult{}, nil
			}
			if len(req.Args) >= 2 && req.Args[0] == "-C" && req.Args[2] == "rev-parse" {
				if !cloned {
					t.Error("rev-parse ran before clone")
				}
				return core.ExecResult{Stdout: commit + "\n"}, nil
			}
			return core.ExecResult{ExitCode: 1}, fmt.Errorf("unexpected git args %v", req.Args)
		default:
			if strings.HasSuffix(req.Command, "bootstrap-vcpkg.bat") {
				if req.Dir == "" {
					t.Error("bootstrap Dir should be repository directory")
				}
				writeFile(t, filepath.Join(req.Dir, "vcpkg.exe"), "fake-vcpkg-exe")
				return core.ExecResult{}, nil
			}
			return core.ExecResult{ExitCode: 1}, fmt.Errorf("unexpected command %s %v", req.Command, req.Args)
		}
	})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/microsoft/vcpkg/tags" {
			http.NotFound(w, r)
			return
		}
		_, _ = fmt.Fprintf(w, `[{"name":"2026.10.16","commit":{"sha":"%s"}}]`, commit)
	}))
	defer srv.Close()
	rt.HTTP = srv.Client()
	p := NewVcpkg()
	p.BaseURL = srv.URL
	p.GitURL = "https://example.invalid/vcpkg.git"

	plan, err := p.PlanInstall(context.Background(), rt, domain.InstallRequest{
		Provider: "vcpkg",
		Version:  "2026.10.16",
		Activate: true,
	})
	if err != nil {
		t.Fatalf("PlanInstall: %v", err)
	}
	targetDir := filepath.Join(rt.Paths.ManagedDir, "vcpkg", "2026.10.16")
	if plan.Target == nil || plan.Target.Version != "2026.10.16" || plan.Target.Path != targetDir {
		t.Fatalf("target = %+v", plan.Target)
	}
	if plan.Target.Details["tag"] != "2026.10.16" || plan.Target.Details["commit"] != commit {
		t.Errorf("target details = %+v", plan.Target.Details)
	}
	if plan.Target.Activation == nil || plan.Target.Activation.Env["VCPKG_ROOT"] != targetDir {
		t.Errorf("activation = %+v", plan.Target.Activation)
	}
	if len(plan.Target.Activation.PathDirs) != 1 || plan.Target.Activation.PathDirs[0] != targetDir {
		t.Errorf("activation path dirs = %+v", plan.Target.Activation.PathDirs)
	}
	if !plan.ActivateAfter {
		t.Error("ActivateAfter should mirror request")
	}
	if _, err := os.Stat(targetDir); !os.IsNotExist(err) {
		t.Fatalf("planning must be read-only: %v", err)
	}
	res, err := plan.Apply(context.Background(), planner.NopReporter{})
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if res.Outputs["tag"] != "2026.10.16" || res.Outputs["commit"] != commit || res.Outputs["path"] != targetDir {
		t.Errorf("outputs = %+v", res.Outputs)
	}
	if data, err := os.ReadFile(filepath.Join(targetDir, "vcpkg.exe")); err != nil || string(data) != "fake-vcpkg-exe" {
		t.Errorf("installed vcpkg = %q, %v", string(data), err)
	}
	if _, err := os.Stat(filepath.Join(targetDir, "bootstrap-vcpkg.bat")); err != nil {
		t.Errorf("bootstrap script missing in installed repo: %v", err)
	}
	cleanupStagingDirs(t, filepath.Join(rt.Paths.ManagedDir, "vcpkg"))

	var sawClone, sawRevParse, sawBootstrap bool
	for _, req := range exec.Calls() {
		if len(req.Args) > 0 && req.Args[0] == "clone" {
			sawClone = true
			joined := strings.Join(req.Args, " ")
			if !strings.Contains(joined, "--depth 1") || !strings.Contains(joined, "--branch 2026.10.16") {
				t.Errorf("clone args = %v", req.Args)
			}
		}
		if len(req.Args) >= 3 && req.Args[2] == "rev-parse" {
			sawRevParse = true
		}
		if strings.HasSuffix(req.Command, "bootstrap-vcpkg.bat") {
			sawBootstrap = true
			if len(req.Args) != 1 || req.Args[0] != "-disableMetrics" {
				t.Errorf("bootstrap args = %v", req.Args)
			}
		}
	}
	if !sawClone || !sawRevParse || !sawBootstrap {
		t.Errorf("expected clone, rev-parse and bootstrap calls: clone=%v rev=%v bootstrap=%v", sawClone, sawRevParse, sawBootstrap)
	}
}

func TestVcpkgCommitMismatchCleansUp(t *testing.T) {
	commit := strings.Repeat("a", 40)
	exec := &fakeExecutor{}
	rt, base := newTestRuntime(t, exec)
	rt.GOOS = "windows"
	gitPath := filepath.Join(base, "bin", "git.exe")
	writeFile(t, gitPath, "fake-git")
	exec.lookPaths = map[string]string{"git": gitPath}
	exec.setRun(func(ctx context.Context, req core.ExecRequest) (core.ExecResult, error) {
		if len(req.Args) > 0 && req.Args[0] == "clone" {
			writeFile(t, filepath.Join(req.Args[len(req.Args)-1], "bootstrap-vcpkg.bat"), "@echo off\n")
			return core.ExecResult{}, nil
		}
		if len(req.Args) >= 3 && req.Args[2] == "rev-parse" {
			return core.ExecResult{Stdout: strings.Repeat("b", 40) + "\n"}, nil
		}
		return core.ExecResult{ExitCode: 1}, fmt.Errorf("unexpected command")
	})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprintf(w, `[{"name":"2026.10.16","commit":{"sha":"%s"}}]`, commit)
	}))
	defer srv.Close()
	rt.HTTP = srv.Client()
	p := NewVcpkg()
	p.BaseURL = srv.URL
	p.GitURL = "https://example.invalid/vcpkg.git"
	plan, err := p.PlanInstall(context.Background(), rt, domain.InstallRequest{Provider: "vcpkg", Version: "2026.10.16"})
	if err != nil {
		t.Fatalf("PlanInstall: %v", err)
	}
	if _, err := plan.Apply(context.Background(), planner.NopReporter{}); err == nil || !strings.Contains(err.Error(), "提交校验失败") {
		t.Fatalf("expected commit mismatch error, got %v", err)
	}
	if _, err := os.Stat(plan.Target.Path); !os.IsNotExist(err) {
		t.Errorf("target must not exist after commit mismatch: %v", err)
	}
	cleanupStagingDirs(t, filepath.Join(rt.Paths.ManagedDir, "vcpkg"))
}

func TestVcpkgRequiresGitAndRefusesExisting(t *testing.T) {
	commit := strings.Repeat("a", 40)
	exec := &fakeExecutor{}
	rt, _ := newTestRuntime(t, exec)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprintf(w, `[{"name":"2026.10.16","commit":{"sha":"%s"}}]`, commit)
	}))
	defer srv.Close()
	rt.HTTP = srv.Client()
	p := NewVcpkg()
	p.BaseURL = srv.URL
	if _, err := p.PlanInstall(context.Background(), rt, domain.InstallRequest{Provider: "vcpkg", Version: "2026.10.16"}); err == nil || !strings.Contains(err.Error(), "Git") {
		t.Errorf("missing git error = %v", err)
	}
	exec.lookPaths = map[string]string{"git": "git"}
	target := filepath.Join(rt.Paths.ManagedDir, "vcpkg", "2026.10.16")
	writeFile(t, filepath.Join(target, "vcpkg.exe"), "old")
	if _, err := p.PlanInstall(context.Background(), rt, domain.InstallRequest{Provider: "vcpkg", Version: "2026.10.16"}); err == nil || !strings.Contains(err.Error(), "已安装") {
		t.Errorf("existing target error = %v", err)
	}
}

func TestPlanUninstallSafetyAndApply(t *testing.T) {
	rt, _ := newTestRuntime(t, &fakeExecutor{})
	p := NewMaven()
	root := filepath.Join(rt.Paths.ManagedDir, "maven")
	dir := filepath.Join(root, "3.9.9")
	writeFile(t, filepath.Join(dir, "bin", "mvn"), "fake")
	inst := domain.Installation{
		ID:         core.InstallationID(domain.ProviderMaven, core.CanonicalPath(dir)),
		Provider:   domain.ProviderMaven,
		Name:       "Apache Maven",
		Version:    "3.9.9",
		Path:       dir,
		Executable: filepath.Join(dir, "bin", "mvn"),
		Source:     sourceManaged,
		Managed:    true,
	}

	nonManaged := inst
	nonManaged.Managed = false
	if _, err := p.PlanUninstall(context.Background(), rt, nonManaged); err == nil || !strings.Contains(err.Error(), "托管目录内") {
		t.Errorf("non-managed inside managed root error = %v", err)
	}
	externalRoot := filepath.Join(t.TempDir(), "external-maven")
	writeFile(t, filepath.Join(externalRoot, "bin", "mvn"), "external")
	external := inst
	external.Managed = false
	external.Path = externalRoot
	manualPlan, err := p.PlanUninstall(context.Background(), rt, external)
	if err != nil {
		t.Fatalf("external non-managed PlanUninstall: %v", err)
	}
	if !manualPlan.Manual || len(manualPlan.Commands) != 1 || !strings.Contains(manualPlan.Commands[0], externalRoot) {
		t.Errorf("manual plan = %+v", manualPlan.Plan)
	}
	if _, err := manualPlan.Apply(context.Background(), planner.NopReporter{}); err == nil {
		t.Fatal("manual plan Apply should fail with ErrManualAction")
	} else {
		var me planner.ErrManualAction
		if !errors.As(err, &me) {
			t.Errorf("Apply error = %T %v, want ErrManualAction", err, err)
		}
	}
	if _, err := os.Stat(externalRoot); err != nil {
		t.Errorf("manual plan must not delete external dir: %v", err)
	}
	forged := nonManaged
	forged.Managed = true
	forged.Path = filepath.Join(tempDir(t), "outside")
	if _, err := p.PlanUninstall(context.Background(), rt, forged); err == nil {
		t.Error("forged managed path outside managed dir must be refused")
	}
	nested := inst
	nested.Path = filepath.Join(root, "nested", "3.9.9")
	if _, err := p.PlanUninstall(context.Background(), rt, nested); err == nil {
		t.Error("nested path must be refused")
	}
	rootInst := inst
	rootInst.Path = root
	if _, err := p.PlanUninstall(context.Background(), rt, rootInst); err == nil {
		t.Error("managed root must be refused")
	}
	selectedRuntime := inst
	rt.SetSelected(domain.ProviderMaven, selectedRuntime)
	if _, err := p.PlanUninstall(context.Background(), rt, inst); err == nil || !strings.Contains(err.Error(), "激活") {
		t.Errorf("runtime-selected uninstall error = %v", err)
	}
	rt.ClearSelected(domain.ProviderMaven)

	plan, err := p.PlanUninstall(context.Background(), rt, inst)
	if err != nil {
		t.Fatalf("PlanUninstall: %v", err)
	}
	if !plan.Destructive || len(plan.Steps) < 2 || plan.Provider != domain.ProviderMaven {
		t.Errorf("plan = %+v", plan)
	}
	if _, err := os.Stat(dir); err != nil {
		t.Fatalf("planning must not delete: %v", err)
	}
	res, err := plan.Apply(context.Background(), planner.NopReporter{})
	if err != nil {
		t.Fatalf("Apply uninstall: %v", err)
	}
	if len(res.ChangedPaths) != 1 || res.ChangedPaths[0] != dir {
		t.Errorf("changed paths = %+v", res.ChangedPaths)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Errorf("dir still exists after uninstall: %v", err)
	}

	// Environment-root invalid values are reported during detection.
	overrideEnv(rt, map[string]string{"GRADLE_HOME": filepath.Join(rt.Paths.Home, "no-gradle")})
	det, err := NewGradle().Detect(context.Background(), rt)
	if err != nil {
		t.Fatalf("Detect: %v", err)
	}
	found := false
	for _, issue := range det.Issues {
		if strings.Contains(issue, "GRADLE_HOME") {
			found = true
		}
	}
	if !found {
		t.Errorf("expected GRADLE_HOME issue, got %v", det.Issues)
	}
}
