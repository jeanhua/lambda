package engine

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
	"github.com/jeanhua/lambda/internal/planner"
)

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestDepsScanCleanupQuarantineRestoreWorkspaceAndPackages(t *testing.T) {
	ctx := context.Background()
	var locations []domain.StorageLocation
	var pkg domain.GlobalPackage
	provider := &fakeProvider{id: "fake", name: "Fake"}
	provider.storageFn = func(ctx context.Context, rt *core.Runtime) ([]domain.StorageLocation, error) {
		return append([]domain.StorageLocation{}, locations...), nil
	}
	provider.packagesFn = func(ctx context.Context, rt *core.Runtime) ([]domain.GlobalPackage, error) {
		return []domain.GlobalPackage{pkg}, nil
	}
	provider.planPkgUninstall = func(ctx context.Context, rt *core.Runtime, p domain.GlobalPackage) (*planner.Plan, error) {
		return planner.New(domain.Plan{
			Provider: "fake", Operation: "package.uninstall", Title: "卸载 " + p.Name,
		}, func(ctx context.Context, rep planner.Reporter) (domain.PlanResult, error) {
			if err := os.RemoveAll(p.Path); err != nil {
				return domain.PlanResult{}, err
			}
			return domain.PlanResult{Message: "已卸载 " + p.Name}, nil
		}), nil
	}
	eng, _, _, paths := newTestEngine(t, provider)
	cacheDir := filepath.Join(paths.Home, "npm-cache")
	writeFile(t, filepath.Join(cacheDir, "a.bin"), strings.Repeat("a", 512))
	writeFile(t, filepath.Join(cacheDir, "sub", "b.bin"), strings.Repeat("b", 256))
	pkgDir := filepath.Join(paths.Home, "global", "node_modules", "pkg-a")
	writeFile(t, filepath.Join(pkgDir, "index.js"), "console.log('hi')")
	pkgID := core.PackageID("fake", "npm", "pkg-a", "1.2.3", pkgDir)
	pkg = domain.GlobalPackage{
		ID: pkgID, Provider: "fake", Manager: "npm", Name: "pkg-a", Version: "1.2.3",
		Path: pkgDir, Runtime: filepath.Join(paths.Home, "global"),
	}

	// Workspace roots validation.
	if err := eng.SetWorkspaceRoots(ctx, []string{filepath.Join(t.TempDir(), "missing")}); err == nil {
		t.Fatalf("expected error for nonexistent workspace root")
	}
	fileRoot := filepath.Join(t.TempDir(), "file.txt")
	writeFile(t, fileRoot, "x")
	if err := eng.SetWorkspaceRoots(ctx, []string{fileRoot}); err == nil {
		t.Fatalf("expected error for file workspace root")
	}
	wsRoot := t.TempDir()
	writeFile(t, filepath.Join(wsRoot, "proj", "node_modules", "x", "a.js"), "module.exports = 1")
	writeFile(t, filepath.Join(wsRoot, "proj", "Cargo.toml"), "[package]\nname = \"x\"")
	writeFile(t, filepath.Join(wsRoot, "proj", "target", "debug", "bin"), strings.Repeat("z", 300))
	writeFile(t, filepath.Join(wsRoot, ".git", "node_modules", "ignored.js"), "ignored")
	writeFile(t, filepath.Join(wsRoot, "proj", "build", "CMakeCache.txt"), "# cache")
	writeFile(t, filepath.Join(wsRoot, "proj", "build", "out.o"), "obj")
	if err := eng.SetWorkspaceRoots(ctx, []string{wsRoot, wsRoot}); err != nil {
		t.Fatalf("SetWorkspaceRoots: %v", err)
	}
	view, err := eng.GetSettings(ctx)
	if err != nil || len(view.WorkspaceRoots) != 1 {
		t.Fatalf("settings view = %+v, err=%v", view, err)
	}

	cacheLocID := core.LocationID("fake", "cache", core.CanonicalPath(cacheDir))
	locations = []domain.StorageLocation{{
		ID: cacheLocID, Provider: "fake", Kind: "cache", Name: "npm 缓存",
		Path: cacheDir, Cleanable: true, Exists: true, Risk: "low",
	}}

	report, err := eng.DepsScan(ctx)
	if err != nil {
		t.Fatalf("DepsScan: %v", err)
	}
	var foundCache bool
	var artifacts []domain.StorageLocation
	for _, loc := range report.Locations {
		if loc.ID == cacheLocID {
			foundCache = true
			if loc.SizeBytes != 768 || loc.FileCount != 2 {
				t.Fatalf("unexpected cache stats: %+v", loc)
			}
		}
		if loc.Kind == "artifact" {
			artifacts = append(artifacts, loc)
		}
		if strings.Contains(loc.Path, ".git") {
			t.Fatalf("must not scan inside .git: %+v", loc)
		}
	}
	if !foundCache {
		t.Fatalf("cache location missing from report")
	}
	if len(artifacts) != 3 {
		t.Fatalf("expected 3 workspace artifacts (node_modules, Cargo target, CMake build), got %d: %s", len(artifacts), mustJSON(t, artifacts))
	}
	if len(report.Packages) != 1 || report.Packages[0].ID != pkgID || report.Packages[0].SizeBytes <= 0 {
		t.Fatalf("unexpected packages: %+v", report.Packages)
	}
	if report.CacheBytes != 768 || report.TotalBytes < 768 {
		t.Fatalf("unexpected totals: %+v", report)
	}

	// Quarantine cleanup of the node_modules artifact, then restore.
	var nodeModulesID string
	for _, loc := range artifacts {
		if loc.Provider == "node" && strings.HasSuffix(loc.Path, "node_modules") {
			nodeModulesID = loc.ID
		}
	}
	if nodeModulesID == "" {
		t.Fatalf("node_modules artifact not found")
	}
	cleanPlan, err := eng.PlanCleanup(ctx, domain.CleanupRequest{IDs: []string{nodeModulesID}})
	if err != nil {
		t.Fatalf("PlanCleanup: %v", err)
	}
	if cleanPlan.Destructive || len(cleanPlan.Steps) == 0 {
		t.Fatalf("unexpected quarantine plan: %+v", cleanPlan)
	}
	if _, err := eng.ApplyAndWait(ctx, cleanPlan.ID); err != nil {
		t.Fatalf("apply cleanup: %v", err)
	}
	if _, err := os.Stat(filepath.Join(wsRoot, "proj", "node_modules")); !os.IsNotExist(err) {
		t.Fatalf("node_modules should be moved away (err=%v)", err)
	}
	records, err := eng.ListQuarantine(ctx)
	if err != nil || len(records) != 1 {
		t.Fatalf("quarantine records = %+v, err=%v", records, err)
	}
	rec := records[0]
	if _, err := os.Stat(rec.QuarantinePath); err != nil {
		t.Fatalf("quarantined dir missing: %v", err)
	}
	restorePlan, err := eng.PlanRestoreQuarantine(ctx, rec.ID)
	if err != nil {
		t.Fatalf("PlanRestoreQuarantine: %v", err)
	}
	if _, err := eng.ApplyAndWait(ctx, restorePlan.ID); err != nil {
		t.Fatalf("apply restore: %v", err)
	}
	if _, err := os.Stat(filepath.Join(wsRoot, "proj", "node_modules", "x", "a.js")); err != nil {
		t.Fatalf("restored file missing: %v", err)
	}
	records, _ = eng.ListQuarantine(ctx)
	if len(records) != 0 {
		t.Fatalf("quarantine should be empty after restore: %+v", records)
	}

	// Permanent cleanup is destructive and removes the directory.
	permPlan, err := eng.PlanCleanup(ctx, domain.CleanupRequest{IDs: []string{cacheLocID}, Mode: "permanent"})
	if err != nil {
		t.Fatalf("PlanCleanup permanent: %v", err)
	}
	if !permPlan.Destructive {
		t.Fatalf("permanent cleanup must be marked destructive")
	}
	if _, err := os.Stat(cacheDir); err != nil {
		t.Fatalf("planning must not delete files")
	}
	if _, err := eng.ApplyAndWait(ctx, permPlan.ID); err != nil {
		t.Fatalf("apply permanent cleanup: %v", err)
	}
	if _, err := os.Stat(cacheDir); !os.IsNotExist(err) {
		t.Fatalf("cache dir should be deleted (err=%v)", err)
	}
	records, _ = eng.ListQuarantine(ctx)
	if len(records) != 0 {
		t.Fatalf("permanent delete should not add quarantine records")
	}

	// Dangerous paths are rejected.
	badLoc := domain.StorageLocation{
		ID: core.LocationID("fake", "cache", core.CanonicalPath(paths.Home)), Provider: "fake",
		Name: "home", Kind: "cache", Path: paths.Home, Cleanable: true, Exists: true,
	}
	if err := eng.validateCleanupLocation(badLoc, []string{wsRoot}); err == nil || !strings.Contains(err.Error(), "受保护") {
		t.Fatalf("expected protected-path rejection, got %v", err)
	}
	locations = []domain.StorageLocation{badLoc}
	if _, err := eng.PlanCleanup(ctx, domain.CleanupRequest{IDs: []string{badLoc.ID}}); err == nil {
		t.Fatalf("expected PlanCleanup to reject home dir")
	}
	outsideArtifact := domain.StorageLocation{
		ID: core.LocationID("node", "artifact", core.CanonicalPath(t.TempDir())), Provider: "node",
		Kind: "artifact", Name: "node_modules", Path: t.TempDir(), Cleanable: true, Exists: true,
	}
	if err := eng.validateCleanupLocation(outsideArtifact, []string{wsRoot}); err == nil {
		t.Fatalf("expected artifact outside workspace to be rejected")
	}
	if err := eng.validateQuarantinePath(filepath.Join(t.TempDir(), "evil")); err == nil {
		t.Fatalf("expected path outside quarantine to be rejected")
	}

	// Package uninstall resolves the package afresh and applies the provider plan.
	pkgPlan, err := eng.PlanPackageUninstall(ctx, domain.PackageActionRequest{PackageID: pkgID})
	if err != nil {
		t.Fatalf("PlanPackageUninstall: %v", err)
	}
	if !pkgPlan.Destructive {
		t.Fatalf("package uninstall must be destructive")
	}
	if _, err := eng.ApplyAndWait(ctx, pkgPlan.ID); err != nil {
		t.Fatalf("apply package uninstall: %v", err)
	}
	if _, err := os.Stat(pkgDir); !os.IsNotExist(err) {
		t.Fatalf("package dir should be removed (err=%v)", err)
	}
}

func TestBatchPackagePlansApplySequentially(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	packages := make([]domain.GlobalPackage, 0, 3)
	for _, name := range []string{"pkg-a", "pkg-b", "pkg-c"} {
		dir := filepath.Join(root, name)
		writeFile(t, filepath.Join(dir, "index.js"), "module.exports = 1")
		packages = append(packages, domain.GlobalPackage{
			ID:       core.PackageID("fake", "npm", name, "1.0.0", dir),
			Provider: "fake",
			Manager:  "npm",
			Name:     name,
			Version:  "1.0.0",
			Path:     dir,
			Runtime:  filepath.Join(root, "runtime"),
		})
	}
	provider := &fakeProvider{id: "fake", name: "Fake"}
	provider.packagesFn = func(ctx context.Context, rt *core.Runtime) ([]domain.GlobalPackage, error) {
		return append([]domain.GlobalPackage{}, packages...), nil
	}
	provider.planPkgUninstall = func(ctx context.Context, rt *core.Runtime, p domain.GlobalPackage) (*planner.Plan, error) {
		return planner.New(domain.Plan{
			Provider:    "fake",
			Operation:   "package.uninstall",
			Title:       "卸载 " + p.Name,
			Destructive: true,
			Steps:       []domain.PlanStep{planner.Step("卸载 "+p.Name, "command", "npm uninstall -g "+p.Name, "medium", "")},
		}, func(ctx context.Context, rep planner.Reporter) (domain.PlanResult, error) {
			if err := os.RemoveAll(p.Path); err != nil {
				return domain.PlanResult{}, err
			}
			return domain.PlanResult{Message: "已卸载 " + p.Name, ChangedPaths: []string{p.Path}}, nil
		}), nil
	}
	provider.planPkgUpgrade = func(ctx context.Context, rt *core.Runtime, p domain.GlobalPackage) (*planner.Plan, error) {
		return planner.New(domain.Plan{
			Provider:  "fake",
			Operation: "package.upgrade",
			Title:     "升级 " + p.Name,
			Steps:     []domain.PlanStep{planner.Step("升级 "+p.Name, "command", "npm install -g "+p.Name+"@latest", "low", "")},
		}, func(ctx context.Context, rep planner.Reporter) (domain.PlanResult, error) {
			writeFile(t, filepath.Join(p.Path, "upgraded"), "2.0.0")
			return domain.PlanResult{Message: "已升级 " + p.Name, ChangedPaths: []string{p.Path}}, nil
		}), nil
	}
	eng, _, _, _ := newTestEngine(t, provider)

	if _, err := eng.PlanPackageUninstall(ctx, domain.PackageActionRequest{}); err == nil || !strings.Contains(err.Error(), "不能为空") {
		t.Fatalf("expected empty request to be rejected, got %v", err)
	}

	uninstallIDs := []string{packages[0].ID, packages[1].ID, packages[0].ID}
	plan, err := eng.PlanPackageUninstall(ctx, domain.PackageActionRequest{PackageIDs: uninstallIDs})
	if err != nil {
		t.Fatalf("batch PlanPackageUninstall: %v", err)
	}
	if !plan.Destructive || plan.Operation != "package.uninstall" {
		t.Fatalf("unexpected batch uninstall plan: %+v", plan)
	}
	if len(plan.Steps) != 2 || plan.Provider != "fake" {
		t.Fatalf("expected deduplicated steps for 2 packages, got %+v", plan)
	}
	if !strings.Contains(plan.Title, "2") {
		t.Fatalf("unexpected batch title: %q", plan.Title)
	}
	if _, err := eng.ApplyAndWait(ctx, plan.ID); err != nil {
		t.Fatalf("apply batch uninstall: %v", err)
	}
	for i := 0; i < 2; i++ {
		if _, err := os.Stat(packages[i].Path); !os.IsNotExist(err) {
			t.Fatalf("package %s should be removed (err=%v)", packages[i].Name, err)
		}
	}
	if _, err := os.Stat(packages[2].Path); err != nil {
		t.Fatalf("unselected package should remain: %v", err)
	}

	upgradePlan, err := eng.PlanPackageUpgrade(ctx, domain.PackageActionRequest{PackageIDs: []string{packages[1].ID, packages[2].ID}})
	if err != nil {
		t.Fatalf("batch PlanPackageUpgrade: %v", err)
	}
	if upgradePlan.Destructive || upgradePlan.Operation != "package.upgrade" {
		t.Fatalf("unexpected batch upgrade plan: %+v", upgradePlan)
	}
	os.MkdirAll(packages[1].Path, 0o755)
	if _, err := eng.ApplyAndWait(ctx, upgradePlan.ID); err != nil {
		t.Fatalf("apply batch upgrade: %v", err)
	}
	for _, idx := range []int{1, 2} {
		if _, err := os.Stat(filepath.Join(packages[idx].Path, "upgraded")); err != nil {
			t.Fatalf("package %s should be upgraded: %v", packages[idx].Name, err)
		}
	}
}

func TestDepsScanRunsProviderScansConcurrently(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	enteredLoc := make(chan string, 2)
	releaseLoc := make(chan struct{})
	enteredPkg := make(chan string, 2)
	releasePkg := make(chan struct{})

	var providers []*fakeProvider
	for _, id := range []string{"alpha", "beta"} {
		id := id
		cacheDir := filepath.Join(root, id+"-cache")
		writeFile(t, filepath.Join(cacheDir, "data.bin"), "payload")
		pkgDir := filepath.Join(root, id+"-pkg")
		writeFile(t, filepath.Join(pkgDir, "index.js"), "module.exports = 1")
		p := &fakeProvider{id: id, name: strings.ToUpper(id)}
		p.storageFn = func(ctx context.Context, rt *core.Runtime) ([]domain.StorageLocation, error) {
			enteredLoc <- id
			select {
			case <-releaseLoc:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			return []domain.StorageLocation{{
				Provider: id, Kind: "cache", Name: id + " 缓存",
				Path: cacheDir, Cleanable: true, Exists: true, Risk: "low",
			}}, nil
		}
		p.packagesFn = func(ctx context.Context, rt *core.Runtime) ([]domain.GlobalPackage, error) {
			enteredPkg <- id
			select {
			case <-releasePkg:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			return []domain.GlobalPackage{{
				Provider: id, Manager: "npm", Name: id + "-pkg", Version: "1.0.0", Path: pkgDir,
			}}, nil
		}
		providers = append(providers, p)
	}
	eng, _, _, _ := newTestEngine(t, providers[0], providers[1])

	var releaseLocOnce, releasePkgOnce sync.Once
	unblockLoc := func() { releaseLocOnce.Do(func() { close(releaseLoc) }) }
	unblockPkg := func() { releasePkgOnce.Do(func() { close(releasePkg) }) }
	defer unblockLoc()
	defer unblockPkg()

	type scanOutcome struct {
		report domain.StorageReport
		err    error
	}
	done := make(chan scanOutcome, 1)
	go func() {
		report, err := eng.DepsScan(ctx)
		done <- scanOutcome{report: report, err: err}
	}()

	for i := 0; i < 2; i++ {
		select {
		case <-enteredLoc:
		case <-time.After(3 * time.Second):
			unblockLoc()
			unblockPkg()
			t.Fatal("storage location enumeration did not run concurrently across providers")
		}
	}
	unblockLoc()
	for i := 0; i < 2; i++ {
		select {
		case <-enteredPkg:
		case <-time.After(3 * time.Second):
			unblockPkg()
			t.Fatal("global package listing did not run concurrently across providers")
		}
	}
	unblockPkg()
	var outcome scanOutcome
	select {
	case outcome = <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("DepsScan did not finish")
	}
	if outcome.err != nil {
		t.Fatalf("DepsScan: %v", outcome.err)
	}
	report := outcome.report
	if len(report.Locations) != 2 || report.Locations[0].Provider != "alpha" || report.Locations[1].Provider != "beta" {
		t.Fatalf("locations not in provider order: %+v", report.Locations)
	}
	if len(report.Packages) != 2 || report.Packages[0].Provider != "alpha" || report.Packages[1].Provider != "beta" {
		t.Fatalf("packages not in provider order: %+v", report.Packages)
	}
	for _, pkg := range report.Packages {
		if pkg.SizeBytes <= 0 || pkg.ID == "" {
			t.Fatalf("package not measured: %+v", pkg)
		}
	}
	if report.CacheBytes != 14 || report.PackageBytes != 36 || report.TotalBytes != 50 {
		t.Fatalf("unexpected totals: %+v", report)
	}
}
