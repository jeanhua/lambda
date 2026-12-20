package gittools

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
)

func installationsAtPath(det domain.Detection, path string) []domain.Installation {
	var out []domain.Installation
	for _, inst := range det.Installations {
		if core.SamePath(inst.Path, path) {
			out = append(out, inst)
		}
	}
	return out
}

func TestRootFromExecutable(t *testing.T) {
	root := filepath.Join("managed", "git", "2.56.1.2")
	cases := []struct {
		id, goos, exe, want string
	}{
		{domain.ProviderGit, "windows", filepath.Join(root, "cmd", "git.exe"), root},
		{domain.ProviderGit, "windows", filepath.Join(root, "bin", "git.exe"), root},
		{domain.ProviderGit, "windows", filepath.Join(root, "mingw64", "bin", "git.exe"), root},
		{domain.ProviderGit, "windows", filepath.Join(root, "ucrt64", "bin", "git.exe"), root},
		{domain.ProviderGit, "windows", filepath.Join(root, "git.exe"), filepath.Join(root)},
		{domain.ProviderGitHubCLI, "windows", filepath.Join(root, "bin", "gh.exe"), root},
		{domain.ProviderGitHubCLI, "linux", filepath.Join(root, "bin", "gh"), root},
		{domain.ProviderGitLFS, "windows", filepath.Join(root, "bin", "git-lfs.exe"), root},
		{domain.ProviderGitLFS, "windows", filepath.Join(root, "mingw64", "bin", "git-lfs.exe"), filepath.Join(root, "mingw64")},
		{domain.ProviderGitLFS, "linux", filepath.Join(root, "bin", "git-lfs"), root},
		{domain.ProviderGitLFS, "linux", filepath.Join(root, "git-lfs"), root},
	}
	for _, tc := range cases {
		got := rootFromExecutable(tc.id, tc.goos, tc.exe)
		if !core.SamePath(got, tc.want) {
			t.Errorf("rootFromExecutable(%s, %s, %s) = %s, want %s", tc.id, tc.goos, tc.exe, got, tc.want)
		}
	}
	if got := rootFromExecutable(domain.ProviderGit, "linux", ""); got != "" {
		t.Errorf("rootFromExecutable empty = %q", got)
	}
}

func TestLookPathCommandFallsBackToExeOnWindows(t *testing.T) {
	rt, base := newTestRuntime(t, &fakeExecutor{})
	exe := filepath.Join(base, "tools", "git.exe")
	exec := rt.Exec.(*fakeExecutor)
	exec.setLookPaths(map[string]string{"git.exe": exe})
	rt.GOOS = "windows"
	if got := lookPathCommand(rt, "git"); !core.SamePath(got, exe) {
		t.Errorf("lookPathCommand fallback = %q, want %q", got, exe)
	}
	if got := lookPathCommand(rt, "missing"); got != "" {
		t.Errorf("lookPathCommand missing = %q", got)
	}
	if got := lookPathCommand(nil, "git"); got != "" {
		t.Errorf("lookPathCommand nil runtime = %q", got)
	}
}

func TestDetectManagedPathAndScoopGitWindows(t *testing.T) {
	exec := &fakeExecutor{}
	rt, base := newTestRuntime(t, exec)
	rt.GOOS = "windows"
	rt.GOARCH = "amd64"
	home := filepath.Join(base, "home")
	programFiles := filepath.Join(base, "ProgramFiles")
	overrideEnv(rt, map[string]string{
		"HOME":         home,
		"USERPROFILE":  home,
		"ProgramFiles": programFiles,
		"LOCALAPPDATA": filepath.Join(base, "LocalAppData"),
		"SystemDrive":  base,
	})

	managedRoot := filepath.Join(rt.Paths.ManagedDir, "git", "2.56.1.2")
	managedExe := filepath.Join(managedRoot, "cmd", "git.exe")
	writeFile(t, managedExe, "fake-managed-git")
	writeFile(t, filepath.Join(managedRoot, "mingw64", "bin", "git.exe"), "fake-core")

	systemRoot := filepath.Join(programFiles, "Git")
	systemExe := filepath.Join(systemRoot, "cmd", "git.exe")
	writeFile(t, systemExe, "fake-system-git")

	scoopRoot := filepath.Join(home, "scoop", "apps", "git", "current")
	scoopExe := filepath.Join(scoopRoot, "cmd", "git.exe")
	writeFile(t, scoopExe, "fake-scoop-git")
	writeFile(t, filepath.Join(base, "Git", "cmd", "git.exe")+"-not-used", "ignored")

	exec.setLookPaths(map[string]string{"git": systemExe})
	exec.setRun(func(ctx context.Context, req core.ExecRequest) (core.ExecResult, error) {
		switch {
		case core.SamePath(req.Command, managedExe):
			return core.ExecResult{Stdout: "git version 2.56.1.windows.2\r\n"}, nil
		case core.SamePath(req.Command, systemExe):
			return core.ExecResult{Stdout: "git version 2.47.1.windows.1\n"}, nil
		case core.SamePath(req.Command, scoopExe):
			return core.ExecResult{Stdout: "git version 2.46.0.windows.1\n"}, nil
		default:
			return core.ExecResult{ExitCode: 1}, fmt.Errorf("unexpected command %s", req.Command)
		}
	})

	p := NewGit()
	det, err := p.Detect(context.Background(), rt)
	if err != nil {
		t.Fatalf("Detect: %v", err)
	}
	if !det.Found || det.Error != "" || det.ScannedAt.IsZero() {
		t.Fatalf("unexpected detection header: %+v", det)
	}
	if len(det.Issues) != 0 {
		t.Errorf("unexpected issues: %v", det.Issues)
	}
	if len(det.Installations) != 3 {
		t.Fatalf("expected 3 installations, got %d: %+v", len(det.Installations), det.Installations)
	}

	managed := installationsAtPath(det, managedRoot)
	if len(managed) != 1 {
		t.Fatalf("managed git matches = %+v", managed)
	}
	m := managed[0]
	if m.Version != "2.56.1.2" || m.RawVersion != "git version 2.56.1.windows.2" {
		t.Errorf("managed version = %q raw = %q", m.Version, m.RawVersion)
	}
	if !m.Managed || m.Active || m.Source != sourceManaged || m.Provider != domain.ProviderGit {
		t.Errorf("managed flags = %+v", m)
	}
	if !core.SamePath(m.Executable, managedExe) || m.Activation == nil || len(m.Activation.PathDirs) != 1 || !core.SamePath(m.Activation.PathDirs[0], filepath.Join(managedRoot, "cmd")) {
		t.Errorf("managed executable/activation = %q / %+v", m.Executable, m.Activation)
	}
	if len(m.Notes) == 0 || !strings.Contains(strings.Join(m.Notes, " "), "MinGit") {
		t.Errorf("managed notes = %v", m.Notes)
	}
	if m.Details["tag"] != "" && m.Details["tag"] != "v2.56.1.windows.2" {
		t.Errorf("managed details = %+v", m.Details)
	}

	system := installationsAtPath(det, systemRoot)
	if len(system) != 1 {
		t.Fatalf("system git should be deduped to one entry, got %+v", system)
	}
	s := system[0]
	if s.Version != "2.47.1" || s.Source != sourcePath || !s.Active || s.Managed {
		t.Errorf("system flags/version = %+v", s)
	}
	if !core.SamePath(s.Executable, systemExe) {
		t.Errorf("system executable = %q, want %q", s.Executable, systemExe)
	}
	if s.Activation == nil || len(s.Activation.PathDirs) != 1 || !core.SamePath(s.Activation.PathDirs[0], filepath.Join(systemRoot, "cmd")) {
		t.Errorf("system activation = %+v", s.Activation)
	}
	if det.ActiveID != s.ID {
		t.Errorf("ActiveID = %q, want %q", det.ActiveID, s.ID)
	}

	scoop := installationsAtPath(det, scoopRoot)
	if len(scoop) != 1 || scoop[0].Source != "scoop" || scoop[0].Version != "2.46.0" || scoop[0].Active {
		t.Errorf("scoop installations = %+v", scoop)
	}

	if !strings.EqualFold(det.Details["activeVersion"], "2.47.1") {
		t.Errorf("activeVersion = %q", det.Details["activeVersion"])
	}
	if !core.SamePath(det.Details["pathExecutable"], systemExe) {
		t.Errorf("pathExecutable = %q, want %q", det.Details["pathExecutable"], systemExe)
	}
	if !core.SamePath(det.Details["pathRoot"], systemRoot) {
		t.Errorf("pathRoot = %q, want %q", det.Details["pathRoot"], systemRoot)
	}
	if det.Installations[0].Source != sourceManaged || det.Installations[1].Source != sourcePath {
		t.Errorf("installations not sorted by source rank: %+v", det.Installations)
	}

	calls := exec.Calls()
	if len(calls) != 3 {
		t.Fatalf("probe calls = %d, want 3", len(calls))
	}
	for _, call := range calls {
		if len(call.Args) != 1 || call.Args[0] != "--version" || call.Timeout <= 0 {
			t.Errorf("unexpected probe request: %+v", call)
		}
	}
}

func TestDetectGitHubCLIPath(t *testing.T) {
	exec := &fakeExecutor{}
	rt, base := newTestRuntime(t, exec)
	rt.GOOS = "windows"
	rt.GOARCH = "amd64"
	overrideEnv(rt, map[string]string{
		"HOME":         filepath.Join(base, "home"),
		"USERPROFILE":  filepath.Join(base, "home"),
		"ProgramFiles": filepath.Join(base, "ProgramFiles"),
		"LOCALAPPDATA": filepath.Join(base, "LocalAppData"),
		"SystemDrive":  base,
	})
	root := filepath.Join(base, "tools", "gh")
	exe := filepath.Join(root, "bin", "gh.exe")
	writeFile(t, exe, "fake-gh")
	exec.setLookPaths(map[string]string{"gh": exe})
	exec.setRun(func(ctx context.Context, req core.ExecRequest) (core.ExecResult, error) {
		if !core.SamePath(req.Command, exe) {
			return core.ExecResult{ExitCode: 1}, fmt.Errorf("unexpected command %s", req.Command)
		}
		return core.ExecResult{Stdout: "gh version 2.108.0 (2025-10-01)\nhttps://github.com/cli/cli/releases/tag/v2.108.0\n"}, nil
	})
	p := NewGitHubCLI()
	det, err := p.Detect(context.Background(), rt)
	if err != nil {
		t.Fatalf("Detect: %v", err)
	}
	matches := installationsAtPath(det, root)
	if len(matches) != 1 {
		t.Fatalf("gh installations = %+v", det.Installations)
	}
	inst := matches[0]
	if inst.Version != "2.108.0" || !strings.Contains(inst.RawVersion, "gh version 2.108.0") {
		t.Errorf("gh version = %q raw = %q", inst.Version, inst.RawVersion)
	}
	if inst.Source != sourcePath || !inst.Active || inst.Managed || inst.Provider != domain.ProviderGitHubCLI {
		t.Errorf("gh flags = %+v", inst)
	}
	if inst.Activation == nil || len(inst.Activation.PathDirs) != 1 || !core.SamePath(inst.Activation.PathDirs[0], filepath.Join(root, "bin")) {
		t.Errorf("gh activation = %+v", inst.Activation)
	}
	if det.ActiveID != inst.ID || !det.Found {
		t.Errorf("detection active/found = %q / %v", det.ActiveID, det.Found)
	}
}

func TestDetectProbeFailureFallsBackToDirectoryVersion(t *testing.T) {
	exec := &fakeExecutor{}
	rt, _ := newTestRuntime(t, exec)
	rt.GOOS = "linux"
	home := filepath.Join(rt.Paths.Home)
	overrideEnv(rt, map[string]string{"HOME": home, "USERPROFILE": home})
	managedRoot := filepath.Join(rt.Paths.ManagedDir, "git-lfs", "3.8.1")
	exe := filepath.Join(managedRoot, "bin", "git-lfs")
	writeFile(t, exe, "fake-lfs")
	exec.setRun(func(ctx context.Context, req core.ExecRequest) (core.ExecResult, error) {
		return core.ExecResult{ExitCode: 126, Stderr: "permission denied"}, fmt.Errorf("exit status 126")
	})
	p := NewGitLFS()
	det, err := p.Detect(context.Background(), rt)
	if err != nil {
		t.Fatalf("Detect: %v", err)
	}
	matches := installationsAtPath(det, managedRoot)
	if len(matches) != 1 {
		t.Fatalf("managed git-lfs not detected: %+v", det.Installations)
	}
	inst := matches[0]
	if inst.Version != "3.8.1" || !inst.Managed || inst.Source != sourceManaged {
		t.Errorf("fallback installation = %+v", inst)
	}
	foundIssue := false
	for _, issue := range det.Issues {
		if strings.Contains(issue, "无法解析 Git LFS 的版本信息") {
			foundIssue = true
		}
	}
	if !foundIssue {
		t.Errorf("probe issue missing: %v", det.Issues)
	}
}

func TestDetectManagedGitLFSActiveFromRuntimePathOverlay(t *testing.T) {
	exec := &fakeExecutor{}
	rt, base := newTestRuntime(t, exec)
	rt.GOOS = "windows"
	rt.GOARCH = "amd64"
	home := filepath.Join(base, "home")
	managedRoot := filepath.Join(rt.Paths.ManagedDir, "git-lfs", "3.8.1")
	exe := filepath.Join(managedRoot, "bin", "git-lfs.exe")
	writeFile(t, exe, "fake-lfs")
	binDir := filepath.Join(managedRoot, "bin")
	// The executor cannot resolve git-lfs from the stale process PATH, but the
	// runtime overlay built after activation leads with the managed bin dir.
	overrideEnv(rt, map[string]string{
		"HOME":         home,
		"USERPROFILE":  home,
		"ProgramFiles": filepath.Join(base, "ProgramFiles"),
		"LOCALAPPDATA": filepath.Join(base, "LocalAppData"),
		"SystemDrive":  base,
		"PATH":         binDir + string(os.PathListSeparator) + filepath.Join(base, "base-bin"),
	})
	exec.setRun(func(ctx context.Context, req core.ExecRequest) (core.ExecResult, error) {
		if core.SamePath(req.Command, exe) {
			return core.ExecResult{Stdout: "git-lfs/3.8.1 (GitHub; windows amd64; go 1.24.3)\n"}, nil
		}
		return core.ExecResult{ExitCode: 1}, fmt.Errorf("unexpected command %s", req.Command)
	})

	p := NewGitLFS()
	det, err := p.Detect(context.Background(), rt)
	if err != nil {
		t.Fatalf("Detect: %v", err)
	}
	matches := installationsAtPath(det, managedRoot)
	if len(matches) != 1 {
		t.Fatalf("managed git-lfs installations = %+v", det.Installations)
	}
	inst := matches[0]
	if !inst.Active || inst.Source != sourceManaged || inst.Version != "3.8.1" {
		t.Errorf("managed git-lfs flags = %+v", inst)
	}
	if det.ActiveID != inst.ID {
		t.Errorf("ActiveID = %q, want %q", det.ActiveID, inst.ID)
	}
}

func TestDetectUnknownVersionWhenDirNameNotVersion(t *testing.T) {
	exec := &fakeExecutor{}
	rt, _ := newTestRuntime(t, exec)
	rt.GOOS = "linux"
	overrideEnv(rt, map[string]string{"HOME": rt.Paths.Home, "USERPROFILE": rt.Paths.Home})
	managedRoot := filepath.Join(rt.Paths.ManagedDir, "gh", "custom")
	exe := filepath.Join(managedRoot, "bin", "gh")
	writeFile(t, exe, "fake-gh")
	exec.setRun(func(ctx context.Context, req core.ExecRequest) (core.ExecResult, error) {
		if core.SamePath(req.Command, exe) {
			return core.ExecResult{Stdout: "garbled output"}, nil
		}
		return core.ExecResult{ExitCode: 1}, fmt.Errorf("unexpected command %s", req.Command)
	})
	p := NewGitHubCLI()
	det, err := p.Detect(context.Background(), rt)
	if err != nil {
		t.Fatalf("Detect: %v", err)
	}
	matches := installationsAtPath(det, managedRoot)
	if len(matches) != 1 {
		t.Fatalf("managed gh not detected: %+v", det.Installations)
	}
	if matches[0].Version != unknownVer {
		t.Errorf("version = %q, want %q", matches[0].Version, unknownVer)
	}
	if len(det.Issues) == 0 {
		t.Error("expected parse issue in detection")
	}
}

func TestDetectNilRuntimeAndCanceledContext(t *testing.T) {
	det, err := NewGit().Detect(context.Background(), nil)
	if err != nil {
		t.Fatalf("nil runtime error: %v", err)
	}
	if det.Error != "缺少运行时" || det.Found || det.ScannedAt.IsZero() || det.Provider != domain.ProviderGit {
		t.Errorf("nil runtime detection = %+v", det)
	}
	if det.Installations == nil {
		t.Error("Installations should be an empty slice, not nil")
	}

	rt, _ := newTestRuntime(t, &fakeExecutor{})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := NewGitHubCLI().Detect(ctx, rt); !errors.Is(err, context.Canceled) {
		t.Errorf("canceled Detect error = %v, want context.Canceled", err)
	}
}

func TestCommonRoots(t *testing.T) {
	rt, base := newTestRuntime(t, &fakeExecutor{})
	home := filepath.Join(base, "home")
	overrideEnv(rt, map[string]string{
		"HOME":         home,
		"USERPROFILE":  home,
		"ProgramFiles": filepath.Join(base, "ProgramFiles"),
		"LOCALAPPDATA": filepath.Join(base, "LocalAppData"),
		"SystemDrive":  base,
	})
	rt.GOOS = "windows"
	rootMap := func(p *Provider) map[string]string {
		out := map[string]string{}
		for _, loc := range p.commonRoots(rt) {
			out[core.CanonicalPath(cleanAbs(loc.root))] = loc.source
		}
		return out
	}
	gitRoots := rootMap(NewGit())
	for path, source := range map[string]string{
		filepath.Join(base, "ProgramFiles", "Git"):             "program-files",
		filepath.Join(base, "LocalAppData", "Programs", "Git"): "common",
		filepath.Join(home, "scoop", "apps", "git", "current"): "scoop",
		filepath.Join(base, "Git"):                             "common",
	} {
		if got := gitRoots[core.CanonicalPath(cleanAbs(path))]; got != source {
			t.Errorf("git common root %s source = %q, want %q", path, got, source)
		}
	}

	ghRoots := rootMap(NewGitHubCLI())
	for path, source := range map[string]string{
		filepath.Join(base, "ProgramFiles", "GitHub CLI"):             "program-files",
		filepath.Join(base, "LocalAppData", "Programs", "GitHub CLI"): "common",
		filepath.Join(home, "scoop", "apps", "gh", "current"):         "scoop",
	} {
		if got := ghRoots[core.CanonicalPath(cleanAbs(path))]; got != source {
			t.Errorf("gh common root %s source = %q, want %q", path, got, source)
		}
	}

	lfsRoots := rootMap(NewGitLFS())
	for path, source := range map[string]string{
		filepath.Join(base, "ProgramFiles", "Git"):             "program-files",
		filepath.Join(base, "ProgramFiles", "Git LFS"):         "program-files",
		filepath.Join(base, "LocalAppData", "Programs", "Git"): "common",
		filepath.Join(home, "scoop", "apps", "git", "current"): "scoop",
	} {
		if got := lfsRoots[core.CanonicalPath(cleanAbs(path))]; got != source {
			t.Errorf("git-lfs common root %s source = %q, want %q", path, got, source)
		}
	}

	rt.GOOS = "darwin"
	darwinRoots := rootMap(NewGit())
	for path, source := range map[string]string{
		"/Applications/Xcode.app/Contents/Developer/usr": "xcode",
		"/Library/Developer/CommandLineTools/usr":        "xcode",
		"/opt/homebrew":                   "homebrew",
		"/home/linuxbrew/.linuxbrew":      "homebrew",
		filepath.Join(home, ".linuxbrew"): "homebrew",
		filepath.Join(home, ".local"):     "common",
		"/usr/local":                      "system",
		"/usr":                            "system",
		"/opt/local":                      "common",
	} {
		if got := darwinRoots[core.CanonicalPath(cleanAbs(path))]; got != source {
			t.Errorf("darwin git common root %s source = %q, want %q", path, got, source)
		}
	}
}
