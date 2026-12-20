package uv

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
)

// Diagnose reports uv environment problems based on a detection snapshot.
func (p *Provider) Diagnose(ctx context.Context, rt *core.Runtime, detection domain.Detection) ([]domain.Finding, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	findings := make([]domain.Finding, 0, 3)

	if !detection.Found && len(detection.Installations) == 0 {
		findings = append(findings, domain.Finding{
			ID:         "uv.not_found",
			Severity:   "info",
			Provider:   providerID,
			Title:      "未检测到 uv",
			Detail:     "未在 Lambda 受管目录、PATH、UV_INSTALL_DIR、手动检测目录或常见安装位置找到可用的 uv。",
			Suggestion: "可以在 Lambda 中安装 uv，或将已有 uv 所在目录添加到 uv 的手动检测目录后重新扫描。",
		})
	}

	installDir := ""
	if detection.Details != nil {
		installDir = strings.TrimSpace(detection.Details["uvInstallDir"])
	}
	if installDir == "" && rt != nil {
		installDir = strings.TrimSpace(rt.Getenv("UV_INSTALL_DIR"))
	}
	if installDir != "" {
		valid := false
		var known bool
		if detection.Details != nil {
			if v, ok := detection.Details["uvInstallDirValid"]; ok {
				valid = strings.EqualFold(strings.TrimSpace(v), "true")
				known = true
			}
		}
		if !known {
			valid = uvInstallDirAppearsValid(rt, detection, installDir)
		}
		if !valid {
			findings = append(findings, domain.Finding{
				ID:         "uv.install-dir.invalid",
				Severity:   "warning",
				Provider:   providerID,
				Title:      "UV_INSTALL_DIR 指向的目录无效",
				Detail:     fmt.Sprintf("环境变量 UV_INSTALL_DIR=\"%s\"，但该目录下未找到可用的 uv 可执行文件。", installDir),
				Suggestion: "请移除或修正 UV_INSTALL_DIR，或在 Lambda 中重新激活已安装的 uv。",
			})
		}
	}

	if rt != nil {
		var active *domain.Installation
		for i := range detection.Installations {
			if detection.Installations[i].Active {
				active = &detection.Installations[i]
				break
			}
		}
		if selected, ok := rt.Selected(providerID); ok && strings.TrimSpace(selected.Path) != "" && active != nil {
			selectedManaged := selected.Managed || (strings.TrimSpace(rt.Paths.ManagedDir) != "" && core.IsWithin(rt.Paths.ManagedDir, selected.Path))
			if selectedManaged && !sameUVInstallation(active, &selected) && !runtimePathLeadsWithInstallation(rt, selected) {
				findings = append(findings, domain.Finding{
					ID:         "uv.path-mismatch",
					Severity:   "info",
					Provider:   providerID,
					Title:      "PATH 中的 uv 与 Lambda 选中的托管版本不一致",
					Detail:     fmt.Sprintf("PATH 当前解析到 %s（%s），但 Lambda 选中的托管版本为 %s（%s）。", activeVersionLabel(active), active.Path, displayVersion(selected.Version), selected.Path),
					Suggestion: "重新激活选中的版本，确保其可执行文件目录位于 PATH 最前面。",
					Fix: &domain.FindingFix{
						Label:          "重新激活托管版本",
						Summary:        fmt.Sprintf("重新应用 Lambda 选中的 %s %s（%s）到用户环境", providerName, selected.Version, selected.Path),
						Automatic:      true,
						Kind:           domain.FixKindActivate,
						Risk:           "low",
						Provider:       providerID,
						InstallationID: selected.ID,
					},
				})
			}
		}
	}
	return findings, nil
}

func activeVersionLabel(inst *domain.Installation) string {
	return fmt.Sprintf("uv %s", displayVersion(inst.Version))
}

func uvInstallDirAppearsValid(rt *core.Runtime, detection domain.Detection, dir string) bool {
	clean := cleanAbs(dir)
	for _, inst := range detection.Installations {
		if strings.TrimSpace(inst.Path) != "" && core.SamePath(inst.Path, clean) {
			return true
		}
	}
	goos := "windows"
	if rt != nil {
		goos = effectiveGOOS(rt)
	}
	if isRegularFile(clean) && isUVExeName(filepath.Base(clean)) {
		return true
	}
	return findUVExecutable(clean, goos) != ""
}

func sameUVInstallation(a, b *domain.Installation) bool {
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
