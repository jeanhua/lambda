package cpp

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
)

const vsBuildToolsWingetCommand = `winget install --id Microsoft.VisualStudio.2022.BuildTools -e --accept-package-agreements --accept-source-agreements --override "--wait --quiet --norestart --add Microsoft.VisualStudio.Workload.VCTools --includeRecommended"`

// Diagnose implements core.Diagnoser.
func (p *Provider) Diagnose(ctx context.Context, rt *core.Runtime, detection domain.Detection) ([]domain.Finding, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	findings := make([]domain.Finding, 0, 4)
	osName := p.osName(rt)
	hasCompiler := len(detection.Installations) > 0
	vswhereInst, vswhereFound := findVswhereMSVC(detection)

	if !hasCompiler && !vswhereFound {
		commands := compilerInstallCommands(rt, osName)
		findings = append(findings, domain.Finding{
			ID:         "cpp.no-compiler",
			Severity:   "warning",
			Provider:   providerID,
			Title:      "未检测到 C/C++ 编译器",
			Detail:     "未在 PATH 或 Visual Studio 安装中找到 gcc、g++、clang、clang++ 或 MSVC cl.exe。",
			Suggestion: "请安装系统 C/C++ 构建工具链：Windows 可通过 winget 安装 Visual Studio Build Tools、CMake 与 Ninja；macOS 可运行 xcode-select --install 并使用 Homebrew；Linux 请使用发行版包管理器安装 build-essential、clang 等。",
			Commands:   commands,
			Fix:        manualInstallFix("查看安装命令", "使用系统包管理器或官方安装方式补全 C/C++ 编译器工具链", commands),
		})
	}

	if vswhereFound && !msvcOnPath(rt, detection) {
		vcvars := strings.TrimSpace(vswhereInst.Details["vcvars"])
		if vcvars == "" && strings.TrimSpace(vswhereInst.Path) != "" {
			vcvars = joinWindowsPath(vswhereInst.Path, "VC", "Auxiliary", "Build", "vcvars64.bat")
		}
		suggestion := "请从“Developer Command Prompt for VS 2022”或“x64 Native Tools Command Prompt”启动终端后再构建；也可以在普通终端中先运行 vcvars64.bat 加载 MSVC 环境。"
		var commands []string
		if vcvars != "" {
			suggestion = fmt.Sprintf("请从“Developer Command Prompt for VS 2022”或“x64 Native Tools Command Prompt”启动终端后再构建；也可以在普通终端中先运行 %s 加载 MSVC 的 INCLUDE/LIB 环境。", vcvars)
			commands = []string{fmt.Sprintf(`call "%s"`, vcvars)}
		}
		var fix *domain.FindingFix
		if vcvars != "" {
			fix = &domain.FindingFix{
				Label:     "配置 MSVC 环境",
				Summary:   "运行 vcvars64.bat 并将 MSVC 所需的 INCLUDE、LIB、LIBPATH 与 PATH 目录写入当前用户环境",
				Automatic: true,
				Kind:      domain.FixKindMsvcEnv,
				Risk:      "low",
				Vcvars:    vcvars,
			}
		}
		findings = append(findings, domain.Finding{
			ID:         "cpp.msvc-dev-prompt",
			Severity:   "info",
			Provider:   providerID,
			Title:      "MSVC 需要 Developer Command Prompt 环境",
			Detail:     "已通过 vswhere 检测到 MSVC 工具链，但 cl.exe 当前未在 PATH 中；直接运行 cl 会缺少头文件与库路径。",
			Suggestion: suggestion,
			Commands:   commands,
			Fix:        fix,
		})
	}

	if hasCompiler && !hasTool(detection, "cmake") {
		commands := cmakeInstallCommands(rt, osName)
		findings = append(findings, domain.Finding{
			ID:         "cpp.missing-cmake",
			Severity:   "info",
			Provider:   providerID,
			Title:      "未检测到 CMake",
			Detail:     "已找到 C/C++ 编译器，但 PATH 中没有 cmake，构建 CMake 项目时可能无法使用。",
			Suggestion: "安装 CMake 并将其 bin 目录加入 PATH。",
			Commands:   commands,
			Fix:        manualInstallFix("查看安装命令", "安装 CMake 并将其 bin 目录加入 PATH", commands),
		})
	}

	if osName == "windows" && hasGCCInstallation(detection) &&
		!hasTool(detection, "make", "mingw32-make", "mingw make", "gnu make") &&
		!hasTool(detection, "ninja") {
		commands := windowsBuildToolCommands(rt)
		findings = append(findings, domain.Finding{
			ID:         "cpp.mingw-missing-make",
			Severity:   "info",
			Provider:   providerID,
			Title:      "缺少 MinGW 构建工具（make / ninja）",
			Detail:     "检测到 GCC，但未找到 make、mingw32-make 或 ninja，无法直接使用 Makefile 或 CMake 构建。",
			Suggestion: "安装 Ninja，或在 MSYS2 中安装 mingw-w64-ucrt-x86_64-make 与 mingw-w64-ucrt-x86_64-ninja。",
			Commands:   commands,
			Fix:        manualInstallFix("查看安装命令", "安装 make / ninja 等 MinGW 构建工具", commands),
		})
	}

	return findings, nil
}

func manualInstallFix(label, summary string, commands []string) *domain.FindingFix {
	if len(commands) == 0 {
		return nil
	}
	return &domain.FindingFix{
		Label:     label,
		Summary:   summary,
		Automatic: false,
		Kind:      domain.FixKindManual,
		Risk:      "medium",
		Commands:  append([]string{}, commands...),
	}
}

// findVswhereMSVC reports whether MSVC was detected through vswhere. A
// standalone cl.exe found on PATH is intentionally excluded because it does
// not need the Developer Command Prompt hint.
func findVswhereMSVC(detection domain.Detection) (domain.Installation, bool) {
	for _, inst := range detection.Installations {
		if familyOf(inst) != familyMSVC {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(inst.Source), "msvc") ||
			(inst.Details != nil && strings.TrimSpace(inst.Details["vsInstall"]) != "") {
			return inst, true
		}
	}
	if detection.Details != nil {
		for _, key := range []string{"vsInstall", "msvc"} {
			if vs := strings.TrimSpace(detection.Details[key]); vs != "" {
				details := make(map[string]string, len(detection.Details))
				for k, v := range detection.Details {
					details[k] = v
				}
				return domain.Installation{
					Provider: providerID,
					Name:     "MSVC Build Tools",
					Path:     vs,
					Source:   "msvc",
					Details:  details,
				}, true
			}
		}
	}
	return domain.Installation{}, false
}

func msvcOnPath(rt *core.Runtime, detection domain.Detection) bool {
	if lookPath(rt, "cl") != "" {
		return true
	}
	if runtimePathHasTool(rt, "cl") {
		return true
	}
	for _, inst := range detection.Installations {
		if inst.Active && familyOf(inst) == familyMSVC {
			return true
		}
	}
	return false
}

// runtimePathHasTool checks Lambda's in-process PATH overlay. After the doctor
// writes MSVC environment variables, the current process can observe cl.exe
// immediately without waiting for an application restart.
func runtimePathHasTool(rt *core.Runtime, name string) bool {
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
	for _, entry := range filepath.SplitList(pathValue) {
		entry = strings.Trim(strings.TrimSpace(entry), `"`)
		if entry == "" {
			continue
		}
		for _, candidate := range []string{name + ".exe", name + ".cmd", name + ".bat", name} {
			if info, err := os.Stat(filepath.Join(entry, candidate)); err == nil && !info.IsDir() {
				return true
			}
		}
	}
	return false
}

func hasGCCInstallation(detection domain.Detection) bool {
	for _, inst := range detection.Installations {
		if familyOf(inst) == familyGCC {
			return true
		}
	}
	return false
}

func hasTool(detection domain.Detection, keys ...string) bool {
	for _, raw := range keys {
		key := strings.ToLower(strings.TrimSpace(raw))
		if key == "" {
			continue
		}
		if detection.Details != nil {
			if _, ok := detection.Details["tool:"+key]; ok {
				return true
			}
		}
		for _, tool := range detection.Tools {
			name := strings.ToLower(strings.TrimSpace(tool.Name))
			switch key {
			case "cmake":
				if name == "cmake" || strings.Contains(name, "cmake") {
					return true
				}
			case "ninja":
				if name == "ninja" || strings.Contains(name, "ninja") {
					return true
				}
			case "make":
				if strings.Contains(name, "make") && !strings.Contains(name, "cmake") {
					return true
				}
			case "msbuild":
				if name == "msbuild" || strings.Contains(name, "msbuild") {
					return true
				}
			default:
				if name == key || strings.Contains(name, key) {
					return true
				}
			}
		}
	}
	return false
}

func compilerInstallCommands(rt *core.Runtime, osName string) []string {
	switch osName {
	case "windows":
		commands := []string{
			vsBuildToolsWingetCommand,
			"winget install --id Kitware.CMake -e --accept-package-agreements --accept-source-agreements",
			"winget install --id Ninja-build.Ninja -e --accept-package-agreements --accept-source-agreements",
		}
		if lookPath(rt, "winget") == "" {
			commands = append([]string{"请先安装 winget（应用安装程序）：https://aka.ms/getwinget"}, commands...)
		}
		return commands
	case "darwin":
		commands := []string{"xcode-select --install", "brew install --formula cmake ninja llvm"}
		if lookPath(rt, "brew") == "" {
			commands = append(commands, "安装 Homebrew：https://brew.sh")
		}
		return commands
	default:
		return linuxInstallCommands(detectPackageManager(rt), choiceRecommended)
	}
}

func cmakeInstallCommands(rt *core.Runtime, osName string) []string {
	switch osName {
	case "windows":
		commands := []string{"winget install --id Kitware.CMake -e --accept-package-agreements --accept-source-agreements"}
		if lookPath(rt, "winget") == "" {
			commands = append([]string{"请先安装 winget（应用安装程序）：https://aka.ms/getwinget"}, commands...)
		}
		return commands
	case "darwin":
		return []string{"brew install --formula cmake"}
	default:
		switch detectPackageManager(rt) {
		case "apt":
			return []string{"sudo apt-get install -y cmake"}
		case "dnf":
			return []string{"sudo dnf install -y cmake"}
		case "pacman":
			return []string{"sudo pacman -S --needed cmake"}
		default:
			return []string{
				"sudo apt-get install -y cmake",
				"或使用发行版对应的包管理器安装 cmake",
			}
		}
	}
}

func windowsBuildToolCommands(rt *core.Runtime) []string {
	commands := []string{
		"winget install --id Ninja-build.Ninja -e --accept-package-agreements --accept-source-agreements",
		`C:\msys64\usr\bin\pacman.exe -S --needed mingw-w64-ucrt-x86_64-make mingw-w64-ucrt-x86_64-ninja`,
	}
	if lookPath(rt, "winget") == "" {
		commands = append([]string{"请先安装 winget（应用安装程序）：https://aka.ms/getwinget"}, commands...)
	}
	return commands
}

// joinWindowsPath joins segments with backslashes when base is a Windows path
// (for example "C:\VS" or a UNC path), keeping native separators for POSIX
// paths used by tests on other hosts.
func joinWindowsPath(base string, parts ...string) string {
	trimmed := strings.TrimSpace(base)
	if !strings.ContainsAny(trimmed, `\:`) {
		return filepath.Join(append([]string{trimmed}, parts...)...)
	}
	out := strings.TrimRight(strings.ReplaceAll(trimmed, "/", `\`), `\`)
	for _, part := range parts {
		part = strings.Trim(part, `\/`)
		if part == "" {
			continue
		}
		if out == "" {
			out = part
		} else {
			out += `\` + part
		}
	}
	return out
}
