package flutter

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
)

// Diagnose reports Flutter environment problems based on a detection
// snapshot.
func (p *Provider) Diagnose(ctx context.Context, rt *core.Runtime, detection domain.Detection) ([]domain.Finding, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	goos := effectiveGOOS(rt)
	flutterRoot := ""
	if detection.Details != nil {
		if v, ok := detection.Details["flutterRoot"]; ok {
			flutterRoot = strings.TrimSpace(v)
		} else if rt != nil {
			flutterRoot = strings.TrimSpace(rt.Getenv("FLUTTER_ROOT"))
		}
	} else if rt != nil {
		flutterRoot = strings.TrimSpace(rt.Getenv("FLUTTER_ROOT"))
	}
	flutterRootValid := false
	if flutterRoot != "" {
		known := false
		if detection.Details != nil {
			if v, ok := detection.Details["flutterRootValid"]; ok {
				flutterRootValid = strings.EqualFold(strings.TrimSpace(v), "true")
				known = true
			}
		}
		if !known {
			flutterRootValid = flutterRootAppearsValid(detection, flutterRoot, goos)
		}
	}

	pathRoot := ""
	if detection.Details != nil {
		pathRoot = strings.TrimSpace(detection.Details["pathFlutterRoot"])
		if pathRoot == "" {
			if exe := strings.TrimSpace(detection.Details["pathFlutter"]); exe != "" {
				pathRoot = rootFromFlutterExecutable(exe)
			}
		}
	}
	if pathRoot == "" {
		for _, inst := range detection.Installations {
			if inst.Active && strings.TrimSpace(inst.Path) != "" {
				pathRoot = inst.Path
				break
			}
		}
	}

	findings := make([]domain.Finding, 0, 4)
	if flutterRoot != "" && !flutterRootValid {
		findings = append(findings, domain.Finding{
			ID:         "flutter.flutter-root-invalid",
			Severity:   "warning",
			Provider:   providerID,
			Title:      "FLUTTER_ROOT 指向的路径无效",
			Detail:     fmt.Sprintf("环境变量 FLUTTER_ROOT=\"%s\"，但该路径下未找到可用的 Flutter SDK（缺少 bin/flutter 可执行文件）。", flutterRoot),
			Suggestion: "请移除或修正 FLUTTER_ROOT，或在 Lambda 中重新激活已安装的 Flutter SDK。",
		})
	} else if flutterRoot != "" && pathRoot != "" && !core.SamePath(flutterRoot, pathRoot) {
		findings = append(findings, domain.Finding{
			ID:         "flutter.flutter-root-mismatch",
			Severity:   "warning",
			Provider:   providerID,
			Title:      "FLUTTER_ROOT 与 PATH 中的 Flutter 不一致",
			Detail:     fmt.Sprintf("FLUTTER_ROOT 指向 %s，但 PATH 中的 Flutter 位于 %s。", flutterRoot, pathRoot),
			Suggestion: "建议移除 FLUTTER_ROOT，或将其调整为与 PATH 中的 Flutter SDK 一致，避免 IDE 与命令行使用不同的 SDK。",
		})
	}

	if !detection.Found && len(detection.Installations) == 0 {
		findings = append(findings, domain.Finding{
			ID:         "flutter.not-found",
			Severity:   "info",
			Provider:   providerID,
			Title:      "未检测到 Flutter",
			Detail:     "未在 Lambda 受管目录、PATH、FLUTTER_ROOT、手动检测目录或常见安装位置找到可用的 Flutter SDK。",
			Suggestion: "可以在 Lambda 中安装 Flutter，或将已有 Flutter SDK 所在目录添加到 Flutter 的手动检测目录后重新扫描。",
		})
	} else if detection.Found {
		hasDart := false
		for _, tool := range detection.Tools {
			if tool.ID == "dart" && strings.TrimSpace(tool.Path) != "" {
				hasDart = true
				break
			}
		}
		if !hasDart {
			detail := "已检测到 Flutter SDK，但未在活动安装或 PATH 中找到 dart 可执行文件。"
			for _, inst := range detection.Installations {
				if inst.Active {
					detail = fmt.Sprintf("已检测到 Flutter SDK（%s），但未找到内置 Dart SDK（bin/cache/dart-sdk）或 PATH 中的 dart。", inst.Path)
					break
				}
			}
			findings = append(findings, domain.Finding{
				ID:         "flutter.dart-missing",
				Severity:   "warning",
				Provider:   providerID,
				Title:      "未检测到 Dart SDK",
				Detail:     detail,
				Suggestion: "请重新安装该 Flutter SDK，或在 Flutter SDK 目录中运行 flutter doctor / flutter precache 检查内置 Dart SDK 是否完整。",
			})
		}
	}

	if rt != nil {
		if selected, ok := rt.Selected(providerID); ok && strings.TrimSpace(selected.Path) != "" {
			selectedManaged := selected.Managed || core.IsWithin(rt.Paths.ManagedDir, selected.Path)
			var active *domain.Installation
			for i := range detection.Installations {
				if detection.Installations[i].Active {
					active = &detection.Installations[i]
					break
				}
			}
			if selectedManaged && (active == nil || !sameFlutterInstallation(active, &selected)) && !runtimePathLeadsWithFlutter(rt, selected) {
				activeVersion := unknownVersion
				activePath := ""
				if active != nil {
					activeVersion = active.Version
					activePath = active.Path
				}
				findings = append(findings, domain.Finding{
					ID:         "flutter.path-mismatch",
					Severity:   "info",
					Provider:   providerID,
					Title:      "PATH 中的 Flutter 与 Lambda 选中的托管版本不一致",
					Detail:     fmt.Sprintf("PATH 当前解析到 Flutter %s（%s），但 Lambda 选中的托管版本为 Flutter %s（%s）。", activeVersion, activePath, selected.Version, selected.Path),
					Suggestion: "重新激活选中的版本，确保其 bin 目录位于 PATH 最前面。",
					Fix: &domain.FindingFix{
						Label:          "重新激活托管版本",
						Summary:        fmt.Sprintf("重新应用 Lambda 选中的 Flutter %s（%s）到用户 PATH", selected.Version, selected.Path),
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

func flutterRootAppearsValid(detection domain.Detection, flutterRoot, goos string) bool {
	for _, inst := range detection.Installations {
		if strings.TrimSpace(inst.Path) != "" && core.SamePath(inst.Path, flutterRoot) {
			return true
		}
	}
	root := resolveCanonicalPath(flutterRoot)
	if isFlutterRoot(root, goos) {
		return true
	}
	if strings.EqualFold(filepath.Base(root), "bin") && isFlutterRoot(filepath.Dir(root), goos) {
		return true
	}
	return false
}

func sameFlutterInstallation(a *domain.Installation, b *domain.Installation) bool {
	if a == nil || b == nil {
		return false
	}
	if a.ID != "" && b.ID != "" && a.ID == b.ID {
		return true
	}
	if a.Path != "" && b.Path != "" {
		return core.SamePath(a.Path, b.Path)
	}
	return false
}

func runtimePathLeadsWithFlutter(rt *core.Runtime, inst domain.Installation) bool {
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
	bin := flutterBinDir(inst.Path)
	if strings.TrimSpace(inst.Path) == "" && strings.TrimSpace(inst.Executable) != "" {
		bin = filepath.Dir(inst.Executable)
	}
	if strings.TrimSpace(bin) == "" {
		return false
	}
	for _, entry := range filepath.SplitList(pathValue) {
		entry = strings.Trim(strings.TrimSpace(entry), `"`)
		if entry == "" {
			continue
		}
		return core.SamePath(entry, bin)
	}
	return false
}
