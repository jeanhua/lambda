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
	TargetGoEnv         = "go.env"
	TargetNPMUser       = "npm.user"
	TargetCargoUser     = "cargo.user"
	TargetCargoManaged  = "cargo.managed"
	TargetMavenSettings = "maven.settings"

	DefaultNPMRegistry = "https://registry.npmjs.org/"
)

var npmPresets = []domain.ConfigPreset{
	{ID: "official", Name: "npm 官方源", Description: "registry.npmjs.org", Values: map[string]string{"registry": DefaultNPMRegistry}, Recommended: false},
	{ID: "npmmirror", Name: "npmmirror 镜像", Description: "国内常用的 npm 镜像", Values: map[string]string{"registry": "https://registry.npmmirror.com/"}, Recommended: true},
	{ID: "tencent", Name: "腾讯云镜像", Description: "腾讯云 npm 镜像", Values: map[string]string{"registry": "https://mirrors.cloud.tencent.com/npm/"}},
	{ID: "huawei", Name: "华为云镜像", Description: "华为云 npm 镜像", Values: map[string]string{"registry": "https://repo.huaweicloud.com/repository/npm/"}},
}

// NewNPMTarget creates the ~/.npmrc target for registry, proxy, prefix and cache configuration.
func NewNPMTarget(npmrcPath string, client *http.Client) *Target {
	t := &Target{}
	t.Info = domain.ConfigTargetInfo{
		ID:          TargetNPMUser,
		Provider:    domain.ProviderNode,
		Name:        "npm 用户配置",
		Description: "管理 npm registry、代理、全局安装目录与缓存目录，保留文件中其他配置（包括认证信息）。",
		Path:        npmrcPath,
		Fields: []domain.ConfigField{
			{Key: "registry", Label: "Registry 镜像地址", Type: "url", Placeholder: DefaultNPMRegistry, Required: true, Description: "npm install 使用的包注册表地址"},
			{Key: "proxy", Label: "HTTP 代理", Type: "text", Placeholder: "http://127.0.0.1:7890", Description: "可选；留空表示移除该配置"},
			{Key: "https-proxy", Label: "HTTPS 代理", Type: "text", Placeholder: "http://127.0.0.1:7890", Description: "可选；留空表示移除该配置"},
			{Key: "prefix", Label: "全局安装目录（prefix）", Type: "text", Placeholder: "例如 /home/user/.npm-global", Description: "npm install -g 安装工具的目标目录；留空使用 npm 默认值"},
			{Key: "cache", Label: "缓存目录（cache）", Type: "text", Placeholder: "例如 /home/user/.npm-cache", Description: "npm 下载缓存目录；留空使用 npm 默认值"},
		},
		Presets: npmPresets,
		Notes: []string{
			"修改的是用户级 .npmrc；项目级 .npmrc 和环境变量仍然可能覆盖这些值。",
			"不会读取、修改或导出 //registry/:_authToken 等认证条目。",
		},
	}
	t.Read = func(ctx context.Context) (RawState, error) {
		b, err := os.ReadFile(npmrcPath)
		if err != nil {
			if os.IsNotExist(err) {
				return RawState{
					Values:  map[string]string{"registry": DefaultNPMRegistry, "proxy": "", "https-proxy": "", "prefix": "", "cache": ""},
					Origins: map[string]string{"registry": "默认值（尚未创建 .npmrc）"},
					Exists:  false,
				}, nil
			}
			return RawState{}, fmt.Errorf("读取 %s 失败: %w", npmrcPath, err)
		}
		vals := map[string]string{"registry": DefaultNPMRegistry, "proxy": "", "https-proxy": "", "prefix": "", "cache": ""}
		origins := map[string]string{"registry": "默认值"}
		for _, line := range splitLinesKeepEnds(string(b)) {
			key, value, ok := parseKeyValueLine(stripLineEnding(line), "=")
			if !ok {
				continue
			}
			if _, tracked := vals[key]; tracked {
				vals[key] = value
				origins[key] = npmrcPath
			}
		}
		return RawState{Values: vals, Origins: origins, Exists: true}, nil
	}
	t.PlanWrite = func(ctx context.Context, desired map[string]string) (*planner.Plan, error) {
		registry := strings.TrimSpace(desired["registry"])
		if !ValidHTTPURL(registry) {
			return nil, fmt.Errorf("registry 必须是 http(s) 地址")
		}
		for _, k := range []string{"proxy", "https-proxy"} {
			v := strings.TrimSpace(desired[k])
			if v != "" && !ValidHTTPURL(v) {
				return nil, fmt.Errorf("%s 必须是 http(s) 地址或留空", k)
			}
		}
		current, err := t.Read(ctx)
		if err != nil {
			return nil, err
		}
		oldContent := ""
		if b, err := os.ReadFile(npmrcPath); err == nil {
			oldContent = string(b)
		}
		var updates []KeyUpdate
		var changed []string
		for _, key := range []string{"registry", "proxy", "https-proxy"} {
			want := strings.TrimSpace(desired[key])
			have := strings.TrimSpace(current.Values[key])
			if want == have {
				continue
			}
			changed = append(changed, key)
			if want == "" {
				updates = append(updates, KeyUpdate{Key: key, Value: nil})
			} else {
				updates = append(updates, KeyUpdate{Key: key, Value: strPtr(want)})
			}
		}
		for _, key := range []string{"prefix", "cache"} {
			raw, provided := desired[key]
			if !provided {
				continue
			}
			want := strings.TrimSpace(raw)
			if want != "" {
				if strings.ContainsAny(want, "\r\n\x00") {
					return nil, fmt.Errorf("%s 不能包含换行或空字符", key)
				}
				if !filepath.IsAbs(want) {
					return nil, fmt.Errorf("%s 必须是绝对路径或留空", key)
				}
				want = filepath.Clean(want)
			}
			have := strings.TrimSpace(current.Values[key])
			if want == have {
				continue
			}
			changed = append(changed, key)
			if want == "" {
				updates = append(updates, KeyUpdate{Key: key, Value: nil})
			} else {
				updates = append(updates, KeyUpdate{Key: key, Value: strPtr(want)})
			}
		}
		if len(changed) == 0 {
			return nil, fmt.Errorf("配置没有变化")
		}
		newContent := UpdateKeyValueLines(oldContent, updates)
		// Validate that our editor did not accidentally corrupt tracked values.
		steps := make([]domain.PlanStep, 0, len(changed))
		for _, key := range changed {
			steps = append(steps, planner.Step(
				fmt.Sprintf("更新 %s", key),
				"config",
				npmrcPath,
				"low",
				fmt.Sprintf("%s: %q → %q", key, current.Values[key], strings.TrimSpace(desired[key])),
			))
		}
		hasMirror := false
		hasDir := false
		for _, key := range changed {
			if key == "prefix" || key == "cache" {
				hasDir = true
			} else {
				hasMirror = true
			}
		}
		title := "修改 npm 配置"
		if hasMirror && !hasDir {
			title = "应用 npm 镜像配置"
		} else if hasDir && !hasMirror {
			title = "应用 npm 目录配置"
		}
		return fileEditPlan(domain.ProviderNode, npmrcPath,
			title,
			fmt.Sprintf("更新 %s 中的 %s", npmrcPath, strings.Join(changed, "、")),
			[]byte(newContent), nil, steps), nil
	}
	t.Test = func(ctx context.Context, values map[string]string) domain.ConnectivityResult {
		registry := strings.TrimSpace(values["registry"])
		if registry == "" {
			registry = DefaultNPMRegistry
		}
		if !ValidHTTPURL(registry) {
			return domain.ConnectivityResult{TargetID: TargetNPMUser, TestedAt: time.Now(), Message: "registry 不是有效的 http(s) 地址"}
		}
		endpoint := strings.TrimRight(registry, "/") + "/-/ping"
		return TestHTTP(ctx, client, TargetNPMUser, endpoint)
	}
	return t
}
