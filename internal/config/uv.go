package config

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/pelletier/go-toml/v2"

	"github.com/jeanhua/lambda/internal/domain"
	"github.com/jeanhua/lambda/internal/planner"
)

const (
	// TargetUVConfig manages the user-level uv.toml configuration with the
	// default package index and the managed Python install mirror.
	TargetUVConfig = "uv.config"
	// DefaultUVIndexURL is PyPI's official simple index.
	DefaultUVIndexURL = "https://pypi.org/simple"

	uvManagedIndexName = "lambda-mirror"
)

var uvConfigPresets = []domain.ConfigPreset{
	{ID: "official", Name: "PyPI 官方源", Description: "移除 Lambda 托管镜像，恢复 pypi.org/simple", Values: map[string]string{"index-url": DefaultUVIndexURL}},
	{ID: "tsinghua", Name: "清华 TUNA 镜像", Description: "https://pypi.tuna.tsinghua.edu.cn/simple", Values: map[string]string{"index-url": "https://pypi.tuna.tsinghua.edu.cn/simple"}, Recommended: true},
	{ID: "aliyun", Name: "阿里云 PyPI 镜像", Description: "https://mirrors.aliyun.com/pypi/simple/", Values: map[string]string{"index-url": "https://mirrors.aliyun.com/pypi/simple/"}},
	{ID: "ustc", Name: "中科大 USTC 镜像", Description: "https://pypi.mirrors.ustc.edu.cn/simple/", Values: map[string]string{"index-url": "https://pypi.mirrors.ustc.edu.cn/simple/"}},
	{ID: "tencent", Name: "腾讯云 PyPI 镜像", Description: "https://mirrors.cloud.tencent.com/pypi/simple", Values: map[string]string{"index-url": "https://mirrors.cloud.tencent.com/pypi/simple"}},
	{ID: "huawei", Name: "华为云 PyPI 镜像", Description: "https://repo.huaweicloud.com/repository/pypi/simple/", Values: map[string]string{"index-url": "https://repo.huaweicloud.com/repository/pypi/simple/"}},
}

// UVConfigHooks lets the uv config target observe environment variables that
// override uv.toml, so the UI can warn about higher-priority settings.
type UVConfigHooks struct {
	Getenv func(string) string
}

type uvConfigFile struct {
	Index               []uvIndexEntry `toml:"index"`
	IndexURL            string         `toml:"index-url"`
	PythonInstallMirror string         `toml:"python-install-mirror"`
}

type uvIndexEntry struct {
	Name    string `toml:"name"`
	URL     string `toml:"url"`
	Default bool   `toml:"default"`
}

type uvAnalysis struct {
	indexURL       string
	indexSource    string // default, managed, external, legacy
	mirror         string
	warnings       []string
	defaultEntries int
	managedEntries int
	legacyIndexURL bool
}

func validateUVIndexURL(value string) error {
	if strings.TrimSpace(value) == "" {
		return fmt.Errorf("index-url 不能为空")
	}
	if !validMirrorURL(value) {
		return fmt.Errorf("index-url 必须是有效的 http(s) 地址")
	}
	return nil
}

func validateUVPythonMirror(value string) error {
	value = strings.TrimSpace(value)
	if value == "" {
		return nil
	}
	if !validMirrorURL(value) && !strings.HasPrefix(value, "file://") {
		return fmt.Errorf("python-install-mirror 必须是 http(s) 或 file:// 地址，或留空使用官方源")
	}
	for _, r := range value {
		if r <= 0x20 || r == 0x7f {
			return fmt.Errorf("python-install-mirror 不能包含空白或控制字符")
		}
	}
	return nil
}

func uvEnvValue(hooks *UVConfigHooks, key string) string {
	if hooks == nil || hooks.Getenv == nil {
		return ""
	}
	return strings.TrimSpace(hooks.Getenv(key))
}

func inspectUVConfig(cfg uvConfigFile) uvAnalysis {
	a := uvAnalysis{
		indexURL:       DefaultUVIndexURL,
		indexSource:    "default",
		mirror:         strings.TrimSpace(cfg.PythonInstallMirror),
		legacyIndexURL: strings.TrimSpace(cfg.IndexURL) != "",
	}
	var managedDefault *uvIndexEntry
	var defaults []uvIndexEntry
	for i := range cfg.Index {
		entry := cfg.Index[i]
		if entry.Name == uvManagedIndexName {
			a.managedEntries++
		}
		if entry.Default {
			a.defaultEntries++
			defaults = append(defaults, entry)
			if entry.Name == uvManagedIndexName && managedDefault == nil {
				managedDefault = &cfg.Index[i]
			}
		}
	}
	switch {
	case managedDefault != nil:
		a.indexSource = "managed"
		if u := strings.TrimSpace(managedDefault.URL); u != "" {
			a.indexURL = u
		}
	case len(defaults) > 0:
		a.indexSource = "external"
		if u := strings.TrimSpace(defaults[0].URL); u != "" {
			a.indexURL = u
		}
	case strings.TrimSpace(cfg.IndexURL) != "":
		a.indexSource = "legacy"
		a.indexURL = strings.TrimSpace(cfg.IndexURL)
	}
	if a.defaultEntries > 1 {
		a.warnings = append(a.warnings, "检测到多个 default = true 的 [[index]] 配置；应用配置前请先手动调整为单一默认索引。")
	} else if a.indexSource == "external" && len(defaults) == 1 {
		name := strings.TrimSpace(defaults[0].Name)
		if name != "" {
			a.warnings = append(a.warnings, fmt.Sprintf("当前默认索引由 uv.toml 中已有的 [[index]] 配置（%s）管理；应用新镜像时会更新该项的 url。", name))
		} else {
			a.warnings = append(a.warnings, "当前默认索引由 uv.toml 中已有的 [[index]] 配置管理；应用新镜像时会更新该项的 url。")
		}
	}
	if a.indexSource == "legacy" {
		a.warnings = append(a.warnings, "检测到旧式顶层 index-url 配置；uv 仍兼容该写法，但推荐使用 [[index]] 配置。")
	}
	return a
}

func appendUVEnvWarnings(a *uvAnalysis, hooks *UVConfigHooks) {
	if hooks == nil || hooks.Getenv == nil {
		return
	}
	if v := uvEnvValue(hooks, "UV_DEFAULT_INDEX"); v != "" {
		a.warnings = append(a.warnings, "检测到环境变量 UV_DEFAULT_INDEX 已设置，其优先级高于 uv.toml；修改配置文件后仍可能被该环境变量覆盖。")
	}
	if v := uvEnvValue(hooks, "UV_INDEX_URL"); v != "" {
		a.warnings = append(a.warnings, "检测到环境变量 UV_INDEX_URL 已设置，其优先级高于 uv.toml；修改配置文件后仍可能被该环境变量覆盖。")
	}
	if v := uvEnvValue(hooks, "UV_PYTHON_INSTALL_MIRROR"); v != "" {
		a.warnings = append(a.warnings, "检测到环境变量 UV_PYTHON_INSTALL_MIRROR 已设置，其优先级高于 uv.toml；修改配置文件后仍可能被该环境变量覆盖。")
	}
}

func analyzeUVConfig(content string, hooks *UVConfigHooks) (uvAnalysis, error) {
	_, body := splitLeadingBOM(content)
	var cfg uvConfigFile
	if strings.TrimSpace(body) != "" {
		if err := toml.Unmarshal([]byte(body), &cfg); err != nil {
			return uvAnalysis{}, fmt.Errorf("解析 uv 配置文件失败: %w", err)
		}
	}
	a := inspectUVConfig(cfg)
	appendUVEnvWarnings(&a, hooks)
	return a, nil
}

type uvIndexSection struct {
	start     int
	end       int
	name      string
	url       string
	managed   bool
	isDefault bool
	hasURL    bool
}

func isUVIndexHeader(line string) bool {
	t := strings.TrimSpace(stripLineEnding(line))
	if !strings.HasPrefix(t, "[[") {
		return false
	}
	rest := strings.TrimSpace(t[2:])
	end := strings.Index(rest, "]]")
	if end < 0 {
		return false
	}
	if strings.TrimSpace(rest[:end]) != "index" {
		return false
	}
	tail := strings.TrimSpace(rest[end+2:])
	return tail == "" || strings.HasPrefix(tail, "#")
}

// parseUVScalar parses a TOML scalar value on a single line: quoted strings
// (double or literal single quotes) or bare tokens such as true/false.
func parseUVScalar(raw string) (string, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", false
	}
	switch raw[0] {
	case '"':
		for i := 1; i < len(raw); i++ {
			if raw[i] == '\\' {
				i++
				continue
			}
			if raw[i] == '"' {
				s, err := strconv.Unquote(raw[:i+1])
				if err != nil {
					return "", false
				}
				return s, true
			}
		}
		return "", false
	case '\'':
		if end := strings.IndexByte(raw[1:], '\''); end >= 0 {
			return raw[1 : 1+end], true
		}
		return "", false
	}
	if idx := strings.IndexByte(raw, '#'); idx >= 0 {
		raw = raw[:idx]
	}
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", false
	}
	return raw, true
}

func uvSectionField(lines []string, start, end int, key string) (string, bool) {
	for i := start + 1; i < end && i < len(lines); i++ {
		t := strings.TrimSpace(stripLineEnding(lines[i]))
		if t == "" || strings.HasPrefix(t, "#") || strings.HasPrefix(t, "[") {
			continue
		}
		eq := strings.IndexByte(t, '=')
		if eq <= 0 {
			continue
		}
		if strings.TrimSpace(t[:eq]) != key {
			continue
		}
		if v, ok := parseUVScalar(t[eq+1:]); ok {
			return v, true
		}
	}
	return "", false
}

func parseUVIndexSections(lines []string) []uvIndexSection {
	var sections []uvIndexSection
	for i := 0; i < len(lines); {
		if !isUVIndexHeader(lines[i]) {
			i++
			continue
		}
		start := i
		end := len(lines)
		for j := i + 1; j < len(lines); j++ {
			t := strings.TrimSpace(stripLineEnding(lines[j]))
			if strings.HasPrefix(t, "[") {
				end = j
				break
			}
		}
		sec := uvIndexSection{start: start, end: end}
		if v, ok := uvSectionField(lines, start, end, "name"); ok {
			sec.name = v
			sec.managed = v == uvManagedIndexName
		}
		if v, ok := uvSectionField(lines, start, end, "url"); ok {
			sec.url = v
			sec.hasURL = true
		}
		if v, ok := uvSectionField(lines, start, end, "default"); ok {
			sec.isDefault = strings.EqualFold(strings.TrimSpace(v), "true")
		}
		sections = append(sections, sec)
		i = end
	}
	return sections
}

func findUVTopLevelKeyIndex(lines []string, key string) int {
	for i, line := range lines {
		t := strings.TrimSpace(stripLineEnding(line))
		if t == "" || strings.HasPrefix(t, "#") {
			continue
		}
		if strings.HasPrefix(t, "[") {
			return -1
		}
		eq := strings.IndexByte(t, '=')
		if eq <= 0 {
			continue
		}
		if strings.TrimSpace(t[:eq]) == key {
			return i
		}
	}
	return -1
}

func firstUVTableHeaderIndex(lines []string) int {
	for i, line := range lines {
		t := strings.TrimSpace(stripLineEnding(line))
		if t == "" || strings.HasPrefix(t, "#") {
			continue
		}
		if strings.HasPrefix(t, "[") {
			return i
		}
	}
	return -1
}

// splitUVTrailingComment splits a TOML line at the first '#' outside quoted
// strings. The returned comment retains the whitespace before '#' and the
// comment text itself.
func splitUVTrailingComment(line string) (string, string) {
	inBasic, inLiteral := false, false
	for i := 0; i < len(line); i++ {
		c := line[i]
		if inBasic {
			if c == '\\' {
				i++
				continue
			}
			if c == '"' {
				inBasic = false
			}
			continue
		}
		if inLiteral {
			if c == '\'' {
				inLiteral = false
			}
			continue
		}
		switch c {
		case '"':
			inBasic = true
		case '\'':
			inLiteral = true
		case '#':
			value := strings.TrimRight(line[:i], " \t")
			return value, line[len(value):]
		}
	}
	return line, ""
}

func setUVTopLevelKey(lines []string, nl, key string, value *string) []string {
	idx := findUVTopLevelKeyIndex(lines, key)
	if idx >= 0 {
		out := append([]string(nil), lines...)
		if value == nil {
			return append(out[:idx], out[idx+1:]...)
		}
		end := lineEnding(out[idx])
		if end == "" {
			end = nl
		}
		indent := leadingWhitespace(stripLineEnding(out[idx]))
		_, comment := splitUVTrailingComment(stripLineEnding(out[idx]))
		out[idx] = indent + key + " = " + strconv.Quote(*value) + comment + end
		return out
	}
	if value == nil {
		return lines
	}
	insertAt := firstUVTableHeaderIndex(lines)
	if insertAt < 0 {
		insertAt = len(lines)
	}
	out := make([]string, 0, len(lines)+1)
	out = append(out, lines[:insertAt]...)
	if insertAt > 0 && lineEnding(out[len(out)-1]) == "" {
		out[len(out)-1] += nl
	}
	out = append(out, key+" = "+strconv.Quote(*value)+nl)
	out = append(out, lines[insertAt:]...)
	return out
}

func replaceUVSectionKey(lines []string, sec uvIndexSection, nl, key, value string) []string {
	for i := sec.start + 1; i < sec.end && i < len(lines); i++ {
		t := strings.TrimSpace(stripLineEnding(lines[i]))
		if t == "" || strings.HasPrefix(t, "#") || strings.HasPrefix(t, "[") {
			continue
		}
		eq := strings.IndexByte(t, '=')
		if eq <= 0 || strings.TrimSpace(t[:eq]) != key {
			continue
		}
		end := lineEnding(lines[i])
		if end == "" {
			end = nl
		}
		indent := leadingWhitespace(stripLineEnding(lines[i]))
		_, comment := splitUVTrailingComment(stripLineEnding(lines[i]))
		out := append([]string(nil), lines...)
		out[i] = indent + key + " = " + strconv.Quote(value) + comment + end
		return out
	}
	out := append([]string(nil), lines...)
	end := lineEnding(out[sec.start])
	if end == "" {
		end = nl
		out[sec.start] = stripLineEnding(out[sec.start]) + end
	}
	newLine := key + " = " + strconv.Quote(value) + end
	if sec.start+1 > len(out) {
		return append(out, newLine)
	}
	out = append(out, "")
	copy(out[sec.start+2:], out[sec.start+1:])
	out[sec.start+1] = newLine
	return out
}

func removeUVLineRange(lines []string, start, end int, nl string) []string {
	if start < 0 {
		start = 0
	}
	if end > len(lines) {
		end = len(lines)
	}
	if start >= end {
		return lines
	}
	before := append([]string(nil), lines[:start]...)
	after := append([]string(nil), lines[end:]...)
	if len(before) > 0 && strings.TrimSpace(stripLineEnding(before[len(before)-1])) == "" {
		if len(after) == 0 || strings.TrimSpace(stripLineEnding(after[0])) == "" {
			before = before[:len(before)-1]
		}
	} else if len(before) == 0 && len(after) > 0 && strings.TrimSpace(stripLineEnding(after[0])) == "" {
		after = after[1:]
	}
	_ = nl
	out := make([]string, 0, len(before)+len(after))
	out = append(out, before...)
	out = append(out, after...)
	return out
}

func appendUVManagedIndexBlock(lines []string, nl, indexURL string) []string {
	lines = ensureTrailingNewline(lines, nl)
	if len(lines) > 0 && strings.TrimSpace(stripLineEnding(lines[len(lines)-1])) != "" {
		lines = append(lines, nl)
	}
	return append(lines,
		"[[index]]"+nl,
		"name = "+strconv.Quote(uvManagedIndexName)+nl,
		"url = "+strconv.Quote(indexURL)+nl,
		"default = true"+nl,
	)
}

// editUVConfig updates uv.toml text while preserving comments, unrelated
// tables/keys and line endings. It updates the existing default [[index]]
// entry in place (including an external user-defined default index), writes a
// Lambda-managed [[index]] block when no default entry exists, and removes
// managed entries/top-level index-url when restoring official PyPI.
func editUVConfig(content, desiredIndex, desiredMirror string, analysis uvAnalysis) (string, error) {
	bom, body := splitLeadingBOM(content)
	nl := "\n"
	if strings.Contains(body, "\r\n") {
		nl = "\r\n"
	}
	lines := splitLinesKeepEnds(body)

	if desiredIndex != analysis.indexURL {
		sections := parseUVIndexSections(lines)
		var defaultSecs []uvIndexSection
		for _, sec := range sections {
			if sec.isDefault {
				defaultSecs = append(defaultSecs, sec)
			}
		}
		if len(defaultSecs) > 1 {
			return "", fmt.Errorf("uv.toml 中存在多个 default = true 的 [[index]] 配置，请先手动调整为单一默认索引后再应用")
		}
		if desiredIndex == DefaultUVIndexURL {
			// Remove all default entries and Lambda-managed entries, plus any
			// legacy top-level index-url, restoring uv's built-in PyPI default.
			seen := map[int]bool{}
			var toRemove []uvIndexSection
			for _, sec := range sections {
				if sec.isDefault || sec.managed {
					idxKey := sec.start
					if !seen[idxKey] {
						seen[idxKey] = true
						toRemove = append(toRemove, sec)
					}
				}
			}
			sort.Slice(toRemove, func(i, j int) bool { return toRemove[i].start > toRemove[j].start })
			for _, sec := range toRemove {
				end := sec.end
				// Preserve comments and blank lines that introduce the next
				// table or section.
				for end > sec.start+1 {
					t := strings.TrimSpace(stripLineEnding(lines[end-1]))
					if t == "" || strings.HasPrefix(t, "#") {
						end--
						continue
					}
					break
				}
				lines = removeUVLineRange(lines, sec.start, end, nl)
			}
			lines = setUVTopLevelKey(lines, nl, "index-url", nil)
		} else if len(defaultSecs) == 1 {
			lines = replaceUVSectionKey(lines, defaultSecs[0], nl, "url", desiredIndex)
		} else if findUVTopLevelKeyIndex(lines, "index-url") >= 0 {
			v := desiredIndex
			lines = setUVTopLevelKey(lines, nl, "index-url", &v)
		} else {
			for _, sec := range sections {
				if sec.managed {
					return "", fmt.Errorf("uv.toml 中存在未标记为默认的 lambda-mirror 索引配置，请先手动修正 default = true")
				}
			}
			lines = appendUVManagedIndexBlock(lines, nl, desiredIndex)
		}
	}

	if desiredMirror != analysis.mirror {
		if desiredMirror == "" {
			lines = setUVTopLevelKey(lines, nl, "python-install-mirror", nil)
		} else {
			v := desiredMirror
			lines = setUVTopLevelKey(lines, nl, "python-install-mirror", &v)
		}
	}

	result := strings.Join(lines, "")
	if strings.TrimSpace(result) == "" {
		return "", nil
	}
	var check uvConfigFile
	if err := toml.Unmarshal([]byte(result), &check); err != nil {
		return "", fmt.Errorf("生成的 uv 配置无效: %w", err)
	}
	got := inspectUVConfig(check)
	if got.indexURL != desiredIndex {
		return "", fmt.Errorf("uv 配置校验失败：index-url 期望 %q，实际 %q", desiredIndex, got.indexURL)
	}
	if got.mirror != desiredMirror {
		return "", fmt.Errorf("uv 配置校验失败：python-install-mirror 期望 %q，实际 %q", desiredMirror, got.mirror)
	}
	return bom + result, nil
}

// NewUVTarget creates the user-level uv.toml configuration target.
func NewUVTarget(path string, client *http.Client, hooks ...UVConfigHooks) *Target {
	var hook *UVConfigHooks
	if len(hooks) > 0 {
		h := hooks[0]
		hook = &h
	}
	t := &Target{}
	t.Info = domain.ConfigTargetInfo{
		ID:       TargetUVConfig,
		Provider: domain.ProviderUV,
		Name:     "uv 镜像配置",
		Description: "管理用户级 uv.toml 的默认包索引与 Python 安装镜像，加速 Python 包解析和 " +
			"uv python install 下载，并保留其他配置项与注释。",
		Path: path,
		Fields: []domain.ConfigField{
			{Key: "index-url", Label: "默认包索引地址（index-url）", Type: "url", Placeholder: DefaultUVIndexURL, Required: true, Description: "uv 解析与下载 Python 包时使用的默认索引；写入 [[index]]（name = \"lambda-mirror\", default = true）或更新现有默认索引"},
			{Key: "python-install-mirror", Label: "Python 安装镜像（python-install-mirror）", Type: "text", Placeholder: "https://github.com/astral-sh/python-build-standalone/releases/download", Description: "uv python install 下载托管 Python 时使用的镜像前缀，支持 http(s) 或 file://；留空使用官方 GitHub Releases"},
		},
		Presets: uvConfigPresets,
		Notes: []string{
			"默认索引写入 [[index]] 配置项（name = \"lambda-mirror\" 且 default = true），会替换 PyPI 默认源；若已存在其他 default = true 的 [[index]]，Lambda 会更新该配置项的 url 并保留其余字段。",
			"python-install-mirror 仅影响 uv 自行下载托管 Python；已通过其他方式安装的 Python 不受影响。",
			"环境变量 UV_DEFAULT_INDEX / UV_INDEX_URL / UV_PYTHON_INSTALL_MIRROR 的优先级高于 uv.toml，可能覆盖此处的配置。",
			"修改前会自动创建 uv.toml 快照，可随时回滚。",
		},
	}
	t.Read = func(ctx context.Context) (RawState, error) {
		if err := ctx.Err(); err != nil {
			return RawState{}, err
		}
		b, err := os.ReadFile(path)
		if err != nil {
			if os.IsNotExist(err) {
				a, _ := analyzeUVConfig("", hook)
				warnings := a.warnings
				return RawState{
					Values: map[string]string{
						"index-url":             DefaultUVIndexURL,
						"python-install-mirror": "",
					},
					Origins: map[string]string{
						"index-url":             "默认值（尚未创建 uv 配置文件）",
						"python-install-mirror": "默认值（官方 GitHub Releases）",
					},
					Exists:   false,
					Warnings: warnings,
				}, nil
			}
			return RawState{}, fmt.Errorf("读取 %s 失败: %w", path, err)
		}
		a, err := analyzeUVConfig(string(b), hook)
		if err != nil {
			return RawState{}, fmt.Errorf("%s: %w", path, err)
		}
		raw := RawState{
			Values: map[string]string{
				"index-url":             a.indexURL,
				"python-install-mirror": a.mirror,
			},
			Origins: map[string]string{
				"index-url":             path,
				"python-install-mirror": path,
			},
			Exists:   true,
			Warnings: a.warnings,
		}
		if a.indexSource == "default" {
			raw.Origins["index-url"] = "默认值（未配置默认索引，使用 PyPI）"
		}
		if a.mirror == "" {
			raw.Origins["python-install-mirror"] = "默认值（官方 GitHub Releases）"
		}
		return raw, nil
	}
	t.PlanWrite = func(ctx context.Context, desired map[string]string) (*planner.Plan, error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		indexURL := strings.TrimSpace(desired["index-url"])
		if err := validateUVIndexURL(indexURL); err != nil {
			return nil, err
		}
		mirror := strings.TrimSpace(desired["python-install-mirror"])
		if err := validateUVPythonMirror(mirror); err != nil {
			return nil, err
		}
		oldContent := ""
		exists := false
		if b, err := os.ReadFile(path); err == nil {
			oldContent = string(b)
			exists = true
		} else if !os.IsNotExist(err) {
			return nil, fmt.Errorf("读取 %s 失败: %w", path, err)
		}
		analysis, err := analyzeUVConfig(oldContent, hook)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		if indexURL == analysis.indexURL && mirror == analysis.mirror {
			return nil, fmt.Errorf("配置没有变化")
		}
		newContent, err := editUVConfig(oldContent, indexURL, mirror, analysis)
		if err != nil {
			return nil, err
		}
		if exists && newContent == oldContent {
			return nil, fmt.Errorf("配置没有变化")
		}
		warnings := append([]string(nil), analysis.warnings...)
		var steps []domain.PlanStep
		if indexURL != analysis.indexURL {
			steps = append(steps, planner.Step("更新 uv 默认包索引", "config", path, "low",
				fmt.Sprintf("默认索引 index-url: %q → %q", analysis.indexURL, indexURL)))
		}
		if mirror != analysis.mirror {
			detail := fmt.Sprintf("python-install-mirror: %q → %q", analysis.mirror, mirror)
			if mirror == "" {
				detail = fmt.Sprintf("移除 python-install-mirror（原值 %q），恢复官方 GitHub Releases。", analysis.mirror)
			}
			steps = append(steps, planner.Step("更新 Python 安装镜像", "config", path, "low", detail))
		}
		if strings.TrimSpace(newContent) == "" && exists {
			return fileDeletePlan(domain.ProviderUV, path, "应用 uv 镜像配置",
				fmt.Sprintf("移除 %s 中由 Lambda 管理的镜像配置，恢复官方默认源。", path), steps), nil
		}
		return fileEditPlan(domain.ProviderUV, path, "应用 uv 镜像配置",
			fmt.Sprintf("更新 %s 中的 uv 镜像配置", path), []byte(newContent), warnings, steps), nil
	}
	t.Test = func(ctx context.Context, values map[string]string) domain.ConnectivityResult {
		if err := ctx.Err(); err != nil {
			return domain.ConnectivityResult{TargetID: TargetUVConfig, TestedAt: time.Now(), Message: err.Error()}
		}
		indexURL := strings.TrimSpace(values["index-url"])
		if indexURL == "" {
			return domain.ConnectivityResult{TargetID: TargetUVConfig, TestedAt: time.Now(), Message: "index-url 不能为空"}
		}
		if !validMirrorURL(indexURL) {
			return domain.ConnectivityResult{TargetID: TargetUVConfig, TestedAt: time.Now(), Message: "index-url 不是有效的 http(s) 地址"}
		}
		return TestHTTP(ctx, client, TargetUVConfig, indexURL)
	}
	return t
}
