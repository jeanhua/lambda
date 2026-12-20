package python

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
)

const (
	maxScanChildren   = 40
	toolProbeTimeout  = 6 * time.Second
	pipVersionPattern = `(?i)\bpip\s+([0-9][^\s]*)`
)

var pipVersionRe = regexp.MustCompile(pipVersionPattern)

type pythonCandidate struct {
	root   string
	exe    string
	source string
}

// Detect performs a read-only scan for Python installations, pip and
// related environment issues.
func (p *Provider) Detect(ctx context.Context, rt *core.Runtime) (domain.Detection, error) {
	det := domain.Detection{
		Provider:      providerID,
		Installations: []domain.Installation{},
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
	pathExe, pathRoot := resolvePathPython(rt, goos)
	pythonHome := strings.TrimSpace(rt.Getenv("PYTHONHOME"))

	candidates, issues := collectPythonCandidates(rt, goos, pathExe, pathRoot)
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
		exe := cleanAbs(cand.exe)
		if exe == "" {
			exe = findPythonExecutable(root, goos)
		}
		if exe == "" {
			continue
		}
		exe = resolveCanonicalPath(exe)
		if !isRegularFile(exe) {
			continue
		}
		seen[key] = true

		rawVersion, version, ok := probePython(ctx, rt, exe)
		if ctx.Err() != nil {
			return det, ctx.Err()
		}
		var notes []string
		if !ok {
			version = unknownVersion
			rawVersion = ""
			if v := NormalizeVersion(filepath.Base(root)); hasVersionShape(v) {
				version = v
				rawVersion = v
				notes = append(notes, "无法通过 python --version 获取版本号，版本来自目录名。")
			} else {
				notes = append(notes, "无法通过 python --version 获取版本号。")
			}
		}
		managed := isManagedPython(rt, root)
		name := displayName(version)
		if managed {
			name = "受管 " + name
		}
		installations = append(installations, domain.Installation{
			ID:         core.InstallationID(providerID, key),
			Provider:   providerID,
			Name:       name,
			Version:    version,
			RawVersion: rawVersion,
			Path:       root,
			Executable: exe,
			Source:     cand.source,
			Managed:    managed,
			Activation: pythonActivation(root, exe),
			Notes:      notes,
		})
	}

	pathKey := ""
	if pathRoot != "" {
		pathKey = core.CanonicalPath(resolveCanonicalPath(pathRoot))
	}
	var activeInst *domain.Installation
	for i := range installations {
		if pathKey != "" && core.CanonicalPath(installations[i].Path) == pathKey {
			installations[i].Active = true
		}
	}
	sortPythonInstallations(installations)

	pythonHomeKey := ""
	if pythonHome != "" {
		pythonHomeKey = core.CanonicalPath(resolveCanonicalPath(pythonHome))
	}
	pythonHomeValid := false
	for i := range installations {
		if installations[i].Active && activeInst == nil {
			activeInst = &installations[i]
		}
		if pythonHomeKey != "" && core.CanonicalPath(installations[i].Path) == pythonHomeKey {
			pythonHomeValid = true
		}
	}
	if pythonHome != "" && !pythonHomeValid {
		if exe := findPythonExecutable(resolveCanonicalPath(pythonHome), goos); exe != "" {
			pythonHomeValid = true
		}
	}

	if pythonHome != "" && !pythonHomeValid {
		det.Issues = append(det.Issues, fmt.Sprintf("PYTHONHOME 指向的目录无效或缺少 Python 可执行文件：%s", pythonHome))
	}
	if pythonHome != "" && pythonHomeValid && pathRoot != "" && !core.SamePath(pythonHome, pathRoot) &&
		core.CanonicalPath(resolveCanonicalPath(pythonHome)) != pathKey {
		det.Issues = append(det.Issues, fmt.Sprintf("PATH 中的 Python 指向 %s，与 PYTHONHOME（%s）不一致", pathRoot, pythonHome))
	}

	det.Found = len(installations) > 0
	det.Installations = installations
	det.Details["detected"] = strconv.Itoa(len(installations))
	if pathExe != "" {
		det.Details["pathPython"] = pathExe
		if pathRoot != "" {
			det.Details["pathPythonRoot"] = pathRoot
		}
	}
	if pythonHome != "" {
		det.Details["pythonHome"] = pythonHome
		det.Details["pythonHomeValid"] = formatBool(pythonHomeValid)
	}
	if activeInst != nil {
		det.ActiveID = activeInst.ID
		det.Details["activeVersion"] = activeInst.Version
	}
	det.Details["pipCache"] = pipCacheDir(rt)

	baseRoot := ""
	if activeInst != nil {
		baseRoot = activeInst.Path
	} else if sel, ok := rt.Selected(providerID); ok {
		baseRoot = strings.TrimSpace(sel.Path)
	}
	tools := detectPythonTools(ctx, rt, goos, baseRoot)
	det.Tools = tools
	if ctx.Err() != nil {
		return det, ctx.Err()
	}
	return det, nil
}

func formatBool(v bool) string {
	return strconv.FormatBool(v)
}

func resolveCanonicalPath(path string) string {
	path = cleanAbs(path)
	if path == "" {
		return ""
	}
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		return resolved
	}
	return path
}

func isManagedPython(rt *core.Runtime, root string) bool {
	if rt == nil || strings.TrimSpace(rt.Paths.ManagedDir) == "" {
		return false
	}
	return core.IsWithin(rt.Paths.ManagedDir, root)
}

func hasVersionShape(v string) bool {
	if v == "" || v[0] < '0' || v[0] > '9' || !strings.Contains(v, ".") {
		return false
	}
	return ValidateVersion(v) == nil
}

func resolvePathPython(rt *core.Runtime, goos string) (exe, root string) {
	if rt == nil || rt.Exec == nil {
		return "", ""
	}
	names := []string{"python", "python3"}
	if isWindows(goos) {
		names = []string{"python", "python3", "py"}
	}
	for _, name := range names {
		found, err := rt.Exec.LookPath(name)
		if err != nil {
			continue
		}
		found = strings.TrimSpace(found)
		if found == "" {
			continue
		}
		if abs, err := filepath.Abs(found); err == nil {
			found = abs
		}
		// Microsoft Store 安装的 Python 只会在 WindowsApps 下提供应用执行别名，
		// 该目录由 Windows 管理且为所有 Store 应用共享，不能当作安装目录管理或删除。
		if isWindows(goos) && core.IsWindowsAppsPath(found) {
			continue
		}
		if resolved, err := filepath.EvalSymlinks(found); err == nil {
			found = resolved
		}
		if isWindows(goos) && core.IsWindowsAppsPath(found) {
			continue
		}
		return found, rootFromPythonExecutable(found, goos)
	}
	return "", ""
}

func probePython(ctx context.Context, rt *core.Runtime, exe string) (raw, version string, ok bool) {
	if rt == nil || rt.Exec == nil || strings.TrimSpace(exe) == "" {
		return "", "", false
	}
	res, _ := rt.Exec.Run(ctx, core.ExecRequest{
		Command: exe,
		Args:    []string{"--version"},
		Timeout: versionProbeTimeout,
	})
	output := strings.TrimSpace(res.Stdout)
	if output == "" {
		output = strings.TrimSpace(res.Stderr)
	}
	raw = firstNonEmptyLine(output)
	if v, parsed := parsePythonVersionOutput(output); parsed {
		return raw, v, true
	}
	return raw, "", false
}

// collectPythonCandidates gathers candidate roots in priority order without
// executing anything. Non-existent or invalid directories are filtered by
// Detect.
func collectPythonCandidates(rt *core.Runtime, goos, pathExe, pathRoot string) ([]pythonCandidate, []string) {
	home := strings.TrimSpace(rt.Paths.Home)
	var out []pythonCandidate
	var issues []string
	add := func(root, exe, source string) {
		root = cleanAbs(root)
		if root == "" {
			return
		}
		if isWindows(goos) && core.IsWindowsAppsPath(root) {
			return
		}
		if exe == "" {
			exe = findPythonExecutable(root, goos)
		}
		if exe == "" {
			return
		}
		exe = cleanAbs(exe)
		if isWindows(goos) && core.IsWindowsAppsPath(exe) {
			return
		}
		out = append(out, pythonCandidate{root: root, exe: exe, source: source})
	}
	addRoot := func(root, source string) { add(root, "", source) }
	addGlob := func(pattern, source string) {
		matches, err := filepath.Glob(pattern)
		if err != nil {
			return
		}
		sort.Strings(matches)
		for i, m := range matches {
			if i >= maxScanChildren {
				break
			}
			addRoot(m, source)
		}
	}

	// 1. Lambda-managed installations.
	root := managedRoot(rt)
	if entries, err := os.ReadDir(root); err != nil {
		if !os.IsNotExist(err) && strings.TrimSpace(root) != "" {
			issues = append(issues, fmt.Sprintf("读取 Python 托管目录 %s 失败: %v", root, err))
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
			addRoot(filepath.Join(root, entry.Name()), sourceManaged)
		}
	}

	// 2. Python currently on PATH.
	if pathExe != "" {
		add(pathRoot, pathExe, sourcePath)
	}

	// 3. PYTHONHOME.
	if pythonHome := strings.TrimSpace(rt.Getenv("PYTHONHOME")); pythonHome != "" {
		addRoot(pythonHome, sourcePythonHome)
	}

	// 4. Manually configured detection directories.
	for _, raw := range rt.ScanDirs(providerID) {
		for _, dir := range expandCustomScanDirs(raw, goos) {
			addRoot(dir, sourceCustom)
		}
	}

	// 5. Version managers and common platform locations.
	if home != "" {
		for _, pattern := range []string{
			filepath.Join(home, ".pyenv", "versions", "*"),
			filepath.Join(home, ".asdf", "installs", "python", "*"),
			filepath.Join(home, ".local", "share", "uv", "python", "*"),
		} {
			addGlob(pattern, sourceSystem)
		}
		for _, dir := range []string{
			filepath.Join(home, "miniconda3"),
			filepath.Join(home, "anaconda3"),
			filepath.Join(home, "miniforge3"),
		} {
			addRoot(dir, sourceSystem)
		}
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
		var patterns []string
		if localAppData != "" {
			patterns = append(patterns,
				filepath.Join(localAppData, "Programs", "Python", "Python*"),
				filepath.Join(localAppData, "Programs", "Python", "Launcher"),
			)
		}
		for _, pf := range uniquePaths(
			rt.Getenv("ProgramFiles"),
			rt.Getenv("PROGRAMFILES"),
			rt.Getenv("ProgramW6432"),
		) {
			patterns = append(patterns, filepath.Join(pf, "Python*"))
		}
		if drive := strings.TrimSpace(rt.Getenv("SystemDrive")); drive != "" {
			patterns = append(patterns, filepath.Join(drive+string(filepath.Separator), "Python*"))
		}
		for _, pattern := range patterns {
			addGlob(pattern, sourceSystem)
		}
	case "linux":
		for _, dir := range []string{"/usr", "/usr/local", "/opt/python", "/opt/python3"} {
			addRoot(dir, sourceSystem)
		}
		for _, dir := range []string{"/opt/anaconda3", "/opt/miniconda3"} {
			addRoot(dir, sourceSystem)
		}
		if home != "" {
			addRoot(filepath.Join(home, ".local"), sourceSystem)
		}
	case "darwin":
		for _, dir := range []string{"/usr", "/usr/local", "/opt/homebrew"} {
			addRoot(dir, sourceSystem)
		}
		if home != "" {
			addRoot(filepath.Join(home, ".local"), sourceSystem)
		}
	}
	return out, issues
}

// expandCustomScanDirs expands a manually configured directory into candidate
// Python roots. It accepts an installation root, a bin directory, or a
// directory containing installation roots one level below it.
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
	if findPythonExecutable(dir, goos) != "" {
		add(dir)
	}
	if strings.EqualFold(filepath.Base(dir), "bin") {
		parent := filepath.Dir(dir)
		if findPythonExecutable(parent, goos) != "" {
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
		if findPythonExecutable(child, goos) != "" {
			add(child)
		}
	}
	return out
}

func uniquePaths(values ...string) []string {
	seen := map[string]bool{}
	var out []string
	for _, v := range values {
		v = strings.TrimSpace(v)
		if v == "" {
			continue
		}
		key := strings.ToLower(filepath.Clean(v))
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, filepath.Clean(v))
	}
	return out
}

func sortPythonInstallations(installs []domain.Installation) {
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

func detectPythonTools(ctx context.Context, rt *core.Runtime, goos, baseRoot string) []domain.Tool {
	if rt == nil || rt.Exec == nil {
		return nil
	}
	var tools []domain.Tool
	if tool, ok := detectPip(ctx, rt, goos, baseRoot); ok {
		tools = append(tools, tool)
	}
	return tools
}

func detectPip(ctx context.Context, rt *core.Runtime, goos, baseRoot string) (domain.Tool, bool) {
	if err := ctx.Err(); err != nil {
		return domain.Tool{}, false
	}
	var candidates []string
	if strings.TrimSpace(baseRoot) != "" {
		if isWindows(goos) {
			candidates = append(candidates,
				filepath.Join(baseRoot, "Scripts", "pip3.exe"),
				filepath.Join(baseRoot, "Scripts", "pip.exe"),
				filepath.Join(baseRoot, "bin", "pip3.exe"),
				filepath.Join(baseRoot, "bin", "pip.exe"),
				filepath.Join(baseRoot, "pip3.exe"),
				filepath.Join(baseRoot, "pip.exe"),
			)
		} else {
			candidates = append(candidates,
				filepath.Join(baseRoot, "bin", "pip3"),
				filepath.Join(baseRoot, "bin", "pip"),
			)
		}
	}
	for _, name := range []string{"pip3", "pip"} {
		if p := lookPathTool(rt, name); p != "" {
			candidates = append(candidates, p)
		}
	}
	seen := map[string]bool{}
	for _, exe := range candidates {
		if err := ctx.Err(); err != nil {
			return domain.Tool{}, false
		}
		exe = cleanAbs(exe)
		if exe == "" || seen[exe] || !isRegularFile(exe) {
			continue
		}
		seen[exe] = true
		res, _ := rt.Exec.Run(ctx, core.ExecRequest{
			Command: exe,
			Args:    []string{"--version"},
			Timeout: toolProbeTimeout,
		})
		output := strings.TrimSpace(res.Stdout)
		if output == "" {
			output = strings.TrimSpace(res.Stderr)
		}
		version := ""
		if m := pipVersionRe.FindStringSubmatch(output); len(m) == 2 {
			version = NormalizeVersion(m[1])
		}
		if version == "" && output == "" {
			continue
		}
		return domain.Tool{
			ID:       "pip",
			Name:     "pip",
			Kind:     "package-manager",
			Version:  version,
			Path:     exe,
			Provider: providerID,
			Managed:  isManagedPython(rt, exe),
		}, true
	}
	return domain.Tool{}, false
}

func lookPathTool(rt *core.Runtime, name string) string {
	if rt == nil || rt.Exec == nil {
		return ""
	}
	p, err := rt.Exec.LookPath(name)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(p)
}
