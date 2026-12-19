package buildtools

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

const maxChecksumBytes = 1 << 20

type archiveSpec struct {
	version      string
	filename     string
	downloadURL  string
	checksumURL  string
	checksumKind string
	sha256       string
	sha512       string
	archivePath  string
	managedRoot  string
	targetDir    string
	exePath      string
	targetID     string
}

type archivePlanOptions struct {
	operation     string
	activateAfter bool
	title         string
	summary       string
	oldVersion    string
	installRoot   string
	warnings      []string
}

type vcpkgInstallSpec struct {
	version     string
	tag         string
	commit      string
	gitURL      string
	gitCmd      string
	managedRoot string
	targetDir   string
	exePath     string
	targetID    string
}

type vcpkgPlanOptions struct {
	operation     string
	activateAfter bool
	title         string
	summary       string
	oldVersion    string
	installRoot   string
	warnings      []string
}

// PlanInstall builds an install plan for one of the build tools.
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
	if p.spec.id == domain.ProviderVcpkg {
		tags, err := p.fetchVcpkgTags(ctx, rt)
		if err != nil {
			return nil, err
		}
		tag, err := resolveVcpkgTag(tags, req.Version)
		if err != nil {
			return nil, err
		}
		return p.buildVcpkgPlan(ctx, rt, tag, vcpkgPlanOptions{
			operation:     "install",
			activateAfter: req.Activate,
			installRoot:   req.InstallRoot,
		})
	}
	if p.spec.id == domain.ProviderCMake {
		if _, err := cmakeAssetName(goosOf(rt), goarchOf(rt), "0"); err != nil {
			return nil, err
		}
	}
	options, err := p.ListVersions(ctx, rt)
	if err != nil {
		return nil, err
	}
	opt, err := resolveVersionOption(options, req.Version)
	if err != nil {
		return nil, err
	}
	return p.buildArchivePlan(ctx, rt, opt, archivePlanOptions{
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
	current := normalizeRequestedVersion(inst.Version)
	activate := inst.Active || inst.Selected

	if p.spec.id == domain.ProviderVcpkg {
		tags, err := p.fetchVcpkgTags(ctx, rt)
		if err != nil {
			return nil, err
		}
		if len(tags) == 0 {
			return nil, fmt.Errorf("没有可用的 vcpkg 版本")
		}
		latest := tags[0]
		if current == latest.Name {
			return nil, fmt.Errorf("vcpkg %s 已是最新版本，无需升级", latest.Name)
		}
		summary := fmt.Sprintf("安装最新版本 %s，并保留旧版本安装。", latest.Name)
		if current != "" {
			summary = fmt.Sprintf("从 %s 升级到 %s，并保留旧版本安装。", current, latest.Name)
		}
		return p.buildVcpkgPlan(ctx, rt, latest, vcpkgPlanOptions{
			operation:     "upgrade",
			activateAfter: activate,
			title:         fmt.Sprintf("升级 vcpkg 到 %s", latest.Name),
			summary:       summary,
			oldVersion:    current,
		})
	}
	if p.spec.id == domain.ProviderCMake {
		if _, err := cmakeAssetName(goosOf(rt), goarchOf(rt), "0"); err != nil {
			return nil, err
		}
	}
	options, err := p.ListVersions(ctx, rt)
	if err != nil {
		return nil, err
	}
	if len(options) == 0 {
		return nil, fmt.Errorf("没有可用的 %s 版本", p.spec.name)
	}
	latest := options[0]
	for _, opt := range options {
		if opt.Latest {
			latest = opt
			break
		}
	}
	if current == latest.Version {
		return nil, fmt.Errorf("%s v%s 已是最新版本，无需升级", p.spec.name, latest.Version)
	}
	summary := fmt.Sprintf("安装最新版本 v%s，并保留旧版本安装。", latest.Version)
	if current != "" {
		summary = fmt.Sprintf("从 v%s 升级到 v%s，并保留旧版本安装。", current, latest.Version)
	}
	return p.buildArchivePlan(ctx, rt, latest, archivePlanOptions{
		operation:     "upgrade",
		activateAfter: activate,
		title:         fmt.Sprintf("升级 %s 到 v%s", p.spec.name, latest.Version),
		summary:       summary,
		oldVersion:    current,
	})
}

func (p *Provider) buildArchivePlan(ctx context.Context, rt *core.Runtime, opt domain.VersionOption, opts archivePlanOptions) (*planner.Plan, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	version := normalizeRequestedVersion(opt.Version)
	if err := validateVersion(version); err != nil {
		return nil, fmt.Errorf("无效的 %s 版本号 %q", p.spec.name, opt.Version)
	}
	goos := goosOf(rt)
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
		managedRoot:  managedRoot,
		targetDir:    targetDir,
		exePath:      exePath,
		checksumKind: "SHA-256",
	}
	switch p.spec.id {
	case domain.ProviderMaven:
		major := majorSegment(version)
		if major == "" {
			return nil, fmt.Errorf("无法解析 Apache Maven 版本号 %q 的主版本", version)
		}
		ext := "tar.gz"
		if isWindows(goos) {
			ext = "zip"
		}
		filename := fmt.Sprintf("apache-maven-%s-bin.%s", version, ext)
		rel := fmt.Sprintf("/maven/maven-%s/%s/binaries/%s", major, version, filename)
		distBase := p.mavenDistBase()
		archiveBase := p.mavenArchiveBase()
		var (
			downloadBase string
			digest       string
			errs         []string
		)
		seen := map[string]bool{}
		for _, base := range []string{distBase, archiveBase} {
			if base == "" || seen[base] {
				continue
			}
			seen[base] = true
			checksumURL := base + rel + ".sha512"
			d, e := p.fetchDigest(ctx, rt, checksumURL, 128)
			if e == nil {
				downloadBase = base
				digest = d
				spec.checksumURL = checksumURL
				break
			}
			errs = append(errs, fmt.Sprintf("%s: %v", checksumURL, e))
		}
		if digest == "" {
			return nil, fmt.Errorf("获取 Apache Maven %s 的 SHA-512 校验值失败: %s", version, strings.Join(errs, "；"))
		}
		spec.filename = filename
		spec.downloadURL = downloadBase + rel
		spec.sha512 = digest
		spec.checksumKind = "SHA-512"
	case domain.ProviderGradle:
		filename := fmt.Sprintf("gradle-%s-bin.zip", version)
		base := p.primaryBase() + "/distributions/"
		checksumURL := base + filename + ".sha256"
		digest, err := p.fetchDigest(ctx, rt, checksumURL, 64)
		if err != nil {
			return nil, fmt.Errorf("获取 Gradle %s 的 SHA-256 校验值失败: %w", version, err)
		}
		spec.filename = filename
		spec.checksumURL = checksumURL
		spec.downloadURL = base + filename
		spec.sha256 = digest
	case domain.ProviderCMake:
		filename, err := cmakeAssetName(goos, goarchOf(rt), version)
		if err != nil {
			return nil, err
		}
		base := p.cmakeDownloadBase()
		releaseBase := fmt.Sprintf("%s/v%s/", base, version)
		checksumURL := releaseBase + fmt.Sprintf("cmake-%s-SHA-256.txt", version)
		reqCtx, cancel := withContextTimeout(ctx, checksumTimeout)
		data, err := fetch.GetBytes(reqCtx, rt.HTTP, checksumURL, maxChecksumBytes)
		cancel()
		if err != nil {
			return nil, fmt.Errorf("获取 CMake %s 的校验文件失败: %w", version, err)
		}
		digest, ok := parseChecksumForFile(string(data), filename)
		if !ok {
			return nil, fmt.Errorf("CMake 校验文件中未找到 %s 的 SHA-256", filename)
		}
		spec.filename = filename
		spec.checksumURL = checksumURL
		spec.downloadURL = releaseBase + filename
		spec.sha256 = digest
	default:
		return nil, fmt.Errorf("不支持的构建工具 %q", p.spec.id)
	}
	spec.archivePath = filepath.Join(downloadsRoot, spec.filename)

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
	spec.targetID = target.ID

	operation := opts.operation
	if operation == "" {
		operation = "install"
	}
	title := opts.title
	if title == "" {
		title = fmt.Sprintf("安装 %s v%s", p.spec.name, version)
	}
	summary := opts.summary
	if summary == "" {
		label := fmt.Sprintf("%s v%s", p.spec.name, version)
		if opt.Prerelease {
			label += "（预发布）"
		} else if opt.Latest {
			label += "（最新版）"
		}
		summary = fmt.Sprintf("下载 %s 并安装 %s 到 %s。", spec.filename, label, targetDir)
	}

	activatePath := targetDir
	if p.spec.activateBin {
		activatePath = filepath.Dir(exePath)
	}
	steps := []domain.PlanStep{
		planner.Step("解析目标版本", "resolve", version, "low", fmt.Sprintf("目标版本 v%s，平台 %s-%s。", version, goos, goarchOf(rt))),
		planner.Step("获取官方 "+spec.checksumKind+" 校验值", "verify", spec.checksumURL, "low", fmt.Sprintf("从 %s 读取 %s 的 %s：%s", spec.checksumURL, spec.filename, spec.checksumKind, specDigest(spec))),
		planner.Step("下载并校验压缩包", "download", spec.archivePath, "low", fmt.Sprintf("下载 %s 并校验 %s；已存在的有效缓存会被复用。", spec.downloadURL, spec.checksumKind)),
		planner.Step("解压到暂存目录", "extract", managedRoot, "low", fmt.Sprintf("解压 %s（去除顶层目录）到 %s 下的临时目录，并确认 %s 可执行文件存在。", spec.filename, managedRoot, p.spec.command)),
		planner.Step("移动到托管版本目录", "install", targetDir, "low", fmt.Sprintf("原子重命名到 %s。", targetDir)),
	}
	if opts.activateAfter {
		steps = append(steps, planner.Step("激活 "+p.spec.name, "activate", activatePath, "low", fmt.Sprintf("安装完成后将 %s 加入 PATH。", activatePath)))
	}

	warnings := make([]string, 0, len(opts.warnings)+4)
	warnings = append(warnings, opts.warnings...)
	if customRoot {
		warnings = append(warnings, core.CustomInstallRootWarning(managedRoot))
	}
	if opt.Prerelease || isPrereleaseVersion(version) {
		warnings = append(warnings, fmt.Sprintf("v%s 是预发布版本，不建议在生产环境中使用。", version))
	}
	if p.spec.requiresJava {
		warnings = append(warnings, fmt.Sprintf("运行 %s 需要可用的 JDK（JAVA_HOME 或 PATH 中的 java）。", p.spec.name))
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

func specDigest(spec archiveSpec) string {
	if spec.sha512 != "" {
		return spec.sha512
	}
	return spec.sha256
}

func (p *Provider) fetchDigest(ctx context.Context, rt *core.Runtime, url string, hexLen int) (string, error) {
	reqCtx, cancel := withContextTimeout(ctx, checksumTimeout)
	defer cancel()
	data, err := fetch.GetBytes(reqCtx, rt.HTTP, url, maxChecksumBytes)
	if err != nil {
		return "", err
	}
	digest := parseDigestContent(string(data), hexLen)
	if digest == "" {
		return "", fmt.Errorf("响应中未找到有效的 %d 位十六进制校验值", hexLen*4)
	}
	return digest, nil
}

// parseDigestContent extracts a digest of exactly hexLen hexadecimal
// characters from checksum files. It accepts both bare digests and GNU-style
// "<digest>  <filename>" lines.
func parseDigestContent(content string, hexLen int) string {
	for _, field := range strings.Fields(content) {
		token := strings.TrimPrefix(strings.TrimSpace(field), "*")
		if len(token) == hexLen && isHexString(token) {
			return strings.ToLower(token)
		}
	}
	return ""
}

// parseChecksumForFile parses lines of the form "<64hex>  <filename>".
func parseChecksumForFile(content, filename string) (string, bool) {
	for _, raw := range strings.Split(content, "\n") {
		line := strings.TrimSpace(strings.TrimPrefix(raw, "\ufeff"))
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		sum := strings.ToLower(fields[0])
		if len(sum) != 64 || !isHexString(sum) {
			continue
		}
		name := strings.TrimSpace(strings.TrimPrefix(fields[1], "*"))
		if name == filename {
			return sum, true
		}
	}
	return "", false
}

func reportProgress(rep planner.Reporter, percent int, message string) {
	if rep != nil {
		rep.Progress(percent, message)
	}
}

func reportLog(rep planner.Reporter, level, message string) {
	if rep != nil {
		rep.Log(level, message)
	}
}

// flattenCMakeAppBundle normalizes the official macOS CMake archive layout.
// After stripping the top-level cmake-<version>-macos-universal directory the
// bundle lives at CMake.app/Contents/{bin,share,...}; moving the Contents
// entries to the staging root gives the same <root>/bin/cmake layout used on
// Linux and Windows (and preserves relative symlinks inside the bundle).
func flattenCMakeAppBundle(staging string) error {
	contents := filepath.Join(staging, "CMake.app", "Contents")
	info, err := os.Stat(contents)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if !info.IsDir() {
		return nil
	}
	entries, err := os.ReadDir(contents)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		src := filepath.Join(contents, entry.Name())
		dst := filepath.Join(staging, entry.Name())
		if _, err := os.Lstat(dst); err == nil {
			return fmt.Errorf("安装包中包含冲突的路径 %s", entry.Name())
		} else if !os.IsNotExist(err) {
			return err
		}
		if err := os.Rename(src, dst); err != nil {
			return err
		}
	}
	return os.RemoveAll(filepath.Join(staging, "CMake.app"))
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
		ExpectedSHA512: spec.sha512,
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

	err = fetch.ExtractArchive(ctx, spec.archivePath, staging, 1, func(done, total int64) {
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
	if p.spec.id == domain.ProviderCMake && goos == "darwin" {
		if err := flattenCMakeAppBundle(staging); err != nil {
			return domain.PlanResult{}, fmt.Errorf("整理 CMake macOS 安装包布局失败: %w", err)
		}
	}
	stagingExe := firstExecutableInRoot(p.spec.id, goos, staging)
	if stagingExe == "" {
		return domain.PlanResult{}, fmt.Errorf("安装包中未找到 %s 可执行文件（期望 %s）", p.spec.name, p.spec.command)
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

func (p *Provider) buildVcpkgPlan(ctx context.Context, rt *core.Runtime, tag vcpkgTag, opts vcpkgPlanOptions) (*planner.Plan, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !vcpkgTagRe.MatchString(tag.Name) {
		return nil, fmt.Errorf("无效的 vcpkg 标签 %q", tag.Name)
	}
	commit := strings.ToLower(strings.TrimSpace(tag.Commit))
	if commit == "" || !isHexString(commit) {
		return nil, fmt.Errorf("vcpkg 标签 %s 缺少有效的提交哈希", tag.Name)
	}
	defaultRoot, err := managedRootFor(rt, p.spec.id)
	if err != nil {
		return nil, err
	}
	managedRoot, customRoot, err := core.ResolveInstallRoot(rt, opts.installRoot, defaultRoot)
	if err != nil {
		return nil, err
	}
	targetDir := filepath.Join(managedRoot, tag.Name)
	if !core.SamePath(filepath.Dir(targetDir), managedRoot) || core.SamePath(targetDir, managedRoot) {
		return nil, fmt.Errorf("安装目录不在目标根目录内: %s", targetDir)
	}
	if _, statErr := os.Stat(targetDir); statErr == nil {
		return nil, fmt.Errorf("vcpkg %s 已安装在 %s", tag.Name, targetDir)
	} else if !os.IsNotExist(statErr) {
		return nil, fmt.Errorf("检查安装目录失败: %w", statErr)
	}
	gitCmd := lookPathCommand(rt, "git")
	if gitCmd == "" {
		return nil, fmt.Errorf("安装 vcpkg 需要 Git，请先安装 Git 并确保 git 可在 PATH 中找到")
	}
	goos := goosOf(rt)
	rels := executableRelCandidates(p.spec.id, goos)
	if len(rels) == 0 {
		return nil, fmt.Errorf("不支持的平台: %s", goos)
	}
	exePath := filepath.Join(targetDir, rels[0])
	spec := vcpkgInstallSpec{
		version:     tag.Name,
		tag:         tag.Name,
		commit:      commit,
		gitURL:      p.vcpkgGitURL(),
		gitCmd:      gitCmd,
		managedRoot: managedRoot,
		targetDir:   targetDir,
		exePath:     exePath,
	}
	target := &domain.Installation{
		ID:         core.InstallationID(p.spec.id, core.CanonicalPath(targetDir)),
		Provider:   p.spec.id,
		Name:       p.spec.name,
		Version:    tag.Name,
		Path:       targetDir,
		Executable: exePath,
		Source:     sourceManaged,
		Managed:    !customRoot,
		Activation: activationFor(p.spec, targetDir, exePath),
		Details:    map[string]string{"tag": tag.Name, "commit": commit},
	}
	spec.targetID = target.ID

	operation := opts.operation
	if operation == "" {
		operation = "install"
	}
	title := opts.title
	if title == "" {
		title = fmt.Sprintf("安装 vcpkg %s", tag.Name)
	}
	summary := opts.summary
	if summary == "" {
		summary = fmt.Sprintf("浅克隆 vcpkg 标签 %s，校验提交 %s，运行 bootstrap 脚本并安装到 %s。", tag.Name, shortCommit(commit), targetDir)
	}
	bootstrapName := "bootstrap-vcpkg.sh"
	if isWindows(goos) {
		bootstrapName = "bootstrap-vcpkg.bat"
	}
	steps := []domain.PlanStep{
		planner.Step("解析目标版本", "resolve", tag.Name, "low", fmt.Sprintf("目标标签 %s，提交 %s。", tag.Name, commit)),
		planner.Step("获取 vcpkg 源码", "download", targetDir, "low", fmt.Sprintf("执行浅克隆：git clone --depth 1 --branch %s %s。", tag.Name, spec.gitURL)),
		planner.Step("校验 Git 提交哈希", "verify", tag.Name, "low", fmt.Sprintf("确认 HEAD 等于上游标签提交 %s，防止源码被篡改。", commit)),
		planner.Step("初始化 vcpkg", "install", targetDir, "low", fmt.Sprintf("在仓库目录运行 %s -disableMetrics 生成 vcpkg 可执行文件。", bootstrapName)),
		planner.Step("移动到托管版本目录", "install", targetDir, "low", fmt.Sprintf("原子重命名到 %s。", targetDir)),
	}
	if opts.activateAfter {
		steps = append(steps, planner.Step("激活 vcpkg", "activate", targetDir, "low", fmt.Sprintf("安装完成后设置 VCPKG_ROOT=%s 并将该目录加入 PATH。", targetDir)))
	}
	warnings := make([]string, 0, len(opts.warnings)+3)
	warnings = append(warnings, opts.warnings...)
	if customRoot {
		warnings = append(warnings, core.CustomInstallRootWarning(managedRoot))
	}
	warnings = append(warnings, "vcpkg 的 bootstrap 脚本首次运行可能需要联网下载工具二进制，耗时取决于网络状况。")
	if opts.oldVersion != "" && opts.oldVersion != tag.Name {
		warnings = append(warnings, fmt.Sprintf("旧版本 %s 不会被自动删除，可在确认新版本可用后手动卸载。", opts.oldVersion))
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
		return applyVcpkgInstall(ctx, rt, rep, p, spec)
	})
	plan.Target = target
	plan.ActivateAfter = opts.activateAfter
	if customRoot {
		plan.RegisterScanDir = managedRoot
	}
	return plan, nil
}

func shortCommit(commit string) string {
	if len(commit) <= 12 {
		return commit
	}
	return commit[:12]
}

func runBuildToolCommand(ctx context.Context, rt *core.Runtime, command string, args []string, dir string, timeout time.Duration) (core.ExecResult, error) {
	exec := core.Executor(core.NoopExecutor{})
	if rt != nil && rt.Exec != nil {
		exec = rt.Exec
	}
	cmdCtx, cancel := withContextTimeout(ctx, timeout)
	defer cancel()
	return exec.Run(cmdCtx, core.ExecRequest{
		Command: command,
		Args:    append([]string(nil), args...),
		Dir:     dir,
		Env:     runtimeCommandEnv(rt),
		Timeout: timeout,
	})
}

func commandFailureDetail(res core.ExecResult, err error) string {
	if err != nil {
		if detail := describeExecError(res, err); detail != "" {
			return detail
		}
		return err.Error()
	}
	msg := strings.TrimSpace(combineOutput(res.Stdout, res.Stderr))
	if msg == "" {
		msg = fmt.Sprintf("退出码 %d", res.ExitCode)
	}
	if len(msg) > 800 {
		msg = msg[:800] + "…"
	}
	return msg
}

func applyVcpkgInstall(ctx context.Context, rt *core.Runtime, rep planner.Reporter, p *Provider, spec vcpkgInstallSpec) (domain.PlanResult, error) {
	if err := ctx.Err(); err != nil {
		return domain.PlanResult{}, err
	}
	goos := goosOf(rt)
	reportProgress(rep, 0, fmt.Sprintf("准备安装 vcpkg %s", spec.version))
	if _, err := os.Stat(spec.targetDir); err == nil {
		return domain.PlanResult{}, fmt.Errorf("目标版本目录已存在: %s", spec.targetDir)
	} else if !os.IsNotExist(err) {
		return domain.PlanResult{}, fmt.Errorf("检查目标目录失败: %w", err)
	}
	if err := os.MkdirAll(spec.managedRoot, 0o755); err != nil {
		return domain.PlanResult{}, fmt.Errorf("创建托管目录失败: %w", err)
	}
	staging, err := os.MkdirTemp(spec.managedRoot, ".staging-vcpkg-*")
	if err != nil {
		return domain.PlanResult{}, fmt.Errorf("创建暂存目录失败: %w", err)
	}
	stagingActive := true
	defer func() {
		if stagingActive {
			_ = fsutil.SafeRemoveAll(staging)
		}
	}()
	repoDir := filepath.Join(staging, "repo")

	reportProgress(rep, 5, fmt.Sprintf("正在克隆 vcpkg %s 源码", spec.tag))
	reportLog(rep, "info", fmt.Sprintf("git clone --depth 1 --branch %s %s", spec.tag, spec.gitURL))
	cloneArgs := []string{"clone", "--depth", "1", "--branch", spec.tag, "--single-branch", spec.gitURL, repoDir}
	res, err := runBuildToolCommand(ctx, rt, spec.gitCmd, cloneArgs, "", gitTimeout)
	if err != nil || res.ExitCode != 0 {
		return domain.PlanResult{}, fmt.Errorf("克隆 vcpkg %s 失败: %s", spec.tag, commandFailureDetail(res, err))
	}
	if err := ctx.Err(); err != nil {
		return domain.PlanResult{}, err
	}
	if !dirExists(repoDir) {
		return domain.PlanResult{}, fmt.Errorf("克隆 vcpkg %s 后未找到源码目录: %s", spec.tag, repoDir)
	}

	reportProgress(rep, 40, "正在校验 vcpkg 提交哈希")
	res, err = runBuildToolCommand(ctx, rt, spec.gitCmd, []string{"-C", repoDir, "rev-parse", "HEAD"}, "", probeTimeout)
	if err != nil || res.ExitCode != 0 {
		return domain.PlanResult{}, fmt.Errorf("读取 vcpkg 提交哈希失败: %s", commandFailureDetail(res, err))
	}
	actual := strings.ToLower(strings.TrimSpace(lastNonEmptyLine(res.Stdout)))
	if actual == "" {
		return domain.PlanResult{}, fmt.Errorf("无法解析 vcpkg 仓库的 HEAD 提交哈希")
	}
	if actual != spec.commit {
		return domain.PlanResult{}, fmt.Errorf("vcpkg 提交校验失败: 期望 %s，实际 %s", spec.commit, actual)
	}
	reportLog(rep, "info", "已确认 vcpkg 提交哈希: "+actual)

	scriptName := "bootstrap-vcpkg.sh"
	if isWindows(goos) {
		scriptName = "bootstrap-vcpkg.bat"
	}
	scriptPath := filepath.Join(repoDir, scriptName)
	if !fileExists(scriptPath) {
		return domain.PlanResult{}, fmt.Errorf("vcpkg 仓库中未找到初始化脚本: %s", scriptPath)
	}
	if !isWindows(goos) {
		_ = os.Chmod(scriptPath, 0o755)
	}
	if err := ctx.Err(); err != nil {
		return domain.PlanResult{}, err
	}
	reportProgress(rep, 55, "正在运行 vcpkg bootstrap（可能需要下载工具二进制）")
	reportLog(rep, "info", fmt.Sprintf("运行 %s -disableMetrics", scriptPath))
	res, err = runBuildToolCommand(ctx, rt, scriptPath, []string{"-disableMetrics"}, repoDir, bootstrapTimeout)
	if err != nil || res.ExitCode != 0 {
		return domain.PlanResult{}, fmt.Errorf("vcpkg bootstrap 失败: %s", commandFailureDetail(res, err))
	}
	if err := ctx.Err(); err != nil {
		return domain.PlanResult{}, err
	}

	repoExe := firstExecutableInRoot(domain.ProviderVcpkg, goos, repoDir)
	if repoExe == "" {
		return domain.PlanResult{}, fmt.Errorf("vcpkg bootstrap 完成但未找到可执行文件（期望 %s）", spec.exePath)
	}
	if !isWindows(goos) {
		_ = os.Chmod(repoExe, 0o755)
	}

	reportProgress(rep, 85, "正在完成 vcpkg 安装")
	if _, statErr := os.Stat(spec.targetDir); statErr == nil {
		return domain.PlanResult{}, fmt.Errorf("目标版本目录已存在: %s", spec.targetDir)
	} else if !os.IsNotExist(statErr) {
		return domain.PlanResult{}, fmt.Errorf("检查目标目录失败: %w", statErr)
	}
	if err := os.Rename(repoDir, spec.targetDir); err != nil {
		return domain.PlanResult{}, fmt.Errorf("移动安装目录失败: %w", err)
	}
	installedExe := firstExecutableInRoot(domain.ProviderVcpkg, goos, spec.targetDir)
	if installedExe == "" {
		_ = fsutil.SafeRemoveAll(spec.targetDir)
		return domain.PlanResult{}, fmt.Errorf("安装校验失败：未找到 vcpkg 可执行文件（期望 %s）", spec.exePath)
	}
	if !isWindows(goos) {
		_ = os.Chmod(installedExe, 0o755)
	}

	reportProgress(rep, 100, fmt.Sprintf("vcpkg %s 安装完成", spec.version))
	return domain.PlanResult{
		Message: fmt.Sprintf("vcpkg %s 已安装到 %s", spec.version, spec.targetDir),
		Outputs: map[string]string{
			"version":        spec.version,
			"tag":            spec.tag,
			"commit":         spec.commit,
			"path":           spec.targetDir,
			"executable":     installedExe,
			"installationId": spec.targetID,
		},
		ChangedPaths: []string{spec.targetDir},
	}, nil
}

// PlanUninstall plans removal of a Lambda-managed build tool version directory.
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
		// Re-check safety invariants at apply time.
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
		"卸载不会自动清理 PATH、HOME 等环境变量或用户配置，请按需手动调整。",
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

// cmakeAssetName maps a Go OS/architecture pair to the official CMake release
// asset for that platform.
func cmakeAssetName(goos, goarch, version string) (string, error) {
	osName := normalizeGOOS(goos)
	arch := normalizeGOARCH(goarch)
	var suffix string
	switch osName {
	case "windows":
		switch arch {
		case "amd64":
			suffix = "windows-x86_64.zip"
		case "arm64":
			suffix = "windows-arm64.zip"
		case "386":
			suffix = "windows-i386.zip"
		default:
			return "", fmt.Errorf("不支持的处理器架构: %s", goarch)
		}
	case "linux":
		switch arch {
		case "amd64":
			suffix = "linux-x86_64.tar.gz"
		case "arm64":
			suffix = "linux-aarch64.tar.gz"
		default:
			return "", fmt.Errorf("不支持的处理器架构: %s", goarch)
		}
	case "darwin":
		if arch != "amd64" && arch != "arm64" {
			return "", fmt.Errorf("不支持的处理器架构: %s", goarch)
		}
		suffix = "macos-universal.tar.gz"
	default:
		return "", fmt.Errorf("不支持的操作系统: %s", goos)
	}
	return fmt.Sprintf("cmake-%s-%s", version, suffix), nil
}

func normalizeGOARCH(arch string) string {
	switch strings.ToLower(strings.TrimSpace(arch)) {
	case "x86_64", "x64", "amd64":
		return "amd64"
	case "aarch64", "arm64":
		return "arm64"
	case "x86", "i386", "i686", "386":
		return "386"
	default:
		return strings.ToLower(strings.TrimSpace(arch))
	}
}
