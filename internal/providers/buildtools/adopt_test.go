package buildtools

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

func TestPlanAdoptBuildTools(t *testing.T) {
	rt, _ := newTestRuntime(t, &fakeExecutor{})
	rt.GOOS = "windows"
	ctx := context.Background()

	t.Run("cmake copy and remove source", func(t *testing.T) {
		source := filepath.Join(t.TempDir(), "cmake")
		writeFile(t, filepath.Join(source, "bin", "cmake.exe"), "stub-cmake")
		writeFile(t, filepath.Join(source, "share", "cmake", "Modules", "CMakeLists.txt"), "# modules")
		inst := domain.Installation{
			ID:         "cmake-external",
			Provider:   domain.ProviderCMake,
			Version:    "3.30.1",
			Path:       source,
			Executable: filepath.Join(source, "bin", "cmake.exe"),
			Source:     "path",
		}
		provider := NewCMake()
		adopter, ok := core.Provider(provider).(core.Adopter)
		if !ok {
			t.Fatal("cmake provider does not implement core.Adopter")
		}
		plan, err := adopter.PlanAdopt(ctx, rt, inst, domain.AdoptRequest{RemoveSource: true})
		if err != nil {
			t.Fatalf("PlanAdopt: %v", err)
		}
		target := filepath.Join(rt.Paths.ManagedDir, domain.ProviderCMake, "3.30.1")
		if plan.Target == nil || !core.SamePath(plan.Target.Path, target) {
			t.Fatalf("target = %+v, want %s", plan.Target, target)
		}
		if !plan.Destructive {
			t.Fatal("RemoveSource plan must be destructive")
		}
		if plan.Target.Activation == nil || len(plan.Target.Activation.PathDirs) != 1 || !core.SamePath(plan.Target.Activation.PathDirs[0], filepath.Join(target, "bin")) {
			t.Fatalf("activation = %+v", plan.Target.Activation)
		}
		if _, err := os.Lstat(target); !os.IsNotExist(err) {
			t.Fatalf("planning created target: %v", err)
		}
		if _, err := plan.Apply(ctx, planner.NopReporter{}); err != nil {
			t.Fatalf("Apply: %v", err)
		}
		if _, err := os.Stat(filepath.Join(target, "bin", "cmake.exe")); err != nil {
			t.Fatalf("managed cmake missing: %v", err)
		}
		if _, err := os.Stat(filepath.Join(target, "share", "cmake", "Modules", "CMakeLists.txt")); err != nil {
			t.Fatalf("managed cmake data missing: %v", err)
		}
		if _, err := os.Lstat(source); !os.IsNotExist(err) {
			t.Fatalf("source should be removed: %v", err)
		}
	})

	t.Run("maven requires java warning", func(t *testing.T) {
		source := filepath.Join(t.TempDir(), "maven")
		writeFile(t, filepath.Join(source, "bin", "mvn.cmd"), "@echo mvn")
		inst := domain.Installation{
			ID:       "maven-external",
			Provider: domain.ProviderMaven,
			Version:  "3.9.6",
			Path:     source,
			Source:   "path",
		}
		plan, err := NewMaven().PlanAdopt(ctx, rt, inst, domain.AdoptRequest{})
		if err != nil {
			t.Fatalf("PlanAdopt: %v", err)
		}
		target := filepath.Join(rt.Paths.ManagedDir, domain.ProviderMaven, "3.9.6")
		if plan.Target.Activation == nil || plan.Target.Activation.Env["MAVEN_HOME"] != target {
			t.Fatalf("activation = %+v", plan.Target.Activation)
		}
		if !strings.Contains(strings.Join(plan.Warnings, "\n"), "JDK") {
			t.Fatalf("warnings = %v, want JDK warning", plan.Warnings)
		}
		if _, err := plan.Apply(ctx, planner.NopReporter{}); err != nil {
			t.Fatalf("Apply: %v", err)
		}
		if _, err := os.Stat(filepath.Join(target, "bin", "mvn.cmd")); err != nil {
			t.Fatalf("managed mvn missing: %v", err)
		}
		if _, err := os.Stat(filepath.Join(source, "bin", "mvn.cmd")); err != nil {
			t.Fatalf("source should remain without RemoveSource: %v", err)
		}
	})

	t.Run("vcpkg records tag and env", func(t *testing.T) {
		source := filepath.Join(t.TempDir(), "vcpkg")
		writeFile(t, filepath.Join(source, "vcpkg.exe"), "stub-vcpkg")
		inst := domain.Installation{
			ID:       "vcpkg-external",
			Provider: domain.ProviderVcpkg,
			Version:  "2024.01.12",
			Path:     source,
			Source:   "path",
		}
		plan, err := NewVcpkg().PlanAdopt(ctx, rt, inst, domain.AdoptRequest{})
		if err != nil {
			t.Fatalf("PlanAdopt: %v", err)
		}
		target := filepath.Join(rt.Paths.ManagedDir, domain.ProviderVcpkg, "2024.01.12")
		if plan.Target.Details["tag"] != "2024.01.12" {
			t.Fatalf("details = %v, want tag", plan.Target.Details)
		}
		if plan.Target.Activation == nil || plan.Target.Activation.Env["VCPKG_ROOT"] != target || len(plan.Target.Activation.PathDirs) != 1 || !core.SamePath(plan.Target.Activation.PathDirs[0], target) {
			t.Fatalf("activation = %+v", plan.Target.Activation)
		}
		if _, err := os.Lstat(target); !os.IsNotExist(err) {
			t.Fatalf("planning created target: %v", err)
		}
	})
}

func TestPlanAdoptBuildToolsRejectsInvalid(t *testing.T) {
	rt, _ := newTestRuntime(t, &fakeExecutor{})
	rt.GOOS = "windows"
	ctx := context.Background()
	provider := NewCMake()

	source := filepath.Join(t.TempDir(), "cmake")
	writeFile(t, filepath.Join(source, "bin", "cmake.exe"), "stub")
	base := domain.Installation{
		Provider: domain.ProviderCMake,
		Version:  "3.30.1",
		Path:     source,
		Source:   "path",
	}

	managed := base
	managed.Managed = true
	if _, err := provider.PlanAdopt(ctx, rt, managed, domain.AdoptRequest{}); err == nil || !strings.Contains(err.Error(), "已由 Lambda 托管") {
		t.Fatalf("managed error = %v", err)
	}
	unknown := base
	unknown.Version = unknownVer
	if _, err := provider.PlanAdopt(ctx, rt, unknown, domain.AdoptRequest{}); err == nil || !strings.Contains(err.Error(), "无法确定有效") {
		t.Fatalf("unknown version error = %v", err)
	}
	missingExe := base
	missingExe.Path = filepath.Join(t.TempDir(), "empty")
	if err := os.MkdirAll(missingExe.Path, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := provider.PlanAdopt(ctx, rt, missingExe, domain.AdoptRequest{}); err == nil || !strings.Contains(err.Error(), "无法定位") {
		t.Fatalf("missing exe error = %v", err)
	}
}
