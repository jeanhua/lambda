package core

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

type stubLookupExecutor struct {
	paths map[string]string
}

func (s stubLookupExecutor) LookPath(file string) (string, error) {
	if p, ok := s.paths[file]; ok {
		return p, nil
	}
	return "", fmt.Errorf("executable file not found in PATH: %s", file)
}

func (stubLookupExecutor) Run(context.Context, ExecRequest) (ExecResult, error) {
	return ExecResult{ExitCode: 1}, fmt.Errorf("unexpected command")
}

func hostExecutableName(base string) string {
	if runtime.GOOS == "windows" {
		return base + ".exe"
	}
	return base
}

func writeLookupExecutable(t *testing.T, dir, name string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", dir, err)
	}
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(path, 0o755); err != nil {
			t.Fatalf("chmod %s: %v", path, err)
		}
	}
	return path
}

func TestRuntimeLookPathUsesManagedPathOverlay(t *testing.T) {
	root := t.TempDir()
	baseDir := filepath.Join(root, "base")
	if err := os.MkdirAll(baseDir, 0o755); err != nil {
		t.Fatal(err)
	}
	overlayDir := filepath.Join(root, "managed", "bin")
	exe := writeLookupExecutable(t, overlayDir, hostExecutableName("git-lfs"))
	t.Setenv("PATH", baseDir)

	rt := NewRuntime(Paths{}, stubLookupExecutor{}, nil, "test")
	rt.GOOS = runtime.GOOS
	rt.SetOverrides(map[string]string{
		"PATH": overlayDir + string(os.PathListSeparator) + baseDir,
	})

	got, err := rt.LookPath("git-lfs")
	if err != nil {
		t.Fatalf("LookPath: %v", err)
	}
	if !SamePath(got, exe) {
		t.Fatalf("LookPath = %q, want %q", got, exe)
	}
	if _, err := rt.LookPath("missing-tool"); err == nil {
		t.Fatalf("LookPath missing-tool should fail")
	}
}

func TestRuntimeLookPathPrefersReorderedOverlayEntry(t *testing.T) {
	root := t.TempDir()
	baseDir := filepath.Join(root, "base")
	managedDir := filepath.Join(root, "managed", "bin")
	name := hostExecutableName("tool")
	writeLookupExecutable(t, baseDir, name)
	managedExe := writeLookupExecutable(t, managedDir, name)
	t.Setenv("PATH", baseDir+string(os.PathListSeparator)+managedDir)

	rt := NewRuntime(Paths{}, stubLookupExecutor{}, nil, "test")
	rt.GOOS = runtime.GOOS
	rt.SetOverrides(map[string]string{
		"PATH": managedDir + string(os.PathListSeparator) + baseDir,
	})

	got, err := rt.LookPath("tool")
	if err != nil {
		t.Fatalf("LookPath: %v", err)
	}
	if !SamePath(got, managedExe) {
		t.Fatalf("LookPath = %q, want managed %q", got, managedExe)
	}
}

func TestRuntimeLookPathFallsBackToExecutorWithoutOverlay(t *testing.T) {
	sentinel := filepath.Join(t.TempDir(), "fake", "tool")
	exec := stubLookupExecutor{paths: map[string]string{"tool": sentinel}}
	rt := NewRuntime(Paths{}, exec, nil, "test")
	if got, err := rt.LookPath("tool"); err != nil || got != sentinel {
		t.Fatalf("LookPath without overlay = (%q, %v), want %q", got, err, sentinel)
	}
	rt.SetOverrides(map[string]string{"PATH": ""})
	if got, err := rt.LookPath("tool"); err != nil || got != sentinel {
		t.Fatalf("LookPath with empty overlay = (%q, %v), want %q", got, err, sentinel)
	}
}

func TestRuntimeLookPathResolvesWindowsExtensionsInOverlay(t *testing.T) {
	overlayDir := t.TempDir()
	exe := writeLookupExecutable(t, overlayDir, "git-lfs.exe")
	t.Setenv("PATHEXT", ".EXE;.CMD")

	rt := NewRuntime(Paths{}, stubLookupExecutor{}, nil, "test")
	rt.GOOS = "windows"
	rt.SetOverrides(map[string]string{"PATH": overlayDir})

	got, err := rt.LookPath("git-lfs")
	if err != nil {
		t.Fatalf("LookPath: %v", err)
	}
	if !SamePath(got, exe) {
		t.Fatalf("LookPath = %q, want %q", got, exe)
	}
	if got, err := rt.LookPath("git-lfs.exe"); err != nil || !SamePath(got, exe) {
		t.Fatalf("LookPath explicit ext = (%q, %v), want %q", got, err, exe)
	}
}
