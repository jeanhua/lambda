package core

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// LookPath resolves an executable name using Lambda's effective PATH. When a
// managed PATH overlay exists in the runtime, the whole overlay is searched
// in order before the underlying executor is consulted, so tools activated in
// this session remain visible even though the process inherited a stale PATH.
func (r *Runtime) LookPath(file string) (string, error) {
	if r == nil || r.Exec == nil {
		return "", fmt.Errorf("executor unavailable")
	}
	file = strings.TrimSpace(file)
	if file == "" {
		return "", fmt.Errorf("executable name is empty")
	}
	pathValue, hasOverlay := r.pathOverlay()
	if hasOverlay && strings.TrimSpace(pathValue) != "" {
		if !strings.ContainsAny(file, `/\`) {
			if found := findExecutableInDirs(file, splitPathEntries(pathValue), r.GOOS, r.Getenv("PATHEXT")); found != "" {
				return found, nil
			}
			return "", fmt.Errorf("executable file not found in PATH: %s", file)
		}
		return r.Exec.LookPath(file)
	}
	return r.Exec.LookPath(file)
}

// pathOverlay returns the managed PATH overlay, if one is set.
func (r *Runtime) pathOverlay() (string, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if v, ok := r.overrides["PATH"]; ok {
		return v, true
	}
	if strings.EqualFold(r.GOOS, "windows") {
		for k, v := range r.overrides {
			if strings.EqualFold(k, "PATH") {
				return v, true
			}
		}
	}
	return "", false
}

// splitPathEntries splits a PATH value, trimming surrounding whitespace and
// quotes while preserving entry order.
func splitPathEntries(value string) []string {
	var entries []string
	for _, raw := range filepath.SplitList(value) {
		entry := strings.Trim(strings.TrimSpace(raw), `"`)
		if entry == "" {
			continue
		}
		entries = append(entries, entry)
	}
	return entries
}

// findExecutableInDirs searches dirs for file following LookPath rules for the
// given OS, including PATHEXT resolution on Windows.
func findExecutableInDirs(file string, dirs []string, goos, pathExt string) string {
	windows := strings.EqualFold(goos, "windows")
	if !windows {
		for _, dir := range dirs {
			candidate := filepath.Join(dir, file)
			if isExecutableFile(candidate, false) {
				return candidate
			}
		}
		return ""
	}
	exts := windowsExecutableExts(pathExt)
	hasExt := hasExtension(file)
	for _, dir := range dirs {
		base := filepath.Join(dir, file)
		if hasExt && isExecutableFile(base, true) {
			return base
		}
		for _, ext := range exts {
			candidate := base + ext
			if isExecutableFile(candidate, true) {
				return candidate
			}
		}
	}
	return ""
}

func windowsExecutableExts(pathExt string) []string {
	var exts []string
	for _, raw := range strings.Split(pathExt, ";") {
		ext := strings.ToLower(strings.TrimSpace(raw))
		if ext == "" {
			continue
		}
		if ext[0] != '.' {
			ext = "." + ext
		}
		exts = append(exts, ext)
	}
	if len(exts) == 0 {
		return []string{".com", ".exe", ".bat", ".cmd"}
	}
	return exts
}

// hasExtension reports whether file carries an extension in its base name
// rather than in a directory component.
func hasExtension(file string) bool {
	i := strings.LastIndex(file, ".")
	if i < 0 {
		return false
	}
	return strings.LastIndexAny(file, `:\/`) < i
}

func isExecutableFile(path string, windows bool) bool {
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		return false
	}
	if windows {
		return true
	}
	return info.Mode()&0o111 != 0
}
