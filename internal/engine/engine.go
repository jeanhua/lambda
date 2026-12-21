// Package engine orchestrates providers: detection, executable plans, tasks,
// activation, configuration, storage management, packages and diagnostics.
package engine

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
	"github.com/jeanhua/lambda/internal/planner"
	"github.com/jeanhua/lambda/internal/platform"
	"github.com/jeanhua/lambda/internal/store"
)

const (
	maxRememberedPlans = 100
	// versionFetchTimeout bounds remote version-list requests so an
	// unreachable mirror fails fast instead of hanging the GUI or CLI.
	versionFetchTimeout = 25 * time.Second
)

// Engine is the shared core behind the CLI and the desktop application.
type Engine struct {
	Registry  *core.Registry
	Store     *store.Store
	Runtime   *core.Runtime
	Snapshots *store.SnapshotStore
	Env       platform.EnvApplier
	Tasks     *TaskManager

	mu           sync.RWMutex
	plans        map[string]*planner.Plan
	planOrder    []string
	listeners    []func(domain.TaskEvent)
	activationMu sync.Mutex
	envMask      map[string]bool
	quarantineMu sync.Mutex

	depsMu              sync.RWMutex
	depsScanMu          sync.Mutex
	depsCache           *domain.StorageReport
	depsCachedAt        time.Time
	depsListeners       []func(domain.StorageReport)
	depsNow             func() time.Time
	depsTTL             time.Duration
	depsRefreshInterval time.Duration
}

// New wires an engine around existing runtime services.
func New(reg *core.Registry, st *store.Store, rt *core.Runtime, snaps *store.SnapshotStore, env platform.EnvApplier) *Engine {
	if reg == nil {
		reg = core.NewRegistry()
	}
	if snaps == nil {
		snaps = store.NewSnapshotStore(filepath.Join(rt.Paths.SnapshotsDir, "config"))
	}
	if env == nil {
		env = platform.DefaultEnvApplier()
	}
	e := &Engine{
		Registry:  reg,
		Store:     st,
		Runtime:   rt,
		Snapshots: snaps,
		Env:       env,
		plans:     map[string]*planner.Plan{},
	}
	e.Tasks = NewTaskManager(rt.Paths.TasksDir, rt.NowTime)
	e.Tasks.SetEmitter(e.emitTaskEvent)
	snap := st.Snapshot()
	rt.SetSelections(snap.Selections)
	rt.SetOverrides(snap.EnvOverrides)
	rt.SetScanDirs(snap.Settings.ScanDirs)
	rt.UserEnv = e.applyUserEnvChange
	// Rebuild the in-process environment overlay from persisted state so
	// doctor-managed PATH/env entries and selections stay visible even when
	// the current process inherited a stale PATH before the app restarted.
	e.applyRuntimeEnvLocked(snap, e.computeEnvUpdate(snap, snap.Selections), "")
	return e
}

// OnTaskEvent registers a listener for live task events (used by the GUI).
func (e *Engine) OnTaskEvent(fn func(domain.TaskEvent)) {
	if fn == nil {
		return
	}
	e.mu.Lock()
	e.listeners = append(e.listeners, fn)
	e.mu.Unlock()
}

func (e *Engine) emitTaskEvent(ev domain.TaskEvent) {
	e.mu.RLock()
	listeners := append([]func(domain.TaskEvent){}, e.listeners...)
	e.mu.RUnlock()
	for _, fn := range listeners {
		fn(ev)
	}
}

func randomSuffix(nBytes int) string {
	b := make([]byte, nBytes)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func newPlanID(now time.Time) string {
	return "plan-" + now.Format("20060102-150405") + "-" + randomSuffix(3)
}

// registerPlan assigns an ID, normalizes metadata and stores the plan so it
// can be applied by ID later. It returns the serializable view.
func (e *Engine) registerPlan(p *planner.Plan) domain.Plan {
	if p == nil {
		return domain.Plan{}
	}
	now := e.Runtime.NowTime()
	if p.CreatedAt.IsZero() {
		p.CreatedAt = now
	}
	if p.Steps == nil {
		p.Steps = []domain.PlanStep{}
	}
	if p.Target != nil {
		if p.Provider == "" {
			p.Provider = p.Target.Provider
		}
		if p.Target.Provider == "" {
			p.Target.Provider = p.Provider
		}
		if p.Target.ID == "" && p.Target.Path != "" {
			p.Target.ID = core.InstallationID(p.Target.Provider, core.CanonicalPath(p.Target.Path))
		}
		if p.ActivateAfter {
			if activationUsable(p.Target.Activation) {
				p.Steps = append(p.Steps, planner.Step(
					"激活安装",
					"activate",
					p.Target.Path,
					"low",
					"更新用户 PATH 与环境变量，并将该安装记录为 Lambda 当前选择。",
				))
				p.RequiresRestart = true
			} else {
				p.ActivateAfter = false
				p.Warnings = append(p.Warnings, "该安装未提供可自动应用的环境配置，安装后不会自动激活。")
			}
		}
	}
	e.mu.Lock()
	if p.ID == "" {
		for {
			id := newPlanID(now)
			if _, exists := e.plans[id]; !exists {
				p.ID = id
				break
			}
		}
	}
	e.plans[p.ID] = p
	e.planOrder = append(e.planOrder, p.ID)
	for len(e.planOrder) > maxRememberedPlans {
		oldest := e.planOrder[0]
		e.planOrder = e.planOrder[1:]
		delete(e.plans, oldest)
	}
	e.mu.Unlock()
	return p.Plan
}

func (e *Engine) lookupPlan(id string) (*planner.Plan, error) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	p, ok := e.plans[id]
	if !ok {
		return nil, fmt.Errorf("方案 %q 不存在或已过期，请重新生成", id)
	}
	return p, nil
}

// PublishPlan registers an externally built plan (for example the desktop
// app self-update) so it can be previewed and applied through the same task
// lifecycle as provider plans.
func (e *Engine) PublishPlan(p *planner.Plan) domain.Plan {
	return e.registerPlan(p)
}

// GetPlan returns the serializable description of a stored plan. Plans
// created in this session are read from memory; older plans attached to task
// history are loaded from the persisted snapshot in read-only mode.
func (e *Engine) GetPlan(ctx context.Context, id string) (domain.Plan, error) {
	if p, err := e.lookupPlan(id); err == nil {
		return p.Plan, nil
	}
	if saved, err := e.Tasks.LoadPlan(id); err == nil {
		return saved, nil
	}
	return domain.Plan{}, fmt.Errorf("方案 %q 不存在或已过期，请重新生成", id)
}

// Providers returns metadata for all registered toolchain providers.
func (e *Engine) Providers() []domain.ProviderInfo {
	return e.Registry.Infos()
}

func safeDetect(ctx context.Context, rt *core.Runtime, p core.Provider) (det domain.Detection, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("检测过程发生内部错误: %v", r)
		}
	}()
	return p.Detect(ctx, rt)
}

func (e *Engine) finalizeDetection(det *domain.Detection, provider string) {
	if det.Provider == "" {
		det.Provider = provider
	}
	if det.Installations == nil {
		det.Installations = []domain.Installation{}
	}
	if det.ScannedAt.IsZero() {
		det.ScannedAt = e.Runtime.NowTime()
	}
	if len(det.Installations) > 0 {
		det.Found = true
	}
	if det.ActiveID == "" {
		for _, inst := range det.Installations {
			if inst.Active {
				det.ActiveID = inst.ID
				break
			}
		}
	}
	sel, ok := e.Store.Snapshot().Selections[provider]
	if ok && sel.ID != "" {
		found := false
		for i := range det.Installations {
			if det.Installations[i].ID == sel.ID {
				det.Installations[i].Selected = true
				found = true
				break
			}
		}
		if !found && det.Error == "" {
			det.Issues = append(det.Issues, fmt.Sprintf("Lambda 已激活的安装（%s，%s）当前未检测到，可能已被移动或删除", sel.Version, sel.Path))
		}
	}
}

// Scan probes every provider in parallel. It is strictly read-only.
func (e *Engine) Scan(ctx context.Context) domain.ScanResult {
	if ctx == nil {
		ctx = context.Background()
	}
	providers := e.Registry.Providers()
	results := make([]domain.Detection, len(providers))
	var wg sync.WaitGroup
	for i, p := range providers {
		wg.Add(1)
		go func(i int, p core.Provider) {
			defer wg.Done()
			info := p.Info()
			pctx, cancel := context.WithTimeout(ctx, 60*time.Second)
			defer cancel()
			det, err := safeDetect(pctx, e.Runtime, p)
			if err != nil {
				det.Error = err.Error()
				det.Installations = []domain.Installation{}
			}
			e.finalizeDetection(&det, info.ID)
			results[i] = det
		}(i, p)
	}
	wg.Wait()
	host, _ := os.Hostname()
	return domain.ScanResult{
		GeneratedAt: e.Runtime.NowTime(),
		System: domain.SystemInfo{
			OS:            e.Runtime.GOOS,
			Arch:          e.Runtime.GOARCH,
			Hostname:      host,
			GoVersion:     runtime.Version(),
			LambdaVersion: e.Runtime.AppVersion,
		},
		Providers: results,
	}
}

// ScanProvider probes a single provider and overlays Lambda's selection state.
func (e *Engine) ScanProvider(ctx context.Context, provider string) (domain.Detection, error) {
	return e.detectProvider(ctx, strings.TrimSpace(provider))
}

func (e *Engine) requireProvider(provider string) (core.Provider, error) {
	provider = strings.TrimSpace(provider)
	p, ok := e.Registry.Get(provider)
	if !ok {
		return nil, fmt.Errorf("未注册的工具链 %q", provider)
	}
	return p, nil
}

func (e *Engine) detectProvider(ctx context.Context, provider string) (domain.Detection, error) {
	p, err := e.requireProvider(provider)
	if err != nil {
		return domain.Detection{}, err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	pctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	det, err := safeDetect(pctx, e.Runtime, p)
	if err != nil {
		return domain.Detection{Provider: provider, Error: err.Error(), ScannedAt: e.Runtime.NowTime(), Installations: []domain.Installation{}}, err
	}
	e.finalizeDetection(&det, provider)
	return det, nil
}

func (e *Engine) findInstallation(ctx context.Context, provider, installationID string) (domain.Installation, error) {
	det, err := e.detectProvider(ctx, provider)
	if err != nil {
		return domain.Installation{}, fmt.Errorf("检测 %s 失败: %w", provider, err)
	}
	for _, inst := range det.Installations {
		if inst.ID == installationID {
			return inst, nil
		}
	}
	return domain.Installation{}, fmt.Errorf("未找到安装 %s（可能已被移动或删除，请重新扫描）", installationID)
}

// Versions lists installable versions offered by a provider.
func (e *Engine) Versions(ctx context.Context, provider string) ([]domain.VersionOption, error) {
	p, err := e.requireProvider(provider)
	if err != nil {
		return nil, err
	}
	vl, ok := p.(core.VersionLister)
	if !ok {
		return nil, fmt.Errorf("工具链 %s 不支持列出版本", provider)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	vctx, cancel := context.WithTimeout(ctx, versionFetchTimeout)
	defer cancel()
	opts, err := vl.ListVersions(vctx, e.Runtime)
	if err != nil {
		return nil, err
	}
	if opts == nil {
		opts = []domain.VersionOption{}
	}
	return opts, nil
}

// PlanInstall builds an install plan without modifying the system.
func (e *Engine) PlanInstall(ctx context.Context, req domain.InstallRequest) (domain.Plan, error) {
	req.Provider = strings.TrimSpace(req.Provider)
	p, err := e.requireProvider(req.Provider)
	if err != nil {
		return domain.Plan{}, err
	}
	installer, ok := p.(core.Installer)
	if !ok {
		return domain.Plan{}, fmt.Errorf("工具链 %s 不支持安装", req.Provider)
	}
	plan, err := installer.PlanInstall(ctx, e.Runtime, req)
	if err != nil {
		return domain.Plan{}, err
	}
	if plan == nil {
		return domain.Plan{}, fmt.Errorf("工具链 %s 未返回安装方案", req.Provider)
	}
	if plan.Provider == "" {
		plan.Provider = req.Provider
	}
	if plan.Operation == "" {
		plan.Operation = "install"
	}
	if plan.Target != nil {
		if plan.Target.Provider == "" {
			plan.Target.Provider = req.Provider
		}
		if plan.Target.ID == "" {
			plan.Target.ID = core.InstallationID(plan.Target.Provider, core.CanonicalPath(plan.Target.Path))
		}
		if req.Activate {
			plan.ActivateAfter = true
		}
	}
	return e.registerPlan(plan), nil
}

// PlanAdopt builds a plan that copies an existing non-managed installation
// into Lambda's managed directory. Planning is strictly read-only; the plan
// verifies the managed copy before optionally deleting the source.
func (e *Engine) PlanAdopt(ctx context.Context, req domain.AdoptRequest) (domain.Plan, error) {
	req.Provider = strings.TrimSpace(req.Provider)
	req.InstallationID = strings.TrimSpace(req.InstallationID)
	p, err := e.requireProvider(req.Provider)
	if err != nil {
		return domain.Plan{}, err
	}
	adopter, ok := p.(core.Adopter)
	if !ok {
		return domain.Plan{}, fmt.Errorf("工具链 %s 不支持转入托管", req.Provider)
	}
	if req.InstallationID == "" {
		return domain.Plan{}, fmt.Errorf("缺少要转入托管的安装 ID")
	}
	inst, err := e.findInstallation(ctx, req.Provider, req.InstallationID)
	if err != nil {
		return domain.Plan{}, err
	}
	if inst.Managed || core.IsWithin(e.Runtime.Paths.ManagedDir, inst.Path) {
		return domain.Plan{}, fmt.Errorf("安装 %q 已由 Lambda 托管，无需转入", inst.Name)
	}
	plan, err := adopter.PlanAdopt(ctx, e.Runtime, inst, req)
	if err != nil {
		return domain.Plan{}, err
	}
	if plan == nil {
		return domain.Plan{}, fmt.Errorf("工具链 %s 未返回转入托管方案", req.Provider)
	}
	if plan.Provider == "" {
		plan.Provider = req.Provider
	}
	if plan.Operation == "" {
		plan.Operation = "adopt"
	}
	if plan.Target == nil || strings.TrimSpace(plan.Target.Path) == "" {
		return domain.Plan{}, fmt.Errorf("工具链 %s 返回的转入托管方案缺少目标安装信息", req.Provider)
	}
	if !core.IsWithin(e.Runtime.Paths.ManagedDir, plan.Target.Path) ||
		core.SamePath(e.Runtime.Paths.ManagedDir, plan.Target.Path) {
		return domain.Plan{}, fmt.Errorf("工具链 %s 返回的托管目标不在 Lambda 托管目录内: %s", req.Provider, plan.Target.Path)
	}
	if plan.Target.Provider == "" {
		plan.Target.Provider = req.Provider
	}
	if plan.Target.ID == "" {
		plan.Target.ID = core.InstallationID(plan.Target.Provider, core.CanonicalPath(plan.Target.Path))
	}
	if plan.Target.Source == "" {
		plan.Target.Source = "managed"
	}
	plan.Target.Managed = true
	plan.Target.Provider = req.Provider
	if req.RemoveSource {
		plan.Destructive = true
	}
	// Preserve an existing Lambda selection when adopting the selected
	// installation; otherwise only activate when explicitly requested.
	if req.Activate || inst.Selected {
		plan.ActivateAfter = true
	}
	if req.RemoveSource && inst.Active && !plan.ActivateAfter {
		plan.Warnings = append(plan.Warnings, "原安装当前在 PATH 中处于激活状态；删除原目录后需重新激活托管安装或手动更新 PATH，否则相关命令可能失效。")
	}
	return e.registerPlan(plan), nil
}

// PlanUpgrade builds an upgrade plan for an installation.
func (e *Engine) PlanUpgrade(ctx context.Context, provider, installationID string) (domain.Plan, error) {
	p, err := e.requireProvider(provider)
	if err != nil {
		return domain.Plan{}, err
	}
	installer, ok := p.(core.Installer)
	if !ok {
		return domain.Plan{}, fmt.Errorf("工具链 %s 不支持升级", provider)
	}
	inst, err := e.findInstallation(ctx, provider, installationID)
	if err != nil {
		return domain.Plan{}, err
	}
	plan, err := installer.PlanUpgrade(ctx, e.Runtime, inst)
	if err != nil {
		return domain.Plan{}, err
	}
	if plan == nil {
		return domain.Plan{}, fmt.Errorf("工具链 %s 未返回升级方案", provider)
	}
	if plan.Provider == "" {
		plan.Provider = provider
	}
	if plan.Operation == "" {
		plan.Operation = "upgrade"
	}
	if plan.Target != nil && plan.Target.Provider == "" {
		plan.Target.Provider = provider
	}
	return e.registerPlan(plan), nil
}

// PlanUninstall builds an uninstall plan. Lambda-managed installations are
// removed automatically; non-managed installations only expose manual
// uninstall guidance plans with commands the user runs themselves.
func (e *Engine) PlanUninstall(ctx context.Context, provider, installationID string) (domain.Plan, error) {
	p, err := e.requireProvider(provider)
	if err != nil {
		return domain.Plan{}, err
	}
	installer, ok := p.(core.Installer)
	if !ok {
		return domain.Plan{}, fmt.Errorf("工具链 %s 不支持卸载", provider)
	}
	inst, err := e.findInstallation(ctx, provider, installationID)
	if err != nil {
		return domain.Plan{}, err
	}
	if inst.Selected {
		return domain.Plan{}, fmt.Errorf("该安装当前已被 Lambda 激活，请先切换到其他版本或取消激活后再卸载")
	}
	plan, err := installer.PlanUninstall(ctx, e.Runtime, inst)
	if err != nil {
		return domain.Plan{}, err
	}
	if plan == nil {
		return domain.Plan{}, fmt.Errorf("工具链 %s 未返回卸载方案", provider)
	}
	if !inst.Managed && !plan.Manual {
		return domain.Plan{}, fmt.Errorf("仅支持自动卸载由 Lambda 管理的安装")
	}
	if plan.Provider == "" {
		plan.Provider = provider
	}
	if plan.Operation == "" {
		plan.Operation = "uninstall"
	}
	plan.Destructive = true
	return e.registerPlan(plan), nil
}

// Apply starts a stored plan asynchronously and returns the created task.
func (e *Engine) Apply(ctx context.Context, planID string) (domain.Task, error) {
	p, err := e.lookupPlan(planID)
	if err != nil {
		return domain.Task{}, err
	}
	if p.Manual {
		return domain.Task{}, planner.ErrManualAction{Commands: append([]string{}, p.Commands...)}
	}
	return e.startTask(context.Background(), p), nil
}

// ApplyAndWait applies a plan and blocks until the task finishes. It is used
// by the CLI; cancellation of ctx cancels the task.
func (e *Engine) ApplyAndWait(ctx context.Context, planID string) (domain.Task, error) {
	p, err := e.lookupPlan(planID)
	if err != nil {
		return domain.Task{}, err
	}
	if p.Manual {
		return domain.Task{}, planner.ErrManualAction{Commands: append([]string{}, p.Commands...)}
	}
	if ctx == nil {
		ctx = context.Background()
	}
	task := e.startTask(ctx, p)
	t, waitErr := e.Tasks.Wait(ctx, task.ID)
	if waitErr != nil {
		e.Tasks.Cancel(task.ID)
		return t, waitErr
	}
	switch t.Status {
	case domain.TaskSucceeded:
		return t, nil
	case domain.TaskCanceled:
		return t, fmt.Errorf("任务已取消")
	default:
		if t.Error != "" {
			return t, errors.New(t.Error)
		}
		if t.Message != "" {
			return t, errors.New(t.Message)
		}
		return t, fmt.Errorf("任务失败")
	}
}

func (e *Engine) startTask(parent context.Context, p *planner.Plan) domain.Task {
	task := e.Tasks.Create(p.Operation, p.Title, p.Provider, p.ID)
	if err := e.Tasks.SavePlan(p.Plan); err != nil {
		e.Tasks.Log(task.ID, "warn", "保存方案记录失败，重启后将无法查看该方案: "+err.Error())
	}
	ctx, cancel := context.WithCancel(parent)
	e.Tasks.SetCancel(task.ID, cancel)
	go e.runTask(ctx, task.ID, p, cancel)
	return task
}

func (e *Engine) runTask(ctx context.Context, taskID string, p *planner.Plan, cancel context.CancelFunc) {
	defer cancel()
	e.Tasks.MarkRunning(taskID, cancel)
	rep := taskReporter{engine: e, id: taskID}
	rep.Log("info", "开始执行: "+p.Title)
	res, err := e.executePlan(ctx, p, rep)
	if ctx.Err() != nil {
		e.Tasks.Log(taskID, "warn", "任务已取消")
		e.Tasks.Finish(taskID, domain.TaskCanceled, "任务已取消", "")
		return
	}
	if err != nil {
		e.Tasks.Log(taskID, "error", err.Error())
		e.Tasks.Finish(taskID, domain.TaskFailed, "任务失败", err.Error())
		return
	}
	msg := strings.TrimSpace(res.Message)
	if msg == "" {
		msg = p.Title + " 已完成"
	}
	e.Tasks.Log(taskID, "info", "完成: "+msg)
	e.Tasks.Finish(taskID, domain.TaskSucceeded, msg, "")
}

func (e *Engine) executePlan(ctx context.Context, p *planner.Plan, rep planner.Reporter) (domain.PlanResult, error) {
	for _, sp := range p.SnapshotPaths {
		if strings.TrimSpace(sp) == "" {
			continue
		}
		targetID := p.SnapshotTargetID
		if targetID == "" {
			targetID = p.Provider
		}
		if targetID == "" {
			targetID = "lambda"
		}
		reason := p.SnapshotReason
		if reason == "" {
			reason = "应用「" + p.Title + "」前自动备份"
		}
		rep.Log("info", "创建配置快照: "+sp)
		if _, err := e.Snapshots.Create(targetID, sp, reason); err != nil {
			return domain.PlanResult{}, fmt.Errorf("创建配置快照失败: %w", err)
		}
	}
	res, err := p.Apply(ctx, rep)
	// Any attempted plan may add, remove or relocate files that storage and
	// dependency statistics depend on, even when it fails part-way.
	e.InvalidateDepsCache()
	if err != nil {
		return res, err
	}
	if strings.TrimSpace(p.RegisterScanDir) != "" {
		if err := e.addScanDir(p.Provider, p.RegisterScanDir); err != nil {
			rep.Log("warn", "记录自定义安装目录失败: "+err.Error())
		} else {
			rep.Log("info", "已添加检测目录: "+p.RegisterScanDir)
		}
	}
	if p.ActivateAfter && p.Target != nil {
		rep.Progress(96, "正在激活安装...")
		if err := e.activateInstallation(ctx, *p.Target, rep); err != nil {
			return res, fmt.Errorf("操作已完成，但激活环境失败: %w", err)
		}
		if res.Message == "" {
			res.Message = fmt.Sprintf("已激活 %s %s", p.Target.Name, p.Target.Version)
		} else if !strings.Contains(res.Message, "激活") {
			res.Message += "；已激活"
		}
	}
	return res, nil
}

// CheckUpdates compares installed toolchains against the latest versions
// advertised by each provider. Network errors are reported per provider.
func (e *Engine) CheckUpdates(ctx context.Context) domain.UpdateReport {
	if ctx == nil {
		ctx = context.Background()
	}
	scan := e.Scan(ctx)
	detByProvider := map[string]domain.Detection{}
	for _, d := range scan.Providers {
		detByProvider[d.Provider] = d
	}
	type providerResult struct {
		provider string
		info     domain.UpdateInfo
	}
	providers := e.Registry.Providers()
	results := make([]providerResult, len(providers))
	var wg sync.WaitGroup
	for i, p := range providers {
		vl, ok := p.(core.VersionLister)
		if !ok {
			continue
		}
		wg.Add(1)
		go func(i int, p core.Provider, vl core.VersionLister) {
			defer wg.Done()
			info := p.Info()
			item := domain.UpdateInfo{Provider: info.ID}
			// Prefer Lambda's selected installation, then the PATH-active one.
			var current *domain.Installation
			if det, ok := detByProvider[info.ID]; ok {
				for j := range det.Installations {
					inst := &det.Installations[j]
					if inst.Selected {
						current = inst
						break
					}
					if current == nil && inst.Active {
						current = inst
					}
				}
			}
			if current != nil {
				item.InstallationID = current.ID
				item.Current = current.Version
			}
			vctx, cancel := context.WithTimeout(ctx, versionFetchTimeout)
			opts, err := vl.ListVersions(vctx, e.Runtime)
			cancel()
			if err != nil {
				item.Error = err.Error()
				results[i] = providerResult{provider: info.ID, info: item}
				return
			}
			var latest, lts *domain.VersionOption
			for j := range opts {
				if latest == nil && opts[j].Latest {
					latest = &opts[j]
				}
				if lts == nil && opts[j].LTS {
					lts = &opts[j]
				}
			}
			if latest == nil && len(opts) > 0 {
				latest = &opts[0]
			}
			if latest != nil {
				item.Latest = latest.Version
			}
			if lts != nil {
				item.LatestLTS = lts.Version
			}
			if item.Current != "" {
				target := latest
				if info.ID == domain.ProviderJava && lts != nil {
					target = lts
				}
				if target != nil {
					item.UpdateAvailable = !versionOptionMatches(item.Current, *target)
				}
			}
			results[i] = providerResult{provider: info.ID, info: item}
		}(i, p, vl)
	}
	wg.Wait()
	report := domain.UpdateReport{CheckedAt: e.Runtime.NowTime(), Items: []domain.UpdateInfo{}}
	for _, r := range results {
		if r.provider == "" {
			continue
		}
		report.Items = append(report.Items, r.info)
	}
	return report
}

func normalizeComparableVersion(v string) string {
	v = strings.TrimSpace(v)
	if i := strings.IndexAny(v, " \t("); i > 0 {
		v = v[:i]
	}
	low := strings.ToLower(v)
	if strings.HasPrefix(low, "jdk-") {
		low = low[4:]
	}
	if strings.HasPrefix(low, "go") && len(low) > 2 && low[2] >= '0' && low[2] <= '9' {
		low = low[2:]
	}
	if strings.HasPrefix(low, "v") && len(low) > 1 && low[1] >= '0' && low[1] <= '9' {
		low = low[1:]
	}
	return low
}

func versionOptionMatches(current string, opt domain.VersionOption) bool {
	cur := normalizeComparableVersion(current)
	if cur == "" {
		return false
	}
	v := normalizeComparableVersion(opt.Version)
	if v != "" && cur == v {
		return true
	}
	label := strings.ToLower(opt.Label)
	if cur != "" && strings.Contains(label, cur) {
		return true
	}
	return false
}

// sortedProviders returns provider IDs in registry order followed by any
// remaining IDs sorted lexicographically.
func (e *Engine) sortedProviderIDs(extra map[string]domain.Installation) []string {
	seen := map[string]bool{}
	var ids []string
	for _, p := range e.Registry.Providers() {
		id := p.Info().ID
		if !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	var rest []string
	for id := range extra {
		if !seen[id] {
			rest = append(rest, id)
		}
	}
	sort.Strings(rest)
	return append(ids, rest...)
}
