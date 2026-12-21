package platform

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/jeanhua/lambda/internal/core"
)

// EnvUpdate describes the user-level environment changes needed to activate
// toolchains. PathPrepend entries are placed before PATH; PreviousPath entries
// were previously managed by Lambda and are removed first.
type EnvUpdate struct {
	PathPrepend  []string          `json:"pathPrepend,omitempty"`
	PreviousPath []string          `json:"previousPath,omitempty"`
	Set          map[string]string `json:"set,omitempty"`
	Unset        []string          `json:"unset,omitempty"`
	Reason       string            `json:"reason,omitempty"`
}

// EnvApplyResult reports what was written and where the backup lives.
// AppliedPath is the effective PATH value after applying the update; the
// engine uses it to refresh the in-process environment overlay.
type EnvApplyResult struct {
	BackupPath  string   `json:"backupPath,omitempty"`
	ShellRCPath string   `json:"shellRcPath,omitempty"`
	EnvFile     string   `json:"envFile,omitempty"`
	AppliedPath string   `json:"appliedPath,omitempty"`
	Notes       []string `json:"notes,omitempty"`
}

// EnvApplier applies user environment changes. The interface allows tests to
// run activation plans without touching the real user environment.
type EnvApplier interface {
	Apply(ctx context.Context, paths core.Paths, update EnvUpdate) (EnvApplyResult, error)
}

// DefaultEnvApplier returns the OS-specific environment applier.
func DefaultEnvApplier() EnvApplier {
	return UserEnvApplier{}
}

// envBackup is persisted next to env changes for manual recovery.
type envBackup struct {
	CreatedAt time.Time         `json:"createdAt"`
	Platform  string            `json:"platform"`
	Reason    string            `json:"reason,omitempty"`
	Update    EnvUpdate         `json:"update"`
	Before    map[string]string `json:"before,omitempty"`
	After     map[string]string `json:"after,omitempty"`
	Extra     map[string]string `json:"extra,omitempty"`
}

func writeEnvBackup(paths core.Paths, backup envBackup) (string, error) {
	dir := filepath.Join(paths.DataDir, "env-backups")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	backup.CreatedAt = time.Now()
	backup.Platform = runtime.GOOS
	data, err := json.MarshalIndent(backup, "", "  ")
	if err != nil {
		return "", err
	}
	name := fmt.Sprintf("env-%s.json", backup.CreatedAt.Format("20060102-150405.000"))
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		return "", err
	}
	return path, nil
}

// mergePathEntries removes previous managed entries from current and
// prepends the new entries, preserving order and de-duplicating.
func mergePathEntries(current []string, previousManaged, newManaged []string) []string {
	prev := make(map[string]bool, len(previousManaged))
	for _, p := range previousManaged {
		if k := pathKey(p); k != "" {
			prev[k] = true
		}
	}
	out := make([]string, 0, len(current)+len(newManaged))
	seen := make(map[string]bool, len(newManaged))
	for _, p := range newManaged {
		if strings.TrimSpace(p) == "" {
			continue
		}
		k := pathKey(p)
		if k == "" || seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, p)
	}
	// Skip entries already added above as well, so a new managed directory
	// that already sits later on PATH is promoted to the front instead of
	// remaining shadowed by another executable earlier on PATH.
	for _, p := range current {
		if strings.TrimSpace(p) == "" {
			continue
		}
		k := pathKey(p)
		if k == "" || prev[k] || seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, p)
	}
	return out
}

// effectivePathAfterUpdate returns the PATH value a process observes after
// applying update on top of base: previous managed entries are removed and
// new managed entries are prepended, preserving other entries and order.
func effectivePathAfterUpdate(base string, update EnvUpdate) string {
	parts := mergePathEntries(filepath.SplitList(base), update.PreviousPath, update.PathPrepend)
	return strings.Join(parts, string(os.PathListSeparator))
}

func pathKey(p string) string {
	p = strings.Trim(strings.TrimSpace(p), `"`)
	if p == "" {
		return ""
	}
	p = strings.TrimRight(p, `/\`)
	if runtime.GOOS == "windows" {
		p = strings.ToLower(p)
	}
	return p
}
