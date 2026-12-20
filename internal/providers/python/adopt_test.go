package python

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

func TestPlanAdoptPython(t *testing.T) {
	rt, _ := newTestRuntime(t, &fakeExecutor{}, nil)
	goos := effectiveGOOS(rt)
	source := filepath.Join(t.TempDir(), "external-python")
	makePythonRoot(t, source, goos, false)
	inst := domain.Installation{
		ID:         "python-external",
		Provider:   domain.ProviderPython,
		Name:       "Python 3.12.7",
		Version:    "Python 3.12.7",
		Path:       source,
		Executable: "", // must fall back to executable discovery inside Path
		Source:     "path",
	}
	adopter, ok := New().(core.Adopter)
	if !ok {
		t.Fatal("python provider does not implement core.Adopter")
	}
	target := filepath.Join(rt.Paths.ManagedDir, "python", "3.12.7")
	plan, err := adopter.PlanAdopt(context.Background(), rt, inst, domain.AdoptRequest{RemoveSource: true})
	if err != nil {
		t.Fatalf("PlanAdopt: %v", err)
	}
	if plan.Target == nil || !core.SamePath(plan.Target.Path, target) {
		t.Fatalf("target = %+v, want %s", plan.Target, target)
	}
	if plan.Target.Activation == nil || len(plan.Target.Activation.PathDirs) != 1 {
		t.Fatalf("activation = %+v", plan.Target.Activation)
	}
	if !core.SamePath(plan.Target.Activation.PathDirs[0], filepath.Dir(plan.Target.Executable)) {
		t.Fatalf("activation PATH = %v, executable = %s", plan.Target.Activation.PathDirs, plan.Target.Executable)
	}
	if _, err := plan.Apply(context.Background(), planner.NopReporter{}); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if _, err := os.Stat(plan.Target.Executable); err != nil {
		t.Fatalf("managed python executable missing: %v", err)
	}
	if _, err := os.Lstat(source); !os.IsNotExist(err) {
		t.Fatalf("source not removed: %v", err)
	}

	empty := filepath.Join(t.TempDir(), "empty-python")
	if err := os.MkdirAll(empty, 0o755); err != nil {
		t.Fatal(err)
	}
	missing := inst
	missing.Path = empty
	missing.Version = "3.12.8"
	if _, err := adopter.PlanAdopt(context.Background(), rt, missing, domain.AdoptRequest{}); err == nil || !strings.Contains(err.Error(), "可执行文件") {
		t.Fatalf("missing executable error = %v", err)
	}
	bad := inst
	bad.Version = ""
	if _, err := adopter.PlanAdopt(context.Background(), rt, bad, domain.AdoptRequest{}); err == nil || !strings.Contains(err.Error(), "版本号") {
		t.Fatalf("invalid version error = %v", err)
	}
}
