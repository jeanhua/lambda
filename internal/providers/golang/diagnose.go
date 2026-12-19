package golang

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
)

// Diagnose reports provider-specific problems:
//   - GOROOT environment variable set to a directory different from the
//     GOROOT reported by the active Go binary;
//   - GOPATH/bin contains binaries but is missing from PATH.
func (p *Provider) Diagnose(ctx context.Context, rt *core.Runtime, detection domain.Detection) ([]domain.Finding, error) {
	findings := []domain.Finding{}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if rt == nil {
		return findings, nil
	}

	active := findActiveInstallation(detection)
	activeGOROOT := ""
	if active != nil {
		activeGOROOT = strings.TrimSpace(active.Details["GOROOT"])
		if activeGOROOT == "" {
			activeGOROOT = strings.TrimSpace(detection.Details["GOROOT"])
		}
		if activeGOROOT == "" {
			activeGOROOT = strings.TrimSpace(active.Path)
		}
		if activeGOROOT == "" {
			activeGOROOT = homeFromExecutable(active.Executable)
		}
	}
	if activeGOROOT == "" {
		activeGOROOT = strings.Trim(strings.TrimSpace(detection.Details["GOROOT"]), `"`)
	}
	envGOROOT := strings.Trim(strings.TrimSpace(rt.Getenv("GOROOT")), `"`)
	if envGOROOT != "" && activeGOROOT != "" && !core.SamePath(envGOROOT, activeGOROOT) {
		fix := &domain.FindingFix{
			Label:     "修正 GOROOT",
			Summary:   fmt.Sprintf("将用户环境变量 GOROOT 设置为 %s", activeGOROOT),
			Automatic: true,
			Kind:      domain.FixKindEnv,
			Risk:      "low",
			EnvSet:    map[string]string{"GOROOT": activeGOROOT},
		}
		if sel, ok := rt.Selected(providerID); ok && strings.TrimSpace(sel.ID) != "" {
			target := displayName(sel)
			fix = &domain.FindingFix{
				Label:          "重新激活 " + target,
				Summary:        fmt.Sprintf("重新应用 Lambda 中已选中的 %s 环境配置", target),
				Automatic:      true,
				Kind:           domain.FixKindActivate,
				Risk:           "low",
				Provider:       providerID,
				InstallationID: sel.ID,
			}
		}
		findings = append(findings, domain.Finding{
			ID:       "go.goroot-mismatch",
			Severity: "warning",
			Provider: providerID,
			Title:    "GOROOT 环境变量与当前 Go 不一致",
			Detail: fmt.Sprintf(
				"环境变量 GOROOT=%s，但当前生效的 Go 使用的 GOROOT 为 %s。这可能导致 go 命令、工具链或 IDE 定位到错误的目录。",
				envGOROOT, activeGOROOT,
			),
			Suggestion: "移除或修正 GOROOT 环境变量，使其与当前 Go 安装目录一致；也可以在 Lambda 中重新激活目标版本以更新环境。",
			Fix:        fix,
		})
	}

	gopath := ""
	if active != nil {
		gopath = strings.Trim(strings.TrimSpace(active.Details["GOPATH"]), `"`)
	}
	if gopath == "" {
		gopath = strings.Trim(strings.TrimSpace(detection.Details["GOPATH"]), `"`)
	}
	if gopath == "" {
		gopath = strings.Trim(strings.TrimSpace(rt.Getenv("GOPATH")), `"`)
	}
	gopath = firstPathEntry(gopath)
	if gopath == "" && strings.TrimSpace(rt.Paths.Home) != "" {
		gopath = filepath.Join(rt.Paths.Home, "go")
	}
	if gopath != "" {
		binDir := filepath.Join(gopath, binDirName)
		if dirHasFiles(binDir) && !pathContainsDir(pathEnvValue(rt), binDir) {
			findings = append(findings, domain.Finding{
				ID:       "go.gopath-bin-not-in-path",
				Severity: "warning",
				Provider: providerID,
				Title:    "GOPATH/bin 未加入 PATH",
				Detail: fmt.Sprintf(
					"%s 中存在已安装的工具，但该目录不在 PATH 环境变量中，终端里无法直接运行这些命令。",
					binDir,
				),
				Suggestion: fmt.Sprintf("将 %s 加入 PATH 环境变量，或重新打开终端使配置生效。", binDir),
				Fix: &domain.FindingFix{
					Label:     "加入 PATH",
					Summary:   fmt.Sprintf("将 %s 加入用户 PATH 环境变量", binDir),
					Automatic: true,
					Kind:      domain.FixKindEnv,
					Risk:      "low",
					PathAdd:   []string{binDir},
				},
			})
		}
	}
	return findings, nil
}

func findActiveInstallation(detection domain.Detection) *domain.Installation {
	for i := range detection.Installations {
		if detection.Installations[i].Active {
			return &detection.Installations[i]
		}
	}
	if detection.ActiveID != "" {
		for i := range detection.Installations {
			if detection.Installations[i].ID == detection.ActiveID {
				return &detection.Installations[i]
			}
		}
	}
	return nil
}

func displayName(inst domain.Installation) string {
	name := strings.TrimSpace(inst.Name)
	if name == "" {
		name = "Go"
	}
	if v := strings.TrimSpace(inst.Version); v != "" {
		return name + " " + v
	}
	return name
}

func dirHasFiles(dir string) bool {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		return true
	}
	return false
}

func pathEnvValue(rt *core.Runtime) string {
	overrides := rt.Overrides()
	for _, key := range []string{"PATH", "Path"} {
		if v, ok := overrides[key]; ok {
			return v
		}
	}
	for k, v := range overrides {
		if strings.EqualFold(k, "PATH") {
			return v
		}
	}
	if v := rt.Getenv("PATH"); v != "" {
		return v
	}
	return rt.Getenv("Path")
}

func pathContainsDir(pathValue, dir string) bool {
	target := strings.TrimSpace(dir)
	if target == "" {
		return false
	}
	for _, entry := range filepath.SplitList(pathValue) {
		entry = strings.Trim(strings.TrimSpace(entry), `"`)
		if entry == "" {
			continue
		}
		if core.SamePath(entry, target) {
			return true
		}
	}
	return false
}
