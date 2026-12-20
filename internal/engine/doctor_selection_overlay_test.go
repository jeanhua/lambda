package engine

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
	"github.com/jeanhua/lambda/internal/providers/gittools"
	"github.com/jeanhua/lambda/internal/store"
)

// stalePathExecutor simulates a process whose inherited PATH predates the
// activation: LookPath never finds managed tools, but version probes succeed.
type stalePathExecutor struct{}

func (stalePathExecutor) LookPath(string) (string, error) {
	return "", errors.New("not found in stale process PATH")
}

func (stalePathExecutor) Run(_ context.Context, req core.ExecRequest) (core.ExecResult, error) {
	if strings.Contains(filepath.Base(req.Command), "git-lfs") {
		return core.ExecResult{Stdout: "git-lfs/3.8.1 (GitHub; windows amd64; go 1.24.3)\n"}, nil
	}
	return core.ExecResult{ExitCode: 1}, fmt.Errorf("unexpected command %s", req.Command)
}

func TestDoctorResolvesManagedSelectionThroughRuntimePathOverlay(t *testing.T) {
	ctx := context.Background()
	paths := testPaths(t)
	st, err := store.Open(paths.StateFile)
	if err != nil {
		t.Fatal(err)
	}
	managedRoot := filepath.Join(paths.ManagedDir, "git-lfs", "3.8.1")
	binDir := filepath.Join(managedRoot, "bin")
	exeName := "git-lfs"
	if runtime.GOOS == "windows" {
		exeName += ".exe"
	}
	exe := filepath.Join(binDir, exeName)
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(exe, []byte("fake-lfs"), 0o755); err != nil {
		t.Fatal(err)
	}
	instID := core.InstallationID(domain.ProviderGitLFS, core.CanonicalPath(managedRoot))
	if err := st.Mutate(func(s *store.State) error {
		s.EnvOverrides = map[string]string{
			"HOME": "", "USERPROFILE": "", "ProgramFiles": "", "PROGRAMFILES": "",
			"ProgramW6432": "", "LOCALAPPDATA": "", "LocalAppData": "", "SystemDrive": "",
		}
		s.Selections = map[string]domain.Installation{
			domain.ProviderGitLFS: {
				ID:         instID,
				Provider:   domain.ProviderGitLFS,
				Name:       "Git LFS",
				Version:    "3.8.1",
				Path:       managedRoot,
				Executable: exe,
				Source:     "managed",
				Managed:    true,
				Selected:   true,
				Activation: &domain.Activation{PathDirs: []string{binDir}},
			},
		}
		s.Activation.PathPrefix = []string{binDir}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// The process was started with a PATH that does not contain the activated
	// toolchain directory.
	staleDir := filepath.Join(t.TempDir(), "stale-bin")
	if err := os.MkdirAll(staleDir, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", staleDir)

	reg := core.NewRegistry()
	reg.MustRegister(gittools.NewGitLFS())
	rt := core.NewRuntime(paths, stalePathExecutor{}, nil, "0.3.0-test")
	eng := New(reg, st, rt, store.NewSnapshotStore(filepath.Join(paths.SnapshotsDir, "config")), &fakeEnv{})

	if got := rt.Getenv("PATH"); !strings.Contains(strings.ToLower(got), strings.ToLower(binDir)) {
		t.Fatalf("runtime overlay PATH = %q, want %s", got, binDir)
	}
	report, err := eng.Doctor(ctx)
	if err != nil {
		t.Fatalf("Doctor: %v", err)
	}
	for _, f := range report.Findings {
		if strings.HasPrefix(f.ID, "selection-") || strings.HasPrefix(f.ID, "issue-git-lfs") {
			t.Fatalf("unexpected finding for managed selection on overlay PATH: %+v", f)
		}
	}
}
