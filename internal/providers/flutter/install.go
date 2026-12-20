package flutter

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

// PlanInstall plans a managed installation of the requested Flutter version
// from official release archives. Empty, "latest" and "stable" select the
// newest stable release.
func (p *Provider) PlanInstall(ctx context.Context, rt *core.Runtime, req domain.InstallRequest) (*planner.Plan, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if rt == nil {
		return nil, fmt.Errorf("缺少运行时")
	}
	if req.Provider != "" && req.Provider != providerID {
		return nil, fmt.Errorf("不支持的提供方 %q", req.Provider)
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
	desc := releaseDescription(res)
	warnings := []string{
		"Flutter SDK 体积较大，解压需要较多磁盘空间；首次运行 flutter 命令时可能自动下载引擎产物。",
	}
	if req.Activate {
		warnings = append(warnings, "激活会修改用户级 PATH 环境变量，需要重新打开终端后生效。")
	}
	return p.planInstall(ctx, rt, res, installPlanOptions{
		Operation:     "install",
		Title:         fmt.Sprintf("安装 Flutter %s", res.Version),
		Summary:       fmt.Sprintf("下载 %s 并安装到 %s。", desc, target),
		ActivateAfter: req.Activate,
		InstallRoot:   root,
		CustomRoot:    custom,
		Warnings:      warnings,
	})
}

// PlanUpgrade plans an upgrade to the newest stable Flutter release. The
// previous version is kept.
func (p *Provider) PlanUpgrade(ctx context.Context, rt *core.Runtime, inst domain.Installation) (*planner.Plan, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if rt == nil {
		return nil, fmt.Errorf("缺少运行时")
	}
	if !isManagedFlutterInstall(rt, inst) {
		return nil, fmt.Errorf("仅支持升级由 Lambda 托管的 Flutter 安装: %s", inst.Path)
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
	desc := releaseDescription(res)
	warnings := []string{
		"Flutter SDK 体积较大，解压需要较多磁盘空间；首次运行 flutter 命令时可能自动下载引擎产物。",
	}
	if current != "" {
		warnings = append(warnings, fmt.Sprintf("旧版本 %s 将保留，不会被自动删除；确认新版本正常后可手动处理。", current))
	} else {
		warnings = append(warnings, "旧版本将保留，不会被自动删除；确认新版本正常后可手动处理。")
	}
	if inst.Active || inst.Selected {
		warnings = append(warnings, "升级后将切换到新版本并更新用户级 PATH 环境变量，需要重新打开终端后生效。")
	}
	return p.planInstall(ctx, rt, res, installPlanOptions{
		Operation:     "upgrade",
		Title:         fmt.Sprintf("升级 Flutter 到 %s", res.Version),
		Summary:       fmt.Sprintf("将 Flutter 升级到 %s 并安装到 %s（%s），旧版本保持不变。", res.Version, target, desc),
		ActivateAfter: inst.Active || inst.Selected,
		Warnings:      warnings,
	})
}

func releaseDescription(res releaseAsset) string {
	if res.DartVersion != "" {
		return fmt.Sprintf("Flutter %s（Dart %s）", res.Version, res.DartVersion)
	}
	return "Flutter " + res.Version
}

func isManagedFlutterInstall(rt *core.Runtime, inst domain.Installation) bool {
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
		return nil, fmt.Errorf("无效的 Flutter 版本号 %q: %w", res.Version, err)
	}
	if !safeArchiveFilename(res.Filename) {
		return nil, fmt.Errorf("Flutter 发行包文件名无效: %q", res.Filename)
	}
	goos := effectiveGOOS(rt)
	if !archiveAllowedForOS(res.Filename, goos) {
		return nil, fmt.Errorf("Flutter 发行包格式与当前平台不匹配: %s", res.Filename)
	}
	if !validHTTPURL(res.URL) {
		return nil, fmt.Errorf("Flutter %s 缺少有效的下载地址", res.Version)
	}
	checksum := parseSHA256(res.SHA256)
	if checksum == "" {
		return nil, fmt.Errorf("Flutter %s 缺少有效的 SHA-256 校验值", res.Version)
	}
	providerRoot := opts.InstallRoot
	if strings.TrimSpace(providerRoot) == "" {
		providerRoot = managedRoot(rt)
	}
	target := filepath.Join(providerRoot, res.Version)
	if !core.SamePath(filepath.Dir(target), providerRoot) || core.SamePath(target, providerRoot) {
		return nil, fmt.Errorf("安装目录不在 Flutter 托管根目录内: %s", target)
	}
	if err := ensureTargetAbsent(target); err != nil {
		return nil, err
	}
	archivePath := filepath.Join(downloadsPath(rt), res.Filename)
	wrapperPath := flutterExecutablePath(target, goos)
	details := map[string]string{}
	if res.DartVersion != "" {
		details["dartSdkVersion"] = res.DartVersion
	}
	if len(details) == 0 {
		details = nil
	}
	installation := &domain.Installation{
		ID:         core.InstallationID(providerID, core.CanonicalPath(target)),
		Provider:   providerID,
		Name:       displayName(res.Version),
		Version:    res.Version,
		RawVersion: res.RawVersion,
		Path:       target,
		Executable: wrapperPath,
		Source:     sourceManaged,
		Managed:    !opts.CustomRoot,
		Activation: flutterActivation(target),
		Details:    details,
		Notes:      []string{"由 Flutter 官方发行包安装；Dart SDK 与 pub（dart pub）随 Flutter SDK 一同提供。"},
	}

	warnings := append([]string(nil), opts.Warnings...)
	if opts.CustomRoot {
		warnings = append(warnings, core.CustomInstallRootWarning(providerRoot))
	}
	steps := []domain.PlanStep{
		planner.Step("下载 Flutter SDK 官方安装包", "download", archivePath, "low",
			fmt.Sprintf("从 %s 下载 %s；Flutter SDK 体积较大，请确保网络稳定。", res.URL, res.Filename)),
		planner.Step("校验安装包完整性", "verify", archivePath, "low",
			fmt.Sprintf("校验下载文件的 SHA-256（%s）。", checksum)),
		planner.Step("解压到暂存目录", "extract", target, "low",
			fmt.Sprintf("解压到 %s 下的临时暂存目录（去除顶层 flutter 目录），并确认 %s 存在。", providerRoot, filepath.Join("bin", filepath.Base(wrapperPath)))),
		planner.Step("移动到托管目录", "install", target, "low",
			fmt.Sprintf("校验通过后原子重命名暂存目录为 %s。", target)),
	}
	summary := opts.Summary
	if summary == "" {
		summary = fmt.Sprintf("安装 %s 到 %s。", releaseDescription(res), target)
	}
	plan := planner.New(domain.Plan{
		Provider:          providerID,
		Operation:         opts.Operation,
		Title:             opts.Title,
		Summary:           summary,
		Warnings:          warnings,
		Steps:             steps,
		TargetDescription: fmt.Sprintf("%s（%s/%s）", releaseDescription(res), goos, effectiveGOARCH(rt)),
		CreatedAt:         rt.NowTime(),
	}, func(ctx context.Context, rep planner.Reporter) (domain.PlanResult, error) {
		if rep == nil {
			rep = planner.NopReporter{}
		}
		if err := ctx.Err(); err != nil {
			return domain.PlanResult{}, err
		}
		rep.Progress(0, fmt.Sprintf("准备安装 Flutter %s", res.Version))
		if err := ensureTargetAbsent(target); err != nil {
			return domain.PlanResult{}, err
		}
		if err := os.MkdirAll(providerRoot, 0o755); err != nil {
			return domain.PlanResult{}, fmt.Errorf("创建 Flutter 托管目录失败: %w", err)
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
		rep.Log("info", fmt.Sprintf("正在下载 Flutter 安装包 %s", res.Filename))
		rep.Progress(5, "正在下载 Flutter 安装包")
		err := fetch.DownloadFile(ctx, rt.HTTP, res.URL, archivePath, fetch.DownloadOptions{
			ExpectedSHA256: checksum,
			Progress: func(done, total int64) {
				if done < 0 {
					return
				}
				if total > 0 {
					pct := 5 + int(done*50/total)
					if pct > 55 {
						pct = 55
					}
					rep.Progress(pct, "正在下载 Flutter 安装包")
				} else {
					rep.Progress(-1, "正在下载 Flutter 安装包")
				}
			},
		})
		if err != nil {
			if ctx.Err() != nil {
				return domain.PlanResult{}, ctx.Err()
			}
			return domain.PlanResult{}, fmt.Errorf("下载 Flutter 安装包失败: %w", err)
		}
		if err := ctx.Err(); err != nil {
			return domain.PlanResult{}, err
		}
		if err := verifyFlutterArchive(archivePath, checksum); err != nil {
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
		rep.Progress(60, "正在解压 Flutter 安装包")
		extractProgress := func(done, total int64) {
			if total > 0 && done >= 0 {
				pct := 60 + int(done*25/total)
				if pct > 85 {
					pct = 85
				}
				rep.Progress(pct, "正在解压 Flutter 安装包")
			} else {
				rep.Progress(-1, "正在解压 Flutter 安装包")
			}
		}
		if err := fetch.ExtractArchive(ctx, archivePath, stage, 1, extractProgress); err != nil {
			if ctx.Err() != nil {
				return domain.PlanResult{}, ctx.Err()
			}
			return domain.PlanResult{}, fmt.Errorf("解压 Flutter 安装包失败: %w", err)
		}
		if err := ctx.Err(); err != nil {
			return domain.PlanResult{}, err
		}
		stagedWrapper := findFlutterExecutable(stage, goos)
		if stagedWrapper == "" {
			return domain.PlanResult{}, fmt.Errorf("解压后的 Flutter SDK 缺少可执行文件（预期 %s）", filepath.Join("bin", filepath.Base(wrapperPath)))
		}
		if !isWindows(goos) {
			_ = os.Chmod(stagedWrapper, 0o755)
			for _, name := range []string{"dart", filepath.Join("cache", "dart-sdk", "bin", "dart")} {
				candidate := filepath.Join(stage, "bin", name)
				if isRegularFile(candidate) {
					_ = os.Chmod(candidate, 0o755)
				}
			}
		}
		relStage, err := filepath.Rel(stage, stagedWrapper)
		if err != nil || strings.HasPrefix(relStage, "..") || filepath.IsAbs(relStage) {
			return domain.PlanResult{}, fmt.Errorf("解压后的 Flutter 可执行文件路径无效: %s", stagedWrapper)
		}
		actualWrapper := filepath.Join(target, relStage)
		stagedDart := findDartExecutable(stage, goos)
		actualDart := ""
		if stagedDart != "" {
			if relDart, derr := filepath.Rel(stage, stagedDart); derr == nil && !strings.HasPrefix(relDart, "..") && !filepath.IsAbs(relDart) {
				actualDart = filepath.Join(target, relDart)
			}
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
		if !isRegularFile(actualWrapper) {
			_ = fsutil.SafeRemoveAll(target)
			return domain.PlanResult{}, fmt.Errorf("安装后校验失败：未找到 %s", actualWrapper)
		}
		committed = true
		installation.Executable = actualWrapper
		installation.Activation = flutterActivation(target)
		rep.Log("info", fmt.Sprintf("Flutter %s 已安装到 %s", res.Version, target))
		rep.Progress(100, fmt.Sprintf("Flutter %s 安装完成", res.Version))
		outputs := map[string]string{
			"version":    res.Version,
			"path":       target,
			"executable": actualWrapper,
		}
		if res.DartVersion != "" {
			outputs["dartVersion"] = res.DartVersion
		}
		if actualDart != "" {
			outputs["dartExecutable"] = actualDart
		}
		return domain.PlanResult{
			Message:      fmt.Sprintf("Flutter %s 已安装到 %s", res.Version, target),
			Outputs:      outputs,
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

func verifyFlutterArchive(path, expected string) error {
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("读取安装包失败: %w", err)
	}
	if info.IsDir() {
		return fmt.Errorf("安装包路径是目录: %s", path)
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

// PlanUninstall plans removal of a Lambda-managed Flutter installation. Only
// direct children of <ManagedDir>/flutter are accepted and active
// installations are refused. Non-managed installations produce manual
// uninstall guidance.
func (p *Provider) PlanUninstall(ctx context.Context, rt *core.Runtime, inst domain.Installation) (*planner.Plan, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if rt == nil {
		return nil, fmt.Errorf("缺少运行时")
	}
	if !inst.Managed {
		return p.planManualUninstall(rt, inst)
	}
	target, version, err := validateFlutterUninstallTarget(rt, inst)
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
		Title:     fmt.Sprintf("卸载 Flutter %s", display),
		Summary:   fmt.Sprintf("永久删除由 Lambda 托管的 Flutter SDK 目录 %s。", target),
		Warnings: []string{
			"卸载会永久删除该 Flutter SDK 版本目录（包含内置 Dart SDK），且无法恢复。",
			"pub 缓存（PUB_CACHE）与全局激活的 pub 包不会被删除，如需清理请前往存储管理。",
			"卸载不会自动清理 PATH、FLUTTER_ROOT 等环境变量，请按需手动调整。",
		},
		Steps: []domain.PlanStep{
			planner.Step("删除 Flutter SDK 安装目录", "delete", target, "medium",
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
		cleanTarget, _, err := validateFlutterUninstallTarget(rt, inst)
		if err != nil {
			return domain.PlanResult{}, err
		}
		rep.Progress(0, fmt.Sprintf("正在卸载 Flutter %s", display))
		if err := ctx.Err(); err != nil {
			return domain.PlanResult{}, err
		}
		if err := fsutil.SafeRemoveAll(cleanTarget); err != nil {
			return domain.PlanResult{}, fmt.Errorf("删除 Flutter SDK 安装目录失败: %w", err)
		}
		if err := ctx.Err(); err != nil {
			return domain.PlanResult{}, err
		}
		if _, err := os.Lstat(cleanTarget); err == nil {
			return domain.PlanResult{}, fmt.Errorf("卸载校验失败：目录仍然存在 %s", cleanTarget)
		} else if !os.IsNotExist(err) {
			return domain.PlanResult{}, fmt.Errorf("卸载校验失败: %w", err)
		}
		rep.Log("info", fmt.Sprintf("已删除 Flutter SDK 安装目录 %s", cleanTarget))
		rep.Progress(100, fmt.Sprintf("Flutter %s 已卸载", display))
		return domain.PlanResult{
			Message:      fmt.Sprintf("Flutter %s 已卸载", display),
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
	if display == "" || display == unknownVersion {
		display = filepath.Base(target)
	}
	warnings := []string{
		"该 Flutter 安装不属于 Lambda 托管安装，Lambda 不会自动删除它。",
		"手动卸载会永久删除该目录，且无法恢复；若通过系统包管理器、FVM、snap 或其他工具安装，建议优先使用对应工具卸载。",
		"pub 缓存与全局激活的 pub 包不会被自动清理。",
		"卸载不会自动清理 PATH、FLUTTER_ROOT 等环境变量，请按需手动调整。",
	}
	if inst.Active {
		warnings = append(warnings, "该安装当前处于激活状态，请先切换或取消激活并关闭占用该目录的进程。")
	}
	command := core.ManualRemoveCommand(rt.GOOS, target)
	summary := fmt.Sprintf("该 Flutter 安装（%s）位于 Lambda 托管目录之外，Lambda 不会自动删除；请确认路径后手动执行卸载命令。", target)
	return planner.ManualPlan(domain.Plan{
		Provider:          providerID,
		Operation:         "uninstall",
		Title:             fmt.Sprintf("手动卸载 Flutter %s", display),
		Summary:           summary,
		Warnings:          warnings,
		Destructive:       true,
		TargetDescription: target,
		CreatedAt:         rt.NowTime(),
	}, []string{command}, summary), nil
}

func validateFlutterUninstallTarget(rt *core.Runtime, inst domain.Installation) (target, version string, err error) {
	if !inst.Managed {
		return "", "", errors.New("拒绝卸载：仅支持卸载由 Lambda 托管的 Flutter 安装")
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
		return "", "", fmt.Errorf("拒绝卸载 Flutter 托管根目录: %s", target)
	}
	if !core.IsWithin(managedBase, target) || !core.IsWithin(providerRoot, target) {
		return "", "", fmt.Errorf("拒绝卸载：目录不在 Flutter 托管根目录内: %s", target)
	}
	if !core.SamePath(filepath.Dir(target), providerRoot) {
		return "", "", fmt.Errorf("拒绝卸载：只能删除 %s 下的版本目录: %s", providerRoot, target)
	}
	version = NormalizeVersion(inst.Version)
	if version == "" || version == unknownVersion {
		version = filepath.Base(target)
	}
	if inst.Active {
		return "", "", fmt.Errorf("无法卸载当前激活的 Flutter 版本 %s，请先切换到其他版本后再卸载", version)
	}
	return target, version, nil
}
