package buildtools

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
)

const (
	maxManagedEntries = 40
	maxCommonEntries  = 30
)

type toolCandidate struct {
	root       string
	exe        string
	version    string
	rawVersion string
	source     string
	tag        string
	fromPath   bool
	probeIssue string
}

type toolRoot struct {
	root   string
	source string
}

func canonicalKey(path string) string {
	path = strings.TrimSpace(path)
	if path == "" {
		return ""
	}
	return core.CanonicalPath(resolvePath(path))
}

// Detect probes managed installations, PATH, environment variables and common
// install locations without mutating anything.
func (p *Provider) Detect(ctx context.Context, rt *core.Runtime) (domain.Detection, error) {
	det := domain.Detection{
		Provider:      p.spec.id,
		Installations: []domain.Installation{},
		ScannedAt:     time.Now(),
	}
	if rt == nil {
		det.Error = "缺少运行时"
		return det, nil
	}
	det.ScannedAt = rt.NowTime()
	if err := ctx.Err(); err != nil {
		return det, err
	}
	goos := goosOf(rt)
	issues := []string{}

	// 1. Managed installations.
	candidates := make([]toolCandidate, 0, 8)
	if rootDir, err := managedRootFor(rt, p.spec.id); err == nil {
		names := readSubdirNames(rootDir)
		for i, name := range names {
			if i >= maxManagedEntries {
				break
			}
			dir := filepath.Join(rootDir, name)
			exe := firstExecutableInRoot(p.spec.id, goos, dir)
			if exe == "" {
				continue
			}
			tag := ""
			if p.spec.id == domain.ProviderVcpkg && vcpkgTagRe.MatchString(name) {
				tag = name
			}
			candidates = append(candidates, p.inspectExecutable(ctx, rt, dir, exe, sourceManaged, tag))
		}
	}

	// 2. Resolve the tool currently on PATH so matching installations can be
	// marked active and unmatched installations can still be exposed.
	pathExe := resolvePath(lookPathCommand(rt, p.spec.command))
	pathRoot := ""
	if pathExe != "" {
		pathRoot = rootFromExecutable(p.spec.id, goos, pathExe)
	}

	// 3. Environment-variable roots (MAVEN_HOME, GRADLE_HOME, VCPKG_ROOT, ...).
	type envRoot struct {
		name   string
		value  string
		usable bool
	}
	envRoots := make([]envRoot, 0, len(p.spec.envVars))
	for _, envName := range p.spec.envVars {
		value := strings.TrimSpace(rt.Getenv(envName))
		if value == "" {
			continue
		}
		root := cleanAbs(value)
		exe := firstExecutableInRoot(p.spec.id, goos, root)
		if exe == "" {
			envRoots = append(envRoots, envRoot{name: envName, value: value})
			issues = append(issues, fmt.Sprintf("%s 指向的目录无效或缺少 %s 可执行文件：%s", envName, p.spec.command, value))
			continue
		}
		envRoots = append(envRoots, envRoot{name: envName, value: value, usable: true})
		candidates = append(candidates, p.inspectExecutable(ctx, rt, root, exe, envName, managedTagFor(p.spec.id, root)))
	}

	// 4. Common install locations.
	for _, loc := range p.commonRoots(rt) {
		if ctx.Err() != nil {
			break
		}
		root := cleanAbs(loc.root)
		if root == "" {
			continue
		}
		exe := firstExecutableInRoot(p.spec.id, goos, root)
		if exe == "" {
			continue
		}
		candidates = append(candidates, p.inspectExecutable(ctx, rt, root, exe, loc.source, managedTagFor(p.spec.id, root)))
	}
	if err := ctx.Err(); err != nil {
		return det, err
	}

	// 5. Enumerate every matching executable along PATH, not only the first
	// match. Activating one installation (for example a custom CMake) shadows
	// other installations that are still on PATH (for example Visual Studio's
	// CMake); they should remain visible as inactive candidates.
	for _, exe := range findExecutablesOnPath(rt, p.spec.command) {
		if ctx.Err() != nil {
			break
		}
		root := rootFromExecutable(p.spec.id, goos, exe)
		if root == "" {
			root = filepath.Dir(exe)
		}
		candidates = append(candidates, p.inspectExecutable(ctx, rt, root, exe, sourcePath, managedTagFor(p.spec.id, root)))
	}

	// Mark candidates matching PATH as active.
	pathExeKey := canonicalKey(pathExe)
	pathRootKey := canonicalKey(pathRoot)
	pathMatched := false
	if pathExeKey != "" {
		for i := range candidates {
			if canonicalKey(candidates[i].exe) == pathExeKey || (pathRootKey != "" && canonicalKey(candidates[i].root) == pathRootKey) {
				candidates[i].fromPath = true
				pathMatched = true
			}
		}
		if !pathMatched {
			root := pathRoot
			if root == "" {
				root = rootFromExecutable(p.spec.id, goos, pathExe)
			}
			c := p.inspectExecutable(ctx, rt, root, pathExe, sourcePath, managedTagFor(p.spec.id, root))
			c.fromPath = true
			candidates = append(candidates, c)
		}
	}

	merged := dedupeToolCandidates(candidates)
	sort.SliceStable(merged, func(i, j int) bool {
		ri, rj := toolSourceRank(merged[i].source), toolSourceRank(merged[j].source)
		if ri != rj {
			return ri < rj
		}
		if c := compareVersions(merged[i].version, merged[j].version); c != 0 {
			return c > 0
		}
		return canonicalKey(merged[i].root) < canonicalKey(merged[j].root)
	})

	installations := make([]domain.Installation, 0, len(merged))
	activeID := ""
	for _, c := range merged {
		if c.probeIssue != "" && len(issues) < 8 {
			issues = append(issues, c.probeIssue)
		}
		inst := p.installationFromCandidate(rt, c)
		installations = append(installations, inst)
		if inst.Active && activeID == "" {
			activeID = inst.ID
		}
	}
	if activeID != "" {
		for i := range installations {
			if installations[i].ID == activeID {
				det.ActiveID = activeID
				break
			}
		}
	}
	det.Found = len(installations) > 0
	det.Installations = installations
	if len(issues) > 0 {
		det.Issues = issues
	}
	details := map[string]string{}
	if pathExe != "" {
		details["pathExecutable"] = pathExe
	}
	if pathRoot != "" {
		details["pathRoot"] = pathRoot
	}
	for _, er := range envRoots {
		if !er.usable {
			continue
		}
		switch er.name {
		case "MAVEN_HOME":
			details["mavenHome"] = er.value
		case "M2_HOME":
			details["m2Home"] = er.value
		case "GRADLE_HOME":
			details["gradleHome"] = er.value
		case "VCPKG_ROOT":
			details["vcpkgRoot"] = er.value
		}
	}
	if activeID != "" {
		for _, inst := range installations {
			if inst.ID == activeID {
				details["activeVersion"] = inst.Version
				break
			}
		}
	}
	if len(details) > 0 {
		det.Details = details
	}
	return det, nil
}

// inspectExecutable probes an executable for its version. The candidate is
// returned even when the probe fails, with a version fallback and a recorded
// issue, so broken installations remain visible to the user.
func (p *Provider) inspectExecutable(ctx context.Context, rt *core.Runtime, root, exe, source, tag string) toolCandidate {
	root = cleanAbs(root)
	exe = cleanAbs(exe)
	c := toolCandidate{
		root:   root,
		exe:    exe,
		source: source,
		tag:    tag,
	}
	if p.spec.id == domain.ProviderVcpkg && tag != "" {
		c.version = tag
	}
	probeCtx, cancel := withContextTimeout(ctx, probeTimeout)
	exec := core.Executor(core.NoopExecutor{})
	if rt.Exec != nil {
		exec = rt.Exec
	}
	res, err := exec.Run(probeCtx, core.ExecRequest{
		Command: exe,
		Args:    append([]string(nil), p.spec.versionArgs...),
		Env:     runtimeCommandEnv(rt),
		Timeout: probeTimeout,
	})
	cancel()
	output := combineOutput(res.Stdout, res.Stderr)
	version, raw, ok := parseToolVersionOutput(p.spec.id, output)
	c.rawVersion = raw
	if !ok || version == "" {
		if p.spec.id == domain.ProviderVcpkg && c.version != "" {
			// Managed vcpkg keeps the tag as its version even if the freshly
			// bootstrapped executable failed to report a version.
		} else if fallback := versionFromDirName(filepath.Base(root)); fallback != "" {
			c.version = fallback
		} else if c.version == "" {
			c.version = unknownVer
		}
		detail := strings.TrimSpace(errString(err))
		if detail == "" && raw != "" {
			detail = raw
		}
		if detail != "" {
			c.probeIssue = fmt.Sprintf("无法解析 %s 的版本信息（%s）：%s", p.spec.name, exe, detail)
		} else {
			c.probeIssue = fmt.Sprintf("无法解析 %s 的版本信息（%s）", p.spec.name, exe)
		}
		return c
	}
	// For managed vcpkg, expose the release tag (for example 2026.10.16) as
	// the comparable version and keep the command output as RawVersion.
	if p.spec.id == domain.ProviderVcpkg {
		if tag != "" {
			c.version = tag
			return c
		}
		// Unmanaged vcpkg reports versions such as 2026-10-16-<hash>; normalize
		// the date portion to the dotted release tag so update checks compare
		// it with ListVersions tags while RawVersion keeps the command output.
		c.version = canonicalVcpkgVersion(version)
		return c
	}
	c.version = version
	return c
}

func canonicalVcpkgVersion(version string) string {
	version = strings.TrimSpace(version)
	if m := vcpkgDashedVersionRe.FindStringSubmatch(version); len(m) == 4 {
		return m[1] + "." + m[2] + "." + m[3]
	}
	return version
}

func errString(err error) string {
	if err == nil {
		return ""
	}
	return strings.TrimSpace(err.Error())
}

func managedTagFor(id, root string) string {
	if id != domain.ProviderVcpkg {
		return ""
	}
	base := filepath.Base(root)
	if vcpkgTagRe.MatchString(base) {
		return base
	}
	return ""
}

func (p *Provider) installationFromCandidate(rt *core.Runtime, c toolCandidate) domain.Installation {
	root := cleanAbs(c.root)
	exe := cleanAbs(c.exe)
	version := strings.TrimSpace(c.version)
	if version == "" {
		version = unknownVer
	}
	managed := false
	if rt != nil && strings.TrimSpace(rt.Paths.ManagedDir) != "" && root != "" {
		managed = core.IsWithin(rt.Paths.ManagedDir, root)
	}
	inst := domain.Installation{
		ID:         core.InstallationID(p.spec.id, core.CanonicalPath(root)),
		Provider:   p.spec.id,
		Name:       p.spec.name,
		Version:    version,
		RawVersion: c.rawVersion,
		Path:       root,
		Executable: exe,
		Source:     c.source,
		Managed:    managed,
		Active:     c.fromPath,
		Activation: activationFor(p.spec, root, exe),
	}
	if c.tag != "" {
		inst.Details = map[string]string{"tag": c.tag}
	}
	if p.spec.requiresJava {
		inst.Notes = append(inst.Notes, "运行该工具需要可用的 JDK（JAVA_HOME 或 PATH 中的 java）。")
	}
	return inst
}

// dedupeToolCandidates merges candidates that refer to the same executable or
// root, keeping the first (highest-priority source) entry.
func dedupeToolCandidates(candidates []toolCandidate) []toolCandidate {
	out := make([]toolCandidate, 0, len(candidates))
	seenExe := map[string]int{}
	seenRoot := map[string]int{}
	for _, c := range candidates {
		exeKey := canonicalKey(c.exe)
		rootKey := canonicalKey(c.root)
		idx := -1
		if exeKey != "" {
			if i, ok := seenExe[exeKey]; ok {
				idx = i
			}
		}
		if idx < 0 && rootKey != "" {
			if i, ok := seenRoot[rootKey]; ok {
				idx = i
			}
		}
		if idx >= 0 {
			if c.fromPath {
				out[idx].fromPath = true
			}
			// Prefer a meaningful version over an unknown/fallback one.
			if (out[idx].version == unknownVer || out[idx].version == "") && c.version != "" && c.version != unknownVer {
				out[idx].version = c.version
				out[idx].rawVersion = c.rawVersion
				out[idx].probeIssue = ""
			}
			if out[idx].tag == "" && c.tag != "" {
				out[idx].tag = c.tag
			}
			if out[idx].probeIssue != "" && c.probeIssue == "" {
				out[idx].probeIssue = ""
			}
			continue
		}
		out = append(out, c)
		if exeKey != "" {
			seenExe[exeKey] = len(out) - 1
		}
		if rootKey != "" {
			seenRoot[rootKey] = len(out) - 1
		}
	}
	return out
}

func toolSourceRank(source string) int {
	switch source {
	case sourceManaged:
		return 0
	case "custom":
		return 1
	case sourcePath:
		return 1
	case "MAVEN_HOME", "M2_HOME", "GRADLE_HOME", "VCPKG_ROOT":
		return 2
	case "sdkman":
		return 3
	case "homebrew":
		return 4
	case "program-files":
		return 5
	case "system":
		return 6
	case sourceCommon:
		return 7
	default:
		return 8
	}
}

func (p *Provider) commonRoots(rt *core.Runtime) []toolRoot {
	goos := goosOf(rt)
	home := strings.TrimSpace(rt.Paths.Home)
	if home == "" {
		home = strings.TrimSpace(rt.Getenv("HOME"))
	}
	if home == "" {
		home = strings.TrimSpace(rt.Getenv("USERPROFILE"))
	}
	programFiles := []string{}
	if goos == "windows" {
		for _, key := range []string{"ProgramFiles", "PROGRAMFILES", "ProgramW6432"} {
			if v := strings.TrimSpace(rt.Getenv(key)); v != "" {
				programFiles = appendUniquePath(programFiles, v)
			}
		}
		if len(programFiles) == 0 && home != "" {
			programFiles = append(programFiles, filepath.Join(home, "Program Files"))
		}
	}
	out := []toolRoot{}
	add := func(root, source string) {
		root = strings.TrimSpace(root)
		if root != "" {
			out = append(out, toolRoot{root: root, source: source})
		}
	}
	addGlob := func(pattern, source string) {
		matches, err := filepath.Glob(pattern)
		if err != nil {
			return
		}
		sort.Strings(matches)
		for i, match := range matches {
			if i >= maxCommonEntries {
				break
			}
			if info, err := os.Stat(match); err == nil && info.IsDir() {
				add(match, source)
			}
		}
	}
	addHomebrew := func(formula string) {
		add(filepath.Join("/opt/homebrew/opt", formula, "libexec"), "homebrew")
		add(filepath.Join("/usr/local/opt", formula, "libexec"), "homebrew")
	}

	switch p.spec.id {
	case domain.ProviderMaven:
		if home != "" {
			addGlob(filepath.Join(home, ".sdkman", "candidates", "maven", "*"), "sdkman")
		}
		addHomebrew("maven")
		add("/usr/share/maven", "system")
		for _, pf := range programFiles {
			addGlob(filepath.Join(pf, "apache-maven-*"), "program-files")
			addGlob(filepath.Join(pf, "Apache", "maven-*"), "program-files")
			add(filepath.Join(pf, "Apache", "maven"), "program-files")
		}
	case domain.ProviderGradle:
		if home != "" {
			addGlob(filepath.Join(home, ".sdkman", "candidates", "gradle", "*"), "sdkman")
		}
		addHomebrew("gradle")
		addGlob("/opt/gradle/gradle-*", "system")
		add("/usr/share/gradle", "system")
		for _, pf := range programFiles {
			addGlob(filepath.Join(pf, "Gradle", "gradle-*"), "program-files")
		}
		if goos == "windows" {
			drive := strings.TrimSpace(rt.Getenv("SystemDrive"))
			if drive == "" {
				drive = "C:"
			}
			addGlob(filepath.Join(drive+string(filepath.Separator), "Gradle", "gradle-*"), "common")
		}
	case domain.ProviderCMake:
		for _, pf := range programFiles {
			add(filepath.Join(pf, "CMake"), "program-files")
		}
		addHomebrew("cmake")
		add("/usr", "system")
		add("/usr/local", "system")
		if goos == "darwin" {
			add("/Applications/CMake.app/Contents", "common")
		}
	case domain.ProviderVcpkg:
		if home != "" {
			add(filepath.Join(home, "vcpkg"), "common")
		}
		if goos == "windows" {
			add(`C:\vcpkg`, "common")
			add(`C:\tools\vcpkg`, "common")
			add(`C:\src\vcpkg`, "common")
		} else {
			add("/opt/vcpkg", "common")
			add("/usr/local/vcpkg", "common")
		}
	}
	seenCustom := map[string]bool{}
	considerCustom := func(root string) {
		root = cleanAbs(root)
		if root == "" {
			return
		}
		exe := firstExecutableInRoot(p.spec.id, goos, root)
		if exe == "" {
			return
		}
		normalized := rootFromExecutable(p.spec.id, goos, exe)
		if normalized == "" {
			return
		}
		key := canonicalKey(normalized)
		if seenCustom[key] {
			return
		}
		seenCustom[key] = true
		add(normalized, "custom")
	}
	for _, raw := range rt.ScanDirs(p.spec.id) {
		dir := cleanAbs(raw)
		if dir == "" {
			continue
		}
		considerCustom(dir)
		if strings.EqualFold(filepath.Base(dir), "bin") {
			considerCustom(filepath.Dir(dir))
			continue
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			if !entry.IsDir() || strings.HasPrefix(entry.Name(), ".") {
				continue
			}
			considerCustom(filepath.Join(dir, entry.Name()))
		}
	}
	return out
}

func appendUniquePath(list []string, value string) []string {
	value = strings.TrimSpace(value)
	if value == "" {
		return list
	}
	key := canonicalKey(value)
	for _, existing := range list {
		if canonicalKey(existing) == key {
			return list
		}
	}
	return append(list, value)
}

// lookPathCommand resolves a tool via the injected executor. On Windows it
// also tries common executable and batch suffixes.
func lookPathCommand(rt *core.Runtime, name string) string {
	if rt == nil || rt.Exec == nil || strings.TrimSpace(name) == "" {
		return ""
	}
	name = strings.TrimSpace(name)
	try := func(candidate string) string {
		path, err := rt.LookPath(candidate)
		if err != nil {
			return ""
		}
		path = strings.TrimSpace(path)
		if path == "" {
			return ""
		}
		return cleanAbs(path)
	}
	if path := try(name); path != "" {
		return path
	}
	if isWindows(goosOf(rt)) && !strings.Contains(name, ".") {
		for _, ext := range []string{".exe", ".cmd", ".bat"} {
			if path := try(name + ext); path != "" {
				return path
			}
		}
	}
	return ""
}

// pathEnvValue returns Lambda's effective PATH (runtime overlay when present),
// falling back to the other common spelling on Windows.
func pathEnvValue(rt *core.Runtime) string {
	if rt == nil {
		return ""
	}
	if v := strings.TrimSpace(rt.Getenv("PATH")); v != "" {
		return v
	}
	return strings.TrimSpace(rt.Getenv("Path"))
}

// findExecutablesOnPath locates every executable named command in the
// directories of the effective PATH, in PATH order and de-duplicated.
func findExecutablesOnPath(rt *core.Runtime, command string) []string {
	command = strings.TrimSpace(command)
	if command == "" {
		return nil
	}
	raw := pathEnvValue(rt)
	if raw == "" {
		return nil
	}
	goos := goosOf(rt)
	var exts []string
	if isWindows(goos) && !strings.Contains(filepath.Base(command), ".") {
		for _, part := range strings.Split(rt.Getenv("PATHEXT"), ";") {
			ext := strings.ToLower(strings.TrimSpace(part))
			if ext == "" {
				continue
			}
			if !strings.HasPrefix(ext, ".") {
				ext = "." + ext
			}
			exts = append(exts, ext)
		}
		if len(exts) == 0 {
			exts = []string{".com", ".exe", ".bat", ".cmd"}
		}
	}
	var out []string
	seen := map[string]bool{}
	for _, entry := range filepath.SplitList(raw) {
		dir := strings.Trim(strings.TrimSpace(entry), `"`)
		if dir == "" {
			continue
		}
		found := ""
		base := filepath.Join(dir, command)
		if len(exts) == 0 {
			if executableFile(base, goos) {
				found = base
			}
		} else {
			for _, ext := range exts {
				if executableFile(base+ext, goos) {
					found = base + ext
					break
				}
			}
		}
		if found == "" {
			continue
		}
		found = resolvePath(found)
		if found == "" {
			continue
		}
		key := canonicalKey(found)
		if key == "" || seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, found)
	}
	return out
}

func executableFile(path, goos string) bool {
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		return false
	}
	if isWindows(goos) {
		return true
	}
	return info.Mode()&0o111 != 0
}

func readSubdirNames(dir string) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || entry.Type()&os.ModeSymlink != 0 {
			names = append(names, entry.Name())
		}
	}
	sort.Strings(names)
	return names
}

// versionFromDirName extracts a version from a typical tool directory name
// such as "apache-maven-3.9.9", "gradle-8.10", "cmake-3.30.0" or "2025.04.16".
func versionFromDirName(name string) string {
	name = strings.TrimSpace(name)
	if name == "" || len(name) > 80 {
		return ""
	}
	lower := strings.ToLower(name)
	for _, prefix := range []string{"apache-maven-", "maven-", "gradle-", "cmake-", "vcpkg-"} {
		if strings.HasPrefix(lower, prefix) {
			name = name[len(prefix):]
			break
		}
	}
	v := normalizeRequestedVersion(name)
	if v == "" || v[0] < '0' || v[0] > '9' {
		return ""
	}
	if validateVersion(v) != nil {
		return ""
	}
	return v
}
