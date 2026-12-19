package cpp

import (
	"context"
	"os"
	"path/filepath"
	"strings"

	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
)

const maxCustomCompilerDirs = 40

func findCustomExe(binDir string, names []string, goos string) string {
	for _, name := range names {
		candidates := []string{name}
		if goos == "windows" {
			candidates = []string{name + ".exe", name}
		}
		for _, candidate := range candidates {
			p := filepath.Join(binDir, candidate)
			if info, err := os.Stat(p); err == nil && !info.IsDir() {
				return p
			}
		}
	}
	return ""
}

// detectCustomCompilers probes manually configured compiler directories for
// GCC, Clang and MSVC toolchains.
func (p *Provider) detectCustomCompilers(ctx context.Context, rt *core.Runtime, osName string, installs []domain.Installation, issues []string) ([]domain.Installation, []string) {
	scanDirs := rt.ScanDirs(providerID)
	if len(scanDirs) == 0 {
		return installs, issues
	}
	goos := p.osName(rt)
	seenBins := map[string]bool{}
	var binDirs []string
	addBin := func(dir string) {
		if ctx.Err() != nil || len(binDirs) >= maxCustomCompilerDirs {
			return
		}
		dir = strings.TrimSpace(dir)
		if dir == "" {
			return
		}
		if abs, err := filepath.Abs(dir); err == nil {
			dir = filepath.Clean(abs)
		}
		if seenBins[core.CanonicalPath(dir)] {
			return
		}
		has := findCustomExe(dir, []string{"gcc", "g++", "cc", "c++", "clang", "clang++"}, goos) != ""
		if !has && osName == "windows" {
			has = findCustomExe(dir, []string{"cl"}, goos) != ""
		}
		if !has {
			return
		}
		seenBins[core.CanonicalPath(dir)] = true
		binDirs = append(binDirs, dir)
	}
	for _, raw := range scanDirs {
		dir := strings.TrimSpace(raw)
		if dir == "" {
			continue
		}
		if abs, err := filepath.Abs(dir); err == nil {
			dir = filepath.Clean(abs)
		}
		addBin(dir)
		addBin(filepath.Join(dir, "bin"))
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			if !entry.IsDir() || strings.HasPrefix(entry.Name(), ".") {
				continue
			}
			child := filepath.Join(dir, entry.Name())
			addBin(child)
			addBin(filepath.Join(child, "bin"))
		}
	}

	existing := map[string]bool{}
	for _, inst := range installs {
		if inst.Executable != "" {
			existing[core.CanonicalPath(inst.Executable)] = true
		}
		for _, key := range []string{"compiler", "gcc", "g++", "clang", "clang++", "cl"} {
			if v := inst.Details[key]; v != "" {
				existing[core.CanonicalPath(v)] = true
			}
		}
	}
	markExisting := func(paths ...string) {
		for _, p := range paths {
			if p != "" {
				existing[core.CanonicalPath(p)] = true
			}
		}
	}
	hasExisting := func(paths ...string) bool {
		for _, p := range paths {
			if p != "" && existing[core.CanonicalPath(p)] {
				return true
			}
		}
		return false
	}

	for _, binDir := range binDirs {
		if ctx.Err() != nil {
			break
		}
		if gccPath := findCustomExe(binDir, []string{"gcc", "cc"}, goos); gccPath != "" || findCustomExe(binDir, []string{"g++", "c++"}, goos) != "" {
			gxxPath := findCustomExe(binDir, []string{"g++", "c++"}, goos)
			exe := gccPath
			if exe == "" {
				exe = gxxPath
			}
			if !hasExisting(gccPath, gxxPath, exe) {
				version, raw := probeCompiler(ctx, rt, "gcc", exe)
				if version == "" && gccPath != "" && gxxPath != "" {
					if v2, r2 := probeCompiler(ctx, rt, "gcc", gxxPath); v2 != "" {
						version, raw = v2, r2
					}
				}
				if version == "" {
					issues = append(issues, "无法解析自定义目录 GCC 版本信息: "+binDir)
				}
				instDetails := map[string]string{"family": string(familyGCC), "binDir": binDir, "compiler": exe}
				if gccPath != "" {
					instDetails["gcc"] = gccPath
				}
				if gxxPath != "" {
					instDetails["g++"] = gxxPath
				}
				installs = append(installs, domain.Installation{
					ID:         core.InstallationID(providerID, canonicalKey(binDir, exe, string(familyGCC))),
					Provider:   providerID,
					Name:       "GCC",
					Version:    versionOrUnknown(version),
					RawVersion: raw,
					Path:       fallbackPath(binDir, exe),
					Executable: exe,
					Source:     "custom",
					Managed:    managedPath(rt, binDir, exe),
					Active:     false,
					Activation: activationForBinDir(binDir),
					Details:    instDetails,
				})
				markExisting(gccPath, gxxPath, exe)
			}
		}
		if clangPath := findCustomExe(binDir, []string{"clang"}, goos); clangPath != "" || findCustomExe(binDir, []string{"clang++"}, goos) != "" {
			clangxxPath := findCustomExe(binDir, []string{"clang++"}, goos)
			exe := clangPath
			if exe == "" {
				exe = clangxxPath
			}
			if !hasExisting(clangPath, clangxxPath, exe) {
				version, raw := probeCompiler(ctx, rt, "clang", exe)
				if version == "" && clangPath != "" && clangxxPath != "" {
					if v2, r2 := probeCompiler(ctx, rt, "clang", clangxxPath); v2 != "" {
						version, raw = v2, r2
					}
				}
				if version == "" {
					issues = append(issues, "无法解析自定义目录 Clang 版本信息: "+binDir)
				}
				instDetails := map[string]string{"family": string(familyClang), "binDir": binDir, "compiler": exe}
				if clangPath != "" {
					instDetails["clang"] = clangPath
				}
				if clangxxPath != "" {
					instDetails["clang++"] = clangxxPath
				}
				installs = append(installs, domain.Installation{
					ID:         core.InstallationID(providerID, canonicalKey(binDir, exe, string(familyClang))),
					Provider:   providerID,
					Name:       "Clang",
					Version:    versionOrUnknown(version),
					RawVersion: raw,
					Path:       fallbackPath(binDir, exe),
					Executable: exe,
					Source:     "custom",
					Managed:    managedPath(rt, binDir, exe),
					Active:     false,
					Activation: activationForBinDir(binDir),
					Details:    instDetails,
				})
				markExisting(clangPath, clangxxPath, exe)
			}
		}
		if osName == "windows" {
			if clPath := findCustomExe(binDir, []string{"cl"}, goos); clPath != "" && !hasExisting(clPath) {
				version, raw := probeCompiler(ctx, rt, "msvc", clPath)
				act := &domain.Activation{
					PathDirs: []string{binDir},
					Notes:    []string{"cl.exe 仍依赖 Developer Command Prompt 或 vcvars64.bat 设置的 INCLUDE/LIB 环境变量。"},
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
					Source:     "custom",
					Managed:    managedPath(rt, binDir, clPath),
					Active:     false,
					Activation: act,
					Details:    instDetails,
					Notes:      []string{"检测到自定义目录中的 cl.exe；如缺少头文件或库，请先在 Developer Command Prompt 中运行或执行 vcvars64.bat。"},
				})
				markExisting(clPath)
			}
		}
	}
	return installs, issues
}
