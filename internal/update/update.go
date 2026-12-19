// Package update implements desktop application self-updates: checking the
// latest GitHub release, planning a verified download and binary replacement,
// and relaunching the updated executable.
package update

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/jeanhua/lambda/internal/domain"
	"github.com/jeanhua/lambda/internal/fetch"
	"github.com/jeanhua/lambda/internal/fsutil"
	"github.com/jeanhua/lambda/internal/planner"
)

const (
	// DefaultAPIURL is the GitHub Releases API endpoint for the app repository.
	DefaultAPIURL = "https://api.github.com/repos/jeanhua/lambda/releases/latest"

	operationAppUpdate  = "app.update"
	checksumAssetName   = "SHA256SUMS"
	maxReleaseJSONBytes = 2 << 20
	maxChecksumBytes    = 1 << 20
)

// Options configures an Updater. Zero values select production defaults;
// tests inject the API endpoint, platform, clock, paths and launcher.
type Options struct {
	CurrentVersion string
	BinaryPath     string
	Args           []string
	GOOS           string
	GOARCH         string
	Client         *http.Client
	DownloadsDir   string
	APIURL         string
	Now            func() time.Time
}

type pendingUpdate struct {
	info        domain.AppUpdateInfo
	assetName   string
	assetURL    string
	assetSize   int64
	checksumURL string
}

// Update checks for and applies desktop application updates.
type Update struct {
	currentVersion string
	dev            bool
	goos           string
	goarch         string
	client         *http.Client
	downloadsDir   string
	apiURL         string
	now            func() time.Time
	binaryPath     string
	args           []string
	launch         func(path string, args []string) error

	mu      sync.Mutex
	last    domain.AppUpdateInfo
	pending *pendingUpdate
}

// New creates an Updater. It performs no network or filesystem mutation.
func New(opts Options) *Update {
	goos := strings.TrimSpace(opts.GOOS)
	if goos == "" {
		goos = runtime.GOOS
	}
	goarch := strings.TrimSpace(opts.GOARCH)
	if goarch == "" {
		goarch = runtime.GOARCH
	}
	client := opts.Client
	if client == nil {
		client = http.DefaultClient
	}
	downloadsDir := strings.TrimSpace(opts.DownloadsDir)
	if downloadsDir == "" {
		downloadsDir = filepath.Join(os.TempDir(), "lambda-updates")
	}
	apiURL := strings.TrimSpace(opts.APIURL)
	if apiURL == "" {
		apiURL = DefaultAPIURL
	}
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	binaryPath := strings.TrimSpace(opts.BinaryPath)
	if binaryPath == "" {
		if exe, err := os.Executable(); err == nil {
			binaryPath = resolveBinaryPath(exe)
		}
	} else {
		binaryPath = resolveBinaryPath(binaryPath)
	}
	current := strings.TrimSpace(opts.CurrentVersion)
	if current == "" {
		current = "dev"
	}
	_, validVersion := parseVersion(current)
	dev := !validVersion || strings.EqualFold(current, "dev")

	u := &Update{
		currentVersion: current,
		dev:            dev,
		goos:           goos,
		goarch:         goarch,
		client:         client,
		downloadsDir:   downloadsDir,
		apiURL:         apiURL,
		now:            now,
		binaryPath:     binaryPath,
		args:           append([]string{}, opts.Args...),
	}
	u.last = domain.AppUpdateInfo{CurrentVersion: current, DevBuild: dev}
	return u
}

func resolveBinaryPath(path string) string {
	if resolved, err := filepath.EvalSymlinks(path); err == nil && resolved != "" {
		return resolved
	}
	if abs, err := filepath.Abs(path); err == nil {
		return abs
	}
	return path
}

func (u *Update) binaryName() string {
	if u.goos == "windows" {
		return "lambda-gui.exe"
	}
	return "lambda-gui"
}

type githubAsset struct {
	Name               string `json:"name"`
	BrowserDownloadURL string `json:"browser_download_url"`
	Size               int64  `json:"size"`
}

type githubRelease struct {
	TagName     string        `json:"tag_name"`
	Name        string        `json:"name"`
	Body        string        `json:"body"`
	HTMLURL     string        `json:"html_url"`
	PublishedAt time.Time     `json:"published_at"`
	Draft       bool          `json:"draft"`
	Prerelease  bool          `json:"prerelease"`
	Assets      []githubAsset `json:"assets"`
}

// Last returns the most recent check result (or the initial empty state).
func (u *Update) Last() domain.AppUpdateInfo {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.last
}

// Check queries GitHub Releases for the latest stable version. It never
// downloads or writes anything.
func (u *Update) Check(ctx context.Context) (domain.AppUpdateInfo, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	now := u.now()
	u.mu.Lock()
	if u.dev {
		info := domain.AppUpdateInfo{
			CurrentVersion: u.currentVersion,
			DevBuild:       true,
			CheckedAt:      &now,
		}
		u.last = info
		u.pending = nil
		u.mu.Unlock()
		return info, nil
	}
	u.mu.Unlock()

	var rel githubRelease
	if err := fetch.GetJSON(ctx, u.client, u.apiURL, maxReleaseJSONBytes, &rel); err != nil {
		return domain.AppUpdateInfo{}, fmt.Errorf("获取最新版本信息失败: %w", err)
	}
	if rel.Draft || rel.Prerelease {
		return domain.AppUpdateInfo{}, fmt.Errorf("最新发布不是正式版本")
	}
	latest := normalizeVersion(rel.TagName)
	if latest == "" {
		return domain.AppUpdateInfo{}, fmt.Errorf("发布信息缺少版本号")
	}
	if _, ok := parseVersion(latest); !ok {
		return domain.AppUpdateInfo{}, fmt.Errorf("发布版本号格式无效: %s", rel.TagName)
	}

	info := domain.AppUpdateInfo{
		CurrentVersion:  u.currentVersion,
		LatestVersion:   latest,
		UpdateAvailable: compareVersions(latest, u.currentVersion) > 0,
		ReleaseNotes:    strings.TrimSpace(rel.Body),
		ReleaseURL:      strings.TrimSpace(rel.HTMLURL),
		CheckedAt:       &now,
	}
	if !rel.PublishedAt.IsZero() {
		published := rel.PublishedAt
		info.PublishedAt = &published
	}

	var pending *pendingUpdate
	if info.UpdateAvailable {
		if asset, found := selectAsset(rel.Assets, u.goos, u.goarch, latest); found {
			info.AssetName = asset.Name
			info.AssetSize = asset.Size
			pending = &pendingUpdate{
				assetName: asset.Name,
				assetURL:  strings.TrimSpace(asset.BrowserDownloadURL),
				assetSize: asset.Size,
			}
			if sum, ok := selectChecksumAsset(rel.Assets); ok {
				pending.checksumURL = strings.TrimSpace(sum.BrowserDownloadURL)
			}
			pending.info = info
		}
	}

	u.mu.Lock()
	u.last = info
	u.pending = pending
	u.mu.Unlock()
	return info, nil
}

func selectAsset(assets []githubAsset, goos, goarch, version string) (githubAsset, bool) {
	expected := fmt.Sprintf("lambda-gui-%s-%s-%s%s", version, goos, goarch, archiveExtFor(goos))
	for _, asset := range assets {
		if strings.EqualFold(asset.Name, expected) && strings.TrimSpace(asset.BrowserDownloadURL) != "" {
			return asset, true
		}
	}
	// Fallback for releases whose asset version differs slightly from the tag.
	suffix := fmt.Sprintf("-%s-%s%s", goos, goarch, archiveExtFor(goos))
	for _, asset := range assets {
		lower := strings.ToLower(asset.Name)
		if strings.HasPrefix(lower, "lambda-gui-") &&
			strings.HasSuffix(lower, strings.ToLower(suffix)) &&
			strings.TrimSpace(asset.BrowserDownloadURL) != "" {
			return asset, true
		}
	}
	return githubAsset{}, false
}

func archiveExtFor(goos string) string {
	if goos == "windows" {
		return ".zip"
	}
	return ".tar.gz"
}

func selectChecksumAsset(assets []githubAsset) (githubAsset, bool) {
	for _, asset := range assets {
		if strings.EqualFold(strings.TrimSpace(asset.Name), checksumAssetName) &&
			strings.TrimSpace(asset.BrowserDownloadURL) != "" {
			return asset, true
		}
	}
	return githubAsset{}, false
}

// parseChecksums parses GNU-style sha256sum output into a map keyed by the
// lowercased base filename.
func parseChecksums(data []byte) map[string]string {
	out := map[string]string{}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		sum := strings.ToLower(fields[0])
		if len(sum) != 64 || !isHex(sum) {
			continue
		}
		name := strings.TrimSpace(line[len(fields[0]):])
		name = strings.TrimPrefix(name, "*")
		name = strings.TrimPrefix(name, "./")
		name = filepath.Base(strings.TrimSpace(name))
		if name == "" || name == "." {
			continue
		}
		out[strings.ToLower(name)] = sum
	}
	return out
}

func isHex(s string) bool {
	for _, r := range s {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') {
			return false
		}
	}
	return true
}

// PlanApply builds an executable plan replacing the running binary with the
// update found by the last Check. It performs no network or disk writes.
func (u *Update) PlanApply() (*planner.Plan, error) {
	u.mu.Lock()
	info := u.last
	pending := u.pending
	binaryPath := u.binaryPath
	u.mu.Unlock()

	if info.DevBuild {
		return nil, fmt.Errorf("当前为开发版本，不支持自动更新")
	}
	if info.CheckedAt == nil {
		return nil, fmt.Errorf("尚未检查更新，请先检查更新")
	}
	if !info.UpdateAvailable {
		return nil, fmt.Errorf("当前已是最新版本")
	}
	if pending == nil || pending.assetURL == "" || pending.assetName == "" {
		return nil, fmt.Errorf("当前平台暂无自动更新包，请前往发布页手动下载")
	}
	if pending.checksumURL == "" {
		return nil, fmt.Errorf("发布缺少校验文件 %s，无法自动更新", checksumAssetName)
	}
	if binaryPath == "" {
		return nil, fmt.Errorf("无法确定应用可执行文件路径")
	}

	p := *pending
	currentDisplay := displayVersion(u.currentVersion)
	latestDisplay := displayVersion(info.LatestVersion)
	sizeNote := ""
	if p.assetSize > 0 {
		sizeNote = fmt.Sprintf("（%s）", formatSize(p.assetSize))
	}
	plan := planner.New(domain.Plan{
		Operation:              operationAppUpdate,
		Title:                  fmt.Sprintf("更新 Lambda 到 %s", latestDisplay),
		Summary:                fmt.Sprintf("将 Lambda 从 %s 更新到 %s，下载并校验后自动替换并重启。", currentDisplay, latestDisplay),
		EstimatedDownloadBytes: p.assetSize,
		RequiresRestart:        true,
		Steps: []domain.PlanStep{
			planner.Step("下载更新包", "download", p.assetName, "low", "下载应用更新包"+sizeNote+"，支持系统代理与 GitHub 镜像加速。"),
			planner.Step("校验文件完整性", "verify", checksumAssetName, "low", "使用发布附带的 SHA-256 校验值验证更新包。"),
			planner.Step("替换应用文件", "replace", binaryPath, "medium", "备份当前程序并将新版本写入原路径，失败时自动回滚。"),
			planner.Step("重启应用", "restart", "", "low", "替换完成后启动新版本并关闭当前窗口。"),
		},
	}, func(ctx context.Context, rep planner.Reporter) (domain.PlanResult, error) {
		return u.apply(ctx, rep, p, binaryPath)
	})
	return plan, nil
}

func (u *Update) apply(ctx context.Context, rep planner.Reporter, p pendingUpdate, binaryPath string) (domain.PlanResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return domain.PlanResult{}, err
	}
	if err := os.MkdirAll(u.downloadsDir, 0o755); err != nil {
		return domain.PlanResult{}, fmt.Errorf("创建更新缓存目录失败: %w", err)
	}

	rep.Progress(2, "正在获取校验信息...")
	checksumData, err := fetch.GetBytes(ctx, u.client, p.checksumURL, maxChecksumBytes)
	if err != nil {
		return domain.PlanResult{}, fmt.Errorf("下载校验文件失败: %w", err)
	}
	sums := parseChecksums(checksumData)
	expected := sums[strings.ToLower(filepath.Base(p.assetName))]
	if expected == "" {
		return domain.PlanResult{}, fmt.Errorf("校验文件中未找到 %s", p.assetName)
	}

	archivePath := filepath.Join(u.downloadsDir, filepath.Base(p.assetName))
	rep.Log("info", "下载更新包: "+p.assetURL)
	lastPct := -1
	progress := func(done, total int64) {
		if total <= 0 {
			total = p.assetSize
		}
		pct := 5
		if total > 0 {
			pct = 5 + int(math.Round(55*float64(done)/float64(total)))
		}
		if pct > 60 {
			pct = 60
		}
		if pct == lastPct {
			return
		}
		lastPct = pct
		text := formatSize(done)
		if total > 0 {
			text += " / " + formatSize(total)
		}
		rep.Progress(pct, fmt.Sprintf("正在下载更新包 %d%%（%s）", pct, text))
	}
	if err := fetch.DownloadFile(ctx, u.client, p.assetURL, archivePath, fetch.DownloadOptions{
		ExpectedSHA256: expected,
		ExpectedSize:   p.assetSize,
		Progress:       progress,
	}); err != nil {
		return domain.PlanResult{}, fmt.Errorf("下载更新包失败: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return domain.PlanResult{}, err
	}

	rep.Progress(62, "正在解压更新包...")
	extractDir, err := os.MkdirTemp(u.downloadsDir, "extract-")
	if err != nil {
		return domain.PlanResult{}, fmt.Errorf("创建解压目录失败: %w", err)
	}
	defer func() { _ = os.RemoveAll(extractDir) }()
	extractPct := -1
	if err := fetch.ExtractArchive(ctx, archivePath, extractDir, 0, func(done, total int64) {
		pct := 64
		if total > 0 {
			pct = 62 + int(16*done/total)
		}
		if pct > 78 {
			pct = 78
		}
		if pct == extractPct {
			return
		}
		extractPct = pct
		rep.Progress(pct, "正在解压更新包...")
	}); err != nil {
		return domain.PlanResult{}, fmt.Errorf("解压更新包失败: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return domain.PlanResult{}, err
	}

	newBinary, err := findExtractedBinary(extractDir, u.binaryName())
	if err != nil {
		return domain.PlanResult{}, err
	}
	rep.Progress(82, "正在替换应用文件...")
	if err := replaceExecutable(binaryPath, newBinary); err != nil {
		return domain.PlanResult{}, err
	}
	_ = os.Remove(archivePath)
	rep.Progress(96, "更新已就绪，正在重启应用...")
	rep.Log("info", fmt.Sprintf("更新 %s 已就绪: %s", displayVersion(p.info.LatestVersion), binaryPath))
	return domain.PlanResult{
		Message:      fmt.Sprintf("已更新到 %s，应用即将重启", displayVersion(p.info.LatestVersion)),
		Outputs:      map[string]string{"version": p.info.LatestVersion, "binary": binaryPath},
		ChangedPaths: []string{binaryPath},
	}, nil
}

func findExtractedBinary(root, name string) (string, error) {
	direct := filepath.Join(root, name)
	if info, err := os.Stat(direct); err == nil && info.Mode().IsRegular() && info.Size() > 0 {
		return direct, nil
	}
	var found string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if d == nil || d.IsDir() {
			return nil
		}
		if !strings.EqualFold(d.Name(), name) {
			return nil
		}
		info, err := d.Info()
		if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 {
			return nil
		}
		found = path
		return fs.SkipAll
	})
	if err != nil {
		return "", fmt.Errorf("读取更新包内容失败: %w", err)
	}
	if found == "" {
		return "", fmt.Errorf("更新包中未找到可执行文件 %s", name)
	}
	return found, nil
}

func replaceExecutable(target, source string) error {
	dir := filepath.Dir(target)
	base := filepath.Base(target)
	staged := filepath.Join(dir, "."+base+".new-"+randomSuffix(4))
	if err := fsutil.CopyFile(source, staged, 0o755); err != nil {
		_ = os.Remove(staged)
		return fmt.Errorf("写入更新文件失败（请检查对 %s 的写入权限）: %w", dir, err)
	}
	cleanupStaged := true
	defer func() {
		if cleanupStaged {
			_ = os.Remove(staged)
		}
	}()

	backup := target + ".old"
	_ = os.Remove(backup)
	backupCreated := false
	if _, err := os.Stat(target); err == nil {
		if err := os.Rename(target, backup); err != nil {
			return fmt.Errorf("备份当前程序失败: %w", err)
		}
		backupCreated = true
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("检查当前程序失败: %w", err)
	}
	if err := os.Rename(staged, target); err != nil {
		if backupCreated {
			_ = os.Rename(backup, target)
		}
		return fmt.Errorf("替换应用文件失败: %w", err)
	}
	cleanupStaged = false
	if backupCreated {
		// On Windows the running executable keeps the old file locked until
		// exit; CleanupOld removes it after the new version starts.
		_ = os.Remove(backup)
	}
	return nil
}

// CleanupOld removes the backup left by a previous self-update. Call once at
// startup after a restart; errors are ignored.
func (u *Update) CleanupOld() {
	if u.binaryPath == "" {
		return
	}
	_ = os.Remove(u.binaryPath + ".old")
	pattern := filepath.Join(filepath.Dir(u.binaryPath), "."+filepath.Base(u.binaryPath)+".new-*")
	if matches, err := filepath.Glob(pattern); err == nil {
		for _, match := range matches {
			_ = os.Remove(match)
		}
	}
}

// Relaunch starts a fresh instance of the (possibly updated) binary.
func (u *Update) Relaunch() error {
	if u.binaryPath == "" {
		return fmt.Errorf("未找到应用可执行文件")
	}
	args := append([]string{}, u.args...)
	if u.launch != nil {
		return u.launch(u.binaryPath, args)
	}
	cmd := exec.Command(u.binaryPath, args...)
	cmd.Stdin = nil
	cmd.Stdout = nil
	cmd.Stderr = nil
	detachProcess(cmd)
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("启动新版本失败: %w", err)
	}
	go func() { _ = cmd.Wait() }()
	return nil
}

func randomSuffix(nBytes int) string {
	b := make([]byte, nBytes)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func formatSize(n int64) string {
	if n < 1024 {
		return fmt.Sprintf("%d B", n)
	}
	value := float64(n)
	for _, unit := range []string{"KB", "MB", "GB"} {
		value /= 1024
		if value < 1024 {
			return fmt.Sprintf("%.1f %s", value, unit)
		}
	}
	return fmt.Sprintf("%.1f TB", value/1024)
}
