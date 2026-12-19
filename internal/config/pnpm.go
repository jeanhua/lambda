package config

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/jeanhua/lambda/internal/domain"
	"github.com/jeanhua/lambda/internal/planner"
)

const (
	// TargetPNPMRegistry edits pnpm's global registry configuration.
	TargetPNPMRegistry = "pnpm.registry"
	// DefaultPNPMRegistry is the public npm registry used by pnpm by default.
	DefaultPNPMRegistry = DefaultNPMRegistry
)

var pnpmPresets = []domain.ConfigPreset{
	{ID: "official", Name: "pnpm 官方源", Description: "registry.npmjs.org", Values: map[string]string{"registry": DefaultPNPMRegistry}},
	{ID: "npmmirror", Name: "npmmirror 镜像", Description: "国内常用的 npm / pnpm 镜像", Values: map[string]string{"registry": "https://registry.npmmirror.com/"}, Recommended: true},
	{ID: "tencent", Name: "腾讯云镜像", Description: "腾讯云 npm 镜像", Values: map[string]string{"registry": "https://mirrors.cloud.tencent.com/npm/"}},
	{ID: "huawei", Name: "华为云镜像", Description: "华为云 npm 镜像", Values: map[string]string{"registry": "https://repo.huaweicloud.com/repository/npm/"}},
}

func isYAMLConfigFile(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".yaml", ".yml":
		return true
	default:
		return false
	}
}

// yamlTopLevelKey splits a top-level YAML "key: value" line. Indented lines
// (nested mappings/sequences), comments and document markers are ignored so
// unrelated configuration is never rewritten.
func yamlTopLevelKey(body string) (key, rawValue string, ok bool) {
	if body == "" || body[0] == ' ' || body[0] == '\t' {
		return "", "", false
	}
	trimmed := strings.TrimSpace(body)
	if trimmed == "" || strings.HasPrefix(trimmed, "#") || trimmed == "---" || trimmed == "..." {
		return "", "", false
	}
	idx := strings.IndexByte(body, ':')
	if idx <= 0 {
		return "", "", false
	}
	key = strings.TrimSpace(body[:idx])
	if len(key) >= 2 && ((key[0] == '\'' && key[len(key)-1] == '\'') || (key[0] == '"' && key[len(key)-1] == '"')) {
		key = key[1 : len(key)-1]
	}
	if key == "" {
		return "", "", false
	}
	return key, strings.TrimSpace(body[idx+1:]), true
}

// parseYAMLScalar parses a single-line YAML scalar and returns its value plus
// any trailing inline comment.
func yamlScalarValue(v string) string {
	t := strings.TrimSpace(v)
	if t == "~" || strings.EqualFold(t, "null") {
		return ""
	}
	return t
}

func parseYAMLScalar(raw string) (value, comment string) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", ""
	}
	if raw[0] == '#' {
		return "", raw
	}
	if raw[0] == '\'' {
		var b strings.Builder
		for i := 1; i < len(raw); i++ {
			if raw[i] == '\'' {
				if i+1 < len(raw) && raw[i+1] == '\'' {
					b.WriteByte('\'')
					i++
					continue
				}
				rest := strings.TrimSpace(raw[i+1:])
				if strings.HasPrefix(rest, "#") {
					comment = rest
				}
				return b.String(), comment
			}
			b.WriteByte(raw[i])
		}
		return raw, ""
	}
	if raw[0] == '"' {
		var b strings.Builder
		escaped := false
		for i := 1; i < len(raw); i++ {
			ch := raw[i]
			if escaped {
				b.WriteByte(ch)
				escaped = false
				continue
			}
			if ch == '\\' {
				escaped = true
				continue
			}
			if ch == '"' {
				rest := strings.TrimSpace(raw[i+1:])
				if strings.HasPrefix(rest, "#") {
					comment = rest
				}
				return b.String(), comment
			}
			b.WriteByte(ch)
		}
		return raw, ""
	}
	// Unquoted scalar: a comment starts at " #" or "\t#".
	for i := 0; i < len(raw); i++ {
		if raw[i] == '#' && i > 0 && (raw[i-1] == ' ' || raw[i-1] == '\t') {
			return yamlScalarValue(raw[:i]), strings.TrimSpace(raw[i:])
		}
	}
	return yamlScalarValue(raw), ""
}

func formatYAMLScalar(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "''") + "'"
}

func readFlatYAMLValue(content, key string) (string, bool) {
	_, content = splitLeadingBOM(content)
	for _, line := range splitLinesKeepEnds(content) {
		k, raw, ok := yamlTopLevelKey(stripLineEnding(line))
		if !ok || k != key {
			continue
		}
		value, _ := parseYAMLScalar(raw)
		return strings.TrimSpace(value), true
	}
	return "", false
}

// updateFlatYAMLKey rewrites or appends a single top-level scalar key while
// preserving comments, unrelated keys, indentation and line endings.
func updateFlatYAMLKey(content, key, value string) string {
	bom, content := splitLeadingBOM(content)
	newline := "\n"
	if strings.Contains(content, "\r\n") {
		newline = "\r\n"
	}
	lines := splitLinesKeepEnds(content)
	seen := false
	out := make([]string, 0, len(lines)+1)
	for _, line := range lines {
		body := stripLineEnding(line)
		end := lineEnding(line)
		if end == "" {
			end = newline
		}
		k, raw, ok := yamlTopLevelKey(body)
		if ok && k == key {
			seen = true
			_, comment := parseYAMLScalar(raw)
			replacement := key + ": " + formatYAMLScalar(value)
			if comment != "" {
				replacement += " " + comment
			}
			out = append(out, replacement+end)
			continue
		}
		out = append(out, body+end)
	}
	if !seen {
		if len(out) > 0 && !strings.HasSuffix(out[len(out)-1], "\n") {
			out[len(out)-1] += newline
		}
		out = append(out, key+": "+formatYAMLScalar(value)+newline)
	}
	return bom + strings.Join(out, "")
}

func readPNPMRegistryFile(path string) (value string, found bool, exists bool, err error) {
	b, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return "", false, false, nil
		}
		return "", false, false, fmt.Errorf("读取 %s 失败: %w", path, err)
	}
	_, content := splitLeadingBOM(string(b))
	if isYAMLConfigFile(path) {
		value, found = readFlatYAMLValue(content, "registry")
		return value, found, true, nil
	}
	// pnpm's INI parser applies entries in order, so a later duplicate
	// registry line overrides earlier ones.
	for _, line := range splitLinesKeepEnds(content) {
		k, v, ok := parseKeyValueLine(stripLineEnding(line), "=")
		if ok && k == "registry" {
			value = strings.TrimSpace(v)
			found = value != ""
		}
	}
	return value, found, true, nil
}

// PNPMConfigFilesExist reports whether pnpm's configuration directory already
// contains any of the supported configuration files.
func PNPMConfigFilesExist(configDir string) bool {
	for _, name := range []string{"config.yaml", "auth.ini", "rc"} {
		if info, err := os.Stat(filepath.Join(configDir, name)); err == nil && !info.IsDir() {
			return true
		}
	}
	return false
}

// ChoosePNPMConfigFile picks the global pnpm configuration file whose registry
// value is effective for the installed pnpm version. Newer pnpm versions read
// config.yaml first, then auth.ini, and write plain `pnpm config set` updates
// to auth.ini; legacy versions use rc.
func ChoosePNPMConfigFile(configDir string) string {
	return ChoosePNPMConfigFileForMajor(configDir, 0)
}

// ChoosePNPMConfigFileForMajor additionally accounts for legacy pnpm versions.
// pnpm 10 and earlier read the global `rc` file only, while pnpm 11+ uses
// config.yaml / auth.ini. A zero or unknown major preserves the file-based
// heuristic used by ChoosePNPMConfigFile.
func ChoosePNPMConfigFileForMajor(configDir string, pnpmMajor int) string {
	configYAML := filepath.Join(configDir, "config.yaml")
	authINI := filepath.Join(configDir, "auth.ini")
	legacyRC := filepath.Join(configDir, "rc")

	if pnpmMajor > 0 && pnpmMajor <= 10 {
		return legacyRC
	}
	if _, found, _, err := readPNPMRegistryFile(configYAML); err == nil && found {
		return configYAML
	}
	if info, err := os.Stat(authINI); err == nil && !info.IsDir() {
		return authINI
	}
	if info, err := os.Stat(configYAML); err == nil && !info.IsDir() {
		// pnpm already uses the modern config directory; auth.ini is where the
		// pnpm CLI stores registry changes.
		return authINI
	}
	if info, err := os.Stat(legacyRC); err == nil && !info.IsDir() {
		return legacyRC
	}
	return authINI
}

// NewPNPMTarget creates the pnpm global registry configuration target for
// path. The file may be config.yaml (YAML) or auth.ini / rc (INI).
func NewPNPMTarget(path string, client *http.Client) *Target {
	t := &Target{}
	t.Info = domain.ConfigTargetInfo{
		ID:          TargetPNPMRegistry,
		Provider:    domain.ProviderNode,
		Name:        "pnpm 镜像配置",
		Description: "管理 pnpm 全局 registry 镜像，保留认证信息、作用域 registry 与其他配置。",
		Path:        path,
		Fields: []domain.ConfigField{
			{Key: "registry", Label: "Registry 镜像地址", Type: "url", Placeholder: DefaultPNPMRegistry, Required: true, Description: "pnpm install 使用的包注册表地址"},
		},
		Presets: pnpmPresets,
		Notes: []string{
			"修改的是 pnpm 全局配置文件；项目 .npmrc、pnpm-workspace.yaml 或环境变量仍可能覆盖该值。",
			"不会读取、修改或导出 //registry/:_authToken 等认证条目与 @scope:registry 作用域设置。",
		},
	}
	t.Read = func(ctx context.Context) (RawState, error) {
		if err := ctx.Err(); err != nil {
			return RawState{}, err
		}
		value, found, exists, err := readPNPMRegistryFile(path)
		if err != nil {
			return RawState{}, err
		}
		raw := RawState{
			Values:  map[string]string{"registry": DefaultPNPMRegistry},
			Origins: map[string]string{"registry": "默认值"},
			Exists:  exists,
		}
		if !exists {
			raw.Origins["registry"] = "默认值（尚未创建 pnpm 配置文件）"
			return raw, nil
		}
		if found && value != "" {
			raw.Values["registry"] = value
			raw.Origins["registry"] = path
		} else {
			raw.Origins["registry"] = "默认值（未设置 registry）"
		}
		return raw, nil
	}
	t.PlanWrite = func(ctx context.Context, desired map[string]string) (*planner.Plan, error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		registry := strings.TrimSpace(desired["registry"])
		if !ValidHTTPURL(registry) || strings.ContainsAny(registry, "\r\n") {
			return nil, fmt.Errorf("registry 必须是 http(s) 地址")
		}
		current, err := t.Read(ctx)
		if err != nil {
			return nil, err
		}
		if strings.TrimSpace(current.Values["registry"]) == registry {
			return nil, fmt.Errorf("配置没有变化")
		}
		oldContent := ""
		if b, readErr := os.ReadFile(path); readErr == nil {
			oldContent = string(b)
		} else if !os.IsNotExist(readErr) {
			return nil, fmt.Errorf("读取 %s 失败: %w", path, readErr)
		}
		var newContent string
		if isYAMLConfigFile(path) {
			newContent = updateFlatYAMLKey(oldContent, "registry", registry)
		} else {
			newContent = UpdateKeyValueLines(oldContent, []KeyUpdate{{Key: "registry", Value: strPtr(registry)}})
		}
		if newContent == oldContent {
			return nil, fmt.Errorf("配置没有变化")
		}
		stepDesc := fmt.Sprintf("registry: %q → %q", current.Values["registry"], registry)
		return fileEditPlan(domain.ProviderNode, path,
			"应用 pnpm 镜像配置",
			fmt.Sprintf("更新 %s 中的 registry", path),
			[]byte(newContent), nil, []domain.PlanStep{
				planner.Step("更新 pnpm registry", "config", path, "low", stepDesc),
			}), nil
	}
	t.Test = func(ctx context.Context, values map[string]string) domain.ConnectivityResult {
		registry := strings.TrimSpace(values["registry"])
		if registry == "" {
			registry = DefaultPNPMRegistry
		}
		if !ValidHTTPURL(registry) {
			return domain.ConnectivityResult{TargetID: TargetPNPMRegistry, TestedAt: time.Now(), Message: "registry 不是有效的 http(s) 地址"}
		}
		endpoint := strings.TrimRight(registry, "/") + "/-/ping"
		return TestHTTP(ctx, client, TargetPNPMRegistry, endpoint)
	}
	return t
}
