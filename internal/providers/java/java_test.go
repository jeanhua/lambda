package java

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
)

func TestInfo(t *testing.T) {
	p, ok := New().(*Provider)
	if !ok {
		t.Fatalf("New() did not return *Provider")
	}
	if p.BaseURL != defaultAdoptiumBaseURL {
		t.Fatalf("BaseURL = %q, want %q", p.BaseURL, defaultAdoptiumBaseURL)
	}
	info := p.Info()
	if info.ID != "java" {
		t.Errorf("ID = %q, want java", info.ID)
	}
	if info.Name != "Java / JDK" {
		t.Errorf("Name = %q, want Java / JDK", info.Name)
	}
	if info.Description == "" || info.Homepage == "" {
		t.Errorf("expected description and homepage to be set")
	}
	wantCaps := []string{
		domain.CapDetect, domain.CapVersions, domain.CapInstall, domain.CapUpgrade,
		domain.CapUninstall, domain.CapActivate, domain.CapConfig, domain.CapStorage, domain.CapDoctor,
	}
	for _, cap := range wantCaps {
		found := false
		for _, have := range info.Capabilities {
			if have == cap {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("capability %q missing from %v", cap, info.Capabilities)
		}
	}
}

func TestNormalizeVersion(t *testing.T) {
	cases := []struct{ in, want string }{
		{"jdk-21.0.5+11", "21.0.5+11"},
		{"JDK-17.0.13", "17.0.13"},
		{"v21.0.5", "21.0.5"},
		{"V1.8.0_392", "1.8.0_392"},
		{"  jdk-21.0.5+11  ", "21.0.5+11"},
		{`"21.0.5"`, "21.0.5"},
		{"jdk-v21.0.5+11", "21.0.5+11"},
		{"jdk8u432-b06", "8u432-b06"},
		{"jdkfoo", "jdkfoo"},
		{"vend", "vend"},
		{"", ""},
	}
	for _, tc := range cases {
		if got := normalizeVersion(tc.in); got != tc.want {
			t.Errorf("normalizeVersion(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestValidateVersionString(t *testing.T) {
	valid := []string{"21", "21.0", "21.0.5+11", "8u432-b06", "17.0.13+11", "jdk-21.0.5+11"}
	for _, v := range valid {
		if err := validateVersionString(v); err != nil {
			t.Errorf("validateVersionString(%q) unexpected error: %v", v, err)
		}
	}
	invalid := []string{"", "..", "../evil", "21/0", `21\0`, "21..0", "a b", "21;rm", "21:0"}
	for _, v := range invalid {
		if err := validateVersionString(v); err == nil {
			t.Errorf("validateVersionString(%q) = nil, want error", v)
		}
	}
}

func TestMajorOfAndLTS(t *testing.T) {
	cases := []struct {
		version string
		major   int
		lts     bool
	}{
		{"21.0.5+11", 21, true},
		{"17.0.13+11", 17, true},
		{"8u432-b06", 8, true},
		{"1.8.0_432", 1, false},
		{"25.0.1+8", 25, true},
		{"26.0.1+2", 26, false},
		{"11.0.25+9", 11, true},
	}
	for _, tc := range cases {
		major, err := majorOf(tc.version)
		if err != nil {
			t.Fatalf("majorOf(%q) error: %v", tc.version, err)
		}
		if major != tc.major {
			t.Errorf("majorOf(%q) = %d, want %d", tc.version, major, tc.major)
		}
		if got := isLTSVersion(tc.version); got != tc.lts {
			t.Errorf("isLTSVersion(%q) = %v, want %v", tc.version, got, tc.lts)
		}
	}
	if _, err := majorOf("abc"); err == nil {
		t.Errorf("majorOf(abc) = nil error, want error")
	}
}

func TestVersionEquivalent(t *testing.T) {
	if !versionEquivalent("21.0.5+11", "21.0.5+11") {
		t.Errorf("identical versions should be equivalent")
	}
	if !versionEquivalent("jdk-21.0.5+11", "21.0.5") {
		t.Errorf("build metadata should be ignored for equivalence")
	}
	if versionEquivalent("21.0.5+11", "21.0.4+7") {
		t.Errorf("different patch versions must not be equivalent")
	}
	if versionEquivalent("", "21.0.5") {
		t.Errorf("empty version must not be equivalent")
	}
}

func TestSafeDirName(t *testing.T) {
	cases := []struct{ in, want string }{
		{"21.0.5+11", "21.0.5+11"},
		{"8u432-b06", "8u432-b06"},
		{"17.0.13+11", "17.0.13+11"},
		{"21 0/5", "21_0_5"},
		{"../evil", ".._evil"},
		{"...", "_"},
		{"", "_"},
	}
	for _, tc := range cases {
		if got := safeDirName(tc.in); got != tc.want {
			t.Errorf("safeDirName(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestArchiveFileName(t *testing.T) {
	cases := []struct {
		name    string
		pkg     adoptiumPackage
		link    string
		version string
		goos    string
		want    string
	}{
		{
			name:    "package name preferred",
			pkg:     adoptiumPackage{Name: "OpenJDK21U-jdk_x64_windows_hotspot_21.0.5_11.zip"},
			link:    "https://example.test/files/other.tar.gz",
			version: "21.0.5+11",
			goos:    "windows",
			want:    "OpenJDK21U-jdk_x64_windows_hotspot_21.0.5_11.zip",
		},
		{
			name:    "url basename fallback",
			pkg:     adoptiumPackage{},
			link:    "https://example.test/files/OpenJDK21U-jdk_x64_linux_hotspot_21.0.5_11.tar.gz?token=x",
			version: "21.0.5+11",
			goos:    "linux",
			want:    "OpenJDK21U-jdk_x64_linux_hotspot_21.0.5_11.tar.gz",
		},
		{
			name:    "windows default extension",
			pkg:     adoptiumPackage{Name: "jdk-21.0.5+11"},
			link:    "https://example.test/files/jdk",
			version: "21.0.5+11",
			goos:    "windows",
			want:    "jdk-21.0.5+11.zip",
		},
		{
			name:    "linux default extension",
			pkg:     adoptiumPackage{Name: "jdk-21.0.5+11"},
			link:    "https://example.test/files/jdk",
			version: "21.0.5+11",
			goos:    "linux",
			want:    "jdk-21.0.5+11.tar.gz",
		},
		{
			name:    "path traversal package name sanitized",
			pkg:     adoptiumPackage{Name: "../../evil.zip"},
			link:    "https://example.test/files/good.zip",
			version: "21.0.5+11",
			goos:    "windows",
			want:    "evil.zip",
		},
		{
			name:    "empty names derive from version",
			pkg:     adoptiumPackage{},
			link:    "not a url",
			version: "21.0.5+11",
			goos:    "windows",
			want:    "jdk-21.0.5+11.zip",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := archiveFileName(tc.pkg, tc.link, tc.version, tc.goos); got != tc.want {
				t.Errorf("archiveFileName = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestHomeFromJavaExecutable(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, "jdk-21.0.5+11")
	exe := filepath.Join(home, "bin", exeName(runtime.GOOS, "java"))
	if err := os.MkdirAll(filepath.Dir(exe), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(exe, []byte("stub"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	want := resolveCanonicalPath(home)
	if got := homeFromJavaExecutable(exe); !core.SamePath(got, want) {
		t.Errorf("homeFromJavaExecutable(%q) = %q, want %q", exe, got, want)
	}
	if got := homeFromJavaExecutable(filepath.Join(root, "jdk", "bin", "sub", "java")); got != "" {
		t.Errorf("expected empty home for non-bin executable, got %q", got)
	}
	if got := homeFromJavaExecutable(""); got != "" {
		t.Errorf("expected empty home for empty path, got %q", got)
	}
}

func TestPrependJDKEnv(t *testing.T) {
	jdkHome := filepath.Join(t.TempDir(), "jdk-21.0.5+11")
	binDir := filepath.Join(jdkHome, "bin")
	sep := string(os.PathListSeparator)

	t.Run("windows replaces Path casing and JAVA_HOME", func(t *testing.T) {
		base := []string{`Path=C:\Windows\System32`, `JAVA_HOME=C:\old-jdk`, `FOO=bar`}
		env := prependJDKEnv(base, "windows", jdkHome)
		if len(env) != 3 {
			t.Fatalf("len(env) = %d, want 3: %v", len(env), env)
		}
		paths := envValues(env, "PATH")
		if len(paths) != 1 || paths[0] != binDir+sep+`C:\Windows\System32` {
			t.Errorf("PATH = %v, want prefix %q", paths, binDir+sep)
		}
		homes := envValues(env, "JAVA_HOME")
		if len(homes) != 1 || homes[0] != jdkHome {
			t.Errorf("JAVA_HOME = %v, want %q", homes, jdkHome)
		}
		if len(envValues(env, "FOO")) != 1 || envValues(env, "FOO")[0] != "bar" {
			t.Errorf("FOO not preserved: %v", env)
		}
		if base[0] != `Path=C:\Windows\System32` {
			t.Errorf("base slice was mutated: %v", base)
		}
	})

	t.Run("linux prepends PATH and appends JAVA_HOME", func(t *testing.T) {
		base := []string{"HOME=/home/u", "PATH=/usr/bin:/bin"}
		env := prependJDKEnv(base, "linux", jdkHome)
		paths := envValues(env, "PATH")
		if len(paths) != 1 || paths[0] != binDir+sep+"/usr/bin:/bin" {
			t.Errorf("PATH = %v, want %q", paths, binDir+sep+"/usr/bin:/bin")
		}
		homes := envValues(env, "JAVA_HOME")
		if len(homes) != 1 || homes[0] != jdkHome {
			t.Errorf("JAVA_HOME = %v, want %q", homes, jdkHome)
		}
		if len(env) != 3 {
			t.Errorf("len(env) = %d, want 3", len(env))
		}
	})

	t.Run("missing PATH and JAVA_HOME are added", func(t *testing.T) {
		base := []string{"HOME=/home/u"}
		env := prependJDKEnv(base, "linux", jdkHome)
		paths := envValues(env, "PATH")
		if len(paths) != 1 || paths[0] != binDir {
			t.Errorf("PATH = %v, want %q", paths, binDir)
		}
		homes := envValues(env, "JAVA_HOME")
		if len(homes) != 1 || homes[0] != jdkHome {
			t.Errorf("JAVA_HOME = %v, want %q", homes, jdkHome)
		}
		if len(env) != 3 {
			t.Errorf("len(env) = %d, want 3", len(env))
		}
	})

	t.Run("empty home returns copy", func(t *testing.T) {
		base := []string{"PATH=/usr/bin"}
		env := prependJDKEnv(base, "linux", "")
		if len(env) != 1 || env[0] != "PATH=/usr/bin" {
			t.Errorf("env = %v", env)
		}
		env[0] = "changed"
		if base[0] != "PATH=/usr/bin" {
			t.Errorf("base was mutated")
		}
	})
}

func TestParseJavaVersionOutput(t *testing.T) {
	cases := []struct {
		name    string
		output  string
		version string
		raw     string
		ok      bool
	}{
		{
			name: "Temurin 21",
			output: "openjdk version \"21.0.5\" 2024-10-15 LTS\n" +
				"OpenJDK Runtime Environment Temurin-21.0.5+11 (build 21.0.5+11)\n" +
				"OpenJDK 64-Bit Server VM Temurin-21.0.5+11 (build 21.0.5+11, mixed mode, sharing)\n",
			version: "21.0.5",
			raw:     "openjdk version \"21.0.5\" 2024-10-15 LTS",
			ok:      true,
		},
		{
			name: "Temurin 17",
			output: "openjdk version \"17.0.13\" 2024-10-15\n" +
				"OpenJDK Runtime Environment Temurin-17.0.13+11 (build 17.0.13+11)\n",
			version: "17.0.13",
			raw:     "openjdk version \"17.0.13\" 2024-10-15",
			ok:      true,
		},
		{
			name: "Temurin 8",
			output: "openjdk version \"1.8.0_432\"\n" +
				"OpenJDK Runtime Environment (Temurin)(build 1.8.0_432-b06)\n" +
				"OpenJDK 64-Bit Server VM (Temurin)(build 25.432-b06, mixed mode)\n",
			version: "1.8.0_432",
			raw:     "openjdk version \"1.8.0_432\"",
			ok:      true,
		},
		{
			name: "Oracle 8",
			output: "java version \"1.8.0_391\"\n" +
				"Java(TM) SE Runtime Environment (build 1.8.0_391-b13)\n",
			version: "1.8.0_391",
			raw:     "java version \"1.8.0_391\"",
			ok:      true,
		},
		{
			name:    "quoted build metadata",
			output:  "openjdk version \"21.0.5+11\" 2024-10-15\n",
			version: "21.0.5+11",
			raw:     "openjdk version \"21.0.5+11\" 2024-10-15",
			ok:      true,
		},
		{
			name:    "jdk prefix inside quotes",
			output:  "openjdk version \"jdk-21.0.5+11\" 2024-10-15\n",
			version: "21.0.5+11",
			raw:     "openjdk version \"jdk-21.0.5+11\" 2024-10-15",
			ok:      true,
		},
		{
			name:    "fallback openjdk digits",
			output:  "\n\nopenjdk 21.0.1 2024-01-16\n",
			version: "21.0.1",
			raw:     "openjdk 21.0.1 2024-01-16",
			ok:      true,
		},
		{
			name:   "unparseable",
			output: "Picked up JAVA_TOOL_OPTIONS: -Xmx1g\n",
			raw:    "Picked up JAVA_TOOL_OPTIONS: -Xmx1g",
			ok:     false,
		},
		{
			name:   "empty",
			output: "",
			raw:    "",
			ok:     false,
		},
		{
			name:   "empty quotes",
			output: "openjdk version \"\"\n",
			raw:    "openjdk version \"\"",
			ok:     false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			version, raw, ok := parseJavaVersionOutput(tc.output)
			if ok != tc.ok {
				t.Fatalf("ok = %v, want %v (version=%q raw=%q)", ok, tc.ok, version, raw)
			}
			if version != tc.version {
				t.Errorf("version = %q, want %q", version, tc.version)
			}
			if raw != tc.raw {
				t.Errorf("raw = %q, want %q", raw, tc.raw)
			}
		})
	}
}

func TestRunJavaVersionWithFakeExecutor(t *testing.T) {
	fake := newFakeExecutor()
	rt, _, root := newTestRuntime(t, fake)
	home, exe := makeJDKHome(t, filepath.Join(root, "jdk"), "windows")

	fake.setOutput(exe, "", "openjdk version \"21.0.5\" 2024-10-15 LTS\nOpenJDK Runtime Environment Temurin-21.0.5+11\n")
	version, raw, ok := runJavaVersion(context.Background(), rt, "windows", home)
	if !ok || version != "21.0.5" {
		t.Fatalf("runJavaVersion = (%q, %q, %v), want 21.0.5", version, raw, ok)
	}
	calls := fake.callsSnapshot()
	if len(calls) != 1 {
		t.Fatalf("expected 1 exec call, got %d", len(calls))
	}
	if calls[0].Command != exe {
		t.Errorf("command = %q, want %q", calls[0].Command, exe)
	}
	if len(calls[0].Args) != 1 || calls[0].Args[0] != "-version" {
		t.Errorf("args = %v, want [-version]", calls[0].Args)
	}
	if calls[0].Timeout != probeTimeout {
		t.Errorf("timeout = %v, want %v", calls[0].Timeout, probeTimeout)
	}

	// Non-zero exit with useful stderr output must still parse.
	fake.setRun(exe, func(core.ExecRequest) (core.ExecResult, error) {
		return core.ExecResult{
			ExitCode: 1,
			Stderr:   "openjdk version \"17.0.13\" 2024-10-15\n",
		}, errors.New("exit status 1")
	})
	version, _, ok = runJavaVersion(context.Background(), rt, "windows", home)
	if !ok || version != "17.0.13" {
		t.Fatalf("non-zero exit output not parsed: version=%q ok=%v", version, ok)
	}

	// Failure without output is reported as invalid.
	fake.setRun(exe, func(core.ExecRequest) (core.ExecResult, error) {
		return core.ExecResult{ExitCode: 1}, errors.New("boom")
	})
	if _, _, ok := runJavaVersion(context.Background(), rt, "windows", home); ok {
		t.Fatalf("expected ok=false for failing command without output")
	}
}

func TestCompareVersionsAndSort(t *testing.T) {
	if compareVersions("21.0.5+11", "21.0.4+7") <= 0 {
		t.Errorf("21.0.5+11 should sort above 21.0.4+7")
	}
	if compareVersions("17.0.13+11", "21.0.5+11") >= 0 {
		t.Errorf("17.0.13+11 should sort below 21.0.5+11")
	}
	if compareVersions("21.0.10", "21.0.9") <= 0 {
		t.Errorf("numeric comparison failed for 21.0.10 vs 21.0.9")
	}
	if compareVersions("21.0.5+11", "21.0.5") <= 0 {
		t.Errorf("build suffix should sort above plain version")
	}
	if compareVersions("21.0.5+11", "jdk-21.0.5+11") != 0 {
		t.Errorf("normalized versions should compare equal")
	}

	installs := []domain.Installation{
		{ID: "b", Path: "/b", Version: "25.0.1", Managed: false, Active: false},
		{ID: "c", Path: "/c", Version: "17.0.13", Managed: true, Active: false},
		{ID: "d", Path: "/d", Version: "21.0.5", Managed: true, Active: true},
		{ID: "a", Path: "/a", Version: "21.0.5", Managed: true, Active: false},
		{ID: "e", Path: "/e", Version: "11.0.25", Managed: false, Active: false},
	}
	sortInstallations(installs)
	gotIDs := make([]string, len(installs))
	for i, inst := range installs {
		gotIDs[i] = inst.ID
	}
	want := []string{"d", "a", "c", "b", "e"}
	for i := range want {
		if gotIDs[i] != want[i] {
			t.Fatalf("sort order = %v, want %v", gotIDs, want)
		}
	}
}

func TestSelectAdoptiumBinary(t *testing.T) {
	pkg := func(name string) adoptiumPackage {
		return adoptiumPackage{Name: name, Link: "https://example.test/" + name, Size: 10, Checksum: strings.Repeat("b", 64)}
	}
	releases := []adoptiumRelease{
		{
			ReleaseName: "jdk-21.0.4+7",
			VersionData: adoptiumVersion{Semver: "21.0.4+7"},
			Binaries: []adoptiumBinary{{
				Package: pkg("old.zip"),
				Version: adoptiumVersion{Semver: "21.0.4+7"},
			}},
		},
		{
			ReleaseName: "jdk-21.0.5+11",
			VersionData: adoptiumVersion{Semver: "21.0.5+11"},
			Binaries: []adoptiumBinary{
				{Package: pkg("first.zip"), Version: adoptiumVersion{Semver: "21.0.5+11"}},
				{Package: pkg("second.zip"), Version: adoptiumVersion{Semver: "21.0.5+11"}},
			},
		},
	}
	bin, ok := selectAdoptiumBinary(releases, "21.0.5+11")
	if !ok || bin.Package.Name != "first.zip" {
		t.Fatalf("exact match = (%q, %v), want first.zip", bin.Package.Name, ok)
	}
	// Release-name match works when binary semver uses a different scheme.
	jdk8 := []adoptiumRelease{{
		ReleaseName: "jdk8u432-b06",
		VersionData: adoptiumVersion{Semver: "8.0.432+6"},
		Binaries: []adoptiumBinary{
			{Package: pkg("jdk8-first.zip"), Version: adoptiumVersion{Semver: "8.0.432+6"}},
			{Package: pkg("jdk8-second.zip"), Version: adoptiumVersion{Semver: "8.0.432+6"}},
		},
	}}
	bin, ok = selectAdoptiumBinary(jdk8, "8u432-b06")
	if !ok || bin.Package.Name != "jdk8-first.zip" {
		t.Fatalf("release-name match = (%q, %v), want jdk8-first.zip", bin.Package.Name, ok)
	}
	// Release version_data semver match without per-binary semver.
	noBinSemver := []adoptiumRelease{{
		ReleaseName: "jdk-21.0.5+11",
		VersionData: adoptiumVersion{Semver: "21.0.5+11"},
		Binaries:    []adoptiumBinary{{Package: pkg("only.zip")}},
	}}
	bin, ok = selectAdoptiumBinary(noBinSemver, "21.0.5+11")
	if !ok || bin.Package.Name != "only.zip" {
		t.Fatalf("release semver match = (%q, %v), want only.zip", bin.Package.Name, ok)
	}
	if _, ok := selectAdoptiumBinary(releases, "21.0.6+9"); ok {
		t.Fatalf("expected no match for unknown version")
	}
	if _, ok := selectAdoptiumBinary(nil, "21.0.5+11"); ok {
		t.Fatalf("expected no match for empty releases")
	}
}

func TestPlatformMapping(t *testing.T) {
	archCases := map[string]string{
		"amd64": "x64",
		"arm64": "aarch64",
		"386":   "x86",
		"arm":   "arm",
	}
	for in, want := range archCases {
		if got := adoptiumArch(in); got != want {
			t.Errorf("adoptiumArch(%q) = %q, want %q", in, got, want)
		}
	}
	osCases := map[string]string{
		"windows": "windows",
		"linux":   "linux",
		"darwin":  "mac",
	}
	for in, want := range osCases {
		if got := adoptiumOS(in); got != want {
			t.Errorf("adoptiumOS(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestParseToolVersions(t *testing.T) {
	if got := parseToolVersion("javac 21.0.5\n", javacVersionRe); got != "21.0.5" {
		t.Errorf("javac version = %q, want 21.0.5", got)
	}
	if got := parseToolVersion("javac 1.8.0_432\n", javacVersionRe); got != "1.8.0_432" {
		t.Errorf("javac 8 version = %q, want 1.8.0_432", got)
	}
	if got := parseToolVersion("jar 17.0.13\n", jarVersionRe); got != "17.0.13" {
		t.Errorf("jar version = %q, want 17.0.13", got)
	}
	if got := parseToolVersion("Unrecognized option: --version\n", jarVersionRe); got != "" {
		t.Errorf("jar 8 error should not parse a version, got %q", got)
	}
	if got := parseToolVersion("jshell 21.0.5\n", jshellVersionRe); got != "21.0.5" {
		t.Errorf("jshell version = %q, want 21.0.5", got)
	}
	mavenOut := "Apache Maven 3.9.9 (8e8579a5e1d8c7b6)\nMaven home: /opt/maven\nJava version: 21.0.5\n"
	if got := parseToolVersion(mavenOut, mavenVersionRe); got != "3.9.9" {
		t.Errorf("maven version = %q, want 3.9.9", got)
	}
	gradleOut := "------------------------------------------------------------\nGradle 8.10.2\n------------------------------------------------------------\n"
	if got := parseToolVersion(gradleOut, gradleVersionRe); got != "8.10.2" {
		t.Errorf("gradle version = %q, want 8.10.2", got)
	}
}

func TestJavaExecutableHelpers(t *testing.T) {
	if got := javaExecutableFor("windows", `C:\jdk`); got != filepath.Join(`C:\jdk`, "bin", "java.exe") {
		t.Errorf("windows javaExecutableFor = %q", got)
	}
	if got := javaExecutableFor("linux", "/opt/jdk"); got != filepath.Join("/opt/jdk", "bin", "java") {
		t.Errorf("linux javaExecutableFor = %q, want %q", got, filepath.Join("/opt/jdk", "bin", "java"))
	}
	root := t.TempDir()
	if got, want := javaExecutable(filepath.Join(root, "jdk")), filepath.Join(root, "jdk", "bin", exeName(runtime.GOOS, "java")); got != want {
		t.Errorf("javaExecutable = %q, want %q", got, want)
	}
}
