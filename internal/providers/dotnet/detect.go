package dotnet

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
)

const maxScanChildren = 40

var (
	dotnetVersionLineRe = regexp.MustCompile(`(?m)^\s*v?([0-9]+\.[0-9]+\.[0-9]+[A-Za-z0-9._+-]*)\s*$`)
	dotnetListSDKRe     = regexp.MustCompile(`(?m)^\s*v?([0-9]+\.[0-9]+\.[0-9]+[A-Za-z0-9._+-]*)\s+\[`)
)

type dotnetCandidate struct {
	root   string
	exe    string
	source string
}

// Detect performs a read-only scan for .NET SDK/runtime installations.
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
	goarch := effectiveGOARCH(rt)
	pathExe, pathRoot := resolvePathDotnet(rt, goos)
	envRoots := envDotnetRoots(rt, goarch)
	primaryEnv := ""
	if len(envRoots) > 0 {
		primaryEnv = envRoots[0].value
	}

	candidates, issues := collectDotnetCandidates(rt, goos, goarch, pathExe, pathRoot)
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
			exe = findDotnetExecutable(root, goos)
		}
		if exe == "" {
			continue
		}
		exe = resolveCanonicalPath(exe)
		if !isRegularFile(exe) {
			continue
		}
		seen[key] = true

		rawVersion, version, runtimeOnly, ok := probeDotnet(ctx, rt, exe)
		if ctx.Err() != nil {
			return det, ctx.Err()
		}
		var notes []string
		details := map[string]string{}
		if !ok {
			version = unknownVersion
			rawVersion = ""
			if v := NormalizeVersion(filepath.Base(root)); hasVersionShape(v) {
				version = v
				rawVersion = v
				notes = append(notes, "无法通过 dotnet --version 获取版本号，版本来自目录名。")
			} else {
				notes = append(notes, "无法通过 dotnet --version 获取版本号。")
			}
		}
		if runtimeOnly {
			details["runtimeOnly"] = "true"
			notes = append(notes, "仅检测到 .NET 运行时，未安装 SDK。")
		}
		managed := isManagedDotnet(rt, root)
		name := displayName(version)
		if runtimeOnly {
			name = ".NET Runtime " + version
		}
		if len(details) == 0 {
			details = nil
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
			Activation: dotnetActivation(root, exe),
			Details:    details,
			Notes:      notes,
		})
	}

	pathKey := ""
	if pathRoot != "" {
		pathKey = core.CanonicalPath(resolveCanonicalPath(pathRoot))
	}
	for i := range installations {
		if pathKey != "" && core.CanonicalPath(installations[i].Path) == pathKey {
			installations[i].Active = true
		}
	}
	sortDotnetInstallations(installations)

	var activeInst *domain.Installation
	for i := range installations {
		if installations[i].Active {
			activeInst = &installations[i]
			break
		}
	}

	envValid := false
	if primaryEnv != "" {
		primaryKey := core.CanonicalPath(resolveCanonicalPath(primaryEnv))
		for _, inst := range installations {
			if core.CanonicalPath(inst.Path) == primaryKey {
				envValid = true
				break
			}
		}
		if !envValid {
			if exe := findDotnetExecutable(resolveCanonicalPath(primaryEnv), goos); exe != "" {
				envValid = true
			}
		}
		if !envValid {
			det.Issues = append(det.Issues, fmt.Sprintf("DOTNET_ROOT 指向的目录无效或缺少可用的 dotnet 可执行文件：%s", primaryEnv))
		} else if pathRoot != "" && pathKey != "" && primaryKey != pathKey && !core.SamePath(primaryEnv, pathRoot) {
			det.Issues = append(det.Issues, fmt.Sprintf("PATH 中的 dotnet 指向 %s，与 DOTNET_ROOT（%s）不一致", pathRoot, primaryEnv))
		}
	}

	det.Found = len(installations) > 0
	det.Installations = installations
	det.Details["detected"] = strconv.Itoa(len(installations))
	if pathExe != "" {
		det.Details["pathDotnet"] = pathExe
		if pathRoot != "" {
			det.Details["pathDotnetRoot"] = pathRoot
		}
	}
	if primaryEnv != "" {
		det.Details["dotnetRoot"] = primaryEnv
		det.Details["dotnetRootValid"] = formatBool(envValid)
	}
	if activeInst != nil {
		det.ActiveID = activeInst.ID
		det.Details["activeVersion"] = activeInst.Version
	}
	if dir := nugetPackagesDir(rt); dir != "" {
		det.Details["nugetPackages"] = dir
	}
	if dir := nugetHTTPCacheDir(rt); dir != "" {
		det.Details["nugetHTTPCache"] = dir
	}
	return det, nil
}

func hasVersionShape(v string) bool {
	if v == "" || v[0] < '0' || v[0] > '9' || !strings.Contains(v, ".") {
		return false
	}
	return ValidateVersion(v) == nil
}

func isManagedDotnet(rt *core.Runtime, root string) bool {
	if rt == nil || strings.TrimSpace(rt.Paths.ManagedDir) == "" {
		return false
	}
	return core.IsWithin(rt.Paths.ManagedDir, root)
}

type dotnetRootEnv struct {
	key   string
	value string
}

func envDotnetRoots(rt *core.Runtime, goarch string) []dotnetRootEnv {
	if rt == nil {
		return nil
	}
	keys := []string{"DOTNET_ROOT"}
	switch goarch {
	case "amd64":
		keys = append(keys, "DOTNET_ROOT_X64")
	case "arm64":
		keys = append(keys, "DOTNET_ROOT_ARM64")
	case "386":
		keys = append(keys, "DOTNET_ROOT_X86", "DOTNET_ROOT(x86)")
	default:
		keys = append(keys, "DOTNET_ROOT_X64", "DOTNET_ROOT_ARM64")
	}
	seen := map[string]bool{}
	var out []dotnetRootEnv
	for _, key := range keys {
		val := strings.TrimSpace(rt.Getenv(key))
		if val == "" {
			continue
		}
		keyCanon := core.CanonicalPath(cleanAbs(val))
		if seen[keyCanon] {
			continue
		}
		seen[keyCanon] = true
		out = append(out, dotnetRootEnv{key: key, value: val})
	}
	return out
}

func resolvePathDotnet(rt *core.Runtime, goos string) (exe, root string) {
	found := lookPathTool(rt, "dotnet")
	if found == "" {
		return "", ""
	}
	if abs, err := filepath.Abs(found); err == nil {
		found = abs
	}
	if resolved, err := filepath.EvalSymlinks(found); err == nil {
		found = resolved
	}
	return found, rootFromDotnetExecutable(found, goos)
}

func probeDotnet(ctx context.Context, rt *core.Runtime, exe string) (raw, version string, runtimeOnly, ok bool) {
	if rt == nil || rt.Exec == nil || strings.TrimSpace(exe) == "" {
		return "", "", false, false
	}
	run := func(args ...string) string {
		res, _ := rt.Exec.Run(ctx, core.ExecRequest{
			Command: exe,
			Args:    args,
			Timeout: versionProbeTimeout,
		})
		out := strings.TrimSpace(res.Stdout)
		if out == "" {
			out = strings.TrimSpace(res.Stderr)
		}
		return out
	}
	if out := run("--version"); out != "" {
		if m := dotnetVersionLineRe.FindStringSubmatch(out); len(m) == 2 {
			v := NormalizeVersion(m[1])
			if ValidateVersion(v) == nil {
				return strings.TrimSpace(m[0]), v, false, true
			}
		}
	}
	if ctx.Err() != nil {
		return "", "", false, false
	}
	if version, raw, found := parseDotnetListSDKs(run("--list-sdks")); found {
		return raw, version, false, true
	}
	if ctx.Err() != nil {
		return "", "", false, false
	}
	if version, raw, found := parseDotnetListRuntimes(run("--list-runtimes")); found {
		return raw, version, true, true
	}
	return "", "", false, false
}

func parseDotnetListSDKs(output string) (version, raw string, ok bool) {
	matches := dotnetListSDKRe.FindAllStringSubmatch(output, -1)
	best := ""
	for _, m := range matches {
		v := NormalizeVersion(strings.TrimSpace(m[1]))
		if ValidateVersion(v) != nil {
			continue
		}
		if best == "" || CompareVersions(v, best) > 0 {
			best = v
		}
	}
	if best == "" {
		return "", "", false
	}
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		v := NormalizeVersion(strings.Trim(fields[0], `"'[]`))
		if ValidateVersion(v) == nil && CompareVersions(v, best) == 0 {
			raw = line
			break
		}
	}
	if raw == "" {
		raw = best
	}
	return best, raw, true
}

func parseDotnetListRuntimes(output string) (version, raw string, ok bool) {
	type candidate struct {
		name    string
		version string
		line    string
	}
	var candidates []candidate
	for _, line := range strings.Split(output, "\n") {
		fields := strings.Fields(strings.TrimSpace(line))
		if len(fields) < 3 {
			continue
		}
		v := NormalizeVersion(strings.Trim(fields[1], `"'`))
		if !strings.Contains(v, ".") || ValidateVersion(v) != nil || (v[0] < '0' || v[0] > '9') {
			continue
		}
		candidates = append(candidates, candidate{name: fields[0], version: v, line: strings.TrimSpace(line)})
	}
	if len(candidates) == 0 {
		return "", "", false
	}
	best := candidates[0]
	better := func(c candidate, best candidate) bool {
		cCore := c.name == "Microsoft.NETCore.App"
		bCore := best.name == "Microsoft.NETCore.App"
		if cCore != bCore {
			return cCore
		}
		return CompareVersions(c.version, best.version) > 0
	}
	for _, c := range candidates[1:] {
		if better(c, best) {
			best = c
		}
	}
	return best.version, best.line, true
}

func collectDotnetCandidates(rt *core.Runtime, goos, goarch, pathExe, pathRoot string) ([]dotnetCandidate, []string) {
	home := strings.TrimSpace(rt.Paths.Home)
	var out []dotnetCandidate
	var issues []string
	add := func(root, exe, source string) {
		root = cleanAbs(root)
		if root == "" {
			return
		}
		if exe == "" {
			exe = findDotnetExecutable(root, goos)
		}
		if exe == "" {
			return
		}
		out = append(out, dotnetCandidate{root: root, exe: cleanAbs(exe), source: source})
	}
	addRoot := func(root, source string) { add(root, "", source) }

	// 1. Lambda-managed installations.
	managerRoot := managedRoot(rt)
	if entries, err := os.ReadDir(managerRoot); err != nil {
		if !os.IsNotExist(err) && strings.TrimSpace(managerRoot) != "" {
			issues = append(issues, fmt.Sprintf("读取 .NET 托管目录 %s 失败: %v", managerRoot, err))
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
			addRoot(filepath.Join(managerRoot, entry.Name()), sourceManaged)
		}
	}

	// 2. dotnet currently on PATH.
	if pathExe != "" {
		add(pathRoot, pathExe, sourcePath)
	}

	// 3. DOTNET_ROOT (including architecture-specific variants).
	for _, kv := range envDotnetRoots(rt, goarch) {
		addRoot(kv.value, sourceDotnetRoot)
	}

	// 4. Manually configured detection directories.
	for _, raw := range rt.ScanDirs(providerID) {
		for _, dir := range expandCustomScanDirs(raw, goos) {
			addRoot(dir, sourceCustom)
		}
	}

	// 5. Common platform locations.
	if home != "" {
		addRoot(filepath.Join(home, ".dotnet"), sourceSystem)
	}
	switch goos {
	case "windows":
		for _, pf := range uniquePaths(
			rt.Getenv("ProgramFiles"),
			rt.Getenv("PROGRAMFILES"),
			rt.Getenv("ProgramW6432"),
			rt.Getenv("ProgramFiles(x86)"),
		) {
			addRoot(filepath.Join(pf, "dotnet"), sourceSystem)
		}
		localAppData := strings.TrimSpace(rt.Getenv("LOCALAPPDATA"))
		if localAppData == "" {
			localAppData = strings.TrimSpace(rt.Getenv("LocalAppData"))
		}
		if localAppData != "" {
			addRoot(filepath.Join(localAppData, "Microsoft", "dotnet"), sourceSystem)
		}
	case "darwin":
		for _, dir := range []string{"/usr/local/share/dotnet", "/opt/homebrew/share/dotnet", "/usr/share/dotnet"} {
			addRoot(dir, sourceSystem)
		}
	default:
		for _, dir := range []string{
			"/usr/share/dotnet",
			"/usr/local/share/dotnet",
			"/usr/lib/dotnet",
			"/opt/dotnet",
			"/snap/dotnet-sdk/current",
		} {
			addRoot(dir, sourceSystem)
		}
	}
	return out, issues
}

// expandCustomScanDirs expands a manually configured directory into candidate
// .NET roots. It accepts an installation root, its bin directory, or a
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
	if findDotnetExecutable(dir, goos) != "" {
		add(dir)
	}
	if strings.EqualFold(filepath.Base(dir), "bin") {
		parent := filepath.Dir(dir)
		if findDotnetExecutable(parent, goos) != "" {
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
		if findDotnetExecutable(child, goos) != "" {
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

func sortDotnetInstallations(installs []domain.Installation) {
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
