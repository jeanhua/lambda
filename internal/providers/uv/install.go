package uv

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

// PlanInstall plans a managed uv installation from the official GitHub
// release archive. Empty, "latest" and "stable" select the newest stable
// release.
func (p *Provider) PlanInstall(ctx context.Context, rt *core.Runtime, req domain.InstallRequest) (*planner.Plan, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if rt == nil {
		return nil, errNoRuntime
	}
	if req.Provider != "" && req.Provider != providerID {
		return nil, fmt.Errorf("不支持的提供方 %q", req.Provider)
	}
	root, custom, err := core.ResolveInstallRoot(rt, req.InstallRoot, managedRoot(rt))
	if err != nil {
		return nil, err
	}
	if custom && isUVPathWithin(rt.Paths.ManagedDir, root) {
		return nil, fmt.Errorf("安装目录不能位于 Lambda 托管目录内: %s", root)
	}
	res, err := p.resolveRelease(ctx, rt, req.Version)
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
		Title:         fmt.Sprintf("安装 uv %s", res.Version),
		Summary:       fmt.Sprintf("下载 uv %s（%s）并安装到 %s。", res.Version, res.RawVersion, target),
		ActivateAfter: req.Activate,
		InstallRoot:   root,
		CustomRoot:    custom,
		Warnings:      warnings,
	})
}

// PlanUpgrade plans an upgrade to the newest stable uv release. The previous
// version is kept.
func (p *Provider) PlanUpgrade(ctx context.Context, rt *core.Runtime, inst domain.Installation) (*planner.Plan, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if rt == nil {
		return nil, errNoRuntime
	}
	if inst.Provider != "" && inst.Provider != providerID {
		return nil, fmt.Errorf("无法升级其他提供方的安装")
	}
	if !isManagedUVInstall(rt, inst) {
		return nil, fmt.Errorf("仅支持升级由 Lambda 托管的 uv 安装: %s", inst.Path)
	}
	res, err := p.resolveRelease(ctx, rt, "")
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
		Title:         fmt.Sprintf("升级 uv 到 %s", res.Version),
		Summary:       fmt.Sprintf("将 uv 升级到 %s 并安装到 %s，旧版本保持不变。", res.Version, target),
		ActivateAfter: inst.Active || inst.Selected,
		InstallRoot:   managedRoot(rt),
		Warnings:      warnings,
	})
}

func (p *Provider) planInstall(ctx context.Context, rt *core.Runtime, res releaseAsset, opts installPlanOptions) (*planner.Plan, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := ValidateVersion(res.Version); err != nil {
		return nil, fmt.Errorf("无效的 uv 版本号 %q: %w", res.Version, err)
	}
	if !safeArchiveFilename(res.Filename) {
		return nil, fmt.Errorf("uv 发行包文件名无效: %q", res.Filename)
	}
	if strings.TrimSpace(res.URL) == "" {
		return nil, fmt.Errorf("uv %s 缺少下载地址", res.Version)
	}
	checksum := parseSHA256Digest(res.SHA256)
	if checksum == "" {
		return nil, fmt.Errorf("uv %s 缺少有效的 SHA-256 校验值，拒绝安装", res.Version)
	}
	goos := effectiveGOOS(rt)
	providerRoot := opts.InstallRoot
	if strings.TrimSpace(providerRoot) == "" {
		providerRoot = managedRoot(rt)
	}
	providerRoot = cleanAbs(providerRoot)
	target := filepath.Join(providerRoot, res.Version)
	if !core.SamePath(filepath.Dir(target), providerRoot) || core.SamePath(target, providerRoot) {
		return nil, fmt.Errorf("安装目录不在 uv 根目录内: %s", target)
	}
	if err := ensureTargetAbsent(target); err != nil {
		return nil, err
	}
	archivePath := filepath.Join(downloadsPath(rt), res.Filename)
	exePath := uvExecutablePath(target, goos)

	installation := &domain.Installation{
		ID:         core.InstallationID(providerID, canonicalKey(target)),
		Provider:   providerID,
		Name:       displayName(res.Version),
		Version:    res.Version,
		RawVersion: res.RawVersion,
		Path:       target,
		Executable: exePath,
		Source:     sourceManaged,
		Managed:    !opts.CustomRoot,
		Activation: uvActivation(target, exePath),
		Notes: []string{
			"由 Astral 官方 uv GitHub Release 安装包安装；uvx 等同目录组件一并保留。",
			"uv 自行下载的 Python 与全局工具默认位于用户数据目录，不在此安装目录内。",
		},
	}

	warnings := append([]string(nil), opts.Warnings...)
	if opts.CustomRoot {
		warnings = append(warnings, core.CustomInstallRootWarning(providerRoot))
	}
	if res.Prerelease || IsPrerelease(res.Version) {
		warnings = append(warnings, fmt.Sprintf("所选版本 %s 为预发布版本，不建议在生产环境中使用。", res.Version))
	}

	estimatedDownload := res.Size
	estimatedDisk := int64(0)
	if estimatedDownload > 0 {
		estimatedDisk = estimatedDownload * 4
	}
	relExe, _ := filepath.Rel(target, exePath)
	steps := []domain.PlanStep{
		planner.Step("下载 uv 官方安装包", "download", archivePath, "low",
			fmt.Sprintf("从 %s 下载 %s（%s）；若缓存已存在且校验通过则直接复用。", res.URL, res.Filename, formatBytes(estimatedDownload))),
		planner.Step("校验安装包完整性", "verify", archivePath, "low",
			fmt.Sprintf("校验下载文件大小与 SHA-256（%s）。", checksum)),
		planner.Step("解压到暂存目录", "extract", target, "low",
			fmt.Sprintf("解压到 %s 下的临时暂存目录，并确认 %s 存在（保留同目录的 uvx 等组件）。", providerRoot, relExe)),
		planner.Step("移动到托管目录", "install", target, "low",
			fmt.Sprintf("校验通过后原子重命名暂存目录为 %s。", target)),
	}
	summary := opts.Summary
	if summary == "" {
		summary = fmt.Sprintf("安装 uv %s 到 %s。", res.Version, target)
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
		TargetDescription:      fmt.Sprintf("uv %s（%s/%s）", res.Version, goos, effectiveGOARCH(rt)),
		CreatedAt:              rt.NowTime(),
	}, func(ctx context.Context, rep planner.Reporter) (domain.PlanResult, error) {
		if rep == nil {
			rep = planner.NopReporter{}
		}
		if err := ctx.Err(); err != nil {
			return domain.PlanResult{}, err
		}
		rep.Progress(0, fmt.Sprintf("准备安装 uv %s", res.Version))
		if err := ensureTargetAbsent(target); err != nil {
			return domain.PlanResult{}, err
		}
		if err := os.MkdirAll(providerRoot, 0o755); err != nil {
			return domain.PlanResult{}, fmt.Errorf("创建 uv 托管目录失败: %w", err)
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
		rep.Log("info", fmt.Sprintf("正在下载 uv 安装包 %s", res.Filename))
		rep.Progress(5, "正在下载 uv 安装包")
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
					rep.Progress(pct, "正在下载 uv 安装包")
				} else {
					rep.Progress(-1, "正在下载 uv 安装包")
				}
			},
		})
		if err != nil {
			if ctx.Err() != nil {
				return domain.PlanResult{}, ctx.Err()
			}
			return domain.PlanResult{}, fmt.Errorf("下载 uv 安装包失败: %w", err)
		}
		if err := ctx.Err(); err != nil {
			return domain.PlanResult{}, err
		}
		if err := verifyUVArchive(archivePath, res); err != nil {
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
		rep.Progress(60, "正在解压 uv 安装包")
		extractProgress := func(done, total int64) {
			if total > 0 && done >= 0 {
				pct := 60 + int(done*25/total)
				if pct > 85 {
					pct = 85
				}
				rep.Progress(pct, "正在解压 uv 安装包")
			} else {
				rep.Progress(-1, "正在解压 uv 安装包")
			}
		}
		if err := fetch.ExtractArchive(ctx, archivePath, stage, 0, extractProgress); err != nil {
			if ctx.Err() != nil {
				return domain.PlanResult{}, ctx.Err()
			}
			return domain.PlanResult{}, fmt.Errorf("解压 uv 安装包失败: %w", err)
		}
		if err := ctx.Err(); err != nil {
			return domain.PlanResult{}, err
		}
		stagedExe, err := normalizeUVStaging(stage, goos)
		if err != nil {
			return domain.PlanResult{}, err
		}
		relFromStage, err := filepath.Rel(stage, stagedExe)
		if err != nil || strings.HasPrefix(relFromStage, "..") {
			return domain.PlanResult{}, fmt.Errorf("解压后的 uv 可执行文件路径无效: %s", stagedExe)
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
		committed = true
		if !isRegularFile(actualExe) {
			_ = fsutil.SafeRemoveAll(target)
			return domain.PlanResult{}, fmt.Errorf("安装后校验失败：未找到 %s", actualExe)
		}
		installation.Executable = actualExe
		installation.Activation = uvActivation(target, actualExe)
		rep.Log("info", fmt.Sprintf("uv %s 已安装到 %s", res.Version, target))
		rep.Progress(100, fmt.Sprintf("uv %s 安装完成", res.Version))
		return domain.PlanResult{
			Message: fmt.Sprintf("uv %s 已安装到 %s", res.Version, target),
			Outputs: map[string]string{
				"version":        res.Version,
				"path":           target,
				"executable":     actualExe,
				"installationId": installation.ID,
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

func verifyUVArchive(path string, res releaseAsset) error {
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("读取安装包失败: %w", err)
	}
	if res.Size > 0 && info.Size() != res.Size {
		return fmt.Errorf("安装包大小校验失败: 期望 %d 字节，实际 %d 字节", res.Size, info.Size())
	}
	expected := parseSHA256Digest(res.SHA256)
	if expected == "" {
		return fmt.Errorf("缺少有效的 SHA-256 校验值")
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

// normalizeUVStaging validates the archive layout and normalizes a single
// wrapper directory. uv archives place uv, uvx and other binaries at the root;
// companion executables are preserved in the installation root.
func normalizeUVStaging(stage, goos string) (string, error) {
	exeName := uvExeName(goos)
	current := stage
	for depth := 0; depth < 4; depth++ {
		if isRegularFile(filepath.Join(current, exeName)) {
			break
		}
		entries, err := os.ReadDir(current)
		if err != nil {
			return "", fmt.Errorf("读取暂存目录失败: %w", err)
		}
		if len(entries) == 1 && entries[0].IsDir() {
			current = filepath.Join(current, entries[0].Name())
			continue
		}
		break
	}
	if !core.SamePath(current, stage) {
		if !isRegularFile(filepath.Join(current, exeName)) {
			return "", fmt.Errorf("安装包中未找到可执行文件 %s（期望位于归档根目录）", exeName)
		}
		children, err := os.ReadDir(current)
		if err != nil {
			return "", fmt.Errorf("读取归档内容失败: %w", err)
		}
		for _, child := range children {
			src := filepath.Join(current, child.Name())
			dst := filepath.Join(stage, child.Name())
			if _, statErr := os.Lstat(dst); statErr == nil {
				return "", fmt.Errorf("归档包含冲突的路径 %s", child.Name())
			} else if !os.IsNotExist(statErr) {
				return "", statErr
			}
			if err := os.Rename(src, dst); err != nil {
				return "", fmt.Errorf("整理归档布局失败: %w", err)
			}
		}
		dir := current
		for !core.SamePath(dir, stage) {
			parent := filepath.Dir(dir)
			if err := os.Remove(dir); err != nil {
				break
			}
			dir = parent
		}
	}
	exe := filepath.Join(stage, exeName)
	if !isRegularFile(exe) {
		return "", fmt.Errorf("安装包中未找到可执行文件 %s（期望位于归档根目录）", exeName)
	}
	if !isWindows(goos) {
		for _, name := range []string{"uv", "uvx", "uvw"} {
			p := filepath.Join(stage, name)
			if info, err := os.Lstat(p); err == nil && info.Mode().IsRegular() {
				_ = os.Chmod(p, 0o755)
			}
		}
	}
	return exe, nil
}

// PlanUninstall plans removal of a Lambda-managed uv installation. Only direct
// children of <ManagedDir>/uv are accepted and active/selected installations
// are refused. Non-managed installations produce manual uninstall guidance.
func (p *Provider) PlanUninstall(ctx context.Context, rt *core.Runtime, inst domain.Installation) (*planner.Plan, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if rt == nil {
		return nil, errNoRuntime
	}
	if inst.Provider != "" && inst.Provider != providerID {
		return nil, fmt.Errorf("无法卸载其他提供方的安装")
	}
	if !inst.Managed {
		return p.planManualUninstall(rt, inst)
	}
	target, version, err := p.validateUVUninstallTarget(rt, inst)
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
		Title:     fmt.Sprintf("卸载 uv %s", display),
		Summary:   fmt.Sprintf("永久删除由 Lambda 托管的 uv 目录 %s。", target),
		Warnings: []string{
			"卸载会永久删除该 uv 版本目录（包括同目录的 uvx 等组件），且无法恢复。",
			"用户通过 uv 安装的 Python、虚拟环境和全局工具位于用户数据目录，不会被删除。",
		},
		Steps: []domain.PlanStep{
			planner.Step("删除 uv 安装目录", "delete", target, "medium",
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
		cleanTarget, _, err := p.validateUVUninstallTarget(rt, inst)
		if err != nil {
			return domain.PlanResult{}, err
		}
		rep.Progress(0, fmt.Sprintf("正在卸载 uv %s", display))
		if err := ctx.Err(); err != nil {
			return domain.PlanResult{}, err
		}
		if err := fsutil.SafeRemoveAll(cleanTarget); err != nil {
			return domain.PlanResult{}, fmt.Errorf("删除 uv 安装目录失败: %w", err)
		}
		if err := ctx.Err(); err != nil {
			return domain.PlanResult{}, err
		}
		if _, err := os.Lstat(cleanTarget); err == nil {
			return domain.PlanResult{}, fmt.Errorf("卸载校验失败：目录仍然存在 %s", cleanTarget)
		} else if !os.IsNotExist(err) {
			return domain.PlanResult{}, fmt.Errorf("卸载校验失败: %w", err)
		}
		rep.Log("info", fmt.Sprintf("已删除 uv 安装目录 %s", cleanTarget))
		rep.Progress(100, fmt.Sprintf("uv %s 已卸载", display))
		return domain.PlanResult{
			Message:      fmt.Sprintf("uv %s 已卸载", display),
			Outputs:      map[string]string{"path": cleanTarget, "version": version},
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
	goos := effectiveGOOS(rt)
	warnings := []string{
		"该 uv 安装不属于 Lambda 托管安装，Lambda 不会自动删除它。",
		"卸载不会自动清理 PATH、UV_INSTALL_DIR 等环境变量，请按需手动调整。",
	}
	if inst.Active {
		warnings = append(warnings, "该安装当前处于激活状态，请先切换或取消激活并关闭占用该目录的进程。")
	}
	var commands []string
	summary := ""
	if isDedicatedUVDirectory(target, goos) {
		commands = []string{core.ManualRemoveCommand(goos, target)}
		warnings = append(warnings, "该目录仅包含 uv、uvx、uvw 等 uv 组件，将删除整个目录；若 uv 通过官方安装脚本、cargo、pipx、Homebrew 或 Scoop 等安装，建议优先使用对应安装器或包管理器卸载。")
		summary = fmt.Sprintf("该 uv 安装（%s）位于 Lambda 托管目录之外，且目录仅包含 uv 组件；Lambda 不会自动删除，请确认路径后手动删除该目录。", target)
	} else if components := findUVComponentFiles(target, goos); len(components) > 0 {
		for _, file := range components {
			commands = append(commands, core.ManualRemoveCommand(goos, file))
		}
		warnings = append(warnings, "目标目录同时包含其他文件或工具，为避免误删共享目录，仅生成删除 uv 相关可执行文件的命令；请另行清理 uv 缓存与数据目录，或优先使用安装时所用的安装器或包管理器卸载。")
		summary = fmt.Sprintf("该 uv 安装（%s）位于 Lambda 托管目录之外，且所在目录为共享目录；Lambda 不会自动删除，请确认路径后手动删除其中列出的 uv 可执行文件。", target)
	} else {
		return nil, fmt.Errorf("未在 %s 中找到 uv 可执行文件，无法生成安全的手动卸载命令；若 uv 通过官方安装脚本、包管理器或其他工具安装，请使用对应工具卸载", target)
	}
	return planner.ManualPlan(domain.Plan{
		Provider:          providerID,
		Operation:         "uninstall",
		Title:             fmt.Sprintf("手动卸载 uv %s", display),
		Summary:           summary,
		Warnings:          warnings,
		Destructive:       true,
		TargetDescription: target,
		CreatedAt:         rt.NowTime(),
	}, commands, summary), nil
}

func uvComponentNames(goos string) []string {
	names := []string{"uv", "uvx", "uvw"}
	if isWindows(goos) {
		for i := range names {
			names[i] += ".exe"
		}
	}
	return names
}

func isKnownUVComponentName(name, goos string) bool {
	for _, candidate := range uvComponentNames(goos) {
		if name == candidate || (isWindows(goos) && strings.EqualFold(name, candidate)) {
			return true
		}
	}
	return false
}

// findUVComponentFiles returns known uv executables directly under root (and
// root/bin) without descending further, so shared bin directories are never
// removed recursively.
func findUVComponentFiles(root, goos string) []string {
	dirs := []string{root, filepath.Join(root, "bin")}
	seen := map[string]bool{}
	var out []string
	for _, dir := range dirs {
		for _, name := range uvComponentNames(goos) {
			p := filepath.Join(dir, name)
			key := core.CanonicalPath(p)
			if seen[key] {
				continue
			}
			info, err := os.Lstat(p)
			if err != nil {
				continue
			}
			if info.IsDir() || !(info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0) {
				continue
			}
			seen[key] = true
			out = append(out, p)
		}
	}
	return out
}

// isDedicatedUVDirectory reports whether root exists and contains only known
// uv component executables, making recursive removal safe.
func isDedicatedUVDirectory(root, goos string) bool {
	entries, err := os.ReadDir(root)
	if err != nil || len(entries) == 0 {
		return false
	}
	for _, entry := range entries {
		if entry.IsDir() || !isKnownUVComponentName(entry.Name(), goos) {
			return false
		}
	}
	return true
}

func (p *Provider) validateUVUninstallTarget(rt *core.Runtime, inst domain.Installation) (target, version string, err error) {
	if !inst.Managed {
		return "", "", errors.New("拒绝卸载：仅支持卸载由 Lambda 托管的 uv 安装")
	}
	rawPath := strings.TrimSpace(inst.Path)
	if rawPath == "" {
		return "", "", errors.New("拒绝卸载：安装路径为空")
	}
	target = filepath.Clean(rawPath)
	if !filepath.IsAbs(target) {
		return "", "", fmt.Errorf("拒绝卸载：安装路径必须是绝对路径: %s", inst.Path)
	}
	managedBaseRaw := strings.TrimSpace(rt.Paths.ManagedDir)
	if managedBaseRaw == "" {
		return "", "", errors.New("拒绝卸载：未配置托管目录")
	}
	managedBase := canonicalKey(managedBaseRaw)
	providerRoot := canonicalKey(filepath.Join(managedBaseRaw, managedSubdir))
	canonTarget := canonicalKey(target)
	if managedBase == "" || providerRoot == "" || canonTarget == "" {
		return "", "", fmt.Errorf("拒绝卸载：无法解析安装路径: %s", target)
	}
	if canonTarget == managedBase || canonTarget == providerRoot {
		return "", "", fmt.Errorf("拒绝卸载 uv 托管根目录: %s", target)
	}
	if !core.IsWithin(managedBase, canonTarget) || !core.IsWithin(providerRoot, canonTarget) {
		return "", "", fmt.Errorf("拒绝卸载：目录不在 uv 托管根目录内: %s", target)
	}
	if filepath.Dir(canonTarget) != providerRoot {
		return "", "", fmt.Errorf("拒绝卸载：只能删除 %s 下的版本目录: %s", providerRoot, target)
	}
	version = NormalizeVersion(inst.Version)
	if version == "" {
		version = filepath.Base(target)
	}
	if p.isSelectedInstallation(rt, inst, target) {
		return "", "", fmt.Errorf("该安装当前已被 Lambda 激活，请先切换到其他版本或取消激活后再卸载")
	}
	if inst.Active {
		return "", "", fmt.Errorf("无法卸载当前激活的 uv 版本 %s，请先切换到其他版本后再卸载", version)
	}
	return target, version, nil
}

func (p *Provider) isSelectedInstallation(rt *core.Runtime, inst domain.Installation, cleanPath string) bool {
	if inst.Selected {
		return true
	}
	if rt == nil {
		return false
	}
	sel, ok := rt.Selected(providerID)
	if !ok {
		return false
	}
	if sel.ID != "" && inst.ID != "" && sel.ID == inst.ID {
		return true
	}
	if sel.Path != "" && cleanPath != "" && core.SamePath(sel.Path, cleanPath) {
		return true
	}
	return false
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
