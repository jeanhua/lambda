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

const maxWorkspaceRoots = 50

// GetSettings returns persisted settings along with app paths and platform.
func (e *Engine) GetSettings(ctx context.Context) (domain.SettingsView, error) {
	snap := e.Store.Snapshot()
	roots := append([]string{}, snap.Settings.WorkspaceRoots...)
	if roots == nil {
		roots = []string{}
	}
	return domain.SettingsView{
		WorkspaceRoots: roots,
		Paths:          e.Runtime.Paths.AppPaths(),
		Platform:       e.Runtime.GOOS,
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
	defer e.activationMu.Unlock()
	return e.Store.Mutate(func(st *store.State) error {
		st.Settings.WorkspaceRoots = cleaned
		return nil
	})
}
