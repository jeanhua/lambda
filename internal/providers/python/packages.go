package python

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
	"github.com/jeanhua/lambda/internal/planner"
)

const (
	pipManager         = "pip"
	pipListTimeout     = 30 * time.Second
	pipOutdatedTimeout = 15 * time.Second
)

// pipMetadataScript prints every installed distribution as JSON with a
// top-level package path derived from its RECORD entries. Running the Python
// interpreter directly keeps listing consistent with the resolved runtime and
// avoids parsing pip's human-oriented output.
const pipMetadataScript = `import importlib.metadata as m, json, os
out = {}
for d in m.distributions():
    try:
        name = (d.metadata.get("Name") or "").strip()
        if not name:
            continue
        version = (d.version or "").strip()
        location = os.path.abspath(str(d.locate_file("")))
        top = ""
        for f in (d.files or []):
            parts = str(f).replace("\\", "/").split("/")
            first = parts[0]
            if not first or first in (".", "..") or first.endswith((".dist-info", ".egg-info", ".data")):
                continue
            top = first
            break
        path = os.path.join(location, top) if top else ""
        key = name.lower()
        if key not in out:
            out[key] = {"name": name, "version": version, "path": path}
    except Exception:
        continue
print(json.dumps(list(out.values()), ensure_ascii=True))
`

type pythonRuntime struct {
	installation domain.Installation
	root         string
	binDir       string
	pythonExe    string
}

func makePythonRuntime(rt *core.Runtime, root, exe, source string) pythonRuntime {
	goos := effectiveGOOS(rt)
	root = cleanAbs(root)
	exe = resolveCanonicalPath(exe)
	inst := domain.Installation{
		ID:         core.InstallationID(providerID, canonicalKey(root)),
		Provider:   providerID,
		Name:       displayName(""),
		Path:       root,
		Executable: exe,
		Source:     source,
		Managed:    isManagedPython(rt, root),
		Activation: pythonActivation(root, exe),
	}
	return pythonRuntime{
		installation: inst,
		root:         root,
		binDir:       pythonBinDir(root, exe, goos),
		pythonExe:    exe,
	}
}

// pythonBinDir prefers the directory containing the interpreter so `python -m
// pip` resolves sibling tools consistently; it falls back to the platform's
// conventional script directory.
func pythonBinDir(root, exe, goos string) string {
	if strings.TrimSpace(exe) != "" {
		if dir := filepath.Dir(cleanAbs(exe)); dir != "" && dir != "." {
			return dir
		}
	}
	if isWindows(goos) {
		return cleanAbs(root)
	}
	return filepath.Join(cleanAbs(root), "bin")
}

func runtimeFromInstallation(rt *core.Runtime, inst domain.Installation) (pythonRuntime, bool) {
	goos := effectiveGOOS(rt)
	root := cleanAbs(inst.Path)
	exe := ""
	if raw := cleanAbs(inst.Executable); raw != "" && isRegularFile(raw) {
		exe = resolveCanonicalPath(raw)
	}
	if root == "" && exe != "" {
		root = rootFromPythonExecutable(exe, goos)
	}
	if root == "" {
		return pythonRuntime{}, false
	}
	if exe == "" {
		found := findPythonExecutable(root, goos)
		if found == "" {
			return pythonRuntime{}, false
		}
		exe = resolveCanonicalPath(found)
	}
	source := strings.TrimSpace(inst.Source)
	if source == "" {
		source = "selected"
	}
	r := makePythonRuntime(rt, root, exe, source)
	if id := strings.TrimSpace(inst.ID); id != "" {
		r.installation.ID = id
	}
	if name := strings.TrimSpace(inst.Name); name != "" {
		r.installation.Name = name
	}
	if version := strings.TrimSpace(inst.Version); version != "" {
		r.installation.Version = version
	}
	return r, true
}

func runtimeFromSelected(rt *core.Runtime) (pythonRuntime, bool) {
	sel, ok := rt.Selected(providerID)
	if !ok {
		return pythonRuntime{}, false
	}
	return runtimeFromInstallation(rt, sel)
}

func runtimeFromPath(rt *core.Runtime) (pythonRuntime, bool) {
	goos := effectiveGOOS(rt)
	exe, root := resolvePathPython(rt, goos)
	exe = resolveCanonicalPath(exe)
	if exe == "" || !isRegularFile(exe) {
		return pythonRuntime{}, false
	}
	if root == "" {
		root = rootFromPythonExecutable(exe, goos)
	}
	if root == "" {
		return pythonRuntime{}, false
	}
	return makePythonRuntime(rt, root, exe, sourcePath), true
}

func managedPythonDirs(rt *core.Runtime) []string {
	rootDir := managedRoot(rt)
	if strings.TrimSpace(rootDir) == "" {
		return nil
	}
	entries, err := os.ReadDir(rootDir)
	if err != nil {
		return nil
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		if !entry.IsDir() || strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		names = append(names, entry.Name())
	}
	sort.SliceStable(names, func(i, j int) bool {
		if c := CompareVersions(names[i], names[j]); c != 0 {
			return c > 0
		}
		return names[i] > names[j]
	})
	dirs := make([]string, 0, len(names))
	for _, name := range names {
		dirs = append(dirs, filepath.Join(rootDir, name))
	}
	return dirs
}

func runtimeFromManaged(rt *core.Runtime) (pythonRuntime, bool) {
	if rt == nil || strings.TrimSpace(rt.Paths.ManagedDir) == "" {
		return pythonRuntime{}, false
	}
	goos := effectiveGOOS(rt)
	for _, dir := range managedPythonDirs(rt) {
		exe := findPythonExecutable(dir, goos)
		if exe == "" {
			continue
		}
		r := makePythonRuntime(rt, dir, exe, sourceManaged)
		if version, ok := versionFromDirName(filepath.Base(dir)); ok {
			r.installation.Version = version
		}
		return r, true
	}
	return pythonRuntime{}, false
}

func versionFromDirName(name string) (string, bool) {
	v := NormalizeVersion(name)
	if !hasVersionShape(v) {
		return "", false
	}
	return v, true
}

// resolvePythonRuntime chooses Lambda's selected installation, then PATH, then
// the newest managed installation.
func resolvePythonRuntime(ctx context.Context, rt *core.Runtime) (pythonRuntime, error) {
	if rt == nil {
		return pythonRuntime{}, errNoRuntime
	}
	if err := ctx.Err(); err != nil {
		return pythonRuntime{}, err
	}
	if r, ok := runtimeFromSelected(rt); ok {
		return r, nil
	}
	if r, ok := runtimeFromPath(rt); ok {
		return r, nil
	}
	if r, ok := runtimeFromManaged(rt); ok {
		return r, nil
	}
	return pythonRuntime{}, fmt.Errorf("未找到 Python 运行时，请先安装、激活 Python 或在 PATH 中提供 python")
}

func (p *Provider) runtimeForPackage(ctx context.Context, rt *core.Runtime, pkg domain.GlobalPackage) (pythonRuntime, error) {
	if err := ctx.Err(); err != nil {
		return pythonRuntime{}, err
	}
	if sel, ok := rt.Selected(providerID); ok {
		if r, rok := runtimeFromInstallation(rt, sel); rok {
			if pkg.InstallationID == "" || pkg.InstallationID == r.installation.ID || (pkg.Runtime != "" && core.SamePath(pkg.Runtime, r.root)) {
				return r, nil
			}
		}
	}
	if pkg.InstallationID != "" {
		if r, ok := findPythonRuntimeByID(ctx, rt, pkg.InstallationID); ok {
			return r, nil
		}
	}
	if r, ok := runtimeFromSelected(rt); ok {
		return r, nil
	}
	if r, ok := runtimeFromPath(rt); ok {
		return r, nil
	}
	if r, ok := runtimeFromManaged(rt); ok {
		return r, nil
	}
	if root := cleanAbs(pkg.Runtime); root != "" {
		if r, ok := runtimeFromRoot(rt, root); ok {
			return r, nil
		}
	}
	return pythonRuntime{}, fmt.Errorf("未找到 Python 运行时，请先安装、激活 Python 或在 PATH 中提供 python")
}

func runtimeFromRoot(rt *core.Runtime, root string) (pythonRuntime, bool) {
	goos := effectiveGOOS(rt)
	root = cleanAbs(root)
	if root == "" {
		return pythonRuntime{}, false
	}
	exe := findPythonExecutable(root, goos)
	if exe == "" {
		return pythonRuntime{}, false
	}
	return makePythonRuntime(rt, root, exe, "path"), true
}

func findPythonRuntimeByID(ctx context.Context, rt *core.Runtime, id string) (pythonRuntime, bool) {
	id = strings.TrimSpace(id)
	if id == "" || ctx.Err() != nil {
		return pythonRuntime{}, false
	}
	if r, ok := runtimeFromPath(rt); ok && r.installation.ID == id {
		return r, true
	}
	goos := effectiveGOOS(rt)
	for _, dir := range managedPythonDirs(rt) {
		exe := findPythonExecutable(dir, goos)
		if exe == "" {
			continue
		}
		r := makePythonRuntime(rt, dir, exe, sourceManaged)
		if version, ok := versionFromDirName(filepath.Base(dir)); ok {
			r.installation.Version = version
		}
		if r.installation.ID == id {
			return r, true
		}
	}
	if det, err := (&Provider{}).Detect(ctx, rt); err == nil {
		for _, inst := range det.Installations {
			if inst.ID == id {
				if r, ok := runtimeFromInstallation(rt, inst); ok {
					return r, true
				}
			}
		}
	}
	return pythonRuntime{}, false
}

func pathListSeparator(goos string) string {
	if isWindows(goos) {
		return ";"
	}
	return ":"
}

func isPathKey(key, goos string) bool {
	if isWindows(goos) {
		return strings.EqualFold(key, "PATH")
	}
	return key == "PATH"
}

// prependPathEnv builds the process environment with dir prepended to PATH
// and extra overlaid on top. It uses core.MergeEnv so duplicate keys are
// replaced instead of appended.
func prependPathEnv(rt *core.Runtime, dir string, extra map[string]string) []string {
	base := rt.BaseEnv()
	key := "PATH"
	current := ""
	baseFound := false
	for _, kv := range base {
		k, v, ok := strings.Cut(kv, "=")
		if !ok || !isPathKey(k, rt.GOOS) {
			continue
		}
		key, current, baseFound = k, v, true
		break
	}
	for k, v := range extra {
		if isPathKey(k, rt.GOOS) {
			current = v
			if !baseFound {
				key = k
			}
		}
	}
	if d := strings.TrimSpace(dir); d != "" {
		sep := pathListSeparator(rt.GOOS)
		if current == "" {
			current = d
		} else {
			current = d + sep + current
		}
	}
	overlay := make(map[string]string, len(extra)+1)
	for k, v := range extra {
		if isPathKey(k, rt.GOOS) {
			continue
		}
		overlay[k] = v
	}
	overlay[key] = current
	return core.MergeEnv(base, overlay)
}

func runPython(ctx context.Context, rt *core.Runtime, runtime pythonRuntime, timeout time.Duration, args ...string) (core.ExecResult, error) {
	if strings.TrimSpace(runtime.pythonExe) == "" {
		return core.ExecResult{ExitCode: -1}, fmt.Errorf("未找到 Python 可执行文件")
	}
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	env := prependPathEnv(rt, runtime.binDir, map[string]string{"PIP_DISABLE_PIP_VERSION_CHECK": "1"})
	return rt.Exec.Run(ctx, core.ExecRequest{
		Command: runtime.pythonExe,
		Args:    args,
		Env:     env,
		Timeout: timeout,
	})
}

func runPip(ctx context.Context, rt *core.Runtime, runtime pythonRuntime, timeout time.Duration, args ...string) (core.ExecResult, error) {
	all := make([]string, 0, len(args)+2)
	all = append(all, "-m", "pip")
	all = append(all, args...)
	return runPython(ctx, rt, runtime, timeout, all...)
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

func truncateText(s string, max int) string {
	s = strings.TrimSpace(s)
	if max <= 0 || len(s) <= max {
		return s
	}
	return s[:max] + "..."
}

func commandFailureDetail(res core.ExecResult) string {
	detail := firstNonEmpty(res.Stderr, res.Stdout)
	if detail == "" {
		return "无输出"
	}
	return truncateText(detail, 400)
}

func reportProgress(rep planner.Reporter, percent int, message string) {
	if rep == nil {
		return
	}
	rep.Progress(percent, message)
}

type pipMetadataEntry struct {
	Name    string `json:"name"`
	Version string `json:"version"`
	Path    string `json:"path"`
}

type pipOutdatedEntry struct {
	Name          string `json:"name"`
	Version       string `json:"version"`
	LatestVersion string `json:"latest_version"`
}

func decodeJSONArray[T any](text string) ([]T, error) {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return nil, fmt.Errorf("无输出")
	}
	var out []T
	err := json.Unmarshal([]byte(trimmed), &out)
	if err == nil && out != nil {
		return out, nil
	}
	if start := strings.Index(trimmed, "["); start >= 0 {
		if end := strings.LastIndex(trimmed, "]"); end > start {
			var retry []T
			if err2 := json.Unmarshal([]byte(trimmed[start:end+1]), &retry); err2 == nil && retry != nil {
				return retry, nil
			}
		}
	}
	if err == nil {
		err = fmt.Errorf("输出不是 JSON 数组")
	}
	return nil, err
}

func listGlobalPackages(ctx context.Context, rt *core.Runtime, runtime pythonRuntime) ([]domain.GlobalPackage, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	res, runErr := runPython(ctx, rt, runtime, pipListTimeout, "-c", pipMetadataScript)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if runErr != nil {
		return nil, fmt.Errorf("读取 pip 全局包列表失败: %v: %s", runErr, commandFailureDetail(res))
	}
	entries, err := decodeJSONArray[pipMetadataEntry](res.Stdout)
	if err != nil {
		detail := firstNonEmpty(res.Stderr, res.Stdout, "无输出")
		return nil, fmt.Errorf("解析 pip 全局包列表失败: %v（输出: %s）", err, truncateText(detail, 300))
	}
	packages := make([]domain.GlobalPackage, 0, len(entries))
	for _, entry := range entries {
		name := strings.TrimSpace(entry.Name)
		if !validPipPackageName(name) {
			continue
		}
		version := strings.TrimSpace(entry.Version)
		pkgPath := ""
		if raw := strings.TrimSpace(entry.Path); raw != "" {
			pkgPath = cleanAbs(raw)
		}
		packages = append(packages, domain.GlobalPackage{
			ID:             core.PackageID(providerID, pipManager, name, version, pkgPath),
			Provider:       providerID,
			Manager:        pipManager,
			Name:           name,
			Version:        version,
			Path:           pkgPath,
			Runtime:        runtime.root,
			InstallationID: runtime.installation.ID,
		})
	}
	sort.SliceStable(packages, func(i, j int) bool {
		if !strings.EqualFold(packages[i].Name, packages[j].Name) {
			return strings.ToLower(packages[i].Name) < strings.ToLower(packages[j].Name)
		}
		return packages[i].Name < packages[j].Name
	})
	return packages, nil
}

// GlobalPackages lists packages installed in the resolved Python environment.
// When PyPI can be queried, each package is annotated with its latest
// available version so callers can tell whether an upgrade is needed.
func (p *Provider) GlobalPackages(ctx context.Context, rt *core.Runtime) ([]domain.GlobalPackage, error) {
	if rt == nil {
		return nil, errNoRuntime
	}
	runtime, err := resolvePythonRuntime(ctx, rt)
	if err != nil {
		return nil, err
	}
	packages, err := listGlobalPackages(ctx, rt, runtime)
	if err != nil {
		return nil, err
	}
	if len(packages) == 0 {
		return packages, nil
	}
	if outdated, ok := checkPipOutdated(ctx, rt, runtime); ok {
		applyPipOutdated(packages, outdated)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return packages, nil
}

// checkPipOutdated asks pip which packages have newer versions on the
// configured index. The boolean reports whether the result is authoritative;
// when the index is unreachable or pip fails, callers keep update status
// unknown instead of hiding upgrade actions.
func checkPipOutdated(ctx context.Context, rt *core.Runtime, runtime pythonRuntime) (map[string]string, bool) {
	if err := ctx.Err(); err != nil {
		return nil, false
	}
	res, runErr := runPip(ctx, rt, runtime, pipOutdatedTimeout, "list", "--outdated", "--format=json")
	if err := ctx.Err(); err != nil {
		return nil, false
	}
	if runErr != nil {
		return nil, false
	}
	entries, err := parsePipOutdatedJSON(res.Stdout)
	if err != nil {
		return nil, false
	}
	latest := make(map[string]string, len(entries))
	for _, entry := range entries {
		name := pipNormalizeName(entry.Name)
		if name == "" {
			continue
		}
		if v := strings.TrimSpace(entry.LatestVersion); v != "" {
			latest[name] = v
		}
	}
	return latest, true
}

func parsePipOutdatedJSON(stdout string) ([]pipOutdatedEntry, error) {
	entries, err := decodeJSONArray[pipOutdatedEntry](stdout)
	if err != nil {
		return nil, fmt.Errorf("pip list --outdated 输出无效: %w", err)
	}
	return entries, nil
}

func applyPipOutdated(packages []domain.GlobalPackage, outdated map[string]string) {
	for i := range packages {
		pkg := &packages[i]
		if latest, ok := outdated[pipNormalizeName(pkg.Name)]; ok && latest != "" {
			pkg.LatestVersion = latest
			pkg.Outdated = !samePipVersion(pkg.Version, latest)
			continue
		}
		// pip list --outdated only reports packages that are behind the
		// index, so an installed package absent from its output is current.
		if v := strings.TrimSpace(pkg.Version); v != "" {
			pkg.LatestVersion = v
			pkg.Outdated = false
		}
	}
}

// pipNormalizeName applies PEP 503 name normalization for case-insensitive
// comparisons between installed distributions and pip output.
func pipNormalizeName(name string) string {
	name = strings.ToLower(strings.TrimSpace(name))
	if name == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(len(name))
	lastDash := false
	for _, r := range name {
		switch r {
		case '-', '_', '.':
			if !lastDash {
				b.WriteByte('-')
				lastDash = true
			}
		default:
			b.WriteRune(r)
			lastDash = false
		}
	}
	return strings.Trim(b.String(), "-")
}

func samePipVersion(a, b string) bool {
	return strings.EqualFold(strings.TrimSpace(a), strings.TrimSpace(b))
}

// validPipPackageName accepts PEP 508 distribution names: alphanumeric start
// and end with letters, digits, dots, underscores or dashes in between.
// Whitespace, path separators, flags and shell metacharacters are rejected.
func validPipPackageName(name string) bool {
	if name == "" || strings.TrimSpace(name) != name {
		return false
	}
	isAlnum := func(r rune) bool {
		return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9')
	}
	for i, r := range name {
		if isAlnum(r) {
			continue
		}
		if i == 0 {
			return false
		}
		if r != '.' && r != '_' && r != '-' {
			return false
		}
	}
	runes := []rune(name)
	if len(runes) == 0 || !isAlnum(runes[0]) || !isAlnum(runes[len(runes)-1]) {
		return false
	}
	return true
}

func validatePackageForAction(pkg domain.GlobalPackage) error {
	if pkg.Provider != providerID {
		return fmt.Errorf("不是 Python 提供方的全局包")
	}
	if pkg.Manager != pipManager {
		return fmt.Errorf("仅支持管理 pip 全局包")
	}
	if !validPipPackageName(pkg.Name) {
		return fmt.Errorf("无效的 pip 包名 %q", pkg.Name)
	}
	return nil
}

func displayVersion(v string) string {
	v = strings.TrimSpace(v)
	if v == "" {
		return "未知版本"
	}
	return v
}

func verifyInstalledPackage(ctx context.Context, rt *core.Runtime, runtime pythonRuntime, name string) (domain.GlobalPackage, error) {
	packages, err := listGlobalPackages(ctx, rt, runtime)
	if err != nil {
		return domain.GlobalPackage{}, fmt.Errorf("无法验证全局 pip 包 %q: %w", name, err)
	}
	want := pipNormalizeName(name)
	for _, pkg := range packages {
		if pipNormalizeName(pkg.Name) == want {
			return pkg, nil
		}
	}
	return domain.GlobalPackage{}, fmt.Errorf("全局 pip 包 %q 未安装或已被移除", name)
}

// PlanUninstallPackage plans `pip uninstall -y <name>`.
func (p *Provider) PlanUninstallPackage(ctx context.Context, rt *core.Runtime, pkg domain.GlobalPackage) (*planner.Plan, error) {
	if rt == nil {
		return nil, errNoRuntime
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := validatePackageForAction(pkg); err != nil {
		return nil, err
	}
	runtime, err := p.runtimeForPackage(ctx, rt, pkg)
	if err != nil {
		return nil, err
	}
	target, err := verifyInstalledPackage(ctx, rt, runtime, pkg.Name)
	if err != nil {
		return nil, err
	}
	steps := []domain.PlanStep{
		planner.Step("卸载全局 pip 包", "command", "pip uninstall -y "+target.Name, "medium",
			fmt.Sprintf("在 Python 运行时（%s）中运行 python -m pip uninstall -y %s，移除 %s@%s。", runtime.root, target.Name, target.Name, displayVersion(target.Version))),
		planner.Step("验证卸载结果", "verify", target.Path, "low",
			fmt.Sprintf("重新读取 Python 全局包列表，确认不再包含 %s。", target.Name)),
	}
	plan := planner.New(domain.Plan{
		Provider:          providerID,
		Operation:         "package.uninstall",
		Title:             fmt.Sprintf("卸载全局 pip 包 %s", target.Name),
		Summary:           fmt.Sprintf("从 Python 运行时（%s）卸载 pip 包 %s@%s。", runtime.root, target.Name, displayVersion(target.Version)),
		Steps:             steps,
		Warnings:          []string{"卸载会从该 Python 环境中移除包及其文件；其他包可能依赖它，请先确认依赖关系。"},
		Destructive:       true,
		TargetDescription: fmt.Sprintf("%s@%s (%s)", target.Name, displayVersion(target.Version), target.Path),
	}, func(ctx context.Context, rep planner.Reporter) (domain.PlanResult, error) {
		if err := ctx.Err(); err != nil {
			return domain.PlanResult{}, err
		}
		reportProgress(rep, 5, fmt.Sprintf("正在卸载全局 pip 包 %s", target.Name))
		res, runErr := runPip(ctx, rt, runtime, 5*time.Minute, "uninstall", "-y", target.Name)
		if runErr != nil {
			return domain.PlanResult{}, fmt.Errorf("卸载全局 pip 包 %s 失败: %v: %s", target.Name, runErr, commandFailureDetail(res))
		}
		reportProgress(rep, 75, "正在验证卸载结果")
		after, listErr := listGlobalPackages(ctx, rt, runtime)
		if listErr != nil {
			return domain.PlanResult{}, fmt.Errorf("卸载后无法读取 Python 全局包列表: %w", listErr)
		}
		want := pipNormalizeName(target.Name)
		for _, item := range after {
			if pipNormalizeName(item.Name) == want {
				return domain.PlanResult{}, fmt.Errorf("卸载校验失败：pip 仍列出全局包 %s@%s", item.Name, displayVersion(item.Version))
			}
		}
		reportProgress(rep, 100, "全局 pip 包已卸载")
		changed := make([]string, 0, 1)
		if strings.TrimSpace(target.Path) != "" {
			changed = append(changed, target.Path)
		}
		return domain.PlanResult{
			Message: fmt.Sprintf("全局 pip 包 %s 已卸载", target.Name),
			Outputs: map[string]string{
				"package":  target.Name,
				"version":  target.Version,
				"runtime":  runtime.root,
				"verified": "true",
			},
			ChangedPaths: changed,
		}, nil
	})
	return plan, nil
}

// PlanUpgradePackage plans `pip install --upgrade <name>`.
func (p *Provider) PlanUpgradePackage(ctx context.Context, rt *core.Runtime, pkg domain.GlobalPackage) (*planner.Plan, error) {
	if rt == nil {
		return nil, errNoRuntime
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := validatePackageForAction(pkg); err != nil {
		return nil, err
	}
	runtime, err := p.runtimeForPackage(ctx, rt, pkg)
	if err != nil {
		return nil, err
	}
	target, err := verifyInstalledPackage(ctx, rt, runtime, pkg.Name)
	if err != nil {
		return nil, err
	}
	if pkg.LatestVersion != "" && !pkg.Outdated && samePipVersion(target.Version, pkg.LatestVersion) {
		return nil, fmt.Errorf("全局 pip 包 %s 已是最新版本 %s，无需升级", target.Name, pkg.LatestVersion)
	}
	steps := []domain.PlanStep{
		planner.Step("升级全局 pip 包", "command", "pip install --upgrade "+target.Name, "low",
			fmt.Sprintf("在 Python 运行时（%s）中运行 python -m pip install --upgrade %s，将 %s 从 %s 升级到最新版本。", runtime.root, target.Name, target.Name, displayVersion(target.Version))),
		planner.Step("验证升级结果", "verify", target.Path, "low",
			fmt.Sprintf("重新读取 Python 全局包列表，确认 %s 的新版本（如果可用）。", target.Name)),
	}
	plan := planner.New(domain.Plan{
		Provider:          providerID,
		Operation:         "package.upgrade",
		Title:             fmt.Sprintf("升级全局 pip 包 %s", target.Name),
		Summary:           fmt.Sprintf("将全局 pip 包 %s 从 %s 升级到最新版本。", target.Name, displayVersion(target.Version)),
		Steps:             steps,
		Warnings:          []string{"升级会从 pip 配置的索引源下载新版本，可能同时更新该包的依赖。"},
		TargetDescription: fmt.Sprintf("%s@%s (%s)", target.Name, displayVersion(target.Version), target.Path),
	}, func(ctx context.Context, rep planner.Reporter) (domain.PlanResult, error) {
		if err := ctx.Err(); err != nil {
			return domain.PlanResult{}, err
		}
		reportProgress(rep, 5, fmt.Sprintf("正在升级全局 pip 包 %s", target.Name))
		res, runErr := runPip(ctx, rt, runtime, 10*time.Minute, "install", "--upgrade", "--no-input", target.Name)
		if runErr != nil {
			return domain.PlanResult{}, fmt.Errorf("升级全局 pip 包 %s 失败: %v: %s", target.Name, runErr, commandFailureDetail(res))
		}
		reportProgress(rep, 80, "正在验证升级结果")
		after, listErr := listGlobalPackages(ctx, rt, runtime)
		newVersion := ""
		if listErr == nil {
			want := pipNormalizeName(target.Name)
			found := false
			for _, item := range after {
				if pipNormalizeName(item.Name) == want {
					newVersion = item.Version
					found = true
					break
				}
			}
			if !found {
				return domain.PlanResult{}, fmt.Errorf("升级校验失败：重新读取的全局包列表中未找到 %s", target.Name)
			}
		}
		reportProgress(rep, 100, "全局 pip 包升级完成")
		outputs := map[string]string{
			"package":         target.Name,
			"previousVersion": target.Version,
			"runtime":         runtime.root,
		}
		message := fmt.Sprintf("全局 pip 包 %s 已升级", target.Name)
		if newVersion != "" {
			outputs["version"] = newVersion
			outputs["verified"] = "true"
			switch {
			case target.Version == "":
				message = fmt.Sprintf("全局 pip 包 %s 已升级到 %s", target.Name, newVersion)
			case samePipVersion(newVersion, target.Version):
				message = fmt.Sprintf("全局 pip 包 %s 已是最新版本 %s", target.Name, newVersion)
			default:
				message = fmt.Sprintf("全局 pip 包 %s 已升级: %s → %s", target.Name, target.Version, newVersion)
			}
		} else {
			outputs["verified"] = "false"
			message = fmt.Sprintf("全局 pip 包 %s 已执行升级（未能验证新版本）", target.Name)
		}
		changed := make([]string, 0, 1)
		if strings.TrimSpace(target.Path) != "" {
			changed = append(changed, target.Path)
		}
		return domain.PlanResult{Message: message, Outputs: outputs, ChangedPaths: changed}, nil
	})
	return plan, nil
}
