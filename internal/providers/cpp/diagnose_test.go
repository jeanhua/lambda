package cpp

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
)

func findingByID(findings []domain.Finding, id string) (domain.Finding, bool) {
	for _, f := range findings {
		if f.ID == id {
			return f, true
		}
	}
	return domain.Finding{}, false
}

func TestDiagnoseNoCompiler(t *testing.T) {
	cases := []struct {
		name       string
		goos       string
		paths      map[string]string
		wantSubstr []string
	}{
		{
			name:       "linux apt",
			goos:       "linux",
			paths:      map[string]string{"apt-get": "/usr/bin/apt-get"},
			wantSubstr: []string{"sudo apt-get update", "sudo apt-get install -y build-essential"},
		},
		{
			name:       "windows with winget",
			goos:       "windows",
			paths:      map[string]string{"winget": `C:\winget.exe`},
			wantSubstr: []string{"winget install --id " + vsBuildToolsID, "Kitware.CMake", "Ninja-build.Ninja"},
		},
		{
			name:       "windows without winget",
			goos:       "windows",
			paths:      map[string]string{},
			wantSubstr: []string{"aka.ms/getwinget", "winget install --id " + vsBuildToolsID},
		},
		{
			name:       "darwin",
			goos:       "darwin",
			paths:      map[string]string{},
			wantSubstr: []string{"xcode-select --install", "brew install --formula cmake ninja llvm"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ex := newFakeExecutor()
			for name, path := range tc.paths {
				ex.onPath(name, path)
			}
			p := NewWithGOOS(tc.goos)
			rt, _ := newTestRuntime(t, ex, tc.goos)
			det := domain.Detection{Provider: "cpp", Installations: []domain.Installation{}, Tools: []domain.Tool{}}
			findings, err := p.Diagnose(context.Background(), rt, det)
			if err != nil {
				t.Fatalf("Diagnose: %v", err)
			}
			if len(findings) != 1 {
				t.Fatalf("findings = %+v, want only no-compiler finding", findings)
			}
			f := findings[0]
			if f.ID != "cpp.no-compiler" || f.Severity != "warning" || f.Provider != "cpp" {
				t.Errorf("finding = %+v", f)
			}
			if f.Title != "未检测到 C/C++ 编译器" {
				t.Errorf("Title = %q", f.Title)
			}
			if f.Detail == "" || f.Suggestion == "" {
				t.Error("Detail and Suggestion must be non-empty")
			}
			joined := strings.Join(f.Commands, "\n")
			for _, want := range tc.wantSubstr {
				if !strings.Contains(joined, want) {
					t.Errorf("commands %q missing %q", joined, want)
				}
			}
			if len(ex.callsCopy()) != 0 {
				t.Errorf("Diagnose must be read-only; got runs %+v", ex.callsCopy())
			}
		})
	}
}

func TestDiagnoseMSVCDevPrompt(t *testing.T) {
	vcvars := `C:\VS\VC\Auxiliary\Build\vcvars64.bat`
	det := domain.Detection{
		Provider: "cpp",
		Installations: []domain.Installation{{
			ID:         "cpp:msvc",
			Provider:   "cpp",
			Name:       "MSVC Build Tools",
			Version:    "14.44.35207",
			Path:       `C:\VS`,
			Executable: `C:\VS\VC\Tools\MSVC\14.44.35207\bin\Hostx64\x64\cl.exe`,
			Source:     "msvc",
			Details: map[string]string{
				"family":    "msvc",
				"vsInstall": `C:\VS`,
				"vcvars":    vcvars,
			},
		}},
		Tools: []domain.Tool{{ID: "cpp:tool:cmake", Name: "CMake", Kind: "build-tool", Provider: "cpp"}},
	}

	t.Run("vswhere msvc not on PATH", func(t *testing.T) {
		ex := newFakeExecutor()
		p := NewWithGOOS("windows")
		rt, _ := newTestRuntime(t, ex, "windows")
		findings, err := p.Diagnose(context.Background(), rt, det)
		if err != nil {
			t.Fatalf("Diagnose: %v", err)
		}
		if len(findings) != 1 {
			t.Fatalf("findings = %+v, want 1", findings)
		}
		f := findings[0]
		if f.ID != "cpp.msvc-dev-prompt" || f.Severity != "info" || f.Provider != "cpp" {
			t.Errorf("finding = %+v", f)
		}
		if !strings.Contains(f.Title, "Developer Command Prompt") {
			t.Errorf("Title = %q", f.Title)
		}
		if !strings.Contains(f.Suggestion, "Developer Command Prompt") || !strings.Contains(f.Suggestion, "vcvars64.bat") {
			t.Errorf("Suggestion = %q", f.Suggestion)
		}
		if len(f.Commands) != 1 || f.Commands[0] != `call "`+vcvars+`"` {
			t.Errorf("Commands = %v, want call vcvars64.bat", f.Commands)
		}
		if len(ex.callsCopy()) != 0 {
			t.Error("Diagnose must not run commands")
		}
	})

	t.Run("cl on PATH suppresses finding", func(t *testing.T) {
		ex := newFakeExecutor()
		ex.onPath("cl", `C:\VS\VC\Tools\MSVC\14.44.35207\bin\Hostx64\x64\cl.exe`)
		p := NewWithGOOS("windows")
		rt, _ := newTestRuntime(t, ex, "windows")
		findings, err := p.Diagnose(context.Background(), rt, det)
		if err != nil {
			t.Fatalf("Diagnose: %v", err)
		}
		if _, ok := findingByID(findings, "cpp.msvc-dev-prompt"); ok {
			t.Errorf("unexpected dev-prompt finding when cl is on PATH: %+v", findings)
		}
		if len(findings) != 0 {
			t.Errorf("findings = %+v, want none", findings)
		}
	})

	t.Run("active standalone msvc suppresses finding", func(t *testing.T) {
		ex := newFakeExecutor()
		standalone := domain.Detection{
			Provider: "cpp",
			Installations: []domain.Installation{{
				ID:         "cpp:cl",
				Provider:   "cpp",
				Name:       "MSVC Build Tools",
				Source:     "path",
				Executable: "cl.exe",
				Active:     true,
			}},
			Tools: []domain.Tool{{ID: "cpp:tool:cmake", Name: "CMake", Kind: "build-tool", Provider: "cpp"}},
		}
		p := NewWithGOOS("windows")
		rt, _ := newTestRuntime(t, ex, "windows")
		findings, err := p.Diagnose(context.Background(), rt, standalone)
		if err != nil {
			t.Fatalf("Diagnose: %v", err)
		}
		if len(findings) != 0 {
			t.Errorf("findings = %+v, want none", findings)
		}
	})

	t.Run("detection details only", func(t *testing.T) {
		ex := newFakeExecutor()
		p := NewWithGOOS("windows")
		rt, _ := newTestRuntime(t, ex, "windows")
		detailsOnly := domain.Detection{
			Provider: "cpp",
			Details:  map[string]string{"vsInstall": `C:\VS`},
			Tools:    []domain.Tool{{ID: "cpp:tool:cmake", Name: "CMake", Kind: "build-tool", Provider: "cpp"}},
		}
		findings, err := p.Diagnose(context.Background(), rt, detailsOnly)
		if err != nil {
			t.Fatalf("Diagnose: %v", err)
		}
		if _, ok := findingByID(findings, "cpp.no-compiler"); ok {
			t.Errorf("MSVC in Details must count as detected: %+v", findings)
		}
		f, ok := findingByID(findings, "cpp.msvc-dev-prompt")
		if !ok {
			t.Fatalf("findings = %+v, want dev-prompt finding", findings)
		}
		if len(f.Commands) != 1 || !strings.Contains(f.Commands[0], `C:\VS\VC\Auxiliary\Build\vcvars64.bat`) {
			t.Errorf("Commands = %v", f.Commands)
		}
	})
}

func TestDiagnoseMissingCMake(t *testing.T) {
	gcc := func() domain.Installation {
		return domain.Installation{
			ID:         "cpp:gcc",
			Provider:   "cpp",
			Name:       "GCC",
			Executable: "gcc",
			Details:    map[string]string{"family": "gcc"},
		}
	}
	ninjaTool := domain.Tool{ID: "cpp:tool:ninja", Name: "Ninja", Kind: "build-tool", Provider: "cpp"}

	t.Run("windows", func(t *testing.T) {
		ex := newFakeExecutor()
		ex.onPath("winget", `C:\winget.exe`)
		p := NewWithGOOS("windows")
		rt, _ := newTestRuntime(t, ex, "windows")
		det := domain.Detection{Provider: "cpp", Installations: []domain.Installation{gcc()}, Tools: []domain.Tool{ninjaTool}}
		findings, err := p.Diagnose(context.Background(), rt, det)
		if err != nil {
			t.Fatalf("Diagnose: %v", err)
		}
		if len(findings) != 1 {
			t.Fatalf("findings = %+v, want 1", findings)
		}
		f := findings[0]
		if f.ID != "cpp.missing-cmake" || f.Severity != "info" || f.Provider != "cpp" {
			t.Errorf("finding = %+v", f)
		}
		if !strings.Contains(f.Title, "CMake") {
			t.Errorf("Title = %q", f.Title)
		}
		if !strings.Contains(strings.Join(f.Commands, "\n"), "Kitware.CMake") {
			t.Errorf("Commands = %v", f.Commands)
		}
	})

	t.Run("linux apt", func(t *testing.T) {
		ex := newFakeExecutor()
		ex.onPath("apt-get", "/usr/bin/apt-get")
		p := NewWithGOOS("linux")
		rt, _ := newTestRuntime(t, ex, "linux")
		det := domain.Detection{Provider: "cpp", Installations: []domain.Installation{gcc()}, Tools: []domain.Tool{ninjaTool}}
		findings, err := p.Diagnose(context.Background(), rt, det)
		if err != nil {
			t.Fatalf("Diagnose: %v", err)
		}
		f, ok := findingByID(findings, "cpp.missing-cmake")
		if !ok {
			t.Fatalf("findings = %+v", findings)
		}
		if len(f.Commands) != 1 || f.Commands[0] != "sudo apt-get install -y cmake" {
			t.Errorf("Commands = %v", f.Commands)
		}
	})

	t.Run("darwin", func(t *testing.T) {
		ex := newFakeExecutor()
		p := NewWithGOOS("darwin")
		rt, _ := newTestRuntime(t, ex, "darwin")
		det := domain.Detection{Provider: "cpp", Installations: []domain.Installation{gcc()}, Tools: []domain.Tool{ninjaTool}}
		findings, err := p.Diagnose(context.Background(), rt, det)
		if err != nil {
			t.Fatalf("Diagnose: %v", err)
		}
		f, ok := findingByID(findings, "cpp.missing-cmake")
		if !ok {
			t.Fatalf("findings = %+v", findings)
		}
		if len(f.Commands) != 1 || f.Commands[0] != "brew install --formula cmake" {
			t.Errorf("Commands = %v", f.Commands)
		}
	})

	t.Run("cmake present via tool or details", func(t *testing.T) {
		cases := []domain.Detection{
			{
				Provider:      "cpp",
				Installations: []domain.Installation{gcc()},
				Tools: []domain.Tool{
					ninjaTool,
					{ID: "cpp:tool:cmake", Name: "CMake", Kind: "build-tool", Provider: "cpp"},
				},
			},
			{
				Provider:      "cpp",
				Installations: []domain.Installation{gcc()},
				Tools:         []domain.Tool{ninjaTool},
				Details:       map[string]string{"tool:cmake": "/usr/bin/cmake"},
			},
		}
		for i, det := range cases {
			ex := newFakeExecutor()
			p := NewWithGOOS("linux")
			rt, _ := newTestRuntime(t, ex, "linux")
			findings, err := p.Diagnose(context.Background(), rt, det)
			if err != nil {
				t.Fatalf("case %d: %v", i, err)
			}
			if len(findings) != 0 {
				t.Errorf("case %d findings = %+v, want none", i, findings)
			}
		}
	})
}

func TestDiagnoseWindowsGCCWithoutMake(t *testing.T) {
	gccDet := func(tools ...domain.Tool) domain.Detection {
		return domain.Detection{
			Provider: "cpp",
			Installations: []domain.Installation{{
				ID:         "cpp:gcc",
				Provider:   "cpp",
				Name:       "GCC",
				Executable: "gcc.exe",
				Active:     true,
				Details:    map[string]string{"family": "gcc"},
			}},
			Tools: tools,
		}
	}
	cmakeTool := domain.Tool{ID: "cpp:tool:cmake", Name: "CMake", Kind: "build-tool", Provider: "cpp"}

	t.Run("missing make and ninja", func(t *testing.T) {
		ex := newFakeExecutor()
		ex.onPath("winget", `C:\winget.exe`)
		p := NewWithGOOS("windows")
		rt, _ := newTestRuntime(t, ex, "windows")
		findings, err := p.Diagnose(context.Background(), rt, gccDet(cmakeTool))
		if err != nil {
			t.Fatalf("Diagnose: %v", err)
		}
		if len(findings) != 1 {
			t.Fatalf("findings = %+v, want 1", findings)
		}
		f := findings[0]
		if f.ID != "cpp.mingw-missing-make" || f.Severity != "info" || f.Provider != "cpp" {
			t.Errorf("finding = %+v", f)
		}
		if !strings.Contains(f.Title, "make") || !strings.Contains(f.Title, "ninja") {
			t.Errorf("Title = %q", f.Title)
		}
		if !strings.Contains(f.Suggestion, "Ninja") || !strings.Contains(f.Suggestion, "MSYS2") {
			t.Errorf("Suggestion = %q", f.Suggestion)
		}
		joined := strings.Join(f.Commands, "\n")
		if !strings.Contains(joined, "Ninja-build.Ninja") || !strings.Contains(joined, "mingw-w64-ucrt-x86_64-make") {
			t.Errorf("Commands = %v", f.Commands)
		}
		if len(ex.callsCopy()) != 0 {
			t.Error("Diagnose must not run commands")
		}
	})

	t.Run("satisfied by ninja, make, or mingw make", func(t *testing.T) {
		toolSets := [][]domain.Tool{
			{cmakeTool, {ID: "cpp:tool:ninja", Name: "Ninja", Kind: "build-tool", Provider: "cpp"}},
			{cmakeTool, {ID: "cpp:tool:make", Name: "GNU Make", Kind: "build-tool", Provider: "cpp"}},
			{cmakeTool, {ID: "cpp:tool:mingw32-make", Name: "MinGW Make", Kind: "build-tool", Provider: "cpp"}},
		}
		for i, tools := range toolSets {
			ex := newFakeExecutor()
			p := NewWithGOOS("windows")
			rt, _ := newTestRuntime(t, ex, "windows")
			findings, err := p.Diagnose(context.Background(), rt, gccDet(tools...))
			if err != nil {
				t.Fatalf("case %d: %v", i, err)
			}
			if len(findings) != 0 {
				t.Errorf("case %d findings = %+v, want none", i, findings)
			}
		}
	})

	t.Run("non-windows does not report mingw make", func(t *testing.T) {
		ex := newFakeExecutor()
		p := NewWithGOOS("linux")
		rt, _ := newTestRuntime(t, ex, "linux")
		findings, err := p.Diagnose(context.Background(), rt, gccDet(cmakeTool))
		if err != nil {
			t.Fatalf("Diagnose: %v", err)
		}
		if len(findings) != 0 {
			t.Errorf("findings = %+v, want none on linux", findings)
		}
	})
}

func TestDiagnoseAllGoodAndIntegration(t *testing.T) {
	t.Run("no findings when healthy", func(t *testing.T) {
		ex := newFakeExecutor()
		ex.onPath("cl", `C:\VS\cl.exe`)
		p := NewWithGOOS("windows")
		rt, _ := newTestRuntime(t, ex, "windows")
		det := domain.Detection{
			Provider: "cpp",
			Installations: []domain.Installation{
				{ID: "cpp:gcc", Provider: "cpp", Name: "GCC", Executable: "gcc.exe", Active: true, Details: map[string]string{"family": "gcc"}},
				{
					ID: "cpp:msvc", Provider: "cpp", Name: "MSVC Build Tools", Source: "msvc", Path: `C:\VS`,
					Details: map[string]string{"family": "msvc", "vsInstall": `C:\VS`},
				},
			},
			Tools: []domain.Tool{
				{ID: "cpp:tool:cmake", Name: "CMake", Kind: "build-tool", Provider: "cpp"},
				{ID: "cpp:tool:ninja", Name: "Ninja", Kind: "build-tool", Provider: "cpp"},
			},
		}
		findings, err := p.Diagnose(context.Background(), rt, det)
		if err != nil {
			t.Fatalf("Diagnose: %v", err)
		}
		if findings == nil {
			t.Error("findings should be non-nil")
		}
		if len(findings) != 0 {
			t.Errorf("findings = %+v, want none", findings)
		}
	})

	t.Run("detect then diagnose healthy Windows setup", func(t *testing.T) {
		binDir := filepath.Join(t.TempDir(), "mingw", "bin")
		gcc := filepath.Join(binDir, "gcc.exe")
		cmake := filepath.Join(t.TempDir(), "cmake.exe")
		ninja := filepath.Join(t.TempDir(), "ninja.exe")

		ex := newFakeExecutor()
		ex.onPath("gcc", gcc)
		ex.onPath("cmake", cmake)
		ex.onPath("ninja", ninja)
		ex.onRun(runKey(gcc, []string{"--version"}), core.ExecResult{Stdout: "gcc.exe (MinGW-W64 x86_64-ucrt-posix-seh-rev0, Built by MSYS2 project) 13.2.0\n"})
		ex.onRun(runKey(cmake, []string{"--version"}), core.ExecResult{Stdout: "cmake version 3.28.3\n"})
		ex.onRun(runKey(ninja, []string{"--version"}), core.ExecResult{Stdout: "1.11.1\n"})

		noProgramFiles := t.TempDir()
		p := NewWithGOOS("windows")
		p.env = func(string) string { return noProgramFiles }
		rt, _ := newTestRuntime(t, ex, "windows")

		det, err := p.Detect(context.Background(), rt)
		if err != nil {
			t.Fatalf("Detect: %v", err)
		}
		if !det.Found || len(det.Installations) != 1 || det.Installations[0].Name != "GCC" {
			t.Fatalf("det = %+v", det)
		}
		if det.Installations[0].Version != "13.2.0" {
			t.Errorf("GCC version = %q", det.Installations[0].Version)
		}
		findings, err := p.Diagnose(context.Background(), rt, det)
		if err != nil {
			t.Fatalf("Diagnose: %v", err)
		}
		if len(findings) != 0 {
			t.Errorf("findings = %+v, want none for GCC+CMake+Ninja", findings)
		}
	})
}

func TestDiagnoseCanceledContext(t *testing.T) {
	ex := newFakeExecutor()
	p := NewWithGOOS("windows")
	rt, _ := newTestRuntime(t, ex, "windows")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	findings, err := p.Diagnose(ctx, rt, domain.Detection{Provider: "cpp"})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if findings != nil {
		t.Errorf("findings = %+v, want nil on cancellation", findings)
	}
}
