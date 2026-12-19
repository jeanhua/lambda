package golang

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
	"github.com/jeanhua/lambda/internal/fetch"
	"github.com/jeanhua/lambda/internal/fsutil"
	"github.com/jeanhua/lambda/internal/planner"
)

// diskExpansionFactor is a rough expansion estimate for Go release archives
// (compressed ~70 MB, extracted ~250 MB).
const diskExpansionFactor = 3

// ErrAlreadyLatest is returned by PlanUpgrade when the installation already
// runs the newest stable Go release.
var ErrAlreadyLatest = errors.New("已是最新版本")

type installPlanOptions struct {
	Operation     string
	Title         string
	Summary       string
	ActivateAfter bool
	InstallRoot   string
	CustomRoot    bool
	Warnings      []string
}

// PlanInstall plans a managed installation of the requested Go version (or
// the latest stable release when Version is empty or "latest").
func (p *Provider) PlanInstall(ctx context.Context, rt *core.Runtime, req domain.InstallRequest) (*planner.Plan, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if rt == nil {
		return nil, errors.New("缺少运行时")
	}
	root, custom, err := core.ResolveInstallRoot(rt, req.InstallRoot, managedRoot(rt))
	if err != nil {
		return nil, err
	}
	res, err := p.resolveInstallRelease(ctx, rt, req.Version)
	if err != nil {
		return nil, err
	}
	target := filepath.Join(root, res.Version)
	return p.planInstall(ctx, rt, res, installPlanOptions{
		Operation:     "install",
		Title:         fmt.Sprintf("安装 Go %s", res.Version),
		Summary:       fmt.Sprintf("下载 Go %s（%s）并安装到 %s。", res.Version, res.RawVersion, target),
		ActivateAfter: req.Activate,
		InstallRoot:   root,
		CustomRoot:    custom,
	})
}

// PlanUpgrade plans an upgrade to the newest stable Go release. The previous
// version is never removed by the upgrade plan.
func (p *Provider) PlanUpgrade(ctx context.Context, rt *core.Runtime, inst domain.Installation) (*planner.Plan, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if rt == nil {
		return nil, errors.New("缺少运行时")
	}
	res, err := p.resolveInstallRelease(ctx, rt, "")
	if err != nil {
		return nil, err
	}
	current := NormalizeVersion(inst.Version)
	if current != "" && current == res.Version {
		return nil, ErrAlreadyLatest
	}
	target := managedInstallPath(rt, res.Version)
	var warnings []string
	if current != "" {
		warnings = append(warnings, fmt.Sprintf("旧版本 %s 将保留，不会被自动删除；确认新版本正常后可手动处理。", current))
	} else {
		warnings = append(warnings, "旧版本将保留，不会被自动删除；确认新版本正常后可手动处理。")
	}
	return p.planInstall(ctx, rt, res, installPlanOptions{
		Operation:     "upgrade",
		Title:         fmt.Sprintf("升级 Go 到 %s", res.Version),
		Summary:       fmt.Sprintf("将 Go 升级到 %s 并安装到 %s，旧版本保持不变。", res.Version, target),
		ActivateAfter: inst.Active || inst.Selected,
		Warnings:      warnings,
	})
}

func (p *Provider) planInstall(ctx context.Context, rt *core.Runtime, res resolvedRelease, opts installPlanOptions) (*planner.Plan, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := ValidateVersion(res.Version); err != nil {
		return nil, fmt.Errorf("无效的 Go 版本号 %q: %w", res.Version, err)
	}
	providerRoot := opts.InstallRoot
	if strings.TrimSpace(providerRoot) == "" {
		providerRoot = managedRoot(rt)
	}
	target := filepath.Join(providerRoot, res.Version)
	if !isDirectChild(providerRoot, target) {
		return nil, fmt.Errorf("安装目录不在 Go 托管根目录内: %s", target)
	}
	if err := ensureTargetAbsent(target); err != nil {
		return nil, err
	}
	goos, goarch := effectiveGOOS(rt), effectiveGOARCH(rt)
	exePath := goExePath(target, goos)
	managed := !opts.CustomRoot

	installation := &domain.Installation{
		ID:         core.InstallationID(providerID, core.CanonicalPath(target)),
		Provider:   providerID,
		Name:       installName(res.Version),
		Version:    res.Version,
		RawVersion: res.RawVersion,
		Path:       target,
		Executable: exePath,
		Source:     sourceManaged,
		Managed:    managed,
		Activation: managedActivation(target),
	}

	warnings := make([]string, 0, len(opts.Warnings)+2)
	warnings = append(warnings, opts.Warnings...)
	if opts.CustomRoot {
		warnings = append(warnings, core.CustomInstallRootWarning(providerRoot))
	}
	if strings.TrimSpace(res.File.SHA256) == "" {
		warnings = append(warnings, "官方发布信息未提供 SHA-256 校验值，无法校验安装包完整性。")
	}

	estimatedDownload := res.File.Size
	estimatedDisk := int64(0)
	if estimatedDownload > 0 {
		estimatedDisk = estimatedDownload * diskExpansionFactor
	}

	verifyDesc := fmt.Sprintf("校验下载文件大小与 SHA-256（%s）。", res.File.SHA256)
	if strings.TrimSpace(res.File.SHA256) == "" {
		verifyDesc = "校验下载文件大小（官方未提供 SHA-256）。"
	}
	binExe := filepath.Join(binDirName, goExeName(goos))
	steps := []domain.PlanStep{
		planner.Step(
			"下载 Go 官方安装包",
			"download",
			res.ArchivePath,
			"low",
			fmt.Sprintf("从 %s 下载 %s（%s）；若缓存已存在且校验通过则直接复用。", res.URL, res.File.Filename, formatBytes(estimatedDownload)),
		),
		planner.Step(
			"校验安装包完整性",
			"verify",
			res.ArchivePath,
			"low",
			verifyDesc,
		),
		planner.Step(
			"解压到暂存目录",
			"extract",
			target,
			"low",
			fmt.Sprintf("解压到 %s 下的临时暂存目录（去除顶层 go/ 目录），并确认 %s 存在。", filepath.Dir(target), binExe),
		),
		planner.Step(
			"移动到托管目录",
			"install",
			target,
			"low",
			fmt.Sprintf("校验通过后原子重命名暂存目录为 %s。", target),
		),
	}

	plan := planner.New(domain.Plan{
		Provider:               providerID,
		Operation:              opts.Operation,
		Title:                  opts.Title,
		Summary:                opts.Summary,
		Warnings:               warnings,
		Steps:                  steps,
		EstimatedDownloadBytes: estimatedDownload,
		EstimatedDiskBytes:     estimatedDisk,
		TargetDescription:      fmt.Sprintf("Go %s（%s/%s）", res.Version, goos, goarch),
		CreatedAt:              rt.NowTime(),
	}, func(ctx context.Context, rep planner.Reporter) (domain.PlanResult, error) {
		return p.applyInstall(ctx, rt, res, providerRoot, target, exePath, rep)
	})
	plan.Target = installation
	plan.ActivateAfter = opts.ActivateAfter
	if opts.CustomRoot {
		plan.RegisterScanDir = providerRoot
	}
	return plan, nil
}

func (p *Provider) applyInstall(ctx context.Context, rt *core.Runtime, res resolvedRelease, providerRoot, target, exePath string, rep planner.Reporter) (domain.PlanResult, error) {
	if rep == nil {
		rep = planner.NopReporter{}
	}
	if err := ctx.Err(); err != nil {
		return domain.PlanResult{}, err
	}
	if rt == nil {
		return domain.PlanResult{}, errors.New("缺少运行时")
	}
	rep.Progress(0, fmt.Sprintf("准备安装 Go %s", res.Version))
	if err := ensureTargetAbsent(target); err != nil {
		return domain.PlanResult{}, err
	}
	if err := os.MkdirAll(providerRoot, 0o755); err != nil {
		return domain.PlanResult{}, fmt.Errorf("创建 Go 安装目录失败: %w", err)
	}

	// Hold the per-archive lock for the whole install so concurrent installs of
	// the same version cannot race on the cache or the target directory.
	lock := rt.DownloadLock(res.ArchivePath)
	lock.Lock()
	defer lock.Unlock()

	if err := ensureTargetAbsent(target); err != nil {
		return domain.PlanResult{}, err
	}
	if err := ctx.Err(); err != nil {
		return domain.PlanResult{}, err
	}

	rep.Log("info", fmt.Sprintf("正在下载 Go 安装包 %s", res.File.Filename))
	rep.Progress(5, "正在下载 Go 安装包")
	downloadOpts := fetch.DownloadOptions{
		ExpectedSHA256: res.File.SHA256,
		ExpectedSize:   res.File.Size,
		Progress: func(done, total int64) {
			if done < 0 {
				return
			}
			if total > 0 {
				pct := 5 + int(done*50/total)
				if pct > 55 {
					pct = 55
				}
				rep.Progress(pct, "正在下载 Go 安装包")
			} else {
				rep.Progress(-1, "正在下载 Go 安装包")
			}
		},
	}
	if err := fetch.DownloadFile(ctx, rt.HTTP, res.URL, res.ArchivePath, downloadOpts); err != nil {
		return domain.PlanResult{}, fmt.Errorf("下载 Go 安装包失败: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return domain.PlanResult{}, err
	}
	if err := verifyArchive(res.ArchivePath, res.File); err != nil {
		// Never leave a poisoned archive in the cache.
		_ = os.Remove(res.ArchivePath)
		return domain.PlanResult{}, err
	}
	rep.Progress(58, "安装包校验通过")

	stage, err := os.MkdirTemp(providerRoot, "."+res.Version+".staging-*")
	if err != nil {
		return domain.PlanResult{}, fmt.Errorf("创建暂存目录失败: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = fsutil.SafeRemoveAll(stage)
		}
	}()

	extractProgress := func(done, total int64) {
		if total > 0 && done >= 0 {
			pct := 60 + int(done*25/total)
			if pct > 85 {
				pct = 85
			}
			rep.Progress(pct, "正在解压 Go 安装包")
		} else {
			rep.Progress(-1, "正在解压 Go 安装包")
		}
	}
	rep.Progress(60, "正在解压 Go 安装包")
	if err := fetch.ExtractArchive(ctx, res.ArchivePath, stage, 1, extractProgress); err != nil {
		return domain.PlanResult{}, fmt.Errorf("解压 Go 安装包失败: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return domain.PlanResult{}, err
	}
	goos := effectiveGOOS(rt)
	if err := verifyGoTree(stage, goos); err != nil {
		return domain.PlanResult{}, fmt.Errorf("解压后校验失败: %w", err)
	}
	rep.Progress(88, "解压完成，正在安装")
	if err := ctx.Err(); err != nil {
		return domain.PlanResult{}, err
	}
	if err := ensureTargetAbsent(target); err != nil {
		return domain.PlanResult{}, err
	}
	if err := os.Rename(stage, target); err != nil {
		if _, statErr := os.Lstat(target); statErr == nil {
			return domain.PlanResult{}, fmt.Errorf("目标目录已存在，无法安装: %s", target)
		}
		return domain.PlanResult{}, fmt.Errorf("移动到托管目录失败: %w", err)
	}
	if err := verifyGoTree(target, goos); err != nil {
		_ = fsutil.SafeRemoveAll(target)
		return domain.PlanResult{}, fmt.Errorf("安装后校验失败: %w", err)
	}
	committed = true
	rep.Log("info", fmt.Sprintf("Go %s 已安装到 %s", res.Version, target))
	rep.Progress(100, fmt.Sprintf("Go %s 安装完成", res.Version))
	return domain.PlanResult{
		Message: fmt.Sprintf("Go %s 已安装到 %s", res.Version, target),
		Outputs: map[string]string{
			"version":    res.Version,
			"path":       target,
			"executable": exePath,
		},
		ChangedPaths: []string{target},
	}, nil
}

func ensureTargetAbsent(target string) error {
	if _, err := os.Lstat(target); err == nil {
		return fmt.Errorf("目标目录已存在，无法安装: %s", target)
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("检查目标目录失败: %w", err)
	}
	return nil
}

func verifyArchive(path string, file ReleaseFile) error {
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("读取安装包失败: %w", err)
	}
	if file.Size > 0 && info.Size() != file.Size {
		return fmt.Errorf("安装包大小校验失败: 期望 %d 字节，实际 %d 字节", file.Size, info.Size())
	}
	if expected := strings.TrimSpace(file.SHA256); expected != "" {
		got, err := fetch.SHA256File(path)
		if err != nil {
			return fmt.Errorf("计算安装包 SHA-256 失败: %w", err)
		}
		if !strings.EqualFold(got, expected) {
			return fmt.Errorf("安装包 SHA-256 校验失败: 期望 %s，实际 %s", strings.ToLower(expected), got)
		}
	}
	return nil
}

func verifyGoTree(root, goos string) error {
	exe := goExePath(root, goos)
	info, err := os.Stat(exe)
	if err != nil {
		return fmt.Errorf("未找到 Go 可执行文件 %s: %w", exe, err)
	}
	if info.IsDir() {
		return fmt.Errorf("%s 不是可执行文件", exe)
	}
	return nil
}

// PlanUninstall plans removal of a Lambda-managed Go installation. System
// installations produce manual uninstall guidance instead of automatic
// deletion; managed non-version directories and the currently active version
// are refused.
func (p *Provider) PlanUninstall(ctx context.Context, rt *core.Runtime, inst domain.Installation) (*planner.Plan, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if rt == nil {
		return nil, errors.New("缺少运行时")
	}
	if !inst.Managed {
		return p.planManualUninstall(rt, inst)
	}
	target, version, err := validateUninstallTarget(rt, inst)
	if err != nil {
		return nil, err
	}
	display := version
	if display == "" {
		display = filepath.Base(target)
	}
	steps := []domain.PlanStep{
		planner.Step(
			"删除 Go 安装目录",
			"delete",
			target,
			"medium",
			fmt.Sprintf("递归删除 %s，此操作不可恢复。", target),
		),
		planner.Step(
			"确认目录已移除",
			"verify",
			target,
			"low",
			"检查目标目录已不存在。",
		),
	}
	plan := planner.New(domain.Plan{
		Provider:  providerID,
		Operation: "uninstall",
		Title:     fmt.Sprintf("卸载 Go %s", display),
		Summary:   fmt.Sprintf("永久删除由 Lambda 托管的 Go 目录 %s。", target),
		Warnings: []string{
			"卸载会永久删除该 Go 版本目录，且无法恢复。",
			"Go 模块缓存、构建缓存和 GOPATH/bin 中的工具不会被删除。",
		},
		Steps:             steps,
		Destructive:       true,
		TargetDescription: target,
		CreatedAt:         rt.NowTime(),
	}, func(ctx context.Context, rep planner.Reporter) (domain.PlanResult, error) {
		if rep == nil {
			rep = planner.NopReporter{}
		}
		if err := ctx.Err(); err != nil {
			return domain.PlanResult{}, err
		}
		cleanTarget, _, err := validateUninstallTarget(rt, inst)
		if err != nil {
			return domain.PlanResult{}, err
		}
		rep.Progress(0, fmt.Sprintf("正在卸载 Go %s", display))
		if err := ctx.Err(); err != nil {
			return domain.PlanResult{}, err
		}
		if err := fsutil.SafeRemoveAll(cleanTarget); err != nil {
			return domain.PlanResult{}, fmt.Errorf("删除 Go 安装目录失败: %w", err)
		}
		if err := ctx.Err(); err != nil {
			return domain.PlanResult{}, err
		}
		if _, err := os.Lstat(cleanTarget); err == nil {
			return domain.PlanResult{}, fmt.Errorf("卸载校验失败：目录仍然存在 %s", cleanTarget)
		} else if !os.IsNotExist(err) {
			return domain.PlanResult{}, fmt.Errorf("卸载校验失败: %w", err)
		}
		rep.Log("info", fmt.Sprintf("已删除 Go 安装目录 %s", cleanTarget))
		rep.Progress(100, fmt.Sprintf("Go %s 已卸载", display))
		return domain.PlanResult{
			Message:      fmt.Sprintf("Go %s 已卸载", display),
			Outputs:      map[string]string{"path": cleanTarget},
			ChangedPaths: []string{cleanTarget},
		}, nil
	})
	return plan, nil
}

func (p *Provider) planManualUninstall(rt *core.Runtime, inst domain.Installation) (*planner.Plan, error) {
	target, err := core.ValidateManualUninstallPath(rt, inst.Path)
	if err != nil {
		return nil, err
	}
	display := NormalizeVersion(inst.Version)
	if display == "" {
		display = filepath.Base(target)
	}
	warnings := []string{
		"该 Go 安装不属于 Lambda 托管安装，Lambda 不会自动删除它。",
		"手动卸载会永久删除该目录，且无法恢复；若通过系统包管理器、安装程序或其他版本管理器安装，建议优先使用对应工具卸载。",
		"卸载不会自动清理 PATH、GOROOT 或用户环境变量，请按需手动调整。",
	}
	if inst.Active {
		warnings = append(warnings, "该安装当前处于激活状态，请先切换或取消激活并关闭占用该目录的进程。")
	}
	command := core.ManualRemoveCommand(rt.GOOS, target)
	summary := fmt.Sprintf("该 Go 安装（%s）位于 Lambda 托管目录之外，Lambda 不会自动删除；请确认路径后手动执行卸载命令。", target)
	return planner.ManualPlan(domain.Plan{
		Provider:          providerID,
		Operation:         "uninstall",
		Title:             fmt.Sprintf("手动卸载 Go %s", display),
		Summary:           summary,
		Warnings:          warnings,
		Destructive:       true,
		TargetDescription: target,
		CreatedAt:         rt.NowTime(),
	}, []string{command}, summary), nil
}

func validateUninstallTarget(rt *core.Runtime, inst domain.Installation) (target, version string, err error) {
	if !inst.Managed {
		return "", "", errors.New("拒绝卸载：仅支持卸载由 Lambda 托管的 Go 安装")
	}
	rawPath := strings.TrimSpace(inst.Path)
	if rawPath == "" {
		return "", "", errors.New("拒绝卸载：安装路径为空")
	}
	target = filepath.Clean(rawPath)
	if !filepath.IsAbs(target) {
		return "", "", fmt.Errorf("拒绝卸载：安装路径必须是绝对路径: %s", inst.Path)
	}
	managedBase := strings.TrimSpace(rt.Paths.ManagedDir)
	if managedBase == "" {
		return "", "", errors.New("拒绝卸载：未配置托管目录")
	}
	managedBase = filepath.Clean(managedBase)
	providerRoot := filepath.Join(managedBase, managedSubdir)
	if core.SamePath(target, managedBase) || core.SamePath(target, providerRoot) {
		return "", "", fmt.Errorf("拒绝卸载 Go 托管根目录: %s", target)
	}
	if !core.IsWithin(managedBase, target) || !core.IsWithin(providerRoot, target) {
		return "", "", fmt.Errorf("拒绝卸载：目录不在 Go 托管根目录内: %s", target)
	}
	if !core.SamePath(filepath.Dir(target), providerRoot) {
		return "", "", fmt.Errorf("拒绝卸载：只能删除 %s 下的版本目录: %s", providerRoot, target)
	}
	version = NormalizeVersion(inst.Version)
	if version == "" {
		version = filepath.Base(target)
	}
	if inst.Active {
		return "", "", fmt.Errorf("无法卸载当前激活的 Go 版本 %s，请先切换到其他版本后再卸载", version)
	}
	return target, version, nil
}

func formatBytes(n int64) string {
	if n <= 0 {
		return "大小未知"
	}
	const unit = int64(1024)
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := unit, 0
	for v := n / unit; v >= unit; v /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGTPE"[exp])
}
