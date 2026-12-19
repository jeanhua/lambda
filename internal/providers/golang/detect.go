package golang

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
)

var goEnvDetailKeys = []string{
	"GOROOT",
	"GOPATH",
	"GOMODCACHE",
	"GOCACHE",
	"GOBIN",
	"GOPROXY",
	"GOSUMDB",
	"GOENV",
	"GOVERSION",
}

type managedCandidate struct {
	home       string
	exe        string
	rawVersion string
	version    string
}

// Detect discovers Go installations without modifying the machine. Managed
// installations under <ManagedDir>/go are probed first, followed by the go
// binary resolved from PATH, GOROOT environment entries and well-known system
// locations. Only the binary resolved from PATH is marked Active.
func (p *Provider) Detect(ctx context.Context, rt *core.Runtime) (domain.Detection, error) {
	if err := ctx.Err(); err != nil {
		return domain.Detection{}, err
	}
	if rt == nil {
		return domain.Detection{}, errors.New("缺少运行时")
	}
	goos := effectiveGOOS(rt)
	det := domain.Detection{
		Provider:      providerID,
		Installations: []domain.Installation{},
		Tools:         []domain.Tool{},
		ScannedAt:     rt.NowTime(),
	}
	seen := map[string]int{}

	pathExe, pathHome := resolvePathGo(rt)
	pathKey := ""
	if pathExe != "" {
		pathKey = resolveHomeKey(pathHome)
	}

	// 1. Managed version directories.
	managed, issues := scanManagedCandidates(ctx, rt, goos)
	det.Issues = append(det.Issues, issues...)
	if err := ctx.Err(); err != nil {
		return domain.Detection{}, err
	}
	for _, cand := range managed {
		key := resolveHomeKey(cand.home)
		if key == "" {
			continue
		}
		if _, dup := seen[key]; dup {
			continue
		}
		inst := buildDetectedInstallation(cand.home, cand.exe, cand.version, cand.rawVersion, sourceManaged, core.IsWithin(rt.Paths.ManagedDir, cand.home))
		if pathExe != "" && (key == pathKey || core.SamePath(cand.exe, pathExe)) {
			inst.Active = true
			det.ActiveID = inst.ID
		}
		seen[key] = len(det.Installations)
		det.Installations = append(det.Installations, inst)
	}

	// 2. go resolved from PATH.
	if pathExe != "" {
		if pathKey != "" {
			if idx, ok := seen[pathKey]; ok {
				markActive(&det, idx)
			} else if idx := findInstallationIndex(det.Installations, pathHome, pathExe); idx >= 0 {
				seen[pathKey] = idx
				markActive(&det, idx)
			} else {
				managed := core.IsWithin(rt.Paths.ManagedDir, pathHome)
				raw, version, ok := resolveVersionForRoot(ctx, rt, pathHome, pathExe)
				if err := ctx.Err(); err != nil {
					return domain.Detection{}, err
				}
				if !ok {
					raw, version = "", ""
				}
				source := sourcePath
				if managed {
					source = sourceManaged
				}
				inst := buildDetectedInstallation(pathHome, pathExe, version, raw, source, managed)
				if !ok {
					inst.Notes = append(inst.Notes, "无法识别 Go 版本号")
				}
				inst.Active = true
				seen[pathKey] = len(det.Installations)
				det.ActiveID = inst.ID
				det.Installations = append(det.Installations, inst)
			}
		}
	}

	// 3. GOROOT environment variable entries.
	for _, root := range gorootEnvRoots(rt) {
		if err := p.addSystemRoot(ctx, rt, &det, seen, root, goos); err != nil {
			return domain.Detection{}, err
		}
	}

	// 4. Well-known system installation directories.
	for _, root := range commonGoRoots(rt) {
		if err := p.addSystemRoot(ctx, rt, &det, seen, root, goos); err != nil {
			return domain.Detection{}, err
		}
	}

	// 4b. Manually configured detection directories.
	for _, root := range customGoRoots(rt, goos) {
		if err := p.addSystemRoot(ctx, rt, &det, seen, root, goos); err != nil {
			return domain.Detection{}, err
		}
	}

	// 5. `go env -json` once for the active or selected Go to populate details.
	probeExe, probeIdx := pickEnvProbeTarget(rt, &det, goos)
	if probeExe != "" && rt.Exec != nil {
		probeReq := core.ExecRequest{
			Command: probeExe,
			Args:    []string{"env", "-json"},
			Timeout: envProbeTimeout,
		}
		if len(rt.EnvOverlay()) > 0 {
			probeReq.Env = rt.EffectiveEnv()
		}
		res, _ := rt.Exec.Run(ctx, probeReq)
		if err := ctx.Err(); err != nil {
			return domain.Detection{}, err
		}
		raw := parseEnvJSON(res.Stdout)
		if raw == nil {
			raw = parseEnvJSON(res.Stderr)
		}
		if raw != nil {
			details := filterGoEnvDetails(raw)
			det.Details = details
			if probeIdx >= 0 && probeIdx < len(det.Installations) {
				inst := &det.Installations[probeIdx]
				inst.Details = copyStringMap(details)
				if inst.Version == "" {
					if rawVersion, version, ok := parseVersionToken(details["GOVERSION"]); ok {
						inst.Version = version
						inst.RawVersion = rawVersion
						inst.Name = installName(version)
					}
				}
				if !inst.Managed {
					if goroot := strings.TrimSpace(details["GOROOT"]); goroot != "" {
						if inst.Activation == nil {
							inst.Activation = &domain.Activation{}
						}
						if inst.Activation.Env == nil {
							inst.Activation.Env = map[string]string{}
						}
						inst.Activation.Env["GOROOT"] = goroot
					}
				}
			}
		}
	}

	// 6. Related tool: gofmt ships next to the go binary.
	if tool, ok := detectGofmtTool(&det, probeExe, probeIdx, pathExe, goos); ok {
		det.Tools = append(det.Tools, tool)
	}

	det.Found = len(det.Installations) > 0
	return det, nil
}

func markActive(det *domain.Detection, idx int) {
	if idx < 0 || idx >= len(det.Installations) {
		return
	}
	for i := range det.Installations {
		det.Installations[i].Active = i == idx
	}
	det.ActiveID = det.Installations[idx].ID
}

func findInstallationIndex(insts []domain.Installation, home, exe string) int {
	key := resolveHomeKey(home)
	for i := range insts {
		if key != "" && resolveHomeKey(insts[i].Path) == key {
			return i
		}
		if exe != "" && insts[i].Executable != "" && core.SamePath(insts[i].Executable, exe) {
			return i
		}
	}
	return -1
}

func buildDetectedInstallation(home, exe, version, rawVersion, source string, managed bool) domain.Installation {
	if rawVersion == "" && version != "" {
		rawVersion = "go" + version
	}
	inst := domain.Installation{
		ID:         core.InstallationID(providerID, core.CanonicalPath(home)),
		Provider:   providerID,
		Name:       installName(version),
		Version:    version,
		RawVersion: rawVersion,
		Path:       home,
		Executable: exe,
		Source:     source,
		Managed:    managed,
	}
	if managed {
		inst.Activation = managedActivation(home)
	} else {
		inst.Activation = buildActivation(home, exe)
	}
	return inst
}

func resolvePathGo(rt *core.Runtime) (exe, home string) {
	if rt == nil || rt.Exec == nil {
		return "", ""
	}
	found, err := rt.Exec.LookPath("go")
	if err != nil {
		return "", ""
	}
	found = strings.TrimSpace(found)
	if found == "" {
		return "", ""
	}
	exe = found
	if abs, err := filepath.Abs(exe); err == nil {
		exe = abs
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	return exe, homeFromExecutable(exe)
}

func scanManagedCandidates(ctx context.Context, rt *core.Runtime, goos string) ([]managedCandidate, []string) {
	root := managedRoot(rt)
	entries, err := os.ReadDir(root)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, []string{fmt.Sprintf("读取 Go 托管目录 %s 失败: %v", root, err)}
	}
	exeName := goExeName(goos)
	var out []managedCandidate
	var issues []string
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return out, issues
		}
		if !entry.IsDir() || strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		home := filepath.Join(root, entry.Name())
		exe := filepath.Join(home, binDirName, exeName)
		if !isRegularFile(exe) {
			issues = append(issues, fmt.Sprintf("托管目录 %s 缺少 %s，已跳过", home, filepath.Join(binDirName, exeName)))
			continue
		}
		rawVersion, version, ok := resolveVersionForRoot(ctx, rt, home, exe)
		if !ok {
			issues = append(issues, fmt.Sprintf("无法识别托管 Go 目录 %s 的版本号，已跳过", home))
			continue
		}
		out = append(out, managedCandidate{home: home, exe: exe, rawVersion: rawVersion, version: version})
	}
	sort.SliceStable(out, func(i, j int) bool {
		if c := CompareVersions(out[i].version, out[j].version); c != 0 {
			return c > 0
		}
		return out[i].home < out[j].home
	})
	return out, issues
}

func resolveVersionForRoot(ctx context.Context, rt *core.Runtime, home, exe string) (raw, version string, ok bool) {
	if home != "" {
		if raw, version, ok = readVersionFile(home); ok {
			return raw, version, true
		}
	}
	if exe != "" {
		if raw, version, ok = runVersionCommand(ctx, rt, exe); ok {
			return raw, version, true
		}
	}
	if home != "" {
		if raw, version, ok = parseVersionToken(filepath.Base(home)); ok {
			return raw, version, true
		}
	}
	return "", "", false
}

func readVersionFile(home string) (raw, version string, ok bool) {
	data, err := os.ReadFile(filepath.Join(home, versionFileName))
	if err != nil {
		return "", "", false
	}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if raw, version, ok := parseGoVersionOutput(line); ok {
			return raw, version, true
		}
		if raw, version, ok := parseVersionToken(line); ok {
			return raw, version, true
		}
	}
	return "", "", false
}

func runVersionCommand(ctx context.Context, rt *core.Runtime, exe string) (raw, version string, ok bool) {
	if rt == nil || rt.Exec == nil || strings.TrimSpace(exe) == "" {
		return "", "", false
	}
	res, _ := rt.Exec.Run(ctx, core.ExecRequest{
		Command: exe,
		Args:    []string{"version"},
		Timeout: versionProbeTimeout,
	})
	return parseGoVersionOutput(res.Stdout + "\n" + res.Stderr)
}

func gorootEnvRoots(rt *core.Runtime) []string {
	raw := strings.TrimSpace(rt.Getenv("GOROOT"))
	if raw == "" {
		return nil
	}
	var roots []string
	for _, entry := range filepath.SplitList(raw) {
		entry = strings.Trim(strings.TrimSpace(entry), `"`)
		if entry != "" {
			roots = append(roots, entry)
		}
	}
	return roots
}

func commonGoRoots(rt *core.Runtime) []string {
	goos := effectiveGOOS(rt)
	var roots []string
	if goos == "windows" {
		if pf := programFilesDir(rt); pf != "" {
			roots = append(roots, filepath.Join(pf, "Go"))
		}
	} else {
		roots = append(roots, "/usr/local/go", "/usr/lib/go")
	}
	if home := strings.TrimSpace(rt.Paths.Home); home != "" {
		roots = append(roots, filepath.Join(home, "go"))
	}
	return roots
}

// customGoRoots expands user-configured scan directories into Go roots. A
// directory may be a Go installation root, its bin directory, or a parent
// containing one-level Go installation subdirectories.
func customGoRoots(rt *core.Runtime, goos string) []string {
	dirs := rt.ScanDirs(providerID)
	if len(dirs) == 0 {
		return nil
	}
	baseExe := "go"
	if goos == "windows" {
		baseExe = "go.exe"
	}
	var roots []string
	seen := map[string]bool{}
	add := func(home string) {
		home = strings.Trim(strings.TrimSpace(home), `"`)
		if home == "" {
			return
		}
		home = absPath(home)
		key := resolveHomeKey(home)
		if key == "" || seen[key] {
			return
		}
		if !isRegularFile(goExePath(home, goos)) {
			return
		}
		seen[key] = true
		roots = append(roots, home)
	}
	for _, raw := range dirs {
		raw = strings.Trim(strings.TrimSpace(raw), `"`)
		if raw == "" {
			continue
		}
		dir := absPath(raw)
		add(dir)
		if strings.EqualFold(filepath.Base(dir), binDirName) {
			add(filepath.Dir(dir))
			continue
		}
		if isRegularFile(filepath.Join(dir, baseExe)) {
			add(filepath.Dir(dir))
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
			add(filepath.Join(dir, entry.Name()))
		}
	}
	return roots
}

// programFilesDir reads ProgramFiles from the runtime overrides, tolerating
// casing differences in test/user overrides, and falls back to the process
// environment.
func programFilesDir(rt *core.Runtime) string {
	overrides := rt.Overrides()
	if v, ok := overrides["ProgramFiles"]; ok {
		return strings.Trim(strings.TrimSpace(v), `"`)
	}
	for k, v := range overrides {
		if strings.EqualFold(k, "ProgramFiles") {
			return strings.Trim(strings.TrimSpace(v), `"`)
		}
	}
	return strings.Trim(strings.TrimSpace(rt.Getenv("ProgramFiles")), `"`)
}

func (p *Provider) addSystemRoot(ctx context.Context, rt *core.Runtime, det *domain.Detection, seen map[string]int, root, goos string) error {
	root = strings.Trim(strings.TrimSpace(root), `"`)
	if root == "" {
		return nil
	}
	home := absPath(root)
	exe := goExePath(home, goos)
	if !isRegularFile(exe) {
		return nil
	}
	key := resolveHomeKey(home)
	if key == "" {
		return nil
	}
	if _, dup := seen[key]; dup {
		return nil
	}
	if idx := findInstallationIndex(det.Installations, home, exe); idx >= 0 {
		seen[key] = idx
		return nil
	}
	raw, version, ok := resolveVersionForRoot(ctx, rt, home, exe)
	if err := ctx.Err(); err != nil {
		return err
	}
	if !ok {
		raw, version = "", ""
	}
	managed := core.IsWithin(rt.Paths.ManagedDir, home)
	source := sourceSystem
	if managed {
		source = sourceManaged
	}
	inst := buildDetectedInstallation(home, exe, version, raw, source, managed)
	if !ok {
		inst.Notes = append(inst.Notes, "无法识别 Go 版本号")
	}
	seen[key] = len(det.Installations)
	det.Installations = append(det.Installations, inst)
	return nil
}

// pickEnvProbeTarget chooses the executable for the single `go env -json`
// probe: the active installation first, then Lambda's selected installation.
func pickEnvProbeTarget(rt *core.Runtime, det *domain.Detection, goos string) (string, int) {
	idx := -1
	if det.ActiveID != "" {
		for i := range det.Installations {
			if det.Installations[i].ID == det.ActiveID {
				idx = i
				break
			}
		}
	}
	if idx < 0 {
		for i := range det.Installations {
			if det.Installations[i].Active {
				idx = i
				break
			}
		}
	}
	if idx >= 0 {
		if exe := strings.TrimSpace(det.Installations[idx].Executable); exe != "" {
			return exe, idx
		}
	}
	sel, ok := rt.Selected(providerID)
	if !ok {
		return "", -1
	}
	exe := selectedExecutable(sel, goos)
	if exe == "" {
		return "", -1
	}
	matched := -1
	for i := range det.Installations {
		inst := &det.Installations[i]
		if sel.ID != "" && inst.ID == sel.ID {
			matched = i
			break
		}
		if inst.Executable != "" && core.SamePath(inst.Executable, exe) {
			matched = i
			break
		}
		if sel.Path != "" && inst.Path != "" && core.SamePath(inst.Path, sel.Path) {
			matched = i
			break
		}
	}
	if matched < 0 {
		selHome := strings.TrimSpace(sel.Path)
		if selHome == "" {
			selHome = homeFromExecutable(exe)
		}
		matched = findInstallationIndex(det.Installations, selHome, exe)
	}
	return exe, matched
}

func detectGofmtTool(det *domain.Detection, probeExe string, probeIdx int, pathExe, goos string) (domain.Tool, bool) {
	gofmtName := executableName("gofmt", goos)
	type candidate struct {
		exe     string
		version string
	}
	var candidates []candidate
	added := map[string]bool{}
	add := func(exe, version string) {
		exe = strings.TrimSpace(exe)
		if exe == "" {
			return
		}
		key := resolveHomeKey(filepath.Dir(exe)) + "|" + strings.ToLower(filepath.Base(exe))
		if added[key] {
			return
		}
		added[key] = true
		candidates = append(candidates, candidate{exe: exe, version: version})
	}
	if probeExe != "" {
		version := ""
		if probeIdx >= 0 && probeIdx < len(det.Installations) {
			version = det.Installations[probeIdx].Version
		}
		add(probeExe, version)
	}
	if pathExe != "" {
		version := ""
		if det.ActiveID != "" {
			for i := range det.Installations {
				if det.Installations[i].ID == det.ActiveID {
					version = det.Installations[i].Version
					break
				}
			}
		}
		add(pathExe, version)
	}
	for i := range det.Installations {
		add(det.Installations[i].Executable, det.Installations[i].Version)
	}
	for _, cand := range candidates {
		gofmtPath := filepath.Join(filepath.Dir(cand.exe), gofmtName)
		if isRegularFile(gofmtPath) {
			return domain.Tool{
				ID:       "gofmt",
				Name:     "gofmt",
				Kind:     "formatter",
				Version:  cand.version,
				Path:     gofmtPath,
				Provider: providerID,
			}, true
		}
	}
	return domain.Tool{}, false
}

// parseEnvJSON decodes the output of `go env -json`, tolerating non-string
// values and returning nil when the output is not a JSON object.
func parseEnvJSON(out string) map[string]string {
	out = strings.TrimSpace(out)
	if out == "" {
		return nil
	}
	var direct map[string]string
	if err := json.Unmarshal([]byte(out), &direct); err == nil && direct != nil {
		return direct
	}
	var generic map[string]any
	if err := json.Unmarshal([]byte(out), &generic); err != nil || generic == nil {
		return nil
	}
	res := make(map[string]string, len(generic))
	for k, v := range generic {
		switch val := v.(type) {
		case string:
			res[k] = val
		case nil:
			res[k] = ""
		case bool:
			res[k] = strconv.FormatBool(val)
		case float64:
			res[k] = strconv.FormatFloat(val, 'f', -1, 64)
		case []any:
			parts := make([]string, 0, len(val))
			for _, item := range val {
				parts = append(parts, fmt.Sprint(item))
			}
			res[k] = strings.Join(parts, string(filepath.ListSeparator))
		default:
			if b, err := json.Marshal(val); err == nil {
				res[k] = string(b)
			}
		}
	}
	return res
}

func filterGoEnvDetails(raw map[string]string) map[string]string {
	out := make(map[string]string, len(goEnvDetailKeys))
	for _, k := range goEnvDetailKeys {
		out[k] = raw[k]
	}
	return out
}
