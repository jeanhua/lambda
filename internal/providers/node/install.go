package node

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
	"github.com/jeanhua/lambda/internal/fetch"
	"github.com/jeanhua/lambda/internal/fsutil"
	"github.com/jeanhua/lambda/internal/planner"
)

const (
	maxShasumsBytes = 2 << 20
	shasumsTimeout  = 30 * time.Second
)

type platformTarget struct {
	osName   string
	archName string
	ext      string
}

func platformTargetFor(goos, goarch string) (platformTarget, error) {
	var pt platformTarget
	switch strings.ToLower(strings.TrimSpace(goos)) {
	case "windows":
		pt.osName, pt.ext = "win", "zip"
	case "linux":
		pt.osName, pt.ext = "linux", "tar.gz"
	case "darwin":
		pt.osName, pt.ext = "darwin", "tar.gz"
	default:
		return platformTarget{}, fmt.Errorf("不支持的操作系统: %s", goos)
	}
	switch strings.ToLower(strings.TrimSpace(goarch)) {
	case "amd64":
		pt.archName = "x64"
	case "arm64":
		pt.archName = "arm64"
	case "386":
		pt.archName = "x86"
	default:
		return platformTarget{}, fmt.Errorf("不支持的处理器架构: %s", goarch)
	}
	return pt, nil
}

func archiveFilename(version string, pt platformTarget) string {
	return fmt.Sprintf("node-v%s-%s-%s.%s", version, pt.osName, pt.archName, pt.ext)
}

func isHexSHA256(s string) bool {
	if len(s) != 64 {
		return false
	}
	for _, r := range s {
		switch {
		case r >= '0' && r <= '9':
		case r >= 'a' && r <= 'f':
		case r >= 'A' && r <= 'F':
		default:
			return false
		}
	}
	return true
}

// parseShasums parses lines of the form "<64hex>  <filename>" from Node.js
// release SHASUMS256.txt files.
func parseShasums(content string) map[string]string {
	out := map[string]string{}
	for _, raw := range strings.Split(content, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		sum := strings.ToLower(fields[0])
		if !isHexSHA256(sum) {
			continue
		}
		name := strings.TrimPrefix(fields[1], "*")
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		out[name] = sum
	}
	return out
}

func shasumsForFile(content, filename string) (string, error) {
	sums := parseShasums(content)
	sum, ok := sums[filename]
	if !ok {
		return "", fmt.Errorf("SHASUMS256.txt 中未找到 %s", filename)
	}
	return sum, nil
}

// PlanInstall plans a verified download and extraction of a Node.js release.
func (p *Provider) PlanInstall(ctx context.Context, rt *core.Runtime, req domain.InstallRequest) (*planner.Plan, error) {
	if rt == nil {
		return nil, fmt.Errorf("缺少运行时")
	}
	if req.Provider != "" && req.Provider != providerID {
		return nil, fmt.Errorf("不支持的提供方 %q", req.Provider)
	}
	if _, err := platformTargetFor(rt.GOOS, rt.GOARCH); err != nil {
		return nil, err
	}
	options, err := p.ListVersions(ctx, rt)
	if err != nil {
		return nil, err
	}
	opt, err := resolveVersion(req.Version, options)
	if err != nil {
		return nil, err
	}
	return p.buildInstallPlan(ctx, rt, opt, installPlanOptions{
		operation:     "install",
		activateAfter: req.Activate,
		installRoot:   req.InstallRoot,
	})
}

type installPlanOptions struct {
	operation     string
	activateAfter bool
	title         string
	summary       string
	oldVersion    string
	installRoot   string
	warnings      []string
}

func (p *Provider) buildInstallPlan(ctx context.Context, rt *core.Runtime, opt domain.VersionOption, opts installPlanOptions) (*planner.Plan, error) {
	version := normalizeNodeVersion(opt.Version)
	if !strictVersionRe.MatchString(version) {
		return nil, fmt.Errorf("无效的 Node.js 版本号 %q", opt.Version)
	}
	pt, err := platformTargetFor(rt.GOOS, rt.GOARCH)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(rt.Paths.ManagedDir) == "" {
		return nil, fmt.Errorf("未配置 Lambda 托管目录")
	}
	if strings.TrimSpace(rt.Paths.DownloadsDir) == "" {
		return nil, fmt.Errorf("未配置 Lambda 下载缓存目录")
	}

	filename := archiveFilename(version, pt)
	defaultRootDir := managedRoot(rt)
	managedRootDir, customRoot, err := core.ResolveInstallRoot(rt, opts.installRoot, defaultRootDir)
	if err != nil {
		return nil, err
	}
	targetDir := filepath.Join(managedRootDir, version)
	exePath := nodeExecutable(targetDir, rt.GOOS)
	if !core.SamePath(filepath.Dir(targetDir), managedRootDir) || core.SamePath(targetDir, managedRootDir) {
		return nil, fmt.Errorf("安装目录不在目标根目录内: %s", targetDir)
	}
	if _, statErr := os.Stat(targetDir); statErr == nil {
		return nil, fmt.Errorf("Node.js v%s 已安装在 %s", version, targetDir)
	} else if !os.IsNotExist(statErr) {
		return nil, fmt.Errorf("检查安装目录失败: %w", statErr)
	}

	releaseBase := p.dist() + "v" + version + "/"
	shasumsURL := releaseBase + "SHASUMS256.txt"
	reqCtx, cancel := context.WithTimeout(ctx, shasumsTimeout)
	data, err := fetch.GetBytes(reqCtx, rt.HTTP, shasumsURL, maxShasumsBytes)
	cancel()
	if err != nil {
		return nil, fmt.Errorf("获取 Node.js v%s 校验文件失败: %w", version, err)
	}
	expectedSHA, err := shasumsForFile(string(data), filename)
	if err != nil {
		return nil, fmt.Errorf("校验 Node.js 发布包失败: %w", err)
	}

	downloadURL := releaseBase + filename
	archivePath := filepath.Join(rt.Paths.DownloadsDir, providerID, filename)

	target := &domain.Installation{
		ID:         core.InstallationID(providerID, core.CanonicalPath(targetDir)),
		Provider:   providerID,
		Name:       nodeDisplayName,
		Version:    version,
		Path:       targetDir,
		Executable: exePath,
		Source:     "managed",
		Managed:    !customRoot,
		Activation: activationFor(targetDir, rt.GOOS),
	}

	operation := opts.operation
	if operation == "" {
		operation = "install"
	}
	title := opts.title
	if title == "" {
		title = fmt.Sprintf("安装 Node.js v%s", version)
	}
	summary := opts.summary
	if summary == "" {
		label := fmt.Sprintf("Node.js v%s", version)
		if opt.LTS {
			label += "（LTS）"
		} else if opt.Latest {
			label += "（最新版）"
		}
		summary = fmt.Sprintf("下载 %s 并安装 %s 到 %s。", filename, label, targetDir)
	}

	binDir := nodeBinDir(targetDir, rt.GOOS)
	steps := []domain.PlanStep{
		planner.Step("解析目标版本", "resolve", version, "low", fmt.Sprintf("目标版本 v%s，平台 %s-%s。", version, pt.osName, pt.archName)),
		planner.Step("获取官方 SHA-256 校验值", "verify", shasumsURL, "low", fmt.Sprintf("从 %s 读取 %s 的 SHA-256：%s", shasumsURL, filename, expectedSHA)),
		planner.Step("下载并校验压缩包", "download", archivePath, "low", fmt.Sprintf("下载 %s 并校验 SHA-256；已存在的有效缓存会被复用。", downloadURL)),
		planner.Step("解压到暂存目录", "extract", managedRootDir, "low", fmt.Sprintf("解压 %s（去除顶层目录）到 %s 下的临时目录，并确认 node 可执行文件存在。", filename, managedRootDir)),
		planner.Step("移动到托管版本目录", "install", targetDir, "low", fmt.Sprintf("原子重命名到 %s。", targetDir)),
	}
	if opts.activateAfter {
		steps = append(steps, planner.Step("激活 Node.js", "activate", binDir, "low", fmt.Sprintf("安装完成后将 %s 加入 PATH。", binDir)))
	}

	warnings := make([]string, 0, len(opts.warnings)+3)
	warnings = append(warnings, opts.warnings...)
	if customRoot {
		warnings = append(warnings, core.CustomInstallRootWarning(managedRootDir))
	}
	if strings.Contains(version, "-") {
		warnings = append(warnings, fmt.Sprintf("v%s 是预发布版本，不建议在生产环境中使用。", version))
	}
	if opts.oldVersion != "" {
		warnings = append(warnings, fmt.Sprintf("旧版本 v%s 不会被自动删除，可在确认新版本可用后手动卸载。", opts.oldVersion))
	}

	spec := installSpec{
		version:       version,
		filename:      filename,
		downloadURL:   downloadURL,
		sha256:        expectedSHA,
		archivePath:   archivePath,
		managedRoot:   managedRootDir,
		targetDir:     targetDir,
		exePath:       exePath,
		targetID:      target.ID,
		activateAfter: opts.activateAfter,
	}

	plan := planner.New(domain.Plan{
		Provider:          providerID,
		Operation:         operation,
		Title:             title,
		Summary:           summary,
		Steps:             steps,
		Warnings:          warnings,
		TargetDescription: targetDir,
	}, func(ctx context.Context, rep planner.Reporter) (domain.PlanResult, error) {
		return applyInstall(ctx, rt, rep, spec)
	})
	plan.Target = target
	plan.ActivateAfter = opts.activateAfter
	if customRoot {
		plan.RegisterScanDir = managedRootDir
	}
	return plan, nil
}

type installSpec struct {
	version       string
	filename      string
	downloadURL   string
	sha256        string
	archivePath   string
	managedRoot   string
	targetDir     string
	exePath       string
	targetID      string
	activateAfter bool
}

func reportProgress(rep planner.Reporter, percent int, message string) {
	if rep != nil {
		rep.Progress(percent, message)
	}
}

func applyInstall(ctx context.Context, rt *core.Runtime, rep planner.Reporter, spec installSpec) (domain.PlanResult, error) {
	if err := ctx.Err(); err != nil {
		return domain.PlanResult{}, err
	}
	reportProgress(rep, 0, fmt.Sprintf("准备安装 Node.js v%s", spec.version))
	if _, err := os.Stat(spec.targetDir); err == nil {
		return domain.PlanResult{}, fmt.Errorf("目标版本目录已存在: %s", spec.targetDir)
	} else if !os.IsNotExist(err) {
		return domain.PlanResult{}, fmt.Errorf("检查目标目录失败: %w", err)
	}
	if err := os.MkdirAll(spec.managedRoot, 0o755); err != nil {
		return domain.PlanResult{}, fmt.Errorf("创建托管目录失败: %w", err)
	}

	lock := rt.DownloadLock(spec.archivePath)
	lock.Lock()
	defer lock.Unlock()

	reportProgress(rep, 3, "正在获取 Node.js 压缩包")
	err := fetch.DownloadFile(ctx, rt.HTTP, spec.downloadURL, spec.archivePath, fetch.DownloadOptions{
		ExpectedSHA256: spec.sha256,
		Progress: func(done, total int64) {
			if total > 0 {
				percent := 5 + int(done*50/total)
				if percent > 55 {
					percent = 55
				}
				reportProgress(rep, percent, fmt.Sprintf("下载 Node.js v%s (%d%%)", spec.version, done*100/total))
			} else {
				reportProgress(rep, -1, fmt.Sprintf("正在下载 Node.js v%s", spec.version))
			}
		},
	})
	if err != nil {
		return domain.PlanResult{}, fmt.Errorf("下载 Node.js v%s 失败: %w", spec.version, err)
	}
	if err := ctx.Err(); err != nil {
		return domain.PlanResult{}, err
	}

	reportProgress(rep, 58, "正在解压 Node.js 压缩包")
	staging, err := os.MkdirTemp(spec.managedRoot, ".staging-"+spec.version+"-*")
	if err != nil {
		return domain.PlanResult{}, fmt.Errorf("创建暂存目录失败: %w", err)
	}
	stagingActive := true
	defer func() {
		if stagingActive {
			_ = fsutil.SafeRemoveAll(staging)
		}
	}()

	err = fetch.ExtractArchive(ctx, spec.archivePath, staging, 1, func(done, total int64) {
		if total > 0 {
			percent := 60 + int(done*20/total)
			if percent > 80 {
				percent = 80
			}
			reportProgress(rep, percent, fmt.Sprintf("解压 Node.js (%d%%)", done*100/total))
		} else {
			reportProgress(rep, -1, fmt.Sprintf("解压 Node.js（已处理 %d 个条目）", done))
		}
	})
	if err != nil {
		return domain.PlanResult{}, fmt.Errorf("解压 Node.js 压缩包失败: %w", err)
	}

	stagingExe := nodeExecutable(staging, rt.GOOS)
	if info, statErr := os.Stat(stagingExe); statErr != nil || info.IsDir() {
		return domain.PlanResult{}, fmt.Errorf("安装包中未找到 Node.js 可执行文件: %s", stagingExe)
	}
	if err := ctx.Err(); err != nil {
		return domain.PlanResult{}, err
	}

	reportProgress(rep, 85, "正在完成 Node.js 安装")
	if _, statErr := os.Stat(spec.targetDir); statErr == nil {
		return domain.PlanResult{}, fmt.Errorf("目标版本目录已存在: %s", spec.targetDir)
	} else if !os.IsNotExist(statErr) {
		return domain.PlanResult{}, fmt.Errorf("检查目标目录失败: %w", statErr)
	}
	if err := os.Rename(staging, spec.targetDir); err != nil {
		return domain.PlanResult{}, fmt.Errorf("移动安装目录失败: %w", err)
	}
	stagingActive = false

	if info, statErr := os.Stat(spec.exePath); statErr != nil || info.IsDir() {
		_ = fsutil.SafeRemoveAll(spec.targetDir)
		return domain.PlanResult{}, fmt.Errorf("安装校验失败：未找到 Node.js 可执行文件 %s", spec.exePath)
	}

	reportProgress(rep, 100, fmt.Sprintf("Node.js v%s 安装完成", spec.version))
	return domain.PlanResult{
		Message: fmt.Sprintf("Node.js v%s 已安装到 %s", spec.version, spec.targetDir),
		Outputs: map[string]string{
			"version":        spec.version,
			"path":           spec.targetDir,
			"executable":     spec.exePath,
			"installationId": spec.targetID,
		},
		ChangedPaths: []string{spec.targetDir},
	}, nil
}

// PlanUpgrade plans installing the latest Node.js release next to the current
// installation. The old version is left untouched.
func (p *Provider) PlanUpgrade(ctx context.Context, rt *core.Runtime, inst domain.Installation) (*planner.Plan, error) {
	if rt == nil {
		return nil, fmt.Errorf("缺少运行时")
	}
	if _, err := platformTargetFor(rt.GOOS, rt.GOARCH); err != nil {
		return nil, err
	}
	options, err := p.ListVersions(ctx, rt)
	if err != nil {
		return nil, err
	}
	latest := ""
	for _, opt := range options {
		if opt.Latest {
			latest = opt.Version
			break
		}
	}
	if latest == "" {
		for _, opt := range options {
			if opt.LTS {
				latest = opt.Version
				break
			}
		}
	}
	if latest == "" && len(options) > 0 {
		latest = options[0].Version
	}
	if latest == "" {
		return nil, fmt.Errorf("没有可用的 Node.js 版本")
	}
	current := normalizeNodeVersion(inst.Version)
	if current == latest {
		return nil, fmt.Errorf("Node.js v%s 已是最新版本，无需升级", latest)
	}
	opt := domain.VersionOption{Version: latest, Latest: true}
	for _, candidate := range options {
		if candidate.Version == latest {
			opt = candidate
			break
		}
	}
	activate := inst.Active || inst.Selected
	title := fmt.Sprintf("升级 Node.js 到 v%s", latest)
	summary := fmt.Sprintf("安装最新版本 v%s，并保留旧版本安装。", latest)
	if current != "" {
		summary = fmt.Sprintf("从 v%s 升级到 v%s，并保留旧版本安装。", current, latest)
	}
	return p.buildInstallPlan(ctx, rt, opt, installPlanOptions{
		operation:     "upgrade",
		activateAfter: activate,
		title:         title,
		summary:       summary,
		oldVersion:    current,
	})
}

func (p *Provider) planManualUninstall(rt *core.Runtime, inst domain.Installation) (*planner.Plan, error) {
	target, err := core.ValidateManualUninstallPath(rt, inst.Path)
	if err != nil {
		return nil, err
	}
	version := normalizeNodeVersion(inst.Version)
	if version == "" {
		version = filepath.Base(target)
	}
	warnings := []string{
		"该 Node.js 安装不属于 Lambda 托管安装，Lambda 不会自动删除它。",
		"手动卸载会永久删除该目录，且无法恢复；若通过系统包管理器、nvm、fnm 或其他版本管理器安装，建议优先使用对应工具卸载。",
		"卸载不会自动清理全局安装的 npm 包或 PATH、NODE_PATH 等环境变量。",
	}
	if inst.Active {
		warnings = append(warnings, "该安装当前处于激活状态，请先切换或取消激活并关闭占用该目录的进程。")
	}
	command := core.ManualRemoveCommand(rt.GOOS, target)
	summary := fmt.Sprintf("该 Node.js 安装（%s）位于 Lambda 托管目录之外，Lambda 不会自动删除；请确认路径后手动执行卸载命令。", target)
	return planner.ManualPlan(domain.Plan{
		Provider:          providerID,
		Operation:         "uninstall",
		Title:             fmt.Sprintf("手动卸载 Node.js v%s", version),
		Summary:           summary,
		Warnings:          warnings,
		Destructive:       true,
		TargetDescription: target,
		CreatedAt:         rt.NowTime(),
	}, []string{command}, summary), nil
}

// PlanUninstall plans removal of a Lambda-managed Node.js version directory.
// Non-managed installations produce manual uninstall guidance.
func (p *Provider) PlanUninstall(ctx context.Context, rt *core.Runtime, inst domain.Installation) (*planner.Plan, error) {
	if rt == nil {
		return nil, fmt.Errorf("缺少运行时")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if inst.Provider != "" && inst.Provider != providerID {
		return nil, fmt.Errorf("无法卸载其他提供方的安装")
	}
	if !inst.Managed {
		return p.planManualUninstall(rt, inst)
	}
	if strings.TrimSpace(rt.Paths.ManagedDir) == "" {
		return nil, fmt.Errorf("未配置 Lambda 托管目录")
	}
	managedDir := cleanAbs(rt.Paths.ManagedDir)
	root := cleanAbs(managedRoot(rt))
	if strings.TrimSpace(inst.Path) == "" {
		return nil, fmt.Errorf("安装路径为空，无法卸载")
	}
	clean := cleanAbs(inst.Path)
	if !core.IsWithin(managedDir, clean) {
		return nil, fmt.Errorf("仅支持卸载由 Lambda 托管的 Node.js 安装: %s", inst.Path)
	}
	if !core.IsWithin(root, clean) || core.SamePath(root, clean) {
		return nil, fmt.Errorf("拒绝卸载托管目录之外的路径: %s", inst.Path)
	}
	if !core.SamePath(filepath.Dir(clean), root) {
		return nil, fmt.Errorf("拒绝卸载非版本目录: %s", inst.Path)
	}
	if inst.Active {
		return nil, fmt.Errorf("无法卸载当前激活的 Node.js v%s，请先激活其他版本", inst.Version)
	}

	version := normalizeNodeVersion(inst.Version)
	if version == "" {
		version = filepath.Base(clean)
	}
	warnings := make([]string, 0, 1)
	if inst.Selected {
		warnings = append(warnings, "该安装当前是 Lambda 选中的版本；卸载后请重新选择 Node.js 版本。")
	}
	steps := []domain.PlanStep{
		planner.Step("删除托管安装目录", "remove", clean, "high", fmt.Sprintf("永久删除 %s 及其全部内容。", clean)),
		planner.Step("校验卸载结果", "verify", clean, "low", "确认版本目录已从磁盘移除。"),
	}
	plan := planner.New(domain.Plan{
		Provider:          providerID,
		Operation:         "uninstall",
		Title:             fmt.Sprintf("卸载 Node.js v%s", version),
		Summary:           fmt.Sprintf("永久删除 Lambda 托管的 Node.js v%s 安装（%s）。", version, clean),
		Steps:             steps,
		Warnings:          warnings,
		Destructive:       true,
		TargetDescription: clean,
	}, func(ctx context.Context, rep planner.Reporter) (domain.PlanResult, error) {
		if err := ctx.Err(); err != nil {
			return domain.PlanResult{}, err
		}
		// Re-check safety invariants at apply time.
		if inst.Active {
			return domain.PlanResult{}, fmt.Errorf("无法卸载当前激活的 Node.js v%s，请先激活其他版本", version)
		}
		if !core.IsWithin(managedDir, clean) || !core.IsWithin(root, clean) || core.SamePath(root, clean) || !core.SamePath(filepath.Dir(clean), root) {
			return domain.PlanResult{}, fmt.Errorf("拒绝卸载托管目录之外的路径: %s", clean)
		}
		reportProgress(rep, 10, fmt.Sprintf("正在删除 Node.js v%s", version))
		if err := fsutil.SafeRemoveAll(clean); err != nil {
			return domain.PlanResult{}, fmt.Errorf("删除 %s 失败: %w", clean, err)
		}
		if _, statErr := os.Stat(clean); statErr == nil {
			return domain.PlanResult{}, fmt.Errorf("卸载校验失败：目录仍然存在 %s", clean)
		} else if !os.IsNotExist(statErr) {
			return domain.PlanResult{}, fmt.Errorf("卸载校验失败: %w", statErr)
		}
		reportProgress(rep, 100, fmt.Sprintf("Node.js v%s 已卸载", version))
		return domain.PlanResult{
			Message:      fmt.Sprintf("Node.js v%s 已卸载", version),
			Outputs:      map[string]string{"path": clean, "version": version},
			ChangedPaths: []string{clean},
		}, nil
	})
	return plan, nil
}
