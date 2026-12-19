package config

import (
	"bytes"
	"context"
	"encoding/xml"
	"fmt"
	"net/http"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/jeanhua/lambda/internal/domain"
	"github.com/jeanhua/lambda/internal/planner"
)

const mavenMirrorID = "lambda-mirror"

var mavenPresets = []domain.ConfigPreset{
	{ID: "official", Name: "Maven Central 官方源", Description: "移除 Lambda 托管镜像，直接使用中央仓库", Values: map[string]string{"url": ""}},
	{ID: "aliyun", Name: "阿里云 Maven 镜像", Description: "https://maven.aliyun.com/repository/public", Values: map[string]string{"url": "https://maven.aliyun.com/repository/public"}, Recommended: true},
	{ID: "tencent", Name: "腾讯云 Maven 镜像", Description: "https://mirrors.cloud.tencent.com/nexus/repository/maven-public/", Values: map[string]string{"url": "https://mirrors.cloud.tencent.com/nexus/repository/maven-public/"}},
	{ID: "huawei", Name: "华为云 Maven 镜像", Description: "https://repo.huaweicloud.com/repository/maven/", Values: map[string]string{"url": "https://repo.huaweicloud.com/repository/maven/"}},
}

type mavenSettingsXML struct {
	XMLName xml.Name      `xml:"settings"`
	Mirrors []mavenMirror `xml:"mirrors>mirror"`
}

type mavenMirror struct {
	ID       string `xml:"id"`
	Name     string `xml:"name"`
	URL      string `xml:"url"`
	MirrorOf string `xml:"mirrorOf"`
}

var (
	mavenMirrorBlockRe = regexp.MustCompile(`(?s)<mirror(?:\s[^>]*)?>.*?</mirror>`)
	mavenIDRe          = regexp.MustCompile(`(?s)<id>\s*([^<]*?)\s*</id>`)
)

func parseMavenSettings(content string) ([]mavenMirror, error) {
	if strings.TrimSpace(content) == "" {
		return nil, nil
	}
	var doc mavenSettingsXML
	if err := xml.Unmarshal([]byte(content), &doc); err != nil {
		return nil, fmt.Errorf("解析 Maven settings.xml 失败: %w", err)
	}
	return doc.Mirrors, nil
}

func xmlEscape(s string) string {
	var buf bytes.Buffer
	_ = xml.EscapeText(&buf, []byte(s))
	return buf.String()
}

func buildMavenMirrorBlock(url, indent, nl string) string {
	lines := []string{
		indent + "<mirror>",
		indent + "  <id>" + mavenMirrorID + "</id>",
		indent + "  <name>Lambda Managed Mirror</name>",
		indent + "  <url>" + xmlEscape(url) + "</url>",
		indent + "  <mirrorOf>central</mirrorOf>",
		indent + "</mirror>",
	}
	return strings.Join(lines, nl) + nl
}

// editMavenMirror inserts, updates or removes the Lambda-managed mirror.
func editMavenMirror(content, mirrorURL string) (string, error) {
	mirrorURL = strings.TrimSpace(mirrorURL)
	if mirrorURL != "" && !ValidHTTPURL(mirrorURL) {
		return "", fmt.Errorf("Maven 镜像地址必须是 http(s) URL")
	}
	nl := "\n"
	if strings.Contains(content, "\r\n") {
		nl = "\r\n"
	}
	if strings.TrimSpace(content) == "" {
		if mirrorURL == "" {
			return content, nil
		}
		content = "<?xml version=\"1.0\" encoding=\"UTF-8\"?>" + nl +
			"<settings xmlns=\"http://maven.apache.org/SETTINGS/1.0.0\"" + nl +
			"          xmlns:xsi=\"http://www.w3.org/2001/XMLSchema-instance\"" + nl +
			"          xsi:schemaLocation=\"http://maven.apache.org/SETTINGS/1.0.0 https://maven.apache.org/xsd/settings-1.0.0.xsd\">" + nl +
			"  <mirrors>" + nl +
			"  </mirrors>" + nl +
			"</settings>" + nl
	}

	result := content
	// Locate an existing lambda-mirror block.
	matches := mavenMirrorBlockRe.FindAllStringIndex(content, -1)
	replaced := false
	for _, loc := range matches {
		block := content[loc[0]:loc[1]]
		idMatch := mavenIDRe.FindStringSubmatch(block)
		if len(idMatch) < 2 || strings.TrimSpace(idMatch[1]) != mavenMirrorID {
			continue
		}
		// Expand to the start of the line to preserve indentation.
		lineStart := loc[0]
		for lineStart > 0 && content[lineStart-1] != '\n' {
			lineStart--
		}
		prefix := content[lineStart:loc[0]]
		if strings.TrimSpace(prefix) != "" {
			lineStart = loc[0]
			prefix = ""
		}
		// Expand to include the trailing newline after the block.
		lineEnd := loc[1]
		if lineEnd < len(content) && content[lineEnd] == '\r' {
			lineEnd++
		}
		if lineEnd < len(content) && content[lineEnd] == '\n' {
			lineEnd++
		}
		replacement := ""
		if mirrorURL != "" {
			replacement = buildMavenMirrorBlock(mirrorURL, prefix, nl)
		}
		result = result[:lineStart] + replacement + result[lineEnd:]
		replaced = true
		break
	}

	if !replaced && mirrorURL != "" {
		blockFor := func(indent string) string { return buildMavenMirrorBlock(mirrorURL, indent, nl) }
		// Find <mirrors> ... </mirrors> or self-closing <mirrors/>.
		mirrorsOpen := regexp.MustCompile(`<mirrors\s*>`)
		mirrorsSelf := regexp.MustCompile(`<mirrors\s*/>`)
		switch {
		case mirrorsOpen.MatchString(result):
			loc := mirrorsOpen.FindStringIndex(result)
			// Determine indentation of the opening tag line.
			lineStart := loc[0]
			for lineStart > 0 && result[lineStart-1] != '\n' {
				lineStart--
			}
			indent := result[lineStart:loc[0]]
			if strings.TrimSpace(indent) != "" {
				indent = ""
			}
			insert := nl + blockFor(indent+"  ")
			// If the opening tag is followed by spaces and newline, drop that newline.
			after := loc[1]
			if after < len(result) && result[after] == '\r' {
				after++
			}
			if after < len(result) && result[after] == '\n' {
				after++
			}
			result = result[:loc[1]] + insert + result[after:]
		case mirrorsSelf.MatchString(result):
			loc := mirrorsSelf.FindStringIndex(result)
			lineStart := loc[0]
			for lineStart > 0 && result[lineStart-1] != '\n' {
				lineStart--
			}
			indent := result[lineStart:loc[0]]
			if strings.TrimSpace(indent) != "" {
				indent = ""
			}
			replacement := "<mirrors>" + nl + blockFor(indent+"  ") + indent + "</mirrors>"
			result = result[:loc[0]] + replacement + result[loc[1]:]
		default:
			endIdx := strings.LastIndex(result, "</settings>")
			if endIdx < 0 {
				return "", fmt.Errorf("无法在 settings.xml 中定位 </settings>")
			}
			lineStart := endIdx
			for lineStart > 0 && result[lineStart-1] != '\n' {
				lineStart--
			}
			indent := result[lineStart:endIdx]
			if strings.TrimSpace(indent) != "" {
				indent = ""
			}
			insert := indent + "  <mirrors>" + nl + blockFor(indent+"    ") + indent + "  </mirrors>" + nl
			result = result[:lineStart] + insert + result[lineStart:]
		}
	}

	// Validate XML and ensure the expected mirror state.
	mirrors, err := parseMavenSettings(result)
	if err != nil {
		return "", fmt.Errorf("生成的 settings.xml 无效: %w", err)
	}
	foundURL := ""
	for _, m := range mirrors {
		if strings.TrimSpace(m.ID) == mavenMirrorID {
			foundURL = strings.TrimSpace(m.URL)
		}
	}
	if mirrorURL != "" && foundURL != mirrorURL {
		return "", fmt.Errorf("settings.xml 校验失败：未找到已写入的 lambda-mirror")
	}
	if mirrorURL == "" && foundURL != "" {
		return "", fmt.Errorf("settings.xml 校验失败：lambda-mirror 未被移除")
	}
	return result, nil
}

// NewMavenTarget creates the Maven user settings.xml mirror target.
func NewMavenTarget(settingsPath string, client *http.Client) *Target {
	t := &Target{}
	t.Info = domain.ConfigTargetInfo{
		ID:          TargetMavenSettings,
		Provider:    domain.ProviderJava,
		Name:        "Maven 镜像配置",
		Description: "在用户 settings.xml 中维护 lambda-mirror 镜像条目，用于加速 Maven Central 依赖下载。",
		Path:        settingsPath,
		Fields: []domain.ConfigField{
			{Key: "url", Label: "镜像地址", Type: "url", Placeholder: "https://maven.aliyun.com/repository/public", Description: "留空表示移除 Lambda 托管镜像，恢复直连 Maven Central"},
		},
		Presets: mavenPresets,
		Notes: []string{
			"只修改 id 为 lambda-mirror 的镜像条目，其他镜像、服务器和 profile 配置保持不变。",
			"settings.xml 中若存在 mirrorOf 为 * 的其他镜像，Maven 的匹配优先级可能与预期不同。",
		},
	}
	t.Read = func(ctx context.Context) (RawState, error) {
		b, err := os.ReadFile(settingsPath)
		if err != nil {
			if os.IsNotExist(err) {
				return RawState{Values: map[string]string{"url": ""}, Origins: map[string]string{"url": "默认值（尚未创建 settings.xml）"}, Exists: false}, nil
			}
			return RawState{}, fmt.Errorf("读取 %s 失败: %w", settingsPath, err)
		}
		mirrors, err := parseMavenSettings(string(b))
		if err != nil {
			return RawState{}, err
		}
		raw := RawState{
			Values:  map[string]string{"url": ""},
			Origins: map[string]string{"url": "Maven Central（未配置 lambda-mirror）"},
			Exists:  true,
		}
		for _, m := range mirrors {
			if strings.TrimSpace(m.ID) == mavenMirrorID {
				raw.Values["url"] = strings.TrimSpace(m.URL)
				raw.Origins["url"] = settingsPath
				if strings.TrimSpace(m.URL) == "" {
					raw.Values["url"] = ""
				}
			} else if strings.Contains(m.MirrorOf, "*") || strings.Contains(m.MirrorOf, "central") {
				raw.Warnings = append(raw.Warnings, fmt.Sprintf("检测到其他中央仓库镜像 %q（mirrorOf=%s），可能影响生效结果。", m.ID, m.MirrorOf))
			}
		}
		return raw, nil
	}
	t.PlanWrite = func(ctx context.Context, desired map[string]string) (*planner.Plan, error) {
		url := strings.TrimSpace(desired["url"])
		oldContent := ""
		if b, err := os.ReadFile(settingsPath); err == nil {
			oldContent = string(b)
		}
		newContent, err := editMavenMirror(oldContent, url)
		if err != nil {
			return nil, err
		}
		if newContent == oldContent {
			return nil, fmt.Errorf("配置没有变化")
		}
		stepDesc := "移除 lambda-mirror 镜像条目，恢复直连 Maven Central。"
		if url != "" {
			stepDesc = "写入 lambda-mirror 镜像地址：" + url
		}
		return fileEditPlan(domain.ProviderJava, settingsPath, "应用 Maven 镜像配置", "更新 settings.xml 中的 lambda-mirror", []byte(newContent), nil, []domain.PlanStep{
			planner.Step("更新 Maven 镜像条目", "config", settingsPath, "low", stepDesc),
		}), nil
	}
	t.Test = func(ctx context.Context, values map[string]string) domain.ConnectivityResult {
		url := strings.TrimSpace(values["url"])
		if url == "" {
			return domain.ConnectivityResult{TargetID: TargetMavenSettings, TestedAt: time.Now(), Message: "当前未配置镜像，将直连 Maven Central", Reachable: true, Endpoint: "https://repo.maven.apache.org/maven2/"}
		}
		if !ValidHTTPURL(url) {
			return domain.ConnectivityResult{TargetID: TargetMavenSettings, TestedAt: time.Now(), Message: "镜像地址不是有效的 http(s) URL"}
		}
		return TestHTTP(ctx, client, TargetMavenSettings, url)
	}
	return t
}
