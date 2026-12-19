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
		})
	}

	homes := detectedRustupHomes(rt, detection)
	if len(homes) > 1 {
		findings = append(findings, domain.Finding{
			ID:         "rust.multiple-rustup-homes",
			Severity:   "info",
			Provider:   providerID,
			Title:      "检测到多个 rustup 环境",
			Detail:     "检测到多个 rustup 主目录：" + strings.Join(homes, "、") + "。Lambda 托管环境与系统 rustup 环境彼此独立。",
			Suggestion: "可在 Lambda 中选择要激活的工具链；激活后会通过 RUSTUP_HOME 与 CARGO_HOME 指向对应环境。",
		})
	}
	return findings, nil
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
