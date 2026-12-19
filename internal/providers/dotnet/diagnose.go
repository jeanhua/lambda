package dotnet

import (
	"context"
	"fmt"
	"strings"

	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
)

// Diagnose reports DOTNET_ROOT problems, runtime-only installations and
// missing SDKs based on a detection snapshot.
func (p *Provider) Diagnose(ctx context.Context, rt *core.Runtime, detection domain.Detection) ([]domain.Finding, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	dotnetRoot := ""
	if detection.Details != nil {
		if v, ok := detection.Details["dotnetRoot"]; ok {
			dotnetRoot = strings.TrimSpace(v)
		} else if rt != nil {
			dotnetRoot = strings.TrimSpace(rt.Getenv("DOTNET_ROOT"))
		}
	} else if rt != nil {
		dotnetRoot = strings.TrimSpace(rt.Getenv("DOTNET_ROOT"))
	}

	rootValid := false
	if dotnetRoot != "" {
		known := false
		if detection.Details != nil {
			if v, ok := detection.Details["dotnetRootValid"]; ok {
				rootValid = strings.EqualFold(strings.TrimSpace(v), "true")
				known = true
			}
		}
		if !known {
			rootValid = dotnetRootAppearsValid(detection, dotnetRoot)
		}
	}

	pathRoot := ""
	if detection.Details != nil {
		pathRoot = strings.TrimSpace(detection.Details["pathDotnetRoot"])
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
	if dotnetRoot != "" && !rootValid {
		findings = append(findings, domain.Finding{
			ID:         "dotnet.dotnet_root.invalid",
			Severity:   "warning",
			Provider:   providerID,
			Title:      "DOTNET_ROOT 指向的路径无效",
			Detail:     fmt.Sprintf("环境变量 DOTNET_ROOT=\"%s\"，但该路径下未找到可用的 dotnet 可执行文件。", dotnetRoot),
			Suggestion: "请将 DOTNET_ROOT 设置为有效的 .NET 根目录，在 Lambda 中重新激活已安装的 .NET SDK，或移除该环境变量。",
		})
	} else if dotnetRoot != "" && pathRoot != "" && !core.SamePath(dotnetRoot, pathRoot) {
		findings = append(findings, domain.Finding{
			ID:         "dotnet.dotnet_root.mismatch",
			Severity:   "warning",
			Provider:   providerID,
			Title:      "DOTNET_ROOT 与 PATH 中的 dotnet 不一致",
			Detail:     fmt.Sprintf("DOTNET_ROOT 指向 %s，但 PATH 中的 dotnet 位于 %s。", dotnetRoot, pathRoot),
			Suggestion: "建议在 Lambda 中重新激活目标 .NET SDK，或将 DOTNET_ROOT 调整为与 PATH 中的 dotnet 一致。",
		})
	}

	if !detection.Found && len(detection.Installations) == 0 {
		findings = append(findings, domain.Finding{
			ID:         "dotnet.not_found",
			Severity:   "info",
			Provider:   providerID,
			Title:      "未检测到 .NET",
			Detail:     "未在 Lambda 受管目录、PATH、DOTNET_ROOT、手动检测目录或常见安装位置找到可用的 .NET SDK/运行时。",
			Suggestion: "可以在 Lambda 中安装 .NET SDK，或将已有 .NET 所在目录添加到 .NET 的手动检测目录后重新扫描。",
		})
	} else if detection.Found {
		hasSDK := false
		for _, inst := range detection.Installations {
			runtimeOnly := inst.Details != nil && strings.EqualFold(strings.TrimSpace(inst.Details["runtimeOnly"]), "true")
			if !runtimeOnly {
				hasSDK = true
				break
			}
		}
		if !hasSDK {
			findings = append(findings, domain.Finding{
				ID:         "dotnet.runtime_only",
				Severity:   "warning",
				Provider:   providerID,
				Title:      "仅检测到 .NET 运行时，未安装 .NET SDK",
				Detail:     "当前仅找到 .NET 运行时（dotnet --list-runtimes），无法执行 dotnet build、dotnet test 等需要 SDK 的命令。",
				Suggestion: "可以在 Lambda 中安装 .NET SDK，或安装系统 .NET SDK 后重新检测。",
			})
		}
	}
	return findings, nil
}

func dotnetRootAppearsValid(detection domain.Detection, dotnetRoot string) bool {
	for _, inst := range detection.Installations {
		if strings.TrimSpace(inst.Path) != "" && core.SamePath(inst.Path, dotnetRoot) {
			return true
		}
	}
	return findDotnetExecutable(resolveCanonicalPath(dotnetRoot), effectiveGOOS(nil)) != ""
}
