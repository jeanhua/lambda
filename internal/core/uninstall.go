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

// ValidateAdoptSourcePath validates the source directory of an external
// installation before it is copied into Lambda's managed directory. It
// rejects empty, relative, volume root, Lambda protected and managed paths,
// broad system directories, symlink roots and non-directory paths.
func ValidateAdoptSourcePath(rt *Runtime, rawPath string) (string, error) {
	raw := strings.TrimSpace(rawPath)
	if raw == "" {
		return "", errors.New("拒绝转入托管：安装路径为空")
	}
	if !filepath.IsAbs(raw) {
		return "", fmt.Errorf("拒绝转入托管：安装路径必须是绝对路径: %s", rawPath)
	}
	clean := filepath.Clean(raw)
	if filepath.Dir(clean) == clean {
		return "", fmt.Errorf("拒绝转入托管：不能复制磁盘根目录: %s", clean)
	}
	info, err := os.Lstat(clean)
	if err != nil {
		if os.IsNotExist(err) {
			return "", fmt.Errorf("拒绝转入托管：源目录不存在: %s", clean)
		}
		return "", fmt.Errorf("检查转入托管源目录失败: %w", err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return "", fmt.Errorf("拒绝转入托管：源目录本身不能是符号链接，请使用其实际路径: %s", clean)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("拒绝转入托管：源路径不是目录: %s", clean)
	}
	check := func(path, display string) error {
		if label, protected := isProtectedDir(rt, path); protected {
			return fmt.Errorf("拒绝转入托管：安装路径是 Lambda 的%s: %s", label, display)
		}
		if IsWindowsAppsPath(path) {
			return fmt.Errorf("拒绝转入托管：安装路径位于 WindowsApps 目录内: %s", display)
		}
		if isBroadSystemDir(runtimeGOOS(rt), path) {
			return fmt.Errorf("拒绝转入托管：安装路径位于系统目录或范围过大: %s，请使用系统包管理器或官方安装器管理", display)
		}
		if rt != nil && strings.TrimSpace(rt.Paths.ManagedDir) != "" {
			managedDir := filepath.Clean(rt.Paths.ManagedDir)
			if pathWithinResolved(managedDir, path) {
				return fmt.Errorf("拒绝转入托管：该安装已位于 Lambda 托管目录内: %s", display)
			}
		}
		return nil
	}
	if err := check(clean, clean); err != nil {
		return "", err
	}
	if resolved, err := filepath.EvalSymlinks(clean); err == nil {
		resolved = filepath.Clean(resolved)
		if CanonicalPath(resolved) != CanonicalPath(clean) {
			if err := check(resolved, clean); err != nil {
				return "", err
			}
		}
	}
	return clean, nil
}

func runtimeGOOS(rt *Runtime) string {
	if rt != nil && strings.TrimSpace(rt.GOOS) != "" {
		return rt.GOOS
	}
	return runtime.GOOS
}

// IsWindowsAppsPath reports whether path is a WindowsApps directory or a path
// inside one. WindowsApps directories (%LOCALAPPDATA%\Microsoft\WindowsApps
// for per-user app execution aliases and %ProgramFiles%\WindowsApps for
// machine-wide Store packages) are managed by Windows and shared by installed
// applications, so they must never be treated as a tool's installation root
// or removed recursively.
func IsWindowsAppsPath(path string) bool {
	return hasPathSegment(path, "WindowsApps")
}

func hasPathSegment(path, want string) bool {
	for _, seg := range splitPathSegments(path) {
		if strings.EqualFold(seg, want) {
			return true
		}
	}
	return false
}

func splitPathSegments(path string) []string {
	return strings.FieldsFunc(path, func(r rune) bool { return r == '\\' || r == '/' })
}

func isBroadSystemDir(goos, clean string) bool {
	goos = strings.ToLower(strings.TrimSpace(goos))
	if goos == "windows" {
		if IsWindowsAppsPath(clean) {
			return true
		}
		segments := splitPathSegments(clean)
		if len(segments) > 0 && strings.HasSuffix(segments[0], ":") {
			segments = segments[1:]
		}
		if len(segments) == 0 {
			return false
		}
		if strings.EqualFold(segments[0], "windows") {
			return true
		}
		if isSharedWindowsContainer(segments) {
			return true
		}
		if len(segments) == 1 {
			switch strings.ToLower(segments[0]) {
			case "program files", "program files (x86)", "programdata", "users":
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

// isSharedWindowsContainer reports whether segments name a shared Windows
// container directory such as AppData, AppData\Local, AppData\Local\Microsoft
// or AppData\Local\Programs. These directories hold data for many unrelated
// applications and must not be removed recursively. segments must already
// have the volume prefix stripped.
func isSharedWindowsContainer(segments []string) bool {
	n := len(segments)
	if n == 0 {
		return false
	}
	lower := func(i int) string { return strings.ToLower(segments[i]) }
	if lower(n-1) == "appdata" {
		return true
	}
	if n >= 2 && lower(n-2) == "appdata" {
		switch lower(n - 1) {
		case "local", "roaming", "locallow":
			return true
		}
	}
	if n >= 3 && lower(n-3) == "appdata" && lower(n-2) == "local" {
		switch lower(n - 1) {
		case "microsoft", "programs", "packages", "temp":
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
