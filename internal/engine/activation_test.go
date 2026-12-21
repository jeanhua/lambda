package engine

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMergeRuntimePathPromotesExistingManagedEntry(t *testing.T) {
	sep := string(os.PathListSeparator)
	vsBin := filepath.Join("vs", "cmake", "bin")
	customBin := filepath.Join("environment", "cmake", "bin")
	windowsDir := filepath.Join("Windows")
	base := strings.Join([]string{vsBin, customBin, windowsDir}, sep)

	got := mergeRuntimePath(base, []string{filepath.Join("environment", "mingw64", "bin")}, []string{customBin})
	parts := filepath.SplitList(got)
	if len(parts) != 3 || parts[0] != customBin || parts[1] != vsBin || parts[2] != windowsDir {
		t.Fatalf("mergeRuntimePath = %v, want [%s %s %s]", parts, customBin, vsBin, windowsDir)
	}
}

func TestMergeRuntimePathKeepsPreviousInstallationVisible(t *testing.T) {
	sep := string(os.PathListSeparator)
	vsBin := filepath.Join("vs", "cmake", "bin")
	mingwBin := filepath.Join("environment", "mingw64", "bin")
	customBin := filepath.Join("environment", "cmake", "bin")
	base := strings.Join([]string{vsBin, mingwBin, customBin}, sep)

	got := mergeRuntimePath(base, []string{mingwBin}, []string{customBin})
	parts := filepath.SplitList(got)
	if len(parts) != 3 || parts[0] != customBin || parts[1] != vsBin || parts[2] != mingwBin {
		t.Fatalf("mergeRuntimePath = %v, want [%s %s %s]", parts, customBin, vsBin, mingwBin)
	}
}
