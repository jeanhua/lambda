package buildtools

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
)

func findInstallationByPath(det domain.Detection, path string) *domain.Installation {
	for i := range det.Installations {
		if strings.EqualFold(filepath.Clean(det.Installations[i].Path), filepath.Clean(path)) {
			return &det.Installations[i]
		}
	}
	return nil
}

func TestDetectManagedMavenActive(t *testing.T) {
	exec := &fakeExecutor{}
	rt, _ := newTestRuntime(t, exec)
	rt.GOOS = "linux"
	root := filepath.Join(rt.Paths.ManagedDir, "maven", "3.9.9")
	exe := filepath.Join(root, "bin", "mvn")
	writeFile(t, exe, "#!/bin/sh\n")
	exec.lookPaths = map[string]string{"mvn": exe}
	exec.setRun(func(ctx context.Context, req core.ExecRequest) (core.ExecResult, error) {
		if req.Command != exe {
			return core.ExecResult{ExitCode: 1}, fmt.Errorf("unexpected command %s", req.Command)
		}
		if len(req.Args) != 1 || req.Args[0] != "-version" {
			t.Errorf("mvn args = %v", req.Args)
		}
		if req.Timeout <= 0 {
			t.Error("probe timeout must be set")
		}
		return core.ExecResult{Stdout: "Apache Maven 3.9.9 (abcdef)\nMaven home: " + root + "\n"}, nil
	})
	p := NewMaven()
	det, err := p.Detect(context.Background(), rt)
	if err != nil {
		t.Fatalf("Detect: %v", err)
	}
	inst := findInstallationByPath(det, root)
	if inst == nil {
		t.Fatalf("managed Maven not detected: %+v", det)
	}
	if inst.Version != "3.9.9" || !inst.Managed || !inst.Active || inst.Source != sourceManaged {
		t.Errorf("installation = %+v", inst)
	}
	if inst.Executable != exe || inst.Activation == nil {
		t.Errorf("executable/activation = %q / %+v", inst.Executable, inst.Activation)
	}
	if len(inst.Activation.PathDirs) != 1 || inst.Activation.PathDirs[0] != filepath.Join(root, "bin") {
		t.Errorf("activation path dirs = %+v", inst.Activation.PathDirs)
	}
	if inst.Activation.Env["MAVEN_HOME"] != root {
		t.Errorf("activation env = %+v", inst.Activation.Env)
	}
	if inst.RawVersion == "" || !strings.Contains(inst.RawVersion, "Apache Maven 3.9.9") {
		t.Errorf("raw version = %q", inst.RawVersion)
	}
	if det.ActiveID != inst.ID {
		t.Errorf("ActiveID = %q, want %q", det.ActiveID, inst.ID)
	}
	if !det.Found {
		t.Error("det.Found should be true")
	}
	if det.Details["mavenHome"] != "" && det.Details["pathExecutable"] != exe {
		t.Errorf("details = %+v", det.Details)
	}
}

func TestDetectVcpkgManagedTag(t *testing.T) {
	exec := &fakeExecutor{}
	rt, _ := newTestRuntime(t, exec)
	rt.GOOS = "windows"
	root := filepath.Join(rt.Paths.ManagedDir, "vcpkg", "2026.10.16")
	exe := filepath.Join(root, "vcpkg.exe")
	writeFile(t, exe, "fake-vcpkg")
	exec.lookPaths = map[string]string{"vcpkg": exe}
	exec.setRun(func(ctx context.Context, req core.ExecRequest) (core.ExecResult, error) {
		return core.ExecResult{Stdout: "vcpkg package management program version 2025-04-16-abc123\n\nSee LICENSE.txt."}, nil
	})
	p := NewVcpkg()
	det, err := p.Detect(context.Background(), rt)
	if err != nil {
		t.Fatalf("Detect: %v", err)
	}
	inst := findInstallationByPath(det, root)
	if inst == nil {
		t.Fatalf("managed vcpkg not detected: %+v", det.Installations)
	}
	if inst.Version != "2026.10.16" {
		t.Errorf("Version = %q, want release tag", inst.Version)
	}
	if !strings.Contains(inst.RawVersion, "2025-04-16-abc123") {
		t.Errorf("RawVersion = %q", inst.RawVersion)
	}
	if inst.Details["tag"] != "2026.10.16" || !inst.Managed || !inst.Active {
		t.Errorf("installation = %+v", inst)
	}
	if inst.Activation == nil || len(inst.Activation.PathDirs) != 1 || inst.Activation.PathDirs[0] != root {
		t.Errorf("activation = %+v", inst.Activation)
	}
	if inst.Activation.Env["VCPKG_ROOT"] != root {
		t.Errorf("activation env = %+v", inst.Activation.Env)
	}
}

func TestDetectVcpkgUnmanagedCanonicalVersion(t *testing.T) {
	exec := &fakeExecutor{}
	rt, base := newTestRuntime(t, exec)
	rt.GOOS = "windows"
	root := filepath.Join(base, "tools", "vcpkg")
	exe := filepath.Join(root, "vcpkg.exe")
	writeFile(t, exe, "fake-vcpkg")
	exec.lookPaths = map[string]string{"vcpkg": exe}
	exec.setRun(func(ctx context.Context, req core.ExecRequest) (core.ExecResult, error) {
		return core.ExecResult{Stdout: "vcpkg package management program version 2026-10-16-abc123\n\nSee LICENSE.txt."}, nil
	})
	p := NewVcpkg()
	det, err := p.Detect(context.Background(), rt)
	if err != nil {
		t.Fatalf("Detect: %v", err)
	}
	inst := findInstallationByPath(det, root)
	if inst == nil {
		t.Fatalf("unmanaged vcpkg not detected: %+v", det.Installations)
	}
	if inst.Version != "2026.10.16" {
		t.Errorf("Version = %q, want canonical release tag 2026.10.16", inst.Version)
	}
	if !strings.Contains(inst.RawVersion, "2026-10-16-abc123") {
		t.Errorf("RawVersion = %q, want command output", inst.RawVersion)
	}
	if inst.Managed || !inst.Active || inst.Source != sourcePath {
		t.Errorf("installation = %+v", inst)
	}

	sha := strings.Repeat("a", 40)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/microsoft/vcpkg/tags" {
			http.NotFound(w, r)
			return
		}
		_, _ = fmt.Fprintf(w, `[{"name":"2026.10.16","commit":{"sha":"%s"}}]`, sha)
	}))
	defer srv.Close()
	rt.HTTP = srv.Client()
	p.BaseURL = srv.URL
	if _, err := p.PlanUpgrade(context.Background(), rt, *inst); err == nil || !strings.Contains(err.Error(), "已是最新版本") {
		t.Errorf("PlanUpgrade error = %v, want already-latest rejection", err)
	}
}

func TestDetectMavenEnvDedupeAndInvalidEnv(t *testing.T) {
	exec := &fakeExecutor{}
	rt, base := newTestRuntime(t, exec)
	rt.GOOS = "linux"
	root := filepath.Join(base, "tools", "apache-maven-3.9.11")
	exe := filepath.Join(root, "bin", "mvn")
	writeFile(t, exe, "#!/bin/sh\n")
	exec.lookPaths = map[string]string{"mvn": exe}
	exec.setRun(func(ctx context.Context, req core.ExecRequest) (core.ExecResult, error) {
		return core.ExecResult{Stdout: "Apache Maven 3.9.11 (build)\n"}, nil
	})
	overrideEnv(rt, map[string]string{
		"MAVEN_HOME": root,
		"M2_HOME":    filepath.Join(base, "missing-m2"),
	})
	p := NewMaven()
	det, err := p.Detect(context.Background(), rt)
	if err != nil {
		t.Fatalf("Detect: %v", err)
	}
	matches := 0
	var inst *domain.Installation
	for i := range det.Installations {
		if strings.EqualFold(filepath.Clean(det.Installations[i].Path), filepath.Clean(root)) {
			matches++
			inst = &det.Installations[i]
		}
	}
	if matches != 1 || inst == nil {
		t.Fatalf("expected one deduped installation for %s, got %d: %+v", root, matches, det.Installations)
	}
	if inst.Source != "MAVEN_HOME" || !inst.Active || inst.Version != "3.9.11" {
		t.Errorf("installation = %+v", inst)
	}
	if det.Details["mavenHome"] != root {
		t.Errorf("details = %+v", det.Details)
	}
	foundIssue := false
	for _, issue := range det.Issues {
		if strings.Contains(issue, "M2_HOME") {
			foundIssue = true
		}
	}
	if !foundIssue {
		t.Errorf("expected M2_HOME issue, got %v", det.Issues)
	}
}

func TestDetectProbeFailureKeepsInstallationWithIssue(t *testing.T) {
	exec := &fakeExecutor{}
	rt, _ := newTestRuntime(t, exec)
	rt.GOOS = "linux"
	root := filepath.Join(rt.Paths.ManagedDir, "maven", "3.9.8")
	exe := filepath.Join(root, "bin", "mvn")
	writeFile(t, exe, "#!/bin/sh\n")
	exec.setRun(func(ctx context.Context, req core.ExecRequest) (core.ExecResult, error) {
		return core.ExecResult{ExitCode: 1, Stderr: "JAVA_HOME is not defined correctly"}, fmt.Errorf("exit status 1")
	})
	p := NewMaven()
	det, err := p.Detect(context.Background(), rt)
	if err != nil {
		t.Fatalf("Detect: %v", err)
	}
	inst := findInstallationByPath(det, root)
	if inst == nil {
		t.Fatalf("broken managed install should still be listed: %+v", det.Installations)
	}
	if inst.Version != "3.9.8" {
		t.Errorf("fallback version = %q, want directory version", inst.Version)
	}
	found := false
	for _, issue := range det.Issues {
		if strings.Contains(issue, "无法解析 Apache Maven 的版本信息") {
			found = true
		}
	}
	if !found {
		t.Errorf("expected probe issue, got %v", det.Issues)
	}
}

func TestVersionFromDirName(t *testing.T) {
	cases := map[string]string{
		"apache-maven-3.9.9": "3.9.9",
		"gradle-8.10":        "8.10",
		"cmake-3.30.0":       "3.30.0",
		"2026.10.16":         "2026.10.16",
		"v1.2.3":             "1.2.3",
		"libexec":            "",
		"current":            "",
		"vcpkg":              "",
	}
	for name, want := range cases {
		if got := versionFromDirName(name); got != want {
			t.Errorf("versionFromDirName(%q) = %q, want %q", name, got, want)
		}
	}
}

func TestDetectCMakeKeepsShadowedPathInstallation(t *testing.T) {
	exec := &fakeExecutor{}
	rt, base := newTestRuntime(t, exec)
	exeName := "cmake"
	if runtime.GOOS == "windows" {
		exeName = "cmake.exe"
	}
	vsRoot := filepath.Join(base, "vs-cmake")
	vsExe := filepath.Join(vsRoot, "bin", exeName)
	writeFile(t, vsExe, "vs-cmake")
	customRoot := filepath.Join(base, "custom-cmake")
	customExe := filepath.Join(customRoot, "bin", exeName)
	writeFile(t, customExe, "custom-cmake")

	// Simulate an activated custom CMake: its bin directory is prepended to
	// PATH while the Visual Studio CMake directory remains later on PATH.
	overrideEnv(rt, map[string]string{
		"PATH":    strings.Join([]string{filepath.Join(customRoot, "bin"), filepath.Join(vsRoot, "bin")}, string(os.PathListSeparator)),
		"PATHEXT": ".EXE;.CMD;.BAT",
	})
	rt.SetScanDirs(map[string][]string{domain.ProviderCMake: {customRoot}})
	exec.setRun(func(ctx context.Context, req core.ExecRequest) (core.ExecResult, error) {
		if strings.EqualFold(filepath.Clean(req.Command), filepath.Clean(customExe)) {
			return core.ExecResult{Stdout: "cmake version 4.1.0\n"}, nil
		}
		if strings.EqualFold(filepath.Clean(req.Command), filepath.Clean(vsExe)) {
			return core.ExecResult{Stdout: "cmake version 3.31.6\n"}, nil
		}
		return core.ExecResult{ExitCode: 1}, fmt.Errorf("unexpected command %s", req.Command)
	})

	p := NewCMake()
	det, err := p.Detect(context.Background(), rt)
	if err != nil {
		t.Fatalf("Detect: %v", err)
	}
	customInst := findInstallationByPath(det, customRoot)
	if customInst == nil || !customInst.Active || customInst.Version != "4.1.0" {
		t.Fatalf("custom CMake = %+v, want active 4.1.0", customInst)
	}
	vsInst := findInstallationByPath(det, vsRoot)
	if vsInst == nil {
		t.Fatalf("shadowed VS CMake missing from detection: %+v", det.Installations)
	}
	if vsInst.Active {
		t.Errorf("shadowed VS CMake should not be active: %+v", vsInst)
	}
	if vsInst.Version != "3.31.6" || vsInst.Source != sourcePath {
		t.Errorf("VS CMake = %+v", vsInst)
	}
}

func TestDetectNilRuntime(t *testing.T) {
	det, err := NewCMake().Detect(context.Background(), nil)
	if err != nil {
		t.Fatalf("Detect nil runtime error: %v", err)
	}
	if det.Error == "" || det.Found {
		t.Errorf("unexpected detection: %+v", det)
	}
	_ = os.ErrNotExist
}
