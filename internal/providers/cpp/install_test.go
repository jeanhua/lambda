package cpp

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
	"github.com/jeanhua/lambda/internal/planner"
)

func expectedWingetArgs(id string) []string {
	if id == vsBuildToolsID {
		return []string{
			"install",
			"--id", id,
			"-e",
			"--accept-package-agreements",
			"--accept-source-agreements",
			"--override", vsBuildToolsOverride,
		}
	}
	return []string{
		"install",
		"--id", id,
		"-e",
		"--accept-package-agreements",
		"--accept-source-agreements",
	}
}

func assertManualAction(t *testing.T, plan *planner.Plan, wantCommands []string) {
	t.Helper()
	_, err := plan.Apply(context.Background(), planner.NopReporter{})
	if err == nil {
		t.Fatal("manual plan Apply returned nil error")
	}
	var manual planner.ErrManualAction
	if !errors.As(err, &manual) {
		t.Fatalf("Apply error = %T %v, want planner.ErrManualAction", err, err)
	}
	if len(wantCommands) > 0 && !reflect.DeepEqual(manual.Commands, wantCommands) {
		t.Errorf("ErrManualAction.Commands = %v, want %v", manual.Commands, wantCommands)
	}
}

func TestPlanInstallRejectsCustomInstallRoot(t *testing.T) {
	rt, _ := newTestRuntime(t, newFakeExecutor(), "windows")
	if _, err := NewWithGOOS("windows").PlanInstall(context.Background(), rt, domain.InstallRequest{Version: "recommended", InstallRoot: t.TempDir()}); err == nil || !strings.Contains(err.Error(), "不支持自定义安装目录") {
		t.Fatalf("expected unsupported custom root error, got %v", err)
	}
}

func TestPlanInstallUnknownChoice(t *testing.T) {
	ex := newFakeExecutor()
	p := NewWithGOOS("windows")
	rt, _ := newTestRuntime(t, ex, "windows")
	plan, err := p.PlanInstall(context.Background(), rt, domain.InstallRequest{Version: "bogus"})
	if plan != nil {
		t.Fatalf("plan = %+v, want nil", plan)
	}
	if err == nil {
		t.Fatal("expected error for unknown choice")
	}
	for _, want := range []string{"bogus", "recommended", "msvc", "gcc"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q should mention %q", err, want)
		}
	}
	if len(ex.callsCopy()) != 0 || len(ex.lookupsCopy()) != 0 {
		t.Error("unknown choice must not probe anything")
	}
}

func TestPlanInstallWindowsWingetRecommended(t *testing.T) {
	ex := newFakeExecutor()
	ex.onPath("winget", filepath.Join(t.TempDir(), "winget.exe"))
	p := NewWithGOOS("windows")
	rt, fixed := newTestRuntime(t, ex, "windows")

	plan, err := p.PlanInstall(context.Background(), rt, domain.InstallRequest{Version: "LATEST"})
	if err != nil {
		t.Fatalf("PlanInstall: %v", err)
	}
	if plan.Provider != "cpp" || plan.Operation != "install" {
		t.Errorf("provider/operation = %q / %q", plan.Provider, plan.Operation)
	}
	if plan.Manual || !plan.RequiresElevation || plan.Destructive {
		t.Errorf("flags manual=%v elevation=%v destructive=%v", plan.Manual, plan.RequiresElevation, plan.Destructive)
	}
	if plan.Target != nil {
		t.Errorf("Target = %+v, want nil", plan.Target)
	}
	if !plan.CreatedAt.Equal(fixed) {
		t.Errorf("CreatedAt = %v, want %v", plan.CreatedAt, fixed)
	}
	if !strings.Contains(plan.Title, "推荐") || plan.Title == "" {
		t.Errorf("Title = %q", plan.Title)
	}
	if plan.Summary == "" {
		t.Error("Summary is empty")
	}
	if len(plan.Steps) != 3 {
		t.Fatalf("steps = %+v, want 3", plan.Steps)
	}
	wantIDs := []string{vsBuildToolsID, "Kitware.CMake", "Ninja-build.Ninja"}
	for i, want := range wantIDs {
		if plan.Steps[i].Target != want {
			t.Errorf("steps[%d].Target = %q, want %q", i, plan.Steps[i].Target, want)
		}
		if plan.Steps[i].Kind != "install" {
			t.Errorf("steps[%d].Kind = %q", i, plan.Steps[i].Kind)
		}
	}
	if !strings.Contains(plan.Steps[0].Description, "--override") || !strings.Contains(plan.Steps[0].Description, vsBuildToolsOverride) {
		t.Errorf("Build Tools step description = %q", plan.Steps[0].Description)
	}
	warnings := strings.Join(plan.Warnings, " ")
	for _, want := range []string{"UAC", "重启", "数 GB"} {
		if !strings.Contains(warnings, want) {
			t.Errorf("warnings %q missing %q", warnings, want)
		}
	}

	deadlineSeen := true
	ex.setRunFunc(func(ctx context.Context, req core.ExecRequest) (core.ExecResult, error) {
		if _, ok := ctx.Deadline(); !ok {
			deadlineSeen = false
		}
		if req.Command != "winget" {
			return core.ExecResult{ExitCode: 1}, errors.New("unexpected command " + req.Command)
		}
		return core.ExecResult{Stdout: "Successfully installed"}, nil
	})

	var progresses []int
	var lastMessage string
	res, err := plan.Apply(context.Background(), planner.FuncReporter{
		OnProgress: func(percent int, msg string) {
			progresses = append(progresses, percent)
			lastMessage = msg
		},
	})
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if !deadlineSeen {
		t.Error("Apply must derive a timeout context for winget")
	}
	if !strings.Contains(res.Message, "重启终端") {
		t.Errorf("result message = %q, want restart-terminal hint", res.Message)
	}
	if res.Outputs["包管理器"] != "winget" {
		t.Errorf("Outputs = %v", res.Outputs)
	}
	if len(progresses) == 0 || progresses[len(progresses)-1] != 100 {
		t.Errorf("progress = %v, want final 100", progresses)
	}
	if !strings.Contains(lastMessage, "重启终端") {
		t.Errorf("final progress message = %q", lastMessage)
	}

	calls := ex.callsCopy()
	if len(calls) != 3 {
		t.Fatalf("winget calls = %+v, want 3", calls)
	}
	for i, wantID := range wantIDs {
		call := calls[i]
		if call.Command != "winget" {
			t.Errorf("call[%d].Command = %q", i, call.Command)
		}
		if want := expectedWingetArgs(wantID); !reflect.DeepEqual(call.Args, want) {
			t.Errorf("call[%d].Args = %v, want %v", i, call.Args, want)
		}
		if call.Timeout != managerCommandTimeout {
			t.Errorf("call[%d].Timeout = %v, want %v", i, call.Timeout, managerCommandTimeout)
		}
		if call.Env != nil || call.Dir != "" {
			t.Errorf("call[%d] must leave Env/Dir nil/empty", i)
		}
	}
	verifyLookups := 0
	for _, lookup := range ex.lookupsCopy() {
		if lookup == "winget" {
			verifyLookups++
		}
	}
	if verifyLookups < 2 {
		t.Errorf("winget LookPath count = %d, want at least plan+verify = 2", verifyLookups)
	}
}

func TestPlanInstallWindowsWingetChoices(t *testing.T) {
	cases := []struct {
		choice   string
		wantIDs  []string
		buildJob bool
	}{
		{choice: "msvc", wantIDs: []string{vsBuildToolsID}, buildJob: true},
		{choice: "llvm", wantIDs: []string{"LLVM.LLVM"}},
		{choice: "cmake", wantIDs: []string{"Kitware.CMake"}},
		{choice: "ninja", wantIDs: []string{"Ninja-build.Ninja"}},
	}
	for _, tc := range cases {
		t.Run(tc.choice, func(t *testing.T) {
			ex := newFakeExecutor()
			ex.onPath("winget", filepath.Join(t.TempDir(), "winget.exe"))
			p := NewWithGOOS("windows")
			rt, fixed := newTestRuntime(t, ex, "windows")
			plan, err := p.PlanInstall(context.Background(), rt, domain.InstallRequest{Version: tc.choice})
			if err != nil {
				t.Fatalf("PlanInstall: %v", err)
			}
			if plan.Manual || !plan.RequiresElevation || plan.Target != nil {
				t.Errorf("manual=%v elevation=%v target=%v", plan.Manual, plan.RequiresElevation, plan.Target)
			}
			if !plan.CreatedAt.Equal(fixed) {
				t.Errorf("CreatedAt = %v", plan.CreatedAt)
			}
			if len(plan.Steps) != len(tc.wantIDs) {
				t.Fatalf("steps = %+v", plan.Steps)
			}
			for i, id := range tc.wantIDs {
				if plan.Steps[i].Target != id {
					t.Errorf("steps[%d].Target = %q, want %q", i, plan.Steps[i].Target, id)
				}
			}
			hasBuildJob := strings.Contains(strings.Join(plan.Warnings, " "), "数 GB")
			if hasBuildJob != tc.buildJob {
				t.Errorf("build tools warning present = %v, want %v", hasBuildJob, tc.buildJob)
			}
			if len(plan.Summary) == 0 || len(plan.Title) == 0 {
				t.Error("title/summary must be non-empty")
			}
		})
	}
}

func TestPlanInstallWindowsWingetFailures(t *testing.T) {
	newPlan := func(t *testing.T) (*Provider, *fakeExecutor, *core.Runtime, *planner.Plan) {
		t.Helper()
		ex := newFakeExecutor()
		ex.onPath("winget", filepath.Join(t.TempDir(), "winget.exe"))
		p := NewWithGOOS("windows")
		rt, _ := newTestRuntime(t, ex, "windows")
		plan, err := p.PlanInstall(context.Background(), rt, domain.InstallRequest{Version: "recommended"})
		if err != nil {
			t.Fatalf("PlanInstall: %v", err)
		}
		return p, ex, rt, plan
	}

	t.Run("stderr included and stops on failure", func(t *testing.T) {
		_, ex, _, plan := newPlan(t)
		ex.setRunFunc(func(ctx context.Context, req core.ExecRequest) (core.ExecResult, error) {
			if strings.Contains(strings.Join(req.Args, " "), "Kitware.CMake") {
				return core.ExecResult{ExitCode: 1, Stdout: "some stdout", Stderr: "cmake install failed: details"}, errors.New("exit status 1")
			}
			return core.ExecResult{Stdout: "ok"}, nil
		})
		_, err := plan.Apply(context.Background(), planner.NopReporter{})
		if err == nil {
			t.Fatal("expected Apply error")
		}
		for _, want := range []string{"CMake", "失败", "cmake install failed: details"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("error %q should contain %q", err, want)
			}
		}
		if got := len(ex.callsCopy()); got != 2 {
			t.Errorf("calls after failure = %d, want 2 (third must not run)", got)
		}
	})

	t.Run("exit code 3010 mentions reboot", func(t *testing.T) {
		_, ex, _, plan := newPlan(t)
		ex.setRunFunc(func(ctx context.Context, req core.ExecRequest) (core.ExecResult, error) {
			return core.ExecResult{ExitCode: 3010, Stderr: "reboot pending"}, errors.New("exit status 3010")
		})
		_, err := plan.Apply(context.Background(), planner.NopReporter{})
		if err == nil {
			t.Fatal("expected Apply error for exit code 3010")
		}
		for _, want := range []string{"3010", "重启", "reboot pending"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("error %q should contain %q", err, want)
			}
		}
	})

	t.Run("non-zero without error still fails", func(t *testing.T) {
		_, ex, _, plan := newPlan(t)
		ex.setRunFunc(func(ctx context.Context, req core.ExecRequest) (core.ExecResult, error) {
			return core.ExecResult{ExitCode: 5, Stderr: "access denied"}, nil
		})
		_, err := plan.Apply(context.Background(), planner.NopReporter{})
		if err == nil || !strings.Contains(err.Error(), "access denied") {
			t.Fatalf("err = %v, want stderr detail", err)
		}
	})

	t.Run("canceled context before Apply", func(t *testing.T) {
		_, ex, _, plan := newPlan(t)
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		_, err := plan.Apply(ctx, planner.NopReporter{})
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want context.Canceled", err)
		}
		if got := len(ex.callsCopy()); got != 0 {
			t.Errorf("calls = %d, want 0", got)
		}
	})
}

func TestPlanInstallWindowsGCCManual(t *testing.T) {
	ex := newFakeExecutor()
	ex.onPath("winget", filepath.Join(t.TempDir(), "winget.exe"))
	p := NewWithGOOS("windows")
	rt, fixed := newTestRuntime(t, ex, "windows")
	plan, err := p.PlanInstall(context.Background(), rt, domain.InstallRequest{Version: "GCC"})
	if err != nil {
		t.Fatalf("PlanInstall: %v", err)
	}
	if !plan.Manual || plan.Operation != "install" || plan.RequiresElevation {
		t.Errorf("manual=%v op=%q elevation=%v", plan.Manual, plan.Operation, plan.RequiresElevation)
	}
	if !plan.CreatedAt.Equal(fixed) {
		t.Errorf("CreatedAt = %v", plan.CreatedAt)
	}
	wantCommands := []string{
		"winget install --id MSYS2.MSYS2 -e --accept-package-agreements --accept-source-agreements",
		`C:\msys64\usr\bin\pacman.exe -S --needed mingw-w64-ucrt-x86_64-gcc`,
	}
	if !reflect.DeepEqual(plan.Commands, wantCommands) {
		t.Errorf("Commands = %v, want %v", plan.Commands, wantCommands)
	}
	if len(plan.Steps) != len(wantCommands) {
		t.Errorf("steps = %+v, want one per command", plan.Steps)
	}
	if !strings.Contains(plan.Title, "GCC") || len(plan.Warnings) == 0 {
		t.Errorf("title=%q warnings=%v", plan.Title, plan.Warnings)
	}
	if len(ex.callsCopy()) != 0 {
		t.Error("planning must not execute commands")
	}
	assertManualAction(t, plan, wantCommands)
}

func TestPlanInstallWindowsMissingWinget(t *testing.T) {
	cases := []struct {
		choice     string
		wantSubstr []string
	}{
		{choice: "recommended", wantSubstr: []string{"Visual Studio Build Tools", "CMake", "Ninja"}},
		{choice: "msvc", wantSubstr: []string{"Visual Studio Build Tools"}},
		{choice: "llvm", wantSubstr: []string{"LLVM"}},
		{choice: "cmake", wantSubstr: []string{"CMake"}},
		{choice: "ninja", wantSubstr: []string{"Ninja"}},
		{choice: "gcc", wantSubstr: []string{"MSYS2", "mingw-w64-ucrt-x86_64-gcc"}},
	}
	for _, tc := range cases {
		t.Run(tc.choice, func(t *testing.T) {
			ex := newFakeExecutor()
			p := NewWithGOOS("windows")
			rt, fixed := newTestRuntime(t, ex, "windows")
			plan, err := p.PlanInstall(context.Background(), rt, domain.InstallRequest{Version: tc.choice})
			if err != nil {
				t.Fatalf("PlanInstall: %v", err)
			}
			if !plan.Manual || plan.Operation != "install" {
				t.Errorf("manual=%v op=%q", plan.Manual, plan.Operation)
			}
			if !plan.CreatedAt.Equal(fixed) {
				t.Errorf("CreatedAt = %v", plan.CreatedAt)
			}
			if len(plan.Commands) == 0 || !strings.Contains(plan.Commands[0], "aka.ms/getwinget") {
				t.Errorf("Commands = %v, want winget install guidance first", plan.Commands)
			}
			joined := strings.Join(plan.Commands, "\n")
			for _, want := range tc.wantSubstr {
				if !strings.Contains(joined, want) {
					t.Errorf("commands %q missing %q", joined, want)
				}
			}
			if !strings.Contains(plan.Summary, "未检测到 winget") {
				t.Errorf("Summary = %q", plan.Summary)
			}
			if len(plan.Steps) != len(plan.Commands) {
				t.Errorf("steps = %d, commands = %d", len(plan.Steps), len(plan.Commands))
			}
			if len(ex.callsCopy()) != 0 {
				t.Error("manual plan must not run commands")
			}
			assertManualAction(t, plan, plan.Commands)
		})
	}
}

func TestPlanInstallLinuxManual(t *testing.T) {
	cases := []struct {
		name        string
		goos        string
		useNew      bool
		paths       map[string]string
		version     string
		wantCmds    []string
		wantTitle   string
		wantSummary string
	}{
		{
			name:      "apt recommended",
			goos:      "linux",
			paths:     map[string]string{"apt-get": "/usr/bin/apt-get"},
			version:   "recommended",
			wantCmds:  []string{"sudo apt-get update", "sudo apt-get install -y build-essential cmake ninja-build clang"},
			wantTitle: "apt-get",
		},
		{
			name:      "apt cmake",
			goos:      "linux",
			paths:     map[string]string{"apt-get": "/usr/bin/apt-get"},
			version:   "cmake",
			wantCmds:  []string{"sudo apt-get update", "sudo apt-get install -y cmake"},
			wantTitle: "CMake",
		},
		{
			name:      "apt gcc",
			goos:      "linux",
			paths:     map[string]string{"apt-get": "/usr/bin/apt-get"},
			version:   "gcc",
			wantCmds:  []string{"sudo apt-get update", "sudo apt-get install -y build-essential"},
			wantTitle: "GCC",
		},
		{
			name:      "dnf recommended",
			goos:      "linux",
			paths:     map[string]string{"dnf": "/usr/bin/dnf"},
			version:   "",
			wantCmds:  []string{"sudo dnf install -y gcc gcc-c++ cmake ninja-build clang"},
			wantTitle: "dnf",
		},
		{
			name:      "dnf ninja",
			goos:      "linux",
			paths:     map[string]string{"dnf": "/usr/bin/dnf"},
			version:   "ninja",
			wantCmds:  []string{"sudo dnf install -y ninja-build"},
			wantTitle: "Ninja",
		},
		{
			name:      "pacman recommended",
			goos:      "linux",
			paths:     map[string]string{"pacman": "/usr/bin/pacman"},
			version:   "recommended",
			wantCmds:  []string{"sudo pacman -S --needed base-devel cmake ninja clang"},
			wantTitle: "pacman",
		},
		{
			name:      "pacman llvm",
			goos:      "linux",
			paths:     map[string]string{"pacman": "/usr/bin/pacman"},
			version:   "llvm",
			wantCmds:  []string{"sudo pacman -S --needed clang"},
			wantTitle: "LLVM",
		},
		{
			name:        "no package manager",
			goos:        "linux",
			version:     "recommended",
			wantTitle:   "手动安装",
			wantSummary: "未检测到",
		},
		{
			name:      "unknown os",
			goos:      "plan9",
			paths:     map[string]string{},
			version:   "cmake",
			wantTitle: "CMake",
		},
		{
			name:      "rt.GOOS injection via New",
			goos:      "linux",
			useNew:    true,
			paths:     map[string]string{"apt-get": "/usr/bin/apt-get"},
			version:   "ninja",
			wantCmds:  []string{"sudo apt-get update", "sudo apt-get install -y ninja-build"},
			wantTitle: "Ninja",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ex := newFakeExecutor()
			for name, path := range tc.paths {
				ex.onPath(name, path)
			}
			var p *Provider
			if tc.useNew {
				raw := New()
				var ok bool
				p, ok = raw.(*Provider)
				if !ok {
					t.Fatalf("New returned %T", raw)
				}
			} else {
				p = NewWithGOOS(tc.goos)
			}
			rt, fixed := newTestRuntime(t, ex, tc.goos)
			plan, err := p.PlanInstall(context.Background(), rt, domain.InstallRequest{Version: tc.version})
			if err != nil {
				t.Fatalf("PlanInstall: %v", err)
			}
			if !plan.Manual || plan.Operation != "install" || plan.RequiresElevation {
				t.Errorf("manual=%v op=%q elevation=%v", plan.Manual, plan.Operation, plan.RequiresElevation)
			}
			if !plan.CreatedAt.Equal(fixed) {
				t.Errorf("CreatedAt = %v", plan.CreatedAt)
			}
			if !strings.Contains(plan.Title, tc.wantTitle) {
				t.Errorf("Title = %q, want substring %q", plan.Title, tc.wantTitle)
			}
			if tc.wantCmds != nil && !reflect.DeepEqual(plan.Commands, tc.wantCmds) {
				t.Errorf("Commands = %v, want %v", plan.Commands, tc.wantCmds)
			}
			if tc.name == "no package manager" || tc.name == "unknown os" {
				if len(plan.Commands) < 2 {
					t.Errorf("generic commands = %v", plan.Commands)
				}
				if !strings.Contains(plan.Summary, "sudo") && !strings.Contains(plan.Summary, "未检测到") {
					t.Errorf("Summary = %q", plan.Summary)
				}
			}
			if tc.wantSummary != "" && !strings.Contains(plan.Summary, tc.wantSummary) {
				t.Errorf("Summary = %q, want %q", plan.Summary, tc.wantSummary)
			}
			if len(plan.Steps) != len(plan.Commands) {
				t.Errorf("steps = %d, commands = %d", len(plan.Steps), len(plan.Commands))
			}
			if len(ex.callsCopy()) != 0 {
				t.Errorf("manual plan executed commands: %+v", ex.callsCopy())
			}
			assertManualAction(t, plan, plan.Commands)
		})
	}

	t.Run("msvc unsupported on linux", func(t *testing.T) {
		ex := newFakeExecutor()
		ex.onPath("apt-get", "/usr/bin/apt-get")
		p := NewWithGOOS("linux")
		rt, _ := newTestRuntime(t, ex, "linux")
		plan, err := p.PlanInstall(context.Background(), rt, domain.InstallRequest{Version: "msvc"})
		if plan != nil || err == nil {
			t.Fatalf("plan=%v err=%v, want unsupported error", plan, err)
		}
		if !strings.Contains(err.Error(), "MSVC") || !strings.Contains(err.Error(), "Windows") {
			t.Errorf("err = %v", err)
		}
	})
}

func TestPlanInstallDarwinManualNoBrew(t *testing.T) {
	ex := newFakeExecutor()
	p := NewWithGOOS("darwin")
	rt, fixed := newTestRuntime(t, ex, "darwin")
	plan, err := p.PlanInstall(context.Background(), rt, domain.InstallRequest{Version: "recommended"})
	if err != nil {
		t.Fatalf("PlanInstall: %v", err)
	}
	if !plan.Manual || plan.Operation != "install" {
		t.Errorf("manual=%v operation=%q", plan.Manual, plan.Operation)
	}
	if !plan.CreatedAt.Equal(fixed) {
		t.Errorf("CreatedAt = %v", plan.CreatedAt)
	}
	if len(plan.Commands) < 3 {
		t.Fatalf("Commands = %v", plan.Commands)
	}
	if plan.Commands[0] != "xcode-select --install" {
		t.Errorf("commands[0] = %q", plan.Commands[0])
	}
	if !strings.Contains(plan.Commands[1], "Homebrew/install") {
		t.Errorf("commands[1] = %q", plan.Commands[1])
	}
	if plan.Commands[2] != "brew install --formula cmake ninja llvm" {
		t.Errorf("commands[2] = %q", plan.Commands[2])
	}
	if !strings.Contains(plan.Summary, "Homebrew") || len(plan.Warnings) == 0 {
		t.Errorf("summary=%q warnings=%v", plan.Summary, plan.Warnings)
	}
	if len(plan.Steps) != len(plan.Commands) {
		t.Errorf("steps = %d, commands = %d", len(plan.Steps), len(plan.Commands))
	}
	assertManualAction(t, plan, plan.Commands)
}

func TestPlanInstallDarwinBrew(t *testing.T) {
	newDarwin := func(t *testing.T) (*Provider, *fakeExecutor, *core.Runtime, time.Time) {
		t.Helper()
		ex := newFakeExecutor()
		ex.onPath("brew", "/opt/homebrew/bin/brew")
		p := NewWithGOOS("darwin")
		rt, fixed := newTestRuntime(t, ex, "darwin")
		return p, ex, rt, fixed
	}

	t.Run("recommended plan and apply", func(t *testing.T) {
		p, ex, rt, fixed := newDarwin(t)
		plan, err := p.PlanInstall(context.Background(), rt, domain.InstallRequest{Version: "latest"})
		if err != nil {
			t.Fatalf("PlanInstall: %v", err)
		}
		if plan.Manual || plan.RequiresElevation || plan.Operation != "install" {
			t.Errorf("manual=%v elevation=%v op=%q", plan.Manual, plan.RequiresElevation, plan.Operation)
		}
		if !plan.CreatedAt.Equal(fixed) {
			t.Errorf("CreatedAt = %v", plan.CreatedAt)
		}
		if !strings.Contains(plan.Title, "Homebrew") {
			t.Errorf("Title = %q", plan.Title)
		}
		if len(plan.Steps) != 3 {
			t.Fatalf("steps = %+v", plan.Steps)
		}
		wantTargets := []string{"cmake", "ninja", "llvm"}
		for i, want := range wantTargets {
			if plan.Steps[i].Target != want {
				t.Errorf("steps[%d].Target = %q, want %q", i, plan.Steps[i].Target, want)
			}
		}
		if !strings.Contains(strings.Join(plan.Warnings, " "), "keg-only") {
			t.Errorf("warnings = %v, want llvm keg-only hint", plan.Warnings)
		}

		deadlineSeen := true
		ex.setRunFunc(func(ctx context.Context, req core.ExecRequest) (core.ExecResult, error) {
			if _, ok := ctx.Deadline(); !ok {
				deadlineSeen = false
			}
			return core.ExecResult{Stdout: "installed"}, nil
		})
		var progresses []int
		res, err := plan.Apply(context.Background(), planner.FuncReporter{
			OnProgress: func(percent int, msg string) { progresses = append(progresses, percent) },
		})
		if err != nil {
			t.Fatalf("Apply: %v", err)
		}
		if !deadlineSeen {
			t.Error("brew Apply must derive a timeout context")
		}
		if !strings.Contains(res.Message, "重启终端") {
			t.Errorf("Message = %q", res.Message)
		}
		if res.Outputs["包管理器"] != "Homebrew" {
			t.Errorf("Outputs = %v", res.Outputs)
		}
		if len(progresses) == 0 || progresses[len(progresses)-1] != 100 {
			t.Errorf("progresses = %v", progresses)
		}
		calls := ex.callsCopy()
		if len(calls) != 3 {
			t.Fatalf("calls = %+v", calls)
		}
		for i, formula := range wantTargets {
			call := calls[i]
			if call.Command != "brew" {
				t.Errorf("call[%d].Command = %q", i, call.Command)
			}
			if want := []string{"install", "--formula", formula}; !reflect.DeepEqual(call.Args, want) {
				t.Errorf("call[%d].Args = %v, want %v", i, call.Args, want)
			}
			if call.Timeout != managerCommandTimeout {
				t.Errorf("call[%d].Timeout = %v", i, call.Timeout)
			}
			if call.Env != nil || call.Dir != "" {
				t.Errorf("call[%d] must leave Env/Dir nil/empty", i)
			}
		}
	})

	t.Run("choice formulas", func(t *testing.T) {
		cases := map[string]string{
			"llvm":  "llvm",
			"cmake": "cmake",
			"ninja": "ninja",
			"gcc":   "gcc",
		}
		for choice, formula := range cases {
			p, _, rt, _ := newDarwin(t)
			plan, err := p.PlanInstall(context.Background(), rt, domain.InstallRequest{Version: choice})
			if err != nil {
				t.Fatalf("%s PlanInstall: %v", choice, err)
			}
			if len(plan.Steps) != 1 || plan.Steps[0].Target != formula {
				t.Errorf("%s steps = %+v, want formula %q", choice, plan.Steps, formula)
			}
			if choice == "gcc" && !strings.Contains(strings.Join(plan.Warnings, " "), "gcc-") {
				t.Errorf("gcc warnings = %v", plan.Warnings)
			}
		}
	})

	t.Run("brew failure", func(t *testing.T) {
		p, ex, rt, _ := newDarwin(t)
		plan, err := p.PlanInstall(context.Background(), rt, domain.InstallRequest{Version: "recommended"})
		if err != nil {
			t.Fatalf("PlanInstall: %v", err)
		}
		ex.setRunFunc(func(ctx context.Context, req core.ExecRequest) (core.ExecResult, error) {
			if strings.HasSuffix(strings.Join(req.Args, " "), "ninja") {
				return core.ExecResult{ExitCode: 1, Stderr: "ninja bottle unavailable"}, errors.New("exit status 1")
			}
			return core.ExecResult{Stdout: "ok"}, nil
		})
		_, err = plan.Apply(context.Background(), planner.NopReporter{})
		if err == nil {
			t.Fatal("expected Apply error")
		}
		for _, want := range []string{"brew 安装 ninja", "失败", "ninja bottle unavailable"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("error %q missing %q", err, want)
			}
		}
		if got := len(ex.callsCopy()); got != 2 {
			t.Errorf("calls = %d, want 2", got)
		}
	})

	t.Run("msvc unsupported on macOS", func(t *testing.T) {
		p, ex, rt, _ := newDarwin(t)
		plan, err := p.PlanInstall(context.Background(), rt, domain.InstallRequest{Version: "msvc"})
		if plan != nil || err == nil {
			t.Fatalf("plan=%v err=%v", plan, err)
		}
		if !strings.Contains(err.Error(), "MSVC") || !strings.Contains(err.Error(), "macOS") {
			t.Errorf("err = %v", err)
		}
		if len(ex.callsCopy()) != 0 {
			t.Error("unsupported request must not run commands")
		}
	})
}

func TestPlanUpgrade(t *testing.T) {
	t.Run("windows winget", func(t *testing.T) {
		ex := newFakeExecutor()
		ex.onPath("winget", filepath.Join(t.TempDir(), "winget.exe"))
		p := NewWithGOOS("windows")
		rt, fixed := newTestRuntime(t, ex, "windows")
		plan, err := p.PlanUpgrade(context.Background(), rt, domain.Installation{Provider: "cpp", Name: "GCC"})
		if err != nil {
			t.Fatalf("PlanUpgrade: %v", err)
		}
		if !plan.Manual || plan.Operation != "upgrade" || plan.Destructive {
			t.Errorf("manual=%v op=%q destructive=%v", plan.Manual, plan.Operation, plan.Destructive)
		}
		if plan.Title != "升级 GCC" {
			t.Errorf("Title = %q", plan.Title)
		}
		if !plan.CreatedAt.Equal(fixed) {
			t.Errorf("CreatedAt = %v", plan.CreatedAt)
		}
		if len(plan.Commands) != 5 {
			t.Fatalf("Commands = %v", plan.Commands)
		}
		joined := strings.Join(plan.Commands, "\n")
		for _, want := range []string{
			"winget upgrade --id " + vsBuildToolsID,
			"winget upgrade --id LLVM.LLVM",
			"winget upgrade --id Kitware.CMake",
			"winget upgrade --id Ninja-build.Ninja",
			"winget upgrade --id MSYS2.MSYS2",
		} {
			if !strings.Contains(joined, want) {
				t.Errorf("upgrade commands missing %q:\n%s", want, joined)
			}
		}
		if !strings.Contains(plan.Summary, "系统") {
			t.Errorf("Summary = %q, want system-managed note", plan.Summary)
		}
		if len(plan.Steps) != len(plan.Commands) {
			t.Errorf("steps = %d", len(plan.Steps))
		}
		assertManualAction(t, plan, plan.Commands)
		if len(ex.callsCopy()) != 0 {
			t.Error("upgrade planning must not run commands")
		}
	})

	t.Run("windows without winget", func(t *testing.T) {
		ex := newFakeExecutor()
		p := NewWithGOOS("windows")
		rt, _ := newTestRuntime(t, ex, "windows")
		plan, err := p.PlanUpgrade(context.Background(), rt, domain.Installation{Name: "MSVC Build Tools"})
		if err != nil {
			t.Fatalf("PlanUpgrade: %v", err)
		}
		if len(plan.Commands) < 2 || !strings.Contains(plan.Commands[0], "aka.ms/getwinget") {
			t.Errorf("Commands = %v, want winget guidance first", plan.Commands)
		}
		if !strings.Contains(strings.Join(plan.Commands, "\n"), "winget upgrade --id "+vsBuildToolsID) {
			t.Errorf("Commands = %v, want winget upgrade commands", plan.Commands)
		}
		if plan.Title != "升级 MSVC Build Tools" {
			t.Errorf("Title = %q", plan.Title)
		}
		assertManualAction(t, plan, plan.Commands)
	})

	t.Run("darwin with brew", func(t *testing.T) {
		ex := newFakeExecutor()
		ex.onPath("brew", "/opt/homebrew/bin/brew")
		p := NewWithGOOS("darwin")
		rt, _ := newTestRuntime(t, ex, "darwin")
		plan, err := p.PlanUpgrade(context.Background(), rt, domain.Installation{Name: "Clang"})
		if err != nil {
			t.Fatalf("PlanUpgrade: %v", err)
		}
		if !reflect.DeepEqual(plan.Commands, []string{"brew update", "brew upgrade"}) {
			t.Errorf("Commands = %v", plan.Commands)
		}
		if plan.Operation != "upgrade" || !plan.Manual {
			t.Errorf("op=%q manual=%v", plan.Operation, plan.Manual)
		}
		assertManualAction(t, plan, plan.Commands)
	})

	t.Run("darwin without brew", func(t *testing.T) {
		ex := newFakeExecutor()
		p := NewWithGOOS("darwin")
		rt, _ := newTestRuntime(t, ex, "darwin")
		plan, err := p.PlanUpgrade(context.Background(), rt, domain.Installation{})
		if err != nil {
			t.Fatalf("PlanUpgrade: %v", err)
		}
		if !strings.Contains(plan.Commands[0], "Homebrew") {
			t.Errorf("Commands = %v, want Homebrew guidance", plan.Commands)
		}
		if !strings.Contains(strings.Join(plan.Commands, "\n"), "brew upgrade") {
			t.Errorf("Commands = %v", plan.Commands)
		}
		if plan.Title != "升级 C / C++ 工具链" {
			t.Errorf("Title = %q", plan.Title)
		}
		assertManualAction(t, plan, plan.Commands)
	})

	linuxCases := []struct {
		name     string
		paths    []string
		wantCmds []string
	}{
		{
			name:     "apt",
			paths:    []string{"apt-get"},
			wantCmds: []string{"sudo apt-get update", "sudo apt-get upgrade -y", "sudo apt-get install --only-upgrade -y build-essential cmake ninja-build clang"},
		},
		{
			name:     "dnf",
			paths:    []string{"dnf"},
			wantCmds: []string{"sudo dnf upgrade -y gcc gcc-c++ cmake ninja-build clang"},
		},
		{
			name:     "pacman",
			paths:    []string{"pacman"},
			wantCmds: []string{"sudo pacman -Syu"},
		},
	}
	for _, tc := range linuxCases {
		t.Run("linux "+tc.name, func(t *testing.T) {
			ex := newFakeExecutor()
			for _, name := range tc.paths {
				ex.onPath(name, "/usr/bin/"+name)
			}
			p := NewWithGOOS("linux")
			rt, _ := newTestRuntime(t, ex, "linux")
			plan, err := p.PlanUpgrade(context.Background(), rt, domain.Installation{Name: "GCC"})
			if err != nil {
				t.Fatalf("PlanUpgrade: %v", err)
			}
			if !reflect.DeepEqual(plan.Commands, tc.wantCmds) {
				t.Errorf("Commands = %v, want %v", plan.Commands, tc.wantCmds)
			}
			if !plan.Manual || plan.Operation != "upgrade" {
				t.Errorf("manual=%v op=%q", plan.Manual, plan.Operation)
			}
			if !strings.Contains(plan.Summary, "系统") {
				t.Errorf("Summary = %q", plan.Summary)
			}
			assertManualAction(t, plan, plan.Commands)
		})
	}

	t.Run("linux without package manager", func(t *testing.T) {
		ex := newFakeExecutor()
		p := NewWithGOOS("linux")
		rt, _ := newTestRuntime(t, ex, "linux")
		plan, err := p.PlanUpgrade(context.Background(), rt, domain.Installation{})
		if err != nil {
			t.Fatalf("PlanUpgrade: %v", err)
		}
		if len(plan.Commands) != 4 {
			t.Errorf("Commands = %v", plan.Commands)
		}
		joined := strings.Join(plan.Commands, "\n")
		for _, want := range []string{"apt-get", "dnf", "pacman"} {
			if !strings.Contains(joined, want) {
				t.Errorf("generic upgrade commands missing %q", want)
			}
		}
		assertManualAction(t, plan, plan.Commands)
	})
}

func TestPlanUninstallManual(t *testing.T) {
	t.Run("windows winget families", func(t *testing.T) {
		ex := newFakeExecutor()
		ex.onPath("winget", filepath.Join(t.TempDir(), "winget.exe"))
		p := NewWithGOOS("windows")
		rt, fixed := newTestRuntime(t, ex, "windows")
		cases := []struct {
			name       string
			inst       domain.Installation
			wantCmds   []string
			wantTitle  string
			wantDetail string
		}{
			{
				name: "gcc",
				inst: domain.Installation{Provider: "cpp", Name: "GCC", Executable: "/usr/bin/gcc", Details: map[string]string{"family": "gcc"}},
				wantCmds: []string{
					`C:\msys64\usr\bin\pacman.exe -R mingw-w64-ucrt-x86_64-gcc`,
					"winget uninstall --id MSYS2.MSYS2 -e --accept-source-agreements",
				},
				wantTitle:  "手动卸载 GCC",
				wantDetail: "winget uninstall --id MSYS2.MSYS2",
			},
			{
				name:       "msvc",
				inst:       domain.Installation{Provider: "cpp", Name: "MSVC Build Tools", Source: "msvc"},
				wantTitle:  "手动卸载 MSVC Build Tools",
				wantDetail: "winget uninstall --id " + vsBuildToolsID,
			},
			{
				name:       "clang",
				inst:       domain.Installation{Provider: "cpp", Name: "Clang", Executable: "clang.exe"},
				wantTitle:  "手动卸载 Clang",
				wantDetail: "winget uninstall --id LLVM.LLVM",
			},
			{
				name:       "unknown family",
				inst:       domain.Installation{Provider: "cpp", Name: "Custom Compiler", Executable: "custom.exe"},
				wantTitle:  "手动卸载 Custom Compiler",
				wantDetail: "winget uninstall --id " + vsBuildToolsID,
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				plan, err := p.PlanUninstall(context.Background(), rt, tc.inst)
				if err != nil {
					t.Fatalf("PlanUninstall: %v", err)
				}
				if !plan.Manual || !plan.Destructive || plan.Operation != "uninstall" {
					t.Errorf("manual=%v destructive=%v op=%q", plan.Manual, plan.Destructive, plan.Operation)
				}
				if plan.Title != tc.wantTitle {
					t.Errorf("Title = %q, want %q", plan.Title, tc.wantTitle)
				}
				if !plan.CreatedAt.Equal(fixed) {
					t.Errorf("CreatedAt = %v", plan.CreatedAt)
				}
				if len(plan.Warnings) == 0 {
					t.Error("warnings must not be empty")
				}
				if !strings.Contains(strings.Join(plan.Commands, "\n"), tc.wantDetail) {
					t.Errorf("Commands = %v, want %q", plan.Commands, tc.wantDetail)
				}
				if tc.wantCmds != nil && !reflect.DeepEqual(plan.Commands, tc.wantCmds) {
					t.Errorf("Commands = %v, want %v", plan.Commands, tc.wantCmds)
				}
				if len(plan.Steps) != len(plan.Commands) {
					t.Errorf("steps = %d, commands = %d", len(plan.Steps), len(plan.Commands))
				}
				assertManualAction(t, plan, plan.Commands)
				if len(ex.callsCopy()) != 0 {
					t.Error("uninstall planning must not execute commands")
				}
			})
		}
	})

	t.Run("windows without winget", func(t *testing.T) {
		ex := newFakeExecutor()
		p := NewWithGOOS("windows")
		rt, _ := newTestRuntime(t, ex, "windows")
		plan, err := p.PlanUninstall(context.Background(), rt, domain.Installation{Provider: "cpp", Name: "GCC"})
		if err != nil {
			t.Fatalf("PlanUninstall: %v", err)
		}
		if !strings.Contains(plan.Commands[0], "aka.ms/getwinget") {
			t.Errorf("Commands = %v, want winget guidance first", plan.Commands)
		}
		if !strings.Contains(strings.Join(plan.Commands, "\n"), "winget uninstall --id MSYS2.MSYS2") {
			t.Errorf("Commands = %v", plan.Commands)
		}
		assertManualAction(t, plan, plan.Commands)
	})

	t.Run("darwin", func(t *testing.T) {
		ex := newFakeExecutor()
		p := NewWithGOOS("darwin")
		rt, _ := newTestRuntime(t, ex, "darwin")
		plan, err := p.PlanUninstall(context.Background(), rt, domain.Installation{Provider: "cpp", Name: "GCC"})
		if err != nil {
			t.Fatalf("PlanUninstall: %v", err)
		}
		if !reflect.DeepEqual(plan.Commands, []string{"brew uninstall gcc"}) {
			t.Errorf("Commands = %v", plan.Commands)
		}
		if !plan.Destructive || !plan.Manual {
			t.Errorf("destructive=%v manual=%v", plan.Destructive, plan.Manual)
		}
		clangPlan, err := p.PlanUninstall(context.Background(), rt, domain.Installation{Provider: "cpp", Name: "Clang"})
		if err != nil {
			t.Fatalf("PlanUninstall clang: %v", err)
		}
		joined := strings.Join(clangPlan.Commands, "\n")
		if !strings.Contains(joined, "brew uninstall llvm") || !strings.Contains(joined, "Xcode") {
			t.Errorf("Commands = %v", clangPlan.Commands)
		}
		assertManualAction(t, plan, plan.Commands)
	})

	t.Run("linux package managers", func(t *testing.T) {
		cases := []struct {
			name     string
			pm       string
			family   string
			filename string
			want     []string
		}{
			{name: "apt gcc", pm: "apt-get", family: "gcc", want: []string{"sudo apt-get remove --purge -y build-essential gcc g++"}},
			{name: "apt clang", pm: "apt-get", family: "clang", want: []string{"sudo apt-get remove --purge -y clang llvm"}},
			{name: "dnf gcc", pm: "dnf", family: "gcc", want: []string{"sudo dnf remove -y gcc gcc-c++"}},
			{name: "pacman clang", pm: "pacman", family: "clang", want: []string{"sudo pacman -Rns clang"}},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				ex := newFakeExecutor()
				ex.onPath(tc.pm, "/usr/bin/"+tc.pm)
				p := NewWithGOOS("linux")
				rt, _ := newTestRuntime(t, ex, "linux")
				inst := domain.Installation{Provider: "cpp", Name: "Compiler", Details: map[string]string{"family": tc.family}}
				plan, err := p.PlanUninstall(context.Background(), rt, inst)
				if err != nil {
					t.Fatalf("PlanUninstall: %v", err)
				}
				if !reflect.DeepEqual(plan.Commands, tc.want) {
					t.Errorf("Commands = %v, want %v", plan.Commands, tc.want)
				}
				if !plan.Destructive || !plan.Manual || plan.Operation != "uninstall" {
					t.Errorf("destructive=%v manual=%v op=%q", plan.Destructive, plan.Manual, plan.Operation)
				}
				assertManualAction(t, plan, plan.Commands)
			})
		}

		ex := newFakeExecutor()
		p := NewWithGOOS("linux")
		rt, _ := newTestRuntime(t, ex, "linux")
		plan, err := p.PlanUninstall(context.Background(), rt, domain.Installation{Provider: "cpp", Name: "GCC"})
		if err != nil {
			t.Fatalf("PlanUninstall generic: %v", err)
		}
		if len(plan.Commands) != 4 {
			t.Errorf("Commands = %v", plan.Commands)
		}
		joined := strings.Join(plan.Commands, "\n")
		for _, want := range []string{"apt-get remove", "dnf remove", "pacman -Rns"} {
			if !strings.Contains(joined, want) {
				t.Errorf("generic uninstall commands missing %q:\n%s", want, joined)
			}
		}
		assertManualAction(t, plan, plan.Commands)
	})

	t.Run("refusals", func(t *testing.T) {
		ex := newFakeExecutor()
		p := NewWithGOOS("windows")
		rt, _ := newTestRuntime(t, ex, "windows")

		cases := []struct {
			name string
			inst domain.Installation
			want string
		}{
			{
				name: "foreign provider",
				inst: domain.Installation{Provider: "go", Name: "Go", Path: filepath.Join(rt.Paths.ManagedDir, "cpp", "go")},
				want: "不属于",
			},
			{
				name: "managed outside provider root",
				inst: domain.Installation{Provider: "cpp", Name: "GCC", Managed: true, Path: filepath.Join(rt.Paths.ManagedDir, "rust", "bin")},
				want: "拒绝卸载",
			},
			{
				name: "managed outside managed dir",
				inst: domain.Installation{Provider: "cpp", Name: "GCC", Managed: true, Path: t.TempDir()},
				want: "拒绝卸载",
			},
			{
				name: "managed provider root itself",
				inst: domain.Installation{Provider: "cpp", Name: "GCC", Managed: true, Path: filepath.Join(rt.Paths.ManagedDir, "cpp")},
				want: "拒绝卸载",
			},
			{
				name: "managed dir itself",
				inst: domain.Installation{Provider: "cpp", Name: "GCC", Managed: true, Path: rt.Paths.ManagedDir},
				want: "拒绝卸载",
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				plan, err := p.PlanUninstall(context.Background(), rt, tc.inst)
				if plan != nil || err == nil {
					t.Fatalf("plan=%v err=%v, want refusal", plan, err)
				}
				if !strings.Contains(err.Error(), tc.want) {
					t.Errorf("err = %v, want %q", err, tc.want)
				}
			})
		}
	})
}

func TestPlanUninstallManaged(t *testing.T) {
	ex := newFakeExecutor()
	p := NewWithGOOS("windows")
	rt, fixed := newTestRuntime(t, ex, "windows")

	target := filepath.Join(rt.Paths.ManagedDir, "cpp", "gcc", "bin")
	writeTestFile(t, filepath.Join(target, "gcc.exe"))
	inst := domain.Installation{
		ID:       "cpp:managed",
		Provider: "cpp",
		Name:     "GCC",
		Managed:  true,
		Path:     target,
		Version:  "13.2.0",
	}
	plan, err := p.PlanUninstall(context.Background(), rt, inst)
	if err != nil {
		t.Fatalf("PlanUninstall: %v", err)
	}
	if plan.Manual || !plan.Destructive || plan.Operation != "uninstall" {
		t.Errorf("manual=%v destructive=%v op=%q", plan.Manual, plan.Destructive, plan.Operation)
	}
	if plan.Title != "卸载 GCC" {
		t.Errorf("Title = %q", plan.Title)
	}
	if !plan.CreatedAt.Equal(fixed) {
		t.Errorf("CreatedAt = %v", plan.CreatedAt)
	}
	if len(plan.Steps) != 1 || plan.Steps[0].Kind != "remove" || plan.Steps[0].Target != target {
		t.Errorf("steps = %+v", plan.Steps)
	}

	// Canceled Apply must not touch the managed directory.
	cancelCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := plan.Apply(cancelCtx, planner.NopReporter{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled Apply err = %v", err)
	}
	if _, err := os.Stat(target); err != nil {
		t.Fatalf("canceled Apply removed target: %v", err)
	}

	var progresses []int
	res, err := plan.Apply(context.Background(), planner.FuncReporter{
		OnProgress: func(percent int, _ string) { progresses = append(progresses, percent) },
	})
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Errorf("target still exists after uninstall: %v", err)
	}
	if len(res.ChangedPaths) != 1 || res.ChangedPaths[0] != target {
		t.Errorf("ChangedPaths = %v, want [%s]", res.ChangedPaths, target)
	}
	if !strings.Contains(res.Message, "已卸载 GCC") {
		t.Errorf("Message = %q", res.Message)
	}
	if len(progresses) == 0 || progresses[len(progresses)-1] != 100 {
		t.Errorf("progresses = %v", progresses)
	}

	// Defense in depth: Apply must reject deleting the provider root even if a
	// plan were constructed directly.
	root := filepath.Join(rt.Paths.ManagedDir, "cpp")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatalf("mkdir root: %v", err)
	}
	bad := p.planManagedUninstall(rt, domain.Installation{Provider: "cpp", Name: "Bad", Managed: true, Path: root})
	if _, err := bad.Apply(context.Background(), planner.NopReporter{}); err == nil || !strings.Contains(err.Error(), "拒绝删除") {
		t.Fatalf("bad plan Apply err = %v, want refusal", err)
	}
	if _, err := os.Stat(root); err != nil {
		t.Errorf("provider root was removed: %v", err)
	}
}

func TestRunManagerCommand(t *testing.T) {
	t.Run("timeout", func(t *testing.T) {
		ex := newFakeExecutor()
		rt, _ := newTestRuntime(t, ex, "windows")
		ex.setRunFunc(func(ctx context.Context, req core.ExecRequest) (core.ExecResult, error) {
			<-ctx.Done()
			return core.ExecResult{ExitCode: -1}, ctx.Err()
		})
		start := time.Now()
		err := runManagerCommand(context.Background(), rt, "winget", []string{"install", "--id", "X"}, "winget 安装 X", 30*time.Millisecond)
		if err == nil || !strings.Contains(err.Error(), "超时") {
			t.Fatalf("err = %v, want timeout error", err)
		}
		if time.Since(start) > 5*time.Second {
			t.Fatalf("timeout took too long: %v", time.Since(start))
		}
		calls := ex.callsCopy()
		if len(calls) != 1 || calls[0].Timeout != 30*time.Millisecond {
			t.Errorf("calls = %+v", calls)
		}
		if !reflect.DeepEqual(calls[0].Args, []string{"install", "--id", "X"}) {
			t.Errorf("args = %v", calls[0].Args)
		}
	})

	t.Run("canceled parent context", func(t *testing.T) {
		ex := newFakeExecutor()
		rt, _ := newTestRuntime(t, ex, "windows")
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		err := runManagerCommand(ctx, rt, "winget", []string{"install"}, "winget", time.Minute)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want context.Canceled", err)
		}
		if len(ex.callsCopy()) != 0 {
			t.Error("canceled parent must not start command")
		}
	})

	t.Run("stderr captured", func(t *testing.T) {
		ex := newFakeExecutor()
		rt, _ := newTestRuntime(t, ex, "windows")
		ex.setRunFunc(func(ctx context.Context, req core.ExecRequest) (core.ExecResult, error) {
			return core.ExecResult{ExitCode: 2, Stderr: "permission denied"}, nil
		})
		err := runManagerCommand(context.Background(), rt, "winget", []string{"install"}, "winget 安装 X", time.Minute)
		if err == nil || !strings.Contains(err.Error(), "permission denied") || !strings.Contains(err.Error(), "退出码 2") {
			t.Fatalf("err = %v", err)
		}
	})
}
