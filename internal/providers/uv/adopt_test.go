package uv

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
	"github.com/jeanhua/lambda/internal/planner"
)

func TestPlanAdoptUVSharedDirectory(t *testing.T) {
	rt, _ := newTestRuntime(t, &fakeExecutor{}, nil)
	goos := effectiveGOOS(rt)
	source := filepath.Join(t.TempDir(), "shared-bin")
	writeTestFile(t, filepath.Join(source, uvExeName(goos)), "stub-uv")
	writeTestFile(t, filepath.Join(source, "uvx"+exeSuffix(goos)), "stub-uvx")
	writeTestFile(t, filepath.Join(source, "other-tool"+exeSuffix(goos)), "other")
	inst := domain.Installation{
		ID:         "uv-external",
		Provider:   domain.ProviderUV,
		Name:       "uv 0.8.0",
		Version:    "0.8.0",
		Path:       source,
		Executable: filepath.Join(source, uvExeName(goos)),
		Source:     "path",
	}
	adopter, ok := New().(core.Adopter)
	if !ok {
		t.Fatal("uv provider does not implement core.Adopter")
	}
	target := filepath.Join(rt.Paths.ManagedDir, "uv", "0.8.0")
	plan, err := adopter.PlanAdopt(context.Background(), rt, inst, domain.AdoptRequest{RemoveSource: true})
	if err != nil {
		t.Fatalf("PlanAdopt: %v", err)
	}
	if plan.Target == nil || !core.SamePath(plan.Target.Path, target) {
		t.Fatalf("target = %+v, want %s", plan.Target, target)
	}
	if !plan.Destructive {
		t.Fatal("RemoveSource plan must be destructive")
	}
	joined := strings.Join(plan.Warnings, "\n")
	if !strings.Contains(joined, "共享目录") {
		t.Fatalf("warnings = %v, want shared-directory warning", plan.Warnings)
	}
	if _, err := os.Lstat(target); !os.IsNotExist(err) {
		t.Fatalf("planning created target: %v", err)
	}
	if _, err := plan.Apply(context.Background(), planner.NopReporter{}); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if _, err := os.Stat(filepath.Join(target, uvExeName(goos))); err != nil {
		t.Fatalf("managed uv missing: %v", err)
	}
	if _, err := os.Stat(filepath.Join(target, "uvx"+exeSuffix(goos))); err != nil {
		t.Fatalf("managed uvx missing: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(target, "other-tool"+exeSuffix(goos))); !os.IsNotExist(err) {
		t.Fatalf("shared directory unrelated tool was copied into managed target: %v", err)
	}
	// RemoveSource on a shared directory only deletes uv components.
	if _, err := os.Lstat(filepath.Join(source, uvExeName(goos))); !os.IsNotExist(err) {
		t.Fatalf("source uv not removed: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(source, "uvx"+exeSuffix(goos))); !os.IsNotExist(err) {
		t.Fatalf("source uvx not removed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(source, "other-tool"+exeSuffix(goos))); err != nil {
		t.Fatalf("unrelated tool in shared source should remain: %v", err)
	}
}

func TestPlanAdoptUVDedicatedDirectoryAndBinLayout(t *testing.T) {
	rt, _ := newTestRuntime(t, &fakeExecutor{}, nil)
	goos := effectiveGOOS(rt)
	source := filepath.Join(t.TempDir(), "uv-dedicated")
	writeTestFile(t, filepath.Join(source, uvExeName(goos)), "stub-uv")
	inst := domain.Installation{
		ID:         "uv-external-2",
		Provider:   domain.ProviderUV,
		Version:    "0.9.0",
		Path:       source,
		Executable: filepath.Join(source, uvExeName(goos)),
		Source:     "path",
	}
	adopter := New().(core.Adopter)
	plan, err := adopter.PlanAdopt(context.Background(), rt, inst, domain.AdoptRequest{RemoveSource: true})
	if err != nil {
		t.Fatalf("PlanAdopt: %v", err)
	}
	if _, err := plan.Apply(context.Background(), planner.NopReporter{}); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	target := filepath.Join(rt.Paths.ManagedDir, "uv", "0.9.0")
	if _, err := os.Stat(filepath.Join(target, uvExeName(goos))); err != nil {
		t.Fatalf("managed uv missing: %v", err)
	}
	if _, err := os.Lstat(source); !os.IsNotExist(err) {
		t.Fatalf("dedicated uv source directory should be removed: %v", err)
	}

	// Executables nested under bin/ must keep their relative layout.
	rt.GOOS = "linux"
	binSource := filepath.Join(t.TempDir(), "uv-bin-layout")
	writeTestFile(t, filepath.Join(binSource, "bin", "uv"), "stub-uv-bin")
	writeTestFile(t, filepath.Join(binSource, "bin", "uvx"), "stub-uvx-bin")
	instBin := domain.Installation{
		ID:         "uv-external-bin",
		Provider:   domain.ProviderUV,
		Version:    "0.10.0",
		Path:       binSource,
		Executable: filepath.Join(binSource, "bin", "uv"),
		Source:     "path",
	}
	planBin, err := adopter.PlanAdopt(context.Background(), rt, instBin, domain.AdoptRequest{})
	if err != nil {
		t.Fatalf("PlanAdopt bin layout: %v", err)
	}
	if _, err := planBin.Apply(context.Background(), planner.NopReporter{}); err != nil {
		t.Fatalf("Apply bin layout: %v", err)
	}
	binTarget := filepath.Join(rt.Paths.ManagedDir, "uv", "0.10.0")
	if _, err := os.Stat(filepath.Join(binTarget, "bin", "uv")); err != nil {
		t.Fatalf("managed nested uv missing: %v", err)
	}
	if _, err := os.Stat(filepath.Join(binTarget, "bin", "uvx")); err != nil {
		t.Fatalf("managed nested uvx missing: %v", err)
	}
	if planBin.Target.Activation == nil || !core.SamePath(planBin.Target.Activation.PathDirs[0], filepath.Join(binTarget, "bin")) {
		t.Fatalf("activation = %+v", planBin.Target.Activation)
	}
}

func exeSuffix(goos string) string {
	if isWindows(goos) {
		return ".exe"
	}
	return ""
}
