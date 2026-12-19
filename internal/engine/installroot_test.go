package engine

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
	"github.com/jeanhua/lambda/internal/planner"
)

func TestInstallPlanRegistersCustomScanDir(t *testing.T) {
	ctx := context.Background()
	customRoot := filepath.Join(t.TempDir(), "custom-fake")
	marker := filepath.Join(customRoot, "1.0.0", "fake")

	provider := &fakeProvider{id: "fake", name: "Fake"}
	provider.planInstallFn = func(ctx context.Context, rt *core.Runtime, req domain.InstallRequest) (*planner.Plan, error) {
		plan := planner.New(domain.Plan{
			Provider:  "fake",
			Operation: "install",
			Title:     "安装 Fake 1.0.0",
			Steps:     []domain.PlanStep{planner.Step("写入文件", "install", customRoot, "low", "模拟安装")},
		}, func(ctx context.Context, rep planner.Reporter) (domain.PlanResult, error) {
			if err := os.MkdirAll(filepath.Dir(marker), 0o755); err != nil {
				return domain.PlanResult{}, err
			}
			if err := os.WriteFile(marker, []byte("fake"), 0o755); err != nil {
				return domain.PlanResult{}, err
			}
			return domain.PlanResult{Message: "ok"}, nil
		})
		plan.RegisterScanDir = customRoot
		plan.Target = &domain.Installation{
			Provider: "fake",
			Name:     "Fake",
			Version:  "1.0.0",
			Path:     filepath.Join(customRoot, "1.0.0"),
			Source:   "custom",
			Managed:  false,
		}
		plan.ActivateAfter = req.Activate
		return plan, nil
	}
	provider.detectFn = func(ctx context.Context, rt *core.Runtime) (domain.Detection, error) {
		det := domain.Detection{Provider: "fake"}
		for _, dir := range rt.ScanDirs("fake") {
			if _, err := os.Stat(filepath.Join(dir, "1.0.0", "fake")); err == nil {
				det.Found = true
				det.Installations = append(det.Installations, domain.Installation{
					ID:       core.InstallationID("fake", core.CanonicalPath(filepath.Join(dir, "1.0.0"))),
					Provider: "fake",
					Name:     "Fake 1.0.0",
					Version:  "1.0.0",
					Path:     filepath.Join(dir, "1.0.0"),
					Source:   "custom",
					Managed:  false,
				})
			}
		}
		return det, nil
	}

	eng, st, _, _ := newTestEngine(t, provider)

	if got := eng.Runtime.ScanDirs("fake"); len(got) != 0 {
		t.Fatalf("unexpected initial scan dirs: %v", got)
	}
	plan, err := eng.PlanInstall(ctx, domain.InstallRequest{Provider: "fake"})
	if err != nil {
		t.Fatalf("PlanInstall: %v", err)
	}
	if _, err := os.Stat(customRoot); !os.IsNotExist(err) {
		t.Fatalf("planning must not create custom root (err=%v)", err)
	}
	if _, err := eng.ApplyAndWait(ctx, plan.ID); err != nil {
		t.Fatalf("ApplyAndWait: %v", err)
	}
	if got := eng.Runtime.ScanDirs("fake"); len(got) != 1 || got[0] != filepath.Clean(customRoot) {
		t.Fatalf("runtime scan dirs = %v", got)
	}
	if got := st.Snapshot().Settings.ScanDirs["fake"]; len(got) != 1 || got[0] != filepath.Clean(customRoot) {
		t.Fatalf("persisted scan dirs = %v", got)
	}
	scan := eng.Scan(ctx)
	if len(scan.Providers) != 1 || !scan.Providers[0].Found || len(scan.Providers[0].Installations) != 1 {
		t.Fatalf("custom install not detected after scan: %+v", scan)
	}
	if got := scan.Providers[0].Installations[0].Path; got != filepath.Join(customRoot, "1.0.0") {
		t.Fatalf("detected path = %q", got)
	}

	// Applying another plan for the same root must not duplicate the entry.
	plan2, err := eng.PlanInstall(ctx, domain.InstallRequest{Provider: "fake"})
	if err != nil {
		t.Fatalf("PlanInstall second: %v", err)
	}
	if _, err := eng.ApplyAndWait(ctx, plan2.ID); err != nil {
		t.Fatalf("ApplyAndWait second: %v", err)
	}
	if got := st.Snapshot().Settings.ScanDirs["fake"]; len(got) != 1 {
		t.Fatalf("duplicate scan dirs persisted: %v", got)
	}

	// A failed plan must not persist its scan dir.
	failDir := filepath.Join(t.TempDir(), "failed-root")
	provider.planInstallFn = func(ctx context.Context, rt *core.Runtime, req domain.InstallRequest) (*planner.Plan, error) {
		failed := planner.New(domain.Plan{
			Provider:  "fake",
			Operation: "install",
			Title:     "安装 Fake 2.0.0",
		}, func(ctx context.Context, rep planner.Reporter) (domain.PlanResult, error) {
			return domain.PlanResult{}, errors.New("模拟失败")
		})
		failed.RegisterScanDir = failDir
		return failed, nil
	}
	failPlan, err := eng.PlanInstall(ctx, domain.InstallRequest{Provider: "fake"})
	if err != nil {
		t.Fatalf("PlanInstall fail case: %v", err)
	}
	if _, err := eng.ApplyAndWait(ctx, failPlan.ID); err == nil {
		t.Fatalf("expected failed apply")
	}
	if got := eng.Runtime.ScanDirs("fake"); len(got) != 1 {
		t.Fatalf("failed plan registered scan dir: %v", got)
	}
}
