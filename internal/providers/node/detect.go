package node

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
	maxManagerEntries   = 20
	versionProbeTimeout = 4 * time.Second
	npmPrefixTimeout    = 6 * time.Second
)

type nodeCandidate struct {
	root       string
	exe        string
	version    string
	rawVersion string
	source     string
	fromPath   bool
}

// Detect probes managed installations, PATH and common Node.js version
// managers without mutating anything.
func (p *Provider) Detect(ctx context.Context, rt *core.Runtime) (domain.Detection, error) {
	if rt == nil {
		return domain.Detection{
			Provider:      providerID,
			Installations: []domain.Installation{},
			Tools:         []domain.Tool{},
			Issues:        []string{},
			Error:         "缺少运行时",
			ScannedAt:     time.Now(),
		}, nil
	}
	det := domain.Detection{
		Provider:      providerID,
		Installations: []domain.Installation{},
		Tools:         []domain.Tool{},
		Issues:        []string{},
		ScannedAt:     rt.NowTime(),
	}
	if err := ctx.Err(); err != nil {
		return det, err
	}

	// Resolve the node executable currently on PATH first so PATH matches get
	// flagged active while keeping their manager source.
	pathExe := ""
	pathRoot := ""
	if found, err := rt.Exec.LookPath("node"); err == nil && strings.TrimSpace(found) != "" {
		pathExe = resolveExistingPath(found)
		if pathExe != "" {
			pathRoot = rootFromExecutable(pathExe, rt.GOOS)
		}
	}

	candidates := make([]nodeCandidate, 0, 16)
	candidates = append(candidates, p.scanManagedNodes(ctx, rt)...)
	candidates = append(candidates, p.scanNVMCandidates(ctx, rt)...)
	candidates = append(candidates, p.scanFNMCandidates(ctx, rt)...)
	candidates = append(candidates, p.scanVoltaCandidates(ctx, rt)...)
	candidates = append(candidates, p.scanSystemCandidates(ctx, rt)...)
	candidates = append(candidates, p.scanCustomCandidates(ctx, rt)...)

	if err := ctx.Err(); err != nil {
		return det, err
	}

	if pathExe != "" {
		matched := false
		exeKey := canonicalPathKey(pathExe)
		rootKey := canonicalPathKey(pathRoot)
		for i := range candidates {
			c := &candidates[i]
			if exeKey != "" && canonicalPathKey(c.exe) == exeKey {
				c.fromPath = true
				matched = true
				break
			}
			if rootKey != "" && canonicalPathKey(c.root) == rootKey {
				c.fromPath = true
				matched = true
				break
			}
			if exeKey != "" && canonicalPathKey(c.root) == exeKey {
				c.fromPath = true
				matched = true
				break
			}
		}
		if !matched {
			if c, ok := inspectNodeExecutable(ctx, rt, pathExe, pathRoot, "path"); ok {
				c.fromPath = true
				candidates = append(candidates, c)
			}
		}
	}

	merged := dedupeCandidates(candidates)
	sort.SliceStable(merged, func(i, j int) bool {
		ri, rj := sourceRank(merged[i].source), sourceRank(merged[j].source)
		if ri != rj {
			return ri < rj
		}
		if c := compareNodeVersions(merged[i].version, merged[j].version); c != 0 {
			return c > 0
		}
		return canonicalPathKey(merged[i].root) < canonicalPathKey(merged[j].root)
	})

	installations := make([]domain.Installation, 0, len(merged))
	activeID := ""
	var active *domain.Installation
	for i := range merged {
		inst := installationFromCandidate(rt, merged[i])
		installations = append(installations, inst)
		if inst.Active && activeID == "" {
			activeID = inst.ID
		}
	}
	if activeID != "" {
		for i := range installations {
			if installations[i].Active {
				active = &installations[i]
				break
			}
		}
	}

	var selected *domain.Installation
	if sel, ok := rt.Selected(providerID); ok {
		copySel := sel
		selected = &copySel
	}

	tools, details := p.detectTools(ctx, rt, active, selected)
	if err := ctx.Err(); err != nil {
		return det, err
	}

	det.Found = len(installations) > 0
	det.ActiveID = activeID
	det.Installations = installations
	det.Tools = tools
	if len(details) > 0 {
		det.Details = details
	}
	det.Issues = buildIssues(installations, tools)
	return det, nil
}

func inspectNodeExecutable(ctx context.Context, rt *core.Runtime, exe, root, source string) (nodeCandidate, bool) {
	exe = cleanAbs(exe)
	if exe == "" {
		return nodeCandidate{}, false
	}
	if strings.TrimSpace(root) == "" {
		root = rootFromExecutable(exe, rt.GOOS)
	}
	root = cleanAbs(root)
	if root == "" {
		return nodeCandidate{}, false
	}
	res, _ := rt.Exec.Run(ctx, core.ExecRequest{
		Command: exe,
		Args:    []string{"--version"},
		Timeout: versionProbeTimeout,
	})
	version := ""
	raw := ""
	if v, ok := parseNodeVersionOutput(res.Stdout); ok {
		version = v
		raw = firstNonEmptyLine(res.Stdout)
	} else if v, ok := parseNodeVersionOutput(res.Stderr); ok {
		version = v
		raw = firstNonEmptyLine(res.Stderr)
	}
	if version == "" {
		if v, ok := versionFromDirName(filepath.Base(root)); ok {
			version = v
			raw = filepath.Base(root)
		}
	}
	if version == "" {
		return nodeCandidate{}, false
	}
	return nodeCandidate{
		root:       root,
		exe:        exe,
		version:    version,
		rawVersion: raw,
		source:     source,
	}, true
}

func firstNonEmptyLine(s string) string {
	for _, raw := range strings.Split(s, "\n") {
		if line := strings.TrimSpace(raw); line != "" {
			return line
		}
	}
	return ""
}

func (p *Provider) scanManagedNodes(ctx context.Context, rt *core.Runtime) []nodeCandidate {
	if strings.TrimSpace(rt.Paths.ManagedDir) == "" {
		return nil
	}
	rootDir := managedRoot(rt)
	names := readSubdirNames(rootDir)
	out := make([]nodeCandidate, 0, len(names))
	scanned := 0
	for _, name := range names {
		if scanned >= maxManagerEntries {
			break
		}
		scanned++
		dir := filepath.Join(rootDir, name)
		exe := nodeExecutable(dir, rt.GOOS)
		if !isRegularFile(exe) {
			continue
		}
		c, ok := inspectNodeExecutable(ctx, rt, exe, dir, "managed")
		if !ok {
			continue
		}
		c.root = dir
		out = append(out, c)
	}
	return out
}

func (p *Provider) scanNVMCandidates(ctx context.Context, rt *core.Runtime) []nodeCandidate {
	goos := normalizeGOOS(rt.GOOS)
	var base string
	if goos == "windows" {
		if v := strings.TrimSpace(rt.Getenv("NVM_HOME")); v != "" {
			base = v
		} else if appData := strings.TrimSpace(rt.Getenv("APPDATA")); appData != "" {
			base = filepath.Join(appData, "nvm")
		} else if rt.Paths.Home != "" {
			base = filepath.Join(rt.Paths.Home, "AppData", "Roaming", "nvm")
		}
	} else {
		if v := strings.TrimSpace(rt.Getenv("NVM_DIR")); v != "" {
			base = v
		} else if rt.Paths.Home != "" {
			base = filepath.Join(rt.Paths.Home, ".nvm")
		}
	}
	if strings.TrimSpace(base) == "" {
		return nil
	}
	out := []nodeCandidate{}
	scanned := 0
	if goos == "windows" {
		for _, name := range readSubdirNames(base) {
			if scanned >= maxManagerEntries {
				break
			}
			scanned++
			if !strings.HasPrefix(strings.ToLower(name), "v") {
				if _, ok := versionFromDirName(name); !ok {
					continue
				}
			}
			dir := filepath.Join(base, name)
			exe := filepath.Join(dir, "node.exe")
			if !isRegularFile(exe) {
				continue
			}
			if c, ok := inspectNodeExecutable(ctx, rt, exe, dir, "nvm"); ok {
				out = append(out, c)
			}
		}
		return out
	}
	versionsDir := filepath.Join(base, "versions", "node")
	for _, name := range readSubdirNames(versionsDir) {
		if scanned >= maxManagerEntries {
			break
		}
		scanned++
		dir := filepath.Join(versionsDir, name)
		exe := filepath.Join(dir, "bin", "node")
		if !isRegularFile(exe) {
			continue
		}
		if c, ok := inspectNodeExecutable(ctx, rt, exe, dir, "nvm"); ok {
			out = append(out, c)
		}
	}
	return out
}

func (p *Provider) scanFNMCandidates(ctx context.Context, rt *core.Runtime) []nodeCandidate {
	goos := normalizeGOOS(rt.GOOS)
	var bases []string
	if env := strings.TrimSpace(rt.Getenv("FNM_DIR")); env != "" {
		bases = append(bases, filepath.Join(env, "node-versions"))
		// Some setups point FNM_DIR directly at the node-versions directory.
		bases = append(bases, env)
	} else {
		switch goos {
		case "windows":
			appData := strings.TrimSpace(rt.Getenv("APPDATA"))
			if appData == "" {
				appData = filepath.Join(rt.Paths.Home, "AppData", "Roaming")
			}
			bases = append(bases, filepath.Join(appData, "fnm", "node-versions"))
		case "darwin":
			bases = append(bases, filepath.Join(rt.Paths.Home, "Library", "Application Support", "fnm", "node-versions"))
		default:
			bases = append(bases, filepath.Join(rt.Paths.Home, ".local", "share", "fnm", "node-versions"))
		}
	}
	bases = uniqueExistingDirs(bases)
	out := []nodeCandidate{}
	scanned := 0
	for _, base := range bases {
		for _, name := range readSubdirNames(base) {
			if scanned >= maxManagerEntries {
				return out
			}
			scanned++
			dir := filepath.Join(base, name, "installation")
			exe := filepath.Join(dir, "node.exe")
			if !isWindows(goos) {
				exe = filepath.Join(dir, "bin", "node")
			}
			if !isRegularFile(exe) {
				continue
			}
			if c, ok := inspectNodeExecutable(ctx, rt, exe, dir, "fnm"); ok {
				out = append(out, c)
			}
		}
	}
	return out
}

func (p *Provider) scanVoltaCandidates(ctx context.Context, rt *core.Runtime) []nodeCandidate {
	base := strings.TrimSpace(rt.Getenv("VOLTA_HOME"))
	if base == "" {
		if isWindows(rt.GOOS) {
			local := strings.TrimSpace(rt.Getenv("LOCALAPPDATA"))
			if local == "" {
				local = filepath.Join(rt.Paths.Home, "AppData", "Local")
			}
			base = filepath.Join(local, "Volta")
		} else {
			base = filepath.Join(rt.Paths.Home, ".volta")
		}
	}
	nodeDir := filepath.Join(base, "tools", "image", "node")
	out := []nodeCandidate{}
	scanned := 0
	for _, name := range readSubdirNames(nodeDir) {
		if scanned >= maxManagerEntries {
			break
		}
		scanned++
		dir := filepath.Join(nodeDir, name)
		exe := filepath.Join(dir, "node.exe")
		if !isWindows(rt.GOOS) {
			exe = filepath.Join(dir, "bin", "node")
		}
		if !isRegularFile(exe) {
			continue
		}
		if c, ok := inspectNodeExecutable(ctx, rt, exe, dir, "volta"); ok {
			out = append(out, c)
		}
	}
	return out
}

// scanCustomCandidates probes manually configured detection directories. A
// directory may be a Node installation root, its bin directory, or a parent
// containing one-level installation subdirectories.
func (p *Provider) scanCustomCandidates(ctx context.Context, rt *core.Runtime) []nodeCandidate {
	scanDirs := rt.ScanDirs(providerID)
	if len(scanDirs) == 0 {
		return nil
	}
	out := []nodeCandidate{}
	inspect := func(root, exe string) {
		if c, ok := inspectNodeExecutable(ctx, rt, exe, root, "custom"); ok {
			out = append(out, c)
		}
	}
	for _, raw := range scanDirs {
		dir := cleanAbs(raw)
		if dir == "" {
			continue
		}
		if exe := nodeExecutable(dir, rt.GOOS); isRegularFile(exe) {
			inspect(dir, exe)
			continue
		}
		if strings.EqualFold(filepath.Base(dir), "bin") {
			exe := filepath.Join(dir, "node")
			root := filepath.Dir(dir)
			if isWindows(rt.GOOS) {
				exe = filepath.Join(dir, "node.exe")
				root = dir
			}
			if isRegularFile(exe) {
				inspect(root, exe)
				continue
			}
		}
		for _, child := range readSubdirNames(dir) {
			root := filepath.Join(dir, child)
			if exe := nodeExecutable(root, rt.GOOS); isRegularFile(exe) {
				inspect(root, exe)
			}
		}
	}
	return out
}

func (p *Provider) scanSystemCandidates(ctx context.Context, rt *core.Runtime) []nodeCandidate {
	exes := make([]string, 0, 3)
	if isWindows(rt.GOOS) {
		if pf := strings.TrimSpace(rt.Getenv("ProgramFiles")); pf != "" {
			exes = append(exes, filepath.Join(pf, "nodejs", "node.exe"))
		}
	} else {
		exes = append(exes, "/usr/bin/node", "/usr/local/bin/node")
		if rt.Paths.Home != "" {
			exes = append(exes, filepath.Join(rt.Paths.Home, ".local", "bin", "node"))
		}
	}
	out := []nodeCandidate{}
	for _, exe := range exes {
		if !isRegularFile(exe) {
			continue
		}
		if c, ok := inspectNodeExecutable(ctx, rt, exe, rootFromExecutable(exe, rt.GOOS), "system"); ok {
			out = append(out, c)
		}
	}
	return out
}

func uniqueExistingDirs(dirs []string) []string {
	out := make([]string, 0, len(dirs))
	seen := map[string]bool{}
	for _, dir := range dirs {
		dir = cleanAbs(dir)
		if dir == "" {
			continue
		}
		info, err := os.Stat(dir)
		if err != nil || !info.IsDir() {
			continue
		}
		key := canonicalPathKey(dir)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, dir)
	}
	return out
}

func dedupeCandidates(candidates []nodeCandidate) []nodeCandidate {
	out := make([]nodeCandidate, 0, len(candidates))
	seenExe := map[string]int{}
	seenRoot := map[string]int{}
	for _, c := range candidates {
		exeKey := canonicalPathKey(c.exe)
		rootKey := canonicalPathKey(c.root)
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

func sourceRank(source string) int {
	switch source {
	case "managed":
		return 0
	case "custom":
		return 1
	case "nvm":
		return 2
	case "fnm":
		return 3
	case "volta":
		return 4
	case "path":
		return 5
	case "system":
		return 6
	default:
		return 7
	}
}

func installationFromCandidate(rt *core.Runtime, c nodeCandidate) domain.Installation {
	root := filepath.Clean(c.root)
	return domain.Installation{
		ID:         core.InstallationID(providerID, core.CanonicalPath(root)),
		Provider:   providerID,
		Name:       nodeDisplayName,
		Version:    c.version,
		RawVersion: c.rawVersion,
		Path:       root,
		Executable: filepath.Clean(c.exe),
		Source:     c.source,
		Managed:    core.IsWithin(rt.Paths.ManagedDir, root),
		Active:     c.fromPath,
		Activation: activationFor(root, rt.GOOS),
	}
}

func (p *Provider) detectTools(ctx context.Context, rt *core.Runtime, active, selected *domain.Installation) ([]domain.Tool, map[string]string) {
	tools := make([]domain.Tool, 0, 6)
	details := map[string]string{}

	nodeBin := ""
	if active != nil && strings.TrimSpace(active.Path) != "" {
		nodeBin = nodeBinDir(active.Path, rt.GOOS)
	}
	if nodeBin == "" && selected != nil && strings.TrimSpace(selected.Path) != "" {
		nodeBin = nodeBinDir(selected.Path, rt.GOOS)
	}

	npmPath := ""
	for _, inst := range []*domain.Installation{active, selected} {
		if inst == nil || strings.TrimSpace(inst.Path) == "" {
			continue
		}
		candidate := npmExecutable(inst.Path, rt.GOOS)
		if isRegularFile(candidate) {
			npmPath = candidate
			nodeBin = nodeBinDir(inst.Path, rt.GOOS)
			break
		}
	}
	if npmPath == "" {
		if found, err := lookPathTool(rt, "npm"); err == nil {
			npmPath = found
			if nodeBin == "" {
				nodeBin = filepath.Dir(found)
			}
		}
	}

	if active != nil && strings.TrimSpace(active.Executable) != "" {
		details["nodePath"] = active.Executable
	}
	if npmPath != "" {
		version := probeToolVersion(ctx, rt, npmPath, nodeBin, true)
		tools = append(tools, domain.Tool{
			ID:       "npm",
			Name:     "npm",
			Kind:     "package-manager",
			Version:  version,
			Path:     npmPath,
			Provider: providerID,
		})
		details["npmPath"] = npmPath
		if version != "" {
			details["npmVersion"] = version
		}
		if out, ok := probeToolOutput(ctx, rt, npmPath, []string{"prefix", "-g"}, nodeBin, true, npmPrefixTimeout); ok {
			if prefix := cleanConfigValue(lastNonEmptyLine(out)); prefix != "" {
				details["npmPrefix"] = prefix
			}
		}
	}
	npmCache := ""
	if npmPath != "" {
		if out, ok := probeToolOutput(ctx, rt, npmPath, []string{"config", "get", "cache"}, nodeBin, true, npmPrefixTimeout); ok {
			npmCache = cleanConfigValue(lastNonEmptyLine(out))
		}
	}
	if npmCache == "" || strings.EqualFold(npmCache, "undefined") {
		npmCache = defaultNPMPCache(rt)
	}
	if npmCache != "" {
		details["npmCache"] = npmCache
	}

	others := []struct {
		id        string
		kind      string
		needsNode bool
	}{
		{"npx", "tool", true},
		{"pnpm", "package-manager", true},
		{"yarn", "package-manager", true},
		{"bun", "package-manager", false},
		{"corepack", "tool", true},
	}
	for _, spec := range others {
		path, err := lookPathTool(rt, spec.id)
		if err != nil {
			continue
		}
		version := probeToolVersion(ctx, rt, path, nodeBin, spec.needsNode)
		tools = append(tools, domain.Tool{
			ID:       spec.id,
			Name:     spec.id,
			Kind:     spec.kind,
			Version:  version,
			Path:     path,
			Provider: providerID,
		})
	}
	return tools, details
}

func probeToolVersion(ctx context.Context, rt *core.Runtime, command, nodeBin string, prependNode bool) string {
	out, _ := probeToolOutput(ctx, rt, command, []string{"--version"}, nodeBin, prependNode, versionProbeTimeout)
	return parseToolVersion(out)
}

// probeToolOutput runs a probe command and returns its stdout. The boolean is
// true only when the command exited successfully; callers that parse version
// output can still use stdout when a command exits non-zero.
func probeToolOutput(ctx context.Context, rt *core.Runtime, command string, args []string, nodeBin string, prependNode bool, timeout time.Duration) (string, bool) {
	if strings.TrimSpace(command) == "" {
		return "", false
	}
	if timeout <= 0 {
		timeout = versionProbeTimeout
	}
	var env []string
	if prependNode && strings.TrimSpace(nodeBin) != "" {
		env = prependPathEnv(rt, nodeBin, nil)
	}
	res, err := rt.Exec.Run(ctx, core.ExecRequest{
		Command: command,
		Args:    args,
		Env:     env,
		Timeout: timeout,
	})
	if err != nil {
		if strings.TrimSpace(res.Stdout) == "" {
			return "", false
		}
		return res.Stdout, false
	}
	out := res.Stdout
	if strings.TrimSpace(out) == "" {
		out = res.Stderr
	}
	if strings.TrimSpace(out) == "" {
		return "", false
	}
	return out, true
}

func buildIssues(installations []domain.Installation, tools []domain.Tool) []string {
	issues := make([]string, 0, 2)
	if len(installations) > 0 {
		hasNPM := false
		for _, tool := range tools {
			if tool.ID == "npm" && strings.TrimSpace(tool.Path) != "" {
				hasNPM = true
				break
			}
		}
		if !hasNPM {
			issues = append(issues, "已检测到 Node.js，但未找到 npm；安装可能不完整或 PATH 配置异常。")
		}
	}
	managers := map[string]bool{}
	for _, inst := range installations {
		switch inst.Source {
		case "nvm", "fnm", "volta":
			managers[inst.Source] = true
		}
	}
	if len(managers) > 1 {
		order := []string{"nvm", "fnm", "volta"}
		names := make([]string, 0, len(managers))
		for _, name := range order {
			if managers[name] {
				names = append(names, name)
			}
		}
		issues = append(issues, fmt.Sprintf("提示：检测到多个 Node.js 版本管理器（%s），同时使用可能导致 PATH 冲突。", strings.Join(names, "、")))
	}
	return issues
}

func sameInstallation(a, b *domain.Installation) bool {
	if a == nil || b == nil {
		return false
	}
	if a.ID != "" && b.ID != "" && a.ID == b.ID {
		return true
	}
	if a.Path != "" && b.Path != "" && core.SamePath(a.Path, b.Path) {
		return true
	}
	if a.Executable != "" && b.Executable != "" && core.SamePath(a.Executable, b.Executable) {
		return true
	}
	return false
}

// Diagnose reports npm missing on the active installation and PATH/selection
// mismatches.
func (p *Provider) Diagnose(ctx context.Context, rt *core.Runtime, detection domain.Detection) ([]domain.Finding, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	findings := make([]domain.Finding, 0, 2)

	var active *domain.Installation
	for i := range detection.Installations {
		if detection.Installations[i].Active {
			active = &detection.Installations[i]
			break
		}
	}
	npmFound := false
	for _, tool := range detection.Tools {
		if tool.ID == "npm" && strings.TrimSpace(tool.Path) != "" {
			npmFound = true
			break
		}
	}
	if active != nil && !npmFound {
		findings = append(findings, domain.Finding{
			ID:         "node.npm-missing",
			Severity:   "warning",
			Provider:   providerID,
			Title:      "Node.js 缺少 npm",
			Detail:     fmt.Sprintf("当前生效的 Node.js v%s（%s）缺少对应的 npm，安装可能不完整。", active.Version, active.Path),
			Suggestion: "请重新安装该 Node.js 版本，或确认其安装目录内包含 npm 并将其 bin 目录加入 PATH。",
		})
	}

	if rt != nil {
		if selected, ok := rt.Selected(providerID); ok && strings.TrimSpace(selected.Path) != "" {
			selectedManaged := selected.Managed || core.IsWithin(rt.Paths.ManagedDir, selected.Path)
			if selectedManaged && active != nil && !sameInstallation(active, &selected) && !runtimePathLeadsWithNode(rt, selected) {
				findings = append(findings, domain.Finding{
					ID:         "node.path-mismatch",
					Severity:   "info",
					Provider:   providerID,
					Title:      "PATH 中的 Node.js 与 Lambda 选中的托管版本不一致",
					Detail:     fmt.Sprintf("PATH 当前解析到 Node.js v%s（%s），但 Lambda 选中的托管版本为 v%s（%s）。", active.Version, active.Path, selected.Version, selected.Path),
					Suggestion: "重新激活选中的版本，确保其 bin 目录位于 PATH 最前面。",
					Fix: &domain.FindingFix{
						Label:          "重新激活托管版本",
						Summary:        fmt.Sprintf("重新应用 Lambda 选中的 Node.js %s（%s）到用户 PATH", selected.Version, selected.Path),
						Automatic:      true,
						Kind:           domain.FixKindActivate,
						Risk:           "low",
						Provider:       providerID,
						InstallationID: selected.ID,
					},
				})
			}
		}
	}
	return findings, nil
}

// runtimePathLeadsWithNode reports whether Lambda's in-process PATH overlay
// already puts the selected Node.js bin directory first, which happens right
// after the doctor re-applies that selection.
func runtimePathLeadsWithNode(rt *core.Runtime, inst domain.Installation) bool {
	if rt == nil {
		return false
	}
	pathValue := ""
	for k, v := range rt.Overrides() {
		if strings.EqualFold(k, "PATH") {
			pathValue = v
			break
		}
	}
	if strings.TrimSpace(pathValue) == "" {
		return false
	}
	bin := nodeBinDir(inst.Path, rt.GOOS)
	if strings.TrimSpace(bin) == "" && strings.TrimSpace(inst.Executable) != "" {
		bin = filepath.Dir(inst.Executable)
	}
	if strings.TrimSpace(bin) == "" {
		return false
	}
	for _, entry := range filepath.SplitList(pathValue) {
		entry = strings.Trim(strings.TrimSpace(entry), `"`)
		if entry == "" {
			continue
		}
		return core.SamePath(entry, bin)
	}
	return false
}
