package gittools

import (
	"fmt"
	"strings"

	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
	"github.com/jeanhua/lambda/internal/planner"
)

// planUnixManual explains how to install or upgrade Git through the native
// package manager on Linux and macOS. Git upstream does not publish official
// binaries for those systems, so Lambda only prepares the commands and never
// elevates privileges automatically.
func (p *Provider) planUnixManual(rt *core.Runtime, operation, requested string) *planner.Plan {
	goos := goosOf(rt)
	pm := detectUnixPackageManager(rt, goos)
	commands, warnings := unixManualCommands(goos, pm, operation)

	verb := "安装"
	if operation == "upgrade" {
		verb = "升级"
	}
	title := fmt.Sprintf("手动%s Git", verb)
	pmLabel := unixPackageManagerLabel(pm)
	summary := fmt.Sprintf("%s 上的 Git 由系统包管理器维护，Lambda 不会自动下载安装；请按照下方命令手动%s Git（%s）。", unixOSLabel(goos), verb, pmLabel)

	if v := normalizeRequestedVersion(requested); v != "" && !strings.EqualFold(v, "latest") {
		warnings = append(warnings, fmt.Sprintf("系统包管理器无法精确选择版本，实际安装的 Git 版本可能与指定的 v%s 不同。", v))
	}
	if isPrereleaseVersion(normalizeRequestedVersion(requested)) {
		warnings = append(warnings, "所选版本是预发布版本，系统软件源通常不提供预发布版本。")
	}

	plan := planner.ManualPlan(domain.Plan{
		Provider:          p.spec.id,
		Operation:         operation,
		Title:             title,
		Summary:           summary,
		Warnings:          warnings,
		RequiresElevation: true,
		TargetDescription: pmLabel,
	}, commands, summary)
	return plan
}

func unixOSLabel(goos string) string {
	switch goos {
	case "darwin":
		return "macOS"
	case "linux":
		return "Linux"
	default:
		return goos
	}
}

func detectUnixPackageManager(rt *core.Runtime, goos string) string {
	if goos == "darwin" {
		if lookPathCommand(rt, "brew") != "" {
			return "brew"
		}
		return "darwin-manual"
	}
	for _, candidate := range []struct {
		command string
		name    string
	}{
		{"apt-get", "apt"},
		{"dnf", "dnf"},
		{"yum", "yum"},
		{"pacman", "pacman"},
		{"zypper", "zypper"},
		{"apk", "apk"},
	} {
		if lookPathCommand(rt, candidate.command) != "" {
			return candidate.name
		}
	}
	return ""
}

func unixPackageManagerLabel(pm string) string {
	switch pm {
	case "brew":
		return "Homebrew"
	case "darwin-manual":
		return "Xcode 命令行工具 / Homebrew"
	case "apt":
		return "APT"
	case "dnf":
		return "DNF"
	case "yum":
		return "YUM"
	case "pacman":
		return "Pacman"
	case "zypper":
		return "Zypper"
	case "apk":
		return "APK"
	default:
		return "系统包管理器"
	}
}

func unixManualCommands(goos, pm, operation string) ([]string, []string) {
	warnings := []string{
		"以下命令需要管理员权限（sudo），请确认命令内容后由你在终端中手动执行；Lambda 不会自动提权。",
	}
	if operation != "upgrade" {
		warnings = append(warnings, "安装完成后请重新打开终端，使新的 PATH 生效。")
	}
	if goos != "darwin" {
		if pm == "" {
			warnings = append(warnings, "未检测到受支持的系统包管理器，请根据你的发行版选择下方对应命令执行。")
		}
		if pm == "" {
			if operation == "upgrade" {
				return []string{
					"sudo apt-get update && sudo apt-get install --only-upgrade -y git",
					"sudo dnf upgrade -y git",
					"sudo yum update -y git",
					"sudo pacman -Syu",
					"sudo zypper update git",
					"sudo apk upgrade git",
				}, warnings
			}
			return []string{
				"sudo apt-get update && sudo apt-get install -y git",
				"sudo dnf install -y git",
				"sudo yum install -y git",
				"sudo pacman -S --needed git",
				"sudo zypper install -y git",
				"sudo apk add git",
			}, warnings
		}
		switch pm {
		case "apt":
			if operation == "upgrade" {
				return []string{"sudo apt-get update", "sudo apt-get install --only-upgrade -y git"}, warnings
			}
			return []string{"sudo apt-get update", "sudo apt-get install -y git"}, warnings
		case "dnf":
			if operation == "upgrade" {
				return []string{"sudo dnf upgrade -y git"}, warnings
			}
			return []string{"sudo dnf install -y git"}, warnings
		case "yum":
			if operation == "upgrade" {
				return []string{"sudo yum update -y git"}, warnings
			}
			return []string{"sudo yum install -y git"}, warnings
		case "pacman":
			if operation == "upgrade" {
				return []string{"sudo pacman -Syu"}, warnings
			}
			return []string{"sudo pacman -S --needed git"}, warnings
		case "zypper":
			if operation == "upgrade" {
				return []string{"sudo zypper update git"}, warnings
			}
			return []string{"sudo zypper install -y git"}, warnings
		case "apk":
			if operation == "upgrade" {
				return []string{"sudo apk upgrade git"}, warnings
			}
			return []string{"sudo apk add git"}, warnings
		}
	}

	// macOS. Xcode Command Line Tools provide Apple Git; Homebrew provides a
	// newer upstream build.
	if pm == "brew" {
		if operation == "upgrade" {
			return []string{"brew update", "brew upgrade git"}, warnings
		}
		return []string{"brew install git"}, warnings
	}
	warnings = append(warnings, "未检测到 Homebrew；Xcode 命令行工具自带 Apple Git，如需较新的版本请先按 https://brew.sh 指引安装 Homebrew，再执行 brew install git。")
	if operation == "upgrade" {
		return []string{"xcode-select --install", "brew update", "brew upgrade git"}, warnings
	}
	return []string{"xcode-select --install", "brew install git"}, warnings
}
