package cpp

import (
	"context"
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
	compilerProbeTimeout = 5 * time.Second
	vswhereTimeout       = 8 * time.Second
	unknownVersion       = "未知"
)

var (
	dottedVersionRe = regexp.MustCompile(`\d+\.\d+(?:\.\d+)*`)
	clangVersionRe  = regexp.MustCompile(`(?i)clang version\s+([0-9]+(?:\.[0-9]+)*)`)
	clVersionRe     = regexp.MustCompile(`(?i)Version\s+([0-9][0-9.]*)`)
)

// compilerFamily identifies one compiler family across detection, diagnosis
// and uninstall planning.
type compilerFamily string

const (
	familyGCC     compilerFamily = "gcc"
	familyClang   compilerFamily = "clang"
	familyMSVC    compilerFamily = "msvc"
	familyUnknown compilerFamily = "unknown"
)

type buildToolSpec struct {
	command         string
	name            string
	kind            string
	args            []string
	installProvider string
	versionRe       *regexp.Regexp
}

var vcpkgVersionRe = regexp.MustCompile(`(?i)vcpkg package management program version\s+([0-9][^\s]*)`)

var buildToolSpecs = []buildToolSpec{
	{command: "cmake", name: "CMake", kind: "build-tool", args: []string{"--version"}, installProvider: domain.ProviderCMake},
	{command: "ninja", name: "Ninja", kind: "build-tool", args: []string{"--version"}},
	{command: "make", name: "GNU Make", kind: "build-tool", args: []string{"--version"}},
	{command: "mingw32-make", name: "MinGW Make", kind: "build-tool", args: []string{"--version"}},
	{command: "msbuild", name: "MSBuild", kind: "build-tool", args: []string{"-version"}},
	{command: "ccache", name: "ccache", kind: "build-tool", args: []string{"--version"}},
	{command: "vcpkg", name: "vcpkg", kind: "package-manager", args: []string{"version"}, installProvider: domain.ProviderVcpkg, versionRe: vcpkgVersionRe},
}

// Detect implements core.Provider. Detection is read-only: it only resolves
// executables on PATH, runs version probes with short timeouts and inspects
// Visual Studio directories with vswhere.
func (p *Provider) Detect(ctx context.Context, rt *core.Runtime) (domain.Detection, error) {
	det := domain.Detection{
		Provider:      providerID,
		Installations: []domain.Installation{},
		Tools:         []domain.Tool{},
		ScannedAt:     nowTime(rt),
	}
	if err := ctx.Err(); err != nil {
		det.Error = err.Error()
		return det, err
	}
	if err := ensureRuntime(rt); err != nil {
		det.Error = err.Error()
		return det, err
	}

	details := map[string]string{}
	toolDetails := map[string]string{}
	installs := []domain.Installation{}
	tools := []domain.Tool{}
	issues := []string{}
	seenTools := map[string]bool{}

	addTool := func(key, name, kind, version, path, installProvider string) {
		if key == "" {
			key = strings.ToLower(name)
		}
		if seenTools[key] {
			return
		}
		seenTools[key] = true
		tools = append(tools, domain.Tool{
			ID:              core.InstallationID(providerID, "tool#"+key+"#"+core.CanonicalPath(path)),
			Name:            name,
			Kind:            kind,
			Version:         version,
			Path:            path,
			Provider:        providerID,
			InstallProvider: installProvider,
			Managed:         managedPath(rt, path, ""),
		})
		toolDetails["tool:"+key] = path
	}

	osName := p.osName(rt)

	// MSVC installed through Visual Studio / Build Tools (found via vswhere).
	msvcAdded := false
	if osName == "windows" {
		msvc := p.detectMSVC(ctx, rt)
		if msvc.ok {
			msvcAdded = true
			installs = append(installs, msvc.inst)
			details["msvc"] = msvc.inst.Path
			details["msvcToolset"] = msvc.toolset
			details["cl"] = msvc.clPath
			if vcvars := msvc.inst.Details["vcvars"]; vcvars != "" {
				details["vcvars"] = vcvars
			}
			addTool("cl", "cl", "compiler", msvc.toolset, msvc.clPath, "")
			if msvc.msbuildPath != "" {
				version := ""
				res := runExec(ctx, rt, msvc.msbuildPath, []string{"-version"}, compilerProbeTimeout)
				line := firstLine(res.Stdout)
				if line == "" {
					line = firstLine(res.Stderr)
				}
				version = versionFromLine(line)
				if version == "" {
					version = msvc.toolset
				}
				addTool("msbuild", "MSBuild", "build-tool", version, msvc.msbuildPath, "")
			}
		}
	}

	// GCC family from PATH.
	gccPath := lookPath(rt, "gcc")
	gxxPath := lookPath(rt, "g++")
	if gccPath != "" || gxxPath != "" {
		exe := gccPath
		if exe == "" {
			exe = gxxPath
		}
		version, raw := probeCompiler(ctx, rt, "gcc", exe)
		if version == "" && gccPath != "" && gxxPath != "" {
			if v2, r2 := probeCompiler(ctx, rt, "gcc", gxxPath); v2 != "" {
				version, raw = v2, r2
			}
		}
		if version == "" {
			issues = append(issues, "无法解析 GCC 版本信息")
		}
		binDir := dirOf(exe)
		instDetails := map[string]string{"family": string(familyGCC), "binDir": binDir, "compiler": exe}
		if gccPath != "" {
			instDetails["gcc"] = gccPath
			details["gcc"] = gccPath
		}
		if gxxPath != "" {
			instDetails["g++"] = gxxPath
			details["g++"] = gxxPath
		}
		installs = append(installs, domain.Installation{
			ID:         core.InstallationID(providerID, canonicalKey(binDir, exe, string(familyGCC))),
			Provider:   providerID,
			Name:       "GCC",
			Version:    versionOrUnknown(version),
			RawVersion: raw,
			Path:       fallbackPath(binDir, exe),
			Executable: exe,
			Source:     p.compilerSource(osName, binDir),
			Managed:    managedPath(rt, binDir, exe),
			Active:     true,
			Activation: activationForBinDir(binDir),
			Details:    instDetails,
		})
	}

	// Clang family from PATH.
	clangPath := lookPath(rt, "clang")
	clangxxPath := lookPath(rt, "clang++")
	if clangPath != "" || clangxxPath != "" {
		exe := clangPath
		if exe == "" {
			exe = clangxxPath
		}
		version, raw := probeCompiler(ctx, rt, "clang", exe)
		if version == "" && clangPath != "" && clangxxPath != "" {
			if v2, r2 := probeCompiler(ctx, rt, "clang", clangxxPath); v2 != "" {
				version, raw = v2, r2
			}
		}
		if version == "" {
			issues = append(issues, "无法解析 Clang 版本信息")
		}
		binDir := dirOf(exe)
		instDetails := map[string]string{"family": string(familyClang), "binDir": binDir, "compiler": exe}
		if clangPath != "" {
			instDetails["clang"] = clangPath
			details["clang"] = clangPath
		}
		if clangxxPath != "" {
			instDetails["clang++"] = clangxxPath
			details["clang++"] = clangxxPath
		}
		installs = append(installs, domain.Installation{
			ID:         core.InstallationID(providerID, canonicalKey(binDir, exe, string(familyClang))),
			Provider:   providerID,
			Name:       "Clang",
			Version:    versionOrUnknown(version),
			RawVersion: raw,
			Path:       fallbackPath(binDir, exe),
			Executable: exe,
			Source:     p.compilerSource(osName, binDir),
			Managed:    managedPath(rt, binDir, exe),
			Active:     true,
			Activation: activationForBinDir(binDir),
			Details:    instDetails,
		})
	}

	// cl.exe on PATH on Windows. If vswhere did not find MSVC, expose the
	// PATH-resolved cl.exe as a standalone MSVC installation.
	if osName == "windows" {
		if clPath := lookPath(rt, "cl"); clPath != "" && !msvcAdded {
			version, raw := probeCompiler(ctx, rt, "msvc", clPath)
			binDir := dirOf(clPath)
			var act *domain.Activation
			if binDir != "" {
				act = &domain.Activation{
					PathDirs: []string{binDir},
					Notes:    []string{"cl.exe 仍依赖 Developer Command Prompt 或 vcvars64.bat 设置的 INCLUDE/LIB 环境变量。"},
				}
			}
			instDetails := map[string]string{"family": string(familyMSVC), "binDir": binDir, "cl": clPath}
			installs = append(installs, domain.Installation{
				ID:         core.InstallationID(providerID, canonicalKey(binDir, clPath, string(familyMSVC))),
				Provider:   providerID,
				Name:       "MSVC Build Tools",
				Version:    versionOrUnknown(version),
				RawVersion: raw,
				Path:       fallbackPath(binDir, clPath),
				Executable: clPath,
				Source:     "path",
				Managed:    managedPath(rt, binDir, clPath),
				Active:     true,
				Activation: act,
				Details:    instDetails,
				Notes:      []string{"检测到 cl.exe 位于 PATH；如缺少头文件或库，请在 Developer Command Prompt 中运行或先执行 vcvars64.bat。"},
			})
			details["cl"] = clPath
			if version == "" {
				issues = append(issues, "无法解析 MSVC cl.exe 版本信息")
			}
			addTool("cl", "cl", "compiler", versionOrUnknown(version), clPath, "")
		}
	}

	// Manually configured compiler directories.
	if len(rt.ScanDirs(providerID)) > 0 {
		installs, issues = p.detectCustomCompilers(ctx, rt, osName, installs, issues)
	}

	// Build tools from PATH.
	for _, spec := range buildToolSpecs {
		if seenTools[spec.command] {
			continue
		}
		exe := lookPath(rt, spec.command)
		if exe == "" {
			continue
		}
		res := runExec(ctx, rt, exe, spec.args, compilerProbeTimeout)
		line := firstLine(res.Stdout)
		if line == "" {
			line = firstLine(res.Stderr)
		}
		version := ""
		if spec.versionRe != nil {
			if m := spec.versionRe.FindStringSubmatch(combinedOutput(res)); len(m) == 2 {
				version = m[1]
			}
		} else {
			version = versionFromLine(line)
		}
		addTool(spec.command, spec.name, spec.kind, version, exe, spec.installProvider)
	}

	if err := ctx.Err(); err != nil {
		det.Error = err.Error()
		return det, err
	}

	sort.SliceStable(installs, func(i, j int) bool {
		a, b := installs[i], installs[j]
		if a.Name != b.Name {
			return a.Name < b.Name
		}
		if a.Version != b.Version {
			return compareVersions(a.Version, b.Version) < 0
		}
		if a.Path != b.Path {
			return a.Path < b.Path
		}
		return a.ID < b.ID
	})
	sort.SliceStable(tools, func(i, j int) bool {
		if tools[i].Name != tools[j].Name {
			return tools[i].Name < tools[j].Name
		}
		if tools[i].Path != tools[j].Path {
			return tools[i].Path < tools[j].Path
		}
		return tools[i].ID < tools[j].ID
	})

	det.Found = len(installs) > 0
	for _, inst := range installs {
		if det.ActiveID == "" && inst.Active {
			det.ActiveID = inst.ID
		}
	}
	det.Installations = installs
	det.Tools = tools
	if len(details) > 0 {
		det.Details = details
	}
	if len(toolDetails) > 0 {
		if det.Details == nil {
			det.Details = map[string]string{}
		}
		for k, v := range toolDetails {
			det.Details[k] = v
		}
	}
	if len(issues) > 0 {
		det.Issues = issues
	}
	return det, nil
}

func activationForBinDir(binDir string) *domain.Activation {
	if binDir == "" {
		return nil
	}
	return &domain.Activation{PathDirs: []string{binDir}}
}

func fallbackPath(binDir, exe string) string {
	if binDir != "" {
		return binDir
	}
	return exe
}

// dirOf returns the directory containing exe, or "" for a bare command name.
func dirOf(exe string) string {
	if exe == "" {
		return ""
	}
	d := filepath.Dir(exe)
	if d == "." && !strings.ContainsAny(exe, `/\`) {
		return ""
	}
	return d
}

func canonicalKey(binDir, exe, family string) string {
	base := binDir
	if base == "" {
		base = exe
	}
	return core.CanonicalPath(base) + "#" + family
}

func managedPath(rt *core.Runtime, path, fallbackExe string) bool {
	if rt == nil || strings.TrimSpace(rt.Paths.ManagedDir) == "" {
		return false
	}
	target := path
	if target == "" {
		target = fallbackExe
	}
	if target == "" {
		return false
	}
	return core.IsWithin(rt.Paths.ManagedDir, target)
}

func versionOrUnknown(v string) string {
	if strings.TrimSpace(v) == "" {
		return unknownVersion
	}
	return v
}

// compilerSource labels PATH-resolved system compilers separately from
// user-installed toolchains.
func (p *Provider) compilerSource(osName, binDir string) string {
	if osName == "windows" {
		return "path"
	}
	// Normalize separators so fake Unix paths still classify as system paths
	// when planning branches are tested on Windows.
	norm := filepath.ToSlash(binDir)
	norm = strings.ReplaceAll(norm, "\\", "/")
	norm = strings.ToLower(strings.TrimRight(norm, "/"))
	switch norm {
	case "/usr/bin", "/bin", "/usr/local/bin", "/usr/sbin", "/sbin":
		return "system"
	}
	return "path"
}

// probeCompiler runs the version probe for one compiler and returns the parsed
// version together with the raw first line of output.
func probeCompiler(ctx context.Context, rt *core.Runtime, family, exe string) (version, raw string) {
	var args []string
	if family != string(familyMSVC) {
		args = []string{"--version"}
	}
	res := runExec(ctx, rt, exe, args, compilerProbeTimeout)
	first := firstLine(res.Stdout)
	if first == "" {
		first = firstLine(res.Stderr)
	}
	switch family {
	case string(familyGCC):
		version = parseGCCVersion(first)
	case string(familyClang):
		version = parseClangVersion(first)
	case string(familyMSVC):
		version = parseCLVersion(combinedOutput(res))
	}
	return version, first
}

func combinedOutput(res core.ExecResult) string {
	stdout := res.Stdout
	stderr := res.Stderr
	switch {
	case strings.TrimSpace(stdout) == "":
		return stderr
	case strings.TrimSpace(stderr) == "":
		return stdout
	default:
		return stdout + "\n" + stderr
	}
}

func firstLine(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	for _, line := range strings.Split(s, "\n") {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func versionFromLine(line string) string {
	return dottedVersionRe.FindString(line)
}

// parseGCCVersion extracts the version from the first line of `gcc --version`.
func parseGCCVersion(line string) string {
	return dottedVersionRe.FindString(line)
}

// parseClangVersion extracts the version from the first line of `clang --version`.
func parseClangVersion(line string) string {
	if m := clangVersionRe.FindStringSubmatch(line); len(m) == 2 {
		return m[1]
	}
	return dottedVersionRe.FindString(line)
}

// parseCLVersion extracts "Version x.y.z" from combined cl.exe output.
func parseCLVersion(output string) string {
	if m := clVersionRe.FindStringSubmatch(output); len(m) == 2 {
		return strings.TrimRight(m[1], ".")
	}
	return ""
}

type msvcDetection struct {
	ok          bool
	inst        domain.Installation
	toolset     string
	clPath      string
	msbuildPath string
}

func (p *Provider) detectMSVC(ctx context.Context, rt *core.Runtime) msvcDetection {
	vswhere := p.locateVswhere(rt)
	if vswhere == "" {
		return msvcDetection{}
	}
	res := runExec(ctx, rt, vswhere, []string{
		"-latest",
		"-products", "*",
		"-requires", "Microsoft.VisualStudio.Component.VC.Tools.x86.x64",
		"-property", "installationPath",
	}, vswhereTimeout)
	vsInstall := firstLine(res.Stdout)
	if vsInstall == "" {
		return msvcDetection{}
	}
	vsInstall = strings.Trim(strings.TrimSpace(vsInstall), `"`)
	vsInstall = filepath.Clean(vsInstall)
	if !dirExists(vsInstall) {
		return msvcDetection{}
	}
	toolset, clPath, hostArch, ok := newestMSVCToolset(vsInstall)
	if !ok {
		return msvcDetection{}
	}
	msbuildPath := findVSMSBuild(vsInstall)
	vcvars := joinWindowsPath(vsInstall, "VC", "Auxiliary", "Build", "vcvars64.bat")
	inst := domain.Installation{
		ID:         core.InstallationID(providerID, core.CanonicalPath(vsInstall)+"#msvc"),
		Provider:   providerID,
		Name:       "MSVC Build Tools",
		Version:    toolset,
		Path:       vsInstall,
		Executable: clPath,
		Source:     "msvc",
		Managed:    managedPath(rt, vsInstall, ""),
		Active:     false,
		Details: map[string]string{
			"family":      string(familyMSVC),
			"vsInstall":   vsInstall,
			"msvcToolset": toolset,
			"hostArch":    hostArch,
			"cl":          clPath,
			"vcvars":      vcvars,
		},
		Notes: []string{
			"MSVC 需要在 Developer Command Prompt（或先运行 vcvars64.bat）中才能获得完整的 INCLUDE/LIB 环境变量。",
			"Lambda 不会修改 Visual Studio 的安装内容或系统级环境变量。",
		},
	}
	return msvcDetection{
		ok:          true,
		inst:        inst,
		toolset:     toolset,
		clPath:      clPath,
		msbuildPath: msbuildPath,
	}
}

// locateVswhere searches the standard Visual Studio Installer locations for
// vswhere.exe. System environment variables resolve through rt.Getenv (or a
// test override); when the real environment does not expose ProgramFiles the
// documented default C:\Program Files (x86) is used.
func (p *Provider) locateVswhere(rt *core.Runtime) string {
	if p.vswherePath != "" {
		return p.vswherePath
	}
	var roots []string
	seen := map[string]bool{}
	add := func(v string) {
		v = strings.TrimSpace(v)
		if v == "" {
			return
		}
		key := core.CanonicalPath(v)
		if seen[key] {
			return
		}
		seen[key] = true
		roots = append(roots, v)
	}
	injected := p.env != nil
	add(p.getenv(rt, "ProgramFiles(x86)"))
	add(p.getenv(rt, "ProgramFiles"))
	if !injected && len(roots) == 0 {
		add(`C:\Program Files (x86)`)
		add(`C:\Program Files`)
	}
	for _, root := range roots {
		candidate := filepath.Join(root, "Microsoft Visual Studio", "Installer", "vswhere.exe")
		if fileExists(candidate) {
			return candidate
		}
	}
	return ""
}

// newestMSVCToolset finds the newest VC\Tools\MSVC\<version> directory that
// contains cl.exe, preferring the 64-bit host/target layout.
func newestMSVCToolset(vsInstall string) (version, clPath, hostArch string, ok bool) {
	root := filepath.Join(vsInstall, "VC", "Tools", "MSVC")
	entries, err := os.ReadDir(root)
	if err != nil {
		return "", "", "", false
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() {
			names = append(names, entry.Name())
		}
	}
	sort.Slice(names, func(i, j int) bool {
		if cmp := compareVersions(names[i], names[j]); cmp != 0 {
			return cmp > 0
		}
		return names[i] > names[j]
	})
	hosts := []struct {
		dir  string
		arch string
	}{
		{filepath.Join("Hostx64", "x64"), "x64"},
		{filepath.Join("Hostx86", "x64"), "x64 (Hostx86)"},
		{filepath.Join("Hostx64", "x86"), "x86"},
	}
	for _, name := range names {
		for _, host := range hosts {
			candidate := filepath.Join(root, name, "bin", host.dir, "cl.exe")
			if fileExists(candidate) {
				return name, candidate, host.arch, true
			}
		}
	}
	return "", "", "", false
}

func findVSMSBuild(vsInstall string) string {
	relatives := []string{
		filepath.Join("MSBuild", "Current", "Bin", "amd64", "MSBuild.exe"),
		filepath.Join("MSBuild", "Current", "Bin", "MSBuild.exe"),
		filepath.Join("MSBuild", "15.0", "Bin", "MSBuild.exe"),
	}
	for _, rel := range relatives {
		candidate := filepath.Join(vsInstall, rel)
		if fileExists(candidate) {
			return candidate
		}
	}
	return ""
}

func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

func dirExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

func compareVersions(a, b string) int {
	pa := numericParts(a)
	pb := numericParts(b)
	n := len(pa)
	if len(pb) > n {
		n = len(pb)
	}
	for i := 0; i < n; i++ {
		var va, vb int
		if i < len(pa) {
			va = pa[i]
		}
		if i < len(pb) {
			vb = pb[i]
		}
		if va < vb {
			return -1
		}
		if va > vb {
			return 1
		}
	}
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	default:
		return 0
	}
}

func numericParts(v string) []int {
	tokens := strings.FieldsFunc(v, func(r rune) bool { return r < '0' || r > '9' })
	parts := make([]int, 0, len(tokens))
	for _, token := range tokens {
		if n, err := strconv.Atoi(token); err == nil {
			parts = append(parts, n)
		}
	}
	return parts
}

// familyOf classifies an installation using explicit details first and then
// heuristics over its name, source, executable and path.
func familyOf(inst domain.Installation) compilerFamily {
	if inst.Details != nil {
		switch strings.ToLower(strings.TrimSpace(inst.Details["family"])) {
		case "gcc", "mingw":
			return familyGCC
		case "clang", "llvm":
			return familyClang
		case "msvc":
			return familyMSVC
		}
	}
	exe := strings.ToLower(filepath.Base(inst.Executable))
	switch exe {
	case "gcc", "gcc.exe", "g++", "g++.exe", "mingw32-gcc.exe":
		return familyGCC
	case "clang", "clang++", "clang.exe", "clang++.exe":
		return familyClang
	case "cl", "cl.exe":
		return familyMSVC
	}
	haystack := strings.ToLower(strings.Join([]string{inst.Name, inst.Source, inst.Path, inst.Executable}, " "))
	switch {
	case strings.Contains(haystack, "clang") || strings.Contains(haystack, "llvm"):
		return familyClang
	case strings.Contains(haystack, "msvc") || strings.Contains(haystack, "visual studio") || strings.Contains(haystack, "build tools"):
		return familyMSVC
	case strings.Contains(haystack, "gcc") || strings.Contains(haystack, "g++") || strings.Contains(haystack, "mingw") || strings.Contains(haystack, "msys"):
		return familyGCC
	}
	return familyUnknown
}
