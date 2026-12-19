package python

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

type installPlanOptions struct {
	Operation     string
	Title         string
	Summary       string
	ActivateAfter bool
	InstallRoot   string
	CustomRoot    bool
	Warnings      []string
}

// PlanInstall plans a managed installation of the requested Python version
// using python-build-standalone archives. Empty, "latest" and "stable" select
// the newest stable release.
func (p *Provider) PlanInstall(ctx context.Context, rt *core.Runtime, req domain.InstallRequest) (*planner.Plan, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if rt == nil {
		return nil, errNoRuntime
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
	warnings := []string{}
	if req.Activate {
		warnings = append(warnings, "激活会修改用户级 PATH 环境变量，需要重新打开终端后生效。")
	}
	return p.planInstall(ctx, rt, res, installPlanOptions{
		Operation:     "install",
		Title:         fmt.Sprintf("安装 Python %s", res.Version),
		Summary:       fmt.Sprintf("下载 Python %s（%s）并安装到 %s。", res.Version, res.RawVersion, target),
		ActivateAfter: req.Activate,
		InstallRoot:   root,
		CustomRoot:    custom,
		Warnings:      warnings,
	})
}

// PlanUpgrade plans an upgrade to the newest stable Python release. The
// previous version is kept.
func (p *Provider) PlanUpgrade(ctx context.Context, rt *core.Runtime, inst domain.Installation) (*planner.Plan, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if rt == nil {
		return nil, errNoRuntime
	}
	if !isManagedPythonInstall(rt, inst) {
		return nil, fmt.Errorf("仅支持升级由 Lambda 托管的 Python 安装: %s", inst.Path)
	}
	res, err := p.resolveInstallRelease(ctx, rt, "")
	if err != nil {
		return nil, err
	}
	current := NormalizeVersion(inst.Version)
	if current != "" && strings.EqualFold(current, res.Version) {
		return nil, ErrAlreadyLatest
	}
	target := managedInstallPath(rt, res.Version)
	warnings := []string{}
	if current != "" {
		warnings = append(warnings, fmt.Sprintf("旧版本 %s 将保留，不会被自动删除；确认新版本正常后可手动处理。", current))
	} else {
		warnings = append(warnings, "旧版本将保留，不会被自动删除；确认新版本正常后可手动处理。")
	}
	return p.planInstall(ctx, rt, res, installPlanOptions{
		Operation:     "upgrade",
		Title:         fmt.Sprintf("升级 Python 到 %s", res.Version),
		Summary:       fmt.Sprintf("将 Python 升级到 %s 并安装到 %s，旧版本保持不变。", res.Version, target),
		ActivateAfter: inst.Active || inst.Selected,
		Warnings:      warnings,
	})
}

func isManagedPythonInstall(rt *core.Runtime, inst domain.Installation) bool {
	if rt == nil || !inst.Managed || strings.TrimSpace(inst.Path) == "" {
		return false
	}
	target := cleanAbs(inst.Path)
	root := managedRoot(rt)
	if target == "" || !core.IsWithin(rt.Paths.ManagedDir, target) || !core.IsWithin(root, target) {
		return false
	}
	return core.SamePath(filepath.Dir(target), root) && !core.SamePath(target, root)
}

func (p *Provider) planInstall(ctx context.Context, rt *core.Runtime, res releaseAsset, opts installPlanOptions) (*planner.Plan, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := ValidateVersion(res.Version); err != nil {
		return nil, fmt.Errorf("无效的 Python 版本号 %q: %w", res.Version, err)
	}
	if !safeArchiveFilename(res.Filename) {
		return nil, fmt.Errorf("Python 发行包文件名无效: %q", res.Filename)
	}
	if strings.TrimSpace(res.URL) == "" {
		return nil, fmt.Errorf("Python %s 缺少下载地址", res.Version)
	}
	goos := effectiveGOOS(rt)
	providerRoot := opts.InstallRoot
	if strings.TrimSpace(providerRoot) == "" {
		providerRoot = managedRoot(rt)
	}
	target := filepath.Join(providerRoot, res.Version)
	if !core.SamePath(filepath.Dir(target), providerRoot) || core.SamePath(target, providerRoot) {
		return nil, fmt.Errorf("安装目录不在 Python 托管根目录内: %s", target)
	}
	if err := ensureTargetAbsent(target); err != nil {
		return nil, err
	}
	archivePath := filepath.Join(downloadsPath(rt), res.Filename)
	exePath := pythonExecutablePath(target, goos)
	checksum := strings.ToLower(strings.TrimSpace(res.SHA256))

	installation := &domain.Installation{
		ID:         core.InstallationID(providerID, core.CanonicalPath(target)),
		Provider:   providerID,
		Name:       displayName(res.Version),
		Version:    res.Version,
		RawVersion: res.RawVersion,
		Path:       target,
		Executable: exePath,
		Source:     sourceManaged,
		Managed:    !opts.CustomRoot,
		Activation: pythonActivation(target, exePath),
		Notes:      []string{"由 python-build-standalone 预编译发行包安装；不设置 PYTHONHOME，避免影响虚拟环境。"},
	}

	warnings := append([]string(nil), opts.Warnings...)
	if opts.CustomRoot {
		warnings = append(warnings, core.CustomInstallRootWarning(providerRoot))
	}
	if checksum == "" {
		warnings = append(warnings, "发布信息未提供 SHA-256 校验值，无法校验安装包完整性。")
	}

	estimatedDownload := res.Size
	estimatedDisk := int64(0)
	if estimatedDownload > 0 {
		estimatedDisk = estimatedDownload * 4
	}
	verifyDesc := fmt.Sprintf("校验下载文件大小与 SHA-256（%s）。", checksum)
	if checksum == "" {
		verifyDesc = "校验下载文件大小（发布信息未提供 SHA-256）。"
	}
	relExe, _ := filepath.Rel(target, exePath)
	steps := []domain.PlanStep{
		planner.Step("下载 Python 官方安装包", "download", archivePath, "low",
			fmt.Sprintf("从 %s 下载 %s（%s）；若缓存已存在且校验通过则直接复用。", res.URL, res.Filename, formatBytes(estimatedDownload))),
		planner.Step("校验安装包完整性", "verify", archivePath, "low", verifyDesc),
		planner.Step("解压到暂存目录", "extract", target, "low",
			fmt.Sprintf("解压到 %s 下的临时暂存目录（去除顶层目录），并确认 %s 存在。", providerRoot, relExe)),
		planner.Step("移动到托管目录", "install", target, "low",
			fmt.Sprintf("校验通过后原子重命名暂存目录为 %s。", target)),
	}
	summary := opts.Summary
	if summary == "" {
		summary = fmt.Sprintf("安装 Python %s 到 %s。", res.Version, target)
	}
	plan := planner.New(domain.Plan{
		Provider:               providerID,
		Operation:              opts.Operation,
		Title:                  opts.Title,
		Summary:                summary,
		Warnings:               warnings,
		Steps:                  steps,
		EstimatedDownloadBytes: estimatedDownload,
		EstimatedDiskBytes:     estimatedDisk,
		TargetDescription:      fmt.Sprintf("Python %s（%s/%s）", res.Version, goos, effectiveGOARCH(rt)),
		CreatedAt:              rt.NowTime(),
	}, func(ctx context.Context, rep planner.Reporter) (domain.PlanResult, error) {
		if rep == nil {
			rep = planner.NopReporter{}
		}
		if err := ctx.Err(); err != nil {
			return domain.PlanResult{}, err
		}
		rep.Progress(0, fmt.Sprintf("准备安装 Python %s", res.Version))
		if err := ensureTargetAbsent(target); err != nil {
			return domain.PlanResult{}, err
		}
		if err := os.MkdirAll(providerRoot, 0o755); err != nil {
			return domain.PlanResult{}, fmt.Errorf("创建 Python 托管目录失败: %w", err)
		}
		lock := rt.DownloadLock(archivePath)
		lock.Lock()
		defer lock.Unlock()
		if err := ensureTargetAbsent(target); err != nil {
			return domain.PlanResult{}, err
		}
		if err := ctx.Err(); err != nil {
			return domain.PlanResult{}, err
		}
		rep.Log("info", fmt.Sprintf("正在下载 Python 安装包 %s", res.Filename))
		rep.Progress(5, "正在下载 Python 安装包")
		err := fetch.DownloadFile(ctx, rt.HTTP, res.URL, archivePath, fetch.DownloadOptions{
			ExpectedSHA256: checksum,
			ExpectedSize:   res.Size,
			Progress: func(done, total int64) {
				if done < 0 {
					return
				}
				if total > 0 {
					pct := 5 + int(done*50/total)
					if pct > 55 {
						pct = 55
					}
					rep.Progress(pct, "正在下载 Python 安装包")
				} else {
					rep.Progress(-1, "正在下载 Python 安装包")
				}
			},
		})
		if err != nil {
			if ctx.Err() != nil {
				return domain.PlanResult{}, ctx.Err()
			}
			return domain.PlanResult{}, fmt.Errorf("下载 Python 安装包失败: %w", err)
		}
		if err := ctx.Err(); err != nil {
			return domain.PlanResult{}, err
		}
		if err := verifyPythonArchive(archivePath, res); err != nil {
			_ = os.Remove(archivePath)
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
		rep.Progress(60, "正在解压 Python 安装包")
		extractProgress := func(done, total int64) {
			if total > 0 && done >= 0 {
				pct := 60 + int(done*25/total)
				if pct > 85 {
					pct = 85
				}
				rep.Progress(pct, "正在解压 Python 安装包")
			} else {
				rep.Progress(-1, "正在解压 Python 安装包")
			}
		}
		if err := fetch.ExtractArchive(ctx, archivePath, stage, 1, extractProgress); err != nil {
			if ctx.Err() != nil {
				return domain.PlanResult{}, ctx.Err()
			}
			return domain.PlanResult{}, fmt.Errorf("解压 Python 安装包失败: %w", err)
		}
		if err := ctx.Err(); err != nil {
			return domain.PlanResult{}, err
		}
		stagedExe := findPythonExecutable(stage, goos)
		if stagedExe == "" {
			return domain.PlanResult{}, fmt.Errorf("解压后的 Python 缺少可执行文件（预期 %s）", relExe)
		}
		relFromStage, err := filepath.Rel(stage, stagedExe)
		if err != nil || strings.HasPrefix(relFromStage, "..") {
			return domain.PlanResult{}, fmt.Errorf("解压后的 Python 可执行文件路径无效: %s", stagedExe)
		}
		actualExe := filepath.Join(target, relFromStage)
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
		if !isRegularFile(actualExe) {
			_ = fsutil.SafeRemoveAll(target)
			return domain.PlanResult{}, fmt.Errorf("安装后校验失败：未找到 %s", actualExe)
		}
		committed = true
		installation.Executable = actualExe
		installation.Activation = pythonActivation(target, actualExe)
		rep.Log("info", fmt.Sprintf("Python %s 已安装到 %s", res.Version, target))
		rep.Progress(100, fmt.Sprintf("Python %s 安装完成", res.Version))
		return domain.PlanResult{
			Message: fmt.Sprintf("Python %s 已安装到 %s", res.Version, target),
			Outputs: map[string]string{
				"version":    res.Version,
				"path":       target,
				"executable": actualExe,
			},
			ChangedPaths: []string{target},
		}, nil
	})
	plan.Target = installation
	plan.ActivateAfter = opts.ActivateAfter
	if opts.CustomRoot {
		plan.RegisterScanDir = providerRoot
	}
	return plan, nil
}

func ensureTargetAbsent(target string) error {
	if _, err := os.Lstat(target); err == nil {
		return fmt.Errorf("目标目录已存在，无法安装: %s", target)
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("检查目标目录失败: %w", err)
	}
	return nil
}

func verifyPythonArchive(path string, res releaseAsset) error {
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("读取安装包失败: %w", err)
	}
	if res.Size > 0 && info.Size() != res.Size {
		return fmt.Errorf("安装包大小校验失败: 期望 %d 字节，实际 %d 字节", res.Size, info.Size())
	}
	expected := strings.ToLower(strings.TrimSpace(res.SHA256))
	if expected == "" {
		return nil
	}
	got, err := fetch.SHA256File(path)
	if err != nil {
		return fmt.Errorf("计算安装包 SHA-256 失败: %w", err)
	}
	if !strings.EqualFold(got, expected) {
		return fmt.Errorf("安装包 SHA-256 校验失败: 期望 %s，实际 %s", expected, got)
	}
	return nil
}

// PlanUninstall plans removal of a Lambda-managed Python installation. Only
// direct children of <ManagedDir>/python are accepted and active installations
// are refused. Non-managed installations produce manual uninstall guidance.
func (p *Provider) PlanUninstall(ctx context.Context, rt *core.Runtime, inst domain.Installation) (*planner.Plan, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if rt == nil {
		return nil, errNoRuntime
	}
	if !inst.Managed {
		return p.planManualUninstall(rt, inst)
	}
	target, version, err := validatePythonUninstallTarget(rt, inst)
	if err != nil {
		return nil, err
	}
	display := version
	if display == "" {
		display = filepath.Base(target)
	}
	plan := planner.New(domain.Plan{
		Provider:  providerID,
		Operation: "uninstall",
		Title:     fmt.Sprintf("卸载 Python %s", display),
		Summary:   fmt.Sprintf("永久删除由 Lambda 托管的 Python 目录 %s。", target),
		Warnings: []string{
			"卸载会永久删除该 Python 版本目录，且无法恢复。",
			"用户通过 pip 安装到虚拟环境或用户目录中的包不会被删除。",
		},
		Steps: []domain.PlanStep{
			planner.Step("删除 Python 安装目录", "delete", target, "medium",
				fmt.Sprintf("递归删除 %s，此操作不可恢复。", target)),
			planner.Step("确认目录已移除", "verify", target, "low", "检查目标目录已不存在。"),
		},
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
		cleanTarget, _, err := validatePythonUninstallTarget(rt, inst)
		if err != nil {
			return domain.PlanResult{}, err
		}
		rep.Progress(0, fmt.Sprintf("正在卸载 Python %s", display))
		if err := ctx.Err(); err != nil {
			return domain.PlanResult{}, err
		}
		if err := fsutil.SafeRemoveAll(cleanTarget); err != nil {
			return domain.PlanResult{}, fmt.Errorf("删除 Python 安装目录失败: %w", err)
		}
		if err := ctx.Err(); err != nil {
			return domain.PlanResult{}, err
		}
		if _, err := os.Lstat(cleanTarget); err == nil {
			return domain.PlanResult{}, fmt.Errorf("卸载校验失败：目录仍然存在 %s", cleanTarget)
		} else if !os.IsNotExist(err) {
			return domain.PlanResult{}, fmt.Errorf("卸载校验失败: %w", err)
		}
		rep.Log("info", fmt.Sprintf("已删除 Python 安装目录 %s", cleanTarget))
		rep.Progress(100, fmt.Sprintf("Python %s 已卸载", display))
		return domain.PlanResult{
			Message:      fmt.Sprintf("Python %s 已卸载", display),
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
		"该 Python 安装不属于 Lambda 托管安装，Lambda 不会自动删除它。",
		"手动卸载会永久删除该目录，且无法恢复；若通过系统包管理器、pyenv、uv 或其他工具安装，建议优先使用对应工具卸载。",
		"用户通过 pip 安装到虚拟环境或用户目录中的包不会被自动清理。",
		"卸载不会自动清理 PATH、PYTHONHOME 等环境变量，请按需手动调整。",
	}
	if inst.Active {
		warnings = append(warnings, "该安装当前处于激活状态，请先切换或取消激活并关闭占用该目录的进程。")
	}
	command := core.ManualRemoveCommand(rt.GOOS, target)
	summary := fmt.Sprintf("该 Python 安装（%s）位于 Lambda 托管目录之外，Lambda 不会自动删除；请确认路径后手动执行卸载命令。", target)
	return planner.ManualPlan(domain.Plan{
		Provider:          providerID,
		Operation:         "uninstall",
		Title:             fmt.Sprintf("手动卸载 Python %s", display),
		Summary:           summary,
		Warnings:          warnings,
		Destructive:       true,
		TargetDescription: target,
		CreatedAt:         rt.NowTime(),
	}, []string{command}, summary), nil
}

func validatePythonUninstallTarget(rt *core.Runtime, inst domain.Installation) (target, version string, err error) {
	if !inst.Managed {
		return "", "", errors.New("拒绝卸载：仅支持卸载由 Lambda 托管的 Python 安装")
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
		return "", "", fmt.Errorf("拒绝卸载 Python 托管根目录: %s", target)
	}
	if !core.IsWithin(managedBase, target) || !core.IsWithin(providerRoot, target) {
		return "", "", fmt.Errorf("拒绝卸载：目录不在 Python 托管根目录内: %s", target)
	}
	if !core.SamePath(filepath.Dir(target), providerRoot) {
		return "", "", fmt.Errorf("拒绝卸载：只能删除 %s 下的版本目录: %s", providerRoot, target)
	}
	version = NormalizeVersion(inst.Version)
	if version == "" {
		version = filepath.Base(target)
	}
	if inst.Active {
		return "", "", fmt.Errorf("无法卸载当前激活的 Python 版本 %s，请先切换到其他版本后再卸载", version)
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
