// Package platform contains OS integration: path resolution, process
// execution, archive-independent file helpers and user environment changes.
package platform

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/jeanhua/lambda/internal/core"
)

// ResolvePaths determines all Lambda directories. LAMBDA_HOME switches to a
// portable root (config/, data/, cache/); LAMBDA_USER_HOME overrides the user
// home used to locate tool configs (useful for tests and sandboxing).
func ResolvePaths() (core.Paths, error) {
	home, err := userHome()
	if err != nil {
		return core.Paths{}, err
	}
	var configDir, dataDir, cacheDir string
	if root := strings.TrimSpace(os.Getenv("LAMBDA_HOME")); root != "" {
		abs, err := filepath.Abs(root)
		if err != nil {
			return core.Paths{}, err
		}
		configDir = filepath.Join(abs, "config")
		dataDir = filepath.Join(abs, "data")
		cacheDir = filepath.Join(abs, "cache")
	} else {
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
	}
	p := core.Paths{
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
	}
	return p, nil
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
