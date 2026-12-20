package core

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

type protectedDir struct {
	label string
	path  string
}

func protectedDirs(rt *Runtime) []protectedDir {
	if rt == nil {
		return nil
	}
	return []protectedDir{
		{"用户主目录", rt.Paths.Home},
		{"配置目录", rt.Paths.ConfigDir},
		{"数据目录", rt.Paths.DataDir},
		{"缓存目录", rt.Paths.CacheDir},
		{"托管目录", rt.Paths.ManagedDir},
		{"下载缓存目录", rt.Paths.DownloadsDir},
		{"快照目录", rt.Paths.SnapshotsDir},
		{"隔离区目录", rt.Paths.QuarantineDir},
		{"任务目录", rt.Paths.TasksDir},
	}
}

func isProtectedDir(rt *Runtime, path string) (string, bool) {
	for _, item := range protectedDirs(rt) {
		if strings.TrimSpace(item.path) == "" {
			continue
		}
		if SamePath(path, item.path) {
			return item.label, true
		}
	}
	return "", false
}

// ResolveInstallRoot resolves the root directory under which a provider places
// version directories. An empty requested value selects defaultRoot. A custom
// root must be an absolute path outside Lambda's protected directories (and
// must not be nested inside the default managed root, where the managed
// scanner would misread it as a version directory).
func ResolveInstallRoot(rt *Runtime, requested, defaultRoot string) (root string, custom bool, err error) {
	base := filepath.Clean(defaultRoot)
	raw := strings.TrimSpace(requested)
	if raw == "" {
		return base, false, nil
	}
	if !filepath.IsAbs(raw) {
		return "", false, fmt.Errorf("安装目录必须是绝对路径: %s", requested)
	}
	clean := filepath.Clean(raw)
	if filepath.Dir(clean) == clean {
		return "", false, fmt.Errorf("安装目录不能是磁盘根目录: %s", clean)
	}
	if label, protected := isProtectedDir(rt, clean); protected {
		return "", false, fmt.Errorf("安装目录不能是 Lambda 的%s: %s", label, clean)
	}
	if IsWindowsAppsPath(clean) {
		return "", false, fmt.Errorf("安装目录不能位于 WindowsApps 目录内: %s", clean)
	}
	if info, statErr := os.Stat(clean); statErr == nil {
		if !info.IsDir() {
			return "", false, fmt.Errorf("安装路径已存在且不是目录: %s", clean)
		}
	} else if !os.IsNotExist(statErr) {
		return "", false, fmt.Errorf("检查安装目录失败: %w", statErr)
	}
	if SamePath(clean, base) {
		return base, false, nil
	}
	if nested := IsWithin(base, clean); nested {
		return "", false, fmt.Errorf("安装目录不能位于默认托管目录内: %s", clean)
	}
	return clean, true, nil
}

// CustomInstallRootWarning is the standard warning attached to install plans
// targeting a custom directory outside Lambda's managed tree.
func CustomInstallRootWarning(root string) string {
	return fmt.Sprintf("安装到自定义目录 %s：Lambda 会自动记录该检测目录，但该安装不属于 Lambda 托管安装，卸载时仅提供手动清理指引。", root)
}
