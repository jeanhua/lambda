package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/jeanhua/lambda/internal/config"
	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
	"github.com/jeanhua/lambda/internal/planner"
	"github.com/jeanhua/lambda/internal/platform"
	"github.com/jeanhua/lambda/internal/store"
)

func testPaths(t *testing.T) core.Paths {
	t.Helper()
	root := t.TempDir()
	home := filepath.Join(root, "home")
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	dataDir := filepath.Join(root, "data")
	cacheDir := filepath.Join(root, "cache")
	return core.Paths{
		Home:          home,
		ConfigDir:     filepath.Join(root, "config"),
		DataDir:       dataDir,
		CacheDir:      cacheDir,
		ManagedDir:    filepath.Join(dataDir, "toolchains"),
		DownloadsDir:  filepath.Join(cacheDir, "downloads"),
		SnapshotsDir:  filepath.Join(dataDir, "snapshots"),
		QuarantineDir: filepath.Join(dataDir, "quarantine"),
		TasksDir:      filepath.Join(dataDir, "tasks"),
		StateFile:     filepath.Join(dataDir, "state.json"),
		ConfigFile:    filepath.Join(root, "config", "config.json"),
		EnvFile:       filepath.Join(root, "config", "env.sh"),
	}
}

type fakeEnv struct {
	mu      sync.Mutex
	updates []platform.EnvUpdate
	err     error
}

func (f *fakeEnv) Apply(ctx context.Context, paths core.Paths, update platform.EnvUpdate) (platform.EnvApplyResult, error) {
	if err := ctx.Err(); err != nil {
		return platform.EnvApplyResult{}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return platform.EnvApplyResult{}, f.err
	}
	u := update
	u.PathPrepend = append([]string{}, update.PathPrepend...)
	u.PreviousPath = append([]string{}, update.PreviousPath...)
	u.Unset = append([]string{}, update.Unset...)
	u.Set = map[string]string{}
	for k, v := range update.Set {
		u.Set[k] = v
	}
	f.updates = append(f.updates, u)
	backup := filepath.Join(paths.DataDir, "env-backups", fmt.Sprintf("fake-%d.json", len(f.updates)))
	_ = os.MkdirAll(filepath.Dir(backup), 0o700)
	_ = os.WriteFile(backup, []byte("{}\n"), 0o600)
	return platform.EnvApplyResult{
		BackupPath: backup,
		Notes:      []string{"模拟用户环境已更新"},
	}, nil
}

func (f *fakeEnv) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.updates)
}

func (f *fakeEnv) last() platform.EnvUpdate {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.updates) == 0 {
		return platform.EnvUpdate{}
	}
	return f.updates[len(f.updates)-1]
}

// fakeProvider implements every optional provider capability. Nil function
// fields fall back to empty/default results.
type fakeProvider struct {
	id   string
	name string

	detectFn            func(ctx context.Context, rt *core.Runtime) (domain.Detection, error)
	versionsFn          func(ctx context.Context, rt *core.Runtime) ([]domain.VersionOption, error)
	planInstallFn       func(ctx context.Context, rt *core.Runtime, req domain.InstallRequest) (*planner.Plan, error)
	planUpgradeFn       func(ctx context.Context, rt *core.Runtime, inst domain.Installation) (*planner.Plan, error)
	planUninstallFn     func(ctx context.Context, rt *core.Runtime, inst domain.Installation) (*planner.Plan, error)
	planAdoptFn         func(ctx context.Context, rt *core.Runtime, inst domain.Installation, req domain.AdoptRequest) (*planner.Plan, error)
	configFn            func(ctx context.Context, rt *core.Runtime) ([]*config.Target, error)
	storageFn           func(ctx context.Context, rt *core.Runtime) ([]domain.StorageLocation, error)
	resolveRelocationFn func(ctx context.Context, rt *core.Runtime, key string) (domain.StorageLocation, bool, error)
	packagesFn          func(ctx context.Context, rt *core.Runtime) ([]domain.GlobalPackage, error)
	planPkgUninstall    func(ctx context.Context, rt *core.Runtime, pkg domain.GlobalPackage) (*planner.Plan, error)
	planPkgUpgrade      func(ctx context.Context, rt *core.Runtime, pkg domain.GlobalPackage) (*planner.Plan, error)
	diagnoseFn          func(ctx context.Context, rt *core.Runtime, det domain.Detection) ([]domain.Finding, error)
}

func (p *fakeProvider) Info() domain.ProviderInfo {
	id := p.id
	if id == "" {
		id = "fake"
	}
	name := p.name
	if name == "" {
		name = "Fake"
	}
	return domain.ProviderInfo{ID: id, Name: name, Description: "test provider"}
}

func (p *fakeProvider) Detect(ctx context.Context, rt *core.Runtime) (domain.Detection, error) {
	if p.detectFn != nil {
		return p.detectFn(ctx, rt)
	}
	return domain.Detection{Provider: p.Info().ID, Installations: []domain.Installation{}}, nil
}

func (p *fakeProvider) ListVersions(ctx context.Context, rt *core.Runtime) ([]domain.VersionOption, error) {
	if p.versionsFn != nil {
		return p.versionsFn(ctx, rt)
	}
	return []domain.VersionOption{}, nil
}

func (p *fakeProvider) PlanInstall(ctx context.Context, rt *core.Runtime, req domain.InstallRequest) (*planner.Plan, error) {
	if p.planInstallFn == nil {
		return nil, fmt.Errorf("install not supported")
	}
	return p.planInstallFn(ctx, rt, req)
}

func (p *fakeProvider) PlanUpgrade(ctx context.Context, rt *core.Runtime, inst domain.Installation) (*planner.Plan, error) {
	if p.planUpgradeFn == nil {
		return nil, fmt.Errorf("upgrade not supported")
	}
	return p.planUpgradeFn(ctx, rt, inst)
}

func (p *fakeProvider) PlanUninstall(ctx context.Context, rt *core.Runtime, inst domain.Installation) (*planner.Plan, error) {
	if p.planUninstallFn == nil {
		return nil, fmt.Errorf("uninstall not supported")
	}
	return p.planUninstallFn(ctx, rt, inst)
}

func (p *fakeProvider) PlanAdopt(ctx context.Context, rt *core.Runtime, inst domain.Installation, req domain.AdoptRequest) (*planner.Plan, error) {
	if p.planAdoptFn == nil {
		return nil, fmt.Errorf("adopt not supported")
	}
	return p.planAdoptFn(ctx, rt, inst, req)
}

func (p *fakeProvider) ConfigTargets(ctx context.Context, rt *core.Runtime) ([]*config.Target, error) {
	if p.configFn != nil {
		return p.configFn(ctx, rt)
	}
	return nil, nil
}

func (p *fakeProvider) StorageLocations(ctx context.Context, rt *core.Runtime) ([]domain.StorageLocation, error) {
	if p.storageFn != nil {
		return p.storageFn(ctx, rt)
	}
	return nil, nil
}

func (p *fakeProvider) ResolveRelocation(ctx context.Context, rt *core.Runtime, key string) (domain.StorageLocation, bool, error) {
	if p.resolveRelocationFn != nil {
		return p.resolveRelocationFn(ctx, rt, key)
	}
	return domain.StorageLocation{}, false, nil
}

func (p *fakeProvider) GlobalPackages(ctx context.Context, rt *core.Runtime) ([]domain.GlobalPackage, error) {
	if p.packagesFn != nil {
		return p.packagesFn(ctx, rt)
	}
	return nil, nil
}

func (p *fakeProvider) PlanUninstallPackage(ctx context.Context, rt *core.Runtime, pkg domain.GlobalPackage) (*planner.Plan, error) {
	if p.planPkgUninstall == nil {
		return nil, fmt.Errorf("package uninstall not supported")
	}
	return p.planPkgUninstall(ctx, rt, pkg)
}

func (p *fakeProvider) PlanUpgradePackage(ctx context.Context, rt *core.Runtime, pkg domain.GlobalPackage) (*planner.Plan, error) {
	if p.planPkgUpgrade == nil {
		return nil, fmt.Errorf("package upgrade not supported")
	}
	return p.planPkgUpgrade(ctx, rt, pkg)
}

func (p *fakeProvider) Diagnose(ctx context.Context, rt *core.Runtime, det domain.Detection) ([]domain.Finding, error) {
	if p.diagnoseFn != nil {
		return p.diagnoseFn(ctx, rt, det)
	}
	return nil, nil
}

func newTestEngine(t *testing.T, providers ...core.Provider) (*Engine, *store.Store, *fakeEnv, core.Paths) {
	t.Helper()
	paths := testPaths(t)
	st, err := store.Open(paths.StateFile)
	if err != nil {
		t.Fatal(err)
	}
	reg := core.NewRegistry()
	for _, p := range providers {
		reg.MustRegister(p)
	}
	rt := core.NewRuntime(paths, core.NoopExecutor{}, nil, "0.1.0-test")
	snaps := store.NewSnapshotStore(filepath.Join(paths.SnapshotsDir, "config"))
	fe := &fakeEnv{}
	eng := New(reg, st, rt, snaps, fe)
	return eng, st, fe, paths
}

// newManagedFakeProvider simulates a managed toolchain with a simple install
// plan that writes a marker file, and detection based on that marker.
func newManagedFakeProvider(id string, t *testing.T) *fakeProvider {
	_ = t
	p := &fakeProvider{id: id, name: "Fake " + id}
	targetOf := func(rt *core.Runtime) string {
		return filepath.Join(rt.Paths.ManagedDir, id, "1.0.0")
	}
	makeActivation := func(rt *core.Runtime) *domain.Activation {
		target := targetOf(rt)
		bin := filepath.Join(target, "bin")
		return &domain.Activation{
			PathDirs: []string{bin},
			Env:      map[string]string{stringsUpper(id) + "_HOME": target},
		}
	}
	p.detectFn = func(ctx context.Context, rt *core.Runtime) (domain.Detection, error) {
		target := targetOf(rt)
		det := domain.Detection{Provider: id, Installations: []domain.Installation{}}
		if info, err := os.Stat(target); err == nil && info.IsDir() {
			act := makeActivation(rt)
			exe := filepath.Join(target, "bin", id)
			det.Found = true
			det.Installations = append(det.Installations, domain.Installation{
				ID:         core.InstallationID(id, core.CanonicalPath(target)),
				Provider:   id,
				Name:       "Fake " + id,
				Version:    "1.0.0",
				RawVersion: id + " 1.0.0",
				Path:       target,
				Executable: exe,
				Source:     "managed",
				Managed:    true,
				Activation: act,
			})
		}
		return det, nil
	}
	p.versionsFn = func(ctx context.Context, rt *core.Runtime) ([]domain.VersionOption, error) {
		return []domain.VersionOption{{Version: "1.0.0", Label: id + " 1.0.0", Latest: true}}, nil
	}
	p.planInstallFn = func(ctx context.Context, rt *core.Runtime, req domain.InstallRequest) (*planner.Plan, error) {
		target := targetOf(rt)
		if _, err := os.Stat(target); err == nil {
			return nil, fmt.Errorf("版本已安装")
		}
		act := makeActivation(rt)
		exe := filepath.Join(target, "bin", id)
		plan := planner.New(domain.Plan{
			Provider:           id,
			Operation:          "install",
			Title:              "安装 Fake " + id + " 1.0.0",
			Summary:            "模拟安装方案",
			Steps:              []domain.PlanStep{planner.Step("写入文件", "install", target, "low", "模拟解压")},
			EstimatedDiskBytes: 1024,
		}, func(ctx context.Context, rep planner.Reporter) (domain.PlanResult, error) {
			rep.Progress(30, "正在写入文件...")
			rep.Log("info", "模拟安装日志")
			if err := os.MkdirAll(filepath.Dir(exe), 0o755); err != nil {
				return domain.PlanResult{}, err
			}
			if err := os.WriteFile(exe, []byte("fake"), 0o755); err != nil {
				return domain.PlanResult{}, err
			}
			rep.Progress(80, "即将完成...")
			return domain.PlanResult{Message: "Fake " + id + " 1.0.0 安装完成", ChangedPaths: []string{target}}, nil
		})
		plan.Target = &domain.Installation{
			Provider:   id,
			Name:       "Fake " + id,
			Version:    "1.0.0",
			RawVersion: id + " 1.0.0",
			Path:       target,
			Executable: exe,
			Source:     "managed",
			Managed:    true,
			Activation: act,
		}
		plan.ActivateAfter = req.Activate
		return plan, nil
	}
	p.configFn = nil
	return p
}

func stringsUpper(s string) string {
	b := []byte(s)
	for i := range b {
		if b[i] >= 'a' && b[i] <= 'z' {
			b[i] -= 'a' - 'A'
		}
	}
	return string(b)
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}
