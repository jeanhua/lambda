package config

import (
	"bytes"
	"context"
	"encoding/xml"
	"fmt"
	"net/http"
	"os"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/jeanhua/lambda/internal/domain"
	"github.com/jeanhua/lambda/internal/planner"
)

const (
	// TargetNuGetConfig edits the user-level NuGet.Config package source mirror.
	TargetNuGetConfig = "nuget.config"
	// DefaultNuGetSource is the official NuGet v3 package source.
	DefaultNuGetSource = "https://api.nuget.org/v3/index.json"

	nugetSourceKey = "nuget.org"
)

var nugetPresets = []domain.ConfigPreset{
	{ID: "official", Name: "NuGet 官方源", Description: "api.nuget.org", Values: map[string]string{"url": DefaultNuGetSource}},
	{ID: "huawei", Name: "华为云 NuGet 镜像", Description: "https://repo.huaweicloud.com/repository/nuget/v3/index.json", Values: map[string]string{"url": "https://repo.huaweicloud.com/repository/nuget/v3/index.json"}, Recommended: true},
	{ID: "tencent", Name: "腾讯云 NuGet 镜像", Description: "https://mirrors.cloud.tencent.com/nuget/v3/index.json", Values: map[string]string{"url": "https://mirrors.cloud.tencent.com/nuget/v3/index.json"}},
	{ID: "aliyun", Name: "阿里云 NuGet 镜像", Description: "https://mirrors.aliyun.com/nuget/v3/index.json", Values: map[string]string{"url": "https://mirrors.aliyun.com/nuget/v3/index.json"}},
}

type nugetConfigDoc struct {
	XMLName         xml.Name           `xml:"configuration"`
	PackageSources  nugetPackageSource `xml:"packageSources"`
	DisabledSources nugetPackageSource `xml:"disabledPackageSources"`
}

type nugetPackageSource struct {
	Adds []nugetSourceAdd `xml:"add"`
}

type nugetSourceAdd struct {
	Key   string `xml:"key,attr"`
	Value string `xml:"value,attr"`
}

var (
	nugetPackageSourcesOpenRe  = regexp.MustCompile(`(?s)<packageSources\b[^>]*>`)
	nugetPackageSourcesCloseRe = regexp.MustCompile(`</packageSources\s*>`)
	nugetAddOpenRe             = regexp.MustCompile(`(?s)<add\b[^>]*>`)
	nugetAddCloseRe            = regexp.MustCompile(`</add\s*>`)
	nugetConfigCloseRe         = regexp.MustCompile(`</configuration\s*>`)
	nugetConfigSelfRe          = regexp.MustCompile(`(?s)<configuration\b[^>]*/>`)
	xmlAttrRe                  = regexp.MustCompile(`([A-Za-z_][A-Za-z0-9_.:-]*)\s*=\s*(?:"([^"]*)"|'([^']*)')`)
)

func parseNuGetConfig(content string) (nugetConfigDoc, error) {
	_, body := splitLeadingBOM(content)
	var doc nugetConfigDoc
	if strings.TrimSpace(body) == "" {
		return doc, nil
	}
	if err := xml.Unmarshal([]byte(body), &doc); err != nil {
		return doc, fmt.Errorf("解析 NuGet.Config 失败: %w", err)
	}
	return doc, nil
}

func nugetSourceValues(doc nugetConfigDoc) []string {
	var values []string
	for _, add := range doc.PackageSources.Adds {
		if strings.EqualFold(strings.TrimSpace(add.Key), nugetSourceKey) {
			values = append(values, strings.TrimSpace(add.Value))
		}
	}
	return values
}

func nugetSourceDisabled(doc nugetConfigDoc) bool {
	for _, add := range doc.DisabledSources.Adds {
		if strings.EqualFold(strings.TrimSpace(add.Key), nugetSourceKey) &&
			strings.EqualFold(strings.TrimSpace(add.Value), "true") {
			return true
		}
	}
	return false
}

// maskXMLComments replaces comment bodies with spaces so regexes and offsets
// can scan tags without matching commented-out configuration.
func maskXMLComments(content string) string {
	b := []byte(content)
	for i := 0; i+4 <= len(b); {
		if b[i] == '<' && b[i+1] == '!' && b[i+2] == '-' && b[i+3] == '-' {
			rel := bytes.Index(b[i+4:], []byte("-->"))
			if rel < 0 {
				break
			}
			end := i + 4 + rel
			for j := i; j < end+3; j++ {
				if b[j] != '\n' && b[j] != '\r' {
					b[j] = ' '
				}
			}
			i = end + 3
			continue
		}
		i++
	}
	return string(b)
}

type xmlAttrSpan struct {
	name       string
	value      string
	valueStart int
	valueEnd   int
}

func parseXMLAttrs(tag string) []xmlAttrSpan {
	matches := xmlAttrRe.FindAllStringSubmatchIndex(tag, -1)
	out := make([]xmlAttrSpan, 0, len(matches))
	for _, m := range matches {
		attr := xmlAttrSpan{name: strings.ToLower(tag[m[2]:m[3]])}
		if m[4] >= 0 {
			attr.valueStart, attr.valueEnd = m[4], m[5]
		} else {
			attr.valueStart, attr.valueEnd = m[6], m[7]
		}
		attr.value = tag[attr.valueStart:attr.valueEnd]
		out = append(out, attr)
	}
	return out
}

func isSelfClosingTag(tag string) bool {
	return strings.HasSuffix(strings.TrimSpace(tag), "/>")
}

func buildNuGetAddTag(sourceURL string) string {
	return `<add key="` + nugetSourceKey + `" value="` + xmlEscape(sourceURL) + `" protocolVersion="3" />`
}

func lineContextAt(content string, pos int) (indent string, lineStart int, lineAligned bool) {
	lineStart = pos
	for lineStart > 0 && content[lineStart-1] != '\n' {
		lineStart--
	}
	prefix := content[lineStart:pos]
	if strings.TrimSpace(prefix) == "" {
		return prefix, lineStart, true
	}
	return "", lineStart, false
}

func firstLineIndent(inner string) string {
	for _, line := range splitLinesKeepEnds(inner) {
		body := stripLineEnding(line)
		if strings.TrimSpace(body) == "" {
			continue
		}
		return leadingWhitespace(body)
	}
	return ""
}

type textEdit struct {
	start, end int
	text       string
}

func applyTextEdits(content string, edits []textEdit) string {
	sort.Slice(edits, func(i, j int) bool { return edits[i].start > edits[j].start })
	for _, e := range edits {
		if e.start < 0 || e.end < e.start || e.end > len(content) {
			continue
		}
		content = content[:e.start] + e.text + content[e.end:]
	}
	return content
}

func validateEditedNuGet(result, sourceURL string) (string, error) {
	doc, err := parseNuGetConfig(result)
	if err != nil {
		return "", fmt.Errorf("生成的 NuGet.Config 无效: %w", err)
	}
	values := nugetSourceValues(doc)
	if len(values) == 0 {
		return "", fmt.Errorf("NuGet.Config 校验失败：未找到 nuget.org 包源")
	}
	for _, v := range values {
		if v != sourceURL {
			return "", fmt.Errorf("NuGet.Config 校验失败：nuget.org 包源地址未被正确写入")
		}
	}
	return result, nil
}

// insertIntoPackageSources appends a nuget.org add element to an existing
// <packageSources> section.
func insertIntoPackageSources(result string, openLoc, closeLoc []int, sourceURL, nl string) string {
	openTag := result[openLoc[0]:openLoc[1]]
	parentIndent, _, _ := lineContextAt(result, openLoc[0])
	addTag := buildNuGetAddTag(sourceURL)
	if isSelfClosingTag(openTag) {
		trimmedOpen := strings.TrimSpace(openTag)
		openTag = strings.TrimSuffix(trimmedOpen, "/>")
		openTag = strings.TrimRight(openTag, " \t") + ">"
		childIndent := parentIndent + "  "
		replacement := openTag + nl + childIndent + addTag + nl + parentIndent + "</packageSources>"
		return result[:openLoc[0]] + replacement + result[openLoc[1]:]
	}
	inner := result[openLoc[1]:closeLoc[0]]
	childIndent := firstLineIndent(inner)
	if childIndent == "" {
		childIndent = parentIndent + "  "
	}
	_, closeLineStart, closeAligned := lineContextAt(result, closeLoc[0])
	if closeAligned {
		insertion := childIndent + addTag + nl
		result = result[:closeLineStart] + insertion + result[closeLineStart:]
	} else {
		result = result[:closeLoc[0]] + nl + childIndent + addTag + nl + parentIndent + result[closeLoc[0]:]
	}
	return result
}

// insertPackageSources creates a <packageSources> section inside an existing
// <configuration> element.
func insertPackageSources(result, masked, sourceURL, nl string) (string, error) {
	addTag := buildNuGetAddTag(sourceURL)
	if selfLoc := nugetConfigSelfRe.FindStringIndex(masked); selfLoc != nil {
		parentIndent, _, _ := lineContextAt(result, selfLoc[0])
		raw := strings.TrimSpace(result[selfLoc[0]:selfLoc[1]])
		openTag := strings.TrimSuffix(raw, "/>")
		openTag = strings.TrimRight(openTag, " \t") + ">"
		childIndent := parentIndent + "  "
		replacement := openTag + nl +
			childIndent + "<packageSources>" + nl +
			childIndent + "  " + addTag + nl +
			childIndent + "</packageSources>" + nl +
			parentIndent + "</configuration>"
		result = result[:selfLoc[0]] + replacement + result[selfLoc[1]:]
		return result, nil
	}
	closes := nugetConfigCloseRe.FindAllStringIndex(masked, -1)
	if len(closes) == 0 {
		return "", fmt.Errorf("无法在 NuGet.Config 中定位 </configuration>")
	}
	closeLoc := closes[len(closes)-1]
	parentIndent, closeLineStart, closeAligned := lineContextAt(result, closeLoc[0])
	childIndent := parentIndent + "  "
	block := childIndent + "<packageSources>" + nl +
		childIndent + "  " + addTag + nl +
		childIndent + "</packageSources>" + nl
	if closeAligned {
		result = result[:closeLineStart] + block + result[closeLineStart:]
	} else {
		result = result[:closeLoc[0]] + nl + block + parentIndent + result[closeLoc[0]:]
	}
	return result, nil
}

// editNuGetSource sets the nuget.org package source in NuGet.Config content
// to sourceURL. Other package sources, attributes, comments and formatting
// are preserved.
func editNuGetSource(content, sourceURL string) (string, error) {
	sourceURL = strings.TrimSpace(sourceURL)
	if !validMirrorURL(sourceURL) {
		return "", fmt.Errorf("NuGet 镜像地址必须是有效的 http(s) URL")
	}
	bom, body := splitLeadingBOM(content)
	nl := "\n"
	if strings.Contains(body, "\r\n") {
		nl = "\r\n"
	}
	if strings.TrimSpace(body) == "" {
		result := `<?xml version="1.0" encoding="utf-8"?>` + nl +
			"<configuration>" + nl +
			"  <packageSources>" + nl +
			"    " + buildNuGetAddTag(sourceURL) + nl +
			"  </packageSources>" + nl +
			"</configuration>" + nl
		validated, err := validateEditedNuGet(result, sourceURL)
		if err != nil {
			return "", err
		}
		return bom + validated, nil
	}
	result := body
	masked := maskXMLComments(result)
	openLoc := nugetPackageSourcesOpenRe.FindStringIndex(masked)
	if openLoc == nil {
		updated, err := insertPackageSources(result, masked, sourceURL, nl)
		if err != nil {
			return "", err
		}
		validated, err := validateEditedNuGet(updated, sourceURL)
		if err != nil {
			return "", err
		}
		return bom + validated, nil
	}
	openTag := result[openLoc[0]:openLoc[1]]
	if isSelfClosingTag(openTag) {
		updated := insertIntoPackageSources(result, openLoc, nil, sourceURL, nl)
		validated, err := validateEditedNuGet(updated, sourceURL)
		if err != nil {
			return "", err
		}
		return bom + validated, nil
	}
	closeRel := nugetPackageSourcesCloseRe.FindStringIndex(masked[openLoc[1]:])
	if closeRel == nil {
		return "", fmt.Errorf("无法在 NuGet.Config 中定位 </packageSources>")
	}
	closeLoc := []int{openLoc[1] + closeRel[0], openLoc[1] + closeRel[1]}
	innerStart, innerEnd := openLoc[1], closeLoc[0]
	subMasked := masked[innerStart:innerEnd]
	matched := false
	var edits []textEdit
	for pos := 0; pos < len(subMasked); {
		loc := nugetAddOpenRe.FindStringIndex(subMasked[pos:])
		if loc == nil {
			break
		}
		tagStart, tagEnd := pos+loc[0], pos+loc[1]
		rawOpen := result[innerStart+tagStart : innerStart+tagEnd]
		fullEnd := tagEnd
		if !isSelfClosingTag(rawOpen) {
			if closeRel := nugetAddCloseRe.FindStringIndex(subMasked[tagEnd:]); closeRel != nil {
				fullEnd = tagEnd + closeRel[1]
			}
		}
		attrs := parseXMLAttrs(rawOpen)
		keyValue, hasKey := "", false
		var valueAttr *xmlAttrSpan
		for i := range attrs {
			switch attrs[i].name {
			case "key":
				keyValue, hasKey = attrs[i].value, true
			case "value":
				valueAttr = &attrs[i]
			}
		}
		if hasKey && strings.EqualFold(strings.TrimSpace(keyValue), nugetSourceKey) {
			matched = true
			absStart := innerStart + tagStart
			if valueAttr != nil {
				if valueAttr.value != xmlEscape(sourceURL) {
					edits = append(edits, textEdit{
						start: absStart + valueAttr.valueStart,
						end:   absStart + valueAttr.valueEnd,
						text:  xmlEscape(sourceURL),
					})
				}
			} else {
				closeIdx := len(rawOpen) - 1
				if closeIdx > 0 && rawOpen[closeIdx-1] == '/' {
					closeIdx--
				}
				prefix := strings.TrimRight(rawOpen[:closeIdx], " \t")
				replaced := prefix + ` value="` + xmlEscape(sourceURL) + `"` + rawOpen[closeIdx:]
				edits = append(edits, textEdit{start: absStart, end: absStart + len(rawOpen), text: replaced})
			}
		}
		if fullEnd <= pos {
			fullEnd = pos + 1
		}
		pos = fullEnd
	}
	if matched {
		updated := applyTextEdits(result, edits)
		validated, err := validateEditedNuGet(updated, sourceURL)
		if err != nil {
			return "", err
		}
		return bom + validated, nil
	}
	updated := insertIntoPackageSources(result, openLoc, closeLoc, sourceURL, nl)
	validated, err := validateEditedNuGet(updated, sourceURL)
	if err != nil {
		return "", err
	}
	return bom + validated, nil
}

// NewNuGetTarget creates the user-level NuGet.Config package source target.
func NewNuGetTarget(configPath string, client *http.Client) *Target {
	t := &Target{}
	t.Info = domain.ConfigTargetInfo{
		ID:          TargetNuGetConfig,
		Provider:    domain.ProviderDotnet,
		Name:        "NuGet 镜像配置",
		Description: "管理用户级 NuGet.Config 中 nuget.org 包源地址，切换为国内镜像以加速 NuGet 包还原。",
		Path:        configPath,
		Fields: []domain.ConfigField{
			{Key: "url", Label: "镜像源地址", Type: "url", Placeholder: DefaultNuGetSource, Required: true, Description: "NuGet v3 包源地址（通常以 index.json 结尾），写入 nuget.org 包源"},
		},
		Presets: nugetPresets,
		Notes: []string{
			"只修改 <packageSources> 中 key 为 nuget.org 的包源地址；其他自定义包源、包源认证与注释保持不变。",
			"NuGet 会合并机器级、用户级与项目级配置；项目目录中的 nuget.config 或 <clear /> 可能覆盖此设置。",
			"修改后需要重新执行 dotnet restore 才能使用新包源。",
		},
	}
	t.Read = func(ctx context.Context) (RawState, error) {
		if err := ctx.Err(); err != nil {
			return RawState{}, err
		}
		b, err := os.ReadFile(configPath)
		if err != nil {
			if os.IsNotExist(err) {
				return RawState{
					Values:  map[string]string{"url": DefaultNuGetSource},
					Origins: map[string]string{"url": "默认值（尚未创建 NuGet.Config）"},
					Exists:  false,
				}, nil
			}
			return RawState{}, fmt.Errorf("读取 %s 失败: %w", configPath, err)
		}
		doc, err := parseNuGetConfig(string(b))
		if err != nil {
			return RawState{}, err
		}
		raw := RawState{
			Values:  map[string]string{"url": DefaultNuGetSource},
			Origins: map[string]string{"url": "默认值（未配置 nuget.org 包源）"},
			Exists:  true,
		}
		values := nugetSourceValues(doc)
		if len(values) > 0 {
			raw.Values["url"] = values[len(values)-1]
			raw.Origins["url"] = configPath
			if len(values) > 1 {
				raw.Warnings = append(raw.Warnings, "检测到重复的 nuget.org 包源条目；应用配置会同步更新它们。")
			}
		}
		if nugetSourceDisabled(doc) {
			raw.Warnings = append(raw.Warnings, "nuget.org 包源当前在 disabledPackageSources 中被禁用，镜像配置不会生效；请先启用该包源。")
		}
		return raw, nil
	}
	t.PlanWrite = func(ctx context.Context, desired map[string]string) (*planner.Plan, error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		sourceURL := strings.TrimSpace(desired["url"])
		if !validMirrorURL(sourceURL) {
			return nil, fmt.Errorf("NuGet 镜像地址必须是有效的 http(s) URL")
		}
		current, err := t.Read(ctx)
		if err != nil {
			return nil, err
		}
		oldContent := ""
		exists := false
		if b, readErr := os.ReadFile(configPath); readErr == nil {
			oldContent = string(b)
			exists = true
		} else if !os.IsNotExist(readErr) {
			return nil, fmt.Errorf("读取 %s 失败: %w", configPath, readErr)
		}
		if exists {
			doc, parseErr := parseNuGetConfig(oldContent)
			if parseErr != nil {
				return nil, parseErr
			}
			values := nugetSourceValues(doc)
			if len(values) == 0 {
				if sourceURL == DefaultNuGetSource {
					return nil, fmt.Errorf("配置没有变化")
				}
			} else {
				allMatch := true
				for _, v := range values {
					if v != sourceURL {
						allMatch = false
						break
					}
				}
				if allMatch {
					return nil, fmt.Errorf("配置没有变化")
				}
			}
		} else if sourceURL == DefaultNuGetSource {
			return nil, fmt.Errorf("配置没有变化")
		}
		newContent, err := editNuGetSource(oldContent, sourceURL)
		if err != nil {
			return nil, err
		}
		if exists && newContent == oldContent {
			return nil, fmt.Errorf("配置没有变化")
		}
		return fileEditPlan(domain.ProviderDotnet, configPath,
			"应用 NuGet 镜像配置",
			fmt.Sprintf("更新 %s 中的 nuget.org 包源地址", configPath),
			[]byte(newContent), current.Warnings, []domain.PlanStep{
				planner.Step("更新 NuGet 包源", "config", configPath, "low", fmt.Sprintf("nuget.org: %q → %q", current.Values["url"], sourceURL)),
			}), nil
	}
	t.Test = func(ctx context.Context, values map[string]string) domain.ConnectivityResult {
		sourceURL := strings.TrimSpace(values["url"])
		if sourceURL == "" {
			sourceURL = DefaultNuGetSource
		}
		if !validMirrorURL(sourceURL) {
			return domain.ConnectivityResult{TargetID: TargetNuGetConfig, TestedAt: time.Now(), Message: "NuGet 镜像地址不是有效的 http(s) URL"}
		}
		return TestHTTP(ctx, client, TargetNuGetConfig, sourceURL)
	}
	return t
}
