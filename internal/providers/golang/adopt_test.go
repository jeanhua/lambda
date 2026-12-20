package golang

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
	"github.com/jeanhua/lambda/internal/planner"
)

func TestPlanAdoptGo(t *testing.T) {
	rt := newTestRuntime(t, &fakeExecutor{lookErr: errors.New("not found")}, nil)
	source := filepath.Join(t.TempDir(), "external-go")
	writeTestFile(t, filepath.Join(source, "bin", "go.exe"), "stub-go")
	writeTestFile(t, filepath.Join(source, "VERSION"), "go1.24.0\n")
	inst := domain.Installation{
		ID:         "go-external",
		Provider:   domain.ProviderGo,
		Name:       "Go 1.24.0",
		Version:    "go1.24.0",
		Path:       source,
		Executable: filepath.Join(source, "bin", "go.exe"),
		Source:     "path",
	}
	adopter, ok := New().(core.Adopter)
	if !ok {
		t.Fatal("go provider does not implement core.Adopter")
	}
	target := filepath.Join(rt.Paths.ManagedDir, "go", "1.24.0")
	plan, err := adopter.PlanAdopt(context.Background(), rt, inst, domain.AdoptRequest{RemoveSource: true})
	if err != nil {
		t.Fatalf("PlanAdopt: %v", err)
	}
	if plan.Target == nil || !core.SamePath(plan.Target.Path, target) {
		t.Fatalf("target = %+v, want %s", plan.Target, target)
	}
	if len(plan.Target.Activation.PathDirs) != 1 || !core.SamePath(plan.Target.Activation.PathDirs[0], filepath.Join(target, "bin")) {
		t.Fatalf("activation = %+v", plan.Target.Activation)
	}
	if plan.Target.Activation.Env["GOROOT"] != target {
		t.Fatalf("GOROOT = %q", plan.Target.Activation.Env["GOROOT"])
	}
	if !plan.Destructive {
		t.Fatal("RemoveSource plan must be destructive")
	}
	if _, err := os.Lstat(target); !os.IsNotExist(err) {
		t.Fatalf("planning created target: %v", err)
	}
	if _, err := os.Stat(source); err != nil {
		t.Fatalf("planning changed source: %v", err)
	}
	if _, err := plan.Apply(context.Background(), planner.NopReporter{}); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if info, err := os.Stat(filepath.Join(target, "bin", "go.exe")); err != nil || info.IsDir() {
		t.Fatalf("managed go executable = (%v, %v)", info, err)
	}
	if _, err := os.Lstat(source); !os.IsNotExist(err) {
		t.Fatalf("source not removed: %v", err)
	}

	// An existing managed target must be rejected during planning.
	source2 := filepath.Join(t.TempDir(), "external-go-2")
	writeTestFile(t, filepath.Join(source2, "bin", "go.exe"), "stub-go-2")
	inst2 := inst
	inst2.Path = source2
	inst2.Executable = filepath.Join(source2, "bin", "go.exe")
	if _, err := adopter.PlanAdopt(context.Background(), rt, inst2, domain.AdoptRequest{}); err == nil || !strings.Contains(err.Error(), "已存在") {
		t.Fatalf("target conflict error = %v", err)
	}

	// Managed installations, other providers and invalid versions are rejected.
	managed := inst
	managed.Managed = true
	if _, err := adopter.PlanAdopt(context.Background(), rt, managed, domain.AdoptRequest{}); err == nil || !strings.Contains(err.Error(), "托管") {
		t.Fatalf("managed install error = %v", err)
	}
	other := inst
	other.Provider = domain.ProviderNode
	if _, err := adopter.PlanAdopt(context.Background(), rt, other, domain.AdoptRequest{}); err == nil {
		t.Fatalf("other provider should be rejected")
	}
	badVersion := inst
	badVersion.Version = "../1.24"
	if _, err := adopter.PlanAdopt(context.Background(), rt, badVersion, domain.AdoptRequest{}); err == nil {
		t.Fatalf("invalid version should be rejected")
	}
}
