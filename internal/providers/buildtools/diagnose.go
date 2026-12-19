package buildtools

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
)

var _ core.Diagnoser = (*Provider)(nil)

// Diagnose reports missing JDKs for Maven/Gradle and PATH vs. selection
// mismatches for managed installations.
func (p *Provider) Diagnose(ctx context.Context, rt *core.Runtime, detection domain.Detection) ([]domain.Finding, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	findings := make([]domain.Finding, 0, 3)
	if len(detection.Installations) == 0 {
		return findings, nil
	}

	var active *domain.Installation
	for i := range detection.Installations {
		if detection.Installations[i].Active {
			active = &detection.Installations[i]
			break
		}
	}

	if p.spec.requiresJava && !jdkAvailable(rt) {
		findings = append(findings, domain.Finding{
			ID:         p.spec.id + ".jdk-missing",
			Severity:   "warning",
			Provider:   p.spec.id,
			Title:      fmt.Sprintf("%s 缺少可用的 JDK", p.spec.name),
			Detail:     fmt.Sprintf("已检测到 %s，但未找到 JAVA_HOME、PATH 中的 java 或 Lambda 选中的 JDK；%s 可能无法启动。", p.spec.name, p.spec.command),
			Suggestion: "请先通过 Java 工具链安装并激活一个 JDK，或在用户环境中设置有效的 JAVA_HOME。",
		})
	}

	if rt != nil {
		if selected, ok := rt.Selected(p.spec.id); ok && strings.TrimSpace(selected.Path) != "" {
			selectedManaged := selected.Managed || (strings.TrimSpace(rt.Paths.ManagedDir) != "" && core.IsWithin(rt.Paths.ManagedDir, selected.Path))
			if selectedManaged && active != nil && !sameToolInstallation(active, &selected) && !runtimePathLeadsWithInstallation(rt, selected) {
				findings = append(findings, domain.Finding{
					ID:         p.spec.id + ".path-mismatch",
					Severity:   "info",
					Provider:   p.spec.id,
					Title:      fmt.Sprintf("PATH 中的 %s 与 Lambda 选中的托管版本不一致", p.spec.name),
					Detail:     fmt.Sprintf("PATH 当前解析到 %s v%s（%s），但 Lambda 选中的托管版本为 v%s（%s）。", p.spec.name, active.Version, active.Path, selected.Version, selected.Path),
					Suggestion: "重新激活选中的版本，确保其可执行文件目录位于 PATH 最前面。",
					Fix: &domain.FindingFix{
						Label:          "重新激活托管版本",
						Summary:        fmt.Sprintf("重新应用 Lambda 选中的 %s %s（%s）到用户环境", p.spec.name, selected.Version, selected.Path),
						Automatic:      true,
						Kind:           domain.FixKindActivate,
						Risk:           "low",
						Provider:       p.spec.id,
						InstallationID: selected.ID,
					},
				})
			}
		}
	}
	return findings, nil
}

func jdkAvailable(rt *core.Runtime) bool {
	if rt == nil {
		return false
	}
	if strings.TrimSpace(rt.Getenv("JAVA_HOME")) != "" {
		return true
	}
	if _, ok := rt.Selected(domain.ProviderJava); ok {
		return true
	}
	return lookPathCommand(rt, "java") != ""
}

func sameToolInstallation(a, b *domain.Installation) bool {
	if a == nil || b == nil {
		return false
	}
	if a.ID != "" && b.ID != "" && a.ID == b.ID {
		return true
	}
	if a.Path != "" && b.Path != "" && core.SamePath(a.Path, b.Path) {
		return true
	}
	if a.Executable != "" && b.Executable != "" && core.SamePath(a.Executable, b.Executable) {
		return true
	}
	return false
}

// runtimePathLeadsWithInstallation reports whether Lambda's in-process PATH
// overlay already starts with the installation's activation directories.
func runtimePathLeadsWithInstallation(rt *core.Runtime, inst domain.Installation) bool {
	if rt == nil {
		return false
	}
	pathValue := ""
	for k, v := range rt.Overrides() {
		if strings.EqualFold(k, "PATH") {
			pathValue = v
			break
		}
	}
	if strings.TrimSpace(pathValue) == "" {
		return false
	}
	var dirs []string
	if inst.Activation != nil {
		dirs = inst.Activation.PathDirs
	}
	if len(dirs) == 0 {
		if strings.TrimSpace(inst.Executable) != "" {
			dirs = []string{filepath.Dir(inst.Executable)}
		} else if strings.TrimSpace(inst.Path) != "" {
			dirs = []string{inst.Path}
		}
	}
	if len(dirs) == 0 {
		return false
	}
	for _, entry := range filepath.SplitList(pathValue) {
		entry = strings.Trim(strings.TrimSpace(entry), `"`)
		if entry == "" {
			continue
		}
		for _, dir := range dirs {
			if strings.TrimSpace(dir) != "" && core.SamePath(entry, dir) {
				return true
			}
		}
		return false
	}
	return false
}
