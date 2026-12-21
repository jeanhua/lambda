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

// mergePathEntries builds the updated user PATH: newManaged entries are
// placed first (de-duplicated among themselves), then current entries with at
// most one occurrence of each previousManaged entry removed. Existing
// occurrences of newManaged entries stay in the remainder so a directory that
// already belonged to the user's PATH is not lost when Lambda switches away
// from it later.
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
	// Lambda prepends exactly one managed copy of each previous path, so
	// remove only one occurrence and leave any pre-existing copies later on
	// PATH intact.
	removedPrev := make(map[string]bool, len(prev))
	seen = make(map[string]bool, len(current))
	for _, p := range current {
		if strings.TrimSpace(p) == "" {
			continue
		}
		k := pathKey(p)
		if k == "" {
			continue
		}
		if prev[k] && !removedPrev[k] {
			removedPrev[k] = true
			continue
		}
		if seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, p)
	}
	return out
}

// effectivePathAfterUpdate returns the PATH value a process observes after
// applying update on top of base: new managed entries are moved to the front
// while every other base entry keeps its position. PreviousPath entries are
// not removed from base because base is the host process PATH and those
// directories may belong to the user, the system or other installed
// toolchains; hiding them would make it impossible to detect other
// installations of the same tool until the process restarts.
func effectivePathAfterUpdate(base string, update EnvUpdate) string {
	parts := mergeOverlayPath(filepath.SplitList(base), update.PathPrepend)
	return strings.Join(parts, string(os.PathListSeparator))
}

func mergeOverlayPath(current, newManaged []string) []string {
	out := make([]string, 0, len(current)+len(newManaged))
	seen := make(map[string]bool, len(current)+len(newManaged))
	add := func(raw string) {
		p := strings.Trim(strings.TrimSpace(raw), `"`)
		if p == "" {
			return
		}
		k := pathKey(p)
		if k == "" || seen[k] {
			return
		}
		seen[k] = true
		out = append(out, p)
	}
	for _, p := range newManaged {
		add(p)
	}
	for _, p := range current {
		add(p)
	}
	return out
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
