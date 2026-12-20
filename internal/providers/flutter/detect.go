package flutter

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
)

const maxScanChildren = 40

type flutterCandidate struct {
	root   string
	exe    string
	source string
}

// Detect performs a read-only scan for Flutter SDK installations, the bundled
// Dart SDK/pub, and common environment issues. It never executes flutter (the
// launcher may create lock files or download artifacts on first run).
func (p *Provider) Detect(ctx context.Context, rt *core.Runtime) (domain.Detection, error) {
	det := domain.Detection{
		Provider:      providerID,
		Installations: []domain.Installation{},
		Tools:         []domain.Tool{},
		Details:       map[string]string{},
	}
	if rt == nil {
		det.Error = "缺少运行时"
		return det, nil
	}
	det.ScannedAt = rt.NowTime()
	if err := ctx.Err(); err != nil {
		return det, err
	}
	goos := effectiveGOOS(rt)

	pathExe := ""
	pathRoot := ""
	if found := lookPathTool(rt, "flutter"); found != "" {
		pathExe = resolveCanonicalPath(found)
		pathRoot = rootFromFlutterExecutable(pathExe)
	}
	flutterRoot := strings.TrimSpace(rt.Getenv("FLUTTER_ROOT"))

	candidates, issues := collectFlutterCandidates(rt, goos, pathExe, pathRoot)
	det.Issues = append(det.Issues, issues...)

	seen := make(map[string]bool, len(candidates))
	installations := make([]domain.Installation, 0, len(candidates))
	for _, cand := range candidates {
		if err := ctx.Err(); err != nil {
			return det, err
		}
		root := resolveCanonicalPath(cand.root)
		if root == "" {
			continue
		}
		key := core.CanonicalPath(root)
		if seen[key] {
			continue
		}
		wrapper := cleanAbs(cand.exe)
		if wrapper == "" {
			wrapper = findFlutterExecutable(root, goos)
		}
		if wrapper == "" || !isRegularFile(wrapper) {
			wrapper = findFlutterExecutable(root, goos)
		}
		if wrapper == "" || !isRegularFile(wrapper) {
			continue
		}
		seen[key] = true

		info, versionOK := readFlutterVersion(root)
		version := info.Version
		rawVersion := info.RawVersion
		var notes []string
		if !versionOK || version == "" {
			version = unknownVersion
			rawVersion = ""
			notes = append(notes, "无法从 SDK 文件读取版本号；可运行 flutter --version 检查安装是否完整。")
		}
		managed := isManagedFlutter(rt, root)
		details := map[string]string{}
		if info.DartVersion != "" {
			details["dartSdkVersion"] = info.DartVersion
		}
		if info.Channel != "" {
			details["channel"] = info.Channel
		}
		dartExe := findDartExecutable(root, goos)
		if dartExe == "" {
			notes = append(notes, "未在 SDK 中找到内置 Dart SDK（bin/cache/dart-sdk）；安装可能不完整，或首次运行 flutter 时需要下载。")
		}
		if len(details) == 0 {
			details = nil
		}
		installations = append(installations, domain.Installation{
			ID:         core.InstallationID(providerID, key),
			Provider:   providerID,
			Name:       displayName(version),
			Version:    version,
			RawVersion: rawVersion,
			Path:       root,
			Executable: cleanAbs(wrapper),
			Source:     cand.source,
			Managed:    managed,
			Activation: flutterActivation(root),
			Details:    details,
			Notes:      notes,
		})
	}

	pathKey := ""
	if pathRoot != "" {
		pathKey = core.CanonicalPath(resolveCanonicalPath(pathRoot))
	}
	var activeInst *domain.Installation
	for i := range installations {
		if pathKey != "" && canonicalKey(installations[i].Path) == pathKey {
			installations[i].Active = true
		}
	}
	sortFlutterInstallations(installations)

	flutterRootValid := false
	flutterRootKey := ""
	if flutterRoot != "" {
		rootResolved := resolveCanonicalPath(flutterRoot)
		if strings.EqualFold(filepath.Base(rootResolved), "bin") && isFlutterRoot(filepath.Dir(rootResolved), goos) {
			rootResolved = filepath.Dir(rootResolved)
		}
		flutterRootKey = core.CanonicalPath(rootResolved)
		for i := range installations {
			if canonicalKey(installations[i].Path) == flutterRootKey {
				flutterRootValid = true
			}
			if installations[i].Active && activeInst == nil {
				activeInst = &installations[i]
			}
		}
		if !flutterRootValid && isFlutterRoot(rootResolved, goos) {
			flutterRootValid = true
		}
	} else {
		for i := range installations {
			if installations[i].Active {
				activeInst = &installations[i]
				break
			}
		}
	}
	if flutterRoot != "" && !flutterRootValid {
		det.Issues = append(det.Issues, fmt.Sprintf("FLUTTER_ROOT 指向的目录无效或缺少 Flutter 可执行文件：%s", flutterRoot))
	}
	if flutterRoot != "" && flutterRootValid && pathRoot != "" && pathKey != flutterRootKey {
		det.Issues = append(det.Issues, fmt.Sprintf("PATH 中的 Flutter 指向 %s，与 FLUTTER_ROOT（%s）不一致", pathRoot, flutterRoot))
	}

	det.Found = len(installations) > 0
	det.Installations = installations
	det.Details["detected"] = strconv.Itoa(len(installations))
	if pathExe != "" {
		det.Details["pathFlutter"] = pathExe
		if pathRoot != "" {
			det.Details["pathFlutterRoot"] = pathRoot
		}
	}
	if flutterRoot != "" {
		det.Details["flutterRoot"] = flutterRoot
		det.Details["flutterRootValid"] = strconv.FormatBool(flutterRootValid)
	}
	if activeInst != nil {
		det.ActiveID = activeInst.ID
		det.Details["activeVersion"] = activeInst.Version
	}
	if cache := pubCacheDir(rt); cache != "" {
		det.Details["pubCache"] = cache
	}

	baseRoot := ""
	if activeInst != nil {
		baseRoot = activeInst.Path
	} else if sel, ok := rt.Selected(providerID); ok {
		baseRoot = strings.TrimSpace(sel.Path)
	}
	tools := detectFlutterTools(rt, goos, baseRoot)
	det.Tools = tools
	for _, tool := range tools {
		switch tool.ID {
		case "dart":
			det.Details["dartPath"] = tool.Path
			if tool.Version != "" {
				det.Details["dartVersion"] = tool.Version
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return det, err
	}
	return det, nil
}

func sortFlutterInstallations(installs []domain.Installation) {
	sort.SliceStable(installs, func(i, j int) bool {
		if installs[i].Active != installs[j].Active {
			return installs[i].Active
		}
		if installs[i].Managed != installs[j].Managed {
			return installs[i].Managed
		}
		if c := CompareVersions(installs[i].Version, installs[j].Version); c != 0 {
			return c > 0
		}
		return installs[i].Path < installs[j].Path
	})
}

func collectFlutterCandidates(rt *core.Runtime, goos, pathExe, pathRoot string) ([]flutterCandidate, []string) {
	home := strings.TrimSpace(rt.Paths.Home)
	var out []flutterCandidate
	var issues []string
	seen := map[string]bool{}
	add := func(root, exe, source string) {
		root = cleanAbs(root)
		if root == "" {
			return
		}
		if exe == "" {
			exe = findFlutterExecutable(root, goos)
		}
		if exe == "" || !isRegularFile(exe) {
			return
		}
		key := core.CanonicalPath(root)
		if seen[key] {
			return
		}
		seen[key] = true
		out = append(out, flutterCandidate{root: root, exe: exe, source: source})
	}
	addRoot := func(root, source string) {
		if root = cleanAbs(root); root == "" {
			return
		}
		if isFlutterRoot(root, goos) {
			add(root, "", source)
		}
	}
	addChildren := func(parent, source string) {
		parent = cleanAbs(parent)
		if parent == "" {
			return
		}
		entries, err := os.ReadDir(parent)
		if err != nil {
			return
		}
		count := 0
		for _, entry := range entries {
			if !entry.IsDir() || strings.HasPrefix(entry.Name(), ".") {
				continue
			}
			if count >= maxScanChildren {
				break
			}
			count++
			addRoot(filepath.Join(parent, entry.Name()), source)
		}
	}

	// 1. Lambda-managed installations.
	managed := managedRoot(rt)
	if entries, err := os.ReadDir(managed); err != nil {
		if !os.IsNotExist(err) && strings.TrimSpace(managed) != "" {
			issues = append(issues, fmt.Sprintf("读取 Flutter 托管目录 %s 失败: %v", managed, err))
		}
	} else {
		count := 0
		for _, entry := range entries {
			if !entry.IsDir() || strings.HasPrefix(entry.Name(), ".") {
				continue
			}
			if count >= maxScanChildren*2 {
				break
			}
			count++
			addRoot(filepath.Join(managed, entry.Name()), sourceManaged)
		}
	}

	// 2. Flutter currently on PATH.
	if pathExe != "" && isRegularFile(pathExe) {
		add(pathRoot, pathExe, sourcePath)
	}

	// 3. FLUTTER_ROOT environment variable.
	if root := strings.TrimSpace(rt.Getenv("FLUTTER_ROOT")); root != "" {
		cleaned := cleanAbs(root)
		if isFlutterRoot(cleaned, goos) {
			add(cleaned, "", sourceFlutterRoot)
		} else if strings.EqualFold(filepath.Base(cleaned), "bin") && isFlutterRoot(filepath.Dir(cleaned), goos) {
			add(filepath.Dir(cleaned), "", sourceFlutterRoot)
		}
	}

	// 4. Manually configured detection directories.
	for _, raw := range rt.ScanDirs(providerID) {
		for _, dir := range expandCustomScanDirs(raw, goos) {
			addRoot(dir, sourceCustom)
		}
	}

	// 5. Common locations and version managers (FVM, snap, Homebrew, ...).
	if home != "" {
		for _, dir := range []string{
			filepath.Join(home, "flutter"),
			filepath.Join(home, "development", "flutter"),
			filepath.Join(home, "src", "flutter"),
		} {
			addRoot(dir, sourceSystem)
		}
		for _, parent := range []string{
			filepath.Join(home, "fvm", "versions"),
			filepath.Join(home, ".fvm", "versions"),
		} {
			addChildren(parent, sourceSystem)
		}
		addRoot(filepath.Join(home, "fvm", "default"), sourceSystem)
	}
	switch goos {
	case "windows":
		localAppData := strings.TrimSpace(rt.Getenv("LOCALAPPDATA"))
		if localAppData == "" {
			localAppData = strings.TrimSpace(rt.Getenv("LocalAppData"))
		}
		if localAppData == "" && home != "" {
			localAppData = filepath.Join(home, "AppData", "Local")
		}
		if localAppData != "" {
			addRoot(filepath.Join(localAppData, "flutter"), sourceSystem)
		}
		for _, dir := range []string{`C:\src\flutter`, `C:\flutter`, `C:\tools\flutter`} {
			addRoot(dir, sourceSystem)
		}
	case "linux":
		for _, dir := range []string{
			"/opt/flutter",
			"/usr/local/flutter",
			"/usr/lib/flutter",
			"/snap/flutter/common/flutter",
		} {
			addRoot(dir, sourceSystem)
		}
	case "darwin":
		for _, dir := range []string{
			"/opt/flutter",
			"/usr/local/flutter",
			"/opt/homebrew/Caskroom/flutter",
		} {
			addRoot(dir, sourceSystem)
		}
		addChildren("/opt/homebrew/Caskroom/flutter", sourceSystem)
	}
	return out, issues
}

// expandCustomScanDirs expands a manually configured directory into candidate
// Flutter roots. It accepts an SDK root, its bin directory, or a directory
// containing SDK roots one level below it.
func expandCustomScanDirs(raw, goos string) []string {
	dir := cleanAbs(raw)
	if dir == "" {
		return nil
	}
	var out []string
	added := map[string]bool{}
	add := func(p string) {
		p = cleanAbs(p)
		if p == "" {
			return
		}
		key := core.CanonicalPath(p)
		if added[key] {
			return
		}
		added[key] = true
		out = append(out, p)
	}
	if isFlutterRoot(dir, goos) {
		add(dir)
	}
	if strings.EqualFold(filepath.Base(dir), "bin") {
		parent := filepath.Dir(dir)
		if isFlutterRoot(parent, goos) {
			add(parent)
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return out
	}
	count := 0
	for _, entry := range entries {
		if !entry.IsDir() || strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		if count >= maxScanChildren {
			break
		}
		count++
		child := filepath.Join(dir, entry.Name())
		if isFlutterRoot(child, goos) {
			add(child)
		}
	}
	return out
}

func detectFlutterTools(rt *core.Runtime, goos, baseRoot string) []domain.Tool {
	if rt == nil {
		return nil
	}
	dartPath := ""
	if strings.TrimSpace(baseRoot) != "" {
		if exe := findDartExecutable(baseRoot, goos); exe != "" {
			dartPath = cleanAbs(exe)
		}
	}
	if dartPath == "" {
		if found := lookPathTool(rt, "dart"); found != "" && isRegularFile(found) {
			dartPath = resolveCanonicalPath(found)
		}
	}
	if dartPath == "" {
		return nil
	}
	dartVersion := ""
	if root := strings.TrimSpace(baseRoot); root != "" {
		dartVersion = readDartSDKVersion(root)
	}
	if dartVersion == "" {
		if root := inferFlutterRootFromDart(dartPath, goos); root != "" {
			dartVersion = readDartSDKVersion(root)
		}
	}
	managed := false
	if rt != nil && strings.TrimSpace(dartPath) != "" {
		managed = core.IsWithin(rt.Paths.ManagedDir, dartPath)
	}
	tools := []domain.Tool{
		{
			ID:       "dart",
			Name:     "dart",
			Kind:     "runtime",
			Version:  dartVersion,
			Path:     dartPath,
			Provider: providerID,
			Managed:  managed,
		},
		{
			ID:       "pub",
			Name:     "pub",
			Kind:     "package-manager",
			Version:  dartVersion,
			Path:     dartPath,
			Provider: providerID,
			Managed:  managed,
		},
	}
	return tools
}

func inferFlutterRootFromDart(dartPath, goos string) string {
	cur := filepath.Dir(cleanAbs(dartPath))
	for i := 0; i < 6; i++ {
		if cur == "" || cur == filepath.Dir(cur) {
			break
		}
		if isFlutterRoot(cur, goos) {
			return cur
		}
		cur = filepath.Dir(cur)
	}
	return ""
}
