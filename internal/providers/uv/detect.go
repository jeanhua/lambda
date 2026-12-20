package uv

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
)

const maxScanChildren = 40

type uvCandidate struct {
	root   string
	exe    string
	source string
}

// Detect performs a read-only scan for uv installations and related
// environment issues.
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
	pathExe, pathRoot := resolvePathUV(rt, goos)
	envInstallDir := cleanAbs(strings.TrimSpace(rt.Getenv("UV_INSTALL_DIR")))

	candidates, issues := collectUVCandidates(rt, goos, pathExe, pathRoot, envInstallDir)
	det.Issues = append(det.Issues, issues...)

	seenRoot := make(map[string]bool, len(candidates))
	seenExe := make(map[string]bool, len(candidates))
	installations := make([]domain.Installation, 0, len(candidates))
	for _, cand := range candidates {
		if err := ctx.Err(); err != nil {
			return det, err
		}
		exe := resolveCanonicalPath(cand.exe)
		if exe == "" {
			root := cleanAbs(cand.root)
			if root == "" {
				continue
			}
			exe = findUVExecutable(root, goos)
			if exe == "" {
				continue
			}
			exe = resolveCanonicalPath(exe)
		}
		if !isRegularFile(exe) {
			continue
		}
		if isWindows(goos) && core.IsWindowsAppsPath(exe) {
			continue
		}
		root := cleanAbs(filepath.Dir(exe))
		if root == "" {
			continue
		}
		root = resolveCanonicalPath(root)
		rootKey := core.CanonicalPath(root)
		exeKey := core.CanonicalPath(exe)
		if rootKey == "" || seenRoot[rootKey] || seenExe[exeKey] {
			continue
		}
		seenRoot[rootKey] = true
		seenExe[exeKey] = true

		rawVersion, version, ok := probeUV(ctx, rt, exe)
		if ctx.Err() != nil {
			return det, ctx.Err()
		}
		var notes []string
		if !ok {
			rawVersion = ""
			version = unknownVersion
			if v, shapeOK := versionFromDirName(filepath.Base(root)); shapeOK {
				version = v
				rawVersion = v
				notes = append(notes, "无法通过 uv --version 获取版本号，版本来自目录名。")
			} else {
				notes = append(notes, "无法通过 uv --version 获取版本号。")
			}
		}
		managed := isManagedUV(rt, root)
		installations = append(installations, domain.Installation{
			ID:         core.InstallationID(providerID, rootKey),
			Provider:   providerID,
			Name:       displayName(version),
			Version:    version,
			RawVersion: rawVersion,
			Path:       root,
			Executable: exe,
			Source:     cand.source,
			Managed:    managed,
			Activation: uvActivation(root, exe),
			Notes:      notes,
		})
	}

	pathKey := ""
	if pathExe != "" {
		if resolved := resolveCanonicalPath(pathExe); resolved != "" {
			pathKey = core.CanonicalPath(filepath.Dir(resolved))
		}
	}
	var activeInst *domain.Installation
	for i := range installations {
		if pathKey != "" && core.CanonicalPath(installations[i].Path) == pathKey {
			installations[i].Active = true
		}
	}
	sortUVInstallations(installations)
	for i := range installations {
		if installations[i].Active && activeInst == nil {
			activeInst = &installations[i]
		}
	}

	uvInstallDirValid := false
	if envInstallDir != "" {
		if isRegularFile(envInstallDir) && isUVExeName(filepath.Base(envInstallDir)) {
			uvInstallDirValid = true
		} else if exe := findUVExecutable(envInstallDir, goos); exe != "" {
			uvInstallDirValid = true
		}
		if !uvInstallDirValid {
			det.Issues = append(det.Issues, fmt.Sprintf("UV_INSTALL_DIR 指向的目录无效或缺少 uv 可执行文件：%s", envInstallDir))
		}
	}

	det.Found = len(installations) > 0
	det.Installations = installations
	det.Details["detected"] = strconv.Itoa(len(installations))
	if pathExe != "" {
		det.Details["pathUV"] = pathExe
		if pathRoot != "" {
			det.Details["pathUVRoot"] = pathRoot
		}
	}
	if envInstallDir != "" {
		det.Details["uvInstallDir"] = envInstallDir
		det.Details["uvInstallDirValid"] = strconv.FormatBool(uvInstallDirValid)
	}
	if activeInst != nil {
		det.ActiveID = activeInst.ID
		det.Details["activeVersion"] = activeInst.Version
	}
	if cache := uvCacheDir(rt); cache != "" {
		det.Details["uvCache"] = cache
	}
	if err := ctx.Err(); err != nil {
		return det, err
	}
	return det, nil
}

func probeUV(ctx context.Context, rt *core.Runtime, exe string) (raw, version string, ok bool) {
	if rt == nil || rt.Exec == nil || strings.TrimSpace(exe) == "" {
		return "", "", false
	}
	res, _ := rt.Exec.Run(ctx, core.ExecRequest{
		Command: exe,
		Args:    []string{"--version"},
		Timeout: versionProbeTimeout,
	})
	output := strings.TrimSpace(res.Stdout)
	if output == "" {
		output = strings.TrimSpace(res.Stderr)
	}
	raw = firstNonEmptyLine(output)
	if v, parsed := parseUVVersionOutput(output); parsed {
		return raw, v, true
	}
	return raw, "", false
}

func collectUVCandidates(rt *core.Runtime, goos, pathExe, pathRoot, envInstallDir string) ([]uvCandidate, []string) {
	home := strings.TrimSpace(rt.Paths.Home)
	var out []uvCandidate
	var issues []string
	added := map[string]bool{}
	add := func(root, exe, source string) {
		root = cleanAbs(root)
		if exe == "" && root != "" {
			exe = findUVExecutable(root, goos)
		}
		if exe != "" {
			exe = cleanAbs(exe)
			if isWindows(goos) && core.IsWindowsAppsPath(exe) {
				return
			}
			if isRegularFile(exe) {
				root = filepath.Dir(exe)
			}
		}
		if root == "" && exe == "" {
			return
		}
		if root == "" && exe != "" {
			root = filepath.Dir(exe)
		}
		if isWindows(goos) && core.IsWindowsAppsPath(root) {
			return
		}
		key := source + "\x00" + root
		if added[key] && source != sourceManaged && source != sourcePath {
			return
		}
		added[key] = true
		out = append(out, uvCandidate{root: root, exe: exe, source: source})
	}
	addRoot := func(root, source string) { add(root, "", source) }

	// 1. Lambda-managed installations.
	root := managedRoot(rt)
	if entries, err := os.ReadDir(root); err != nil {
		if !os.IsNotExist(err) && strings.TrimSpace(root) != "" {
			issues = append(issues, fmt.Sprintf("读取 uv 托管目录 %s 失败: %v", root, err))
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
			addRoot(filepath.Join(root, entry.Name()), sourceManaged)
		}
	}

	// 2. uv currently on PATH.
	if pathExe != "" {
		add(pathRoot, pathExe, sourcePath)
	}

	// 3. UV_INSTALL_DIR.
	if envInstallDir != "" {
		if isRegularFile(envInstallDir) && isUVExeName(filepath.Base(envInstallDir)) {
			add(envInstallDir, envInstallDir, sourceInstallDir)
		} else {
			addRoot(envInstallDir, sourceInstallDir)
		}
	}

	// 4. Manually configured detection directories.
	for _, raw := range rt.ScanDirs(providerID) {
		for _, cand := range expandCustomScanDirs(raw, goos) {
			add(cand.root, cand.exe, sourceCustom)
		}
	}

	// 5. Version managers and common platform locations.
	if home != "" {
		addRoot(filepath.Join(home, ".local", "bin"), sourceLocal)
		addRoot(filepath.Join(home, ".cargo", "bin"), sourceCargo)
		addRoot(filepath.Join(home, ".local", "share", "uv", "bin"), sourceLocal)
		addRoot(filepath.Join(home, ".local", "share", "pipx", "venvs", "uv", "bin"), sourcePipx)
	}
	switch goos {
	case "windows":
		localAppData := strings.TrimSpace(rt.Getenv("LOCALAPPDATA"))
		if localAppData == "" {
			localAppData = strings.TrimSpace(rt.Getenv("LocalAppData"))
		}
		if localAppData == "" && home != "" {
			localAppData = filepath.Join(home, "AppData", "Local")
		}
		appData := strings.TrimSpace(rt.Getenv("APPDATA"))
		if appData == "" {
			appData = strings.TrimSpace(rt.Getenv("AppData"))
		}
		if appData == "" && home != "" {
			appData = filepath.Join(home, "AppData", "Roaming")
		}
		if localAppData != "" {
			addRoot(filepath.Join(localAppData, "Programs", "uv"), sourceSystem)
			addRoot(filepath.Join(localAppData, "uv", "bin"), sourceSystem)
			addRoot(filepath.Join(localAppData, "Microsoft", "WinGet", "Links"), sourceSystem)
		}
		if appData != "" {
			addRoot(filepath.Join(appData, "Python", "Scripts"), sourceSystem)
		}
		if home != "" {
			addRoot(filepath.Join(home, "scoop", "apps", "uv", "current"), sourceScoop)
		}
	case "linux":
		for _, dir := range []string{"/usr/local/bin", "/usr/bin", "/opt/homebrew/bin", "/home/linuxbrew/.linuxbrew/bin"} {
			addRoot(dir, sourceSystem)
		}
	case "darwin":
		for _, dir := range []string{"/opt/homebrew/bin", "/usr/local/bin", "/usr/bin"} {
			addRoot(dir, sourceSystem)
		}
	}
	return out, issues
}

func expandCustomScanDirs(raw, goos string) []uvCandidate {
	raw = cleanAbs(raw)
	if raw == "" {
		return nil
	}
	var out []uvCandidate
	added := map[string]bool{}
	add := func(root, exe string) {
		root = cleanAbs(root)
		exe = cleanAbs(exe)
		if root == "" {
			return
		}
		key := core.CanonicalPath(root) + "\x00" + core.CanonicalPath(exe)
		if added[key] {
			return
		}
		added[key] = true
		out = append(out, uvCandidate{root: root, exe: exe, source: sourceCustom})
	}
	if isRegularFile(raw) {
		if isUVExeName(filepath.Base(raw)) {
			add(filepath.Dir(raw), raw)
		}
		return out
	}
	if exe := findUVExecutable(raw, goos); exe != "" {
		add(raw, exe)
	}
	entries, err := os.ReadDir(raw)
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
		child := filepath.Join(raw, entry.Name())
		if exe := findUVExecutable(child, goos); exe != "" {
			add(child, exe)
		}
	}
	return out
}

func sortUVInstallations(installs []domain.Installation) {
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
