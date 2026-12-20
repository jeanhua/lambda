package java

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

func TestPlanAdoptJava(t *testing.T) {
	fake := &fakeExecutor{}
	rt, _, _ := newTestRuntime(t, fake)
	goos := goosOf(rt)
	source := filepath.Join(t.TempDir(), "jdk-21.0.2+13")
	exe := filepath.Join(source, "bin", exeName(goos, "java"))
	writeFile(t, exe, "stub-java")
	inst := domain.Installation{
		ID:         "java-external",
		Provider:   domain.ProviderJava,
		Name:       "Temurin 21",
		Version:    "21.0.2+13",
		Path:       source,
		Executable: exe,
		Source:     "path",
	}
	adopter, ok := New().(core.Adopter)
	if !ok {
		t.Fatal("java provider does not implement core.Adopter")
	}
	target := filepath.Join(rt.Paths.ManagedDir, "java", safeDirName("21.0.2+13"))
	plan, err := adopter.PlanAdopt(context.Background(), rt, inst, domain.AdoptRequest{RemoveSource: true})
	if err != nil {
		t.Fatalf("PlanAdopt: %v", err)
	}
	if plan.Target == nil || !core.SamePath(plan.Target.Path, target) {
		t.Fatalf("target = %+v, want %s", plan.Target, target)
	}
	if plan.Target.Activation == nil || plan.Target.Activation.Env["JAVA_HOME"] != target {
		t.Fatalf("activation = %+v", plan.Target.Activation)
	}
	if !plan.Destructive {
		t.Fatal("RemoveSource plan must be destructive")
	}
	if _, err := os.Lstat(target); !os.IsNotExist(err) {
		t.Fatalf("planning created target: %v", err)
	}
	if _, err := plan.Apply(context.Background(), planner.NopReporter{}); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if _, err := os.Stat(filepath.Join(target, "bin", exeName(goos, "java"))); err != nil {
		t.Fatalf("managed java executable missing: %v", err)
	}
	if _, err := os.Lstat(source); !os.IsNotExist(err) {
		t.Fatalf("source not removed: %v", err)
	}

	bad := inst
	bad.Version = "bad version"
	if _, err := adopter.PlanAdopt(context.Background(), rt, bad, domain.AdoptRequest{}); err == nil || !strings.Contains(err.Error(), "版本号") {
		t.Fatalf("invalid version error = %v", err)
	}
	other := inst
	other.Provider = domain.ProviderGo
	if _, err := adopter.PlanAdopt(context.Background(), rt, other, domain.AdoptRequest{}); err == nil {
		t.Fatalf("other provider should be rejected")
	}
	managed := inst
	managed.Managed = true
	if _, err := adopter.PlanAdopt(context.Background(), rt, managed, domain.AdoptRequest{}); err == nil || !strings.Contains(err.Error(), "托管") {
		t.Fatalf("managed install error = %v", err)
	}
}
