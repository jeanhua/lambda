package engine

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
	"github.com/jeanhua/lambda/internal/store"
)

const (
	maxWorkspaceRoots = 50
	maxScanDirs       = 50
)

// GetSettings returns persisted settings along with app paths and platform.
func (e *Engine) GetSettings(ctx context.Context) (domain.SettingsView, error) {
	snap := e.Store.Snapshot()
	roots := append([]string{}, snap.Settings.WorkspaceRoots...)
	if roots == nil {
		roots = []string{}
	}
	scanDirs := map[string][]string{}
	for provider, dirs := range snap.Settings.ScanDirs {
		if len(dirs) == 0 {
			continue
		}
		scanDirs[provider] = append([]string{}, dirs...)
	}
	return domain.SettingsView{
		WorkspaceRoots: roots,
		ScanDirs:       scanDirs,
		Paths:          e.Runtime.Paths.AppPaths(),
		Platform:       e.Runtime.GOOS,
		Portable:       e.Runtime.Paths.Portable,
		DataDirCustom:  e.Runtime.Paths.DataDirCustom,
		DefaultDataDir: e.Runtime.Paths.DefaultDataDir,
	}, nil
}

// SetWorkspaceRoots validates and persists the user's workspace roots. Only
// these directories are ever scanned for project artifacts.
func (e *Engine) SetWorkspaceRoots(ctx context.Context, roots []string) error {
	cleaned := []string{}
	seen := map[string]bool{}
	for _, raw := range roots {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		abs, err := filepath.Abs(raw)
		if err != nil {
			return fmt.Errorf("无效的工作区路径 %q: %w", raw, err)
		}
		info, err := os.Stat(abs)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return fmt.Errorf("工作区目录不存在: %s", abs)
			}
			return fmt.Errorf("无法访问工作区目录 %s: %w", abs, err)
		}
		if !info.IsDir() {
			return fmt.Errorf("工作区路径不是目录: %s", abs)
		}
		key := core.CanonicalPath(abs)
		if resolved, err := filepath.EvalSymlinks(abs); err == nil {
			key = core.CanonicalPath(resolved)
		}
		if seen[key] {
			continue
		}
		seen[key] = true
		cleaned = append(cleaned, filepath.Clean(abs))
		if len(cleaned) > maxWorkspaceRoots {
			return fmt.Errorf("工作区目录数量不能超过 %d 个", maxWorkspaceRoots)
		}
	}
	e.activationMu.Lock()
	err := e.Store.Mutate(func(st *store.State) error {
		st.Settings.WorkspaceRoots = cleaned
		return nil
	})
	e.activationMu.Unlock()
	if err != nil {
		return err
	}
	// Workspace artifacts are part of dependency statistics.
	e.InvalidateDepsCache()
	return nil
}

// SetScanDirs validates and persists the manual toolchain detection
// directories for one provider, then publishes them to the runtime so the
// next detection immediately probes them. Empty dirs removes the override.
func (e *Engine) SetScanDirs(ctx context.Context, provider string, dirs []string) ([]string, error) {
	provider = strings.TrimSpace(provider)
	if _, err := e.requireProvider(provider); err != nil {
		return nil, err
	}
	cleaned := []string{}
	seen := map[string]bool{}
	for _, raw := range dirs {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		abs, err := filepath.Abs(raw)
		if err != nil {
			return nil, fmt.Errorf("无效的检测目录 %q: %w", raw, err)
		}
		info, err := os.Stat(abs)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil, fmt.Errorf("检测目录不存在: %s", abs)
			}
			return nil, fmt.Errorf("无法访问检测目录 %s: %w", abs, err)
		}
		if !info.IsDir() {
			return nil, fmt.Errorf("检测路径不是目录: %s", abs)
		}
		key := core.CanonicalPath(abs)
		if resolved, err := filepath.EvalSymlinks(abs); err == nil {
			key = core.CanonicalPath(resolved)
		}
		if seen[key] {
			continue
		}
		seen[key] = true
		cleaned = append(cleaned, filepath.Clean(abs))
		if len(cleaned) > maxScanDirs {
			return nil, fmt.Errorf("单个工具链的检测目录数量不能超过 %d 个", maxScanDirs)
		}
	}
	e.activationMu.Lock()
	defer e.activationMu.Unlock()
	err := e.Store.Mutate(func(st *store.State) error {
		if st.Settings.ScanDirs == nil {
			st.Settings.ScanDirs = map[string][]string{}
		}
		if len(cleaned) == 0 {
			delete(st.Settings.ScanDirs, provider)
		} else {
			st.Settings.ScanDirs[provider] = append([]string{}, cleaned...)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	e.Runtime.SetScanDirs(e.Store.Snapshot().Settings.ScanDirs)
	return cleaned, nil
}

// addScanDir persists a single detection directory for a provider without
// failing when it already exists. It is used after installing into a custom
// root so subsequent scans discover the installation.
func (e *Engine) addScanDir(provider, dir string) error {
	provider = strings.TrimSpace(provider)
	dir = strings.TrimSpace(dir)
	if provider == "" || dir == "" {
		return nil
	}
	if _, err := e.requireProvider(provider); err != nil {
		return err
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return fmt.Errorf("无效的检测目录 %q: %w", dir, err)
	}
	abs = filepath.Clean(abs)
	e.activationMu.Lock()
	defer e.activationMu.Unlock()
	err = e.Store.Mutate(func(st *store.State) error {
		if st.Settings.ScanDirs == nil {
			st.Settings.ScanDirs = map[string][]string{}
		}
		dirs := st.Settings.ScanDirs[provider]
		for _, existing := range dirs {
			if core.SamePath(existing, abs) {
				return nil
			}
		}
		if len(dirs) >= maxScanDirs {
			return fmt.Errorf("单个工具链的检测目录数量不能超过 %d 个", maxScanDirs)
		}
		st.Settings.ScanDirs[provider] = append(dirs, abs)
		return nil
	})
	if err != nil {
		return err
	}
	e.Runtime.SetScanDirs(e.Store.Snapshot().Settings.ScanDirs)
	return nil
}
