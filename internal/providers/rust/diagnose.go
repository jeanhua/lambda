package rust

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
)

// Diagnose implements core.Diagnoser.
func (p *provider) Diagnose(ctx context.Context, rt *core.Runtime, detection domain.Detection) ([]domain.Finding, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	findings := make([]domain.Finding, 0, 3)

	envSpecs := []struct {
		key        string
		id         string
		missing    string
		notDir     string
		detail     string
		suggestion string
	}{
		{
			key:        "RUSTUP_HOME",
			id:         "rust.env.rustup-home",
			missing:    "RUSTUP_HOME 指向的路径不存在",
			notDir:     "RUSTUP_HOME 指向的路径不是目录",
			detail:     "环境变量 %s 设置为 \"%s\"，但该路径不存在。",
			suggestion: "请修正或移除该环境变量，或创建对应目录，否则 rustup 可能无法找到工具链。",
		},
		{
			key:        "CARGO_HOME",
			id:         "rust.env.cargo-home",
			missing:    "CARGO_HOME 指向的路径不存在",
			notDir:     "CARGO_HOME 指向的路径不是目录",
			detail:     "环境变量 %s 设置为 \"%s\"，但该路径不存在。",
			suggestion: "请修正或移除该环境变量，或创建对应目录，否则 cargo 可能无法读取全局工具与缓存。",
		},
	}
	for _, spec := range envSpecs {
		raw := strings.TrimSpace(rt.Getenv(spec.key))
		if raw == "" {
			continue
		}
		info, err := os.Stat(raw)
		if err == nil && info.IsDir() {
			continue
		}
		id := spec.id + ".missing"
		title := spec.missing
		detail := fmt.Sprintf(spec.detail, spec.key, raw)
		if err == nil && !info.IsDir() {
			id = spec.id + ".not-directory"
			title = spec.notDir
			detail = fmt.Sprintf("环境变量 %s 设置为 \"%s\"，但该路径不是目录。", spec.key, raw)
		}
		findings = append(findings, domain.Finding{
			ID:         id,
			Severity:   "warning",
			Provider:   providerID,
			Title:      title,
			Detail:     detail,
			Suggestion: spec.suggestion,
			Fix:        rustEnvFix(rt, spec.key, raw),
		})
	}

	homes := detectedRustupHomes(rt, detection)
	if len(homes) > 1 && rustSelectionActive(rt, detection) == nil {
		finding := domain.Finding{
			ID:         "rust.multiple-rustup-homes",
			Severity:   "info",
			Provider:   providerID,
			Title:      "检测到多个 rustup 环境",
			Detail:     "检测到多个 rustup 主目录：" + strings.Join(homes, "、") + "。Lambda 托管环境与系统 rustup 环境彼此独立。",
			Suggestion: "可在 Lambda 中选择要激活的工具链；激活后会通过 RUSTUP_HOME 与 CARGO_HOME 指向对应环境。",
		}
		if chosen := pickRustFixInstallation(rt, detection); chosen != nil {
			label := strings.TrimSpace(chosen.Name)
			if label == "" {
				label = "Rust " + strings.TrimSpace(chosen.Version)
			}
			summary := fmt.Sprintf("在 Lambda 中激活 %s，并通过 RUSTUP_HOME 与 CARGO_HOME 固定使用对应环境", strings.TrimSpace(label))
			finding.Fix = &domain.FindingFix{
				Label:          "激活工具链",
				Summary:        summary,
				Automatic:      true,
				Kind:           domain.FixKindActivate,
				Risk:           "low",
				Provider:       providerID,
				InstallationID: chosen.ID,
			}
		}
		findings = append(findings, finding)
	}
	return findings, nil
}

func rustEnvFix(rt *core.Runtime, key, raw string) *domain.FindingFix {
	if rt != nil {
		if sel, ok := rt.Selected(providerID); ok && sel.Activation != nil {
			// The invalid value is managed by an active selection; fixing it
			// belongs to activation/deactivation instead of a standalone env edit.
			if _, managed := sel.Activation.Env[key]; managed {
				return nil
			}
		}
	}
	return &domain.FindingFix{
		Label:     "移除无效的 " + key,
		Summary:   fmt.Sprintf("从当前用户环境变量中移除 %s（原值 %q 无效，修改前会自动备份）", key, raw),
		Automatic: true,
		Kind:      domain.FixKindEnv,
		Risk:      "medium",
		EnvUnset:  []string{key},
	}
}

// rustSelectionActive reports the detected Rust installation that backs
// Lambda's current selection, or nil when no usable selection exists. Once a
// toolchain is selected, RUSTUP_HOME/CARGO_HOME are explicitly pinned and the
// multiple-homes advisory is resolved.
func rustSelectionActive(rt *core.Runtime, detection domain.Detection) *domain.Installation {
	if rt == nil {
		return nil
	}
	sel, ok := rt.Selected(providerID)
	if !ok || strings.TrimSpace(sel.ID) == "" {
		return nil
	}
	for i := range detection.Installations {
		inst := &detection.Installations[i]
		if inst.ID != sel.ID {
			continue
		}
		act := inst.Activation
		if act == nil {
			act = sel.Activation
		}
		if act == nil {
			return nil
		}
		rustupHome := strings.TrimSpace(act.Env["RUSTUP_HOME"])
		if rustupHome == "" || !dirExists(rustupHome) {
			return nil
		}
		return inst
	}
	return nil
}

// pickRustFixInstallation chooses the toolchain to activate when resolving
// multiple rustup homes: prefer the one active on PATH (matching RUSTUP_HOME
// when possible), then any installation from the RUSTUP_HOME environment.
func pickRustFixInstallation(rt *core.Runtime, detection domain.Detection) *domain.Installation {
	candidates := make([]*domain.Installation, 0, len(detection.Installations))
	for i := range detection.Installations {
		inst := &detection.Installations[i]
		if strings.TrimSpace(inst.ID) == "" || inst.Activation == nil {
			continue
		}
		if len(inst.Activation.PathDirs) == 0 && len(inst.Activation.Env) == 0 {
			continue
		}
		candidates = append(candidates, inst)
	}
	if len(candidates) == 0 {
		return nil
	}
	envHome := ""
	if rt != nil {
		envHome = strings.TrimSpace(rt.Getenv("RUSTUP_HOME"))
	}
	homeOf := func(inst *domain.Installation) string {
		if inst.Details != nil {
			if h := strings.TrimSpace(inst.Details["rustupHome"]); h != "" {
				return h
			}
		}
		if inst.Activation != nil {
			return strings.TrimSpace(inst.Activation.Env["RUSTUP_HOME"])
		}
		return ""
	}
	for _, inst := range candidates {
		if inst.Active {
			if envHome == "" || homeOf(inst) == "" || core.SamePath(homeOf(inst), envHome) {
				return inst
			}
		}
	}
	for _, inst := range candidates {
		if envHome != "" {
			if h := homeOf(inst); h != "" && core.SamePath(h, envHome) {
				return inst
			}
		}
	}
	for _, inst := range candidates {
		if inst.Active {
			return inst
		}
	}
	return candidates[0]
}

func detectedRustupHomes(rt *core.Runtime, detection domain.Detection) []string {
	seen := map[string]bool{}
	homes := make([]string, 0, 3)
	add := func(home string) {
		home = strings.TrimSpace(home)
		if home == "" {
			return
		}
		key := core.CanonicalPath(home)
		if seen[key] {
			return
		}
		seen[key] = true
		homes = append(homes, home)
	}

	for _, inst := range detection.Installations {
		if inst.Source != sourceManaged && inst.Source != sourceRustup {
			continue
		}
		if inst.Details != nil {
			add(inst.Details["rustupHome"])
		}
		if inst.Activation != nil {
			add(inst.Activation.Env["RUSTUP_HOME"])
		}
	}
	candidates := []string{
		managedRustupHome(rt),
		systemRustupHome(rt),
		filepath.Join(rt.Paths.Home, ".rustup"),
	}
	for _, home := range candidates {
		if rustupHomeLooksPresent(home) {
			add(home)
		}
	}
	sort.Strings(homes)
	return homes
}

func rustupHomeLooksPresent(home string) bool {
	if !dirExists(home) {
		return false
	}
	toolchainsRoot := filepath.Join(home, "toolchains")
	if entries, err := os.ReadDir(toolchainsRoot); err == nil {
		for _, entry := range entries {
			info, statErr := os.Stat(filepath.Join(toolchainsRoot, entry.Name()))
			if statErr == nil && info.IsDir() {
				return true
			}
		}
	}
	return fileExists(filepath.Join(home, "settings.toml"))
}
