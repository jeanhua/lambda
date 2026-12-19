package gittools

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
	"github.com/jeanhua/lambda/internal/fetch"
	"github.com/jeanhua/lambda/internal/fsutil"
	"github.com/jeanhua/lambda/internal/planner"
)

type archiveAsset struct {
	filename     string
	downloadURL  string
	checksumURL  string
	checksumKind string
	sha256       string
	// tag is the upstream release tag (for example v2.56.1.windows.2) when it
	// differs from the normalized comparable version.
	tag string
}

type archiveSpec struct {
	version      string
	filename     string
	downloadURL  string
	checksumKind string
	sha256       string
	archivePath  string
	managedRoot  string
	targetDir    string
	exePath      string
	targetID     string
}

type archivePlanOptions struct {
	operation     string
	activateAfter bool
	oldVersion    string
	installRoot   string
	warnings      []string
}

// PlanInstall builds an install plan for Git, GitHub CLI or Git LFS.
func (p *Provider) PlanInstall(ctx context.Context, rt *core.Runtime, req domain.InstallRequest) (*planner.Plan, error) {
	if rt == nil {
		return nil, fmt.Errorf("缺少运行时")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if req.Provider != "" && req.Provider != p.spec.id {
		return nil, fmt.Errorf("不支持的提供方 %q", req.Provider)
	}
	if p.spec.id == domain.ProviderGit && !isWindows(goosOf(rt)) {
		if strings.TrimSpace(req.InstallRoot) != "" {
			return nil, fmt.Errorf("当前平台的 Git 通过系统包管理器安装，不支持自定义安装目录")
		}
		if wanted := normalizeRequestedVersion(req.Version); wanted != "" && !strings.EqualFold(wanted, "latest") {
			if err := validateVersion(wanted); err != nil {
				return nil, fmt.Errorf("无效的 Git 版本号 %q", req.Version)
			}
		}
		return p.planUnixManual(rt, "install", req.Version), nil
	}
	return p.planArchiveOperation(ctx, rt, req.Version, archivePlanOptions{
		operation:     "install",
		activateAfter: req.Activate,
		installRoot:   req.InstallRoot,
	})
}

// PlanUpgrade plans installing the latest release next to the existing
// installation. The old version is left untouched.
func (p *Provider) PlanUpgrade(ctx context.Context, rt *core.Runtime, inst domain.Installation) (*planner.Plan, error) {
	if rt == nil {
		return nil, fmt.Errorf("缺少运行时")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if inst.Provider != "" && inst.Provider != p.spec.id {
		return nil, fmt.Errorf("无法升级其他提供方的安装")
	}
	if p.spec.id == domain.ProviderGit && !isWindows(goosOf(rt)) {
		return p.planUnixManual(rt, "upgrade", ""), nil
	}
	return p.planArchiveOperation(ctx, rt, "", archivePlanOptions{
		operation:     "upgrade",
		activateAfter: inst.Active || inst.Selected,
		oldVersion:    normalizeRequestedVersion(inst.Version),
	})
}

func (p *Provider) planArchiveOperation(ctx context.Context, rt *core.Runtime, requested string, opts archivePlanOptions) (*planner.Plan, error) {
	goos := goosOf(rt)
	arch := goarchOf(rt)
	var (
		version = normalizeRequestedVersion(requested)
		gitRel  *gitForWindowsRelease
	)
	if p.spec.id == domain.ProviderGit {
		if !isWindows(goos) {
			return nil, fmt.Errorf("Git 在当前平台仅支持通过系统包管理器安装")
		}
		releases, err := p.fetchGitForWindowsReleases(ctx, rt)
		if err != nil {
			return nil, err
		}
		rel, err := resolveGitForWindowsRelease(releases, requested)
		if err != nil {
			return nil, err
		}
		detail, err := p.fetchGitForWindowsRelease(ctx, rt, rel.Tag)
		if err != nil {
			return nil, err
		}
		gitRel = &detail
		version = detail.Version
	} else {
		options, err := p.ListVersions(ctx, rt)
		if err != nil {
			return nil, err
		}
		opt, err := resolveVersionOption(options, requested)
		if err != nil {
			return nil, err
		}
		version = normalizeRequestedVersion(opt.Version)
	}
	if err := validateVersion(version); err != nil {
		return nil, fmt.Errorf("无效的 %s 版本号 %q", p.spec.name, version)
	}
	if opts.operation == "upgrade" && opts.oldVersion != "" && opts.oldVersion == version {
		return nil, fmt.Errorf("%s v%s 已是最新版本，无需升级", p.spec.name, version)
	}
	asset, err := p.resolveArchiveAsset(ctx, rt, goos, arch, version, gitRel)
	if err != nil {
		return nil, err
	}
	return p.buildArchivePlan(rt, goos, version, asset, gitRel, opts)
}

func (p *Provider) resolveArchiveAsset(ctx context.Context, rt *core.Runtime, goos, arch, version string, gitRel *gitForWindowsRelease) (archiveAsset, error) {
	switch p.spec.id {
	case domain.ProviderGit:
		if !isWindows(goos) {
			return archiveAsset{}, fmt.Errorf("当前平台不支持自动下载安装 %s", p.spec.name)
		}
		if gitRel == nil {
			return archiveAsset{}, fmt.Errorf("缺少 Git for Windows 发布信息")
		}
		suffix := ""
		switch arch {
		case "amd64":
			suffix = "64-bit"
		case "arm64":
			suffix = "arm64"
		case "386":
			suffix = "32-bit"
		default:
			return archiveAsset{}, fmt.Errorf("不支持的处理器架构: %s", arch)
		}
		filename := fmt.Sprintf("MinGit-%s-%s.zip", version, suffix)
		sum, ok := parseGitForWindowsChecksum(gitRel.Body, filename)
		if !ok || len(sum) != 64 || !isHexString(sum) {
			return archiveAsset{}, fmt.Errorf("Git for Windows 发布说明中未找到 %s 的 SHA-256 校验值", filename)
		}
		return archiveAsset{
			filename:     filename,
			downloadURL:  fmt.Sprintf("%s/%s/%s", p.downloadBase(), gitRel.Tag, filename),
			checksumKind: "SHA-256",
			sha256:       sum,
			tag:          gitRel.Tag,
		}, nil
	case domain.ProviderGitHubCLI:
		var filename string
		switch goos {
		case "windows":
			filename = fmt.Sprintf("gh_%s_windows_%s.zip", version, arch)
		case "linux":
			filename = fmt.Sprintf("gh_%s_linux_%s.tar.gz", version, arch)
		case "darwin":
			if arch != "amd64" && arch != "arm64" {
				return archiveAsset{}, fmt.Errorf("不支持的处理器架构: %s", arch)
			}
			filename = fmt.Sprintf("gh_%s_macOS_%s.zip", version, arch)
		default:
			return archiveAsset{}, fmt.Errorf("不支持的操作系统: %s", goos)
		}
		if goos != "darwin" && arch != "amd64" && arch != "arm64" && arch != "386" {
			return archiveAsset{}, fmt.Errorf("不支持的处理器架构: %s", arch)
		}
		base := fmt.Sprintf("%s/v%s", p.downloadBase(), version)
		checksumURL := fmt.Sprintf("%s/gh_%s_checksums.txt", base, version)
		sum, err := p.fetchChecksumForFile(ctx, rt, checksumURL, filename)
		if err != nil {
			return archiveAsset{}, fmt.Errorf("获取 GitHub CLI %s 的 SHA-256 校验值失败: %w", version, err)
		}
		return archiveAsset{
			filename:     filename,
			downloadURL:  base + "/" + filename,
			checksumURL:  checksumURL,
			checksumKind: "SHA-256",
			sha256:       sum,
		}, nil
	case domain.ProviderGitLFS:
		var ext string
		switch goos {
		case "windows", "darwin":
			ext = "zip"
		case "linux":
			ext = "tar.gz"
		default:
			return archiveAsset{}, fmt.Errorf("不支持的操作系统: %s", goos)
		}
		if goos == "darwin" && arch == "386" {
			return archiveAsset{}, fmt.Errorf("不支持的处理器架构: %s", arch)
		}
		if arch != "amd64" && arch != "arm64" && arch != "386" {
			return archiveAsset{}, fmt.Errorf("不支持的处理器架构: %s", arch)
		}
		filename := fmt.Sprintf("git-lfs-%s-%s-v%s.%s", goos, arch, version, ext)
		base := fmt.Sprintf("%s/v%s", p.downloadBase(), version)
		checksumURL := base + "/sha256sums.asc"
		sum, err := p.fetchChecksumForFile(ctx, rt, checksumURL, filename)
		if err != nil {
			return archiveAsset{}, fmt.Errorf("获取 Git LFS %s 的 SHA-256 校验值失败: %w", version, err)
		}
		return archiveAsset{
			filename:     filename,
			downloadURL:  base + "/" + filename,
			checksumURL:  checksumURL,
			checksumKind: "SHA-256",
			sha256:       sum,
		}, nil
	default:
		return archiveAsset{}, fmt.Errorf("不支持的 Git 相关工具 %q", p.spec.id)
	}
}

func (p *Provider) buildArchivePlan(rt *core.Runtime, goos, version string, asset archiveAsset, gitRel *gitForWindowsRelease, opts archivePlanOptions) (*planner.Plan, error) {
	defaultRoot, err := managedRootFor(rt, p.spec.id)
	if err != nil {
		return nil, err
	}
	managedRoot, customRoot, err := core.ResolveInstallRoot(rt, opts.installRoot, defaultRoot)
	if err != nil {
		return nil, err
	}
	downloadsRoot, err := downloadsRootFor(rt, p.spec.id)
	if err != nil {
		return nil, err
	}
	targetDir := filepath.Join(managedRoot, version)
	if !core.SamePath(filepath.Dir(targetDir), managedRoot) || core.SamePath(targetDir, managedRoot) {
		return nil, fmt.Errorf("安装目录不在目标根目录内: %s", targetDir)
	}
	if _, statErr := os.Stat(targetDir); statErr == nil {
		return nil, fmt.Errorf("%s v%s 已安装在 %s", p.spec.name, version, targetDir)
	} else if !os.IsNotExist(statErr) {
		return nil, fmt.Errorf("检查安装目录失败: %w", statErr)
	}
	rels := executableRelCandidates(p.spec.id, goos)
	if len(rels) == 0 {
		return nil, fmt.Errorf("不支持的平台: %s", goos)
	}
	exePath := filepath.Join(targetDir, rels[0])
	spec := archiveSpec{
		version:      version,
		filename:     asset.filename,
		downloadURL:  asset.downloadURL,
		checksumKind: asset.checksumKind,
		sha256:       asset.sha256,
		archivePath:  filepath.Join(downloadsRoot, asset.filename),
		managedRoot:  managedRoot,
		targetDir:    targetDir,
		exePath:      exePath,
	}

	target := &domain.Installation{
		ID:         core.InstallationID(p.spec.id, core.CanonicalPath(targetDir)),
		Provider:   p.spec.id,
		Name:       p.spec.name,
		Version:    version,
		Path:       targetDir,
		Executable: exePath,
		Source:     sourceManaged,
		Managed:    !customRoot,
		Activation: activationFor(p.spec, targetDir, exePath),
	}
	if gitRel != nil {
		target.Details = map[string]string{"tag": gitRel.Tag}
	}
	spec.targetID = target.ID

	operation := opts.operation
	if operation == "" {
		operation = "install"
	}
	title := ""
	summary := ""
	switch operation {
	case "upgrade":
		title = fmt.Sprintf("升级 %s 到 v%s", p.spec.name, version)
		if opts.oldVersion != "" {
			summary = fmt.Sprintf("从 v%s 升级到 v%s，并保留旧版本安装。", opts.oldVersion, version)
		} else {
			summary = fmt.Sprintf("安装最新版本 v%s，并保留旧版本安装。", version)
		}
	default:
		title = fmt.Sprintf("安装 %s v%s", p.spec.name, version)
		summary = fmt.Sprintf("下载 %s 并安装 %s v%s 到 %s。", asset.filename, p.spec.name, version, targetDir)
	}

	checksumSource := asset.checksumURL
	if checksumSource == "" {
		checksumSource = "GitHub 发布说明"
	}
	steps := []domain.PlanStep{
		planner.Step("解析目标版本", "resolve", version, "low", fmt.Sprintf("目标版本 v%s，平台 %s-%s。", version, goos, goarchOf(rt))),
		planner.Step("获取官方 "+asset.checksumKind+" 校验值", "verify", checksumSource, "low", fmt.Sprintf("从 %s 读取 %s 的 %s：%s", checksumSource, asset.filename, asset.checksumKind, asset.sha256)),
		planner.Step("下载并校验压缩包", "download", spec.archivePath, "low", fmt.Sprintf("下载 %s 并校验 %s；已存在的有效缓存会被复用。", asset.downloadURL, asset.checksumKind)),
		planner.Step("解压并整理安装包", "extract", managedRoot, "low", fmt.Sprintf("解压 %s 到 %s 下的临时目录，并整理为可执行的目录布局。", asset.filename, managedRoot)),
		planner.Step("移动到托管版本目录", "install", targetDir, "low", fmt.Sprintf("原子重命名到 %s。", targetDir)),
	}
	if opts.activateAfter {
		steps = append(steps, planner.Step("激活 "+p.spec.name, "activate", filepath.Dir(exePath), "low", fmt.Sprintf("安装完成后将 %s 加入 PATH。", filepath.Dir(exePath))))
	}

	warnings := make([]string, 0, len(opts.warnings)+5)
	warnings = append(warnings, opts.warnings...)
	if customRoot {
		warnings = append(warnings, core.CustomInstallRootWarning(managedRoot))
	}
	if isPrereleaseVersion(version) {
		warnings = append(warnings, fmt.Sprintf("v%s 是预发布版本，不建议在生产环境中使用。", version))
	}
	if p.spec.id == domain.ProviderGit && isWindows(goos) {
		warnings = append(warnings, "Windows 上使用官方 Git for Windows（MinGit）便携包，不包含 Git Bash 等桌面组件；如需完整安装可改用 Git for Windows 安装程序。")
	}
	if opts.oldVersion != "" && opts.oldVersion != version {
		warnings = append(warnings, fmt.Sprintf("旧版本 v%s 不会被自动删除，可在确认新版本可用后手动卸载。", opts.oldVersion))
	}

	plan := planner.New(domain.Plan{
		Provider:          p.spec.id,
		Operation:         operation,
		Title:             title,
		Summary:           summary,
		Steps:             steps,
		Warnings:          warnings,
		TargetDescription: targetDir,
	}, func(ctx context.Context, rep planner.Reporter) (domain.PlanResult, error) {
		return applyArchiveInstall(ctx, rt, rep, p, spec)
	})
	plan.Target = target
	plan.ActivateAfter = opts.activateAfter
	if customRoot {
		plan.RegisterScanDir = managedRoot
	}
	return plan, nil
}

func applyArchiveInstall(ctx context.Context, rt *core.Runtime, rep planner.Reporter, p *Provider, spec archiveSpec) (domain.PlanResult, error) {
	if err := ctx.Err(); err != nil {
		return domain.PlanResult{}, err
	}
	goos := goosOf(rt)
	reportProgress(rep, 0, fmt.Sprintf("准备安装 %s v%s", p.spec.name, spec.version))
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

	reportProgress(rep, 3, fmt.Sprintf("正在获取 %s 压缩包", p.spec.name))
	dlOpts := fetch.DownloadOptions{
		ExpectedSHA256: spec.sha256,
		Progress: func(done, total int64) {
			if total > 0 {
				percent := 5 + int(done*50/total)
				if percent > 55 {
					percent = 55
				}
				reportProgress(rep, percent, fmt.Sprintf("下载 %s v%s (%d%%)", p.spec.name, spec.version, done*100/total))
			} else {
				reportProgress(rep, -1, fmt.Sprintf("正在下载 %s v%s", p.spec.name, spec.version))
			}
		},
	}
	if err := fetch.DownloadFile(ctx, rt.HTTP, spec.downloadURL, spec.archivePath, dlOpts); err != nil {
		return domain.PlanResult{}, fmt.Errorf("下载 %s v%s 失败: %w", p.spec.name, spec.version, err)
	}
	if err := ctx.Err(); err != nil {
		return domain.PlanResult{}, err
	}

	reportProgress(rep, 58, fmt.Sprintf("正在解压 %s 压缩包", p.spec.name))
	staging, err := os.MkdirTemp(spec.managedRoot, ".staging-"+safeDirName(spec.version)+"-*")
	if err != nil {
		return domain.PlanResult{}, fmt.Errorf("创建暂存目录失败: %w", err)
	}
	stagingActive := true
	defer func() {
		if stagingActive {
			_ = fsutil.SafeRemoveAll(staging)
		}
	}()

	err = fetch.ExtractArchive(ctx, spec.archivePath, staging, 0, func(done, total int64) {
		if total > 0 {
			percent := 60 + int(done*20/total)
			if percent > 80 {
				percent = 80
			}
			reportProgress(rep, percent, fmt.Sprintf("解压 %s (%d%%)", p.spec.name, done*100/total))
		} else {
			reportProgress(rep, -1, fmt.Sprintf("解压 %s（已处理 %d 个条目）", p.spec.name, done))
		}
	})
	if err != nil {
		return domain.PlanResult{}, fmt.Errorf("解压 %s 压缩包失败: %w", p.spec.name, err)
	}
	if err := normalizeStagingLayout(p.spec.id, goos, p.spec.command, staging); err != nil {
		return domain.PlanResult{}, fmt.Errorf("整理 %s 安装包布局失败: %w", p.spec.name, err)
	}
	stagingExe := firstExecutableInRoot(p.spec.id, goos, staging)
	if stagingExe == "" {
		return domain.PlanResult{}, fmt.Errorf("安装包中未找到 %s 可执行文件（期望 %s）", p.spec.name, p.expectName(goos))
	}
	if !isWindows(goos) {
		_ = os.Chmod(stagingExe, 0o755)
	}
	if err := ctx.Err(); err != nil {
		return domain.PlanResult{}, err
	}

	reportProgress(rep, 85, fmt.Sprintf("正在完成 %s 安装", p.spec.name))
	if _, statErr := os.Stat(spec.targetDir); statErr == nil {
		return domain.PlanResult{}, fmt.Errorf("目标版本目录已存在: %s", spec.targetDir)
	} else if !os.IsNotExist(statErr) {
		return domain.PlanResult{}, fmt.Errorf("检查目标目录失败: %w", statErr)
	}
	if err := os.Rename(staging, spec.targetDir); err != nil {
		return domain.PlanResult{}, fmt.Errorf("移动安装目录失败: %w", err)
	}
	stagingActive = false

	installedExe := firstExecutableInRoot(p.spec.id, goos, spec.targetDir)
	if installedExe == "" {
		_ = fsutil.SafeRemoveAll(spec.targetDir)
		return domain.PlanResult{}, fmt.Errorf("安装校验失败：未找到 %s 可执行文件（期望 %s）", p.spec.name, spec.exePath)
	}
	if !isWindows(goos) {
		_ = os.Chmod(installedExe, 0o755)
	}

	reportProgress(rep, 100, fmt.Sprintf("%s v%s 安装完成", p.spec.name, spec.version))
	return domain.PlanResult{
		Message: fmt.Sprintf("%s v%s 已安装到 %s", p.spec.name, spec.version, spec.targetDir),
		Outputs: map[string]string{
			"version":        spec.version,
			"path":           spec.targetDir,
			"executable":     installedExe,
			"installationId": spec.targetID,
		},
		ChangedPaths: []string{spec.targetDir},
	}, nil
}

func (p *Provider) expectName(goos string) string {
	return exeName(p.spec.command, goos)
}

// normalizeStagingLayout turns the upstream archive layout into the canonical
// managed layout expected by the provider:
//   - Git (Windows): MinGit keeps its directory tree (cmd/git.exe, etc.); an
//     optional single wrapper directory from the archive is flattened.
//   - GitHub CLI and Git LFS: the single binary is placed at bin/<name>.
func normalizeStagingLayout(id, goos, command, staging string) error {
	if id == domain.ProviderGit {
		return flattenGitStaging(goos, staging)
	}
	return normalizeSingleBinary(staging, exeName(command, goos))
}

func flattenGitStaging(goos, staging string) error {
	if firstExecutableInRoot(domain.ProviderGit, goos, staging) != "" {
		return nil
	}
	entries, err := os.ReadDir(staging)
	if err != nil {
		return err
	}
	if len(entries) != 1 || !entries[0].IsDir() {
		return nil
	}
	inner := filepath.Join(staging, entries[0].Name())
	if firstExecutableInRoot(domain.ProviderGit, goos, inner) == "" {
		return nil
	}
	children, err := os.ReadDir(inner)
	if err != nil {
		return err
	}
	for _, child := range children {
		src := filepath.Join(inner, child.Name())
		dst := filepath.Join(staging, child.Name())
		if _, err := os.Lstat(dst); err == nil {
			return fmt.Errorf("归档包含冲突的路径 %s", child.Name())
		} else if !os.IsNotExist(err) {
			return err
		}
		if err := os.Rename(src, dst); err != nil {
			return err
		}
	}
	return os.Remove(inner)
}

func normalizeSingleBinary(staging, exeFileName string) error {
	found, err := findFileByName(staging, exeFileName, 0)
	if err != nil {
		return err
	}
	if found == "" {
		return fmt.Errorf("归档中未找到可执行文件 %s", exeFileName)
	}
	binDir := filepath.Join(staging, "bin")
	target := filepath.Join(binDir, exeFileName)
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		return err
	}
	if !core.SamePath(found, target) {
		if _, statErr := os.Lstat(target); statErr == nil {
			_ = os.Remove(target)
		} else if !os.IsNotExist(statErr) {
			return statErr
		}
		if err := os.Rename(found, target); err != nil {
			return err
		}
	}
	entries, err := os.ReadDir(staging)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if entry.Name() == "bin" {
			continue
		}
		if err := fsutil.SafeRemoveAll(filepath.Join(staging, entry.Name())); err != nil {
			return err
		}
	}
	return nil
}

func findFileByName(root, name string, depth int) (string, error) {
	if depth > 8 {
		return "", nil
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return "", err
	}
	for _, entry := range entries {
		if entry.IsDir() || entry.Type()&fs.ModeSymlink != 0 {
			continue
		}
		if strings.EqualFold(entry.Name(), name) {
			return filepath.Join(root, entry.Name()), nil
		}
	}
	for _, entry := range entries {
		if !entry.IsDir() || entry.Type()&fs.ModeSymlink != 0 {
			continue
		}
		found, err := findFileByName(filepath.Join(root, entry.Name()), name, depth+1)
		if err != nil {
			return "", err
		}
		if found != "" {
			return found, nil
		}
	}
	return "", nil
}

// PlanUninstall plans removal of a Lambda-managed version directory.
// Non-managed installations produce manual uninstall guidance.
func (p *Provider) PlanUninstall(ctx context.Context, rt *core.Runtime, inst domain.Installation) (*planner.Plan, error) {
	if rt == nil {
		return nil, fmt.Errorf("缺少运行时")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if inst.Provider != "" && inst.Provider != p.spec.id {
		return nil, fmt.Errorf("无法卸载其他提供方的安装")
	}
	if !inst.Managed {
		return p.planManualUninstall(rt, inst)
	}
	if strings.TrimSpace(rt.Paths.ManagedDir) == "" {
		return nil, fmt.Errorf("未配置 Lambda 托管目录")
	}
	managedDir := cleanAbs(rt.Paths.ManagedDir)
	rootRaw, err := managedRootFor(rt, p.spec.id)
	if err != nil {
		return nil, err
	}
	root := cleanAbs(rootRaw)
	if strings.TrimSpace(inst.Path) == "" {
		return nil, fmt.Errorf("安装路径为空，无法卸载")
	}
	clean := cleanAbs(inst.Path)
	if !core.IsWithin(managedDir, clean) {
		return nil, fmt.Errorf("仅支持卸载由 Lambda 托管的 %s 安装: %s", p.spec.name, inst.Path)
	}
	if !core.IsWithin(root, clean) || core.SamePath(root, clean) {
		return nil, fmt.Errorf("拒绝卸载托管目录之外的路径: %s", inst.Path)
	}
	if !core.SamePath(filepath.Dir(clean), root) {
		return nil, fmt.Errorf("拒绝卸载非版本目录: %s", inst.Path)
	}
	version := strings.TrimSpace(inst.Version)
	if version == "" {
		version = filepath.Base(clean)
	}
	if p.isSelectedInstallation(rt, inst, clean) {
		return nil, fmt.Errorf("该安装当前已被 Lambda 激活，请先切换到其他版本或取消激活后再卸载")
	}
	if inst.Active {
		return nil, fmt.Errorf("无法卸载当前激活的 %s v%s，请先激活其他版本", p.spec.name, version)
	}

	steps := []domain.PlanStep{
		planner.Step("删除托管安装目录", "remove", clean, "high", fmt.Sprintf("永久删除 %s 及其全部内容。", clean)),
		planner.Step("校验卸载结果", "verify", clean, "low", "确认版本目录已从磁盘移除。"),
	}
	plan := planner.New(domain.Plan{
		Provider:          p.spec.id,
		Operation:         "uninstall",
		Title:             fmt.Sprintf("卸载 %s v%s", p.spec.name, version),
		Summary:           fmt.Sprintf("永久删除 Lambda 托管的 %s v%s 安装（%s）。", p.spec.name, version, clean),
		Steps:             steps,
		Warnings:          []string{},
		Destructive:       true,
		TargetDescription: clean,
	}, func(ctx context.Context, rep planner.Reporter) (domain.PlanResult, error) {
		if err := ctx.Err(); err != nil {
			return domain.PlanResult{}, err
		}
		if p.isSelectedInstallation(rt, inst, clean) {
			return domain.PlanResult{}, fmt.Errorf("该安装当前已被 Lambda 激活，请先切换到其他版本或取消激活后再卸载")
		}
		if inst.Active {
			return domain.PlanResult{}, fmt.Errorf("无法卸载当前激活的 %s v%s，请先激活其他版本", p.spec.name, version)
		}
		if !core.IsWithin(managedDir, clean) || !core.IsWithin(root, clean) || core.SamePath(root, clean) || !core.SamePath(filepath.Dir(clean), root) {
			return domain.PlanResult{}, fmt.Errorf("拒绝卸载托管目录之外的路径: %s", clean)
		}
		reportProgress(rep, 10, fmt.Sprintf("正在删除 %s v%s", p.spec.name, version))
		if err := fsutil.SafeRemoveAll(clean); err != nil {
			return domain.PlanResult{}, fmt.Errorf("删除 %s 失败: %w", clean, err)
		}
		if _, statErr := os.Stat(clean); statErr == nil {
			return domain.PlanResult{}, fmt.Errorf("卸载校验失败：目录仍然存在 %s", clean)
		} else if !os.IsNotExist(statErr) {
			return domain.PlanResult{}, fmt.Errorf("卸载校验失败: %w", statErr)
		}
		reportProgress(rep, 100, fmt.Sprintf("%s v%s 已卸载", p.spec.name, version))
		return domain.PlanResult{
			Message:      fmt.Sprintf("%s v%s 已卸载", p.spec.name, version),
			Outputs:      map[string]string{"path": clean, "version": version},
			ChangedPaths: []string{clean},
		}, nil
	})
	return plan, nil
}

func (p *Provider) planManualUninstall(rt *core.Runtime, inst domain.Installation) (*planner.Plan, error) {
	target, err := core.ValidateManualUninstallPath(rt, inst.Path)
	if err != nil {
		return nil, err
	}
	version := strings.TrimSpace(inst.Version)
	if version == "" {
		version = filepath.Base(target)
	}
	warnings := []string{
		fmt.Sprintf("该 %s 安装不属于 Lambda 托管安装，Lambda 不会自动删除它。", p.spec.name),
		"手动卸载会永久删除该目录，且无法恢复；若通过系统包管理器、安装程序或其他工具安装，建议优先使用对应工具卸载。",
		"卸载不会自动清理 PATH 等环境变量，请按需手动调整。",
	}
	if inst.Active {
		warnings = append(warnings, "该安装当前处于激活状态，请先切换或取消激活并关闭占用该目录的进程。")
	}
	command := core.ManualRemoveCommand(rt.GOOS, target)
	summary := fmt.Sprintf("该 %s 安装（%s）位于 Lambda 托管目录之外，Lambda 不会自动删除；请确认路径后手动执行卸载命令。", p.spec.name, target)
	return planner.ManualPlan(domain.Plan{
		Provider:          p.spec.id,
		Operation:         "uninstall",
		Title:             fmt.Sprintf("手动卸载 %s v%s", p.spec.name, version),
		Summary:           summary,
		Warnings:          warnings,
		Destructive:       true,
		TargetDescription: target,
		CreatedAt:         rt.NowTime(),
	}, []string{command}, summary), nil
}

func (p *Provider) isSelectedInstallation(rt *core.Runtime, inst domain.Installation, cleanPath string) bool {
	if inst.Selected {
		return true
	}
	if rt == nil {
		return false
	}
	sel, ok := rt.Selected(p.spec.id)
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
