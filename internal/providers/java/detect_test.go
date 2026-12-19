package java

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
)

func TestDetectManagedActiveAndTools(t *testing.T) {
	fake := newFakeExecutor()
	rt, paths, root := newTestRuntime(t, fake)
	jdkHome, exe := makeJDKHome(t, filepath.Join(paths.ManagedDir, "java", "21.0.5+11"), "windows")
	fake.setLookPath("java", exe)
	mvnPath := filepath.Join(root, "tools", "mvn.cmd")
	gradlePath := filepath.Join(root, "tools", "gradle")
	fake.setLookPath("mvn", mvnPath)
	fake.setLookPath("gradle", gradlePath)

	fake.setOutput(exe, "", "openjdk version \"21.0.5\" 2024-10-15 LTS\nOpenJDK Runtime Environment Temurin-21.0.5+11 (build 21.0.5+11)\n")
	fake.setOutput("javac", "", "javac 21.0.5\n")
	fake.setOutput("jar", "jar 21.0.5\n", "")
	fake.setOutput("jshell", "jshell 21.0.5\n", "")

	var mvnReq, gradleReq core.ExecRequest
	fake.setRun("mvn.cmd", func(req core.ExecRequest) (core.ExecResult, error) {
		mvnReq = req
		return core.ExecResult{Stdout: "Apache Maven 3.9.9 (8e8579a5e1d8c7b6)\nMaven home: /opt/maven\nJava version: 21.0.5, vendor: Eclipse Adoptium\n"}, nil
	})
	fake.setRun("gradle", func(req core.ExecRequest) (core.ExecResult, error) {
		gradleReq = req
		return core.ExecResult{Stdout: "------------------------------------------------------------\nGradle 8.10.2\n------------------------------------------------------------\n"}, nil
	})

	p := &Provider{}
	det, err := p.Detect(context.Background(), rt)
	if err != nil {
		t.Fatalf("Detect error: %v", err)
	}
	if !det.Found || det.Provider != "java" {
		t.Fatalf("Found=%v Provider=%q", det.Found, det.Provider)
	}
	if !det.ScannedAt.Equal(testNow) {
		t.Errorf("ScannedAt = %v, want %v", det.ScannedAt, testNow)
	}
	if len(det.Installations) != 1 {
		t.Fatalf("installations = %+v, want 1", det.Installations)
	}
	inst := det.Installations[0]
	wantID := core.InstallationID("java", core.CanonicalPath(jdkHome))
	if inst.ID != wantID {
		t.Errorf("ID = %q, want %q", inst.ID, wantID)
	}
	if inst.Version != "21.0.5" {
		t.Errorf("Version = %q, want 21.0.5", inst.Version)
	}
	if !strings.Contains(inst.RawVersion, "openjdk version") {
		t.Errorf("RawVersion = %q", inst.RawVersion)
	}
	if inst.Path != jdkHome {
		t.Errorf("Path = %q, want %q", inst.Path, jdkHome)
	}
	if inst.Executable != exe {
		t.Errorf("Executable = %q, want %q", inst.Executable, exe)
	}
	if inst.Source != "managed" || !inst.Managed || !inst.Active {
		t.Errorf("Source=%q Managed=%v Active=%v", inst.Source, inst.Managed, inst.Active)
	}
	if inst.Name != "Temurin JDK 21.0.5" {
		t.Errorf("Name = %q", inst.Name)
	}
	if inst.Activation == nil || len(inst.Activation.PathDirs) != 1 || inst.Activation.PathDirs[0] != filepath.Join(jdkHome, "bin") {
		t.Errorf("Activation PathDirs = %+v", inst.Activation)
	}
	if inst.Activation == nil || inst.Activation.Env["JAVA_HOME"] != jdkHome {
		t.Errorf("Activation Env = %+v", inst.Activation)
	}
	if det.ActiveID != wantID {
		t.Errorf("ActiveID = %q, want %q", det.ActiveID, wantID)
	}
	if det.Details["detected"] != "1" || det.Details["activeVersion"] != "21.0.5" {
		t.Errorf("Details = %+v", det.Details)
	}
	if det.Details["pathJava"] != exe {
		t.Errorf("Details pathJava = %q, want %q", det.Details["pathJava"], exe)
	}
	if _, ok := det.Details["javaHome"]; ok {
		t.Errorf("unexpected javaHome detail when JAVA_HOME is unset: %+v", det.Details)
	}
	if det.Details["mavenRepository"] != mavenRepositoryDir(rt) {
		t.Errorf("Details mavenRepository = %q, want %q", det.Details["mavenRepository"], mavenRepositoryDir(rt))
	}
	if len(det.Issues) != 0 {
		t.Errorf("Issues = %v, want none", det.Issues)
	}

	wantTools := []struct {
		id, version, path string
	}{
		{"javac", "21.0.5", filepath.Join(jdkHome, "bin", "javac.exe")},
		{"jar", "21.0.5", filepath.Join(jdkHome, "bin", "jar.exe")},
		{"jshell", "21.0.5", filepath.Join(jdkHome, "bin", "jshell.exe")},
		{"mvn", "3.9.9", mvnPath},
		{"gradle", "8.10.2", gradlePath},
	}
	if len(det.Tools) != len(wantTools) {
		t.Fatalf("Tools = %+v, want %d entries", det.Tools, len(wantTools))
	}
	for i, want := range wantTools {
		tool := det.Tools[i]
		if tool.ID != want.id || tool.Version != want.version || tool.Path != want.path {
			t.Errorf("Tools[%d] = %+v, want id=%q version=%q path=%q", i, tool, want.id, want.version, want.path)
		}
		if tool.Provider != "java" || tool.Name == "" || tool.Kind == "" {
			t.Errorf("Tools[%d] metadata incomplete: %+v", i, tool)
		}
	}
	if mvnTool, ok := toolByID(det.Tools, "mvn"); !ok || mvnTool.Name != "Apache Maven" {
		t.Errorf("mvn tool = %+v", mvnTool)
	}
	if gradleTool, ok := toolByID(det.Tools, "gradle"); !ok || gradleTool.Name != "Gradle" {
		t.Errorf("gradle tool = %+v", gradleTool)
	}

	// mvn and gradle must receive JAVA_HOME and a PATH prefixed with the JDK bin.
	for name, req := range map[string]core.ExecRequest{"mvn": mvnReq, "gradle": gradleReq} {
		homes := envValues(req.Env, "JAVA_HOME")
		if len(homes) != 1 || homes[0] != jdkHome {
			t.Errorf("%s JAVA_HOME env = %v, want [%q]", name, homes, jdkHome)
		}
		paths := envValues(req.Env, "PATH")
		if len(paths) != 1 || !strings.HasPrefix(paths[0], filepath.Join(jdkHome, "bin")+string(os.PathListSeparator)) {
			t.Errorf("%s PATH env = %v, want prefix %q", name, paths, filepath.Join(jdkHome, "bin")+string(os.PathListSeparator))
		}
		if req.Timeout != toolTimeout {
			t.Errorf("%s timeout = %v, want %v", name, req.Timeout, toolTimeout)
		}
	}
	if len(mvnReq.Args) != 1 || mvnReq.Args[0] != "-version" {
		t.Errorf("mvn args = %v, want [-version]", mvnReq.Args)
	}
	if len(gradleReq.Args) != 1 || gradleReq.Args[0] != "--version" {
		t.Errorf("gradle args = %v, want [--version]", gradleReq.Args)
	}

	// Every probe must carry a bounded timeout.
	calls := fake.callsSnapshot()
	if len(calls) == 0 {
		t.Fatal("expected exec calls")
	}
	for _, call := range calls {
		if call.Timeout < 3*time.Second || call.Timeout > 10*time.Second {
			t.Errorf("command %q has out-of-range timeout %v", call.Command, call.Timeout)
		}
		if filepath.Base(call.Command) == exeName("windows", "java") && call.Timeout != probeTimeout {
			t.Errorf("java probe timeout = %v, want %v", call.Timeout, probeTimeout)
		}
	}
}

func TestDetectSortingAndSources(t *testing.T) {
	fake := newFakeExecutor()
	rt, paths, root := newTestRuntime(t, fake)

	home21, exe21 := makeJDKHome(t, filepath.Join(paths.ManagedDir, "java", "21.0.5+11"), "windows")
	home17, exe17 := makeJDKHome(t, filepath.Join(paths.ManagedDir, "java", "17.0.13+11"), "windows")
	home25, exe25 := makeJDKHome(t, filepath.Join(paths.Home, ".sdkman", "candidates", "java", "25.0.1"), "windows")
	home11, exe11 := makeJDKHome(t, filepath.Join(root, "jdk11"), "windows")
	pf := filepath.Join(root, "pf")
	home8, exe8 := makeJDKHome(t, filepath.Join(pf, "Java", "jdk-8.0.432"), "windows")
	if err := os.MkdirAll(filepath.Join(pf, "Java", "empty-dir"), 0o755); err != nil {
		t.Fatalf("mkdir empty jdk dir: %v", err)
	}
	overrideEnv(rt, map[string]string{
		"JAVA_HOME":    filepath.Join(root, "jdk11"),
		"ProgramFiles": pf,
		"PROGRAMFILES": pf,
		"ProgramW6432": filepath.Join(root, "pf64"),
	})
	fake.setLookPath("java", exe21)
	fake.setOutput(exe21, "", "openjdk version \"21.0.5\" 2024-10-15 LTS\nOpenJDK Runtime Environment Temurin-21.0.5+11\n")
	fake.setOutput(exe17, "", "openjdk version \"17.0.13\" 2024-10-15\nOpenJDK Runtime Environment Temurin-17.0.13+11\n")
	fake.setOutput(exe25, "", "openjdk version \"25.0.1\" 2025-01-21\n")
	fake.setOutput(exe11, "", "openjdk version \"11.0.25\" 2024-10-15\n")
	fake.setOutput(exe8, "", "java version \"1.8.0_432\"\n")

	p := &Provider{}
	det, err := p.Detect(context.Background(), rt)
	if err != nil {
		t.Fatalf("Detect error: %v", err)
	}
	if len(det.Installations) != 5 {
		t.Fatalf("installations = %d (%+v), want 5", len(det.Installations), det.Installations)
	}
	type wantInst struct {
		home    string
		version string
		source  string
		active  bool
		managed bool
		name    string
	}
	wants := []wantInst{
		{home21, "21.0.5", "managed", true, true, "Temurin JDK 21.0.5"},
		{home17, "17.0.13", "managed", false, true, "Temurin JDK 17.0.13"},
		{home25, "25.0.1", "sdkman", false, false, "JDK 25.0.1"},
		{home11, "11.0.25", "JAVA_HOME", false, false, "JDK 11.0.25"},
		{home8, "1.8.0_432", "system", false, false, "JDK 1.8.0_432"},
	}
	for i, want := range wants {
		inst := det.Installations[i]
		if !core.SamePath(inst.Path, want.home) {
			t.Errorf("Installations[%d].Path = %q, want %q", i, inst.Path, want.home)
		}
		if inst.Version != want.version {
			t.Errorf("Installations[%d].Version = %q, want %q", i, inst.Version, want.version)
		}
		if inst.Source != want.source {
			t.Errorf("Installations[%d].Source = %q, want %q", i, inst.Source, want.source)
		}
		if inst.Active != want.active {
			t.Errorf("Installations[%d].Active = %v, want %v", i, inst.Active, want.active)
		}
		if inst.Managed != want.managed {
			t.Errorf("Installations[%d].Managed = %v, want %v", i, inst.Managed, want.managed)
		}
		if inst.Name != want.name {
			t.Errorf("Installations[%d].Name = %q, want %q", i, inst.Name, want.name)
		}
		if inst.Activation == nil || inst.Activation.Env["JAVA_HOME"] != inst.Path {
			t.Errorf("Installations[%d].Activation = %+v", i, inst.Activation)
		}
	}
	wantActiveID := core.InstallationID("java", core.CanonicalPath(home21))
	if det.ActiveID != wantActiveID {
		t.Errorf("ActiveID = %q, want %q", det.ActiveID, wantActiveID)
	}
	if det.Details["detected"] != "5" || det.Details["activeVersion"] != "21.0.5" {
		t.Errorf("Details = %+v", det.Details)
	}
	if det.Details["pathJava"] != exe21 {
		t.Errorf("pathJava = %q, want %q", det.Details["pathJava"], exe21)
	}
	if det.Details["javaHome"] == "" || det.Details["javaHomeValid"] != "true" {
		t.Errorf("Details javaHome = %q valid = %q", det.Details["javaHome"], det.Details["javaHomeValid"])
	}
	if len(det.Issues) != 1 {
		t.Fatalf("Issues = %v, want exactly 1 mismatch", det.Issues)
	}
	if !strings.Contains(det.Issues[0], "JAVA_HOME") || !strings.Contains(det.Issues[0], "不一致") {
		t.Errorf("unexpected issue: %q", det.Issues[0])
	}
	_ = exe17
	_ = exe25
	_ = exe11
	_ = exe8
}

func TestDetectNonZeroExitOutputStillParses(t *testing.T) {
	fake := newFakeExecutor()
	rt, paths, _ := newTestRuntime(t, fake)
	home, exe := makeJDKHome(t, filepath.Join(paths.ManagedDir, "java", "21.0.5+11"), "windows")
	fake.setLookPath("java", exe)
	fake.setRun(exe, func(core.ExecRequest) (core.ExecResult, error) {
		return core.ExecResult{
			ExitCode: 1,
			Stderr:   "openjdk version \"21.0.5\" 2024-10-15 LTS\nOpenJDK Runtime Environment Temurin-21.0.5+11\n",
		}, errors.New("exit status 1")
	})
	det, err := (&Provider{}).Detect(context.Background(), rt)
	if err != nil {
		t.Fatalf("Detect error: %v", err)
	}
	if !det.Found || len(det.Installations) != 1 || det.Installations[0].Version != "21.0.5" {
		t.Fatalf("detection = %+v", det)
	}
	if !det.Installations[0].Active || !core.SamePath(det.Installations[0].Path, home) {
		t.Errorf("installation = %+v", det.Installations[0])
	}
}

func TestDetectSkipsInvalidCandidates(t *testing.T) {
	fake := newFakeExecutor()
	rt, paths, _ := newTestRuntime(t, fake)
	_, exe := makeJDKHome(t, filepath.Join(paths.ManagedDir, "java", "broken"), "windows")
	fake.setLookPath("java", exe)
	// default fake handler returns an error with empty output for every JDK probe.
	det, err := (&Provider{}).Detect(context.Background(), rt)
	if err != nil {
		t.Fatalf("Detect error: %v", err)
	}
	if det.Found || len(det.Installations) != 0 {
		t.Fatalf("expected invalid JDK to be skipped, got %+v", det.Installations)
	}
	if det.Details["detected"] != "0" {
		t.Errorf("detected = %q, want 0", det.Details["detected"])
	}
	if det.Details["pathJava"] != exe {
		t.Errorf("pathJava = %q, want %q", det.Details["pathJava"], exe)
	}
	if det.ActiveID != "" {
		t.Errorf("ActiveID = %q, want empty", det.ActiveID)
	}
	if _, ok := det.Details["activeVersion"]; ok {
		t.Errorf("unexpected activeVersion detail")
	}
	if len(det.Tools) != 0 {
		t.Errorf("tools = %+v, want none", det.Tools)
	}
}

func TestDetectInvalidJavaHomeIssue(t *testing.T) {
	fake := newFakeExecutor()
	rt, _, root := newTestRuntime(t, fake)
	missing := filepath.Join(root, "missing-jdk")
	overrideEnv(rt, map[string]string{"JAVA_HOME": missing})
	det, err := (&Provider{}).Detect(context.Background(), rt)
	if err != nil {
		t.Fatalf("Detect error: %v", err)
	}
	if det.Found || len(det.Installations) != 0 {
		t.Fatalf("expected no installations, got %+v", det.Installations)
	}
	if len(det.Issues) != 1 {
		t.Fatalf("Issues = %v, want 1 invalid JAVA_HOME issue", det.Issues)
	}
	if !strings.Contains(det.Issues[0], "JAVA_HOME") || !strings.Contains(det.Issues[0], "无效") {
		t.Errorf("unexpected issue: %q", det.Issues[0])
	}
	if det.Details["javaHome"] != missing {
		t.Errorf("javaHome detail = %q, want %q", det.Details["javaHome"], missing)
	}
	if det.Details["javaHomeValid"] != "false" {
		t.Errorf("javaHomeValid detail = %q, want false", det.Details["javaHomeValid"])
	}
}

func TestDetectJavaHomeProbeFailureIsInvalid(t *testing.T) {
	fake := newFakeExecutor()
	rt, _, root := newTestRuntime(t, fake)
	badHome, _ := makeJDKHome(t, filepath.Join(root, "bad-jdk"), "windows")
	overrideEnv(rt, map[string]string{"JAVA_HOME": badHome})
	// No run handler registered: probe fails with empty output.
	det, err := (&Provider{}).Detect(context.Background(), rt)
	if err != nil {
		t.Fatalf("Detect error: %v", err)
	}
	if len(det.Installations) != 0 {
		t.Fatalf("expected invalid JAVA_HOME to be skipped, got %+v", det.Installations)
	}
	if len(det.Issues) != 1 || !strings.Contains(det.Issues[0], "JAVA_HOME") {
		t.Fatalf("Issues = %v, want invalid JAVA_HOME", det.Issues)
	}
	if det.Details["javaHomeValid"] != "false" {
		t.Errorf("javaHomeValid = %q, want false", det.Details["javaHomeValid"])
	}
}

func TestDetectToolsFromSelectedJDKAndPATH(t *testing.T) {
	t.Run("selected JDK used for tools and build tool environment", func(t *testing.T) {
		fake := newFakeExecutor()
		rt, paths, root := newTestRuntime(t, fake)
		home, exe := makeJDKHome(t, filepath.Join(paths.ManagedDir, "java", "17.0.13+11"), "windows")
		rt.SetSelected("java", domain.Installation{
			Provider:   "java",
			Version:    "17.0.13",
			Path:       home,
			Managed:    true,
			Activation: activationFor(home),
		})
		fake.setOutput(exe, "", "openjdk version \"17.0.13\" 2024-10-15\n")
		fake.setOutput("javac", "", "javac 17.0.13\n")
		fake.setOutput("jar", "jar 17.0.13\n", "")
		fake.setOutput("jshell", "jshell 17.0.13\n", "")
		mvnPath := filepath.Join(root, "tools", "mvn.cmd")
		fake.setLookPath("mvn", mvnPath)
		var mvnReq core.ExecRequest
		fake.setRun("mvn.cmd", func(req core.ExecRequest) (core.ExecResult, error) {
			mvnReq = req
			return core.ExecResult{Stdout: "Apache Maven 3.9.9 (abc)\n"}, nil
		})

		det, err := (&Provider{}).Detect(context.Background(), rt)
		if err != nil {
			t.Fatalf("Detect error: %v", err)
		}
		if len(det.Installations) != 1 {
			t.Fatalf("installations = %+v", det.Installations)
		}
		if det.Installations[0].Active {
			t.Errorf("selected (not PATH) JDK must not be marked Active")
		}
		if det.ActiveID != "" {
			t.Errorf("ActiveID = %q, want empty", det.ActiveID)
		}
		if _, ok := det.Details["activeVersion"]; ok {
			t.Errorf("unexpected activeVersion detail for non-active JDK")
		}
		if _, ok := det.Details["pathJava"]; ok {
			t.Errorf("unexpected pathJava detail without PATH java")
		}
		if det.Found != true {
			t.Errorf("Found = %v, want true", det.Found)
		}
		if len(det.Tools) != 4 {
			t.Fatalf("Tools = %+v, want javac, jar, jshell, mvn", det.Tools)
		}
		for _, spec := range []struct{ id, version string }{
			{"javac", "17.0.13"}, {"jar", "17.0.13"}, {"jshell", "17.0.13"}, {"mvn", "3.9.9"},
		} {
			tool, ok := toolByID(det.Tools, spec.id)
			if !ok {
				t.Fatalf("missing tool %s", spec.id)
			}
			if tool.Version != spec.version {
				t.Errorf("%s version = %q, want %q", spec.id, tool.Version, spec.version)
			}
			if spec.id != "mvn" {
				wantPath := filepath.Join(home, "bin", spec.id+".exe")
				if tool.Path != wantPath {
					t.Errorf("%s path = %q, want %q", spec.id, tool.Path, wantPath)
				}
			}
		}
		homes := envValues(mvnReq.Env, "JAVA_HOME")
		if len(homes) != 1 || homes[0] != home {
			t.Errorf("mvn JAVA_HOME = %v, want [%q]", homes, home)
		}
		pathsEnv := envValues(mvnReq.Env, "PATH")
		if len(pathsEnv) != 1 || !strings.HasPrefix(pathsEnv[0], filepath.Join(home, "bin")+string(os.PathListSeparator)) {
			t.Errorf("mvn PATH = %v, want prefix %q", pathsEnv, filepath.Join(home, "bin")+string(os.PathListSeparator))
		}
		if mvnReq.Command != mvnPath {
			t.Errorf("mvn command = %q, want %q", mvnReq.Command, mvnPath)
		}
	})

	t.Run("PATH fallback without any JDK and base env for build tools", func(t *testing.T) {
		fake := newFakeExecutor()
		rt, _, root := newTestRuntime(t, fake)
		javacPath := filepath.Join(root, "tools", "javac")
		mvnPath := filepath.Join(root, "tools", "mvn.cmd")
		fake.setLookPath("javac", javacPath)
		fake.setLookPath("mvn", mvnPath)
		fake.setOutput("javac", "", "javac 17.0.13\n")
		var mvnReq core.ExecRequest
		fake.setRun("mvn.cmd", func(req core.ExecRequest) (core.ExecResult, error) {
			mvnReq = req
			return core.ExecResult{Stdout: "Apache Maven 3.9.5 (xyz)\n"}, nil
		})

		det, err := (&Provider{}).Detect(context.Background(), rt)
		if err != nil {
			t.Fatalf("Detect error: %v", err)
		}
		if det.Found || len(det.Installations) != 0 {
			t.Fatalf("expected no JDK, got %+v", det.Installations)
		}
		if len(det.Tools) != 2 {
			t.Fatalf("Tools = %+v, want javac and mvn", det.Tools)
		}
		javac, ok := toolByID(det.Tools, "javac")
		if !ok || javac.Version != "17.0.13" || javac.Path != javacPath {
			t.Errorf("javac tool = %+v", javac)
		}
		mvn, ok := toolByID(det.Tools, "mvn")
		if !ok || mvn.Version != "3.9.5" || mvn.Path != mvnPath {
			t.Errorf("mvn tool = %+v", mvn)
		}
		base := rt.BaseEnv()
		if len(mvnReq.Env) != len(base) {
			t.Errorf("mvn env length = %d, want base env length %d", len(mvnReq.Env), len(base))
		}
		if len(mvnReq.Env) == 0 {
			t.Errorf("mvn env should not be empty")
		}
	})
}
