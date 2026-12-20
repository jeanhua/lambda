package config

import (
	"context"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/jeanhua/lambda/internal/domain"
	"github.com/jeanhua/lambda/internal/planner"
)

const (
	// TargetPubMirror manages Dart pub and Flutter storage mirror environment
	// variables (PUB_HOSTED_URL and FLUTTER_STORAGE_BASE_URL).
	TargetPubMirror = "pub.mirror"
	// DefaultPubHostedURL is the official Dart pub package repository.
	DefaultPubHostedURL = "https://pub.dev"
)

var pubEnvKeys = []string{"PUB_HOSTED_URL", "FLUTTER_STORAGE_BASE_URL"}

var pubMirrorPresets = []domain.ConfigPreset{
	{ID: "official", Name: "官方源", Description: "pub.dev + storage.googleapis.com（不设置环境变量）", Values: map[string]string{"PUB_HOSTED_URL": "", "FLUTTER_STORAGE_BASE_URL": ""}},
	{ID: "flutter-io-cn", Name: "Flutter 中国社区镜像", Description: "pub.flutter-io.cn + storage.flutter-io.cn", Values: map[string]string{"PUB_HOSTED_URL": "https://pub.flutter-io.cn", "FLUTTER_STORAGE_BASE_URL": "https://storage.flutter-io.cn"}, Recommended: true},
	{ID: "tuna", Name: "清华 TUNA 镜像", Description: "mirrors.tuna.tsinghua.edu.cn", Values: map[string]string{"PUB_HOSTED_URL": "https://mirrors.tuna.tsinghua.edu.cn/dart-pub", "FLUTTER_STORAGE_BASE_URL": "https://mirrors.tuna.tsinghua.edu.cn/flutter"}},
	{ID: "sjtu", Name: "上海交大 SJTU 镜像", Description: "mirror.sjtu.edu.cn", Values: map[string]string{"PUB_HOSTED_URL": "https://mirror.sjtu.edu.cn/dart-pub", "FLUTTER_STORAGE_BASE_URL": "https://mirror.sjtu.edu.cn/flutter"}},
	{ID: "ustc", Name: "中科大 USTC 镜像", Description: "mirrors.ustc.edu.cn", Values: map[string]string{"PUB_HOSTED_URL": "https://mirrors.ustc.edu.cn/dart-pub", "FLUTTER_STORAGE_BASE_URL": "https://mirrors.ustc.edu.cn/flutter"}},
}

// PubEnvHooks lets the pub mirror target read the effective user environment
// and update user-level environment variables through the hosting engine.
type PubEnvHooks struct {
	Getenv        func(string) string
	UpdateUserEnv func(ctx context.Context, set map[string]string, unset []string, reason string) ([]string, error)
}

func validatePubMirrorURL(key, value string) error {
	value = strings.TrimSpace(value)
	if value == "" {
		return nil
	}
	if !validMirrorURL(value) {
		return fmt.Errorf("%s 必须是 http(s) 地址或留空", key)
	}
	return nil
}

func validatePubDesired(values map[string]string) error {
	for _, key := range pubEnvKeys {
		if err := validatePubMirrorURL(key, values[key]); err != nil {
			return err
		}
	}
	return nil
}

// NewPubTarget creates the pub mirror configuration target. The optional
// hooks connect it to Lambda's effective environment and user-level
// environment updater; without an updater the target is read-only and
// PlanWrite reports a clear error when a change is needed.
func NewPubTarget(client *http.Client, hooks ...PubEnvHooks) *Target {
	var hook PubEnvHooks
	if len(hooks) > 0 {
		hook = hooks[0]
	}
	envValue := func(key string) string {
		if hook.Getenv == nil {
			return ""
		}
		return strings.TrimSpace(hook.Getenv(key))
	}
	t := &Target{}
	t.Info = domain.ConfigTargetInfo{
		ID:          TargetPubMirror,
		Provider:    domain.ProviderFlutter,
		Name:        "pub / Flutter 镜像配置",
		Description: "通过用户环境变量管理 Dart pub 包源与 Flutter 资源下载镜像，加速依赖获取和 Flutter 引擎产物下载。",
		Fields: []domain.ConfigField{
			{Key: "PUB_HOSTED_URL", Label: "pub 包源地址（PUB_HOSTED_URL）", Type: "url", Placeholder: DefaultPubHostedURL, Description: "dart pub / flutter pub 使用的包仓库地址；留空使用官方 pub.dev"},
			{Key: "FLUTTER_STORAGE_BASE_URL", Label: "Flutter 存储镜像（FLUTTER_STORAGE_BASE_URL）", Type: "url", Placeholder: "https://storage.flutter-io.cn", Description: "Flutter SDK 与引擎产物下载地址；留空使用官方存储"},
		},
		Presets: pubMirrorPresets,
		Notes: []string{
			"通过当前用户环境变量 PUB_HOSTED_URL 与 FLUTTER_STORAGE_BASE_URL 配置，对所有 Flutter 和 Dart 安装生效，不修改系统级环境变量。",
			"留空某一项表示清除对应的用户环境变量并恢复官方地址；终端、IDE 与正在运行的 Dart 工具需要重新启动后才能读取新值。",
			"修改前会自动备份环境变量，可随时回滚；此配置不修改项目内的 pubspec.yaml 或 package_config.json。",
		},
	}
	t.Read = func(ctx context.Context) (RawState, error) {
		if err := ctx.Err(); err != nil {
			return RawState{}, err
		}
		values := map[string]string{}
		origins := map[string]string{}
		exists := false
		for _, key := range pubEnvKeys {
			v := envValue(key)
			values[key] = v
			if v != "" {
				exists = true
				origins[key] = "环境变量"
			} else {
				origins[key] = "默认值（官方源）"
			}
		}
		return RawState{Values: values, Origins: origins, Exists: exists}, nil
	}
	t.PlanWrite = func(ctx context.Context, desired map[string]string) (*planner.Plan, error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		want := map[string]string{}
		current := map[string]string{}
		for _, key := range pubEnvKeys {
			current[key] = envValue(key)
			if raw, ok := desired[key]; ok {
				want[key] = strings.TrimSpace(raw)
			} else {
				want[key] = current[key]
			}
		}
		if err := validatePubDesired(want); err != nil {
			return nil, err
		}
		envSet := map[string]string{}
		var envUnset []string
		var steps []domain.PlanStep
		var changedKeys []string
		for _, key := range pubEnvKeys {
			old := current[key]
			next := want[key]
			if old == next {
				continue
			}
			changedKeys = append(changedKeys, key)
			if next == "" {
				envUnset = append(envUnset, key)
				steps = append(steps, planner.Step(
					"清除用户环境变量 "+key,
					"env",
					key,
					"low",
					fmt.Sprintf("移除当前用户环境变量 %s（原值 %q），恢复官方源。", key, old),
				))
			} else {
				envSet[key] = next
				steps = append(steps, planner.Step(
					"设置用户环境变量 "+key,
					"env",
					key+"="+next,
					"low",
					fmt.Sprintf("%s: %q → %q", key, old, next),
				))
			}
		}
		if len(changedKeys) == 0 {
			return nil, fmt.Errorf("配置没有变化")
		}
		if hook.UpdateUserEnv == nil {
			return nil, fmt.Errorf("当前运行环境不支持自动更新用户环境变量，请手动设置 %s 后重试", strings.Join(changedKeys, "、"))
		}
		sort.Strings(envUnset)
		oldValues := map[string]string{}
		for _, key := range changedKeys {
			oldValues[key] = current[key]
		}
		wantCopy := map[string]string{}
		for _, key := range pubEnvKeys {
			wantCopy[key] = want[key]
		}
		envSetCopy := make(map[string]string, len(envSet))
		for k, v := range envSet {
			envSetCopy[k] = v
		}
		envUnsetCopy := append([]string(nil), envUnset...)
		changedCopy := append([]string(nil), changedKeys...)

		plan := planner.New(domain.Plan{
			Provider:        domain.ProviderFlutter,
			Operation:       "config.apply",
			Title:           "应用 pub / Flutter 镜像配置",
			Summary:         "更新当前用户环境变量 PUB_HOSTED_URL 与 FLUTTER_STORAGE_BASE_URL",
			Steps:           steps,
			Warnings:        []string{"将修改当前用户环境变量（不修改系统级配置）；已打开的终端、IDE 与 Dart 工具需要重新启动才能读取新值。"},
			RequiresRestart: true,
			TargetDescription: func() string {
				var parts []string
				for _, key := range changedCopy {
					parts = append(parts, key)
				}
				return strings.Join(parts, " / ")
			}(),
		}, func(ctx context.Context, rep planner.Reporter) (domain.PlanResult, error) {
			if rep == nil {
				rep = planner.NopReporter{}
			}
			if err := ctx.Err(); err != nil {
				return domain.PlanResult{}, err
			}
			rep.Progress(20, "正在更新用户环境变量...")
			paths, err := hook.UpdateUserEnv(ctx, envSetCopy, envUnsetCopy, "应用 pub / Flutter 镜像配置")
			if err != nil {
				return domain.PlanResult{}, fmt.Errorf("更新用户环境变量失败: %w", err)
			}
			rep.Progress(75, "正在校验配置...")
			rollback := func() string {
				revSet := map[string]string{}
				var revUnset []string
				for _, key := range changedCopy {
					if old := strings.TrimSpace(oldValues[key]); old != "" {
						revSet[key] = old
					} else {
						revUnset = append(revUnset, key)
					}
				}
				sort.Strings(revUnset)
				if _, err := hook.UpdateUserEnv(context.Background(), revSet, revUnset, "回滚 pub / Flutter 镜像配置"); err != nil {
					return fmt.Sprintf("；回滚用户环境变量失败: %v", err)
				}
				return ""
			}
			if hook.Getenv != nil {
				for _, key := range changedCopy {
					if got := strings.TrimSpace(hook.Getenv(key)); got != wantCopy[key] {
						return domain.PlanResult{}, fmt.Errorf("配置校验失败：%s 期望 %q，实际 %q%s", key, wantCopy[key], got, rollback())
					}
				}
			}
			rep.Progress(100, "pub / Flutter 镜像配置已更新")
			changedPaths := make([]string, 0, len(paths))
			for _, p := range paths {
				if strings.TrimSpace(p) != "" {
					changedPaths = append(changedPaths, p)
				}
			}
			return domain.PlanResult{
				Message:      "pub / Flutter 镜像配置已更新",
				Outputs:      map[string]string{"PUB_HOSTED_URL": wantCopy["PUB_HOSTED_URL"], "FLUTTER_STORAGE_BASE_URL": wantCopy["FLUTTER_STORAGE_BASE_URL"]},
				ChangedPaths: changedPaths,
			}, nil
		})
		return plan, nil
	}
	t.Test = func(ctx context.Context, values map[string]string) domain.ConnectivityResult {
		if err := ctx.Err(); err != nil {
			return domain.ConnectivityResult{TargetID: TargetPubMirror, TestedAt: time.Now(), Message: err.Error()}
		}
		rawHosted, provided := values["PUB_HOSTED_URL"]
		hosted := strings.TrimSpace(rawHosted)
		if !provided {
			hosted = envValue("PUB_HOSTED_URL")
		}
		if hosted == "" {
			hosted = DefaultPubHostedURL
		}
		if !validMirrorURL(hosted) {
			return domain.ConnectivityResult{TargetID: TargetPubMirror, TestedAt: time.Now(), Message: "PUB_HOSTED_URL 不是有效的 http(s) 地址"}
		}
		return TestHTTP(ctx, client, TargetPubMirror, hosted)
	}
	return t
}
