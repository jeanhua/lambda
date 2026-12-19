package java

import (
	"context"
	"fmt"
	"strings"

	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
)

// Diagnose reports JAVA_HOME problems and missing JDKs based on a detection
// snapshot.
func (p *Provider) Diagnose(ctx context.Context, rt *core.Runtime, detection domain.Detection) ([]domain.Finding, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	javaHome := ""
	if detection.Details != nil {
		if v, ok := detection.Details["javaHome"]; ok {
			javaHome = strings.TrimSpace(v)
		} else {
			javaHome = strings.TrimSpace(rt.Getenv("JAVA_HOME"))
		}
	} else {
		javaHome = strings.TrimSpace(rt.Getenv("JAVA_HOME"))
	}

	javaHomeValid := false
	if javaHome != "" {
		known := false
		if detection.Details != nil {
			if v, ok := detection.Details["javaHomeValid"]; ok {
				javaHomeValid = strings.EqualFold(strings.TrimSpace(v), "true")
				known = true
			}
		}
		if !known {
			javaHomeValid = javaHomeAppearsValid(detection, javaHome)
		}
	}

	pathJavaHome := ""
	if detection.Details != nil {
		if v, ok := detection.Details["pathJavaHome"]; ok {
			pathJavaHome = strings.TrimSpace(v)
		} else if v := strings.TrimSpace(detection.Details["pathJava"]); v != "" {
			pathJavaHome = homeFromJavaExecutable(v)
		}
	}
	if pathJavaHome == "" {
		for _, inst := range detection.Installations {
			if inst.Active && strings.TrimSpace(inst.Path) != "" {
				pathJavaHome = inst.Path
				break
			}
		}
	}
	if pathJavaHome == "" && (detection.Details == nil || detection.Details["pathJava"] == "") {
		if p := lookPathTool(rt, "java"); p != "" {
			pathJavaHome = homeFromJavaExecutable(p)
		}
	}

	findings := make([]domain.Finding, 0, 3)
	if javaHome != "" && !javaHomeValid {
		var fix *domain.FindingFix
		if !javaEnvManagedBySelection(rt, "JAVA_HOME") {
			if pathJavaHome != "" {
				fix = &domain.FindingFix{
					Label:     "修正 JAVA_HOME",
					Summary:   fmt.Sprintf("将用户环境变量 JAVA_HOME 设置为 %s", pathJavaHome),
					Automatic: true,
					Kind:      domain.FixKindEnv,
					Risk:      "low",
					EnvSet:    map[string]string{"JAVA_HOME": pathJavaHome},
				}
			} else {
				fix = &domain.FindingFix{
					Label:     "移除无效的 JAVA_HOME",
					Summary:   fmt.Sprintf("从当前用户环境变量中移除无效的 JAVA_HOME（%q）", javaHome),
					Automatic: true,
					Kind:      domain.FixKindEnv,
					Risk:      "medium",
					EnvUnset:  []string{"JAVA_HOME"},
				}
			}
		}
		findings = append(findings, domain.Finding{
			ID:         "java.java_home.invalid",
			Severity:   "warning",
			Provider:   providerID,
			Title:      "JAVA_HOME 指向的路径无效",
			Detail:     fmt.Sprintf("环境变量 JAVA_HOME=\"%s\"，但该路径下未找到可用的 JDK（缺少 bin/java 或无法执行）。", javaHome),
			Suggestion: "请将 JAVA_HOME 设置为有效的 JDK 根目录，或在 Lambda 中重新激活已安装的 JDK。",
			Fix:        fix,
		})
	} else if javaHome != "" && pathJavaHome != "" && !core.SamePath(javaHome, pathJavaHome) {
		var fix *domain.FindingFix
		if rt != nil {
			if sel, ok := rt.Selected(providerID); ok && strings.TrimSpace(sel.ID) != "" {
				target := strings.TrimSpace(sel.Name)
				if target == "" {
					target = "JDK " + strings.TrimSpace(sel.Version)
				}
				fix = &domain.FindingFix{
					Label:          "重新激活 " + target,
					Summary:        fmt.Sprintf("重新应用 Lambda 中已选中的 %s 环境配置，使 JAVA_HOME 与 PATH 一致", target),
					Automatic:      true,
					Kind:           domain.FixKindActivate,
					Risk:           "low",
					Provider:       providerID,
					InstallationID: sel.ID,
				}
			}
		}
		if fix == nil {
			fix = &domain.FindingFix{
				Label:     "同步 JAVA_HOME",
				Summary:   fmt.Sprintf("将用户环境变量 JAVA_HOME 设置为 PATH 中的 JDK：%s", pathJavaHome),
				Automatic: true,
				Kind:      domain.FixKindEnv,
				Risk:      "low",
				EnvSet:    map[string]string{"JAVA_HOME": pathJavaHome},
			}
		}
		findings = append(findings, domain.Finding{
			ID:         "java.java_home.mismatch",
			Severity:   "warning",
			Provider:   providerID,
			Title:      "JAVA_HOME 与 PATH 中的 java 不一致",
			Detail:     fmt.Sprintf("JAVA_HOME 指向 %s，但 PATH 中的 java 位于 %s。", javaHome, pathJavaHome),
			Suggestion: "建议在 Lambda 中重新激活目标 JDK，或手动将 JAVA_HOME 调整为与 PATH 中的 java 一致。",
			Fix:        fix,
		})
	}
	if !detection.Found && len(detection.Installations) == 0 {
		findings = append(findings, domain.Finding{
			ID:         "java.no_jdk",
			Severity:   "info",
			Provider:   providerID,
			Title:      "未检测到 JDK",
			Detail:     "未在 Lambda 受管目录、PATH、JAVA_HOME 或常见安装位置找到可用的 JDK。",
			Suggestion: "可以在 Lambda 中安装 Eclipse Temurin LTS（如 JDK 21），或安装系统 JDK 后重新检测。",
		})
	}
	return findings, nil
}

func javaHomeAppearsValid(detection domain.Detection, javaHome string) bool {
	for _, inst := range detection.Installations {
		if strings.TrimSpace(inst.Path) != "" && core.SamePath(inst.Path, javaHome) && strings.TrimSpace(inst.Version) != "" {
			return true
		}
	}
	return jdkHomeLooksValid(javaHome)
}

func javaEnvManagedBySelection(rt *core.Runtime, key string) bool {
	if rt == nil {
		return false
	}
	sel, ok := rt.Selected(providerID)
	return ok && sel.Activation != nil && strings.TrimSpace(sel.Activation.Env[key]) != ""
}
