package config

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/pelletier/go-toml/v2"

	"github.com/jeanhua/lambda/internal/domain"
	"github.com/jeanhua/lambda/internal/planner"
)

const (
	TargetRustupUser    = "rustup.user"
	TargetRustupManaged = "rustup.managed"
)

var rustupToolchainNameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]*$`)

var rustupPresets = []domain.ConfigPreset{
	{ID: "stable", Name: "stable", Description: "稳定版工具链", Values: map[string]string{"default_toolchain": "stable"}, Recommended: true},
	{ID: "beta", Name: "beta", Description: "测试版工具链", Values: map[string]string{"default_toolchain": "beta"}},
	{ID: "nightly", Name: "nightly", Description: "每日构建工具链", Values: map[string]string{"default_toolchain": "nightly"}},
}

type rustupSettings struct {
	DefaultToolchain string `toml:"default_toolchain"`
}

func parseRustupSettings(content string) (string, error) {
	_, body := splitLeadingBOM(content)
	if strings.TrimSpace(body) == "" {
		return "", nil
	}
	var doc rustupSettings
	if err := toml.Unmarshal([]byte(body), &doc); err != nil {
		return "", fmt.Errorf("解析 rustup settings.toml 失败: %w", err)
	}
	return strings.TrimSpace(doc.DefaultToolchain), nil
}

// editRustupDefaultToolchain updates or removes the top-level
// default_toolchain key in rustup's settings.toml, preserving comments,
// formatting and other keys (including [overrides]).
func editRustupDefaultToolchain(content, toolchain string) (string, error) {
	toolchain = strings.TrimSpace(toolchain)
	if toolchain != "" && !rustupToolchainNameRe.MatchString(toolchain) {
		return "", fmt.Errorf("无效的工具链名称 %q：仅支持字母、数字、点、下划线、连字符和加号", toolchain)
	}
	bom, body := splitLeadingBOM(content)
	nl := "\n"
	if strings.Contains(body, "\r\n") {
		nl = "\r\n"
	}
	lines := splitLinesKeepEnds(body)
	tableIdx := -1
	foundIdx := -1
	for i, line := range lines {
		trimmed := strings.TrimSpace(stripLineEnding(line))
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		if strings.HasPrefix(trimmed, "[") {
			tableIdx = i
			break
		}
		key, _, ok := parseKeyValueLine(trimmed, "=")
		if ok && key == "default_toolchain" && foundIdx < 0 {
			foundIdx = i
		}
	}
	switch {
	case foundIdx >= 0:
		if toolchain == "" {
			lines = append(lines[:foundIdx], lines[foundIdx+1:]...)
		} else {
			line := lines[foundIdx]
			end := lineEnding(line)
			if end == "" {
				end = nl
			}
			bodyLine := stripLineEnding(line)
			indent := bodyLine[:len(bodyLine)-len(strings.TrimLeft(bodyLine, " \t"))]
			lines[foundIdx] = indent + "default_toolchain = " + strconv.Quote(toolchain) + end
		}
	case toolchain != "":
		newLine := "default_toolchain = " + strconv.Quote(toolchain) + nl
		if tableIdx < 0 {
			if len(lines) > 0 && lineEnding(lines[len(lines)-1]) == "" {
				lines[len(lines)-1] += nl
			}
			lines = append(lines, newLine)
		} else {
			lines = append(lines, "")
			copy(lines[tableIdx+1:], lines[tableIdx:])
			lines[tableIdx] = newLine
		}
	}
	result := bom + strings.Join(lines, "")
	got, err := parseRustupSettings(result)
	if err != nil {
		return "", fmt.Errorf("生成的 settings.toml 无效: %w", err)
	}
	if got != toolchain {
		return "", fmt.Errorf("settings.toml 校验失败：default_toolchain 未被正确写入")
	}
	return result, nil
}

// NewRustupTarget creates a config target for a rustup home's settings.toml
// default toolchain.
func NewRustupTarget(id, name, description, rustupHome string) *Target {
	settingsPath := filepath.Join(rustupHome, "settings.toml")
	t := &Target{}
	t.Info = domain.ConfigTargetInfo{
		ID:          id,
		Provider:    domain.ProviderRust,
		Name:        name,
		Description: description,
		Path:        settingsPath,
		Fields: []domain.ConfigField{
			{Key: "default_toolchain", Label: "默认工具链", Type: "text", Placeholder: "stable", Description: "rustup 默认使用的工具链名称（如 stable、nightly 或完整工具链名）；留空表示移除该项"},
		},
		Presets: rustupPresets,
		Notes: []string{
			"只修改 settings.toml 顶层的 default_toolchain 字段，保留 [overrides] 等其他配置和注释。",
			"环境变量 RUSTUP_TOOLCHAIN 的优先级高于默认工具链；修改后需要重新启动终端或重新激活工具链才能生效。",
		},
	}
	t.Read = func(ctx context.Context) (RawState, error) {
		if err := ctx.Err(); err != nil {
			return RawState{}, err
		}
		b, err := os.ReadFile(settingsPath)
		if err != nil {
			if os.IsNotExist(err) {
				return RawState{
					Values:  map[string]string{"default_toolchain": ""},
					Origins: map[string]string{"default_toolchain": "默认值（尚未创建 settings.toml）"},
					Exists:  false,
				}, nil
			}
			return RawState{}, fmt.Errorf("读取 %s 失败: %w", settingsPath, err)
		}
		val, err := parseRustupSettings(string(b))
		if err != nil {
			return RawState{}, err
		}
		origin := "未设置默认工具链"
		if val != "" {
			origin = settingsPath
		}
		return RawState{
			Values:  map[string]string{"default_toolchain": val},
			Origins: map[string]string{"default_toolchain": origin},
			Exists:  true,
		}, nil
	}
	t.PlanWrite = func(ctx context.Context, desired map[string]string) (*planner.Plan, error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		want := strings.TrimSpace(desired["default_toolchain"])
		oldContent := ""
		if b, err := os.ReadFile(settingsPath); err == nil {
			oldContent = string(b)
		} else if !os.IsNotExist(err) {
			return nil, fmt.Errorf("读取 %s 失败: %w", settingsPath, err)
		}
		oldValue, err := parseRustupSettings(oldContent)
		if err != nil {
			return nil, err
		}
		if want == oldValue {
			return nil, fmt.Errorf("配置没有变化")
		}
		newContent, err := editRustupDefaultToolchain(oldContent, want)
		if err != nil {
			return nil, err
		}
		stepDesc := "移除默认工具链设置。"
		if want != "" {
			stepDesc = "将默认工具链设置为：" + want
		}
		title := "应用 Rustup 默认工具链配置"
		summary := fmt.Sprintf("更新 %s 中的 default_toolchain", settingsPath)
		return fileEditPlan(domain.ProviderRust, settingsPath, title, summary, []byte(newContent), nil, []domain.PlanStep{
			planner.Step("更新 Rustup 默认工具链", "config", settingsPath, "low", stepDesc),
		}), nil
	}
	t.Test = func(ctx context.Context, values map[string]string) domain.ConnectivityResult {
		tc := strings.TrimSpace(values["default_toolchain"])
		if tc == "" {
			return domain.ConnectivityResult{TargetID: id, TestedAt: time.Now(), Message: "未设置默认工具链（rustup 将使用当前已安装的默认工具链）", Reachable: true}
		}
		if !rustupToolchainNameRe.MatchString(tc) {
			return domain.ConnectivityResult{TargetID: id, TestedAt: time.Now(), Message: "默认工具链名称格式无效：" + tc}
		}
		return domain.ConnectivityResult{TargetID: id, TestedAt: time.Now(), Message: "默认工具链名称格式有效：" + tc, Reachable: true}
	}
	return t
}
