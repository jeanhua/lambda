package config

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/jeanhua/lambda/internal/domain"
	"github.com/jeanhua/lambda/internal/planner"
)

const (
	// TargetGradleInit manages Lambda's Gradle init script that rewrites Maven
	// Central repository URLs to a faster mirror.
	TargetGradleInit = "gradle.init"
)

var gradlePresets = []domain.ConfigPreset{
	{ID: "official", Name: "Maven Central 官方源", Description: "移除 Lambda 托管脚本，直接访问 Maven Central", Values: map[string]string{"url": ""}},
	{ID: "aliyun", Name: "阿里云 Maven 镜像", Description: "https://maven.aliyun.com/repository/public", Values: map[string]string{"url": "https://maven.aliyun.com/repository/public"}, Recommended: true},
	{ID: "tencent", Name: "腾讯云 Maven 镜像", Description: "https://mirrors.cloud.tencent.com/nexus/repository/maven-public/", Values: map[string]string{"url": "https://mirrors.cloud.tencent.com/nexus/repository/maven-public/"}},
	{ID: "huawei", Name: "华为云 Maven 镜像", Description: "https://repo.huaweicloud.com/repository/maven/", Values: map[string]string{"url": "https://repo.huaweicloud.com/repository/maven/"}},
}

var gradleMirrorURLRe = regexp.MustCompile(`lambdaMirrorUrl\s*=\s*new\s+URI\(\s*'((?:[^'\\]|\\.)*)'\s*\)`)

// validGradleMirrorURL validates that raw is an absolute HTTP(S) URI that
// Java's URI parser (used by the generated init script) will accept. Relying
// on a prefix check alone would allow characters such as spaces or backslashes
// that make every Gradle invocation fail with URISyntaxException.
func validGradleMirrorURL(raw string) bool {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return false
	}
	for _, r := range raw {
		if r <= 0x20 || r == 0x7f || strings.ContainsRune("\\|^`\"<>{}", r) {
			return false
		}
	}
	u, err := url.Parse(raw)
	if err != nil || u.Opaque != "" || u.Host == "" {
		return false
	}
	return u.Scheme == "http" || u.Scheme == "https"
}

func escapeGroovySingle(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `'`, `\'`)
	return s
}

func unescapeGroovySingle(s string) string {
	var b strings.Builder
	escaped := false
	for _, r := range s {
		if escaped {
			b.WriteRune(r)
			escaped = false
			continue
		}
		if r == '\\' {
			escaped = true
			continue
		}
		b.WriteRune(r)
	}
	if escaped {
		b.WriteByte('\\')
	}
	return b.String()
}

func buildGradleMirrorScript(mirrorURL string) string {
	escaped := escapeGroovySingle(mirrorURL)
	return `// Managed by Lambda Toolchain Manager. Changes to this file may be overwritten.
// Rewrites Maven Central repository URLs to the mirror selected in Lambda.
def lambdaMirrorUrl = new URI('` + escaped + `')

def lambdaRewriteCentral = { repo ->
    if (repo instanceof org.gradle.api.artifacts.repositories.MavenArtifactRepository) {
        def current = repo.url == null ? '' : repo.url.toString()
        if (current.startsWith('https://repo.maven.apache.org/maven2') || current.startsWith('https://repo1.maven.org/maven2')) {
            repo.url = lambdaMirrorUrl
        }
    }
}

gradle.beforeSettings { settings ->
    settings.pluginManagement.repositories.all(lambdaRewriteCentral)
    try {
        settings.dependencyResolutionManagement.repositories.all(lambdaRewriteCentral)
    } catch (Throwable ignored) {
        // Gradle versions before 6.8 have no settings-level dependency repositories.
    }
}

gradle.beforeProject { project ->
    project.buildscript.repositories.all(lambdaRewriteCentral)
    project.repositories.all(lambdaRewriteCentral)
}
`
}

func readGradleMirrorURL(content string) (string, bool) {
	m := gradleMirrorURLRe.FindStringSubmatch(content)
	if len(m) != 2 {
		return "", false
	}
	return unescapeGroovySingle(m[1]), true
}

// NewGradleInitTarget creates the Gradle user init script mirror target. Only
// Lambda's dedicated lambda-repositories.gradle file is managed.
func NewGradleInitTarget(path string, client *http.Client) *Target {
	t := &Target{}
	t.Info = domain.ConfigTargetInfo{
		ID:          TargetGradleInit,
		Provider:    domain.ProviderGradle,
		Name:        "Gradle 镜像配置",
		Description: "通过独立的 Gradle 初始化脚本，将 Maven Central 仓库地址重写到所选镜像，加速依赖与插件下载。",
		Path:        path,
		Fields: []domain.ConfigField{
			{Key: "url", Label: "镜像地址", Type: "url", Placeholder: "https://maven.aliyun.com/repository/public", Description: "留空表示移除 Lambda 托管脚本，恢复直连 Maven Central"},
		},
		Presets: gradlePresets,
		Notes: []string{
			"仅管理 Lambda 专用的初始化脚本，不会修改 build.gradle 或 settings.gradle 中的其他仓库（如 Google、JetBrains）。",
			"脚本支持 Gradle 6.0 及以上版本；对 Maven Central 的仓库地址进行重写，保留其他仓库与 content 过滤配置。",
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
					Values:  map[string]string{"url": ""},
					Origins: map[string]string{"url": "默认值（尚未创建 Gradle 初始化脚本）"},
					Exists:  false,
				}, nil
			}
			return RawState{}, fmt.Errorf("读取 %s 失败: %w", path, err)
		}
		raw := RawState{
			Values:  map[string]string{"url": ""},
			Origins: map[string]string{"url": "Maven Central（未配置镜像）"},
			Exists:  true,
		}
		if url, ok := readGradleMirrorURL(string(b)); ok && url != "" {
			raw.Values["url"] = url
			raw.Origins["url"] = path
		} else if !ok {
			raw.Origins["url"] = "未识别（文件由其他工具管理）"
			raw.Warnings = append(raw.Warnings, "现有 Gradle 初始化脚本未包含 Lambda 镜像声明；应用配置时会覆盖该文件。")
		}
		return raw, nil
	}
	t.PlanWrite = func(ctx context.Context, desired map[string]string) (*planner.Plan, error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		url := strings.TrimSpace(desired["url"])
		if url != "" && !validGradleMirrorURL(url) {
			return nil, fmt.Errorf("镜像地址必须是有效的 http(s) URL")
		}
		if _, err := t.Read(ctx); err != nil {
			return nil, err
		}
		oldContent := ""
		exists := false
		if b, readErr := os.ReadFile(path); readErr == nil {
			oldContent = string(b)
			exists = true
		} else if !os.IsNotExist(readErr) {
			return nil, fmt.Errorf("读取 %s 失败: %w", path, readErr)
		}
		if url == "" {
			if !exists {
				return nil, fmt.Errorf("配置没有变化")
			}
			return fileDeletePlan(domain.ProviderGradle, path,
				"移除 Gradle 镜像配置",
				fmt.Sprintf("删除 Lambda 托管的 Gradle 初始化脚本 %s，恢复直连 Maven Central。", path), nil, nil), nil
		}
		newContent := buildGradleMirrorScript(url)
		if exists && newContent == oldContent {
			return nil, fmt.Errorf("配置没有变化")
		}
		return fileEditPlan(domain.ProviderGradle, path,
			"应用 Gradle 镜像配置",
			fmt.Sprintf("写入 Gradle 初始化脚本 %s，将 Maven Central 重写到 %s。", path, url),
			[]byte(newContent), nil, []domain.PlanStep{
				planner.Step("写入 Gradle 镜像初始化脚本", "config", path, "low", "镜像地址："+url),
			}), nil
	}
	t.Test = func(ctx context.Context, values map[string]string) domain.ConnectivityResult {
		url := strings.TrimSpace(values["url"])
		if url == "" {
			return domain.ConnectivityResult{TargetID: TargetGradleInit, TestedAt: time.Now(), Message: "当前未配置镜像，将直连 Maven Central", Reachable: true, Endpoint: "https://repo.maven.apache.org/maven2/"}
		}
		if !validGradleMirrorURL(url) {
			return domain.ConnectivityResult{TargetID: TargetGradleInit, TestedAt: time.Now(), Message: "镜像地址不是有效的 http(s) URL"}
		}
		return TestHTTP(ctx, client, TargetGradleInit, url)
	}
	return t
}
