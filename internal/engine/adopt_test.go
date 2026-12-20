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
	"github.com/jeanhua/lambda/internal/store"
)

type plainOnlyProvider struct{}

func (plainOnlyProvider) Info() domain.ProviderInfo {
	return domain.ProviderInfo{ID: "plain", Name: "Plain"}
}
func (plainOnlyProvider) Detect(context.Context, *core.Runtime) (domain.Detection, error) {
	return domain.Detection{Provider: "plain", Installations: []domain.Installation{}}, nil
}

type adoptFixture struct {
	eng      *Engine
	prov     *fakeProvider
	store    *store.Store
	env      *fakeEnv
	external string
	inst     domain.Installation
	reqs     []domain.AdoptRequest
}

func newAdoptFixture(t *testing.T) *adoptFixture {
	t.Helper()
	externalBase := t.TempDir()
	external := filepath.Join(externalBase, "external")
	if err := os.MkdirAll(filepath.Join(external, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(external, "bin", "fake.exe")
	if err := os.WriteFile(exe, []byte("external-tool"), 0o755); err != nil {
		t.Fatal(err)
	}
	inst := domain.Installation{
		ID:         "fake-external",
		Provider:   "fake",
		Name:       "Fake 1.0.0",
		Version:    "1.0.0",
		RawVersion: "fake 1.0.0",
		Path:       external,
		Executable: exe,
		Source:     "path",
		Managed:    false,
		Activation: &domain.Activation{PathDirs: []string{filepath.Join(external, "bin")}},
	}
	f := &adoptFixture{external: external, inst: inst}
	f.prov = &fakeProvider{id: "fake", name: "Fake"}
	f.prov.detectFn = func(ctx context.Context, rt *core.Runtime) (domain.Detection, error) {
		det := domain.Detection{Provider: "fake", Installations: []domain.Installation{inst}}
		target := filepath.Join(rt.Paths.ManagedDir, "fake", "1.0.0")
		if info, err := os.Stat(target); err == nil && info.IsDir() {
			managed := domain.Installation{
				ID:       core.InstallationID("fake", core.CanonicalPath(target)),
				Provider: "fake",
				Name:     "Fake 1.0.0",
				Version:  "1.0.0",
				Path:     target,
				Source:   "managed",
				Managed:  true,
			}
			det.Installations = append(det.Installations, managed)
		}
		return det, nil
	}
	f.prov.planAdoptFn = func(ctx context.Context, rt *core.Runtime, got domain.Installation, req domain.AdoptRequest) (*planner.Plan, error) {
		f.reqs = append(f.reqs, req)
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		target := filepath.Join(rt.Paths.ManagedDir, "fake", "1.0.0")
		bin := filepath.Join(target, "bin")
		exe := filepath.Join(bin, "fake.exe")
		plan := planner.New(domain.Plan{
			Provider:          "fake",
			Operation:         "adopt",
			Title:             "将 Fake 1.0.0 转入 Lambda 托管",
			Summary:           "模拟转入方案",
			Steps:             []domain.PlanStep{planner.Step("复制到托管目录", "copy", target, "medium", "模拟复制")},
			Warnings:          []string{"使用独立的托管目录。"},
			TargetDescription: target,
		}, func(ctx context.Context, rep planner.Reporter) (domain.PlanResult, error) {
			if err := os.MkdirAll(bin, 0o755); err != nil {
				return domain.PlanResult{}, err
			}
			if err := os.WriteFile(exe, []byte("managed-tool"), 0o755); err != nil {
				return domain.PlanResult{}, err
			}
			changed := []string{target}
			msg := "Fake 1.0.0 已转入托管"
			if req.RemoveSource {
				if err := os.RemoveAll(got.Path); err != nil {
					return domain.PlanResult{}, err
				}
				changed = append(changed, got.Path)
				msg += "，原安装目录已删除"
			}
			return domain.PlanResult{Message: msg, ChangedPaths: changed}, nil
		})
		plan.Target = &domain.Installation{
			Provider:   "fake",
			Name:       "Fake 1.0.0",
			Version:    "1.0.0",
			Path:       target,
			Executable: exe,
			Activation: &domain.Activation{
				PathDirs: []string{bin},
				Env:      map[string]string{"FAKE_HOME": target},
			},
		}
		return plan, nil
	}
	var st *store.Store
	var fe *fakeEnv
	var paths core.Paths
	f.eng, st, fe, paths = newTestEngine(t, f.prov)
	_ = paths
	f.store = st
	f.env = fe
	return f
}

func (f *adoptFixture) target() string {
	return filepath.Join(f.eng.Runtime.Paths.ManagedDir, "fake", "1.0.0")
}

func TestPlanAdoptIsReadOnlyAndApplyActivates(t *testing.T) {
	f := newAdoptFixture(t)
	ctx := context.Background()
	plan, err := f.eng.PlanAdopt(ctx, domain.AdoptRequest{
		Provider:       "fake",
		InstallationID: "fake-external",
		RemoveSource:   true,
		Activate:       true,
	})
	if err != nil {
		t.Fatalf("PlanAdopt: %v", err)
	}
	if plan.Operation != "adopt" || !plan.Destructive {
		t.Fatalf("plan = %+v", plan)
	}
	if !plan.RequiresRestart {
		t.Fatalf("plan with activation must require restart")
	}
	foundActivate := false
	for _, step := range plan.Steps {
		if step.Title == "激活安装" {
			foundActivate = true
		}
	}
	if !foundActivate {
		t.Fatalf("activation step missing: %+v", plan.Steps)
	}
	// Planning must be strictly read-only.
	if _, err := os.Stat(filepath.Join(f.external, "bin", "fake.exe")); err != nil {
		t.Fatalf("external source modified during planning: %v", err)
	}
	if _, err := os.Lstat(f.target()); !os.IsNotExist(err) {
		t.Fatalf("planning created managed target: %v", err)
	}
	if len(f.reqs) != 1 || !f.reqs[0].RemoveSource || !f.reqs[0].Activate {
		t.Fatalf("provider requests = %+v", f.reqs)
	}
	stored, err := f.eng.lookupPlan(plan.ID)
	if err != nil {
		t.Fatalf("lookupPlan: %v", err)
	}
	if stored.Target == nil || !stored.Target.Managed || stored.Target.Source != "managed" {
		t.Fatalf("plan target normalization = %+v", stored.Target)
	}
	if stored.Target.ID == "" || stored.Target.Provider != "fake" {
		t.Fatalf("plan target identity = %+v", stored.Target)
	}

	task, err := f.eng.ApplyAndWait(ctx, plan.ID)
	if err != nil {
		t.Fatalf("ApplyAndWait: %v", err)
	}
	if task.Status != domain.TaskSucceeded {
		t.Fatalf("task = %+v", task)
	}
	if _, err := os.Stat(filepath.Join(f.target(), "bin", "fake.exe")); err != nil {
		t.Fatalf("managed executable missing: %v", err)
	}
	if _, err := os.Lstat(f.external); !os.IsNotExist(err) {
		t.Fatalf("source should be deleted after RemoveSource apply: %v", err)
	}
	sel, ok := f.store.Snapshot().Selections["fake"]
	if !ok {
		t.Fatalf("selection not recorded after activation")
	}
	if sel.Path != f.target() || !core.SamePath(sel.Path, f.target()) {
		t.Fatalf("selection path = %q, want %q", sel.Path, f.target())
	}
	if f.env.count() != 1 {
		t.Fatalf("env applies = %d, want 1", f.env.count())
	}
	update := f.env.last()
	if !strings.Contains(strings.Join(update.PathPrepend, "\n"), filepath.Join(f.target(), "bin")) {
		t.Fatalf("PATH prepend = %v", update.PathPrepend)
	}
	if update.Set["FAKE_HOME"] != f.target() {
		t.Fatalf("env set = %v", update.Set)
	}
}

func TestPlanAdoptWithoutActivateAndRemoveSourceWarnings(t *testing.T) {
	f := newAdoptFixture(t)
	// Mark the external installation active to exercise the deletion warning.
	f.prov.detectFn = func(ctx context.Context, rt *core.Runtime) (domain.Detection, error) {
		inst := f.inst
		inst.Active = true
		return domain.Detection{Provider: "fake", Installations: []domain.Installation{inst}}, nil
	}
	plan, err := f.eng.PlanAdopt(context.Background(), domain.AdoptRequest{
		Provider:       "fake",
		InstallationID: "fake-external",
		RemoveSource:   true,
	})
	if err != nil {
		t.Fatalf("PlanAdopt: %v", err)
	}
	if !plan.Destructive {
		t.Fatalf("RemoveSource plan must be destructive")
	}
	if plan.RequiresRestart {
		t.Fatalf("plan without activation request must not require restart")
	}
	for _, step := range plan.Steps {
		if step.Title == "激活安装" {
			t.Fatalf("unexpected activation step: %+v", plan.Steps)
		}
	}
	joinedWarnings := strings.Join(plan.Warnings, "\n")
	if !strings.Contains(joinedWarnings, "PATH") || !strings.Contains(joinedWarnings, "删除原目录") {
		t.Fatalf("expected active-install warning, warnings = %v", plan.Warnings)
	}
}

func TestPlanAdoptPreservesSelectedInstallation(t *testing.T) {
	f := newAdoptFixture(t)
	inst := f.inst
	if err := f.store.Mutate(func(state *store.State) error {
		state.Selections["fake"] = inst
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	plan, err := f.eng.PlanAdopt(context.Background(), domain.AdoptRequest{
		Provider:       "fake",
		InstallationID: "fake-external",
	})
	if err != nil {
		t.Fatalf("PlanAdopt: %v", err)
	}
	if !plan.RequiresRestart {
		t.Fatalf("adopting the selected installation must re-activate the managed target")
	}
	found := false
	for _, step := range plan.Steps {
		if step.Title == "激活安装" {
			found = true
		}
	}
	if !found {
		t.Fatalf("activation step missing: %+v", plan.Steps)
	}
}

func TestPlanAdoptRejectsManagedInstallation(t *testing.T) {
	f := newAdoptFixture(t)
	managedPath := filepath.Join(f.eng.Runtime.Paths.ManagedDir, "fake", "1.0.0")
	f.prov.detectFn = func(ctx context.Context, rt *core.Runtime) (domain.Detection, error) {
		return domain.Detection{Provider: "fake", Installations: []domain.Installation{{
			ID:       "fake-managed",
			Provider: "fake",
			Name:     "Fake",
			Version:  "1.0.0",
			Path:     managedPath,
			Source:   "managed",
			Managed:  true,
		}}}, nil
	}
	if _, err := f.eng.PlanAdopt(context.Background(), domain.AdoptRequest{Provider: "fake", InstallationID: "fake-managed"}); err == nil || !strings.Contains(err.Error(), "托管") {
		t.Fatalf("managed adopt error = %v", err)
	}
	// Even a mislabeled installation located under the managed directory is rejected.
	f.prov.detectFn = func(ctx context.Context, rt *core.Runtime) (domain.Detection, error) {
		return domain.Detection{Provider: "fake", Installations: []domain.Installation{{
			ID:   "fake-inside",
			Path: managedPath,
		}}}, nil
	}
	if _, err := f.eng.PlanAdopt(context.Background(), domain.AdoptRequest{Provider: "fake", InstallationID: "fake-inside"}); err == nil || !strings.Contains(err.Error(), "托管") {
		t.Fatalf("inside-managed adopt error = %v", err)
	}
}

func TestPlanAdoptValidationErrors(t *testing.T) {
	f := newAdoptFixture(t)
	ctx := context.Background()
	if _, err := f.eng.PlanAdopt(ctx, domain.AdoptRequest{Provider: "fake", InstallationID: "  "}); err == nil || !strings.Contains(err.Error(), "安装 ID") {
		t.Fatalf("empty installation ID error = %v", err)
	}
	if _, err := f.eng.PlanAdopt(ctx, domain.AdoptRequest{Provider: "missing", InstallationID: "x"}); err == nil {
		t.Fatalf("unknown provider should fail")
	}
	if _, err := f.eng.PlanAdopt(ctx, domain.AdoptRequest{Provider: "fake", InstallationID: "no-such"}); err == nil || !strings.Contains(err.Error(), "未找到安装") {
		t.Fatalf("missing installation error = %v", err)
	}

	plainEng, _, _, _ := newTestEngine(t, plainOnlyProvider{})
	if _, err := plainEng.PlanAdopt(ctx, domain.AdoptRequest{Provider: "plain", InstallationID: "x"}); err == nil || !strings.Contains(err.Error(), "不支持转入托管") {
		t.Fatalf("non-adopter error = %v", err)
	}
}

func TestPlanAdoptRejectsInvalidProviderPlan(t *testing.T) {
	f := newAdoptFixture(t)
	ctx := context.Background()
	outsideTarget := filepath.Join(t.TempDir(), "outside")
	f.prov.planAdoptFn = func(ctx context.Context, rt *core.Runtime, inst domain.Installation, req domain.AdoptRequest) (*planner.Plan, error) {
		plan := planner.New(domain.Plan{Provider: "fake", Operation: "adopt", Title: "bad"}, nil)
		plan.Target = &domain.Installation{Provider: "fake", Path: outsideTarget}
		return plan, nil
	}
	if _, err := f.eng.PlanAdopt(ctx, domain.AdoptRequest{Provider: "fake", InstallationID: "fake-external"}); err == nil || !strings.Contains(err.Error(), "托管目录") {
		t.Fatalf("outside target error = %v", err)
	}

	f.prov.planAdoptFn = func(ctx context.Context, rt *core.Runtime, inst domain.Installation, req domain.AdoptRequest) (*planner.Plan, error) {
		return planner.New(domain.Plan{Provider: "fake", Operation: "adopt", Title: "bad"}, nil), nil
	}
	if _, err := f.eng.PlanAdopt(ctx, domain.AdoptRequest{Provider: "fake", InstallationID: "fake-external"}); err == nil || !strings.Contains(err.Error(), "缺少目标安装") {
		t.Fatalf("missing target error = %v", err)
	}

	f.prov.planAdoptFn = func(ctx context.Context, rt *core.Runtime, inst domain.Installation, req domain.AdoptRequest) (*planner.Plan, error) {
		return nil, nil
	}
	if _, err := f.eng.PlanAdopt(ctx, domain.AdoptRequest{Provider: "fake", InstallationID: "fake-external"}); err == nil || !strings.Contains(err.Error(), "未返回") {
		t.Fatalf("nil plan error = %v", err)
	}

	f.prov.planAdoptFn = func(ctx context.Context, rt *core.Runtime, inst domain.Installation, req domain.AdoptRequest) (*planner.Plan, error) {
		return nil, errors.New("provider boom")
	}
	if _, err := f.eng.PlanAdopt(ctx, domain.AdoptRequest{Provider: "fake", InstallationID: "fake-external"}); err == nil || !strings.Contains(err.Error(), "provider boom") {
		t.Fatalf("provider error = %v", err)
	}
}

func TestPlanAdoptNormalizesProviderMetadataAndDestructive(t *testing.T) {
	f := newAdoptFixture(t)
	target := filepath.Join(f.eng.Runtime.Paths.ManagedDir, "fake", "2.0.0")
	f.prov.planAdoptFn = func(ctx context.Context, rt *core.Runtime, inst domain.Installation, req domain.AdoptRequest) (*planner.Plan, error) {
		plan := planner.New(domain.Plan{Title: "转入"}, nil)
		plan.Target = &domain.Installation{
			Name: "Fake 2.0.0",
			Path: target,
			Activation: &domain.Activation{
				PathDirs: []string{filepath.Join(target, "bin")},
			},
		}
		return plan, nil
	}
	plan, err := f.eng.PlanAdopt(context.Background(), domain.AdoptRequest{
		Provider:       "fake",
		InstallationID: "fake-external",
		RemoveSource:   true,
	})
	if err != nil {
		t.Fatalf("PlanAdopt: %v", err)
	}
	if plan.Operation != "adopt" || plan.Provider != "fake" {
		t.Fatalf("plan metadata = %+v", plan)
	}
	if !plan.Destructive {
		t.Fatalf("engine must mark RemoveSource plans destructive")
	}
	stored, err := f.eng.lookupPlan(plan.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.Target.Provider != "fake" || stored.Target.ID == "" || stored.Target.Source != "managed" || !stored.Target.Managed {
		t.Fatalf("normalized target = %+v", stored.Target)
	}
	if stored.Target.Activation == nil || len(stored.Target.Activation.PathDirs) != 1 {
		t.Fatalf("target activation = %+v", stored.Target.Activation)
	}
	if plan.RequiresRestart {
		t.Fatalf("ActivateAfter should remain false without request or selection")
	}
}
