package config

import (
	"context"
	"fmt"
	"net/http"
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
	cargoCratesIOSection = "source.crates-io"
	cargoMirrorSection   = "source.lambda-mirror"
	cargoMirrorName      = "lambda-mirror"
)

var cargoPresets = []domain.ConfigPreset{
	{ID: "official", Name: "crates.io 官方源", Description: "移除 Lambda 托管镜像，恢复官方 crates.io", Values: map[string]string{"registry": ""}},
	{ID: "rsproxy", Name: "RsProxy 镜像", Description: "字节跳动维护的 crates.io 稀疏索引镜像", Values: map[string]string{"registry": "sparse+https://rsproxy.cn/index/"}, Recommended: true},
	{ID: "ustc", Name: "中科大 USTC 镜像", Description: "sparse+https://mirrors.ustc.edu.cn/crates.io-index/", Values: map[string]string{"registry": "sparse+https://mirrors.ustc.edu.cn/crates.io-index/"}},
	{ID: "tuna", Name: "清华 TUNA 镜像", Description: "sparse+https://mirrors.tuna.tsinghua.edu.cn/crates.io-index/", Values: map[string]string{"registry": "sparse+https://mirrors.tuna.tsinghua.edu.cn/crates.io-index/"}},
}

var cargoRegistryURLPattern = regexp.MustCompile(`^(sparse\+)?https?://[^\s]+$`)

type cargoConfigFile struct {
	Source map[string]cargoSource `toml:"source"`
}

type cargoSource struct {
	Registry    string `toml:"registry"`
	ReplaceWith string `toml:"replace-with"`
}

type cargoMirrorInfo struct {
	ReplaceWith string
	Registry    string
	Custom      bool // replace-with points to a non-Lambda source
}

func parseCargoConfig(content string) (cargoMirrorInfo, error) {
	if strings.TrimSpace(content) == "" {
		return cargoMirrorInfo{}, nil
	}
	var cfg cargoConfigFile
	if err := toml.Unmarshal([]byte(content), &cfg); err != nil {
		return cargoMirrorInfo{}, fmt.Errorf("解析 Cargo config.toml 失败: %w", err)
	}
	crates, ok := cfg.Source["crates-io"]
	if !ok {
		return cargoMirrorInfo{}, nil
	}
	info := cargoMirrorInfo{ReplaceWith: crates.ReplaceWith}
	if crates.ReplaceWith == "" {
		return info, nil
	}
	if src, ok := cfg.Source[crates.ReplaceWith]; ok {
		info.Registry = src.Registry
	}
	if crates.ReplaceWith != cargoMirrorName {
		info.Custom = true
	}
	return info, nil
}

// findTableSection returns the line range [start,end) of a TOML table header
// such as [source.crates-io]. It ignores comments and nested array tables.
func findTableSection(lines []string, table string) (int, int, bool) {
	header := "[" + table + "]"
	start := -1
	for i, line := range lines {
		trimmed := strings.TrimSpace(stripLineEnding(line))
		if strings.HasPrefix(trimmed, "[") && !strings.HasPrefix(trimmed, "[[") {
			// Strip trailing comment after ] for header matching only.
			if trimmed == header || strings.HasPrefix(trimmed, header+" ") || strings.HasPrefix(trimmed, header+"#") || strings.HasPrefix(trimmed, header+" #") {
				start = i
				break
			}
		}
	}
	if start < 0 {
		return 0, 0, false
	}
	end := len(lines)
	for i := start + 1; i < len(lines); i++ {
		trimmed := strings.TrimSpace(stripLineEnding(lines[i]))
		if strings.HasPrefix(trimmed, "[") {
			end = i
			break
		}
	}
	return start, end, true
}

func isTopLevelKeyLine(line, key string) bool {
	trimmed := strings.TrimSpace(stripLineEnding(line))
	if trimmed == "" || strings.HasPrefix(trimmed, "#") {
		return false
	}
	eq := strings.Index(trimmed, "=")
	if eq < 0 {
		return false
	}
	return strings.TrimSpace(trimmed[:eq]) == key
}

func newlineOf(lines []string) string {
	for _, l := range lines {
		if e := lineEnding(l); e != "" {
			return e
		}
	}
	return "\n"
}

func ensureTrailingNewline(lines []string, nl string) []string {
	if len(lines) > 0 && lineEnding(lines[len(lines)-1]) == "" {
		lines[len(lines)-1] += nl
	}
	return lines
}

// editCargoMirror applies the mirror source to config.toml text while
// preserving unrelated content. An empty registry removes the Lambda-managed
// replacement and restores crates.io as the source.
func editCargoMirror(content, registry string) (string, error) {
	registry = strings.TrimSpace(registry)
	if registry != "" && !cargoRegistryURLPattern.MatchString(registry) {
		return "", fmt.Errorf("Cargo 镜像地址需以 sparse+https:// 或 https:// 开头")
	}
	lines := splitLinesKeepEnds(content)
	nl := newlineOf(lines)

	start, end, hasCrates := findTableSection(lines, cargoCratesIOSection)
	if hasCrates {
		// Remove existing replace-with lines in [source.crates-io].
		var kept []string
		for i := start + 1; i < end; i++ {
			if isTopLevelKeyLine(lines[i], "replace-with") {
				continue
			}
			kept = append(kept, lines[i])
		}
		if registry != "" {
			insertAt := start + 1
			newLine := fmt.Sprintf(`replace-with = %s`, strconv.Quote(cargoMirrorName)) + nl
			kept = append([]string{newLine}, kept...)
			_ = insertAt
		}
		lines = append(append(append([]string(nil), lines[:start+1]...), kept...), lines[end:]...)
	} else if registry != "" {
		lines = ensureTrailingNewline(lines, nl)
		if len(lines) > 0 {
			lines = append(lines, nl)
		}
		lines = append(lines, "["+cargoCratesIOSection+"]"+nl, fmt.Sprintf(`replace-with = %s`, strconv.Quote(cargoMirrorName))+nl)
	}

	// Find/update/remove [source.lambda-mirror].
	mStart, mEnd, hasMirror := findTableSection(lines, cargoMirrorSection)
	if registry == "" {
		if hasMirror {
			lines = append(append([]string(nil), lines[:mStart]...), lines[mEnd:]...)
			// Trim a single trailing blank line left behind.
			if mStart > 0 && mStart-1 < len(lines) && strings.TrimSpace(lines[mStart-1]) == "" {
				lines = append(lines[:mStart-1], lines[mStart:]...)
			}
		}
	} else {
		regLine := fmt.Sprintf("registry = %s", strconv.Quote(registry)) + nl
		if hasMirror {
			// Replace the section body, keeping other keys out of harm's way by
			// rebuilding the Lambda-owned section.
			lines = append(append(append([]string(nil), lines[:mStart]...), "["+cargoMirrorSection+"]"+nl, regLine), lines[mEnd:]...)
		} else {
			lines = ensureTrailingNewline(lines, nl)
			if len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) != "" {
				lines = append(lines, nl)
			}
			lines = append(lines, "["+cargoMirrorSection+"]"+nl, regLine)
		}
	}
	result := strings.Join(lines, "")
	if strings.TrimSpace(result) == "" {
		return "", nil
	}
	// Validate the generated TOML.
	var check map[string]any
	if err := toml.Unmarshal([]byte(result), &check); err != nil {
		return "", fmt.Errorf("生成的 Cargo 配置无效: %w", err)
	}
	return result, nil
}

// NewCargoTarget creates a Cargo config.toml mirror target for a cargo home.
func NewCargoTarget(id, name, description, cargoHome string, client *http.Client) *Target {
	configPath := filepath.Join(cargoHome, "config.toml")
	t := &Target{}
	t.Info = domain.ConfigTargetInfo{
		ID:          id,
		Provider:    domain.ProviderRust,
		Name:        name,
		Description: description,
		Path:        configPath,
		Fields: []domain.ConfigField{
			{Key: "registry", Label: "crates.io 镜像地址", Type: "text", Placeholder: "sparse+https://rsproxy.cn/index/", Description: "稀疏索引地址需要以 sparse+ 开头；留空表示恢复官方源"},
		},
		Presets: cargoPresets,
		Notes: []string{
			"Lambda 只维护 [source.lambda-mirror] 与 [source.crates-io] 的 replace-with 字段，其他 Cargo 配置保持不变。",
			"修改前会自动创建 config.toml 快照，可随时回滚。",
		},
	}
	t.Read = func(ctx context.Context) (RawState, error) {
		b, err := os.ReadFile(configPath)
		if err != nil {
			if os.IsNotExist(err) {
				return RawState{Values: map[string]string{"registry": ""}, Origins: map[string]string{"registry": "默认值（尚未创建 config.toml）"}, Exists: false}, nil
			}
			return RawState{}, fmt.Errorf("读取 %s 失败: %w", configPath, err)
		}
		info, err := parseCargoConfig(string(b))
		if err != nil {
			return RawState{}, err
		}
		raw := RawState{
			Values:  map[string]string{"registry": info.Registry},
			Origins: map[string]string{"registry": configPath},
			Exists:  true,
		}
		if info.ReplaceWith == "" {
			raw.Origins["registry"] = "crates.io（未配置替换源）"
			raw.Values["registry"] = ""
		}
		if info.Custom {
			raw.Warnings = append(raw.Warnings, fmt.Sprintf("当前 crates-io 指向自定义源 %q；应用镜像会改写这一项（原文件会被快照保存）。", info.ReplaceWith))
		}
		return raw, nil
	}
	t.PlanWrite = func(ctx context.Context, desired map[string]string) (*planner.Plan, error) {
		registry := strings.TrimSpace(desired["registry"])
		current, err := t.Read(ctx)
		if err != nil {
			return nil, err
		}
		if strings.TrimSpace(current.Values["registry"]) == registry {
			// Also ensure the structure is intact when both are empty.
			if !(registry == "" && len(current.Warnings) == 0) {
				return nil, fmt.Errorf("配置没有变化")
			}
		}
		oldContent := ""
		if b, err := os.ReadFile(configPath); err == nil {
			oldContent = string(b)
		}
		newContent, err := editCargoMirror(oldContent, registry)
		if err != nil {
			return nil, err
		}
		if newContent == oldContent {
			return nil, fmt.Errorf("配置没有变化")
		}
		var warnings []string
		if len(current.Warnings) > 0 {
			warnings = append(warnings, current.Warnings...)
		}
		var steps []domain.PlanStep
		if registry == "" {
			steps = append(steps, planner.Step("恢复官方 crates.io 源", "config", configPath, "low", "移除 Lambda 托管的镜像替换配置。"))
		} else {
			steps = append(steps, planner.Step("配置 crates.io 镜像", "config", configPath, "low", "将 crates.io 替换为 lambda-mirror，地址："+registry))
		}
		return fileEditPlan(domain.ProviderRust, configPath, "应用 Cargo 镜像配置", "更新 Cargo source replacement 配置", []byte(newContent), warnings, steps), nil
	}
	t.Test = func(ctx context.Context, values map[string]string) domain.ConnectivityResult {
		registry := strings.TrimSpace(values["registry"])
		if registry == "" {
			return domain.ConnectivityResult{TargetID: id, TestedAt: time.Now(), Message: "当前为官方 crates.io，无镜像地址可测试", Reachable: true}
		}
		base := strings.TrimPrefix(registry, "sparse+")
		endpoint := strings.TrimRight(base, "/") + "/config.json"
		return TestHTTP(ctx, client, id, endpoint)
	}
	return t
}
