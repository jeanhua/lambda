package node

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
	"github.com/jeanhua/lambda/internal/planner"
)

type nodeRuntime struct {
	installation domain.Installation
	root         string
	binDir       string
	nodeExe      string
	npmPath      string
}

type npmLsOutput struct {
	Dependencies map[string]npmLsDependency `json:"dependencies"`
	Error        *npmLsError                `json:"error"`
}

type npmLsDependency struct {
	Version string `json:"version"`
}

type npmLsError struct {
	Code    string `json:"code"`
	Summary string `json:"summary"`
}

type npmOutdatedEntry struct {
	Current string `json:"current"`
	Wanted  string `json:"wanted"`
	Latest  string `json:"latest"`
}

const npmOutdatedTimeout = 15 * time.Second

func makeRuntime(rt *core.Runtime, root, source string) nodeRuntime {
	root = cleanAbs(root)
	inst := domain.Installation{
		ID:         core.InstallationID(providerID, core.CanonicalPath(root)),
		Provider:   providerID,
		Name:       nodeDisplayName,
		Path:       root,
		Executable: nodeExecutable(root, rt.GOOS),
		Source:     source,
		Managed:    core.IsWithin(rt.Paths.ManagedDir, root),
		Activation: activationFor(root, rt.GOOS),
	}
	return nodeRuntime{
		installation: inst,
		root:         root,
		binDir:       nodeBinDir(root, rt.GOOS),
		nodeExe:      nodeExecutable(root, rt.GOOS),
		npmPath:      npmExecutable(root, rt.GOOS),
	}
}

func rootFromBinDir(binDir, goos string) string {
	dir := cleanAbs(binDir)
	if dir == "" {
		return ""
	}
	if !isWindows(goos) && strings.EqualFold(filepath.Base(dir), "bin") {
		return filepath.Dir(dir)
	}
	return dir
}

func runtimeFromInstallation(rt *core.Runtime, inst domain.Installation) (nodeRuntime, bool) {
	root := ""
	binDir := ""
	if strings.TrimSpace(inst.Path) != "" {
		root = cleanAbs(inst.Path)
		binDir = nodeBinDir(root, rt.GOOS)
		if inst.Activation != nil && len(inst.Activation.PathDirs) > 0 && strings.TrimSpace(inst.Activation.PathDirs[0]) != "" {
			actBin := cleanAbs(inst.Activation.PathDirs[0])
			if core.SamePath(root, actBin) {
				binDir = actBin
				if !isWindows(rt.GOOS) && strings.EqualFold(filepath.Base(root), "bin") {
					root = filepath.Dir(root)
				}
			}
		}
	} else if inst.Activation != nil && len(inst.Activation.PathDirs) > 0 && strings.TrimSpace(inst.Activation.PathDirs[0]) != "" {
		binDir = cleanAbs(inst.Activation.PathDirs[0])
		root = rootFromBinDir(binDir, rt.GOOS)
	} else if strings.TrimSpace(inst.Executable) != "" {
		exe := cleanAbs(inst.Executable)
		root = rootFromExecutable(exe, rt.GOOS)
		binDir = filepath.Dir(exe)
	}
	if root == "" {
		return nodeRuntime{}, false
	}
	r := makeRuntime(rt, root, inst.Source)
	if binDir != "" {
		r.binDir = binDir
	}
	r.installation = inst
	r.installation.ID = core.InstallationID(providerID, core.CanonicalPath(root))
	r.installation.Path = root
	r.installation.Provider = providerID
	if strings.TrimSpace(r.installation.Name) == "" {
		r.installation.Name = nodeDisplayName
	}
	if strings.TrimSpace(r.installation.Executable) == "" {
		r.installation.Executable = r.nodeExe
	}
	if strings.TrimSpace(r.installation.Source) == "" {
		r.installation.Source = "selected"
	}
	r.installation.Managed = core.IsWithin(rt.Paths.ManagedDir, root)
	if r.installation.Activation == nil || len(r.installation.Activation.PathDirs) == 0 {
		r.installation.Activation = activationFor(root, rt.GOOS)
	}
	return r, true
}

func runtimeFromSelected(rt *core.Runtime) (nodeRuntime, bool) {
	inst, ok := rt.Selected(providerID)
	if !ok {
		return nodeRuntime{}, false
	}
	return runtimeFromInstallation(rt, inst)
}

func runtimeFromPath(rt *core.Runtime) (nodeRuntime, bool) {
	found, err := rt.Exec.LookPath("node")
	if err != nil || strings.TrimSpace(found) == "" {
		return nodeRuntime{}, false
	}
	exe := resolveExistingPath(found)
	if exe == "" {
		return nodeRuntime{}, false
	}
	root := rootFromExecutable(exe, rt.GOOS)
	r := makeRuntime(rt, root, "path")
	r.nodeExe = exe
	r.installation.Executable = exe
	if dir := filepath.Dir(exe); dir != "" && isWindows(rt.GOOS) {
		r.binDir = dir
	}
	if !isRegularFile(r.npmPath) {
		if npm, lerr := lookPathTool(rt, "npm"); lerr == nil && strings.TrimSpace(npm) != "" {
			r.npmPath = npm
		}
	}
	return r, true
}

func runtimeFromManaged(rt *core.Runtime) (nodeRuntime, bool) {
	if strings.TrimSpace(rt.Paths.ManagedDir) == "" {
		return nodeRuntime{}, false
	}
	rootDir := managedRoot(rt)
	for _, name := range readSubdirNames(rootDir) {
		dir := filepath.Join(rootDir, name)
		if !isRegularFile(nodeExecutable(dir, rt.GOOS)) {
			continue
		}
		r := makeRuntime(rt, dir, "managed")
		if version, ok := versionFromDirName(name); ok {
			r.installation.Version = version
		}
		return r, true
	}
	return nodeRuntime{}, false
}

// resolveRuntime chooses Lambda's selected installation, then PATH, then the
// first managed installation.
func resolveRuntime(ctx context.Context, rt *core.Runtime) (nodeRuntime, error) {
	if rt == nil {
		return nodeRuntime{}, fmt.Errorf("缺少运行时")
	}
	if err := ctx.Err(); err != nil {
		return nodeRuntime{}, err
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
	return nodeRuntime{}, fmt.Errorf("未找到 Node.js/npm 运行时")
}

func findRuntimeByID(ctx context.Context, rt *core.Runtime, id string) (nodeRuntime, bool) {
	if strings.TrimSpace(id) == "" || ctx.Err() != nil {
		return nodeRuntime{}, false
	}
	if r, ok := runtimeFromPath(rt); ok && r.installation.ID == id {
		return r, true
	}
	if strings.TrimSpace(rt.Paths.ManagedDir) != "" {
		rootDir := managedRoot(rt)
		for _, name := range readSubdirNames(rootDir) {
			dir := filepath.Join(rootDir, name)
			if !isRegularFile(nodeExecutable(dir, rt.GOOS)) {
				continue
			}
			r := makeRuntime(rt, dir, "managed")
			if r.installation.ID == id {
				if version, ok := versionFromDirName(name); ok {
					r.installation.Version = version
				}
				return r, true
			}
		}
	}
	return nodeRuntime{}, false
}

func prefixFromModulesPath(p, goos string) string {
	cleaned := cleanAbs(p)
	if cleaned == "" {
		return ""
	}
	norm := strings.ReplaceAll(cleaned, "\\", "/")
	lower := strings.ToLower(norm)
	idx := strings.LastIndex(lower, "/node_modules/")
	if idx < 0 {
		return ""
	}
	prefix := filepath.FromSlash(norm[:idx])
	if !isWindows(goos) && strings.EqualFold(filepath.Base(prefix), "lib") {
		prefix = filepath.Dir(prefix)
	}
	return cleanAbs(prefix)
}

func rootFromPackage(pkg domain.GlobalPackage, goos string) string {
	if strings.TrimSpace(pkg.Runtime) != "" {
		if root := cleanAbs(pkg.Runtime); root != "" {
			return root
		}
	}
	if strings.TrimSpace(pkg.Path) != "" {
		if prefix := prefixFromModulesPath(pkg.Path, goos); prefix != "" {
			return prefix
		}
	}
	return ""
}

func (p *Provider) runtimeForPackage(ctx context.Context, rt *core.Runtime, pkg domain.GlobalPackage) (nodeRuntime, error) {
	if sel, ok := rt.Selected(providerID); ok {
		if r, rok := runtimeFromInstallation(rt, sel); rok {
			if pkg.InstallationID == "" || pkg.InstallationID == r.installation.ID || (pkg.Runtime != "" && core.SamePath(pkg.Runtime, r.root)) {
				return r, nil
			}
		}
	}
	if pkg.InstallationID != "" {
		if r, ok := findRuntimeByID(ctx, rt, pkg.InstallationID); ok {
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
	if pkg.InstallationID != "" {
		if r, ok := p.findRuntimeByDetect(ctx, rt, pkg.InstallationID); ok {
			return r, nil
		}
	}
	if root := rootFromPackage(pkg, rt.GOOS); root != "" {
		return makeRuntime(rt, root, "path"), nil
	}
	return nodeRuntime{}, fmt.Errorf("未找到 Node.js/npm 运行时")
}

// findRuntimeByDetect resolves installations created by version managers
// (nvm, fnm, volta) when lighter lookups did not find the recorded ID.
func (p *Provider) findRuntimeByDetect(ctx context.Context, rt *core.Runtime, id string) (nodeRuntime, bool) {
	if strings.TrimSpace(id) == "" {
		return nodeRuntime{}, false
	}
	det, err := p.Detect(ctx, rt)
	if err != nil {
		return nodeRuntime{}, false
	}
	for _, inst := range det.Installations {
		if inst.ID == id {
			return runtimeFromInstallation(rt, inst)
		}
	}
	return nodeRuntime{}, false
}

func runNPM(ctx context.Context, rt *core.Runtime, runtime nodeRuntime, extraEnv map[string]string, timeout time.Duration, args ...string) (core.ExecResult, error) {
	if strings.TrimSpace(runtime.npmPath) == "" {
		return core.ExecResult{ExitCode: -1}, fmt.Errorf("未找到 npm 可执行文件")
	}
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	env := prependPathEnv(rt, runtime.binDir, extraEnv)
	return rt.Exec.Run(ctx, core.ExecRequest{
		Command: runtime.npmPath,
		Args:    args,
		Env:     env,
		Timeout: timeout,
	})
}

func parseNpmLsJSON(stdout string) (npmLsOutput, error) {
	var decoded npmLsOutput
	err := json.Unmarshal([]byte(stdout), &decoded)
	if err == nil {
		return decoded, nil
	}
	if start := strings.Index(stdout, "{"); start >= 0 {
		if end := strings.LastIndex(stdout, "}"); end > start {
			if err2 := json.Unmarshal([]byte(stdout[start:end+1]), &decoded); err2 == nil {
				return decoded, nil
			}
		}
	}
	return npmLsOutput{}, err
}

func listGlobalPackages(ctx context.Context, rt *core.Runtime, runtime nodeRuntime) ([]domain.GlobalPackage, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	prefixOut, prefixErr := runNPM(ctx, rt, runtime, nil, 15*time.Second, "prefix", "-g")
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	prefix := ""
	if prefixErr == nil {
		prefix = cleanConfigValue(lastNonEmptyLine(prefixOut.Stdout))
	}
	basePrefix := prefix
	if basePrefix == "" {
		basePrefix = runtime.root
	}
	modulesRoot := globalModulesRoot(basePrefix, rt.GOOS)

	res, runErr := runNPM(ctx, rt, runtime, nil, 30*time.Second, "ls", "-g", "--depth=0", "--json")
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	stdout := strings.TrimSpace(res.Stdout)
	stderr := strings.TrimSpace(res.Stderr)
	if stdout == "" {
		if runErr != nil {
			return nil, fmt.Errorf("读取全局 npm 包列表失败: %v: %s", runErr, truncateText(firstNonEmpty(stderr, "无输出"), 400))
		}
		return make([]domain.GlobalPackage, 0), nil
	}
	decoded, parseErr := parseNpmLsJSON(stdout)
	if parseErr != nil {
		if runErr != nil {
			return nil, fmt.Errorf("解析全局 npm 包列表失败: %v（命令错误: %v；stderr: %s）", parseErr, runErr, truncateText(stderr, 300))
		}
		return nil, fmt.Errorf("解析全局 npm 包列表失败: %v（输出: %s）", parseErr, truncateText(stdout, 300))
	}
	if decoded.Error != nil && len(decoded.Dependencies) == 0 && runErr != nil {
		return nil, fmt.Errorf("读取全局 npm 包列表失败: %s", firstNonEmpty(decoded.Error.Summary, decoded.Error.Code, stderr))
	}

	names := make([]string, 0, len(decoded.Dependencies))
	for name := range decoded.Dependencies {
		names = append(names, name)
	}
	sort.Strings(names)
	packages := make([]domain.GlobalPackage, 0, len(names))
	for _, name := range names {
		if !validPackageName(name) {
			continue
		}
		version := strings.TrimSpace(decoded.Dependencies[name].Version)
		pkgPath := filepath.Join(modulesRoot, filepath.FromSlash(name))
		packages = append(packages, domain.GlobalPackage{
			ID:             core.PackageID(providerID, "npm", name, version, pkgPath),
			Provider:       providerID,
			Manager:        "npm",
			Name:           name,
			Version:        version,
			Path:           pkgPath,
			Runtime:        basePrefix,
			InstallationID: runtime.installation.ID,
		})
	}
	return packages, nil
}

// GlobalPackages lists globally installed npm packages for the chosen runtime.
// When the npm registry can be queried, each package is annotated with its
// latest published version so callers can tell whether an upgrade is needed.
func (p *Provider) GlobalPackages(ctx context.Context, rt *core.Runtime) ([]domain.GlobalPackage, error) {
	if rt == nil {
		return nil, fmt.Errorf("缺少运行时")
	}
	runtime, err := resolveRuntime(ctx, rt)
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
	if outdated, ok := checkOutdatedPackages(ctx, rt, runtime); ok {
		applyOutdatedVersions(packages, outdated)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return packages, nil
}

// checkOutdatedPackages asks npm which global packages are behind the
// registry. The boolean reports whether the result is authoritative; when the
// registry is unreachable or npm fails, callers keep update status unknown
// instead of hiding upgrade actions.
func checkOutdatedPackages(ctx context.Context, rt *core.Runtime, runtime nodeRuntime) (map[string]string, bool) {
	if err := ctx.Err(); err != nil {
		return nil, false
	}
	res, runErr := runNPM(ctx, rt, runtime, nil, npmOutdatedTimeout, "outdated", "-g", "--json", "--depth=0")
	if err := ctx.Err(); err != nil {
		return nil, false
	}
	latest, err := parseNpmOutdatedJSON(res.Stdout)
	if err != nil {
		return nil, false
	}
	// npm outdated exits non-zero when outdated packages are found; a non-zero
	// exit with an empty result means the command failed for another reason.
	if runErr != nil && len(latest) == 0 {
		return nil, false
	}
	return latest, true
}

func parseNpmOutdatedJSON(stdout string) (map[string]string, error) {
	stdout = strings.TrimSpace(stdout)
	if stdout == "" {
		return nil, fmt.Errorf("npm outdated 无输出")
	}
	raw, err := decodeJSONObject(stdout)
	if err != nil {
		return nil, err
	}
	if _, hasError := raw["error"]; hasError {
		return nil, fmt.Errorf("npm outdated 返回错误")
	}
	latest := make(map[string]string, len(raw))
	for name, msg := range raw {
		if !validPackageName(name) {
			continue
		}
		var entry npmOutdatedEntry
		if err := json.Unmarshal(msg, &entry); err != nil {
			continue
		}
		if v := strings.TrimSpace(entry.Latest); v != "" {
			latest[name] = v
		}
	}
	return latest, nil
}

func decodeJSONObject(text string) (map[string]json.RawMessage, error) {
	var raw map[string]json.RawMessage
	err := json.Unmarshal([]byte(text), &raw)
	if err != nil {
		if start := strings.Index(text, "{"); start >= 0 {
			if end := strings.LastIndex(text, "}"); end > start {
				if err2 := json.Unmarshal([]byte(text[start:end+1]), &raw); err2 == nil {
					err = nil
				}
			}
		}
	}
	if err != nil {
		return nil, err
	}
	if raw == nil {
		return nil, fmt.Errorf("npm outdated 输出不是 JSON 对象")
	}
	return raw, nil
}

func applyOutdatedVersions(packages []domain.GlobalPackage, outdated map[string]string) {
	for i := range packages {
		pkg := &packages[i]
		if latest, ok := outdated[pkg.Name]; ok {
			pkg.LatestVersion = latest
			pkg.Outdated = !sameNpmVersion(pkg.Version, latest)
			continue
		}
		// npm outdated only reports packages that are behind the registry, so
		// an installed package absent from its output is already current.
		if v := strings.TrimSpace(pkg.Version); v != "" {
			pkg.LatestVersion = v
			pkg.Outdated = false
		}
	}
}

func sameNpmVersion(a, b string) bool {
	return strings.EqualFold(strings.TrimSpace(a), strings.TrimSpace(b))
}

func validPackageSegment(seg string) bool {
	if seg == "" || seg == "." || seg == ".." || strings.HasPrefix(seg, ".") || strings.HasPrefix(seg, "-") {
		return false
	}
	for _, r := range seg {
		switch {
		case r >= 'a' && r <= 'z':
		case r >= 'A' && r <= 'Z':
		case r >= '0' && r <= '9':
		case r == '.', r == '_', r == '-':
		default:
			return false
		}
	}
	return true
}

// validPackageName accepts unscoped names and @scope/name packages composed of
// letters, digits, dots, underscores and dashes. Leading dashes, whitespace and
// path traversal segments are rejected.
func validPackageName(name string) bool {
	if name == "" || strings.TrimSpace(name) != name || strings.HasPrefix(name, "-") {
		return false
	}
	if strings.ContainsAny(name, " \t\r\n\\/") && !strings.HasPrefix(name, "@") {
		return false
	}
	if strings.HasPrefix(name, "@") {
		body := name[1:]
		if strings.ContainsAny(body, " \t\r\n\\") {
			return false
		}
		slash := strings.Index(body, "/")
		if slash <= 0 || slash != strings.LastIndex(body, "/") {
			return false
		}
		return validPackageSegment(body[:slash]) && validPackageSegment(body[slash+1:])
	}
	return validPackageSegment(name)
}

func validatePackageForAction(pkg domain.GlobalPackage) error {
	if pkg.Provider != providerID {
		return fmt.Errorf("不是 Node.js 提供方的全局包")
	}
	if pkg.Manager != "npm" {
		return fmt.Errorf("仅支持管理 npm 全局包")
	}
	if !validPackageName(pkg.Name) {
		return fmt.Errorf("无效的 npm 包名 %q", pkg.Name)
	}
	return nil
}

func verifyInstalledPackage(ctx context.Context, rt *core.Runtime, runtime nodeRuntime, name string) (domain.GlobalPackage, error) {
	packages, err := listGlobalPackages(ctx, rt, runtime)
	if err != nil {
		return domain.GlobalPackage{}, fmt.Errorf("无法验证全局 npm 包 %q: %w", name, err)
	}
	for _, pkg := range packages {
		if pkg.Name == name {
			return pkg, nil
		}
	}
	return domain.GlobalPackage{}, fmt.Errorf("全局 npm 包 %q 未安装或已被移除", name)
}

func displayVersion(v string) string {
	v = strings.TrimSpace(v)
	if v == "" {
		return "未知版本"
	}
	return v
}

// PlanUninstallPackage plans `npm uninstall -g <name>`.
func (p *Provider) PlanUninstallPackage(ctx context.Context, rt *core.Runtime, pkg domain.GlobalPackage) (*planner.Plan, error) {
	if rt == nil {
		return nil, fmt.Errorf("缺少运行时")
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
		planner.Step("卸载全局 npm 包", "command", "npm uninstall -g "+target.Name, "medium", fmt.Sprintf("运行 npm uninstall -g %s，从 %s 移除 %s@%s。", target.Name, filepath.Dir(target.Path), target.Name, displayVersion(target.Version))),
		planner.Step("验证卸载结果", "verify", target.Path, "low", fmt.Sprintf("重新读取 npm 全局包列表，确认不再包含 %s。", target.Name)),
	}
	plan := planner.New(domain.Plan{
		Provider:          providerID,
		Operation:         "package.uninstall",
		Title:             fmt.Sprintf("卸载全局 npm 包 %s", target.Name),
		Summary:           fmt.Sprintf("从 Node.js 运行时（%s）卸载 %s@%s。", runtime.root, target.Name, displayVersion(target.Version)),
		Steps:             steps,
		Warnings:          []string{},
		Destructive:       true,
		TargetDescription: fmt.Sprintf("%s@%s (%s)", target.Name, displayVersion(target.Version), target.Path),
	}, func(ctx context.Context, rep planner.Reporter) (domain.PlanResult, error) {
		if err := ctx.Err(); err != nil {
			return domain.PlanResult{}, err
		}
		reportProgress(rep, 5, fmt.Sprintf("正在卸载全局 npm 包 %s", target.Name))
		res, runErr := runNPM(ctx, rt, runtime, nil, 5*time.Minute, "uninstall", "-g", target.Name)
		if runErr != nil {
			return domain.PlanResult{}, fmt.Errorf("卸载全局 npm 包 %s 失败: %v: %s", target.Name, runErr, commandFailureDetail(res))
		}
		reportProgress(rep, 75, "正在验证卸载结果")
		after, listErr := listGlobalPackages(ctx, rt, runtime)
		if listErr != nil {
			return domain.PlanResult{}, fmt.Errorf("卸载后无法读取全局 npm 包列表: %w", listErr)
		}
		for _, item := range after {
			if item.Name == target.Name {
				return domain.PlanResult{}, fmt.Errorf("卸载校验失败：npm 仍列出全局包 %s@%s", item.Name, displayVersion(item.Version))
			}
		}
		reportProgress(rep, 100, "全局 npm 包已卸载")
		changed := make([]string, 0, 1)
		if strings.TrimSpace(target.Path) != "" {
			changed = append(changed, target.Path)
		}
		return domain.PlanResult{
			Message: fmt.Sprintf("全局 npm 包 %s 已卸载", target.Name),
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

// PlanUpgradePackage plans `npm install -g <name>@latest`.
func (p *Provider) PlanUpgradePackage(ctx context.Context, rt *core.Runtime, pkg domain.GlobalPackage) (*planner.Plan, error) {
	if rt == nil {
		return nil, fmt.Errorf("缺少运行时")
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
	if pkg.LatestVersion != "" && !pkg.Outdated && sameNpmVersion(target.Version, pkg.LatestVersion) {
		return nil, fmt.Errorf("全局 npm 包 %s 已是最新版本 %s，无需升级", target.Name, pkg.LatestVersion)
	}

	steps := []domain.PlanStep{
		planner.Step("升级全局 npm 包", "command", "npm install -g "+target.Name+"@latest", "low", fmt.Sprintf("运行 npm install -g %s@latest，将 %s 从 %s 升级到最新版本。", target.Name, target.Name, displayVersion(target.Version))),
		planner.Step("验证升级结果", "verify", target.Path, "low", fmt.Sprintf("重新读取 npm 全局包列表，确认 %s 的新版本（如果可用）。", target.Name)),
	}
	plan := planner.New(domain.Plan{
		Provider:          providerID,
		Operation:         "package.upgrade",
		Title:             fmt.Sprintf("升级全局 npm 包 %s", target.Name),
		Summary:           fmt.Sprintf("将全局 npm 包 %s 从 %s 升级到最新版本。", target.Name, displayVersion(target.Version)),
		Steps:             steps,
		Warnings:          []string{},
		TargetDescription: fmt.Sprintf("%s@%s (%s)", target.Name, displayVersion(target.Version), target.Path),
	}, func(ctx context.Context, rep planner.Reporter) (domain.PlanResult, error) {
		if err := ctx.Err(); err != nil {
			return domain.PlanResult{}, err
		}
		reportProgress(rep, 5, fmt.Sprintf("正在升级全局 npm 包 %s", target.Name))
		res, runErr := runNPM(ctx, rt, runtime, nil, 10*time.Minute, "install", "-g", target.Name+"@latest")
		if runErr != nil {
			return domain.PlanResult{}, fmt.Errorf("升级全局 npm 包 %s 失败: %v: %s", target.Name, runErr, commandFailureDetail(res))
		}
		reportProgress(rep, 80, "正在验证升级结果")
		after, listErr := listGlobalPackages(ctx, rt, runtime)
		newVersion := ""
		if listErr == nil {
			found := false
			for _, item := range after {
				if item.Name == target.Name {
					newVersion = item.Version
					found = true
					break
				}
			}
			if !found {
				return domain.PlanResult{}, fmt.Errorf("升级校验失败：重新读取的全局包列表中未找到 %s", target.Name)
			}
		}
		reportProgress(rep, 100, "全局 npm 包升级完成")
		outputs := map[string]string{
			"package":         target.Name,
			"previousVersion": target.Version,
			"runtime":         runtime.root,
		}
		message := fmt.Sprintf("全局 npm 包 %s 已升级", target.Name)
		if newVersion != "" {
			outputs["version"] = newVersion
			outputs["verified"] = "true"
			switch {
			case target.Version == "":
				message = fmt.Sprintf("全局 npm 包 %s 已升级到 %s", target.Name, newVersion)
			case newVersion == target.Version:
				message = fmt.Sprintf("全局 npm 包 %s 已是最新版本 %s", target.Name, newVersion)
			default:
				message = fmt.Sprintf("全局 npm 包 %s 已升级: %s → %s", target.Name, target.Version, newVersion)
			}
		} else {
			outputs["verified"] = "false"
			message = fmt.Sprintf("全局 npm 包 %s 已执行升级（未能验证新版本）", target.Name)
		}
		changed := make([]string, 0, 1)
		if strings.TrimSpace(target.Path) != "" {
			changed = append(changed, target.Path)
		}
		return domain.PlanResult{Message: message, Outputs: outputs, ChangedPaths: changed}, nil
	})
	return plan, nil
}
