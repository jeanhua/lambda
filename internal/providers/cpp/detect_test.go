package cpp

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
)

func TestInfoAndCapabilities(t *testing.T) {
	p := New()
	info := p.Info()
	if info.ID != "cpp" {
		t.Fatalf("ID = %q, want cpp", info.ID)
	}
	if info.Name != "C / C++ 工具链" {
		t.Fatalf("Name = %q", info.Name)
	}
	wantCaps := []string{
		domain.CapDetect, domain.CapVersions, domain.CapInstall,
		domain.CapUpgrade, domain.CapUninstall, domain.CapActivate, domain.CapDoctor,
	}
	for _, cap := range wantCaps {
		if !containsString(info.Capabilities, cap) {
			t.Errorf("capabilities missing %q: %v", cap, info.Capabilities)
		}
	}
	if _, ok := p.(core.VersionLister); !ok {
		t.Error("provider does not implement VersionLister")
	}
	if _, ok := p.(core.Installer); !ok {
		t.Error("provider does not implement Installer")
	}
	if _, ok := p.(core.Diagnoser); !ok {
		t.Error("provider does not implement Diagnoser")
	}
	if _, ok := any(p).(core.ConfigSource); ok {
		t.Error("cpp provider must not implement ConfigSource")
	}
	if _, ok := any(p).(core.StorageSource); ok {
		t.Error("cpp provider must not implement StorageSource")
	}
	if _, ok := any(p).(core.PackageManager); ok {
		t.Error("cpp provider must not implement PackageManager")
	}
	typed, ok := p.(*Provider)
	if !ok {
		t.Fatalf("New returned %T", p)
	}
	if typed.osName(nil) == "" {
		t.Error("default OS must resolve to runtime.GOOS")
	}
	if got := NewWithGOOS("linux").goos; got != "linux" {
		t.Fatalf("NewWithGOOS goos = %q", got)
	}
}

func containsString(list []string, want string) bool {
	for _, item := range list {
		if item == want {
			return true
		}
	}
	return false
}

func TestListVersions(t *testing.T) {
	p := NewWithGOOS("windows")
	opts, err := p.ListVersions(context.Background(), nil)
	if err != nil {
		t.Fatalf("ListVersions: %v", err)
	}
	wantOrder := []string{"recommended", "msvc", "llvm", "cmake", "ninja", "gcc"}
	if len(opts) != len(wantOrder) {
		t.Fatalf("len(opts) = %d, want %d", len(opts), len(wantOrder))
	}
	for i, want := range wantOrder {
		if opts[i].Version != want {
			t.Errorf("opts[%d].Version = %q, want %q", i, opts[i].Version, want)
		}
		if opts[i].Label == "" {
			t.Errorf("opts[%d] has empty label", i)
		}
		if opts[i].Prerelease {
			t.Errorf("opts[%d] should not be prerelease", i)
		}
		if got, want := opts[i].Latest, i == 0; got != want {
			t.Errorf("opts[%d].Latest = %v, want %v", i, got, want)
		}
	}
	if opts[0].Label != "推荐" {
		t.Errorf("recommended label = %q, want 推荐", opts[0].Label)
	}

	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := p.ListVersions(canceled, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled ListVersions err = %v", err)
	}
}

func TestVersionParsing(t *testing.T) {
	gccCases := map[string]string{
		"gcc (GCC) 13.2.0": "13.2.0",
		"gcc.exe (MinGW-W64 x86_64-ucrt-posix-seh-rev0, Built by MSYS2 project) 13.2.0": "13.2.0",
		"gcc (Ubuntu 11.4.0-1ubuntu1~22.04) 11.4.0":                                     "11.4.0",
		"gcc (x86_64-posix-seh-rev0, Built by MinGW-W64 project) 8.1.0":                 "8.1.0",
		"not a compiler banner": "",
	}
	for line, want := range gccCases {
		if got := parseGCCVersion(line); got != want {
			t.Errorf("parseGCCVersion(%q) = %q, want %q", line, got, want)
		}
	}

	clangCases := map[string]string{
		"clang version 17.0.6":                            "17.0.6",
		"Ubuntu clang version 14.0.0-1ubuntu1.1":          "14.0.0",
		"Apple clang version 15.0.0 (clang-1500.1.0.2.5)": "15.0.0",
		"Debian clang version 16.0.6 (15)":                "16.0.6",
	}
	for line, want := range clangCases {
		if got := parseClangVersion(line); got != want {
			t.Errorf("parseClangVersion(%q) = %q, want %q", line, got, want)
		}
	}

	clCases := map[string]string{
		"Microsoft (R) C/C++ Optimizing Compiler Version 19.38.33135 for x64\r\nCopyright (C) Microsoft Corporation.  All rights reserved.": "19.38.33135",
		"warning: something\nVersion 19.29.30154 for x86\nusage":                                                                            "19.29.30154",
		"Microsoft (R) C/C++ Optimizing Compiler Version 19.40.33811. for x64":                                                              "19.40.33811",
		"no version token": "",
	}
	for output, want := range clCases {
		if got := parseCLVersion(output); got != want {
			t.Errorf("parseCLVersion(%q) = %q, want %q", output, got, want)
		}
	}

	if got := firstLine("\r\n  first line  \r\nsecond line\r\n"); got != "first line" {
		t.Errorf("firstLine = %q", got)
	}
	if got := firstLine("  \n\t\n"); got != "" {
		t.Errorf("firstLine blank = %q", got)
	}

	toolCases := map[string]string{
		"cmake version 3.28.3": "3.28.3",
		"1.11.1":               "1.11.1",
		"GNU Make 4.4":         "4.4",
		"MSBuild version 17.8.3+2b35c7d5c for .NET":            "17.8.3",
		"Microsoft (R) Build Engine version 16.11.2+f32259642": "16.11.2",
		"ccache version 4.9.1":                                 "4.9.1",
		"Built for x86_64":                                     "",
	}
	for line, want := range toolCases {
		if got := versionFromLine(line); got != want {
			t.Errorf("versionFromLine(%q) = %q, want %q", line, got, want)
		}
	}

	if compareVersions("14.44.35207", "14.38.33130") <= 0 {
		t.Error("newer MSVC toolset must compare greater")
	}
	if compareVersions("9.0.0", "10.0.0") >= 0 {
		t.Error("numeric version comparison failed for 9 vs 10")
	}
	if compareVersions("1.2.3", "1.2.3") != 0 {
		t.Error("equal versions must compare equal")
	}
}

func TestDetectCompilersAndTools(t *testing.T) {
	binDir := filepath.Join(t.TempDir(), "toolchain", "bin")
	gcc := filepath.Join(binDir, "gcc")
	gxx := filepath.Join(binDir, "g++")
	clang := filepath.Join(binDir, "clang")
	clangxx := filepath.Join(binDir, "clang++")
	toolDir := filepath.Join(t.TempDir(), "tools")
	cmake := filepath.Join(toolDir, "cmake")
	ninja := filepath.Join(toolDir, "ninja")
	makeExe := filepath.Join(toolDir, "make")

	ex := newFakeExecutor()
	ex.onPath("gcc", gcc)
	ex.onPath("g++", gxx)
	ex.onPath("clang", clang)
	ex.onPath("clang++", clangxx)
	ex.onPath("cmake", cmake)
	ex.onPath("ninja", ninja)
	ex.onPath("make", makeExe)
	// On non-Windows cl must never be probed.
	ex.onPath("cl", filepath.Join(binDir, "cl"))

	ex.onRun(runKey(gcc, []string{"--version"}), core.ExecResult{
		Stdout: "gcc (GCC) 13.2.0\r\nCopyright (C) 2023 Free Software Foundation, Inc.\r\n",
	})
	ex.onRun(runKey(clang, []string{"--version"}), core.ExecResult{
		Stdout: "Ubuntu clang version 17.0.6 (9ubuntu1)\nTarget: x86_64-pc-linux-gnu\n",
	})
	ex.onRun(runKey(cmake, []string{"--version"}), core.ExecResult{
		Stdout: "cmake version 3.28.3\n\nCMake suite maintained and supported by Kitware.\n",
	})
	ex.onRun(runKey(ninja, []string{"--version"}), core.ExecResult{Stdout: "1.11.1\n"})
	ex.onRun(runKey(makeExe, []string{"--version"}), core.ExecResult{
		Stdout: "GNU Make 4.4\nBuilt for x86_64-pc-linux-gnu\n",
	})

	p := NewWithGOOS("linux")
	rt, fixed := newTestRuntime(t, ex, "linux")
	det, err := p.Detect(context.Background(), rt)
	if err != nil {
		t.Fatalf("Detect: %v", err)
	}
	if det.Provider != "cpp" {
		t.Errorf("Provider = %q", det.Provider)
	}
	if !det.Found {
		t.Error("Found = false, want true")
	}
	if !det.ScannedAt.Equal(fixed) {
		t.Errorf("ScannedAt = %v, want %v", det.ScannedAt, fixed)
	}
	if len(det.Issues) != 0 {
		t.Errorf("unexpected issues: %v", det.Issues)
	}
	if len(det.Installations) != 2 {
		t.Fatalf("installations = %+v, want GCC and Clang", det.Installations)
	}

	clangInst, gccInst := det.Installations[0], det.Installations[1]
	if clangInst.Name != "Clang" || gccInst.Name != "GCC" {
		t.Fatalf("installations not sorted deterministically: %q, %q", clangInst.Name, gccInst.Name)
	}

	if gccInst.Version != "13.2.0" || gccInst.RawVersion != "gcc (GCC) 13.2.0" {
		t.Errorf("GCC version/raw = %q / %q", gccInst.Version, gccInst.RawVersion)
	}
	if gccInst.Path != binDir || gccInst.Executable != gcc {
		t.Errorf("GCC path/exe = %q / %q", gccInst.Path, gccInst.Executable)
	}
	if gccInst.Source != "path" || gccInst.Managed || !gccInst.Active {
		t.Errorf("GCC flags source=%q managed=%v active=%v", gccInst.Source, gccInst.Managed, gccInst.Active)
	}
	if gccInst.Activation == nil || len(gccInst.Activation.PathDirs) != 1 || gccInst.Activation.PathDirs[0] != binDir {
		t.Errorf("GCC activation = %+v", gccInst.Activation)
	}
	if gccInst.Details["family"] != "gcc" || gccInst.Details["gcc"] != gcc || gccInst.Details["g++"] != gxx {
		t.Errorf("GCC details = %v", gccInst.Details)
	}
	if !strings.HasPrefix(gccInst.ID, "cpp:") {
		t.Errorf("GCC ID = %q", gccInst.ID)
	}

	if clangInst.Version != "17.0.6" {
		t.Errorf("Clang version = %q", clangInst.Version)
	}
	if clangInst.RawVersion != "Ubuntu clang version 17.0.6 (9ubuntu1)" {
		t.Errorf("Clang raw = %q", clangInst.RawVersion)
	}
	if clangInst.Executable != clang || clangInst.Path != binDir {
		t.Errorf("Clang path/exe = %q / %q", clangInst.Path, clangInst.Executable)
	}
	if clangInst.Activation == nil || clangInst.Activation.PathDirs[0] != binDir {
		t.Errorf("Clang activation = %+v", clangInst.Activation)
	}
	if clangInst.Details["clang++"] != clangxx {
		t.Errorf("Clang details = %v", clangInst.Details)
	}
	if clangInst.ID == gccInst.ID {
		t.Errorf("GCC and Clang in the same bin dir must not share ID %q", gccInst.ID)
	}
	if det.ActiveID != clangInst.ID {
		t.Errorf("ActiveID = %q, want first active %q", det.ActiveID, clangInst.ID)
	}
	if !gccInst.Active || !clangInst.Active {
		t.Error("PATH-resolved compilers must be Active")
	}

	if len(det.Tools) != 3 {
		t.Fatalf("tools = %+v, want 3", det.Tools)
	}
	wantTools := []struct {
		name, version, path, kind string
	}{
		{"CMake", "3.28.3", cmake, "build-tool"},
		{"GNU Make", "4.4", makeExe, "build-tool"},
		{"Ninja", "1.11.1", ninja, "build-tool"},
	}
	for i, want := range wantTools {
		got := det.Tools[i]
		if got.Name != want.name || got.Version != want.version || got.Path != want.path || got.Kind != want.kind {
			t.Errorf("tool[%d] = %+v, want %+v", i, got, want)
		}
		if got.Provider != "cpp" || got.ID == "" {
			t.Errorf("tool[%d] provider/id = %q / %q", i, got.Provider, got.ID)
		}
	}
	if det.Details["tool:cmake"] != cmake || det.Details["tool:ninja"] != ninja || det.Details["tool:make"] != makeExe {
		t.Errorf("tool details = %v", det.Details)
	}

	for _, lookup := range ex.lookupsCopy() {
		if lookup == "cl" {
			t.Error("cl must not be looked up on non-Windows")
		}
	}
	for _, call := range ex.callsCopy() {
		if call.Timeout != compilerProbeTimeout {
			t.Errorf("probe %s timeout = %v, want %v", call.Command, call.Timeout, compilerProbeTimeout)
		}
		if call.Env != nil || call.Dir != "" {
			t.Errorf("probe %s must not set Env/Dir", call.Command)
		}
	}
	// Detection must never materialize Lambda directories.
	if _, err := os.Stat(rt.Paths.ManagedDir); !os.IsNotExist(err) {
		t.Errorf("detection mutated managed dir: %v", err)
	}
}

func TestDetectGxxAndClangxxFallback(t *testing.T) {
	binDir := filepath.Join(t.TempDir(), "bin")
	gxx := filepath.Join(binDir, "g++")
	clangxx := filepath.Join(binDir, "clang++")

	ex := newFakeExecutor()
	ex.onPath("g++", gxx)
	ex.onPath("clang++", clangxx)
	ex.onRun(runKey(gxx, []string{"--version"}), core.ExecResult{Stdout: "g++ (GCC) 12.3.0\nCopyright"})
	ex.onRun(runKey(clangxx, []string{"--version"}), core.ExecResult{Stdout: "clang version 16.0.0\nTarget: x86_64"})

	p := NewWithGOOS("linux")
	rt, _ := newTestRuntime(t, ex, "linux")
	det, err := p.Detect(context.Background(), rt)
	if err != nil {
		t.Fatalf("Detect: %v", err)
	}
	if len(det.Installations) != 2 {
		t.Fatalf("installations = %+v", det.Installations)
	}
	byName := map[string]domain.Installation{}
	for _, inst := range det.Installations {
		byName[inst.Name] = inst
	}
	if got := byName["GCC"]; got.Executable != gxx || got.Version != "12.3.0" {
		t.Errorf("GCC fallback = %+v", got)
	}
	if got := byName["Clang"]; got.Executable != clangxx || got.Version != "16.0.0" {
		t.Errorf("Clang fallback = %+v", got)
	}
	for _, call := range ex.callsCopy() {
		if filepath.Base(call.Command) != "g++" && filepath.Base(call.Command) != "clang++" {
			t.Errorf("unexpected probe for %s", call.Command)
		}
	}
}

func TestDetectNoCompilersButTools(t *testing.T) {
	cmake := filepath.Join(t.TempDir(), "cmake")
	ex := newFakeExecutor()
	ex.onPath("cmake", cmake)
	ex.onPath("cl", filepath.Join(t.TempDir(), "cl.exe"))
	ex.onRun(runKey(cmake, []string{"--version"}), core.ExecResult{Stdout: "cmake version 3.29.0\n"})

	p := NewWithGOOS("linux")
	rt, fixed := newTestRuntime(t, ex, "linux")
	det, err := p.Detect(context.Background(), rt)
	if err != nil {
		t.Fatalf("Detect: %v", err)
	}
	if det.Found {
		t.Error("Found = true, want false when no compiler is installed")
	}
	if det.ActiveID != "" {
		t.Errorf("ActiveID = %q, want empty", det.ActiveID)
	}
	if det.Installations == nil || len(det.Installations) != 0 {
		t.Errorf("installations = %#v, want non-nil empty slice", det.Installations)
	}
	if len(det.Tools) != 1 || det.Tools[0].Name != "CMake" || det.Tools[0].Version != "3.29.0" {
		t.Errorf("tools = %+v", det.Tools)
	}
	if !det.ScannedAt.Equal(fixed) {
		t.Errorf("ScannedAt = %v", det.ScannedAt)
	}
	for _, lookup := range ex.lookupsCopy() {
		if lookup == "cl" {
			t.Error("cl looked up on non-Windows")
		}
	}
}

func TestDetectMSVCViaVswhere(t *testing.T) {
	programFiles := t.TempDir()
	vswhere := filepath.Join(programFiles, "Microsoft Visual Studio", "Installer", "vswhere.exe")
	writeTestFile(t, vswhere)

	vsInstall := filepath.Join(t.TempDir(), "VS", "BuildTools")
	clOld := filepath.Join(vsInstall, "VC", "Tools", "MSVC", "14.38.33130", "bin", "Hostx64", "x64", "cl.exe")
	clNew := filepath.Join(vsInstall, "VC", "Tools", "MSVC", "14.44.35207", "bin", "Hostx86", "x64", "cl.exe")
	writeTestFile(t, clOld)
	writeTestFile(t, clNew)
	msbuild := filepath.Join(vsInstall, "MSBuild", "Current", "Bin", "amd64", "MSBuild.exe")
	writeTestFile(t, msbuild)

	ex := newFakeExecutor()
	vswhereArgs := []string{
		"-latest",
		"-products", "*",
		"-requires", "Microsoft.VisualStudio.Component.VC.Tools.x86.x64",
		"-property", "installationPath",
	}
	ex.onRun(runKey(vswhere, vswhereArgs), core.ExecResult{Stdout: vsInstall + "\r\n"})
	ex.onRun(runKey(msbuild, []string{"-version"}), core.ExecResult{Stdout: "MSBuild version 17.12.6+abc for .NET\n"})

	p := NewWithGOOS("windows")
	p.env = func(key string) string {
		if key == "ProgramFiles(x86)" || key == "ProgramFiles" {
			return programFiles
		}
		return ""
	}
	rt, fixed := newTestRuntime(t, ex, "windows")
	det, err := p.Detect(context.Background(), rt)
	if err != nil {
		t.Fatalf("Detect: %v", err)
	}
	if !det.Found || !det.ScannedAt.Equal(fixed) {
		t.Errorf("Found=%v ScannedAt=%v", det.Found, det.ScannedAt)
	}
	if det.ActiveID != "" {
		t.Errorf("ActiveID = %q, want empty for vswhere-only MSVC", det.ActiveID)
	}
	if len(det.Installations) != 1 {
		t.Fatalf("installations = %+v", det.Installations)
	}
	inst := det.Installations[0]
	if inst.Name != "MSVC Build Tools" {
		t.Errorf("Name = %q", inst.Name)
	}
	if inst.Version != "14.44.35207" {
		t.Errorf("Version = %q, want newest toolset", inst.Version)
	}
	if inst.Path != vsInstall {
		t.Errorf("Path = %q, want VS install path %q", inst.Path, vsInstall)
	}
	if inst.Executable != clNew {
		t.Errorf("Executable = %q, want Hostx86 fallback %q", inst.Executable, clNew)
	}
	if inst.Source != "msvc" || inst.Active || inst.Managed {
		t.Errorf("flags source=%q active=%v managed=%v", inst.Source, inst.Active, inst.Managed)
	}
	if inst.Activation != nil {
		t.Errorf("Activation = %+v, want nil for vswhere MSVC", inst.Activation)
	}
	if inst.Details["vsInstall"] != vsInstall || inst.Details["msvcToolset"] != "14.44.35207" || inst.Details["cl"] != clNew {
		t.Errorf("details = %v", inst.Details)
	}
	wantVcvars := filepath.Join(vsInstall, "VC", "Auxiliary", "Build", "vcvars64.bat")
	if inst.Details["vcvars"] != wantVcvars {
		t.Errorf("vcvars = %q, want %q", inst.Details["vcvars"], wantVcvars)
	}
	joinedNotes := strings.Join(inst.Notes, " ")
	if !strings.Contains(joinedNotes, "Developer Command Prompt") || !strings.Contains(joinedNotes, "vcvars64.bat") {
		t.Errorf("notes = %v, want Developer Command Prompt guidance", inst.Notes)
	}

	tools := map[string]domain.Tool{}
	for _, tool := range det.Tools {
		tools[tool.Name] = tool
	}
	if len(tools) != 2 {
		t.Fatalf("tools = %+v, want cl and MSBuild", det.Tools)
	}
	if clTool, ok := tools["cl"]; !ok {
		t.Error("missing cl tool")
	} else if clTool.Version != "14.44.35207" || clTool.Path != clNew || clTool.Kind != "compiler" {
		t.Errorf("cl tool = %+v", clTool)
	}
	if msTool, ok := tools["MSBuild"]; !ok {
		t.Error("missing MSBuild tool")
	} else if msTool.Version != "17.12.6" || msTool.Path != msbuild || msTool.Kind != "build-tool" {
		t.Errorf("MSBuild tool = %+v", msTool)
	}
	if det.Details["msvc"] != vsInstall || det.Details["vcvars"] != wantVcvars {
		t.Errorf("details = %v", det.Details)
	}

	foundVswhere := false
	for _, call := range ex.callsCopy() {
		if call.Command == vswhere {
			foundVswhere = true
			if call.Timeout != vswhereTimeout {
				t.Errorf("vswhere timeout = %v, want %v", call.Timeout, vswhereTimeout)
			}
			if strings.Join(call.Args, "|") != strings.Join(vswhereArgs, "|") {
				t.Errorf("vswhere args = %v", call.Args)
			}
			if call.Env != nil || call.Dir != "" {
				t.Error("vswhere probe must not set Env/Dir")
			}
		}
		if call.Timeout <= 0 {
			t.Errorf("call %s missing timeout", call.Command)
		}
	}
	if !foundVswhere {
		t.Error("vswhere was not executed")
	}
}

func TestDetectMSVCStandaloneCLOnPath(t *testing.T) {
	clPath := filepath.Join(t.TempDir(), "VC", "Tools", "MSVC", "14.38.33135", "bin", "Hostx64", "x64", "cl.exe")
	binDir := filepath.Dir(clPath)
	writeTestFile(t, clPath)

	ex := newFakeExecutor()
	ex.onPath("cl", clPath)
	clOutput := "Microsoft (R) C/C++ Optimizing Compiler Version 19.38.33135 for x64\r\n" +
		"Copyright (C) Microsoft Corporation.  All rights reserved.\r\n\r\nusage: cl [ option... ] file...\r\n"
	ex.onRunErr(runKey(clPath, nil), core.ExecResult{ExitCode: 2, Stderr: clOutput}, errors.New("exit status 2"))

	noProgramFiles := t.TempDir()
	p := NewWithGOOS("windows")
	p.env = func(string) string { return noProgramFiles }
	rt, _ := newTestRuntime(t, ex, "windows")
	det, err := p.Detect(context.Background(), rt)
	if err != nil {
		t.Fatalf("Detect: %v", err)
	}
	if !det.Found {
		t.Fatal("Found = false, want true for cl.exe on PATH")
	}
	if len(det.Installations) != 1 {
		t.Fatalf("installations = %+v", det.Installations)
	}
	inst := det.Installations[0]
	if inst.Name != "MSVC Build Tools" || inst.Version != "19.38.33135" {
		t.Errorf("inst name/version = %q / %q", inst.Name, inst.Version)
	}
	if inst.Path != binDir || inst.Executable != clPath {
		t.Errorf("inst path/exe = %q / %q", inst.Path, inst.Executable)
	}
	if inst.Source != "path" || !inst.Active || inst.Managed {
		t.Errorf("flags source=%q active=%v managed=%v", inst.Source, inst.Active, inst.Managed)
	}
	if inst.Activation == nil || len(inst.Activation.PathDirs) != 1 || inst.Activation.PathDirs[0] != binDir {
		t.Errorf("activation = %+v", inst.Activation)
	}
	if !strings.Contains(inst.RawVersion, "Version 19.38.33135") {
		t.Errorf("RawVersion = %q", inst.RawVersion)
	}
	if det.ActiveID != inst.ID {
		t.Errorf("ActiveID = %q, want %q", det.ActiveID, inst.ID)
	}
	if len(det.Tools) != 1 || det.Tools[0].Name != "cl" || det.Tools[0].Version != "19.38.33135" || det.Tools[0].Path != clPath {
		t.Errorf("tools = %+v", det.Tools)
	}
	calls := ex.callsCopy()
	if len(calls) != 1 {
		t.Fatalf("expected only cl probe, got %+v", calls)
	}
	if calls[0].Command != clPath || len(calls[0].Args) != 0 {
		t.Errorf("cl probe = %+v, want no args", calls[0])
	}
	if calls[0].Timeout != compilerProbeTimeout {
		t.Errorf("cl probe timeout = %v", calls[0].Timeout)
	}
	if calls[0].Env != nil || calls[0].Dir != "" {
		t.Error("cl probe must not set Env/Dir")
	}
}

func TestDetectParsesOutputOnNonZeroExitAndUnknownVersion(t *testing.T) {
	binDir := filepath.Join(t.TempDir(), "bin")
	gcc := filepath.Join(binDir, "gcc")

	t.Run("stderr version on error", func(t *testing.T) {
		ex := newFakeExecutor()
		ex.onPath("gcc", gcc)
		ex.onRunErr(runKey(gcc, []string{"--version"}), core.ExecResult{
			ExitCode: 1,
			Stderr:   "gcc (GCC) 12.2.0\r\nCopyright (C) 2022 Free Software Foundation, Inc.\r\n",
		}, errors.New("exit status 1"))
		p := NewWithGOOS("linux")
		rt, _ := newTestRuntime(t, ex, "linux")
		det, err := p.Detect(context.Background(), rt)
		if err != nil {
			t.Fatalf("Detect: %v", err)
		}
		if len(det.Installations) != 1 {
			t.Fatalf("installations = %+v", det.Installations)
		}
		inst := det.Installations[0]
		if inst.Version != "12.2.0" || inst.RawVersion != "gcc (GCC) 12.2.0" {
			t.Errorf("version/raw = %q / %q", inst.Version, inst.RawVersion)
		}
		if len(det.Issues) != 0 {
			t.Errorf("issues = %v", det.Issues)
		}
	})

	t.Run("unparseable version records issue", func(t *testing.T) {
		ex := newFakeExecutor()
		ex.onPath("gcc", gcc)
		ex.onRun(runKey(gcc, []string{"--version"}), core.ExecResult{Stdout: "mystery compiler build\n"})
		p := NewWithGOOS("linux")
		rt, _ := newTestRuntime(t, ex, "linux")
		det, err := p.Detect(context.Background(), rt)
		if err != nil {
			t.Fatalf("Detect: %v", err)
		}
		if len(det.Installations) != 1 {
			t.Fatalf("installations = %+v", det.Installations)
		}
		if det.Installations[0].Version != unknownVersion {
			t.Errorf("Version = %q, want %q", det.Installations[0].Version, unknownVersion)
		}
		if len(det.Issues) == 0 || !strings.Contains(strings.Join(det.Issues, " "), "GCC") {
			t.Errorf("issues = %v, want GCC parse issue", det.Issues)
		}
	})
}

func TestCompilerSourceClassification(t *testing.T) {
	p := NewWithGOOS("linux")
	cases := []struct {
		osName string
		binDir string
		want   string
	}{
		{"linux", "/usr/bin", "system"},
		{"linux", "/usr/local/bin/", "system"},
		{"linux", "/opt/tools/bin", "path"},
		{"linux", `\usr\bin`, "system"},
		{"darwin", "/usr/bin", "system"},
		{"windows", "/usr/bin", "path"},
		{"windows", `C:\msys64\ucrt64\bin`, "path"},
	}
	for _, tc := range cases {
		if got := p.compilerSource(tc.osName, tc.binDir); got != tc.want {
			t.Errorf("compilerSource(%q, %q) = %q, want %q", tc.osName, tc.binDir, got, tc.want)
		}
	}
}

func TestDetectCanceledContext(t *testing.T) {
	ex := newFakeExecutor()
	p := NewWithGOOS("linux")
	rt, _ := newTestRuntime(t, ex, "linux")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	det, err := p.Detect(ctx, rt)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if det.Error == "" {
		t.Error("Detection.Error should be populated")
	}
	if len(ex.callsCopy()) != 0 || len(ex.lookupsCopy()) != 0 {
		t.Error("canceled detection must not run probes")
	}
}
