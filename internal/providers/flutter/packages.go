package flutter

import (
	"context"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
	"github.com/jeanhua/lambda/internal/planner"
)

type flutterRuntime struct {
	installation domain.Installation
	root         string
	binDir       string
	flutterPath  string
	dartPath     string
}

func makeRuntime(rt *core.Runtime, root, source string) flutterRuntime {
	goos := effectiveGOOS(rt)
	root = cleanAbs(root)
	info, _ := readFlutterVersion(root)
	version := info.Version
	if version == "" {
		if b := filepath.Base(root); hasVersionShape(NormalizeVersion(b)) {
			version = NormalizeVersion(b)
		}
	}
	rawVersion := info.RawVersion
	wrapper := findFlutterExecutable(root, goos)
	if wrapper == "" {
		wrapper = flutterExecutablePath(root, goos)
	}
	dartExe := findDartExecutable(root, goos)
	details := map[string]string{}
	if info.DartVersion != "" {
		details["dartSdkVersion"] = info.DartVersion
	}
	if info.Channel != "" {
		details["channel"] = info.Channel
	}
	if len(details) == 0 {
		details = nil
	}
	inst := domain.Installation{
		ID:         core.InstallationID(providerID, core.CanonicalPath(root)),
		Provider:   providerID,
		Name:       displayName(version),
		Version:    version,
		RawVersion: rawVersion,
		Path:       root,
		Executable: wrapper,
		Source:     source,
		Managed:    isManagedFlutter(rt, root),
		Activation: flutterActivation(root),
		Details:    details,
	}
	return flutterRuntime{
		installation: inst,
		root:         root,
		binDir:       flutterBinDir(root),
		flutterPath:  wrapper,
		dartPath:     dartExe,
	}
}

func runtimeFromInstallation(rt *core.Runtime, inst domain.Installation) (flutterRuntime, bool) {
	root := cleanAbs(inst.Path)
	if root == "" && inst.Activation != nil && len(inst.Activation.PathDirs) > 0 {
		bin := cleanAbs(inst.Activation.PathDirs[0])
		if strings.EqualFold(filepath.Base(bin), "bin") {
			root = filepath.Dir(bin)
		} else {
			root = bin
		}
	}
	if root == "" && strings.TrimSpace(inst.Executable) != "" {
		root = rootFromFlutterExecutable(inst.Executable)
	}
	if root == "" {
		return flutterRuntime{}, false
	}
	mk := makeRuntime(rt, root, inst.Source)
	r := mk
	r.installation = inst
	r.installation.ID = core.InstallationID(providerID, core.CanonicalPath(root))
	r.installation.Path = root
	r.installation.Provider = providerID
	if strings.TrimSpace(r.installation.Version) == "" {
		r.installation.Version = mk.installation.Version
	}
	if strings.TrimSpace(r.installation.RawVersion) == "" {
		r.installation.RawVersion = mk.installation.RawVersion
	}
	if strings.TrimSpace(r.installation.Name) == "" {
		r.installation.Name = displayName(r.installation.Version)
	}
	if strings.TrimSpace(r.installation.Source) == "" {
		r.installation.Source = "selected"
	}
	if strings.TrimSpace(r.installation.Executable) == "" {
		r.installation.Executable = mk.installation.Executable
	}
	if r.installation.Details == nil {
		r.installation.Details = mk.installation.Details
	}
	r.installation.Managed = isManagedFlutter(rt, root)
	if r.installation.Activation == nil || len(r.installation.Activation.PathDirs) == 0 {
		r.installation.Activation = flutterActivation(root)
	}
	r.root = root
	r.binDir = flutterBinDir(root)
	if strings.TrimSpace(r.flutterPath) == "" {
		r.flutterPath = mk.flutterPath
	}
	if strings.TrimSpace(r.dartPath) == "" {
		r.dartPath = mk.dartPath
	}
	return r, true
}

func runtimeFromSelected(rt *core.Runtime) (flutterRuntime, bool) {
	inst, ok := rt.Selected(providerID)
	if !ok {
		return flutterRuntime{}, false
	}
	return runtimeFromInstallation(rt, inst)
}

func runtimeFromPath(rt *core.Runtime) (flutterRuntime, bool) {
	found := lookPathTool(rt, "flutter")
	if found == "" {
		return flutterRuntime{}, false
	}
	exe := resolveCanonicalPath(found)
	if exe == "" || !isRegularFile(exe) {
		return flutterRuntime{}, false
	}
	root := rootFromFlutterExecutable(exe)
	if root == "" {
		return flutterRuntime{}, false
	}
	r := makeRuntime(rt, root, sourcePath)
	r.flutterPath = exe
	r.installation.Executable = exe
	if r.dartPath == "" {
		if dart := lookPathTool(rt, "dart"); dart != "" && isRegularFile(dart) {
			r.dartPath = resolveCanonicalPath(dart)
		}
	}
	return r, true
}

func runtimeFromManaged(rt *core.Runtime) (flutterRuntime, bool) {
	if rt == nil || strings.TrimSpace(rt.Paths.ManagedDir) == "" {
		return flutterRuntime{}, false
	}
	rootDir := managedRoot(rt)
	names := readSubdirNames(rootDir)
	sort.Strings(names)
	var best flutterRuntime
	bestVersion := ""
	found := false
	for _, name := range names {
		dir := filepath.Join(rootDir, name)
		if !isFlutterRoot(dir, effectiveGOOS(rt)) {
			continue
		}
		r := makeRuntime(rt, dir, sourceManaged)
		version := r.installation.Version
		if version == "" {
			version = name
		}
		if !found || CompareVersions(version, bestVersion) > 0 || (CompareVersions(version, bestVersion) == 0 && name > filepath.Base(best.root)) {
			best = r
			bestVersion = version
			found = true
		}
	}
	return best, found
}

// resolveRuntime chooses Lambda's selected installation, then PATH, then the
// newest managed installation.
func resolveRuntime(ctx context.Context, rt *core.Runtime) (flutterRuntime, error) {
	if rt == nil {
		return flutterRuntime{}, fmt.Errorf("缺少运行时")
	}
	if err := ctx.Err(); err != nil {
		return flutterRuntime{}, err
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
	return flutterRuntime{}, resolveRuntimeError()
}

func findRuntimeByID(ctx context.Context, rt *core.Runtime, id string) (flutterRuntime, bool) {
	if strings.TrimSpace(id) == "" || ctx.Err() != nil {
		return flutterRuntime{}, false
	}
	if r, ok := runtimeFromSelected(rt); ok && r.installation.ID == id {
		return r, true
	}
	if r, ok := runtimeFromPath(rt); ok && r.installation.ID == id {
		return r, true
	}
	if r, ok := runtimeFromManaged(rt); ok && r.installation.ID == id {
		return r, true
	}
	for _, name := range readSubdirNames(managedRoot(rt)) {
		dir := filepath.Join(managedRoot(rt), name)
		if !isFlutterRoot(dir, effectiveGOOS(rt)) {
			continue
		}
		r := makeRuntime(rt, dir, sourceManaged)
		if r.installation.ID == id {
			return r, true
		}
	}
	return flutterRuntime{}, false
}

func rootFromPackage(pkg domain.GlobalPackage) string {
	return cleanAbs(pkg.Runtime)
}

func (p *Provider) runtimeForPackage(ctx context.Context, rt *core.Runtime, pkg domain.GlobalPackage) (flutterRuntime, error) {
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
		if det, err := p.Detect(ctx, rt); err == nil {
			for _, inst := range det.Installations {
				if inst.ID == pkg.InstallationID {
					if r, rok := runtimeFromInstallation(rt, inst); rok {
						return r, nil
					}
				}
			}
		}
	}
	if root := rootFromPackage(pkg); root != "" {
		return makeRuntime(rt, root, "path"), nil
	}
	return flutterRuntime{}, resolveRuntimeError()
}

func runDart(ctx context.Context, rt *core.Runtime, runtime flutterRuntime, extraEnv map[string]string, timeout time.Duration, args ...string) (core.ExecResult, error) {
	if strings.TrimSpace(runtime.dartPath) == "" {
		return core.ExecResult{ExitCode: -1}, fmt.Errorf("未找到 dart 可执行文件")
	}
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	envExtra := map[string]string{"FLUTTER_ROOT": runtime.root}
	for k, v := range extraEnv {
		envExtra[k] = v
	}
	env := prependPathEnv(rt, runtime.binDir, envExtra)
	return rt.Exec.Run(ctx, core.ExecRequest{
		Command: runtime.dartPath,
		Args:    args,
		Env:     env,
		Timeout: timeout,
	})
}

type pubGlobalEntry struct {
	Name    string
	Version string
}

func parsePubGlobalList(stdout string) []pubGlobalEntry {
	seen := map[string]bool{}
	var out []pubGlobalEntry
	for _, raw := range strings.Split(stdout, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		if strings.HasPrefix(strings.ToLower(line), "no active package") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		name := fields[0]
		version := fields[1]
		if !validPackageName(name) || version == "" || version[0] < '0' || version[0] > '9' {
			continue
		}
		if seen[name] {
			continue
		}
		seen[name] = true
		out = append(out, pubGlobalEntry{Name: name, Version: version})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func listGlobalPackages(ctx context.Context, rt *core.Runtime, runtime flutterRuntime) ([]domain.GlobalPackage, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	res, runErr := runDart(ctx, rt, runtime, nil, 30*time.Second, "pub", "global", "list")
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	stdout := strings.TrimSpace(res.Stdout)
	stderr := strings.TrimSpace(res.Stderr)
	if runErr != nil {
		detail := firstNonEmpty(stderr, stdout, "无输出")
		return nil, fmt.Errorf("读取全局 pub 包列表失败: %v: %s", runErr, truncateText(detail, 400))
	}
	entries := parsePubGlobalList(stdout)
	cacheDir := pubCacheDir(rt)
	packages := make([]domain.GlobalPackage, 0, len(entries))
	for _, entry := range entries {
		pkgPath := ""
		if cacheDir != "" {
			pkgPath = filepath.Join(cacheDir, "global_packages", entry.Name)
		}
		packages = append(packages, domain.GlobalPackage{
			ID:             core.PackageID(providerID, "pub", entry.Name, entry.Version, pkgPath),
			Provider:       providerID,
			Manager:        "pub",
			Name:           entry.Name,
			Version:        entry.Version,
			Path:           pkgPath,
			Runtime:        runtime.root,
			InstallationID: runtime.installation.ID,
		})
	}
	return packages, nil
}

// GlobalPackages lists globally activated pub packages for the resolved
// Flutter/Dart runtime.
func (p *Provider) GlobalPackages(ctx context.Context, rt *core.Runtime) ([]domain.GlobalPackage, error) {
	if rt == nil {
		return nil, fmt.Errorf("缺少运行时")
	}
	runtime, err := resolveRuntime(ctx, rt)
	if err != nil {
		return nil, err
	}
	return listGlobalPackages(ctx, rt, runtime)
}

func samePubVersion(a, b string) bool {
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

// validPackageName accepts pub package names composed of letters, digits,
// dots, underscores and dashes. Path separators, whitespace and leading
// dashes/dots are rejected.
func validPackageName(name string) bool {
	if name == "" || strings.TrimSpace(name) != name {
		return false
	}
	if strings.ContainsAny(name, " \t\r\n\\/") {
		return false
	}
	return validPackageSegment(name)
}

func validatePackageForAction(pkg domain.GlobalPackage) error {
	if pkg.Provider != providerID {
		return fmt.Errorf("不是 Flutter 提供方的全局包")
	}
	if pkg.Manager != "pub" {
		return fmt.Errorf("仅支持管理 pub 全局包")
	}
	if !validPackageName(pkg.Name) {
		return fmt.Errorf("无效的 pub 包名 %q", pkg.Name)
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

func verifyInstalledPackage(ctx context.Context, rt *core.Runtime, runtime flutterRuntime, name string) (domain.GlobalPackage, error) {
	packages, err := listGlobalPackages(ctx, rt, runtime)
	if err != nil {
		return domain.GlobalPackage{}, fmt.Errorf("无法验证全局 pub 包 %q: %w", name, err)
	}
	for _, pkg := range packages {
		if pkg.Name == name {
			return pkg, nil
		}
	}
	return domain.GlobalPackage{}, fmt.Errorf("全局 pub 包 %q 未安装或已被移除", name)
}

// PlanUninstallPackage plans `dart pub global deactivate <name>`.
func (p *Provider) PlanUninstallPackage(ctx context.Context, rt *core.Runtime, pkg domain.GlobalPackage) (*planner.Plan, error) {
	if rt == nil {
		return nil, fmt.Errorf("缺少运行时")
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
		planner.Step("卸载全局 pub 包", "command", "dart pub global deactivate "+target.Name, "medium",
			fmt.Sprintf("运行 dart pub global deactivate %s，移除全局激活的 %s@%s 及其命令入口。", target.Name, target.Name, displayVersion(target.Version))),
		planner.Step("验证卸载结果", "verify", target.Path, "low",
			fmt.Sprintf("重新读取 dart pub global list，确认不再包含 %s。", target.Name)),
	}
	plan := planner.New(domain.Plan{
		Provider:          providerID,
		Operation:         "package.uninstall",
		Title:             fmt.Sprintf("卸载全局 pub 包 %s", target.Name),
		Summary:           fmt.Sprintf("从 Flutter/Dart 运行时（%s）卸载全局激活的 pub 包 %s@%s。", runtime.root, target.Name, displayVersion(target.Version)),
		Steps:             steps,
		Warnings:          []string{"卸载只会取消全局激活并移除命令入口；pub 缓存中的包文件可能需要通过存储管理另行清理。"},
		Destructive:       true,
		TargetDescription: fmt.Sprintf("%s@%s (%s)", target.Name, displayVersion(target.Version), target.Path),
	}, func(ctx context.Context, rep planner.Reporter) (domain.PlanResult, error) {
		if err := ctx.Err(); err != nil {
			return domain.PlanResult{}, err
		}
		reportProgress(rep, 5, fmt.Sprintf("正在卸载全局 pub 包 %s", target.Name))
		res, runErr := runDart(ctx, rt, runtime, nil, 5*time.Minute, "pub", "global", "deactivate", target.Name)
		if runErr != nil {
			return domain.PlanResult{}, fmt.Errorf("卸载全局 pub 包 %s 失败: %v: %s", target.Name, runErr, commandFailureDetail(res))
		}
		reportProgress(rep, 75, "正在验证卸载结果")
		after, listErr := listGlobalPackages(ctx, rt, runtime)
		if listErr != nil {
			return domain.PlanResult{}, fmt.Errorf("卸载后无法读取全局 pub 包列表: %w", listErr)
		}
		for _, item := range after {
			if item.Name == target.Name {
				return domain.PlanResult{}, fmt.Errorf("卸载校验失败：pub 仍列出全局包 %s@%s", item.Name, displayVersion(item.Version))
			}
		}
		reportProgress(rep, 100, "全局 pub 包已卸载")
		changed := make([]string, 0, 1)
		if strings.TrimSpace(target.Path) != "" {
			changed = append(changed, target.Path)
		}
		return domain.PlanResult{
			Message: fmt.Sprintf("全局 pub 包 %s 已卸载", target.Name),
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

// PlanUpgradePackage plans `dart pub global activate <name>` to refresh a
// globally activated package to the latest version.
func (p *Provider) PlanUpgradePackage(ctx context.Context, rt *core.Runtime, pkg domain.GlobalPackage) (*planner.Plan, error) {
	if rt == nil {
		return nil, fmt.Errorf("缺少运行时")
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
	if pkg.LatestVersion != "" && !pkg.Outdated && samePubVersion(target.Version, pkg.LatestVersion) {
		return nil, fmt.Errorf("全局 pub 包 %s 已是最新版本 %s，无需升级", target.Name, pkg.LatestVersion)
	}
	steps := []domain.PlanStep{
		planner.Step("升级全局 pub 包", "command", "dart pub global activate "+target.Name, "low",
			fmt.Sprintf("运行 dart pub global activate %s，将 %s 从 %s 重新激活为最新版本。", target.Name, target.Name, displayVersion(target.Version))),
		planner.Step("验证升级结果", "verify", target.Path, "low",
			fmt.Sprintf("重新读取 dart pub global list，确认 %s 的新版本（如果可用）。", target.Name)),
	}
	plan := planner.New(domain.Plan{
		Provider:          providerID,
		Operation:         "package.upgrade",
		Title:             fmt.Sprintf("升级全局 pub 包 %s", target.Name),
		Summary:           fmt.Sprintf("将全局 pub 包 %s 从 %s 升级到最新版本。", target.Name, displayVersion(target.Version)),
		Steps:             steps,
		Warnings:          []string{},
		TargetDescription: fmt.Sprintf("%s@%s (%s)", target.Name, displayVersion(target.Version), target.Path),
	}, func(ctx context.Context, rep planner.Reporter) (domain.PlanResult, error) {
		if err := ctx.Err(); err != nil {
			return domain.PlanResult{}, err
		}
		reportProgress(rep, 5, fmt.Sprintf("正在升级全局 pub 包 %s", target.Name))
		res, runErr := runDart(ctx, rt, runtime, nil, 10*time.Minute, "pub", "global", "activate", target.Name)
		if runErr != nil {
			return domain.PlanResult{}, fmt.Errorf("升级全局 pub 包 %s 失败: %v: %s", target.Name, runErr, commandFailureDetail(res))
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
		reportProgress(rep, 100, "全局 pub 包升级完成")
		outputs := map[string]string{
			"package":         target.Name,
			"previousVersion": target.Version,
			"runtime":         runtime.root,
		}
		message := fmt.Sprintf("全局 pub 包 %s 已升级", target.Name)
		if newVersion != "" {
			outputs["version"] = newVersion
			outputs["verified"] = "true"
			switch {
			case target.Version == "":
				message = fmt.Sprintf("全局 pub 包 %s 已升级到 %s", target.Name, newVersion)
			case newVersion == target.Version:
				message = fmt.Sprintf("全局 pub 包 %s 已是最新版本 %s", target.Name, newVersion)
			default:
				message = fmt.Sprintf("全局 pub 包 %s 已升级: %s → %s", target.Name, target.Version, newVersion)
			}
		} else {
			outputs["verified"] = "false"
			message = fmt.Sprintf("全局 pub 包 %s 已执行升级（未能验证新版本）", target.Name)
		}
		changed := make([]string, 0, 1)
		if strings.TrimSpace(target.Path) != "" {
			changed = append(changed, target.Path)
		}
		return domain.PlanResult{Message: message, Outputs: outputs, ChangedPaths: changed}, nil
	})
	return plan, nil
}
