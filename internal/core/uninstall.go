package core

import (
	"errors"
	"fmt"
	"os"
	pathpkg "path"
	"path/filepath"
	"runtime"
	"strings"
)

// ValidateManualUninstallPath validates an installation path before it is
// included in manual uninstall guidance. It rejects empty, relative, volume
// root, Lambda protected and Lambda managed paths, as well as non-directory
// paths that already exist.
func ValidateManualUninstallPath(rt *Runtime, rawPath string) (string, error) {
	raw := strings.TrimSpace(rawPath)
	if raw == "" {
		return "", errors.New("拒绝卸载：安装路径为空")
	}
	if !filepath.IsAbs(raw) {
		return "", fmt.Errorf("拒绝卸载：安装路径必须是绝对路径: %s", rawPath)
	}
	clean := filepath.Clean(raw)
	if filepath.Dir(clean) == clean {
		return "", fmt.Errorf("拒绝卸载：不能删除磁盘根目录: %s", clean)
	}
	if label, protected := isProtectedDir(rt, clean); protected {
		return "", fmt.Errorf("拒绝卸载 Lambda 的%s: %s", label, clean)
	}
	if isBroadSystemDir(runtimeGOOS(rt), clean) {
		return "", fmt.Errorf("拒绝生成手动删除命令：安装路径位于系统目录或范围过大: %s，请使用系统包管理器或官方卸载程序处理", clean)
	}
	if rt != nil && strings.TrimSpace(rt.Paths.ManagedDir) != "" {
		managedDir := filepath.Clean(rt.Paths.ManagedDir)
		if IsWithin(managedDir, clean) {
			return "", fmt.Errorf("拒绝卸载：非托管安装路径位于 Lambda 托管目录内: %s", clean)
		}
	}
	if info, err := os.Stat(clean); err == nil {
		if !info.IsDir() {
			return "", fmt.Errorf("拒绝卸载：安装路径不是目录: %s", clean)
		}
	} else if !os.IsNotExist(err) {
		return "", fmt.Errorf("检查卸载路径失败: %w", err)
	}
	return clean, nil
}

func runtimeGOOS(rt *Runtime) string {
	if rt != nil && strings.TrimSpace(rt.GOOS) != "" {
		return rt.GOOS
	}
	return runtime.GOOS
}

func isBroadSystemDir(goos, clean string) bool {
	goos = strings.ToLower(strings.TrimSpace(goos))
	if goos == "windows" {
		vol := filepath.VolumeName(clean)
		if vol == "" {
			return false
		}
		root := vol + string(filepath.Separator)
		lower := strings.ToLower(clean)
		for _, name := range []string{"windows", "program files", "program files (x86)", "programdata", "users"} {
			if strings.ToLower(filepath.Clean(filepath.Join(root, name))) == lower {
				return true
			}
		}
		return false
	}
	for _, dir := range []string{
		"/", "/bin", "/sbin", "/lib", "/lib64", "/etc", "/var", "/tmp",
		"/usr", "/usr/local", "/usr/bin", "/usr/sbin", "/usr/lib", "/usr/lib64", "/usr/share", "/usr/libexec",
		"/opt", "/opt/homebrew", "/opt/local",
		"/home", "/Users", "/Applications", "/System", "/Library", "/root",
	} {
		if clean == filepath.Clean(dir) {
			return true
		}
	}
	return false
}

// ManualRemoveCommand returns an OS-appropriate command that recursively
// removes path when the user runs it manually.
func ManualRemoveCommand(goos, path string) string {
	if strings.EqualFold(strings.TrimSpace(goos), "windows") {
		clean := filepath.Clean(strings.TrimSpace(path))
		return fmt.Sprintf("Remove-Item -LiteralPath %s -Recurse -Force", ManualShellQuote(goos, clean))
	}
	clean := pathpkg.Clean(strings.TrimSpace(path))
	return "rm -rf -- " + ManualShellQuote(goos, clean)
}

// ManualShellQuote quotes an argument for manual commands on the given OS.
// Windows commands use PowerShell single-quoted strings; Unix commands use
// POSIX single-quoted strings.
func ManualShellQuote(goos, value string) string {
	if strings.EqualFold(strings.TrimSpace(goos), "windows") {
		return "'" + strings.ReplaceAll(value, "'", "''") + "'"
	}
	return "'" + strings.ReplaceAll(value, "'", `'\''`) + "'"
}
