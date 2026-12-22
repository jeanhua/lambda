package engine

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
	"github.com/jeanhua/lambda/internal/fsutil"
	"github.com/jeanhua/lambda/internal/planner"
)

func formatBytesSimple(n int64) string {
	if n < 0 {
		n = 0
	}
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	units := [...]string{"KB", "MB", "GB", "TB", "PB", "EB"}
	value := float64(n) / unit
	i := 0
	for value >= unit && i < len(units)-1 {
		value /= unit
		i++
	}
	return fmt.Sprintf("%.1f %s", value, units[i])
}

func hasRegularFile(dir, name string) bool {
	info, err := os.Stat(filepath.Join(dir, name))
	return err == nil && info.Mode().IsRegular()
}

func artifactLocation(provider, name, path, description, risk string) domain.StorageLocation {
	clean := filepath.Clean(path)
	return domain.StorageLocation{
		ID:          core.LocationID(provider, "artifact", core.CanonicalPath(clean)),
		Provider:    provider,
		Kind:        "artifact",
		Name:        name,
		Description: description,
		Path:        clean,
		Cleanable:   true,
		Relocatable: false,
		Risk:        risk,
		Exists:      true,
	}
}

// workspaceArtifacts scans only the user-configured workspace roots for
// well-known project artifacts (node_modules, Cargo target, CMake build,
// Maven target). Symlinked directories and VCS metadata are never followed.
func (e *Engine) workspaceArtifacts(ctx context.Context, roots []string) ([]domain.StorageLocation, []string) {
	var out []domain.StorageLocation
	var warnings []string
	seenRoot := map[string]bool{}
	for _, root := range roots {
		if err := ctx.Err(); err != nil {
			warnings = append(warnings, "工作区扫描已取消")
			break
		}
		root = strings.TrimSpace(root)
		if root == "" {
			continue
		}
		abs, err := filepath.Abs(root)
		if err != nil {
			warnings = append(warnings, fmt.Sprintf("无效的工作区路径 %q: %v", root, err))
			continue
		}
		key := core.CanonicalPath(abs)
		if seenRoot[key] {
			continue
		}
		seenRoot[key] = true
		info, err := os.Lstat(abs)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				warnings = append(warnings, "工作区目录不存在: "+abs)
			} else {
				warnings = append(warnings, fmt.Sprintf("无法访问工作区目录 %s: %v", abs, err))
			}
			continue
		}
		if info.Mode()&os.ModeSymlink != 0 {
			if resolved, err := filepath.EvalSymlinks(abs); err == nil {
				abs = resolved
			}
		}
		info, err = os.Stat(abs)
		if err != nil || !info.IsDir() {
			warnings = append(warnings, "工作区路径不是目录: "+abs)
			continue
		}
		var count int
		err = filepath.WalkDir(abs, func(path string, d fs.DirEntry, walkErr error) error {
			count++
			if count%128 == 0 {
				if err := ctx.Err(); err != nil {
					return err
				}
			}
			if walkErr != nil {
				if d != nil && d.IsDir() {
					return fs.SkipDir
				}
				return nil
			}
			if path == abs {
				return nil
			}
			if d.Type()&os.ModeSymlink != 0 {
				return nil
			}
			if !d.IsDir() {
				return nil
			}
			name := d.Name()
			switch name {
			case ".git", ".hg", ".svn", ".idea", ".vscode":
				return fs.SkipDir
			case "node_modules":
				out = append(out, artifactLocation(
					domain.ProviderNode, "node_modules", path,
					"项目依赖目录（可由 npm/pnpm/yarn 重新安装；清理时默认移入隔离区，可恢复）", "low"))
				return fs.SkipDir
			case "target":
				parent := filepath.Dir(path)
				if hasRegularFile(parent, "Cargo.toml") {
					out = append(out, artifactLocation(
						domain.ProviderRust, "Cargo target", path,
						"Rust 构建产物目录（可通过 cargo build 重新生成）", "low"))
					return fs.SkipDir
				}
				if hasRegularFile(parent, "pom.xml") {
					out = append(out, artifactLocation(
						domain.ProviderJava, "Maven target", path,
						"Maven 构建产物目录（可通过 mvn package 重新生成）", "low"))
					return fs.SkipDir
				}
			case "build":
				if hasRegularFile(path, "CMakeCache.txt") {
					out = append(out, artifactLocation(
						domain.ProviderCPP, "CMake 构建目录", path,
						"CMake 构建目录（包含 CMakeCache.txt，可通过 cmake 重新生成）", "low"))
					return fs.SkipDir
				}
			}
			return nil
		})
		if err != nil {
			if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
				warnings = append(warnings, "工作区扫描已取消")
				break
			}
			warnings = append(warnings, fmt.Sprintf("扫描工作区 %s 时出错: %v", abs, err))
		}
	}
	return out, warnings
}

// collectLocations gathers provider-declared storage locations plus project
// artifacts found inside user-configured workspace roots.
func (e *Engine) collectLocations(ctx context.Context) ([]domain.StorageLocation, []string) {
	var locs []domain.StorageLocation
	var warnings []string
	seen := map[string]bool{}
	for _, p := range e.Registry.Providers() {
		ss, ok := p.(core.StorageSource)
		if !ok {
			continue
		}
		items, err := ss.StorageLocations(ctx, e.Runtime)
		if err != nil {
			warnings = append(warnings, fmt.Sprintf("%s 存储位置枚举失败: %v", p.Info().Name, err))
			continue
		}
		pid := p.Info().ID
		for _, loc := range items {
			if strings.TrimSpace(loc.Path) == "" {
				continue
			}
			if loc.Provider == "" {
				loc.Provider = pid
			}
			loc.Path = filepath.Clean(loc.Path)
			if loc.ID == "" {
				loc.ID = core.LocationID(loc.Provider, loc.Kind, core.CanonicalPath(loc.Path))
			}
			if seen[loc.ID] {
				continue
			}
			seen[loc.ID] = true
			if _, err := os.Stat(loc.Path); err == nil {
				loc.Exists = true
			} else {
				loc.Exists = false
			}
			locs = append(locs, loc)
		}
	}
	roots := e.Store.Snapshot().Settings.WorkspaceRoots
	arts, wsWarnings := e.workspaceArtifacts(ctx, roots)
	warnings = append(warnings, wsWarnings...)
	for _, loc := range arts {
		if seen[loc.ID] {
			continue
		}
		seen[loc.ID] = true
		locs = append(locs, loc)
	}
	return locs, warnings
}

type measureResult struct {
	index int
	stats fsutil.DirStats
	err   error
}

// scanDeps measures storage locations and global packages, and returns a
// report used by the GUI and CLI to display disk usage. Callers that want the
// engine cache should use DepsScan, DepsScanCached or RefreshDepsCache.
func (e *Engine) scanDeps(ctx context.Context) (domain.StorageReport, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return domain.StorageReport{}, err
	}
	start := time.Now()
	now := e.Runtime.NowTime()
	report := domain.StorageReport{
		ScannedAt: now,
		Locations: []domain.StorageLocation{},
		Packages:  []domain.GlobalPackage{},
	}
	locs, warnings := e.collectLocations(ctx)
	report.Warnings = append(report.Warnings, warnings...)

	results := make(chan measureResult, len(locs))
	sem := make(chan struct{}, 4)
	var wg sync.WaitGroup
	for i := range locs {
		if !locs[i].Exists {
			continue
		}
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			st, err := fsutil.MeasureDir(ctx, locs[i].Path)
			results <- measureResult{index: i, stats: st, err: err}
		}(i)
	}
	wg.Wait()
	close(results)
	for r := range results {
		loc := &locs[r.index]
		if r.err != nil {
			loc.ScanError = r.err.Error()
			continue
		}
		loc.SizeBytes = r.stats.Bytes
		loc.FileCount = r.stats.Files
		loc.LastModified = r.stats.LastModified
	}
	if err := ctx.Err(); err != nil {
		report.Locations = locs
		return report, err
	}

	seenPkg := map[string]bool{}
	for _, p := range e.Registry.Providers() {
		pm, ok := p.(core.PackageManager)
		if !ok {
			continue
		}
		pid := p.Info().ID
		pkgs, err := pm.GlobalPackages(ctx, e.Runtime)
		if err != nil {
			report.Warnings = append(report.Warnings, fmt.Sprintf("%s 全局包扫描失败: %v", p.Info().Name, err))
			continue
		}
		for _, pkg := range pkgs {
			if err := ctx.Err(); err != nil {
				report.Locations = locs
				return report, err
			}
			if pkg.Provider == "" {
				pkg.Provider = pid
			}
			if pkg.ID == "" {
				pkg.ID = core.PackageID(pkg.Provider, pkg.Manager, pkg.Name, pkg.Version, pkg.Path)
			}
			if seenPkg[pkg.ID] {
				continue
			}
			seenPkg[pkg.ID] = true
			if pkg.Path != "" {
				if info, err := os.Stat(pkg.Path); err == nil {
					if info.IsDir() {
						if st, err := fsutil.MeasureDir(ctx, pkg.Path); err == nil {
							pkg.SizeBytes = st.Bytes
						}
					} else {
						pkg.SizeBytes = info.Size()
					}
				}
			}
			report.Packages = append(report.Packages, pkg)
		}
	}

	var otherBytes int64
	for _, loc := range locs {
		if !loc.Exists || loc.ScanError != "" {
			continue
		}
		switch loc.Kind {
		case "cache":
			report.CacheBytes += loc.SizeBytes
		case "tools":
			report.ToolsBytes += loc.SizeBytes
		case "artifact":
			report.ArtifactBytes += loc.SizeBytes
		default:
			otherBytes += loc.SizeBytes
		}
	}
	var extraPkgBytes int64
	for _, pkg := range report.Packages {
		report.PackageBytes += pkg.SizeBytes
		covered := false
		if pkg.Path != "" {
			for _, loc := range locs {
				if !loc.Exists || loc.ScanError != "" || loc.SizeBytes <= 0 {
					continue
				}
				if core.IsWithin(loc.Path, pkg.Path) && !core.SamePath(loc.Path, e.Runtime.Paths.Home) {
					covered = true
					break
				}
			}
		}
		if !covered {
			extraPkgBytes += pkg.SizeBytes
		}
	}
	report.Locations = locs
	report.TotalBytes = report.CacheBytes + report.ToolsBytes + report.ArtifactBytes + otherBytes + extraPkgBytes
	report.DurationMS = time.Since(start).Milliseconds()
	return report, nil
}

func (e *Engine) validateCleanupLocation(loc domain.StorageLocation, roots []string) error {
	path := strings.TrimSpace(loc.Path)
	if path == "" {
		return fmt.Errorf("清理路径为空")
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return fmt.Errorf("无效的清理路径 %q: %w", path, err)
	}
	clean := filepath.Clean(abs)
	if clean == "." || clean == string(filepath.Separator) || clean == filepath.VolumeName(clean)+string(filepath.Separator) {
		return fmt.Errorf("拒绝清理根目录 %s", clean)
	}
	protected := []string{
		e.Runtime.Paths.Home,
		e.Runtime.Paths.DataDir,
		e.Runtime.Paths.ConfigDir,
		e.Runtime.Paths.ManagedDir,
		e.Runtime.Paths.CacheDir,
	}
	for _, pr := range protected {
		if strings.TrimSpace(pr) == "" {
			continue
		}
		if core.IsWithin(clean, pr) {
			return fmt.Errorf("拒绝清理受保护路径 %s（它是或包含 %s）", clean, pr)
		}
	}
	// Never delete anything inside Lambda's managed, data or config trees.
	inner := []string{e.Runtime.Paths.ManagedDir, e.Runtime.Paths.DataDir, e.Runtime.Paths.ConfigDir}
	for _, in := range inner {
		if strings.TrimSpace(in) == "" {
			continue
		}
		if core.IsWithin(in, clean) {
			return fmt.Errorf("拒绝清理 Lambda 自身管理的路径 %s", clean)
		}
	}
	if loc.Kind == "artifact" {
		inRoot := false
		for _, root := range roots {
			if strings.TrimSpace(root) != "" && core.IsWithin(root, clean) && !core.SamePath(root, clean) {
				inRoot = true
				break
			}
		}
		if !inRoot {
			return fmt.Errorf("项目产物 %s 不在任何已配置的工作区目录内", clean)
		}
	}
	return nil
}

// PlanCleanup builds a cleanup plan for storage locations. The default mode
// moves directories into Lambda's quarantine area; "permanent" deletes them
// irreversibly and is marked destructive.
func (e *Engine) PlanCleanup(ctx context.Context, req domain.CleanupRequest) (domain.Plan, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	mode := strings.ToLower(strings.TrimSpace(req.Mode))
	if mode == "" {
		mode = "quarantine"
	}
	if mode != "quarantine" && mode != "permanent" {
		return domain.Plan{}, fmt.Errorf("未知的清理模式 %q（可选 quarantine 或 permanent）", req.Mode)
	}
	if len(req.IDs) == 0 {
		return domain.Plan{}, fmt.Errorf("请选择需要清理的存储位置")
	}
	locs, _ := e.collectLocations(ctx)
	byID := map[string]domain.StorageLocation{}
	for _, loc := range locs {
		byID[loc.ID] = loc
	}
	roots := e.Store.Snapshot().Settings.WorkspaceRoots
	seen := map[string]bool{}
	var targets []domain.StorageLocation
	var sizes []int64
	for _, rawID := range req.IDs {
		id := strings.TrimSpace(rawID)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		loc, ok := byID[id]
		if !ok {
			return domain.Plan{}, fmt.Errorf("存储位置不存在或已变化: %s（请重新扫描）", id)
		}
		if !loc.Cleanable {
			return domain.Plan{}, fmt.Errorf("存储位置「%s」不支持清理", loc.Name)
		}
		if !loc.Exists {
			return domain.Plan{}, fmt.Errorf("目录不存在: %s", loc.Path)
		}
		if err := e.validateCleanupLocation(loc, roots); err != nil {
			return domain.Plan{}, err
		}
		info, err := os.Lstat(loc.Path)
		if err != nil {
			return domain.Plan{}, fmt.Errorf("无法访问 %s: %w", loc.Path, err)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return domain.Plan{}, fmt.Errorf("拒绝清理符号链接 %s，请直接处理其指向的目标", loc.Path)
		}
		st, err := fsutil.MeasureDir(ctx, loc.Path)
		if err != nil {
			return domain.Plan{}, fmt.Errorf("计算 %s 占用失败: %w", loc.Path, err)
		}
		targets = append(targets, loc)
		sizes = append(sizes, st.Bytes)
	}
	if len(targets) == 0 {
		return domain.Plan{}, fmt.Errorf("请选择需要清理的存储位置")
	}
	var totalBytes int64
	for _, s := range sizes {
		totalBytes += s
	}
	provider := targets[0].Provider
	for _, loc := range targets[1:] {
		if loc.Provider != provider {
			provider = "lambda"
			break
		}
	}
	var steps []domain.PlanStep
	var warnings []string
	title := "清理缓存（移至隔离区）"
	if mode == "quarantine" {
		for i, loc := range targets {
			steps = append(steps, planner.Step(
				"移入隔离区: "+loc.Name,
				"quarantine",
				loc.Path,
				loc.Risk,
				fmt.Sprintf("约 %s；原位置会被移除，可在隔离区恢复。", formatBytesSimple(sizes[i])),
			))
		}
		warnings = append(warnings,
			"清理会将目录移动到 Lambda 隔离区，可在「依赖与空间」中恢复。",
			"请先关闭正在使用这些目录的程序；缓存通常会在下次使用时自动重建。",
		)
	} else {
		title = "永久删除缓存"
		for i, loc := range targets {
			steps = append(steps, planner.Step(
				"永久删除: "+loc.Name,
				"delete",
				loc.Path,
				"high",
				fmt.Sprintf("约 %s；删除后无法通过 Lambda 恢复。", formatBytesSimple(sizes[i])),
			))
		}
		warnings = append(warnings,
			"永久删除后无法恢复，请确认这些缓存可以重新生成。",
			"请先关闭正在使用这些目录的程序。",
		)
	}
	summary := fmt.Sprintf("%s %d 个缓存位置，共约 %s。", map[bool]string{true: "永久删除", false: "隔离清理"}[mode == "permanent"], len(targets), formatBytesSimple(totalBytes))
	targetsCopy := append([]domain.StorageLocation(nil), targets...)
	plan := planner.New(domain.Plan{
		Provider:          provider,
		Operation:         "deps.clean",
		Title:             title,
		Summary:           summary,
		Steps:             steps,
		Warnings:          warnings,
		Destructive:       mode == "permanent",
		TargetDescription: fmt.Sprintf("%d 个存储位置", len(targetsCopy)),
	}, func(ctx context.Context, rep planner.Reporter) (domain.PlanResult, error) {
		var changed []string
		var quarantined []string
		total := len(targetsCopy)
		for i, loc := range targetsCopy {
			if err := ctx.Err(); err != nil {
				return domain.PlanResult{}, err
			}
			rep.Progress(i*100/total, fmt.Sprintf("正在清理 (%d/%d): %s", i+1, total, loc.Name))
			currentRoots := e.Store.Snapshot().Settings.WorkspaceRoots
			if err := e.validateCleanupLocation(loc, currentRoots); err != nil {
				return domain.PlanResult{}, fmt.Errorf("安全校验失败: %w", err)
			}
			if _, err := os.Lstat(loc.Path); err != nil {
				if errors.Is(err, os.ErrNotExist) {
					continue
				}
				return domain.PlanResult{}, fmt.Errorf("无法访问 %s: %w", loc.Path, err)
			}
			if mode == "permanent" {
				if err := fsutil.SafeRemoveAll(loc.Path); err != nil {
					return domain.PlanResult{}, fmt.Errorf("删除 %s 失败: %w", loc.Path, err)
				}
				if _, err := os.Lstat(loc.Path); err == nil {
					return domain.PlanResult{}, fmt.Errorf("删除 %s 后路径仍然存在", loc.Path)
				}
				changed = append(changed, loc.Path)
				rep.Log("info", "已永久删除 "+loc.Path)
				continue
			}
			rec, err := e.quarantineLocation(ctx, loc)
			if err != nil {
				return domain.PlanResult{}, fmt.Errorf("隔离 %s 失败: %w", loc.Path, err)
			}
			quarantined = append(quarantined, rec.ID)
			changed = append(changed, loc.Path, rec.QuarantinePath)
			rep.Log("info", fmt.Sprintf("已隔离 %s -> %s（记录 %s）", loc.Path, rec.QuarantinePath, rec.ID))
		}
		msg := fmt.Sprintf("已清理 %d 个存储位置，释放约 %s", total, formatBytesSimple(totalBytes))
		outputs := map[string]string{}
		if len(quarantined) > 0 {
			msg = fmt.Sprintf("已将 %d 个存储位置移入隔离区，可随时恢复（约 %s）", len(quarantined), formatBytesSimple(totalBytes))
			outputs["quarantineIds"] = strings.Join(quarantined, ",")
		}
		rep.Progress(100, msg)
		return domain.PlanResult{Message: msg, ChangedPaths: changed, Outputs: outputs}, nil
	})
	return e.registerPlan(plan), nil
}

func (e *Engine) resolveGlobalPackage(ctx context.Context, packageID string) (domain.GlobalPackage, core.PackageManager, string, error) {
	packageID = strings.TrimSpace(packageID)
	if packageID == "" {
		return domain.GlobalPackage{}, nil, "", fmt.Errorf("全局包 ID 不能为空")
	}
	providerID := packageID
	if i := strings.IndexByte(packageID, ':'); i > 0 {
		providerID = packageID[:i]
	}
	p, ok := e.Registry.Get(providerID)
	if !ok {
		return domain.GlobalPackage{}, nil, "", fmt.Errorf("无法识别该全局包所属的工具链 %q", providerID)
	}
	pm, ok := p.(core.PackageManager)
	if !ok {
		return domain.GlobalPackage{}, nil, "", fmt.Errorf("工具链 %s 不支持管理全局包", providerID)
	}
	pkgs, err := pm.GlobalPackages(ctx, e.Runtime)
	if err != nil {
		return domain.GlobalPackage{}, nil, "", fmt.Errorf("读取全局包列表失败: %w", err)
	}
	for _, pkg := range pkgs {
		if pkg.Provider == "" {
			pkg.Provider = providerID
		}
		if pkg.ID == "" {
			pkg.ID = core.PackageID(pkg.Provider, pkg.Manager, pkg.Name, pkg.Version, pkg.Path)
		}
		if pkg.ID == packageID {
			return pkg, pm, providerID, nil
		}
	}
	return domain.GlobalPackage{}, nil, "", fmt.Errorf("未找到该全局包（可能已被卸载或升级，请刷新列表）")
}

func packageActionIDs(req domain.PackageActionRequest) []string {
	raw := req.PackageIDs
	if len(raw) == 0 && strings.TrimSpace(req.PackageID) != "" {
		raw = []string{req.PackageID}
	}
	seen := make(map[string]bool, len(raw))
	ids := make([]string, 0, len(raw))
	for _, id := range raw {
		id = strings.TrimSpace(id)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		ids = append(ids, id)
	}
	return ids
}

// combinePackagePlans merges several single-package plans into one executable
// plan that applies them sequentially while reporting overall progress.
func combinePackagePlans(plans []*planner.Plan, operation, actionLabel string) *planner.Plan {
	count := len(plans)
	combined := domain.Plan{
		Operation:         operation,
		Title:             fmt.Sprintf("%s %d 个全局包", actionLabel, count),
		Summary:           fmt.Sprintf("依次%s %d 个全局包；任一操作失败时停止后续步骤。", actionLabel, count),
		TargetDescription: fmt.Sprintf("%d 个全局包", count),
		Steps:             []domain.PlanStep{},
		Warnings:          []string{},
	}
	providers := map[string]bool{}
	warnings := map[string]bool{}
	for _, p := range plans {
		if p == nil {
			continue
		}
		if p.Provider != "" {
			providers[p.Provider] = true
		}
		combined.Steps = append(combined.Steps, p.Steps...)
		for _, w := range p.Warnings {
			if w != "" && !warnings[w] {
				warnings[w] = true
				combined.Warnings = append(combined.Warnings, w)
			}
		}
		combined.Commands = append(combined.Commands, p.Commands...)
		combined.RequiresElevation = combined.RequiresElevation || p.RequiresElevation
		combined.RequiresRestart = combined.RequiresRestart || p.RequiresRestart
		combined.Destructive = combined.Destructive || p.Destructive
		combined.EstimatedDownloadBytes += p.EstimatedDownloadBytes
		combined.EstimatedDiskBytes += p.EstimatedDiskBytes
	}
	if len(providers) == 1 {
		for id := range providers {
			combined.Provider = id
		}
	}
	return planner.New(combined, func(ctx context.Context, rep planner.Reporter) (domain.PlanResult, error) {
		var messages []string
		var changed []string
		outputs := map[string]string{}
		for i, p := range plans {
			if err := ctx.Err(); err != nil {
				return domain.PlanResult{}, err
			}
			if p == nil || p.Apply == nil {
				continue
			}
			base := 0
			if count > 0 {
				base = i * 100 / count
			}
			stepRep := planner.FuncReporter{
				OnProgress: func(percent int, message string) {
					if percent < 0 {
						percent = 0
					}
					if percent > 100 {
						percent = 100
					}
					overall := base
					if count > 0 {
						overall = base + percent/count
					}
					rep.Progress(overall, message)
				},
				OnLog: func(level, message string) {
					rep.Log(level, message)
				},
			}
			res, err := p.Apply(ctx, stepRep)
			if err != nil {
				return domain.PlanResult{}, fmt.Errorf("第 %d/%d 个全局包%s失败: %w", i+1, count, actionLabel, err)
			}
			if res.Message != "" {
				messages = append(messages, res.Message)
			}
			changed = append(changed, res.ChangedPaths...)
			for k, v := range res.Outputs {
				key := k
				if _, exists := outputs[key]; exists {
					key = fmt.Sprintf("%s.%d", k, i+1)
				}
				outputs[key] = v
			}
		}
		rep.Progress(100, fmt.Sprintf("已完成 %d 个全局包%s", count, actionLabel))
		return domain.PlanResult{
			Message:      strings.Join(messages, "；"),
			Outputs:      outputs,
			ChangedPaths: changed,
		}, nil
	})
}

func (e *Engine) buildPackageUninstallPlan(ctx context.Context, packageID string) (*planner.Plan, error) {
	pkg, pm, providerID, err := e.resolveGlobalPackage(ctx, packageID)
	if err != nil {
		return nil, err
	}
	plan, err := pm.PlanUninstallPackage(ctx, e.Runtime, pkg)
	if err != nil {
		return nil, err
	}
	if plan == nil {
		return nil, fmt.Errorf("工具链未返回卸载方案")
	}
	if plan.Provider == "" {
		plan.Provider = providerID
	}
	if plan.Operation == "" {
		plan.Operation = "package.uninstall"
	}
	if plan.Title == "" {
		plan.Title = "卸载全局包 " + pkg.Name
	}
	plan.Destructive = true
	return plan, nil
}

// PlanPackageUninstall builds a plan that uninstalls one or more global
// packages using the package managers' own commands.
func (e *Engine) PlanPackageUninstall(ctx context.Context, req domain.PackageActionRequest) (domain.Plan, error) {
	ids := packageActionIDs(req)
	if len(ids) == 0 {
		return domain.Plan{}, fmt.Errorf("全局包 ID 不能为空")
	}
	if len(ids) == 1 {
		plan, err := e.buildPackageUninstallPlan(ctx, ids[0])
		if err != nil {
			return domain.Plan{}, err
		}
		return e.registerPlan(plan), nil
	}
	plans := make([]*planner.Plan, 0, len(ids))
	for _, id := range ids {
		plan, err := e.buildPackageUninstallPlan(ctx, id)
		if err != nil {
			return domain.Plan{}, err
		}
		plans = append(plans, plan)
	}
	return e.registerPlan(combinePackagePlans(plans, "package.uninstall", "卸载")), nil
}

func (e *Engine) buildPackageUpgradePlan(ctx context.Context, packageID string) (*planner.Plan, error) {
	pkg, pm, providerID, err := e.resolveGlobalPackage(ctx, packageID)
	if err != nil {
		return nil, err
	}
	plan, err := pm.PlanUpgradePackage(ctx, e.Runtime, pkg)
	if err != nil {
		return nil, err
	}
	if plan == nil {
		return nil, fmt.Errorf("工具链未返回升级方案")
	}
	if plan.Provider == "" {
		plan.Provider = providerID
	}
	if plan.Operation == "" {
		plan.Operation = "package.upgrade"
	}
	if plan.Title == "" {
		plan.Title = "升级全局包 " + pkg.Name
	}
	return plan, nil
}

// PlanPackageUpgrade builds a plan that upgrades one or more global packages
// through their package managers.
func (e *Engine) PlanPackageUpgrade(ctx context.Context, req domain.PackageActionRequest) (domain.Plan, error) {
	ids := packageActionIDs(req)
	if len(ids) == 0 {
		return domain.Plan{}, fmt.Errorf("全局包 ID 不能为空")
	}
	if len(ids) == 1 {
		plan, err := e.buildPackageUpgradePlan(ctx, ids[0])
		if err != nil {
			return domain.Plan{}, err
		}
		return e.registerPlan(plan), nil
	}
	plans := make([]*planner.Plan, 0, len(ids))
	for _, id := range ids {
		plan, err := e.buildPackageUpgradePlan(ctx, id)
		if err != nil {
			return domain.Plan{}, err
		}
		plans = append(plans, plan)
	}
	return e.registerPlan(combinePackagePlans(plans, "package.upgrade", "升级")), nil
}
