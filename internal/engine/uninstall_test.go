package engine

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

func TestPlanUninstallAllowsManualGuidanceForNonManaged(t *testing.T) {
	ctx := context.Background()
	external := filepath.Join(t.TempDir(), "external-fake")
	if err := os.MkdirAll(external, 0o755); err != nil {
		t.Fatal(err)
	}
	inst := domain.Installation{
		ID:       core.InstallationID("fake", core.CanonicalPath(external)),
		Provider: "fake",
		Name:     "Fake 1.0.0",
		Version:  "1.0.0",
		Path:     external,
		Source:   "system",
		Managed:  false,
	}

	provider := &fakeProvider{id: "fake", name: "Fake"}
	provider.detectFn = func(ctx context.Context, rt *core.Runtime) (domain.Detection, error) {
		return domain.Detection{Provider: "fake", Found: true, Installations: []domain.Installation{inst}}, nil
	}
	provider.planUninstallFn = func(ctx context.Context, rt *core.Runtime, got domain.Installation) (*planner.Plan, error) {
		if got.Managed {
			return nil, errors.New("unexpected managed installation")
		}
		return planner.ManualPlan(domain.Plan{
			Provider: "fake",
			Title:    "手动卸载 Fake 1.0.0",
		}, []string{"echo remove " + got.Path}, "手动卸载指引"), nil
	}
	eng, _, _, _ := newTestEngine(t, provider)

	plan, err := eng.PlanUninstall(ctx, "fake", inst.ID)
	if err != nil {
		t.Fatalf("PlanUninstall: %v", err)
	}
	if !plan.Manual || !plan.Destructive || plan.Operation != "uninstall" || plan.Provider != "fake" {
		t.Fatalf("plan metadata = %+v", plan)
	}
	if len(plan.Commands) != 1 || !strings.Contains(plan.Commands[0], external) {
		t.Fatalf("plan commands = %v", plan.Commands)
	}
	if _, err := eng.Apply(ctx, plan.ID); err == nil {
		t.Fatal("manual plan Apply should return ErrManualAction")
	} else {
		var me planner.ErrManualAction
		if !errors.As(err, &me) {
			t.Fatalf("Apply error = %T %v, want ErrManualAction", err, err)
		}
	}
	if _, err := eng.ApplyAndWait(ctx, plan.ID); err == nil {
		t.Fatal("manual plan ApplyAndWait should return ErrManualAction")
	}
	if _, err := os.Stat(external); err != nil {
		t.Errorf("manual plan must not delete path: %v", err)
	}

	// Selected installations are refused before the provider runs.
	selected := inst
	selected.Selected = true
	provider.detectFn = func(ctx context.Context, rt *core.Runtime) (domain.Detection, error) {
		return domain.Detection{Provider: "fake", Found: true, Installations: []domain.Installation{selected}}, nil
	}
	if _, err := eng.PlanUninstall(ctx, "fake", inst.ID); err == nil || !strings.Contains(err.Error(), "已被 Lambda 激活") {
		t.Fatalf("selected uninstall error = %v", err)
	}

	// A provider cannot bypass the engine guard by returning an automatic plan
	// for a non-managed installation.
	forged := &fakeProvider{id: "forged", name: "Forged"}
	forgedInst := inst
	forgedInst.Provider = "forged"
	forgedInst.ID = core.InstallationID("forged", core.CanonicalPath(external))
	forged.detectFn = func(ctx context.Context, rt *core.Runtime) (domain.Detection, error) {
		return domain.Detection{Provider: "forged", Found: true, Installations: []domain.Installation{forgedInst}}, nil
	}
	forged.planUninstallFn = func(ctx context.Context, rt *core.Runtime, got domain.Installation) (*planner.Plan, error) {
		return planner.New(domain.Plan{Provider: "forged", Operation: "uninstall", Title: "删除"}, nil), nil
	}
	eng2, _, _, _ := newTestEngine(t, forged)
	if _, err := eng2.PlanUninstall(ctx, "forged", forgedInst.ID); err == nil || !strings.Contains(err.Error(), "仅支持自动卸载") {
		t.Fatalf("forged non-managed plan error = %v", err)
	}
}
