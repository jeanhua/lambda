package python

import (
	"context"
	"fmt"
	"strings"

	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
)

// Diagnose reports Python environment problems based on a detection
// snapshot.
func (p *Provider) Diagnose(ctx context.Context, rt *core.Runtime, detection domain.Detection) ([]domain.Finding, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	pythonHome := ""
	if detection.Details != nil {
		if v, ok := detection.Details["pythonHome"]; ok {
			pythonHome = strings.TrimSpace(v)
		} else if rt != nil {
			pythonHome = strings.TrimSpace(rt.Getenv("PYTHONHOME"))
		}
	} else if rt != nil {
		pythonHome = strings.TrimSpace(rt.Getenv("PYTHONHOME"))
	}

	pythonHomeValid := false
	if pythonHome != "" {
		known := false
		if detection.Details != nil {
			if v, ok := detection.Details["pythonHomeValid"]; ok {
				pythonHomeValid = strings.EqualFold(strings.TrimSpace(v), "true")
				known = true
			}
		}
		if !known {
			pythonHomeValid = pythonHomeAppearsValid(detection, pythonHome)
		}
	}

	pathRoot := ""
	if detection.Details != nil {
		pathRoot = strings.TrimSpace(detection.Details["pathPythonRoot"])
		if pathRoot == "" {
			if exe := strings.TrimSpace(detection.Details["pathPython"]); exe != "" {
				pathRoot = rootFromPythonExecutable(exe, effectiveGOOS(rt))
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

	findings := make([]domain.Finding, 0, 3)
	if pythonHome != "" && !pythonHomeValid {
		findings = append(findings, domain.Finding{
			ID:         "python.pythonhome.invalid",
			Severity:   "warning",
			Provider:   providerID,
			Title:      "PYTHONHOME 指向的路径无效",
			Detail:     fmt.Sprintf("环境变量 PYTHONHOME=\"%s\"，但该路径下未找到可用的 Python（缺少 python 可执行文件）。", pythonHome),
			Suggestion: "请移除或修正 PYTHONHOME，或在 Lambda 中重新激活已安装的 Python。",
		})
	} else if pythonHome != "" && pathRoot != "" && !core.SamePath(pythonHome, pathRoot) {
		findings = append(findings, domain.Finding{
			ID:         "python.pythonhome.mismatch",
			Severity:   "warning",
			Provider:   providerID,
			Title:      "PYTHONHOME 与 PATH 中的 Python 不一致",
			Detail:     fmt.Sprintf("PYTHONHOME 指向 %s，但 PATH 中的 Python 位于 %s。", pythonHome, pathRoot),
			Suggestion: "建议移除 PYTHONHOME，或将其调整为与 PATH 中的 Python 一致，避免解释器找不到标准库。",
		})
	}

	if !detection.Found && len(detection.Installations) == 0 {
		findings = append(findings, domain.Finding{
			ID:         "python.not_found",
			Severity:   "info",
			Provider:   providerID,
			Title:      "未检测到 Python",
			Detail:     "未在 Lambda 受管目录、PATH、PYTHONHOME、手动检测目录或常见安装位置找到可用的 Python。",
			Suggestion: "可以在 Lambda 中安装 Python，或将已有 Python 所在目录添加到 Python 的手动检测目录后重新扫描。",
		})
	} else if detection.Found {
		hasPip := false
		for _, tool := range detection.Tools {
			if tool.ID == "pip" {
				hasPip = true
				break
			}
		}
		if !hasPip {
			findings = append(findings, domain.Finding{
				ID:         "python.pip.missing",
				Severity:   "warning",
				Provider:   providerID,
				Title:      "未检测到 pip",
				Detail:     "已检测到 Python，但未在活动安装或 PATH 中找到 pip/pip3。",
				Suggestion: "可在对应 Python 中执行 python -m ensurepip --upgrade 安装 pip，或改用自带 pip 的发行包。",
			})
		}
	}
	return findings, nil
}

func pythonHomeAppearsValid(detection domain.Detection, pythonHome string) bool {
	for _, inst := range detection.Installations {
		if strings.TrimSpace(inst.Path) != "" && core.SamePath(inst.Path, pythonHome) {
			return true
		}
	}
	if exe := findPythonExecutable(pythonHome, runtimeGOOS()); exe != "" {
		return true
	}
	return false
}

func runtimeGOOS() string {
	return effectiveGOOS(nil)
}
