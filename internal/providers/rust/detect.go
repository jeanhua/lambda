package rust

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
)

type rustupCatalog struct {
	rustupHome       string
	cargoHome        string
	source           string
	aliasOf          *rustupCatalog
	defaultToolchain string
	installs         []int
}

// buildCatalogs returns the rustup homes to probe. When RUSTUP_HOME points at
// the managed home, the system toolchains are not scanned twice; a proxy-only
// alias is kept when the cargo homes still differ so PATH proxies can be mapped.
func buildCatalogs(rt *core.Runtime) []*rustupCatalog {
	managed := &rustupCatalog{
		rustupHome: managedRustupHome(rt),
		cargoHome:  managedCargoHome(rt),
		source:     sourceManaged,
	}
	system := &rustupCatalog{
		rustupHome: systemRustupHome(rt),
		cargoHome:  systemCargoHome(rt),
		source:     sourceRustup,
	}
	catalogs := []*rustupCatalog{managed}
	if core.SamePath(system.rustupHome, managed.rustupHome) {
		if !core.SamePath(system.cargoHome, managed.cargoHome) {
			system.aliasOf = managed
			catalogs = append(catalogs, system)
		}
	} else {
		catalogs = append(catalogs, system)
	}
	return catalogs
}

// Detect implements core.Provider. It is strictly read-only and probes
// toolchains through rustc --version only.
func (p *provider) Detect(ctx context.Context, rt *core.Runtime) (domain.Detection, error) {
	det := domain.Detection{
		Provider:      providerID,
		Installations: []domain.Installation{},
		Tools:         []domain.Tool{},
		ScannedAt:     rt.NowTime(),
	}
	triple, err := hostTriple(rt.GOOS, rt.GOARCH)
	if err != nil {
		det.Error = err.Error()
		det.Issues = []string{err.Error()}
		return det, err
	}
	if err := ctx.Err(); err != nil {
		return det, err
	}

	installs := make([]domain.Installation, 0, 4)
	seen := map[string]int{}
	catalogs := buildCatalogs(rt)
	managedRustup := managedRustupHome(rt)
	managedCargo := managedCargoHome(rt)
	systemRustup := systemRustupHome(rt)
	systemCargo := systemCargoHome(rt)

	for _, cat := range catalogs {
		if err := ctx.Err(); err != nil {
			return det, err
		}
		if cat.aliasOf != nil {
			cat.defaultToolchain = cat.aliasOf.defaultToolchain
			cat.installs = append([]int(nil), cat.aliasOf.installs...)
			continue
		}
		cat.defaultToolchain = readDefaultToolchain(filepath.Join(cat.rustupHome, "settings.toml"))
		toolchainsDir := filepath.Join(cat.rustupHome, "toolchains")
		entries, readErr := os.ReadDir(toolchainsDir)
		if readErr != nil {
			continue
		}
		for _, entry := range entries {
			if err := ctx.Err(); err != nil {
				return det, err
			}
			tcDir := filepath.Join(toolchainsDir, entry.Name())
			info, statErr := os.Stat(tcDir)
			if statErr != nil || !info.IsDir() {
				continue
			}
			rustcPath, ok := findExecutable(filepath.Join(tcDir, "bin"), "rustc", rt.GOOS)
			if !ok {
				continue
			}
			key := core.CanonicalPath(tcDir)
			if _, dup := seen[key]; dup {
				continue
			}
			version, rawVersion := probeRustcVersion(ctx, rt, rustcPath)
			inst := domain.Installation{
				ID:         core.InstallationID(providerID, key),
				Provider:   providerID,
				Name:       entry.Name(),
				Version:    version,
				RawVersion: rawVersion,
				Path:       tcDir,
				Executable: rustcPath,
				Source:     cat.source,
				Managed:    core.IsWithin(rt.Paths.ManagedDir, tcDir),
				Activation: &domain.Activation{
					PathDirs: []string{filepath.Join(cat.cargoHome, "bin")},
					Env: map[string]string{
						"RUSTUP_HOME":      cat.rustupHome,
						"CARGO_HOME":       cat.cargoHome,
						"RUSTUP_TOOLCHAIN": entry.Name(),
					},
				},
				Details: map[string]string{
					"rustupHome": cat.rustupHome,
					"cargoHome":  cat.cargoHome,
					"toolchain":  entry.Name(),
				},
			}
			idx := len(installs)
			installs = append(installs, inst)
			seen[key] = idx
			cat.installs = append(cat.installs, idx)
		}
	}
	installs = appendCustomRustInstallations(ctx, rt, installs, seen)
	if err := ctx.Err(); err != nil {
		return det, err
	}

	cargoPath, cargoErr := rt.Exec.LookPath("cargo")
	cargoPath = strings.TrimSpace(cargoPath)
	cargoOnPath := cargoErr == nil && cargoPath != ""
	rustcRaw, rustcErr := rt.Exec.LookPath("rustc")
	rustcPath := strings.TrimSpace(rustcRaw)
	rustcOnPath := rustcErr == nil && rustcPath != ""
	envToolchain := strings.TrimSpace(rt.Getenv("RUSTUP_TOOLCHAIN"))

	activeIdx := -1
	if rustcOnPath {
		if idx := directToolchainIndex(installs, rustcPath); idx >= 0 {
			activeIdx = idx
		} else if catIdx := proxyCatalogIndex(catalogs, rustcPath); catIdx >= 0 {
			activeIdx = matchActiveInCatalog(installs, catalogs[catIdx], envToolchain, triple)
		} else if tcDir, under := toolchainDirForPath(catalogs, rustcPath); under {
			for i := range installs {
				if installs[i].Path != "" && core.SamePath(installs[i].Path, tcDir) {
					activeIdx = i
					break
				}
			}
		} else {
			standalone := buildStandaloneInstallation(ctx, rt, rustcPath)
			homeKey := core.CanonicalPath(standalone.Path)
			if idx, dup := seen[homeKey]; dup {
				activeIdx = idx
			} else {
				idx := len(installs)
				installs = append(installs, standalone)
				seen[homeKey] = idx
				activeIdx = idx
			}
		}
	}
	if activeIdx < 0 && cargoOnPath {
		if idx := directToolchainIndex(installs, cargoPath); idx >= 0 {
			activeIdx = idx
		} else if catIdx := proxyCatalogIndex(catalogs, cargoPath); catIdx >= 0 {
			activeIdx = matchActiveInCatalog(installs, catalogs[catIdx], envToolchain, triple)
		} else if tcDir, under := toolchainDirForPath(catalogs, cargoPath); under {
			for i := range installs {
				if installs[i].Path != "" && core.SamePath(installs[i].Path, tcDir) {
					activeIdx = i
					break
				}
			}
		}
	}

	var activeInst *domain.Installation
	if activeIdx >= 0 && activeIdx < len(installs) {
		installs[activeIdx].Active = true
		act := installs[activeIdx]
		activeInst = &act
		det.ActiveID = act.ID
	}

	chosen := activeInst
	if chosen == nil {
		if sel, ok := rt.Selected(providerID); ok {
			for i := range installs {
				if installs[i].ID == sel.ID || (sel.Path != "" && core.SamePath(installs[i].Path, sel.Path)) {
					c := installs[i]
					chosen = &c
					break
				}
			}
			if chosen == nil && strings.TrimSpace(sel.Path) != "" {
				c := sel
				chosen = &c
			}
		}
	}

	tools := make([]domain.Tool, 0, 5)
	if t := discoverTool(ctx, rt, catalogs, installs, chosen, "rustc", "compiler", []string{"rustc"}, triple); t != nil {
		tools = append(tools, *t)
	}
	if t := discoverTool(ctx, rt, catalogs, installs, chosen, "cargo", "package-manager", []string{"cargo"}, triple); t != nil {
		tools = append(tools, *t)
	}
	rustupVersion, rustupExe := discoverRustupTool(ctx, rt, catalogs, installs, chosen, triple)
	if rustupVersion != "" {
		tools = append(tools, domain.Tool{
			ID:       "rustup",
			Name:     "rustup",
			Kind:     "toolchain-manager",
			Version:  rustupVersion,
			Path:     rustupExe,
			Provider: providerID,
		})
	}
	if t := discoverTool(ctx, rt, catalogs, installs, chosen, "rustfmt", "formatter", []string{"rustfmt"}, triple); t != nil {
		tools = append(tools, *t)
	}
	if t := discoverTool(ctx, rt, catalogs, installs, chosen, "cargo-clippy", "linter", []string{"cargo-clippy", "clippy-driver"}, triple); t != nil {
		tools = append(tools, *t)
	}
	if err := ctx.Err(); err != nil {
		return det, err
	}

	effectiveRustup := systemRustup
	effectiveCargo := systemCargo
	if activeInst != nil {
		if rh := installationDetail(activeInst, "rustupHome"); rh != "" {
			effectiveRustup = rh
			if ch := installationDetail(activeInst, "cargoHome"); ch != "" {
				effectiveCargo = ch
			}
		}
	} else if sel, ok := rt.Selected(providerID); ok {
		if rh := installationDetail(&sel, "rustupHome"); rh != "" {
			effectiveRustup = rh
			if ch := installationDetail(&sel, "cargoHome"); ch != "" {
				effectiveCargo = ch
			}
		} else if sel.Source == sourceManaged || sel.Managed {
			effectiveRustup = managedRustup
			effectiveCargo = managedCargo
		}
	} else {
		hasManaged, hasSystem := false, false
		for _, inst := range installs {
			switch inst.Source {
			case sourceManaged:
				hasManaged = true
			case sourceRustup:
				hasSystem = true
			}
		}
		if hasManaged && !hasSystem {
			effectiveRustup = managedRustup
			effectiveCargo = managedCargo
		}
	}

	settingsDefault := ""
	for _, cat := range catalogs {
		if core.SamePath(cat.rustupHome, effectiveRustup) && cat.defaultToolchain != "" {
			settingsDefault = cat.defaultToolchain
			break
		}
	}
	if settingsDefault == "" {
		for _, cat := range catalogs {
			if cat.defaultToolchain != "" {
				settingsDefault = cat.defaultToolchain
				break
			}
		}
	}
	envDefault := strings.TrimSpace(rt.Getenv("RUSTUP_TOOLCHAIN"))
	defaultTC := envDefault
	if defaultTC == "" {
		defaultTC = settingsDefault
	}
	activeName := ""
	if activeInst != nil {
		activeName = activeInst.Name
	}

	details := map[string]string{
		"rustupVersion":     rustupVersion,
		"activeToolchain":   activeName,
		"defaultToolchain":  defaultTC,
		"hostTriple":        triple,
		"rustupHome":        effectiveRustup,
		"cargoHome":         effectiveCargo,
		"managedRustupHome": managedRustup,
		"managedCargoHome":  managedCargo,
		"systemRustupHome":  systemRustup,
		"systemCargoHome":   systemCargo,
	}
	if settingsDefault != "" {
		details["settingsDefaultToolchain"] = settingsDefault
	}

	issues := make([]string, 0, 2)
	toolchainCount := 0
	anySystemToolchain := false
	for _, inst := range installs {
		if inst.Source == sourceManaged || inst.Source == sourceRustup {
			toolchainCount++
			if inst.Source == sourceRustup {
				anySystemToolchain = true
			}
		}
	}
	if toolchainCount > 0 {
		hintDir := filepath.Join(managedCargo, "bin")
		if anySystemToolchain {
			hintDir = filepath.Join(systemCargo, "bin")
		}
		if !cargoOnPath {
			issues = append(issues, fmt.Sprintf("PATH 中未找到 cargo：已检测到 %d 个 Rust 工具链，但 Cargo 代理尚未加入 PATH（可将 %s 加入 PATH，或在 Lambda 中激活工具链）。", toolchainCount, hintDir))
		}
		if !rustcOnPath {
			issues = append(issues, fmt.Sprintf("PATH 中未找到 rustc：已检测到 %d 个 Rust 工具链，但 rustc 代理尚未加入 PATH（可将 %s 加入 PATH，或在 Lambda 中激活工具链）。", toolchainCount, hintDir))
		}
	}

	det.Found = len(installs) > 0
	det.Installations = installs
	det.Tools = tools
	det.Details = details
	det.Issues = issues
	return det, nil
}

func buildStandaloneInstallation(ctx context.Context, rt *core.Runtime, rustcPath string) domain.Installation {
	if !filepath.IsAbs(rustcPath) {
		if abs, err := filepath.Abs(rustcPath); err == nil {
			rustcPath = abs
		}
	}
	binDir := filepath.Dir(rustcPath)
	home := filepath.Dir(binDir)
	version, rawVersion := probeRustcVersion(ctx, rt, rustcPath)
	return domain.Installation{
		ID:         core.InstallationID(providerID, core.CanonicalPath(home)),
		Provider:   providerID,
		Name:       "独立安装（PATH）",
		Version:    version,
		RawVersion: rawVersion,
		Path:       home,
		Executable: rustcPath,
		Source:     sourcePath,
		Managed:    core.IsWithin(rt.Paths.ManagedDir, home),
		Active:     true,
		Activation: &domain.Activation{PathDirs: []string{binDir}},
		Details:    map[string]string{"binDir": binDir, "home": home},
	}
}

func directToolchainIndex(installs []domain.Installation, path string) int {
	if path == "" {
		return -1
	}
	for i := range installs {
		inst := &installs[i]
		if inst.Source != sourceManaged && inst.Source != sourceRustup {
			continue
		}
		if inst.Path != "" && core.IsWithin(inst.Path, path) {
			return i
		}
	}
	return -1
}

func proxyCatalogIndex(catalogs []*rustupCatalog, path string) int {
	if path == "" {
		return -1
	}
	for i, cat := range catalogs {
		if core.IsWithin(filepath.Join(cat.cargoHome, "bin"), path) {
			return i
		}
	}
	return -1
}

func toolchainDirForPath(catalogs []*rustupCatalog, path string) (string, bool) {
	if path == "" {
		return "", false
	}
	for _, cat := range catalogs {
		root := filepath.Join(cat.rustupHome, "toolchains")
		if !core.IsWithin(root, path) {
			continue
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			continue
		}
		parts := strings.Split(rel, string(filepath.Separator))
		if len(parts) == 0 || parts[0] == "" || parts[0] == "." || parts[0] == ".." {
			continue
		}
		return filepath.Join(root, parts[0]), true
	}
	return "", false
}

func matchActiveInCatalog(installs []domain.Installation, cat *rustupCatalog, envToolchain, triple string) int {
	want := strings.TrimSpace(envToolchain)
	if want == "" {
		want = strings.TrimSpace(cat.defaultToolchain)
	}
	if want == "" {
		return -1
	}
	for _, idx := range cat.installs {
		if idx < 0 || idx >= len(installs) {
			continue
		}
		if matchToolchainName(want, installs[idx], triple) {
			return idx
		}
	}
	return -1
}

func matchToolchainName(want string, inst domain.Installation, triple string) bool {
	want = strings.TrimSpace(want)
	if want == "" || inst.Source == sourcePath {
		return false
	}
	if inst.Name == want {
		return true
	}
	if triple != "" && inst.Name == want+"-"+triple {
		return true
	}
	return false
}

func chosenBinDir(chosen *domain.Installation) string {
	if chosen == nil {
		return ""
	}
	if chosen.Source == sourcePath {
		if chosen.Executable != "" {
			return filepath.Dir(chosen.Executable)
		}
		if chosen.Activation != nil && len(chosen.Activation.PathDirs) > 0 {
			return chosen.Activation.PathDirs[0]
		}
		return ""
	}
	if chosen.Path != "" {
		return filepath.Join(chosen.Path, "bin")
	}
	if chosen.Activation != nil && len(chosen.Activation.PathDirs) > 0 {
		return chosen.Activation.PathDirs[0]
	}
	return ""
}

func chosenExecutionEnv(rt *core.Runtime, chosen *domain.Installation) []string {
	if chosen == nil || chosen.Activation == nil || len(chosen.Activation.Env) == 0 {
		return nil
	}
	return mergeEnvOverlay(rt, chosen.Activation.Env)
}

func chosenCargoHome(inst *domain.Installation) string {
	if inst == nil {
		return ""
	}
	if v := installationDetail(inst, "cargoHome"); v != "" {
		return v
	}
	if inst.Activation != nil {
		if v := strings.TrimSpace(inst.Activation.Env["CARGO_HOME"]); v != "" {
			return v
		}
	}
	return ""
}

func discoverTool(ctx context.Context, rt *core.Runtime, catalogs []*rustupCatalog, installs []domain.Installation, chosen *domain.Installation, toolID, kind string, baseNames []string, triple string) *domain.Tool {
	envChosen := chosenExecutionEnv(rt, chosen)
	binDir := chosenBinDir(chosen)

	if chosen != nil {
		if toolID == "rustc" {
			exe := chosen.Executable
			if exe == "" && binDir != "" {
				if found, ok := findExecutable(binDir, "rustc", rt.GOOS); ok {
					exe = found
				}
			}
			if exe != "" {
				version := chosen.Version
				if version == "" {
					version = probeCommandVersion(ctx, rt, exe, envChosen)
				}
				if version != "" {
					return &domain.Tool{ID: toolID, Name: toolID, Kind: kind, Version: version, Path: exe, Provider: providerID}
				}
			}
		} else if binDir != "" {
			for _, base := range baseNames {
				exe, ok := findExecutable(binDir, base, rt.GOOS)
				if !ok {
					continue
				}
				if version := probeCommandVersion(ctx, rt, exe, envChosen); version != "" {
					return &domain.Tool{ID: toolID, Name: toolID, Kind: kind, Version: version, Path: exe, Provider: providerID}
				}
			}
		}
	}

	for _, base := range baseNames {
		p, err := rt.Exec.LookPath(base)
		p = strings.TrimSpace(p)
		if err != nil || p == "" {
			continue
		}
		env := envForPathExecution(rt, catalogs, installs, chosen, p, triple)
		if version := probeCommandVersion(ctx, rt, p, env); version != "" {
			return &domain.Tool{ID: toolID, Name: toolID, Kind: kind, Version: version, Path: p, Provider: providerID}
		}
	}
	return nil
}

func discoverRustupTool(ctx context.Context, rt *core.Runtime, catalogs []*rustupCatalog, installs []domain.Installation, chosen *domain.Installation, triple string) (string, string) {
	type candidate struct {
		path string
		env  []string
	}
	candidates := make([]candidate, 0, 4)
	tried := map[string]bool{}
	add := func(p string, env []string) {
		p = strings.TrimSpace(p)
		if p == "" {
			return
		}
		key := core.CanonicalPath(p)
		if tried[key] {
			return
		}
		tried[key] = true
		candidates = append(candidates, candidate{path: p, env: env})
	}

	if chosen != nil && (chosen.Source == sourceManaged || chosen.Source == sourceRustup) {
		if ch := chosenCargoHome(chosen); ch != "" {
			if p, ok := findExecutable(filepath.Join(ch, "bin"), "rustup", rt.GOOS); ok {
				add(p, chosenExecutionEnv(rt, chosen))
			}
		}
	}
	if p, err := rt.Exec.LookPath("rustup"); err == nil && strings.TrimSpace(p) != "" {
		p = strings.TrimSpace(p)
		add(p, envForPathExecution(rt, catalogs, installs, chosen, p, triple))
	}
	for _, cat := range catalogs {
		p, ok := findExecutable(filepath.Join(cat.cargoHome, "bin"), "rustup", rt.GOOS)
		if !ok {
			continue
		}
		extra := map[string]string{
			"RUSTUP_HOME": cat.rustupHome,
			"CARGO_HOME":  cat.cargoHome,
		}
		tcName := ""
		if chosen != nil && core.SamePath(installationDetail(chosen, "rustupHome"), cat.rustupHome) {
			tcName = strings.TrimSpace(chosen.Name)
			if chosen.Activation != nil {
				if v := strings.TrimSpace(chosen.Activation.Env["RUSTUP_TOOLCHAIN"]); v != "" {
					tcName = v
				}
			}
		}
		if tcName == "" {
			tcName = activeToolchainNameForCatalog(installs, cat, rt, triple)
		}
		if tcName != "" {
			extra["RUSTUP_TOOLCHAIN"] = tcName
		}
		add(p, mergeEnvOverlay(rt, extra))
	}

	for _, c := range candidates {
		if err := ctx.Err(); err != nil {
			return "", ""
		}
		if version := probeCommandVersion(ctx, rt, c.path, c.env); version != "" {
			return version, c.path
		}
	}
	return "", ""
}

func envForPathExecution(rt *core.Runtime, catalogs []*rustupCatalog, installs []domain.Installation, chosen *domain.Installation, p, triple string) []string {
	if p == "" {
		return nil
	}
	for _, cat := range catalogs {
		if !core.IsWithin(filepath.Join(cat.cargoHome, "bin"), p) {
			continue
		}
		extra := map[string]string{
			"RUSTUP_HOME": cat.rustupHome,
			"CARGO_HOME":  cat.cargoHome,
		}
		tcName := ""
		if chosen != nil && chosen.Activation != nil && core.SamePath(installationDetail(chosen, "rustupHome"), cat.rustupHome) {
			tcName = strings.TrimSpace(chosen.Name)
			if v := strings.TrimSpace(chosen.Activation.Env["RUSTUP_TOOLCHAIN"]); v != "" {
				tcName = v
			}
		}
		if tcName == "" {
			tcName = activeToolchainNameForCatalog(installs, cat, rt, triple)
		}
		if tcName != "" {
			extra["RUSTUP_TOOLCHAIN"] = tcName
		}
		return mergeEnvOverlay(rt, extra)
	}
	return nil
}

func activeToolchainNameForCatalog(installs []domain.Installation, cat *rustupCatalog, rt *core.Runtime, triple string) string {
	want := strings.TrimSpace(rt.Getenv("RUSTUP_TOOLCHAIN"))
	if want == "" {
		want = strings.TrimSpace(cat.defaultToolchain)
	}
	if want == "" {
		return ""
	}
	for _, idx := range cat.installs {
		if idx < 0 || idx >= len(installs) {
			continue
		}
		if matchToolchainName(want, installs[idx], triple) {
			return installs[idx].Name
		}
	}
	return want
}
