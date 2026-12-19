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
		findings = append(findings, domain.Finding{
			ID:         "java.java_home.invalid",
			Severity:   "warning",
			Provider:   providerID,
			Title:      "JAVA_HOME 指向的路径无效",
			Detail:     fmt.Sprintf("环境变量 JAVA_HOME=\"%s\"，但该路径下未找到可用的 JDK（缺少 bin/java 或无法执行）。", javaHome),
			Suggestion: "请将 JAVA_HOME 设置为有效的 JDK 根目录，或在 Lambda 中重新激活已安装的 JDK。",
		})
	} else if javaHome != "" && pathJavaHome != "" && !core.SamePath(javaHome, pathJavaHome) {
		findings = append(findings, domain.Finding{
			ID:         "java.java_home.mismatch",
			Severity:   "warning",
			Provider:   providerID,
			Title:      "JAVA_HOME 与 PATH 中的 java 不一致",
			Detail:     fmt.Sprintf("JAVA_HOME 指向 %s，但 PATH 中的 java 位于 %s。", javaHome, pathJavaHome),
			Suggestion: "建议在 Lambda 中重新激活目标 JDK，或手动将 JAVA_HOME 调整为与 PATH 中的 java 一致。",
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
