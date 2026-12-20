package flutter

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

func TestPlanAdoptFlutter(t *testing.T) {
	rt, _ := newTestRuntime(t, &fakeExecutor{}, nil)
	goos := effectiveGOOS(rt)
	source := filepath.Join(t.TempDir(), "external-flutter")
	launcher := filepath.Join(source, "bin", "flutter")
	if isWindows(goos) {
		launcher = filepath.Join(source, "bin", "flutter.bat")
	}
	writeTestFile(t, launcher, "stub-flutter")
	inst := domain.Installation{
		ID:         "flutter-external",
		Provider:   domain.ProviderFlutter,
		Name:       "Flutter 3.24.5",
		Version:    "Flutter 3.24.5",
		Path:       source,
		Executable: launcher,
		Source:     "path",
	}
	adopter, ok := New().(core.Adopter)
	if !ok {
		t.Fatal("flutter provider does not implement core.Adopter")
	}
	target := filepath.Join(rt.Paths.ManagedDir, "flutter", "3.24.5")
	plan, err := adopter.PlanAdopt(context.Background(), rt, inst, domain.AdoptRequest{RemoveSource: true})
	if err != nil {
		t.Fatalf("PlanAdopt: %v", err)
	}
	if plan.Target == nil || !core.SamePath(plan.Target.Path, target) {
		t.Fatalf("target = %+v, want %s", plan.Target, target)
	}
	if plan.Target.Activation == nil || len(plan.Target.Activation.PathDirs) != 1 || !core.SamePath(plan.Target.Activation.PathDirs[0], flutterBinDir(target)) {
		t.Fatalf("activation = %+v", plan.Target.Activation)
	}
	if _, err := plan.Apply(context.Background(), planner.NopReporter{}); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if _, err := os.Stat(filepath.Join(flutterBinDir(target), filepath.Base(launcher))); err != nil {
		t.Fatalf("managed flutter launcher missing: %v", err)
	}
	if _, err := os.Lstat(source); !os.IsNotExist(err) {
		t.Fatalf("source not removed: %v", err)
	}

	bad := inst
	bad.Version = "stable"
	if _, err := adopter.PlanAdopt(context.Background(), rt, bad, domain.AdoptRequest{}); err == nil || !strings.Contains(err.Error(), "版本号") {
		t.Fatalf("invalid version error = %v", err)
	}
	empty := filepath.Join(t.TempDir(), "empty-flutter")
	if err := os.MkdirAll(empty, 0o755); err != nil {
		t.Fatal(err)
	}
	missing := inst
	missing.Path = empty
	missing.Executable = ""
	missing.Version = "3.24.6"
	if _, err := adopter.PlanAdopt(context.Background(), rt, missing, domain.AdoptRequest{}); err == nil || !strings.Contains(err.Error(), "Flutter") {
		t.Fatalf("missing launcher error = %v", err)
	}
}
