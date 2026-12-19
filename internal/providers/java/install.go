package java

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
	"github.com/jeanhua/lambda/internal/fetch"
	"github.com/jeanhua/lambda/internal/fsutil"
	"github.com/jeanhua/lambda/internal/planner"
)

// resolveInstallTarget maps user input ("", "lts", "latest", "21", "21.0",
// "jdk-21.0.5+11", ...) to a concrete release version string.
func (p *Provider) resolveInstallTarget(ctx context.Context, rt *core.Runtime, raw string) (string, error) {
	input := strings.TrimSpace(raw)
	if input == "" {
		return p.resolveDefaultTarget(ctx, rt, true)
	}
	norm := normalizeVersion(input)
	switch strings.ToLower(norm) {
	case "lts":
		return p.resolveDefaultTarget(ctx, rt, true)
	case "latest":
		return p.resolveDefaultTarget(ctx, rt, false)
	}
	if err := validateVersionString(norm); err != nil {
		return "", err
	}
	if prefixVersionRe.MatchString(norm) {
		names, err := p.fetchReleaseNames(ctx, rt)
		if err != nil {
			return "", err
		}
		for _, v := range names {
			if strings.HasPrefix(v, norm) {
				return v, nil
			}
		}
		// Not in the list: still allow the assets API to resolve it exactly.
		return norm, nil
	}
	return norm, nil
}

func (p *Provider) resolveDefaultTarget(ctx context.Context, rt *core.Runtime, wantLTS bool) (string, error) {
	names, err := p.fetchReleaseNames(ctx, rt)
	if err != nil {
		return "", err
	}
	if len(names) == 0 {
		return "", fmt.Errorf("Adoptium 未返回任何可用的 JDK 版本")
	}
	if wantLTS {
		for _, v := range names {
			if isLTSVersion(v) {
				return v, nil
			}
		}
	}
	return names[0], nil
}

// PlanInstall prepares an install plan for an Eclipse Temurin JDK.
func (p *Provider) PlanInstall(ctx context.Context, rt *core.Runtime, req domain.InstallRequest) (*planner.Plan, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	goos := goosOf(rt)
	target, err := p.resolveInstallTarget(ctx, rt, req.Version)
	if err != nil {
		return nil, err
	}
	if err := validateVersionString(target); err != nil {
		return nil, err
	}
	major, err := majorOf(target)
	if err != nil {
		return nil, fmt.Errorf("无法从版本号 %q 确定主版本号", target)
	}
	defaultRoot, err := managedRootDir(rt)
	if err != nil {
		return nil, err
	}
	root, customRoot, err := core.ResolveInstallRoot(rt, req.InstallRoot, defaultRoot)
	if err != nil {
		return nil, err
	}
	archiveDir, err := archiveCacheDir(rt)
	if err != nil {
		return nil, err
	}
	dirName := safeDirName(target)
	targetDir := filepath.Join(root, dirName)
	if _, err := os.Stat(targetDir); err == nil {
		return nil, fmt.Errorf("JDK 版本 %s 已安装在 %s，请先卸载后再安装", target, targetDir)
	} else if !os.IsNotExist(err) {
		return nil, fmt.Errorf("检查目标目录失败: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	releases, err := p.fetchAssets(ctx, rt, major)
	if err != nil {
		return nil, err
	}
	bin, ok := selectAdoptiumBinary(releases, target)
	if !ok {
		return nil, fmt.Errorf("Adoptium 未找到版本 %s 的 JDK 构建", target)
	}
	link := strings.TrimSpace(bin.Package.Link)
	checksum := strings.ToLower(strings.TrimSpace(bin.Package.Checksum))
	if link == "" || checksum == "" {
		return nil, fmt.Errorf("Adoptium 版本 %s 的 JDK 构建缺少下载地址或 SHA-256 校验值", target)
	}
	pkgSize := bin.Package.Size
	if pkgSize < 0 {
		pkgSize = 0
	}
	fileName := archiveFileName(bin.Package, link, target, goos)
	archivePath := filepath.Join(archiveDir, fileName)
	exePath := javaExecutableFor(goos, targetDir)

	warnings := []string{}
	if req.Activate {
		warnings = append(warnings, "激活会修改用户级 JAVA_HOME 与 PATH 环境变量，需要重新打开终端后生效。")
	}
	if customRoot {
		warnings = append(warnings, core.CustomInstallRootWarning(root))
	}
	steps := []domain.PlanStep{
		planner.Step("下载 JDK 归档", "download", link, "low", fmt.Sprintf("下载 %s 到缓存目录 %s", fileName, archivePath)),
		planner.Step("校验 SHA-256", "verify", archivePath, "medium", "核对 Adoptium 提供的 SHA-256 校验值，防止下载损坏或被篡改。"),
		planner.Step("解压 JDK 归档", "extract", targetDir, "low", fmt.Sprintf("解压到 %s 下的临时目录（去除顶层目录）", root)),
		planner.Step("安装到受管目录", "install", targetDir, "medium", fmt.Sprintf("将解压结果原子移动到 %s", targetDir)),
		planner.Step("验证 JDK 可执行文件", "verify", exePath, "low", "确认 bin/java 可执行文件存在。"),
	}
	estDownload := pkgSize
	estDisk := int64(0)
	if pkgSize > 0 {
		estDisk = pkgSize * 2
	}

	targetInst := &domain.Installation{
		ID:         core.InstallationID(providerID, core.CanonicalPath(targetDir)),
		Provider:   providerID,
		Name:       "Temurin JDK " + target,
		Version:    target,
		RawVersion: target,
		Path:       targetDir,
		Executable: exePath,
		Source:     sourceManaged,
		Managed:    !customRoot,
		Active:     false,
		Activation: activationFor(targetDir),
		Details: map[string]string{
			"downloadUrl": link,
			"sha256":      checksum,
		},
		Notes: []string{"安装完成后可在 Lambda 中激活该 JDK，将 JAVA_HOME 指向此目录并将其 bin 目录加入 PATH。"},
	}

	apply := func(ctx context.Context, rep planner.Reporter) (domain.PlanResult, error) {
		if rep == nil {
			rep = planner.NopReporter{}
		}
		if err := ctx.Err(); err != nil {
			return domain.PlanResult{}, err
		}
		if _, err := os.Stat(targetDir); err == nil {
			return domain.PlanResult{}, fmt.Errorf("目标目录已存在: %s，请先卸载已安装的 JDK", targetDir)
		} else if !os.IsNotExist(err) {
			return domain.PlanResult{}, fmt.Errorf("检查目标目录失败: %w", err)
		}
		if err := os.MkdirAll(filepath.Dir(archivePath), 0o755); err != nil {
			return domain.PlanResult{}, fmt.Errorf("创建下载缓存目录失败: %w", err)
		}
		lock := rt.DownloadLock(archivePath)
		lock.Lock()
		defer lock.Unlock()
		if err := ctx.Err(); err != nil {
			return domain.PlanResult{}, err
		}
		// Re-check after waiting for the lock to avoid racing a concurrent
		// installation of the same version.
		if _, err := os.Stat(targetDir); err == nil {
			return domain.PlanResult{}, fmt.Errorf("目标目录已存在: %s，请先卸载已安装的 JDK", targetDir)
		} else if !os.IsNotExist(err) {
			return domain.PlanResult{}, fmt.Errorf("检查目标目录失败: %w", err)
		}

		rep.Progress(0, "开始下载 Temurin JDK")
		lastDownloadPct := -2
		err := fetch.DownloadFile(ctx, rt.HTTP, link, archivePath, fetch.DownloadOptions{
			ExpectedSHA256: checksum,
			ExpectedSize:   pkgSize,
			Progress: func(done, total int64) {
				pct := -1
				if total > 0 {
					pct = int(done * 55 / total)
					if pct < 0 {
						pct = 0
					}
					if pct > 55 {
						pct = 55
					}
				}
				if pct != lastDownloadPct {
					lastDownloadPct = pct
					rep.Progress(pct, "正在下载 Temurin JDK")
				}
			},
		})
		if err != nil {
			if ctx.Err() != nil {
				return domain.PlanResult{}, ctx.Err()
			}
			return domain.PlanResult{}, fmt.Errorf("下载 JDK 失败: %w", err)
		}
		if err := ctx.Err(); err != nil {
			return domain.PlanResult{}, err
		}
		rep.Progress(55, "下载完成，正在解压 JDK")

		parent := filepath.Dir(targetDir)
		if err := os.MkdirAll(parent, 0o755); err != nil {
			return domain.PlanResult{}, fmt.Errorf("创建受管目录失败: %w", err)
		}
		staging, err := os.MkdirTemp(parent, ".java-staging-*")
		if err != nil {
			return domain.PlanResult{}, fmt.Errorf("创建临时解压目录失败: %w", err)
		}
		_ = os.Chmod(staging, 0o755)
		cleanupStaging := true
		defer func() {
			if cleanupStaging {
				_ = fsutil.SafeRemoveAll(staging)
			}
		}()

		lastExtractPct := -2
		extractProgress := func(done, total int64) {
			pct := -1
			if total > 0 {
				pct = 55 + int(done*35/total)
				if pct < 55 {
					pct = 55
				}
				if pct > 90 {
					pct = 90
				}
			}
			if pct != lastExtractPct {
				lastExtractPct = pct
				rep.Progress(pct, "正在解压 JDK")
			}
		}
		if err := fetch.ExtractArchive(ctx, archivePath, staging, 1, extractProgress); err != nil {
			if ctx.Err() != nil {
				return domain.PlanResult{}, ctx.Err()
			}
			return domain.PlanResult{}, fmt.Errorf("解压 JDK 归档失败: %w", err)
		}

		stagedExe := javaExecutableFor(goos, staging)
		if info, err := os.Stat(stagedExe); err != nil {
			if os.IsNotExist(err) {
				return domain.PlanResult{}, fmt.Errorf("解压后的 JDK 缺少可执行文件 %s，归档可能不是有效的 JDK 发行包", stagedExe)
			}
			return domain.PlanResult{}, fmt.Errorf("检查解压后的 JDK 失败: %w", err)
		} else if info.IsDir() {
			return domain.PlanResult{}, fmt.Errorf("解压后的 JDK 可执行文件无效（是目录）: %s", stagedExe)
		}
		if err := ctx.Err(); err != nil {
			return domain.PlanResult{}, err
		}
		if _, err := os.Stat(targetDir); err == nil {
			return domain.PlanResult{}, fmt.Errorf("目标目录已存在: %s，请先卸载已安装的 JDK", targetDir)
		} else if !os.IsNotExist(err) {
			return domain.PlanResult{}, fmt.Errorf("检查目标目录失败: %w", err)
		}
		rep.Progress(92, "正在安装 JDK 到受管目录")
		if err := os.Rename(staging, targetDir); err != nil {
			return domain.PlanResult{}, fmt.Errorf("移动 JDK 到受管目录失败: %w", err)
		}
		cleanupStaging = false

		finalExe := javaExecutableFor(goos, targetDir)
		if info, err := os.Stat(finalExe); err != nil || info.IsDir() {
			_ = fsutil.SafeRemoveAll(targetDir)
			if err != nil {
				return domain.PlanResult{}, fmt.Errorf("安装校验失败：未找到 %s（%v）", finalExe, err)
			}
			return domain.PlanResult{}, fmt.Errorf("安装校验失败：可执行文件无效 %s", finalExe)
		}
		rep.Progress(100, fmt.Sprintf("Temurin JDK %s 安装完成", target))
		return domain.PlanResult{
			Message: fmt.Sprintf("已安装 Temurin JDK %s", target),
			Outputs: map[string]string{
				"version":    target,
				"path":       targetDir,
				"javaHome":   targetDir,
				"executable": finalExe,
				"archive":    archivePath,
			},
			ChangedPaths: []string{targetDir},
		}, nil
	}

	plan := planner.New(domain.Plan{
		Provider:               providerID,
		Operation:              "install",
		Title:                  fmt.Sprintf("安装 Temurin JDK %s", target),
		Summary:                fmt.Sprintf("从 Eclipse Adoptium 下载 Temurin JDK %s 并安装到 %s", target, targetDir),
		Warnings:               warnings,
		Steps:                  steps,
		EstimatedDownloadBytes: estDownload,
		EstimatedDiskBytes:     estDisk,
		TargetDescription:      targetDir,
		CreatedAt:              rt.NowTime(),
	}, apply)
	plan.Target = targetInst
	plan.ActivateAfter = req.Activate
	if customRoot {
		plan.RegisterScanDir = root
	}
	return plan, nil
}

func adoptiumVersionEqual(a, b string) bool {
	na, nb := normalizeVersion(a), normalizeVersion(b)
	if na == "" || nb == "" {
		return false
	}
	return strings.EqualFold(na, nb)
}

// selectAdoptiumBinary finds the asset binary for target. Exact per-binary
// semver matches win; otherwise the first binary of the first release whose
// version_data.semver or release_name matches target is used.
func selectAdoptiumBinary(releases []adoptiumRelease, target string) (adoptiumBinary, bool) {
	want := normalizeVersion(target)
	wantReleaseName := "jdk-" + want
	for _, rel := range releases {
		releaseMatched := adoptiumVersionEqual(rel.VersionData.Semver, want) ||
			adoptiumVersionEqual(rel.ReleaseName, want) ||
			strings.EqualFold(strings.TrimSpace(rel.ReleaseName), wantReleaseName)
		for _, bin := range rel.Binaries {
			if adoptiumVersionEqual(bin.Version.Semver, want) {
				return bin, true
			}
		}
		if releaseMatched && len(rel.Binaries) > 0 {
			return rel.Binaries[0], true
		}
	}
	return adoptiumBinary{}, false
}

// archiveFileName picks the cached archive name from package.name or the URL
// basename, defaulting to .zip on Windows and .tar.gz elsewhere.
func archiveFileName(pkg adoptiumPackage, link, version, goos string) string {
	raw := strings.TrimSpace(pkg.Name)
	if sanitizeArchiveBase(raw) == "" {
		raw = ""
		if u, err := url.Parse(link); err == nil && (u.Host != "" || strings.HasPrefix(strings.TrimSpace(link), "/")) {
			raw = path.Base(u.Path)
			if unescaped, err := url.PathUnescape(raw); err == nil {
				raw = unescaped
			}
		}
	}
	base := sanitizeArchiveBase(raw)
	defaultExt := ".tar.gz"
	if strings.EqualFold(goos, "windows") {
		defaultExt = ".zip"
	}
	if base == "" {
		return "jdk-" + safeDirName(version) + defaultExt
	}
	lower := strings.ToLower(base)
	if strings.HasSuffix(lower, ".zip") || strings.HasSuffix(lower, ".tar.gz") ||
		strings.HasSuffix(lower, ".tgz") || strings.HasSuffix(lower, ".tar") {
		return base
	}
	return base + defaultExt
}

func sanitizeArchiveBase(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	raw = strings.ReplaceAll(raw, "\\", "/")
	base := path.Base(raw)
	if base == "" || base == "." || base == ".." || base == "/" {
		return ""
	}
	var b strings.Builder
	for _, r := range base {
		if isSafeFileRune(r) {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	out := strings.TrimSpace(b.String())
	if out == "" || out == "." || out == ".." || strings.Trim(out, ".") == "" {
		return ""
	}
	return out
}

// PlanUpgrade plans installing the latest LTS release for an installation.
func (p *Provider) PlanUpgrade(ctx context.Context, rt *core.Runtime, inst domain.Installation) (*planner.Plan, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	options, err := p.ListVersions(ctx, rt)
	if err != nil {
		return nil, err
	}
	if len(options) == 0 {
		return nil, fmt.Errorf("Adoptium 未返回任何可用的 JDK 版本")
	}
	latestLTS := ""
	for _, opt := range options {
		if opt.LTS {
			latestLTS = opt.Version
			break
		}
	}
	if latestLTS == "" {
		return nil, fmt.Errorf("Adoptium 未返回 LTS 版本的 JDK，无法执行升级")
	}
	current := normalizeVersion(inst.Version)
	if versionEquivalent(current, latestLTS) {
		return nil, fmt.Errorf("当前 JDK 已是最新 LTS 版本 %s，无需升级", latestLTS)
	}
	activate := inst.Active || inst.Selected
	plan, err := p.PlanInstall(ctx, rt, domain.InstallRequest{
		Provider: providerID,
		Version:  latestLTS,
		Activate: activate,
	})
	if err != nil {
		return nil, err
	}
	currentLabel := current
	if currentLabel == "" {
		currentLabel = "未知版本"
	}
	plan.Operation = "upgrade"
	plan.Title = fmt.Sprintf("升级 Temurin JDK 到 %s", latestLTS)
	plan.Summary = fmt.Sprintf("将当前 JDK %s 升级到最新 LTS 版本 %s，安装到 %s", currentLabel, latestLTS, plan.TargetDescription)
	plan.Warnings = append(plan.Warnings, fmt.Sprintf("旧版本（%s）不会被自动删除，升级完成后可手动卸载。", currentLabel))
	plan.Steps = append([]domain.PlanStep{
		planner.Step("确认升级目标", "check", latestLTS, "low", fmt.Sprintf("当前版本 %s，最新 LTS 版本 %s", currentLabel, latestLTS)),
	}, plan.Steps...)
	plan.ActivateAfter = activate
	return plan, nil
}
