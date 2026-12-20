package gittools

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

func TestPlanAdoptGitTools(t *testing.T) {
	rt, _ := newTestRuntime(t, &fakeExecutor{})
	rt.GOOS = "windows"
	ctx := context.Background()

	t.Run("git windows copies tree with warning", func(t *testing.T) {
		source := filepath.Join(t.TempDir(), "git")
		writeFile(t, filepath.Join(source, "cmd", "git.exe"), "stub-git")
		writeFile(t, filepath.Join(source, "etc", "gitconfig"), "[core]")
		inst := domain.Installation{
			ID:         "git-external",
			Provider:   domain.ProviderGit,
			Version:    "2.45.2",
			Path:       source,
			Executable: filepath.Join(source, "cmd", "git.exe"),
			Source:     "path",
		}
		provider := NewGit()
		adopter, ok := core.Provider(provider).(core.Adopter)
		if !ok {
			t.Fatal("git provider does not implement core.Adopter")
		}
		plan, err := adopter.PlanAdopt(ctx, rt, inst, domain.AdoptRequest{RemoveSource: true})
		if err != nil {
			t.Fatalf("PlanAdopt: %v", err)
		}
		target := filepath.Join(rt.Paths.ManagedDir, domain.ProviderGit, "2.45.2")
		if plan.Target == nil || !core.SamePath(plan.Target.Path, target) {
			t.Fatalf("target = %+v, want %s", plan.Target, target)
		}
		if !plan.Destructive {
			t.Fatal("RemoveSource plan must be destructive")
		}
		if !strings.Contains(strings.Join(plan.Warnings, "\n"), "完整复制整个 Git 目录") {
			t.Fatalf("warnings = %v, want full-tree warning", plan.Warnings)
		}
		if plan.Target.Activation == nil || len(plan.Target.Activation.PathDirs) != 1 || !core.SamePath(plan.Target.Activation.PathDirs[0], filepath.Join(target, "cmd")) {
			t.Fatalf("activation = %+v", plan.Target.Activation)
		}
		if _, err := os.Lstat(target); !os.IsNotExist(err) {
			t.Fatalf("planning created target: %v", err)
		}
		if _, err := plan.Apply(ctx, planner.NopReporter{}); err != nil {
			t.Fatalf("Apply: %v", err)
		}
		if _, err := os.Stat(filepath.Join(target, "cmd", "git.exe")); err != nil {
			t.Fatalf("managed git missing: %v", err)
		}
		if _, err := os.Stat(filepath.Join(target, "etc", "gitconfig")); err != nil {
			t.Fatalf("managed git support files missing: %v", err)
		}
		if _, err := os.Lstat(source); !os.IsNotExist(err) {
			t.Fatalf("source should be removed: %v", err)
		}
	})

	t.Run("gh unix bin layout", func(t *testing.T) {
		rt.GOOS = "linux"
		source := filepath.Join(t.TempDir(), "gh")
		writeFile(t, filepath.Join(source, "bin", "gh"), "stub-gh")
		inst := domain.Installation{
			ID:       "gh-external",
			Provider: domain.ProviderGitHubCLI,
			Version:  "2.50.0",
			Path:     source,
			Source:   "path",
		}
		plan, err := NewGitHubCLI().PlanAdopt(ctx, rt, inst, domain.AdoptRequest{})
		if err != nil {
			t.Fatalf("PlanAdopt: %v", err)
		}
		target := filepath.Join(rt.Paths.ManagedDir, domain.ProviderGitHubCLI, "2.50.0")
		if plan.Target == nil || !core.SamePath(plan.Target.Path, target) {
			t.Fatalf("target = %+v, want %s", plan.Target, target)
		}
		warnings := strings.Join(plan.Warnings, "\n")
		if strings.Contains(warnings, "完整复制整个 Git 目录") {
			t.Fatalf("unexpected Git-specific warning: %v", plan.Warnings)
		}
		if !strings.Contains(warnings, "占用额外磁盘空间") {
			t.Fatalf("warnings = %v, want copy space warning", plan.Warnings)
		}
		if plan.Target.Activation == nil || len(plan.Target.Activation.PathDirs) != 1 || !core.SamePath(plan.Target.Activation.PathDirs[0], filepath.Join(target, "bin")) {
			t.Fatalf("activation = %+v", plan.Target.Activation)
		}
		if _, err := plan.Apply(ctx, planner.NopReporter{}); err != nil {
			t.Fatalf("Apply: %v", err)
		}
		if _, err := os.Stat(filepath.Join(target, "bin", "gh")); err != nil {
			t.Fatalf("managed gh missing: %v", err)
		}
		if _, err := os.Stat(filepath.Join(source, "bin", "gh")); err != nil {
			t.Fatalf("source should remain: %v", err)
		}
	})
}

func TestPlanAdoptGitToolsRejectsInvalid(t *testing.T) {
	rt, _ := newTestRuntime(t, &fakeExecutor{})
	rt.GOOS = "windows"
	ctx := context.Background()
	provider := NewGit()
	source := filepath.Join(t.TempDir(), "git")
	writeFile(t, filepath.Join(source, "cmd", "git.exe"), "stub")
	base := domain.Installation{
		Provider: domain.ProviderGit,
		Version:  "2.45.2",
		Path:     source,
		Source:   "path",
	}

	managed := base
	managed.Managed = true
	if _, err := provider.PlanAdopt(ctx, rt, managed, domain.AdoptRequest{}); err == nil || !strings.Contains(err.Error(), "已由 Lambda 托管") {
		t.Fatalf("managed error = %v", err)
	}
	badVersion := base
	badVersion.Version = "../bad"
	if _, err := provider.PlanAdopt(ctx, rt, badVersion, domain.AdoptRequest{}); err == nil || !strings.Contains(err.Error(), "无法确定有效") {
		t.Fatalf("bad version error = %v", err)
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
