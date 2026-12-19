package java

import (
	"context"
	"errors"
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

var (
	javacVersionRe  = regexp.MustCompile(`(?i)javac\s+([0-9][^\s]*)`)
	jarVersionRe    = regexp.MustCompile(`(?i)jar\s+([0-9][^\s]*)`)
	jshellVersionRe = regexp.MustCompile(`(?i)jshell\s+([0-9][^\s]*)`)
	mavenVersionRe  = regexp.MustCompile(`Apache Maven\s+([0-9][0-9.]*)`)
	gradleVersionRe = regexp.MustCompile(`Gradle\s+([0-9][0-9.]*)`)
)

type javaCandidate struct {
	home   string
	source string
}

// Detect performs a read-only scan for JDK installations and related tools.
func (p *Provider) Detect(ctx context.Context, rt *core.Runtime) (domain.Detection, error) {
	goos := goosOf(rt)
	det := domain.Detection{
		Provider:      providerID,
		Installations: []domain.Installation{},
		Details:       map[string]string{},
		ScannedAt:     rt.NowTime(),
	}
	if err := ctx.Err(); err != nil {
		return det, err
	}

	pathJava := lookPathTool(rt, "java")
	pathJavaHome := homeFromJavaExecutable(pathJava)
	pathJavaKey := ""
	if pathJavaHome != "" {
		pathJavaKey = core.CanonicalPath(resolveCanonicalPath(pathJavaHome))
	}
	javaHomeEnv := strings.TrimSpace(rt.Getenv("JAVA_HOME"))

	candidates := collectJavaCandidates(rt, pathJava)
	seen := make(map[string]bool, len(candidates))
	installations := make([]domain.Installation, 0, len(candidates))
	for _, cand := range candidates {
		if err := ctx.Err(); err != nil {
			return det, err
		}
		home := resolveCanonicalPath(cand.home)
		if home == "" {
			continue
		}
		key := core.CanonicalPath(home)
		if seen[key] {
			continue
		}
		seen[key] = true
		version, raw, ok := runJavaVersion(ctx, rt, goos, home)
		if err := ctx.Err(); err != nil {
			return det, err
		}
		if !ok {
			continue
		}
		managed := isManagedPath(rt, home)
		name := "JDK " + version
		if managed {
			name = "Temurin JDK " + version
		}
		installations = append(installations, domain.Installation{
			ID:         core.InstallationID(providerID, key),
			Provider:   providerID,
			Name:       name,
			Version:    version,
			RawVersion: raw,
			Path:       home,
			Executable: javaExecutableFor(goos, home),
			Source:     cand.source,
			Managed:    managed,
			Active:     pathJavaKey != "" && key == pathJavaKey,
			Activation: activationFor(home),
		})
	}

	sortInstallations(installations)

	var activeInst *domain.Installation
	for i := range installations {
		if installations[i].Active {
			activeInst = &installations[i]
			break
		}
	}

	javaHomeValid := false
	if javaHomeEnv != "" {
		javaHomeKey := core.CanonicalPath(resolveCanonicalPath(javaHomeEnv))
		for i := range installations {
			if core.CanonicalPath(installations[i].Path) == javaHomeKey || core.SamePath(installations[i].Path, javaHomeEnv) {
				javaHomeValid = true
				break
			}
		}
	}

	if javaHomeEnv != "" && !javaHomeValid {
		det.Issues = append(det.Issues, fmt.Sprintf("JAVA_HOME 指向的目录无效或缺少可用的 JDK：%s", javaHomeEnv))
	}
	if javaHomeEnv != "" && pathJavaHome != "" && !core.SamePath(pathJavaHome, javaHomeEnv) {
		det.Issues = append(det.Issues, fmt.Sprintf("PATH 中的 java 指向 %s，与 JAVA_HOME（%s）不一致", pathJavaHome, javaHomeEnv))
	}

	det.Found = len(installations) > 0
	det.Installations = installations

	det.Details["detected"] = strconv.Itoa(len(installations))
	if pathJava != "" {
		det.Details["pathJava"] = pathJava
		if pathJavaHome != "" {
			det.Details["pathJavaHome"] = pathJavaHome
		}
	}
	if javaHomeEnv != "" {
		det.Details["javaHome"] = javaHomeEnv
		det.Details["javaHomeValid"] = formatBool(javaHomeValid)
	}
	if activeInst != nil {
		det.ActiveID = activeInst.ID
		det.Details["activeVersion"] = activeInst.Version
	}
	det.Details["mavenRepository"] = mavenRepositoryDir(rt)

	baseJDK := ""
	if activeInst != nil {
		baseJDK = activeInst.Path
	} else if selected := selectedJDKHome(rt); selected != "" {
		baseJDK = selected
	}
	tools, err := detectTools(ctx, rt, goos, baseJDK)
	if err != nil {
		return det, err
	}
	det.Tools = tools
	return det, nil
}

func collectJavaCandidates(rt *core.Runtime, pathJava string) []javaCandidate {
	goos := goosOf(rt)
	home := strings.TrimSpace(rt.Paths.Home)
	var candidates []javaCandidate
	add := func(dir, source string) {
		dir = strings.TrimSpace(dir)
		if dir != "" {
			candidates = append(candidates, javaCandidate{home: dir, source: source})
		}
	}

	// 1. Lambda-managed installations.
	if root, err := managedRootDir(rt); err == nil {
		for _, dir := range globCandidateDirs(filepath.Join(root, "*"), goos) {
			add(dir, sourceManaged)
		}
	}

	// 2. `java` currently on PATH.
	if pathHome := homeFromJavaExecutable(pathJava); pathHome != "" {
		add(pathHome, sourcePath)
	}

	// 3. JAVA_HOME.
	if javaHome := strings.TrimSpace(rt.Getenv("JAVA_HOME")); javaHome != "" {
		add(javaHome, sourceJavaHome)
	}

	// 3b. Manually configured detection directories.
	for _, raw := range rt.ScanDirs(providerID) {
		addCustomJavaCandidates(raw, goos, add)
	}

	// 4. SDKMAN candidates (scanned on every OS).
	if home != "" {
		for _, dir := range globCandidateDirs(filepath.Join(home, ".sdkman", "candidates", "java", "*"), goos) {
			add(dir, sourceSDKMAN)
		}
	}

	// 5. Platform-specific common install locations.
	switch goos {
	case "windows":
		programFiles := uniquePaths(
			rt.Getenv("ProgramFiles"),
			rt.Getenv("PROGRAMFILES"),
			rt.Getenv("ProgramW6432"),
		)
		if len(programFiles) == 0 && home != "" {
			programFiles = append(programFiles, filepath.Join(home, "Program Files"))
		}
		for _, pf := range programFiles {
			patterns := []string{
				filepath.Join(pf, "Java", "*"),
				filepath.Join(pf, "Eclipse Adoptium", "*"),
				filepath.Join(pf, "Microsoft", "jdk-*"),
				filepath.Join(pf, "Zulu", "*"),
				filepath.Join(pf, "Amazon Corretto", "*"),
			}
			for _, pattern := range patterns {
				for _, dir := range globCandidateDirs(pattern, goos) {
					add(dir, sourceSystem)
				}
			}
		}
		localAppData := strings.TrimSpace(rt.Getenv("LOCALAPPDATA"))
		if localAppData == "" {
			localAppData = strings.TrimSpace(rt.Getenv("LocalAppData"))
		}
		if localAppData == "" && home != "" {
			localAppData = filepath.Join(home, "AppData", "Local")
		}
		if localAppData != "" {
			patterns := []string{
				filepath.Join(localAppData, "Programs", "Eclipse Adoptium", "*"),
				filepath.Join(localAppData, "Programs", "Microsoft", "jdk-*"),
			}
			for _, pattern := range patterns {
				for _, dir := range globCandidateDirs(pattern, goos) {
					add(dir, sourceSystem)
				}
			}
		}
	case "darwin":
		for _, dir := range globCandidateDirs("/Library/Java/JavaVirtualMachines/*/Contents/Home", goos) {
			add(dir, sourceSystem)
		}
	case "linux":
		for _, dir := range globCandidateDirs("/usr/lib/jvm/*", goos) {
			add(dir, sourceSystem)
		}
		if home != "" {
			for _, dir := range globCandidateDirs(filepath.Join(home, ".jabba", "jdk", "*"), goos) {
				add(dir, sourceSystem)
			}
		}
	}
	return candidates
}

// addCustomJavaCandidates expands a manually configured directory into JDK
// homes. It accepts a JDK home, its bin directory, or a directory containing
// JDK homes one level below it.
func addCustomJavaCandidates(raw, goos string, add func(dir, source string)) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return
	}
	if abs, err := filepath.Abs(raw); err == nil {
		raw = filepath.Clean(abs)
	}
	exe := exeName(goos, "java")
	hasJava := func(home string) bool {
		info, err := os.Stat(filepath.Join(home, "bin", exe))
		return err == nil && !info.IsDir()
	}
	if hasJava(raw) {
		add(raw, sourceCustom)
		return
	}
	if strings.EqualFold(filepath.Base(raw), "bin") {
		if parent := filepath.Dir(raw); hasJava(parent) {
			add(parent, sourceCustom)
			return
		}
	}
	entries, err := os.ReadDir(raw)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if !entry.IsDir() || strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		child := filepath.Join(raw, entry.Name())
		if hasJava(child) {
			add(child, sourceCustom)
		}
	}
}

// globCandidateDirs expands a glob and keeps directories that contain the
// platform java executable under bin/.
func globCandidateDirs(pattern, goos string) []string {
	matches, err := filepath.Glob(pattern)
	if err != nil || len(matches) == 0 {
		return nil
	}
	sort.Strings(matches)
	exe := exeName(goos, "java")
	dirs := make([]string, 0, len(matches))
	for _, match := range matches {
		info, err := os.Stat(match)
		if err != nil || !info.IsDir() {
			continue
		}
		exeInfo, err := os.Stat(filepath.Join(match, "bin", exe))
		if err != nil || exeInfo.IsDir() {
			continue
		}
		dirs = append(dirs, match)
	}
	return dirs
}

func uniquePaths(values ...string) []string {
	seen := make(map[string]bool, len(values))
	out := make([]string, 0, len(values))
	for _, v := range values {
		v = strings.TrimSpace(v)
		if v == "" {
			continue
		}
		key := core.CanonicalPath(v)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, v)
	}
	return out
}

func sortInstallations(installs []domain.Installation) {
	sort.SliceStable(installs, func(i, j int) bool {
		a, b := installs[i], installs[j]
		if a.Active != b.Active {
			return a.Active
		}
		if a.Managed != b.Managed {
			return a.Managed
		}
		if cmp := compareVersions(a.Version, b.Version); cmp != 0 {
			return cmp > 0
		}
		if pa, pb := core.CanonicalPath(a.Path), core.CanonicalPath(b.Path); pa != pb {
			return pa < pb
		}
		return a.ID < b.ID
	})
}

func versionSegments(v string) []int64 {
	var segments []int64
	for i := 0; i < len(v); {
		if v[i] >= '0' && v[i] <= '9' {
			start := i
			for i < len(v) && v[i] >= '0' && v[i] <= '9' {
				i++
			}
			n, err := strconv.ParseInt(v[start:i], 10, 64)
			if err != nil {
				n = 0
			}
			segments = append(segments, n)
			continue
		}
		i++
	}
	return segments
}

// compareVersions returns -1, 0 or 1 comparing numeric components, with longer
// numeric sequences (for example build metadata "+11") sorting higher.
func compareVersions(a, b string) int {
	na, nb := normalizeVersion(a), normalizeVersion(b)
	sa, sb := versionSegments(na), versionSegments(nb)
	n := len(sa)
	if len(sb) < n {
		n = len(sb)
	}
	for i := 0; i < n; i++ {
		if sa[i] != sb[i] {
			if sa[i] < sb[i] {
				return -1
			}
			return 1
		}
	}
	if len(sa) != len(sb) {
		if len(sa) < len(sb) {
			return -1
		}
		return 1
	}
	return strings.Compare(na, nb)
}

type jdkToolSpec struct {
	id   string
	kind string
	args []string
	re   *regexp.Regexp
}

type buildToolSpec struct {
	id              string
	name            string
	args            []string
	re              *regexp.Regexp
	installProvider string
}

func detectTools(ctx context.Context, rt *core.Runtime, goos, baseJDK string) ([]domain.Tool, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	tools := make([]domain.Tool, 0, 5)
	jdkTools := []jdkToolSpec{
		{id: "javac", kind: "compiler", args: []string{"-version"}, re: javacVersionRe},
		{id: "jar", kind: "packager", args: []string{"--version"}, re: jarVersionRe},
		{id: "jshell", kind: "repl", args: []string{"--version"}, re: jshellVersionRe},
	}
	for _, spec := range jdkTools {
		tool, ok := detectJDKTool(ctx, rt, goos, baseJDK, spec)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if ok {
			tools = append(tools, tool)
		}
	}
	buildTools := []buildToolSpec{
		{id: "mvn", name: "Apache Maven", args: []string{"-version"}, re: mavenVersionRe, installProvider: domain.ProviderMaven},
		{id: "gradle", name: "Gradle", args: []string{"--version"}, re: gradleVersionRe, installProvider: domain.ProviderGradle},
	}
	for _, spec := range buildTools {
		tool, ok := detectBuildTool(ctx, rt, goos, baseJDK, spec)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if ok {
			tools = append(tools, tool)
		}
	}
	return tools, nil
}

func parseToolVersion(output string, re *regexp.Regexp) string {
	if m := re.FindStringSubmatch(output); len(m) == 2 {
		return normalizeVersion(m[1])
	}
	return ""
}

// detectJDKTool prefers the active/selected JDK's bin directory and falls back
// to PATH when the tool is missing there.
func detectJDKTool(ctx context.Context, rt *core.Runtime, goos, baseJDK string, spec jdkToolSpec) (domain.Tool, bool) {
	if rt == nil || rt.Exec == nil {
		return domain.Tool{}, false
	}
	try := func(command string) (tool domain.Tool, found bool, retry bool) {
		if command == "" {
			return domain.Tool{}, false, true
		}
		res, err := rt.Exec.Run(ctx, core.ExecRequest{
			Command: command,
			Args:    spec.args,
			Timeout: toolTimeout,
		})
		output := combineOutput(res.Stdout, res.Stderr)
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, context.DeadlineExceeded) || res.Duration >= toolTimeout {
				return domain.Tool{}, false, false
			}
			if strings.TrimSpace(output) == "" {
				// Executable missing or failed without output; let the caller
				// try the PATH fallback.
				return domain.Tool{}, false, true
			}
		}
		return domain.Tool{
			ID:       spec.id,
			Name:     spec.id,
			Kind:     spec.kind,
			Version:  parseToolVersion(output, spec.re),
			Path:     command,
			Provider: providerID,
		}, true, false
	}

	if strings.TrimSpace(baseJDK) != "" {
		candidate := toolExecutable(goos, baseJDK, spec.id)
		tool, found, retry := try(candidate)
		if found {
			return tool, true
		}
		if !retry {
			return domain.Tool{}, false
		}
	}
	if path := lookPathTool(rt, spec.id); path != "" {
		if tool, found, _ := try(path); found {
			return tool, true
		}
	}
	return domain.Tool{}, false
}

func detectBuildTool(ctx context.Context, rt *core.Runtime, goos, baseJDK string, spec buildToolSpec) (domain.Tool, bool) {
	command := lookPathTool(rt, spec.id)
	if command == "" {
		return domain.Tool{}, false
	}
	res, _ := rt.Exec.Run(ctx, core.ExecRequest{
		Command: command,
		Args:    spec.args,
		Env:     envWithJDK(rt, baseJDK),
		Timeout: toolTimeout,
	})
	version := parseToolVersion(combineOutput(res.Stdout, res.Stderr), spec.re)
	return domain.Tool{
		ID:              spec.id,
		Name:            spec.name,
		Kind:            "build",
		Version:         version,
		Path:            command,
		Provider:        providerID,
		InstallProvider: spec.installProvider,
		Managed:         isManagedPath(rt, command),
	}, true
}
