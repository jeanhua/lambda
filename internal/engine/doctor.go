package engine

import (
	"context"
	"fmt"
	"os"
	"sort"
	"strings"

	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
)

// Doctor checks host health: provider detection issues, environment
// consistency between Lambda's selections and the active PATH, provider
// specific diagnostics and workspace root availability.
func (e *Engine) Doctor(ctx context.Context) (domain.DoctorReport, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return domain.DoctorReport{}, err
	}
	scan := e.Scan(ctx)
	state := e.Store.Snapshot()
	findings := []domain.Finding{}
	add := func(f domain.Finding) {
		if f.Severity == "" {
			f.Severity = "info"
		}
		findings = append(findings, f)
	}

	detByID := map[string]domain.Detection{}
	for _, det := range scan.Providers {
		detByID[det.Provider] = det
		if det.Error != "" {
			add(domain.Finding{
				ID:         "detect-" + det.Provider,
				Severity:   "error",
				Provider:   det.Provider,
				Title:      "工具链检测失败",
				Detail:     det.Error,
				Suggestion: "确认该工具链可正常执行，或检查权限/网络后重新检测。",
			})
			continue
		}
		for i, issue := range det.Issues {
			add(domain.Finding{
				ID:         fmt.Sprintf("issue-%s-%d", det.Provider, i),
				Severity:   "warning",
				Provider:   det.Provider,
				Title:      "检测提示",
				Detail:     issue,
				Suggestion: "查看对应工具链详情，并在需要时重新激活或整理环境。",
			})
		}
	}

	for _, p := range e.Registry.Providers() {
		diag, ok := p.(core.Diagnoser)
		if !ok {
			continue
		}
		pid := p.Info().ID
		det := detByID[pid]
		fs, err := diag.Diagnose(ctx, e.Runtime, det)
		if err != nil {
			add(domain.Finding{
				ID:         "doctor-error-" + pid,
				Severity:   "warning",
				Provider:   pid,
				Title:      "附加诊断执行失败",
				Detail:     err.Error(),
				Suggestion: "可忽略；如反复出现请反馈问题。",
			})
			continue
		}
		for i, f := range fs {
			if f.ID == "" {
				f.ID = fmt.Sprintf("doctor-%s-%d", pid, i)
			}
			if f.Provider == "" {
				f.Provider = pid
			}
			add(f)
		}
	}

	for _, p := range e.Registry.Providers() {
		pid := p.Info().ID
		sel, ok := state.Selections[pid]
		if !ok || sel.ID == "" {
			continue
		}
		det := detByID[pid]
		var found, active *domain.Installation
		for i := range det.Installations {
			inst := &det.Installations[i]
			if inst.ID == sel.ID {
				found = inst
			}
			if inst.Active {
				active = inst
			}
		}
		if found == nil {
			detail := fmt.Sprintf("激活记录: %s（%s）", displayInstallation(sel), sel.Path)
			if det.Error != "" {
				detail += "；检测错误: " + det.Error
			}
			add(domain.Finding{
				ID:         "selection-missing-" + pid,
				Severity:   "warning",
				Provider:   pid,
				Title:      "已激活的安装未检测到",
				Detail:     detail,
				Suggestion: "重新扫描；如果安装已被移动或删除，请激活其他安装或取消激活该工具链。",
				Fix: &domain.FindingFix{
					Label:     "取消激活",
					Summary:   fmt.Sprintf("移除 Lambda 中已失效的激活记录（%s）并清理对应的 PATH 与环境变量", sel.Path),
					Automatic: true,
					Kind:      domain.FixKindDeactivate,
					Risk:      "medium",
					Provider:  pid,
				},
			})
			continue
		}
		if active != nil && active.ID != sel.ID {
			add(domain.Finding{
				ID:       "selection-mismatch-" + pid,
				Severity: "info",
				Provider: pid,
				Title:    "已激活版本尚未在当前进程生效",
				Detail: fmt.Sprintf("Lambda 当前选择: %s；当前 PATH 生效: %s。",
					displayInstallation(*found), displayInstallation(*active)),
				Suggestion: "新开终端或重启应用；如果仍然不一致，请重新应用激活方案。",
				Fix: &domain.FindingFix{
					Label:          "重新应用激活",
					Summary:        fmt.Sprintf("重新应用 %s 的环境配置", displayInstallation(*found)),
					Automatic:      true,
					Kind:           domain.FixKindActivate,
					Risk:           "low",
					Provider:       pid,
					InstallationID: found.ID,
				},
			})
		} else if active == nil && sel.Source == "managed" {
			add(domain.Finding{
				ID:       "selection-not-on-path-" + pid,
				Severity: "info",
				Provider: pid,
				Title:    "已激活安装不在当前进程 PATH 中",
				Detail: fmt.Sprintf("Lambda 已选择 %s（%s），但当前进程的 PATH 尚未包含它。",
					displayInstallation(*found), found.Path),
				Suggestion: "重启终端或应用以加载更新后的用户 PATH；Unix 上可以在当前 shell source 环境文件。",
				Fix: &domain.FindingFix{
					Label:          "重新应用激活",
					Summary:        fmt.Sprintf("重新应用 %s 的环境配置", displayInstallation(*found)),
					Automatic:      true,
					Kind:           domain.FixKindActivate,
					Risk:           "low",
					Provider:       pid,
					InstallationID: found.ID,
				},
			})
		}
	}

	for i, root := range state.Settings.WorkspaceRoots {
		info, err := os.Stat(root)
		if err != nil || !info.IsDir() {
			detail := root
			if err != nil {
				detail = fmt.Sprintf("%s（%v）", root, err)
			} else {
				detail = root + "（不是目录）"
			}
			add(domain.Finding{
				ID:         fmt.Sprintf("workspace-%d", i),
				Severity:   "warning",
				Title:      "工作区目录不可用",
				Detail:     detail,
				Suggestion: "在设置中移除或更新该工作区路径。",
				Fix: &domain.FindingFix{
					Label:         "移除该工作区",
					Summary:       fmt.Sprintf("从设置中移除不可用的工作区目录 %s", root),
					Automatic:     true,
					Kind:          domain.FixKindWorkspaceRemove,
					Risk:          "low",
					WorkspaceRoot: root,
				},
			})
		}
	}

	scanProviders := make([]string, 0, len(state.Settings.ScanDirs))
	for provider := range state.Settings.ScanDirs {
		scanProviders = append(scanProviders, provider)
	}
	sort.Strings(scanProviders)
	for _, provider := range scanProviders {
		for i, dir := range state.Settings.ScanDirs[provider] {
			info, err := os.Stat(dir)
			if err == nil && info.IsDir() {
				continue
			}
			detail := dir
			if err != nil {
				detail = fmt.Sprintf("%s（%v）", dir, err)
			} else {
				detail = dir + "（不是目录）"
			}
			add(domain.Finding{
				ID:         fmt.Sprintf("scan-dir-%s-%d", provider, i),
				Severity:   "warning",
				Provider:   provider,
				Title:      "手动检测目录不可用",
				Detail:     detail,
				Suggestion: "在设置中移除或更新该检测目录。",
			})
		}
	}

	var summary domain.DoctorSummary
	for _, f := range findings {
		switch strings.ToLower(f.Severity) {
		case "error":
			summary.Errors++
		case "warning":
			summary.Warnings++
		default:
			summary.Infos++
		}
	}
	return domain.DoctorReport{
		GeneratedAt: e.Runtime.NowTime(),
		Findings:    findings,
		Summary:     summary,
	}, nil
}
