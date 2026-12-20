package dotnet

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

func TestPlanAdoptDotnet(t *testing.T) {
	rt, _ := newTestRuntime(t, &fakeExecutor{}, nil)
	goos := effectiveGOOS(rt)
	source := filepath.Join(t.TempDir(), "external-dotnet")
	makeDotnetRoot(t, source, goos)
	inst := domain.Installation{
		ID:         "dotnet-external",
		Provider:   domain.ProviderDotnet,
		Name:       ".NET SDK 8.0.100",
		Version:    "8.0.100",
		Path:       source,
		Executable: "",
		Source:     "path",
	}
	adopter, ok := New().(core.Adopter)
	if !ok {
		t.Fatal("dotnet provider does not implement core.Adopter")
	}
	target := filepath.Join(rt.Paths.ManagedDir, "dotnet", "8.0.100")
	plan, err := adopter.PlanAdopt(context.Background(), rt, inst, domain.AdoptRequest{})
	if err != nil {
		t.Fatalf("PlanAdopt: %v", err)
	}
	if plan.Target == nil || !core.SamePath(plan.Target.Path, target) {
		t.Fatalf("target = %+v, want %s", plan.Target, target)
	}
	if plan.Target.Activation == nil || plan.Target.Activation.Env["DOTNET_ROOT"] != target {
		t.Fatalf("activation = %+v", plan.Target.Activation)
	}
	if _, err := plan.Apply(context.Background(), planner.NopReporter{}); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if _, err := os.Stat(plan.Target.Executable); err != nil {
		t.Fatalf("managed dotnet executable missing: %v", err)
	}
	if _, err := os.Stat(source); err != nil {
		t.Fatalf("source should be preserved: %v", err)
	}

	bad := inst
	bad.Version = "not-a-version"
	if _, err := adopter.PlanAdopt(context.Background(), rt, bad, domain.AdoptRequest{}); err == nil || !strings.Contains(err.Error(), "版本号") {
		t.Fatalf("invalid version error = %v", err)
	}
	empty := filepath.Join(t.TempDir(), "empty-dotnet")
	if err := os.MkdirAll(empty, 0o755); err != nil {
		t.Fatal(err)
	}
	missing := inst
	missing.Path = empty
	missing.Version = "9.0.100"
	if _, err := adopter.PlanAdopt(context.Background(), rt, missing, domain.AdoptRequest{}); err == nil || !strings.Contains(err.Error(), "可执行文件") {
		t.Fatalf("missing executable error = %v", err)
	}
}
