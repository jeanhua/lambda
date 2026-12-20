package config

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/jeanhua/lambda/internal/domain"
	"github.com/jeanhua/lambda/internal/planner"
)

const (
	// TargetPipConfig edits pip's user-level pip.conf / pip.ini index-url.
	TargetPipConfig = "pip.config"
	// DefaultPipIndexURL is PyPI's official simple index.
	DefaultPipIndexURL = "https://pypi.org/simple"
)

var pipPresets = []domain.ConfigPreset{
	{ID: "official", Name: "PyPI 官方源", Description: "pypi.org", Values: map[string]string{"index-url": DefaultPipIndexURL}},
	{ID: "tsinghua", Name: "清华 TUNA 镜像", Description: "https://pypi.tuna.tsinghua.edu.cn/simple", Values: map[string]string{"index-url": "https://pypi.tuna.tsinghua.edu.cn/simple"}, Recommended: true},
	{ID: "aliyun", Name: "阿里云 PyPI 镜像", Description: "https://mirrors.aliyun.com/pypi/simple/", Values: map[string]string{"index-url": "https://mirrors.aliyun.com/pypi/simple/"}},
	{ID: "ustc", Name: "中科大 USTC 镜像", Description: "https://pypi.mirrors.ustc.edu.cn/simple/", Values: map[string]string{"index-url": "https://pypi.mirrors.ustc.edu.cn/simple/"}},
	{ID: "tencent", Name: "腾讯云 PyPI 镜像", Description: "https://mirrors.cloud.tencent.com/pypi/simple", Values: map[string]string{"index-url": "https://mirrors.cloud.tencent.com/pypi/simple"}},
	{ID: "huawei", Name: "华为云 PyPI 镜像", Description: "https://repo.huaweicloud.com/repository/pypi/simple/", Values: map[string]string{"index-url": "https://repo.huaweicloud.com/repository/pypi/simple/"}},
}

// pipLineSection parses an INI section header such as [global].
func pipLineSection(line string) (string, bool) {
	trimmed := strings.TrimSpace(stripLineEnding(line))
	trimmed = strings.TrimPrefix(trimmed, "\ufeff")
	if len(trimmed) < 3 || trimmed[0] != '[' {
		return "", false
	}
	end := strings.IndexByte(trimmed, ']')
	if end <= 1 {
		return "", false
	}
	rest := strings.TrimSpace(trimmed[end+1:])
	if rest != "" && !strings.HasPrefix(rest, "#") && !strings.HasPrefix(rest, ";") {
		return "", false
	}
	return strings.ToLower(strings.TrimSpace(trimmed[1:end])), true
}

// parsePipKeyValue parses pip's INI "key = value" or "key: value" lines.
func parsePipKeyValue(body string) (key, value string, ok bool) {
	trimmed := strings.TrimSpace(body)
	if trimmed == "" || strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, ";") || strings.HasPrefix(trimmed, "[") {
		return "", "", false
	}
	idx := -1
	for i := 0; i < len(trimmed); i++ {
		if trimmed[i] == '=' || trimmed[i] == ':' {
			idx = i
			break
		}
	}
	if idx <= 0 {
		return "", "", false
	}
	key = strings.TrimSpace(trimmed[:idx])
	if key == "" {
		return "", "", false
	}
	return key, strings.TrimSpace(trimmed[idx+1:]), true
}

func normalizePipKey(key string) string {
	key = strings.ToLower(strings.TrimSpace(key))
	return strings.ReplaceAll(key, "_", "-")
}

// pipIndexSections returns the last index-url value found in each section.
func pipIndexSections(content string) map[string]string {
	_, content = splitLeadingBOM(content)
	out := map[string]string{}
	section := ""
	for _, line := range splitLinesKeepEnds(content) {
		if name, ok := pipLineSection(line); ok {
			section = name
			continue
		}
		if section == "" {
			continue
		}
		key, val, ok := parsePipKeyValue(stripLineEnding(line))
		if !ok || normalizePipKey(key) != "index-url" {
			continue
		}
		val = strings.TrimSpace(val)
		if val == "" {
			continue
		}
		out[section] = val
	}
	return out
}

// parsePipIndexURL resolves pip's effective install index-url: [install]
// overrides [global], which overrides pip's built-in PyPI default.
func parsePipIndexURL(content string) (value string, found bool) {
	sections := pipIndexSections(content)
	if v := sections["install"]; v != "" {
		return v, true
	}
	if v := sections["global"]; v != "" {
		return v, true
	}
	return "", false
}

// pipIndexOccurrences returns every index-url value in the file, regardless
// of section, so callers can detect conflicting entries.
func pipIndexOccurrences(content string) []string {
	_, content = splitLeadingBOM(content)
	var out []string
	section := ""
	for _, line := range splitLinesKeepEnds(content) {
		if name, ok := pipLineSection(line); ok {
			section = name
			continue
		}
		if section == "" {
			continue
		}
		key, val, ok := parsePipKeyValue(stripLineEnding(line))
		if !ok || normalizePipKey(key) != "index-url" {
			continue
		}
		out = append(out, strings.TrimSpace(val))
	}
	return out
}

// editPipIndexURL updates every existing index-url line and guarantees that
// [global] or [install] carries the desired value. Comments, unrelated keys,
// other sections, BOM and line endings are preserved.
func editPipIndexURL(content, indexURL string) (string, error) {
	indexURL = strings.TrimSpace(indexURL)
	bom, body := splitLeadingBOM(content)
	nl := "\n"
	if strings.Contains(body, "\r\n") {
		nl = "\r\n"
	}
	lines := splitLinesKeepEnds(body)
	section := ""
	hasEffectiveSection := false
	globalSectionIdx := -1
	for i, line := range lines {
		if name, ok := pipLineSection(line); ok {
			section = name
			if name == "global" && globalSectionIdx < 0 {
				globalSectionIdx = i
			}
			continue
		}
		if section == "" {
			continue
		}
		key, rawValue, ok := parsePipKeyValue(stripLineEnding(line))
		if !ok || normalizePipKey(key) != "index-url" {
			continue
		}
		if section == "global" || section == "install" {
			hasEffectiveSection = true
		}
		if strings.TrimSpace(rawValue) == indexURL {
			continue
		}
		text := stripLineEnding(line)
		end := lineEnding(line)
		if end == "" {
			end = nl
		}
		indent := leadingWhitespace(text)
		lines[i] = indent + key + " = " + indexURL + end
	}
	if !hasEffectiveSection {
		newLine := "index-url = " + indexURL + nl
		if globalSectionIdx >= 0 {
			insertAt := len(lines)
			for i := globalSectionIdx + 1; i < len(lines); i++ {
				if _, ok := pipLineSection(lines[i]); ok {
					insertAt = i
					break
				}
			}
			for insertAt > globalSectionIdx+1 && strings.TrimSpace(stripLineEnding(lines[insertAt-1])) == "" {
				insertAt--
			}
			if insertAt > 0 && lineEnding(lines[insertAt-1]) == "" {
				lines[insertAt-1] += nl
			}
			lines = append(lines, "")
			copy(lines[insertAt+1:], lines[insertAt:])
			lines[insertAt] = newLine
		} else {
			if len(lines) > 0 {
				if lineEnding(lines[len(lines)-1]) == "" {
					lines[len(lines)-1] += nl
				}
				if strings.TrimSpace(stripLineEnding(lines[len(lines)-1])) != "" {
					lines = append(lines, nl)
				}
			}
			lines = append(lines, "[global]"+nl, newLine)
		}
	}
	result := bom + strings.Join(lines, "")
	got, found := parsePipIndexURL(result)
	if !found || got != indexURL {
		return "", fmt.Errorf("pip 配置文件校验失败：index-url 未被正确写入")
	}
	return result, nil
}

// NewPipTarget creates the user-level pip configuration target for path
// (pip.conf on Unix, pip.ini on Windows).
func NewPipTarget(path string, client *http.Client) *Target {
	t := &Target{}
	t.Info = domain.ConfigTargetInfo{
		ID:          TargetPipConfig,
		Provider:    domain.ProviderPython,
		Name:        "pip 镜像配置",
		Description: "管理用户级 pip 配置文件的 index-url 镜像地址，加速 Python 包下载，保留其他配置项与注释。",
		Path:        path,
		Fields: []domain.ConfigField{
			{Key: "index-url", Label: "索引镜像地址（index-url）", Type: "url", Placeholder: DefaultPipIndexURL, Required: true, Description: "pip install 使用的包索引地址，通常指向 /simple 目录"},
		},
		Presets: pipPresets,
		Notes: []string{
			"只更新 [global] / [install] 等节中的 index-url，缺失时写入 [global]，其他配置项、注释与行尾风格保持不变。",
			"虚拟环境内的 pip.conf、PIP_INDEX_URL 环境变量或命令行 --index-url 的优先级更高，可能覆盖此处的配置。",
			"修改前会自动创建快照，可随时回滚。",
		},
	}
	t.Read = func(ctx context.Context) (RawState, error) {
		if err := ctx.Err(); err != nil {
			return RawState{}, err
		}
		b, err := os.ReadFile(path)
		if err != nil {
			if os.IsNotExist(err) {
				return RawState{
					Values:  map[string]string{"index-url": DefaultPipIndexURL},
					Origins: map[string]string{"index-url": "默认值（尚未创建 pip 配置文件）"},
					Exists:  false,
				}, nil
			}
			return RawState{}, fmt.Errorf("读取 %s 失败: %w", path, err)
		}
		raw := RawState{
			Values:  map[string]string{"index-url": DefaultPipIndexURL},
			Origins: map[string]string{"index-url": "默认值（未配置 index-url）"},
			Exists:  true,
		}
		content := string(b)
		if val, found := parsePipIndexURL(content); found && strings.TrimSpace(val) != "" {
			raw.Values["index-url"] = strings.TrimSpace(val)
			raw.Origins["index-url"] = path
		}
		distinct := map[string]bool{}
		for _, v := range pipIndexOccurrences(content) {
			if v != "" {
				distinct[v] = true
			}
		}
		if len(distinct) > 1 {
			raw.Warnings = append(raw.Warnings, "检测到多个不同的 index-url 值；应用配置会同步更新所有节中的 index-url。")
		}
		return raw, nil
	}
	t.PlanWrite = func(ctx context.Context, desired map[string]string) (*planner.Plan, error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		indexURL := strings.TrimSpace(desired["index-url"])
		if !validMirrorURL(indexURL) {
			return nil, fmt.Errorf("index-url 必须是 http(s) 地址")
		}
		oldContent := ""
		exists := false
		if b, err := os.ReadFile(path); err == nil {
			oldContent = string(b)
			exists = true
		} else if !os.IsNotExist(err) {
			return nil, fmt.Errorf("读取 %s 失败: %w", path, err)
		}
		current, err := t.Read(ctx)
		if err != nil {
			return nil, err
		}
		effective := strings.TrimSpace(current.Values["index-url"])
		occurrences := pipIndexOccurrences(oldContent)
		allMatch := true
		for _, v := range occurrences {
			if v != indexURL {
				allMatch = false
				break
			}
		}
		if effective == indexURL && allMatch {
			return nil, fmt.Errorf("配置没有变化")
		}
		if !exists && indexURL == DefaultPipIndexURL {
			return nil, fmt.Errorf("配置没有变化")
		}
		newContent, err := editPipIndexURL(oldContent, indexURL)
		if err != nil {
			return nil, err
		}
		if exists && newContent == oldContent {
			return nil, fmt.Errorf("配置没有变化")
		}
		return fileEditPlan(domain.ProviderPython, path,
			"应用 pip 镜像配置",
			fmt.Sprintf("更新 %s 中的 index-url", path),
			[]byte(newContent), nil, []domain.PlanStep{
				planner.Step("更新 pip 索引地址", "config", path, "low", fmt.Sprintf("index-url: %q → %q", effective, indexURL)),
			}), nil
	}
	t.Test = func(ctx context.Context, values map[string]string) domain.ConnectivityResult {
		indexURL := strings.TrimSpace(values["index-url"])
		if indexURL == "" {
			indexURL = DefaultPipIndexURL
		}
		if !validMirrorURL(indexURL) {
			return domain.ConnectivityResult{TargetID: TargetPipConfig, TestedAt: time.Now(), Message: "index-url 不是有效的 http(s) 地址"}
		}
		return TestHTTP(ctx, client, TargetPipConfig, indexURL)
	}
	return t
}
