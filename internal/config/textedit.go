package config

import (
	"context"
	"fmt"
	"os"
	"sort"
	"strings"

	"github.com/jeanhua/lambda/internal/domain"
	"github.com/jeanhua/lambda/internal/fsutil"
	"github.com/jeanhua/lambda/internal/planner"
)

// KeyUpdate describes one key=value (or key: value) line update. A nil Value
// removes the key.
type KeyUpdate struct {
	Key   string
	Value *string
}

func strPtr(s string) *string { return &s }

// splitLinesKeepEnds splits content into lines while retaining line endings.
func splitLinesKeepEnds(content string) []string {
	if content == "" {
		return nil
	}
	var lines []string
	start := 0
	for i := 0; i < len(content); i++ {
		if content[i] == '\n' {
			lines = append(lines, content[start:i+1])
			start = i + 1
		}
	}
	if start < len(content) {
		lines = append(lines, content[start:])
	}
	return lines
}

func lineEnding(line string) string {
	if strings.HasSuffix(line, "\r\n") {
		return "\r\n"
	}
	if strings.HasSuffix(line, "\n") {
		return "\n"
	}
	return ""
}

func stripLineEnding(line string) string {
	return strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r")
}

// leadingWhitespace returns the leading spaces and tabs of s.
func leadingWhitespace(s string) string {
	i := 0
	for i < len(s) && (s[i] == ' ' || s[i] == '\t') {
		i++
	}
	return s[:i]
}

// splitLeadingBOM separates a leading UTF-8 BOM from content so parsers can
// treat it as encoding metadata while writers preserve it.
func splitLeadingBOM(s string) (bom, body string) {
	const bomUTF8 = "\ufeff"
	if strings.HasPrefix(s, bomUTF8) {
		return bomUTF8, s[len(bomUTF8):]
	}
	return "", s
}

// parseKeyValueLine parses "key=value" or "key = value" style lines.
func parseKeyValueLine(line, sep string) (key, value string, ok bool) {
	_, line = splitLeadingBOM(line)
	trimmed := strings.TrimSpace(line)
	if trimmed == "" || strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, ";") || strings.HasPrefix(trimmed, "[") {
		return "", "", false
	}
	idx := strings.Index(trimmed, sep)
	if idx < 0 {
		return "", "", false
	}
	key = strings.TrimSpace(trimmed[:idx])
	value = strings.TrimSpace(trimmed[idx+len(sep):])
	if key == "" {
		return "", "", false
	}
	if len(value) >= 2 {
		if (value[0] == '"' && value[len(value)-1] == '"') || (value[0] == '\'' && value[len(value)-1] == '\'') {
			value = value[1 : len(value)-1]
		}
	}
	return key, value, true
}

// UpdateKeyValueLines applies updates to INI-like key=value text while
// preserving comments, unrelated keys, ordering and line endings. Missing keys
// with non-nil values are appended in sorted key order.
func UpdateKeyValueLines(content string, updates []KeyUpdate) string {
	bom, content := splitLeadingBOM(content)
	newline := "\n"
	if strings.Contains(content, "\r\n") {
		newline = "\r\n"
	}
	lines := splitLinesKeepEnds(content)
	byKey := map[string]KeyUpdate{}
	order := make([]string, 0, len(updates))
	for _, u := range updates {
		byKey[u.Key] = u
		order = append(order, u.Key)
	}
	sort.Strings(order)
	seen := map[string]bool{}
	out := make([]string, 0, len(lines)+len(updates))
	for _, line := range lines {
		body := stripLineEnding(line)
		end := lineEnding(line)
		if end == "" {
			end = newline
		}
		key, _, ok := parseKeyValueLine(body, "=")
		if ok {
			if u, exists := byKey[key]; exists {
				seen[key] = true
				if u.Value == nil {
					continue
				}
				out = append(out, key+"="+*u.Value+end)
				continue
			}
		}
		out = append(out, body+end)
	}
	added := false
	for _, key := range order {
		u := byKey[key]
		if seen[key] || u.Value == nil {
			continue
		}
		// Keys like "@scope:registry" use '=' too; all npmrc entries do.
		out = append(out, key+"="+*u.Value+newline)
		added = true
	}
	result := strings.Join(out, "")
	if added && !strings.HasSuffix(result, "\n") {
		result += newline
	}
	return bom + result
}

// fileEditPlan builds a plan that atomically writes newContent to path.
func fileEditPlan(provider, path, title, summary string, newContent []byte, warnings []string, extraSteps []domain.PlanStep) *planner.Plan {
	steps := append([]domain.PlanStep(nil), extraSteps...)
	steps = append(steps, planner.Step("写入配置文件", "config", path, "low", "原子写入，保留文件权限；修改前自动创建快照。"))
	plan := planner.New(domain.Plan{
		Provider:          provider,
		Operation:         "config.apply",
		Title:             title,
		Summary:           summary,
		Warnings:          warnings,
		Steps:             steps,
		TargetDescription: path,
	}, func(ctx context.Context, rep planner.Reporter) (domain.PlanResult, error) {
		rep.Progress(0, "正在写入配置...")
		if err := fsutil.AtomicWriteFile(path, newContent, 0o644); err != nil {
			return domain.PlanResult{}, err
		}
		ok, actual := readFileString(path)
		if !ok || actual != string(newContent) {
			return domain.PlanResult{}, fmt.Errorf("配置文件回读校验失败")
		}
		rep.Progress(100, "配置已写入")
		return domain.PlanResult{Message: "配置已更新", ChangedPaths: []string{path}}, nil
	})
	plan.SnapshotPaths = []string{path}
	return plan
}

// fileDeletePlan builds a plan that removes a Lambda-managed configuration
// file (for example when restoring a tool's official defaults). The file is
// snapshotted before removal so the change can be undone.
func fileDeletePlan(provider, path, title, summary string, warnings []string, extraSteps []domain.PlanStep) *planner.Plan {
	steps := append([]domain.PlanStep(nil), extraSteps...)
	steps = append(steps, planner.Step("删除托管配置文件", "config", path, "low", "永久删除该文件；修改前会自动创建快照，可通过快照恢复。"))
	plan := planner.New(domain.Plan{
		Provider:          provider,
		Operation:         "config.apply",
		Title:             title,
		Summary:           summary,
		Warnings:          warnings,
		Steps:             steps,
		TargetDescription: path,
	}, func(ctx context.Context, rep planner.Reporter) (domain.PlanResult, error) {
		rep.Progress(0, "正在移除配置...")
		if err := ctx.Err(); err != nil {
			return domain.PlanResult{}, err
		}
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return domain.PlanResult{}, err
		}
		if _, err := os.Stat(path); err == nil {
			return domain.PlanResult{}, fmt.Errorf("配置文件移除校验失败：%s 仍然存在", path)
		} else if !os.IsNotExist(err) {
			return domain.PlanResult{}, err
		}
		rep.Progress(100, "配置已移除")
		return domain.PlanResult{Message: "已移除配置脚本", ChangedPaths: []string{path}}, nil
	})
	plan.SnapshotPaths = []string{path}
	return plan
}

func readFileString(path string) (bool, string) {
	b, err := os.ReadFile(path)
	if err != nil {
		return false, ""
	}
	return true, string(b)
}
