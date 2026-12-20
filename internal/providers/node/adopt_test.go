package node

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

func TestPlanAdoptNode(t *testing.T) {
	rt, _ := newTestRuntime(t, nil)
	goos := normalizeGOOS(rt.GOOS)
	source := filepath.Join(t.TempDir(), "external-node")
	exe := nodeExecutable(source, goos)
	writeFile(t, exe, "stub-node")
	inst := domain.Installation{
		ID:         "node-external",
		Provider:   domain.ProviderNode,
		Name:       "Node.js",
		Version:    "v22.1.0",
		Path:       source,
		Executable: exe,
		Source:     "path",
	}
	adopter, ok := New().(core.Adopter)
	if !ok {
		t.Fatal("node provider does not implement core.Adopter")
	}
	target := filepath.Join(managedRoot(rt), "22.1.0")
	plan, err := adopter.PlanAdopt(context.Background(), rt, inst, domain.AdoptRequest{})
	if err != nil {
		t.Fatalf("PlanAdopt: %v", err)
	}
	if plan.Target == nil || !core.SamePath(plan.Target.Path, target) {
		t.Fatalf("target = %+v, want %s", plan.Target, target)
	}
	if len(plan.Target.Activation.PathDirs) != 1 || !core.SamePath(plan.Target.Activation.PathDirs[0], nodeBinDir(target, goos)) {
		t.Fatalf("activation = %+v", plan.Target.Activation)
	}
	if _, err := os.Lstat(target); !os.IsNotExist(err) {
		t.Fatalf("planning created target: %v", err)
	}
	if _, err := plan.Apply(context.Background(), planner.NopReporter{}); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if _, err := os.Stat(nodeExecutable(target, goos)); err != nil {
		t.Fatalf("managed node executable missing: %v", err)
	}
	if _, err := os.Stat(exe); err != nil {
		t.Fatalf("source should be preserved: %v", err)
	}

	bad := inst
	bad.Version = "latest"
	if _, err := adopter.PlanAdopt(context.Background(), rt, bad, domain.AdoptRequest{}); err == nil || !strings.Contains(err.Error(), "版本号") {
		t.Fatalf("invalid version error = %v", err)
	}
	// Existing target must be rejected during planning.
	source2 := filepath.Join(t.TempDir(), "external-node-2")
	exe2 := nodeExecutable(source2, goos)
	writeFile(t, exe2, "stub-node-2")
	inst2 := inst
	inst2.Path = source2
	inst2.Executable = exe2
	if _, err := adopter.PlanAdopt(context.Background(), rt, inst2, domain.AdoptRequest{}); err == nil || !strings.Contains(err.Error(), "已存在") {
		t.Fatalf("target conflict error = %v", err)
	}
}
