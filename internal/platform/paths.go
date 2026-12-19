// Package platform contains OS integration: path resolution, process
// execution, archive-independent file helpers and user environment changes.
package platform

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/fsutil"
)

// ResolvePaths determines all Lambda directories. LAMBDA_HOME switches to a
// portable root (config/, data/, cache/); LAMBDA_USER_HOME overrides the user
// home used to locate tool configs (useful for tests and sandboxing).
//
// Outside portable mode a data directory override persisted in
// <ConfigDir>/config.json ("dataDir") is applied to the data directory and
// every directory derived from it.
func ResolvePaths() (core.Paths, error) {
	home, err := userHome()
	if err != nil {
		return core.Paths{}, err
	}
	configDir, dataDir, cacheDir, portable := defaultDirs(home)
	p := buildPaths(home, configDir, dataDir, cacheDir, portable)
	p.DefaultDataDir = filepath.Clean(dataDir)
	if !portable {
		override, err := ReadDataDirOverride(p.ConfigFile)
		if err != nil {
			return core.Paths{}, err
		}
		if override != "" {
			if !filepath.IsAbs(override) {
				return core.Paths{}, fmt.Errorf("配置文件 %s 中的 dataDir 必须是绝对路径: %s", p.ConfigFile, override)
			}
			clean := filepath.Clean(override)
			if isRootDir(clean) {
				return core.Paths{}, fmt.Errorf("配置文件 %s 中的 dataDir 不能是根目录: %s", p.ConfigFile, override)
			}
			p = applyDataDirOverride(p, clean)
		}
	}
	return p, nil
}

func defaultDirs(home string) (configDir, dataDir, cacheDir string, portable bool) {
	if root := strings.TrimSpace(os.Getenv("LAMBDA_HOME")); root != "" {
		abs, err := filepath.Abs(root)
		if err != nil {
			abs = filepath.Clean(root)
		}
		return filepath.Join(abs, "config"), filepath.Join(abs, "data"), filepath.Join(abs, "cache"), true
	}
	switch runtime.GOOS {
	case "windows":
		appData := strings.TrimSpace(os.Getenv("APPDATA"))
		if appData == "" {
			appData = filepath.Join(home, "AppData", "Roaming")
		}
		localAppData := strings.TrimSpace(os.Getenv("LOCALAPPDATA"))
		if localAppData == "" {
			localAppData = filepath.Join(home, "AppData", "Local")
		}
		configDir = filepath.Join(appData, "Lambda")
		dataDir = filepath.Join(localAppData, "Lambda")
		cacheDir = filepath.Join(localAppData, "Lambda", "cache")
	case "darwin":
		configDir = filepath.Join(home, "Library", "Application Support", "Lambda")
		dataDir = filepath.Join(home, "Library", "Application Support", "Lambda")
		cacheDir = filepath.Join(home, "Library", "Caches", "Lambda")
	default:
		configDir = filepath.Join(xdgDir("XDG_CONFIG_HOME", home, ".config"), "lambda")
		dataDir = filepath.Join(xdgDir("XDG_DATA_HOME", home, ".local", "share"), "lambda")
		cacheDir = filepath.Join(xdgDir("XDG_CACHE_HOME", home, ".cache"), "lambda")
	}
	return configDir, dataDir, cacheDir, false
}

func buildPaths(home, configDir, dataDir, cacheDir string, portable bool) core.Paths {
	return core.Paths{
		Home:          home,
		ConfigDir:     configDir,
		DataDir:       dataDir,
		CacheDir:      cacheDir,
		ManagedDir:    filepath.Join(dataDir, "toolchains"),
		DownloadsDir:  filepath.Join(cacheDir, "downloads"),
		SnapshotsDir:  filepath.Join(dataDir, "snapshots"),
		QuarantineDir: filepath.Join(dataDir, "quarantine"),
		TasksDir:      filepath.Join(dataDir, "tasks"),
		StateFile:     filepath.Join(dataDir, "state.json"),
		ConfigFile:    filepath.Join(configDir, "config.json"),
		EnvFile:       filepath.Join(configDir, "env.sh"),
		Portable:      portable,
	}
}

// applyDataDirOverride returns p with DataDir and derived directories pointed
// at the custom data directory. When the default cache directory lives under
// the default data directory (Windows), the cache follows the data directory
// so removing the old directory cannot delete or strand the cache.
func applyDataDirOverride(p core.Paths, dataDir string) core.Paths {
	dataDir = filepath.Clean(dataDir)
	oldDefault := p.DataDir
	cacheNested := false
	var cacheRel string
	if core.IsWithin(oldDefault, p.CacheDir) {
		if rel, err := filepath.Rel(oldDefault, p.CacheDir); err == nil && rel != "." && !strings.HasPrefix(rel, "..") {
			cacheNested = true
			cacheRel = rel
		}
	}
	p.DataDir = dataDir
	p.ManagedDir = filepath.Join(dataDir, "toolchains")
	p.SnapshotsDir = filepath.Join(dataDir, "snapshots")
	p.QuarantineDir = filepath.Join(dataDir, "quarantine")
	p.TasksDir = filepath.Join(dataDir, "tasks")
	p.StateFile = filepath.Join(dataDir, "state.json")
	if cacheNested {
		p.CacheDir = filepath.Join(dataDir, cacheRel)
		p.DownloadsDir = filepath.Join(p.CacheDir, "downloads")
	}
	p.DataDirCustom = !core.SamePath(dataDir, p.DefaultDataDir)
	return p
}

// PathsForDataDir derives the full set of paths for a new data directory
// without reading or writing any files. ConfigDir, CacheDir semantics follow
// applyDataDirOverride given the current paths.
func PathsForDataDir(p core.Paths, dataDir string) core.Paths {
	base := p
	if base.DefaultDataDir == "" {
		base.DefaultDataDir = base.DataDir
	}
	// Reset to the default-derived layout before computing the override so
	// repeated moves keep the cache handling stable.
	if base.DataDirCustom {
		if core.IsWithin(base.DataDir, base.CacheDir) {
			if rel, err := filepath.Rel(base.DataDir, base.CacheDir); err == nil && rel != "." && !strings.HasPrefix(rel, "..") {
				base.CacheDir = filepath.Join(base.DefaultDataDir, rel)
			}
		}
		base.DataDir = base.DefaultDataDir
		base.DataDirCustom = false
	}
	return applyDataDirOverride(base, dataDir)
}

func isRootDir(path string) bool {
	clean := filepath.Clean(path)
	return clean == "." || clean == string(filepath.Separator) ||
		clean == filepath.VolumeName(clean)+string(filepath.Separator)
}

func userHome() (string, error) {
	if override := strings.TrimSpace(os.Getenv("LAMBDA_USER_HOME")); override != "" {
		return filepath.Abs(override)
	}
	return os.UserHomeDir()
}

func xdgDir(envKey, home string, fallback ...string) string {
	if v := strings.TrimSpace(os.Getenv(envKey)); v != "" {
		return v
	}
	parts := append([]string{home}, fallback...)
	return filepath.Join(parts...)
}

// ReadDataDirOverride reads the persisted dataDir override from Lambda's
// bootstrap config file. A missing file or field yields an empty string.
func ReadDataDirOverride(configFile string) (string, error) {
	if strings.TrimSpace(configFile) == "" {
		return "", nil
	}
	entries, err := readConfigObject(configFile)
	if err != nil {
		return "", err
	}
	raw, ok := entries["dataDir"]
	if !ok {
		return "", nil
	}
	var value string
	if err := json.Unmarshal(raw, &value); err != nil {
		return "", fmt.Errorf("配置文件 %s 中的 dataDir 字段无效: %w", configFile, err)
	}
	return strings.TrimSpace(value), nil
}

// WriteDataDirConfig persists the dataDir override in the bootstrap config
// file while preserving unrelated fields. An empty dataDir removes the field.
func WriteDataDirConfig(configFile, dataDir string) error {
	if strings.TrimSpace(configFile) == "" {
		return fmt.Errorf("配置文件路径为空")
	}
	dataDir = strings.TrimSpace(dataDir)
	entries, err := readConfigObject(configFile)
	if err != nil {
		return err
	}
	if dataDir == "" {
		delete(entries, "dataDir")
	} else {
		clean := filepath.Clean(dataDir)
		if !filepath.IsAbs(clean) {
			return fmt.Errorf("数据目录必须是绝对路径: %s", dataDir)
		}
		if isRootDir(clean) {
			return fmt.Errorf("数据目录不能是根目录: %s", dataDir)
		}
		raw, err := json.Marshal(clean)
		if err != nil {
			return err
		}
		entries["dataDir"] = raw
	}
	data, err := json.MarshalIndent(entries, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	if err := os.MkdirAll(filepath.Dir(configFile), 0o755); err != nil {
		return fmt.Errorf("创建配置目录失败: %w", err)
	}
	if err := fsutil.AtomicWriteFile(configFile, data, 0o600); err != nil {
		return fmt.Errorf("写入配置 %s 失败: %w", configFile, err)
	}
	return nil
}

// ClearDataDirConfig removes the persisted dataDir override.
func ClearDataDirConfig(configFile string) error {
	return WriteDataDirConfig(configFile, "")
}

func readConfigObject(path string) (map[string]json.RawMessage, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return map[string]json.RawMessage{}, nil
		}
		return nil, fmt.Errorf("读取配置 %s 失败: %w", path, err)
	}
	entries := map[string]json.RawMessage{}
	if len(strings.TrimSpace(string(data))) == 0 {
		return entries, nil
	}
	if err := json.Unmarshal(data, &entries); err != nil {
		return nil, fmt.Errorf("配置文件 %s 损坏: %w", path, err)
	}
	if entries == nil {
		entries = map[string]json.RawMessage{}
	}
	return entries, nil
}

// EnsureBaseDirs creates Lambda's core directories.
func EnsureBaseDirs(p core.Paths) error {
	dirs := []string{
		p.Home, p.ConfigDir, p.DataDir, p.CacheDir, p.ManagedDir,
		p.DownloadsDir, p.SnapshotsDir, p.QuarantineDir, p.TasksDir,
	}
	for _, d := range dirs {
		if d == "" {
			continue
		}
		if err := os.MkdirAll(d, 0o755); err != nil {
			return err
		}
	}
	return nil
}
