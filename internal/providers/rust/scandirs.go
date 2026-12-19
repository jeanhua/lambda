package rust

import (
	"context"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
)

func cleanCustomDir(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if abs, err := filepath.Abs(raw); err == nil {
		return filepath.Clean(abs)
	}
	return filepath.Clean(raw)
}

// appendCustomRustInstallations probes manually configured detection
// directories. A directory may be a toolchain directory (containing
// bin/rustc), a rustup home (containing toolchains/<name>/bin/rustc), a
// toolchains directory, or a parent with one-level toolchain subdirectories.
func appendCustomRustInstallations(ctx context.Context, rt *core.Runtime, installs []domain.Installation, seen map[string]int) []domain.Installation {
	dirs := rt.ScanDirs(providerID)
	if len(dirs) == 0 {
		return installs
	}
	existing := map[string]bool{}
	for _, inst := range installs {
		if inst.Path != "" {
			existing[core.CanonicalPath(inst.Path)] = true
		}
	}
	addToolchain := func(tcDir, name string) {
		if ctx.Err() != nil {
			return
		}
		tcDir = cleanCustomDir(tcDir)
		if tcDir == "" {
			return
		}
		key := core.CanonicalPath(tcDir)
		if existing[key] {
			return
		}
		rustcPath, ok := findExecutable(filepath.Join(tcDir, "bin"), "rustc", rt.GOOS)
		if !ok {
			return
		}
		inst := buildStandaloneInstallation(ctx, rt, rustcPath)
		inst.Source = sourceCustom
		if strings.TrimSpace(name) != "" {
			inst.Name = name
		}
		if inst.Details == nil {
			inst.Details = map[string]string{}
		}
		inst.Details["home"] = inst.Path
		if strings.TrimSpace(name) != "" {
			inst.Details["toolchain"] = name
		}
		existing[key] = true
		seen[key] = len(installs)
		installs = append(installs, inst)
	}
	addToolchainsDir := func(root string) bool {
		entries, err := os.ReadDir(root)
		if err != nil {
			return false
		}
		names := make([]string, 0, len(entries))
		for _, entry := range entries {
			if entry.IsDir() || entry.Type()&os.ModeSymlink != 0 {
				names = append(names, entry.Name())
			}
		}
		sort.Strings(names)
		found := false
		for i, name := range names {
			if i >= maxCustomEntries {
				break
			}
			tcDir := filepath.Join(root, name)
			if _, ok := findExecutable(filepath.Join(tcDir, "bin"), "rustc", rt.GOOS); !ok {
				continue
			}
			found = true
			addToolchain(tcDir, name)
		}
		return found
	}
	for _, raw := range dirs {
		if ctx.Err() != nil {
			break
		}
		dir := cleanCustomDir(raw)
		if dir == "" {
			continue
		}
		if _, ok := findExecutable(filepath.Join(dir, "bin"), "rustc", rt.GOOS); ok {
			addToolchain(dir, filepath.Base(dir))
			continue
		}
		if addToolchainsDir(filepath.Join(dir, "toolchains")) {
			continue
		}
		if strings.EqualFold(filepath.Base(dir), "toolchains") && addToolchainsDir(dir) {
			continue
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		names := make([]string, 0, len(entries))
		for _, entry := range entries {
			if entry.IsDir() && !strings.HasPrefix(entry.Name(), ".") {
				names = append(names, entry.Name())
			}
		}
		sort.Strings(names)
		for i, name := range names {
			if i >= maxCustomEntries {
				break
			}
			child := filepath.Join(dir, name)
			if _, ok := findExecutable(filepath.Join(child, "bin"), "rustc", rt.GOOS); ok {
				addToolchain(child, name)
			}
		}
	}
	return installs
}

const maxCustomEntries = 40
