package cpp

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
	"github.com/jeanhua/lambda/internal/fsutil"
	"github.com/jeanhua/lambda/internal/planner"
)

const (
	choiceRecommended = "recommended"
	choiceMSVC        = "msvc"
	choiceLLVM        = "llvm"
	choiceCMake       = "cmake"
	choiceNinja       = "ninja"
	choiceGCC         = "gcc"

	managerCommandTimeout = 30 * time.Minute
	vsBuildToolsID        = "Microsoft.VisualStudio.2022.BuildTools"
	vsBuildToolsOverride  = "--wait --quiet --norestart --add Microsoft.VisualStudio.Workload.VCTools --includeRecommended"
)

var choiceOrder = []string{choiceRecommended, choiceMSVC, choiceLLVM, choiceCMake, choiceNinja, choiceGCC}

var choiceTitles = map[string]string{
	choiceRecommended: "推荐的 C / C++ 工具链",
	choiceMSVC:        "MSVC Build Tools",
	choiceLLVM:        "LLVM / Clang",
	choiceCMake:       "CMake",
	choiceNinja:       "Ninja",
	choiceGCC:         "GCC（MSYS2 MinGW-w64）",
}

func normalizeChoice(raw string) string {
	choice := strings.ToLower(strings.TrimSpace(raw))
	switch choice {
	case "", "latest":
		return choiceRecommended
	default:
		return choice
	}
}

func validChoice(choice string) bool {
	switch choice {
	case choiceRecommended, choiceMSVC, choiceLLVM, choiceCMake, choiceNinja, choiceGCC:
		return true
	}
	return false
}

func choiceTitle(choice string) string {
	if title, ok := choiceTitles[choice]; ok {
		return title
	}
	return choice
}

func installTitle(prefix, choice string) string {
	if choice == choiceRecommended {
		return prefix + choiceTitle(choice)
	}
	return prefix + " " + choiceTitle(choice)
}

func ensureExec(rt *core.Runtime) error {
	if err := ensureRuntime(rt); err != nil {
		return err
	}
	if rt.Exec == nil {
		return fmt.Errorf("缺少命令执行器")
	}
	return nil
}

// PlanInstall implements core.Installer.
func (p *Provider) PlanInstall(ctx context.Context, rt *core.Runtime, req domain.InstallRequest) (*planner.Plan, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := ensureRuntime(rt); err != nil {
		return nil, err
	}
	if strings.TrimSpace(req.InstallRoot) != "" {
		return nil, fmt.Errorf("C / C++ 工具链通过系统包管理器安装，不支持自定义安装目录")
	}
	choice := normalizeChoice(req.Version)
	if !validChoice(choice) {
		return nil, fmt.Errorf("不支持的安装选项 %q；可选值：%s", req.Version, strings.Join(choiceOrder, "、"))
	}
	switch p.osName(rt) {
	case "windows":
		return p.planWindowsInstall(rt, choice), nil
	case "darwin":
		if choice == choiceMSVC {
			return nil, fmt.Errorf("不支持在 macOS 上安装 MSVC（仅支持 Windows）")
		}
		return p.planDarwinInstall(rt, choice), nil
	default:
		if choice == choiceMSVC {
			return nil, fmt.Errorf("不支持在当前系统上安装 MSVC（仅支持 Windows）")
		}
		return p.planLinuxInstall(rt, choice), nil
	}
}

func (p *Provider) planWindowsInstall(rt *core.Runtime, choice string) *planner.Plan {
	if lookPath(rt, "winget") == "" {
		return p.planWindowsMissingWinget(rt, choice)
	}
	if choice == choiceGCC {
		return p.planWindowsGCCManual(rt)
	}
	return p.planWingetInstall(rt, choice)
}

type wingetPackage struct {
	ID   string
	Name string
	Args []string
}

func wingetInstallArgs(id string) []string {
	return []string{
		"install",
		"--id", id,
		"-e",
		"--accept-package-agreements",
		"--accept-source-agreements",
	}
}

func wingetUninstallArgs(id string) []string {
	return []string{"uninstall", "--id", id, "-e", "--accept-source-agreements"}
}

func wingetPackagesFor(choice string) []wingetPackage {
	buildTools := wingetPackage{
		ID:   vsBuildToolsID,
		Name: "MSVC Build Tools",
		Args: append(wingetInstallArgs(vsBuildToolsID), "--override", vsBuildToolsOverride),
	}
	llvm := wingetPackage{
		ID:   "LLVM.LLVM",
		Name: "LLVM / Clang",
		Args: wingetInstallArgs("LLVM.LLVM"),
	}
	cmake := wingetPackage{
		ID:   "Kitware.CMake",
		Name: "CMake",
		Args: wingetInstallArgs("Kitware.CMake"),
	}
	ninja := wingetPackage{
		ID:   "Ninja-build.Ninja",
		Name: "Ninja",
		Args: wingetInstallArgs("Ninja-build.Ninja"),
	}
	switch choice {
	case choiceMSVC:
		return []wingetPackage{buildTools}
	case choiceLLVM:
		return []wingetPackage{llvm}
	case choiceCMake:
		return []wingetPackage{cmake}
	case choiceNinja:
		return []wingetPackage{ninja}
	case choiceRecommended:
		return []wingetPackage{buildTools, cmake, ninja}
	default:
		return nil
	}
}

func (p *Provider) planWingetInstall(rt *core.Runtime, choice string) *planner.Plan {
	pkgs := wingetPackagesFor(choice)
	steps := make([]domain.PlanStep, 0, len(pkgs))
	names := make([]string, 0, len(pkgs))
	ids := make([]string, 0, len(pkgs))
	hasBuildTools := false
	for _, pkg := range pkgs {
		names = append(names, pkg.Name)
		ids = append(ids, pkg.ID)
		if pkg.ID == vsBuildToolsID {
			hasBuildTools = true
		}
		steps = append(steps, planner.Step(
			"通过 winget 安装 "+pkg.Name,
			"install",
			pkg.ID,
			"medium",
			"执行命令：winget "+strings.Join(pkg.Args, " "),
		))
	}
	warnings := []string{
		"winget 安装会触发 UAC 提权确认，请在弹窗中选择“是”。",
		"安装完成后请重新打开终端或重启系统，新的 PATH 环境变量才会生效。",
	}
	if hasBuildTools {
		warnings = append(warnings, "MSVC Build Tools 体积较大（数 GB），下载与安装可能耗时较长，且完成后可能需要重启系统。")
	}
	summary := "通过 winget 安装 " + strings.Join(names, "、") + "。安装过程会请求管理员权限。"
	plan := planner.New(domain.Plan{
		Provider:          providerID,
		Operation:         "install",
		Title:             installTitle("安装", choice),
		Summary:           summary,
		Warnings:          warnings,
		Steps:             steps,
		RequiresElevation: true,
	}, func(ctx context.Context, rep planner.Reporter) (domain.PlanResult, error) {
		if err := ctx.Err(); err != nil {
			return domain.PlanResult{}, err
		}
		if err := ensureExec(rt); err != nil {
			return domain.PlanResult{}, err
		}
		total := len(pkgs)
		for i, pkg := range pkgs {
			if err := ctx.Err(); err != nil {
				return domain.PlanResult{}, err
			}
			if total > 0 {
				rep.Progress(i*100/total, "正在通过 winget 安装 "+pkg.Name+"...")
			}
			if err := runManagerCommand(ctx, rt, "winget", pkg.Args, "winget 安装 "+pkg.Name, managerCommandTimeout); err != nil {
				return domain.PlanResult{}, err
			}
		}
		// Verify that the package manager is still usable after installation.
		if _, err := rt.Exec.LookPath("winget"); err != nil {
			return domain.PlanResult{}, fmt.Errorf("安装后验证失败：无法定位 winget: %w", err)
		}
		rep.Progress(100, "安装完成，请重启终端")
		return domain.PlanResult{
			Message: "安装完成，请重启终端使新的环境变量生效。",
			Outputs: map[string]string{
				"包管理器":  "winget",
				"已安装组件": strings.Join(names, "、"),
				"安装标识":  strings.Join(ids, ", "),
			},
		}, nil
	})
	return stampPlan(rt, plan)
}

func (p *Provider) planWindowsMissingWinget(rt *core.Runtime, choice string) *planner.Plan {
	commands := []string{"请先安装 winget（应用安装程序）：https://aka.ms/getwinget"}
	switch choice {
	case choiceRecommended:
		commands = append(commands,
			"或手动安装 Visual Studio Build Tools（勾选“使用 C++ 的桌面开发”）：https://visualstudio.microsoft.com/zh-hans/downloads/",
			"手动安装 CMake：https://cmake.org/download/",
			"手动安装 Ninja：https://github.com/ninja-build/ninja/releases",
		)
	case choiceMSVC:
		commands = append(commands, "或手动安装 Visual Studio Build Tools（勾选“使用 C++ 的桌面开发”）：https://visualstudio.microsoft.com/zh-hans/downloads/")
	case choiceLLVM:
		commands = append(commands, "手动安装 LLVM：https://github.com/llvm/llvm-project/releases")
	case choiceCMake:
		commands = append(commands, "手动安装 CMake：https://cmake.org/download/")
	case choiceNinja:
		commands = append(commands, "手动安装 Ninja：https://github.com/ninja-build/ninja/releases")
	case choiceGCC:
		commands = append(commands, "手动安装 MSYS2 后在 UCRT64 终端执行 pacman -S --needed mingw-w64-ucrt-x86_64-gcc：https://www.msys2.org/")
	}
	summary := "未检测到 winget，无法自动安装所选的 C / C++ 组件（" + choiceTitle(choice) + "）。请先安装 winget 后重试，或按以下指引手动安装所需的 C / C++ 组件并配置 PATH。"
	switch choice {
	case choiceRecommended, choiceMSVC:
		summary = "未检测到 winget，无法自动安装 Visual Studio Build Tools 等 C / C++ 组件（" + choiceTitle(choice) + "）。请先安装 winget，或手动安装 Visual Studio Build Tools 与其他所需组件并配置 PATH。"
	}
	warnings := []string{
		"Lambda 不会自动修改系统 PATH；手动安装后请将编译器或构建工具的 bin 目录加入 PATH。",
	}
	if choice == choiceRecommended || choice == choiceMSVC || choice == choiceGCC {
		warnings = append(warnings, "手动安装 Visual Studio Build Tools 或 MSYS2 需要管理员权限。")
	}
	plan := planner.ManualPlan(domain.Plan{
		Provider:  providerID,
		Operation: "install",
		Title:     installTitle("手动安装", choice),
		Warnings:  warnings,
	}, commands, summary)
	return stampPlan(rt, plan)
}

func (p *Provider) planWindowsGCCManual(rt *core.Runtime) *planner.Plan {
	commands := []string{
		"winget install --id MSYS2.MSYS2 -e --accept-package-agreements --accept-source-agreements",
		`C:\msys64\usr\bin\pacman.exe -S --needed mingw-w64-ucrt-x86_64-gcc`,
	}
	summary := "GCC（MinGW-w64）需要先通过 winget 安装 MSYS2，再使用 MSYS2 的 pacman 安装编译器，无法通过 winget 一步完成。请按以下命令手动执行。"
	warnings := []string{
		"Lambda 不会自动修改系统 PATH，请手动将 C:\\msys64\\ucrt64\\bin 加入 PATH。",
		"pacman 命令也可以直接在 MSYS2 UCRT64 终端中运行。",
	}
	plan := planner.ManualPlan(domain.Plan{
		Provider:  providerID,
		Operation: "install",
		Title:     "手动安装 GCC（MSYS2 MinGW-w64）",
		Warnings:  warnings,
	}, commands, summary)
	return stampPlan(rt, plan)
}

type brewFormula struct {
	Name        string
	DisplayName string
}

func brewFormulasFor(choice string) []brewFormula {
	cmake := brewFormula{Name: "cmake", DisplayName: "CMake"}
	ninja := brewFormula{Name: "ninja", DisplayName: "Ninja"}
	llvm := brewFormula{Name: "llvm", DisplayName: "LLVM"}
	gcc := brewFormula{Name: "gcc", DisplayName: "GCC"}
	switch choice {
	case choiceRecommended:
		return []brewFormula{cmake, ninja, llvm}
	case choiceLLVM:
		return []brewFormula{llvm}
	case choiceCMake:
		return []brewFormula{cmake}
	case choiceNinja:
		return []brewFormula{ninja}
	case choiceGCC:
		return []brewFormula{gcc}
	default:
		return nil
	}
}

func (p *Provider) planDarwinInstall(rt *core.Runtime, choice string) *planner.Plan {
	if lookPath(rt, "brew") == "" {
		return p.planDarwinManual(rt, choice)
	}
	return p.planBrewInstall(rt, choice)
}

func (p *Provider) planBrewInstall(rt *core.Runtime, choice string) *planner.Plan {
	formulas := brewFormulasFor(choice)
	steps := make([]domain.PlanStep, 0, len(formulas))
	names := make([]string, 0, len(formulas))
	hasLLVM := false
	hasGCC := false
	for _, formula := range formulas {
		names = append(names, formula.DisplayName)
		if formula.Name == "llvm" {
			hasLLVM = true
		}
		if formula.Name == "gcc" {
			hasGCC = true
		}
		steps = append(steps, planner.Step(
			"通过 Homebrew 安装 "+formula.DisplayName,
			"install",
			formula.Name,
			"medium",
			"执行命令：brew install --formula "+formula.Name,
		))
	}
	warnings := []string{"Homebrew 安装可能需要较长时间，部分组件会下载较大的预编译包。"}
	if hasLLVM {
		warnings = append(warnings, "Homebrew 的 llvm 为 keg-only，不会自动链接到 PATH；请将 $(brew --prefix llvm)/bin 加入 PATH。")
	}
	if hasGCC {
		warnings = append(warnings, "Homebrew 的 gcc 是独立安装的 GNU GCC，命令名为 gcc-<版本> / g++-<版本>。")
	}
	summary := "使用 Homebrew 安装 " + strings.Join(names, "、") + "，安装完成后请重新打开终端使 PATH 生效。"
	plan := planner.New(domain.Plan{
		Provider:  providerID,
		Operation: "install",
		Title:     installTitle("通过 Homebrew 安装", choice),
		Summary:   summary,
		Warnings:  warnings,
		Steps:     steps,
	}, func(ctx context.Context, rep planner.Reporter) (domain.PlanResult, error) {
		if err := ctx.Err(); err != nil {
			return domain.PlanResult{}, err
		}
		if err := ensureExec(rt); err != nil {
			return domain.PlanResult{}, err
		}
		total := len(formulas)
		for i, formula := range formulas {
			if err := ctx.Err(); err != nil {
				return domain.PlanResult{}, err
			}
			if total > 0 {
				rep.Progress(i*100/total, "正在通过 Homebrew 安装 "+formula.DisplayName+"...")
			}
			if err := runManagerCommand(ctx, rt, "brew", []string{"install", "--formula", formula.Name}, "brew 安装 "+formula.Name, managerCommandTimeout); err != nil {
				return domain.PlanResult{}, err
			}
		}
		if _, err := rt.Exec.LookPath("brew"); err != nil {
			return domain.PlanResult{}, fmt.Errorf("安装后验证失败：无法定位 brew: %w", err)
		}
		rep.Progress(100, "Homebrew 安装完成")
		return domain.PlanResult{
			Message: "Homebrew 安装完成，请重启终端使新的 PATH 生效。",
			Outputs: map[string]string{
				"包管理器":  "Homebrew",
				"已安装组件": strings.Join(names, "、"),
			},
		}, nil
	})
	return stampPlan(rt, plan)
}

func (p *Provider) planDarwinManual(rt *core.Runtime, choice string) *planner.Plan {
	formulas := brewFormulasFor(choice)
	commands := []string{
		"xcode-select --install",
		`/bin/bash -c "$(curl -fsSL https://raw.githubusercontent.com/Homebrew/install/HEAD/install.sh)"`,
	}
	if len(formulas) > 0 {
		names := make([]string, 0, len(formulas))
		for _, formula := range formulas {
			names = append(names, formula.Name)
		}
		commands = append(commands, "brew install --formula "+strings.Join(names, " "))
	}
	summary := "未检测到 Homebrew，无法自动安装所选的 C / C++ 组件（" + choiceTitle(choice) + "）。请先安装 Xcode Command Line Tools 与 Homebrew，再手动执行以下安装命令。"
	warnings := []string{"Xcode Command Line Tools 与 Homebrew 安装脚本可能请求管理员权限或系统确认。"}
	for _, formula := range formulas {
		if formula.Name == "llvm" {
			warnings = append(warnings, "Homebrew 的 llvm 为 keg-only，安装后请将 $(brew --prefix llvm)/bin 加入 PATH。")
		}
	}
	plan := planner.ManualPlan(domain.Plan{
		Provider:  providerID,
		Operation: "install",
		Title:     installTitle("手动安装", choice),
		Warnings:  warnings,
	}, commands, summary)
	return stampPlan(rt, plan)
}

func detectPackageManager(rt *core.Runtime) string {
	switch {
	case lookPath(rt, "apt-get") != "":
		return "apt"
	case lookPath(rt, "dnf") != "":
		return "dnf"
	case lookPath(rt, "pacman") != "":
		return "pacman"
	default:
		return ""
	}
}

func linuxInstallCommands(pm, choice string) []string {
	switch pm {
	case "apt":
		packages := "build-essential cmake ninja-build clang"
		switch choice {
		case choiceGCC:
			packages = "build-essential"
		case choiceLLVM:
			packages = "clang"
		case choiceCMake:
			packages = "cmake"
		case choiceNinja:
			packages = "ninja-build"
		}
		return []string{
			"sudo apt-get update",
			"sudo apt-get install -y " + packages,
		}
	case "dnf":
		packages := "gcc gcc-c++ cmake ninja-build clang"
		switch choice {
		case choiceGCC:
			packages = "gcc gcc-c++"
		case choiceLLVM:
			packages = "clang"
		case choiceCMake:
			packages = "cmake"
		case choiceNinja:
			packages = "ninja-build"
		}
		return []string{"sudo dnf install -y " + packages}
	case "pacman":
		packages := "base-devel cmake ninja clang"
		switch choice {
		case choiceGCC:
			packages = "base-devel"
		case choiceLLVM:
			packages = "clang"
		case choiceCMake:
			packages = "cmake"
		case choiceNinja:
			packages = "ninja"
		}
		return []string{"sudo pacman -S --needed " + packages}
	default:
		switch choice {
		case choiceGCC:
			return []string{
				"请使用系统包管理器安装 GCC / G++",
				"Debian/Ubuntu: sudo apt-get install -y build-essential",
				"Fedora: sudo dnf install -y gcc gcc-c++",
				"Arch: sudo pacman -S --needed base-devel",
			}
		case choiceLLVM:
			return []string{
				"请使用系统包管理器安装 LLVM / Clang",
				"Debian/Ubuntu: sudo apt-get install -y clang",
				"Fedora: sudo dnf install -y clang",
				"Arch: sudo pacman -S --needed clang",
			}
		case choiceCMake:
			return []string{
				"请使用系统包管理器安装 CMake",
				"Debian/Ubuntu: sudo apt-get install -y cmake",
				"Fedora: sudo dnf install -y cmake",
				"Arch: sudo pacman -S --needed cmake",
			}
		case choiceNinja:
			return []string{
				"请使用系统包管理器安装 Ninja",
				"Debian/Ubuntu: sudo apt-get install -y ninja-build",
				"Fedora: sudo dnf install -y ninja-build",
				"Arch: sudo pacman -S --needed ninja",
			}
		default:
			return []string{
				"请使用系统包管理器安装编译器与构建工具",
				"Debian/Ubuntu: sudo apt-get update && sudo apt-get install -y build-essential cmake ninja-build clang",
				"Fedora: sudo dnf install -y gcc gcc-c++ cmake ninja-build clang",
				"Arch: sudo pacman -S --needed base-devel cmake ninja clang",
			}
		}
	}
}

func (p *Provider) planLinuxInstall(rt *core.Runtime, choice string) *planner.Plan {
	pm := detectPackageManager(rt)
	commands := linuxInstallCommands(pm, choice)
	title := installTitle("手动安装", choice)
	summary := "Linux 上的 C / C++ 工具链由系统包管理器管理，安装需要 sudo 权限，Lambda 不会自动提权。请手动执行以下命令。"
	switch pm {
	case "apt":
		title += "（apt-get）"
		summary = "Linux 上的 C / C++ 工具链由系统包管理器管理（已检测到 apt-get），安装需要 sudo 权限，Lambda 不会自动提权。请手动执行以下命令。"
	case "dnf":
		title += "（dnf）"
		summary = "Linux 上的 C / C++ 工具链由系统包管理器管理（已检测到 dnf），安装需要 sudo 权限，Lambda 不会自动提权。请手动执行以下命令。"
	case "pacman":
		title += "（pacman）"
		summary = "Linux 上的 C / C++ 工具链由系统包管理器管理（已检测到 pacman），安装需要 sudo 权限，Lambda 不会自动提权。请手动执行以下命令。"
	default:
		summary = "未检测到 apt-get、dnf 或 pacman；Linux 上的 C / C++ 工具链由系统包管理器管理，安装需要 sudo 权限，Lambda 不会自动提权。请根据发行版手动安装。"
	}
	warnings := []string{
		"以下命令需要 sudo 权限，请确认命令内容后手动执行。",
		"安装完成后请重新打开终端使新的 PATH 生效。",
	}
	plan := planner.ManualPlan(domain.Plan{
		Provider:  providerID,
		Operation: "install",
		Title:     title,
		Warnings:  warnings,
	}, commands, summary)
	return stampPlan(rt, plan)
}

// PlanUpgrade implements core.Installer. C / C++ toolchains are managed by
// the operating system or its package managers, so upgrades are documented as
// manual commands instead of being executed by Lambda.
func (p *Provider) PlanUpgrade(ctx context.Context, rt *core.Runtime, inst domain.Installation) (*planner.Plan, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := ensureRuntime(rt); err != nil {
		return nil, err
	}
	osName := p.osName(rt)
	commands := upgradeCommands(rt, osName)
	name := strings.TrimSpace(inst.Name)
	title := "升级 C / C++ 工具链"
	summary := "C / C++ 工具链由操作系统与系统包管理器统一管理，Lambda 不会替换或覆盖系统组件。请使用以下系统升级命令手动更新已安装的编译器与构建工具。"
	if name != "" {
		title = "升级 " + name
		summary = fmt.Sprintf("C / C++ 工具链由操作系统与系统包管理器统一管理，Lambda 不会替换或覆盖系统组件（当前目标：%s）。请使用以下系统升级命令手动更新。", name)
	}
	warnings := []string{
		"升级系统级工具链可能需要管理员权限（UAC / sudo）。",
		"升级完成后请重新打开终端或 IDE，使新版本生效。",
	}
	plan := planner.ManualPlan(domain.Plan{
		Provider:  providerID,
		Operation: "upgrade",
		Title:     title,
		Summary:   summary,
		Warnings:  warnings,
	}, commands, summary)
	return stampPlan(rt, plan), nil
}

func upgradeCommands(rt *core.Runtime, osName string) []string {
	switch osName {
	case "windows":
		commands := []string{
			"winget upgrade --id " + vsBuildToolsID + " -e --accept-package-agreements --accept-source-agreements",
			"winget upgrade --id LLVM.LLVM -e --accept-package-agreements --accept-source-agreements",
			"winget upgrade --id Kitware.CMake -e --accept-package-agreements --accept-source-agreements",
			"winget upgrade --id Ninja-build.Ninja -e --accept-package-agreements --accept-source-agreements",
			"winget upgrade --id MSYS2.MSYS2 -e --accept-package-agreements --accept-source-agreements",
		}
		if lookPath(rt, "winget") == "" {
			commands = append([]string{"请先安装 winget（应用安装程序）：https://aka.ms/getwinget"}, commands...)
		}
		return commands
	case "darwin":
		commands := []string{"brew update", "brew upgrade"}
		if lookPath(rt, "brew") == "" {
			commands = append([]string{"请先安装 Homebrew：https://brew.sh"}, commands...)
		}
		return commands
	default:
		return linuxUpgradeCommands(rt)
	}
}

func linuxUpgradeCommands(rt *core.Runtime) []string {
	switch detectPackageManager(rt) {
	case "apt":
		return []string{
			"sudo apt-get update",
			"sudo apt-get upgrade -y",
			"sudo apt-get install --only-upgrade -y build-essential cmake ninja-build clang",
		}
	case "dnf":
		return []string{"sudo dnf upgrade -y gcc gcc-c++ cmake ninja-build clang"}
	case "pacman":
		return []string{"sudo pacman -Syu"}
	default:
		return []string{
			"请使用系统包管理器升级 gcc / g++、clang、cmake 与 ninja",
			"Debian/Ubuntu: sudo apt-get update && sudo apt-get upgrade -y && sudo apt-get install --only-upgrade -y build-essential cmake ninja-build clang",
			"Fedora: sudo dnf upgrade -y gcc gcc-c++ cmake ninja-build clang",
			"Arch: sudo pacman -Syu",
		}
	}
}

// PlanUninstall implements core.Installer. System-managed toolchains produce
// manual uninstall commands and are never deleted by Lambda. Only installations
// that live inside Lambda's own managed root for this provider are removed
// automatically (and only after re-validating the path inside Apply).
func (p *Provider) PlanUninstall(ctx context.Context, rt *core.Runtime, inst domain.Installation) (*planner.Plan, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := ensureRuntime(rt); err != nil {
		return nil, err
	}
	if inst.Provider != "" && inst.Provider != providerID {
		return nil, fmt.Errorf("安装 %q 不属于 C / C++ 工具链，拒绝卸载", inst.ID)
	}
	if inst.Managed {
		root := ""
		if strings.TrimSpace(rt.Paths.ManagedDir) != "" {
			root = filepath.Join(rt.Paths.ManagedDir, providerID)
		}
		if root == "" || strings.TrimSpace(inst.Path) == "" ||
			!core.IsWithin(rt.Paths.ManagedDir, inst.Path) ||
			!core.IsWithin(root, inst.Path) ||
			core.SamePath(inst.Path, root) ||
			core.SamePath(inst.Path, rt.Paths.ManagedDir) {
			return nil, fmt.Errorf("拒绝卸载托管目录之外的安装：%s", inst.Path)
		}
		return p.planManagedUninstall(rt, inst), nil
	}

	osName := p.osName(rt)
	family := familyOf(inst)
	var commands []string
	switch osName {
	case "windows":
		commands = windowsUninstallCommands(rt, family)
	case "darwin":
		commands = darwinUninstallCommands(family)
	default:
		commands = linuxUninstallCommands(rt, family)
	}
	name := displayInstallName(inst)
	summary := "C / C++ 工具链由操作系统或系统包管理器管理，Lambda 不会自动删除系统文件。请确认包名后手动执行以下卸载命令。"
	warnings := []string{
		"此操作会移除系统级编译器或构建工具，可能影响其他依赖它们的软件。",
		"Lambda 不会自动执行这些命令，也不会删除系统目录；请确认无误后再手动运行。",
	}
	plan := planner.ManualPlan(domain.Plan{
		Provider:    providerID,
		Operation:   "uninstall",
		Title:       "手动卸载 " + name,
		Summary:     summary,
		Warnings:    warnings,
		Destructive: true,
	}, commands, summary)
	return stampPlan(rt, plan), nil
}

func (p *Provider) planManagedUninstall(rt *core.Runtime, inst domain.Installation) *planner.Plan {
	target := filepath.Clean(inst.Path)
	managedDir := rt.Paths.ManagedDir
	root := filepath.Join(managedDir, providerID)
	name := displayInstallName(inst)
	steps := []domain.PlanStep{
		planner.Step(
			"删除 Lambda 托管目录",
			"remove",
			target,
			"medium",
			"仅删除位于 "+root+" 之内的托管安装目录。",
		),
	}
	plan := planner.New(domain.Plan{
		Provider:          providerID,
		Operation:         "uninstall",
		Title:             "卸载 " + name,
		Summary:           "删除 Lambda 托管目录中的 " + target,
		Warnings:          []string{"此操作会永久删除该托管安装目录，无法恢复。"},
		Steps:             steps,
		Destructive:       true,
		TargetDescription: target,
	}, func(ctx context.Context, rep planner.Reporter) (domain.PlanResult, error) {
		if err := ctx.Err(); err != nil {
			return domain.PlanResult{}, err
		}
		// Re-validate inside Apply so a stale or forged plan cannot delete
		// anything outside this provider's managed root.
		if !core.IsWithin(managedDir, target) ||
			!core.IsWithin(root, target) ||
			core.SamePath(target, root) ||
			core.SamePath(target, managedDir) {
			return domain.PlanResult{}, fmt.Errorf("拒绝删除托管根目录或越界路径：%s", target)
		}
		rep.Progress(20, "正在删除 "+target)
		if err := fsutil.SafeRemoveAll(target); err != nil {
			return domain.PlanResult{}, fmt.Errorf("删除 %s 失败: %w", target, err)
		}
		if _, err := os.Stat(target); err == nil {
			return domain.PlanResult{}, fmt.Errorf("卸载后验证失败：%s 仍然存在", target)
		} else if !os.IsNotExist(err) {
			return domain.PlanResult{}, fmt.Errorf("卸载后验证失败: %w", err)
		}
		rep.Progress(100, "已卸载 "+name)
		return domain.PlanResult{
			Message:      "已卸载 " + name,
			ChangedPaths: []string{target},
		}, nil
	})
	return stampPlan(rt, plan)
}

func displayInstallName(inst domain.Installation) string {
	if name := strings.TrimSpace(inst.Name); name != "" {
		return name
	}
	switch familyOf(inst) {
	case familyGCC:
		return "GCC"
	case familyClang:
		return "Clang"
	case familyMSVC:
		return "MSVC Build Tools"
	default:
		return "C / C++ 编译器"
	}
}

func windowsUninstallCommands(rt *core.Runtime, family compilerFamily) []string {
	var commands []string
	switch family {
	case familyMSVC:
		commands = []string{
			"winget " + strings.Join(wingetUninstallArgs(vsBuildToolsID), " "),
			"或打开 Visual Studio Installer 卸载“使用 C++ 的桌面开发”工作负载 / Build Tools",
		}
	case familyGCC:
		commands = []string{
			`C:\msys64\usr\bin\pacman.exe -R mingw-w64-ucrt-x86_64-gcc`,
			"winget " + strings.Join(wingetUninstallArgs("MSYS2.MSYS2"), " "),
		}
	case familyClang:
		commands = []string{"winget " + strings.Join(wingetUninstallArgs("LLVM.LLVM"), " ")}
	default:
		commands = []string{
			"winget " + strings.Join(wingetUninstallArgs(vsBuildToolsID), " "),
			"winget " + strings.Join(wingetUninstallArgs("LLVM.LLVM"), " "),
			"winget " + strings.Join(wingetUninstallArgs("MSYS2.MSYS2"), " "),
			"或打开“设置 > 应用 > 安装的应用”卸载对应的编译器组件",
		}
	}
	if lookPath(rt, "winget") == "" {
		commands = append([]string{"请先安装 winget（应用安装程序）：https://aka.ms/getwinget"}, commands...)
	}
	return commands
}

func darwinUninstallCommands(family compilerFamily) []string {
	switch family {
	case familyGCC:
		return []string{"brew uninstall gcc"}
	case familyClang:
		return []string{
			"brew uninstall llvm",
			"如果 Clang 来自 Xcode Command Line Tools，它由 macOS 系统管理，通常不建议单独卸载；可在 Xcode 设置中管理组件。",
		}
	case familyMSVC:
		return []string{"MSVC 仅支持 Windows，macOS 上不存在需要卸载的 MSVC 组件。"}
	default:
		return []string{
			"brew uninstall llvm",
			"brew uninstall gcc",
			"或先运行 brew list 查看已安装的公式，再按需卸载。",
		}
	}
}

func linuxUninstallCommands(rt *core.Runtime, family compilerFamily) []string {
	switch detectPackageManager(rt) {
	case "apt":
		packages := "build-essential clang llvm cmake ninja-build"
		switch family {
		case familyGCC:
			packages = "build-essential gcc g++"
		case familyClang:
			packages = "clang llvm"
		}
		return []string{"sudo apt-get remove --purge -y " + packages}
	case "dnf":
		packages := "gcc gcc-c++ clang llvm cmake ninja-build"
		switch family {
		case familyGCC:
			packages = "gcc gcc-c++"
		case familyClang:
			packages = "clang llvm"
		}
		return []string{"sudo dnf remove -y " + packages}
	case "pacman":
		packages := "base-devel clang cmake ninja"
		switch family {
		case familyGCC:
			packages = "base-devel"
		case familyClang:
			packages = "clang"
		}
		return []string{"sudo pacman -Rns " + packages}
	default:
		return []string{
			"请使用系统包管理器卸载对应的编译器组件",
			"Debian/Ubuntu: sudo apt-get remove --purge -y build-essential clang",
			"Fedora: sudo dnf remove -y gcc gcc-c++ clang",
			"Arch: sudo pacman -Rns base-devel clang",
		}
	}
}

// runManagerCommand executes one package-manager command without a shell and
// returns a descriptive error including stderr on failure.
func runManagerCommand(ctx context.Context, rt *core.Runtime, command string, args []string, label string, timeout time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := ensureExec(rt); err != nil {
		return err
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	res, err := rt.Exec.Run(runCtx, core.ExecRequest{
		Command: command,
		Args:    append([]string(nil), args...),
		Timeout: timeout,
	})
	if err != nil || res.ExitCode != 0 {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		detail := strings.TrimSpace(res.Stderr)
		if detail == "" {
			detail = strings.TrimSpace(res.Stdout)
		}
		if detail == "" {
			if err != nil {
				detail = err.Error()
			} else {
				detail = fmt.Sprintf("退出码 %d", res.ExitCode)
			}
		}
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(runCtx.Err(), context.DeadlineExceeded) {
			return fmt.Errorf("%s 超时（%s）: %s", label, timeout, detail)
		}
		if res.ExitCode == 3010 {
			return fmt.Errorf("%s：命令返回 3010（需要重启系统才能完成安装）: %s", label, detail)
		}
		if err != nil {
			return fmt.Errorf("%s 失败: %v: %s", label, err, detail)
		}
		return fmt.Errorf("%s 失败（退出码 %d）: %s", label, res.ExitCode, detail)
	}
	return nil
}
