package gittools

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
	fromPath   bool
	probeIssue string
}

type toolRoot struct {
	root   string
	source string
}

// Detect probes managed installations, PATH and common install locations
// without mutating anything.
func (p *Provider) Detect(ctx context.Context, rt *core.Runtime) (domain.Detection, error) {
	det := domain.Detection{
		Provider:      p.spec.id,
		Installations: []domain.Installation{},
	}
	if rt == nil {
		det.ScannedAt = time.Now()
		det.Error = "缺少运行时"
		return det, nil
	}
	det.ScannedAt = rt.NowTime()
	if err := ctx.Err(); err != nil {
		return det, err
	}
	goos := goosOf(rt)
	issues := []string{}
	candidates := make([]toolCandidate, 0, 8)
	seenRoots := map[string]bool{}

	// 1. Managed installations under <ManagedDir>/<id>/<version>.
	if rootDir, err := managedRootFor(rt, p.spec.id); err == nil {
		for i, name := range readSubdirNames(rootDir) {
			if i >= maxManagedEntries {
				break
			}
			dir := filepath.Join(rootDir, name)
			exe := firstExecutableInRoot(p.spec.id, goos, dir)
			if exe == "" {
				continue
			}
			c := p.inspectExecutable(ctx, rt, dir, exe, sourceManaged)
			if c.version == unknownVer {
				if fallback := versionFromDirName(name); fallback != "" {
					c.version = fallback
				}
			}
			candidates = append(candidates, c)
			if key := canonicalKey(dir); key != "" {
				seenRoots[key] = true
			}
		}
	}

	// 2. The executable currently on PATH (kept ahead of common roots so the
	// resolved executable and activation directory reflect what shells use).
	pathExe := resolvePath(lookPathCommand(rt, p.spec.command))
	pathRoot := ""
	if pathExe != "" {
		pathRoot = rootFromExecutable(p.spec.id, goos, pathExe)
		c := p.inspectExecutable(ctx, rt, pathRoot, pathExe, sourcePath)
		c.fromPath = true
		candidates = append(candidates, c)
		if key := canonicalKey(pathRoot); key != "" {
			seenRoots[key] = true
		}
	}

	// 3. Common per-user and system install locations. Roots already probed
	// above are skipped so the same executable is not launched twice.
	for _, loc := range p.commonRoots(rt) {
		if ctx.Err() != nil {
			break
		}
		root := cleanAbs(loc.root)
		if root == "" {
			continue
		}
		rootKey := canonicalKey(root)
		if rootKey != "" && seenRoots[rootKey] {
			continue
		}
		exe := firstExecutableInRoot(p.spec.id, goos, root)
		if exe == "" {
			continue
		}
		candidates = append(candidates, p.inspectExecutable(ctx, rt, root, exe, loc.source))
		if rootKey != "" {
			seenRoots[rootKey] = true
		}
	}
	if err := ctx.Err(); err != nil {
		return det, err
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
		det.ActiveID = activeID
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

func (p *Provider) inspectExecutable(ctx context.Context, rt *core.Runtime, root, exe, source string) toolCandidate {
	root = cleanAbs(root)
	exe = cleanAbs(exe)
	c := toolCandidate{root: root, exe: exe, source: source}
	probeCtx, cancel := withContextTimeout(ctx, probeTimeout)
	exec := core.Executor(core.NoopExecutor{})
	if rt != nil && rt.Exec != nil {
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
		if fallback := versionFromDirName(filepath.Base(root)); fallback != "" {
			c.version = fallback
		} else {
			c.version = unknownVer
		}
		detail := strings.TrimSpace(errString(err))
		if detail == "" {
			detail = raw
		}
		if detail != "" {
			c.probeIssue = fmt.Sprintf("无法解析 %s 的版本信息（%s）：%s", p.spec.name, exe, detail)
		} else {
			c.probeIssue = fmt.Sprintf("无法解析 %s 的版本信息（%s）", p.spec.name, exe)
		}
		return c
	}
	c.version = version
	return c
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
	if p.spec.id == domain.ProviderGit && managed && isWindows(goosOf(rt)) {
		inst.Notes = append(inst.Notes, "Windows 上由 Lambda 安装的是官方 Git for Windows（MinGit）便携包，不包含 Git Bash 等桌面组件。")
	}
	return inst
}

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
			if (out[idx].version == unknownVer || out[idx].version == "") && c.version != "" && c.version != unknownVer {
				out[idx].version = c.version
				out[idx].rawVersion = c.rawVersion
				out[idx].probeIssue = ""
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
	case "scoop":
		return 2
	case "homebrew":
		return 3
	case "xcode":
		return 4
	case "program-files":
		return 5
	case "system":
		return 6
	case "common":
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
	localAppData := ""
	if goos == "windows" {
		for _, key := range []string{"ProgramFiles", "PROGRAMFILES", "ProgramW6432"} {
			if v := strings.TrimSpace(rt.Getenv(key)); v != "" {
				programFiles = appendUniquePath(programFiles, v)
			}
		}
		if len(programFiles) == 0 && home != "" {
			programFiles = append(programFiles, filepath.Join(home, "Program Files"))
		}
		localAppData = strings.TrimSpace(rt.Getenv("LOCALAPPDATA"))
		if localAppData == "" {
			localAppData = strings.TrimSpace(rt.Getenv("LocalAppData"))
		}
		if localAppData == "" && home != "" {
			localAppData = filepath.Join(home, "AppData", "Local")
		}
	}
	out := []toolRoot{}
	add := func(root, source string) {
		root = strings.TrimSpace(root)
		if root != "" {
			out = append(out, toolRoot{root: root, source: source})
		}
	}
	addScoop := func(name string) {
		if home != "" {
			add(filepath.Join(home, "scoop", "apps", name, "current"), "scoop")
		}
	}
	addUnixCommon := func() {
		add("/opt/homebrew", "homebrew")
		add("/home/linuxbrew/.linuxbrew", "homebrew")
		if home != "" {
			add(filepath.Join(home, ".linuxbrew"), "homebrew")
			add(filepath.Join(home, ".local"), "common")
		}
		add("/usr/local", "system")
		add("/usr", "system")
	}

	switch p.spec.id {
	case domain.ProviderGit:
		switch goos {
		case "windows":
			for _, pf := range programFiles {
				add(filepath.Join(pf, "Git"), "program-files")
			}
			if localAppData != "" {
				add(filepath.Join(localAppData, "Programs", "Git"), "common")
			}
			addScoop("git")
			drive := strings.TrimSpace(rt.Getenv("SystemDrive"))
			if drive == "" {
				drive = "C:"
			}
			add(filepath.Join(drive+string(filepath.Separator), "Git"), "common")
		case "darwin":
			add("/Applications/Xcode.app/Contents/Developer/usr", "xcode")
			add("/Library/Developer/CommandLineTools/usr", "xcode")
			addUnixCommon()
			add("/opt/local", "common")
		default:
			addUnixCommon()
		}
	case domain.ProviderGitHubCLI:
		switch goos {
		case "windows":
			for _, pf := range programFiles {
				add(filepath.Join(pf, "GitHub CLI"), "program-files")
			}
			if localAppData != "" {
				add(filepath.Join(localAppData, "Programs", "GitHub CLI"), "common")
			}
			addScoop("gh")
		default:
			addUnixCommon()
		}
	case domain.ProviderGitLFS:
		switch goos {
		case "windows":
			for _, pf := range programFiles {
				add(filepath.Join(pf, "Git"), "program-files")
				add(filepath.Join(pf, "Git LFS"), "program-files")
			}
			if localAppData != "" {
				add(filepath.Join(localAppData, "Programs", "Git"), "common")
			}
			addScoop("git")
		default:
			addUnixCommon()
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

// versionFromDirName extracts a version from a managed version directory or a
// typical tool directory name such as "git-2.47.1" or "2.56.1.2".
func versionFromDirName(name string) string {
	name = strings.TrimSpace(name)
	if name == "" || len(name) > 80 {
		return ""
	}
	lower := strings.ToLower(name)
	for _, prefix := range []string{"git-lfs-", "git-", "gh_", "gh-"} {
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
