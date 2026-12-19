package config

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/jeanhua/lambda/internal/domain"
	"github.com/jeanhua/lambda/internal/planner"
)

// CommandRunner executes a tool command and returns stdout/stderr.
// For non-zero exits, err is non-nil and stdout/stderr are still populated.
type CommandRunner func(ctx context.Context, name string, args []string, env map[string]string, timeout time.Duration) (stdout, stderr string, err error)

var goPresets = []domain.ConfigPreset{
	{ID: "official", Name: "Go 官方源", Description: "proxy.golang.org + sum.golang.org", Values: map[string]string{"GOPROXY": "https://proxy.golang.org,direct", "GOSUMDB": "sum.golang.org"}},
	{ID: "goproxy.cn", Name: "goproxy.cn", Description: "Go 中国官方代理，校验库使用 sum.golang.google.cn", Values: map[string]string{"GOPROXY": "https://goproxy.cn,direct", "GOSUMDB": "sum.golang.google.cn"}, Recommended: true},
	{ID: "goproxy.io", Name: "goproxy.io", Description: "goproxy.io + sum.golang.google.cn", Values: map[string]string{"GOPROXY": "https://goproxy.io,direct", "GOSUMDB": "sum.golang.google.cn"}},
	{ID: "direct", Name: "直连（direct）", Description: "不使用代理直接访问 VCS，仅建议在代理可用时使用", Values: map[string]string{"GOPROXY": "direct", "GOSUMDB": "sum.golang.org"}},
}

func validateGoProxy(value string) error {
	value = strings.TrimSpace(value)
	if value == "" {
		return fmt.Errorf("GOPROXY 不能为空")
	}
	for _, raw := range strings.Split(value, ",") {
		tok := strings.TrimSpace(raw)
		if tok == "" {
			return fmt.Errorf("GOPROXY 中包含空项")
		}
		if tok == "direct" || tok == "off" {
			continue
		}
		if strings.HasPrefix(tok, "https://") || strings.HasPrefix(tok, "http://") || strings.HasPrefix(tok, "file://") {
			continue
		}
		return fmt.Errorf("GOPROXY 项 %q 无效（应为 URL、direct 或 off）", tok)
	}
	return nil
}

func validateGoSumDB(value string) error {
	value = strings.TrimSpace(value)
	if value == "" {
		return fmt.Errorf("GOSUMDB 不能为空；如确需关闭校验请填写 off")
	}
	if value == "off" {
		return nil
	}
	if strings.ContainsAny(value, " \t\r\n") {
		return fmt.Errorf("GOSUMDB 不能包含空白字符")
	}
	name := value
	if i := strings.Index(name, "+"); i >= 0 {
		if strings.TrimSpace(name[i+1:]) == "" {
			return fmt.Errorf("GOSUMDB 的公钥不能为空")
		}
		name = name[:i]
		if name == "" || name == "off" {
			return fmt.Errorf("GOSUMDB 格式无效")
		}
	}
	if strings.Contains(name, "://") {
		if strings.HasPrefix(name, "https://") || strings.HasPrefix(name, "http://") {
			if len(strings.TrimPrefix(strings.TrimPrefix(name, "https://"), "http://")) == 0 {
				return fmt.Errorf("GOSUMDB 地址无效")
			}
			return nil
		}
		return fmt.Errorf("GOSUMDB 地址需以 https:// 或 http:// 开头")
	}
	if !strings.Contains(name, ".") || strings.HasPrefix(name, ".") || strings.HasSuffix(name, ".") {
		return fmt.Errorf("GOSUMDB 应为校验数据库主机名（如 sum.golang.org）、URL 或 off")
	}
	return nil
}

// NewGoTarget creates the `go env` proxy target backed by `go env -w/-u`.
func NewGoTarget(goBinary string, run CommandRunner, client *http.Client) (*Target, error) {
	if strings.TrimSpace(goBinary) == "" {
		return nil, fmt.Errorf("未找到 go 可执行文件")
	}
	if run == nil {
		return nil, fmt.Errorf("缺少命令执行器")
	}
	readValues := func(ctx context.Context) (map[string]string, error) {
		out, stderr, err := run(ctx, goBinary, []string{"env", "-json", "GOPROXY", "GOSUMDB", "GOPRIVATE"}, nil, 10*time.Second)
		if err != nil {
			return nil, fmt.Errorf("执行 go env 失败: %v: %s", err, strings.TrimSpace(stderr))
		}
		vals := map[string]string{}
		if err := json.Unmarshal([]byte(out), &vals); err != nil {
			return nil, fmt.Errorf("解析 go env 输出失败: %w", err)
		}
		for _, k := range []string{"GOPROXY", "GOSUMDB", "GOPRIVATE"} {
			if _, ok := vals[k]; !ok {
				vals[k] = ""
			}
		}
		return vals, nil
	}
	goEnvPath := ""
	if out, _, err := run(context.Background(), goBinary, []string{"env", "GOENV"}, nil, 8*time.Second); err == nil {
		goEnvPath = strings.TrimSpace(out)
		if goEnvPath == "off" {
			goEnvPath = ""
		}
	}
	t := &Target{}
	t.Info = domain.ConfigTargetInfo{
		ID:          TargetGoEnv,
		Provider:    domain.ProviderGo,
		Name:        "Go 模块代理与校验",
		Description: "通过 go env -w 管理 GOPROXY、GOSUMDB 与 GOPRIVATE，对所有 Go 安装生效。",
		Path:        goEnvPath,
		Fields: []domain.ConfigField{
			{Key: "GOPROXY", Label: "GOPROXY", Type: "text", Placeholder: "https://goproxy.cn,direct", Required: true, Description: "逗号分隔的模块代理列表，以 direct 或 off 结尾"},
			{Key: "GOSUMDB", Label: "GOSUMDB", Type: "text", Placeholder: "sum.golang.org", Description: "校验数据库地址，使用 off 可关闭（不推荐）"},
			{Key: "GOPRIVATE", Label: "GOPRIVATE", Type: "text", Placeholder: "example.com/private/*", Description: "私有模块通配模式，留空表示不设置"},
		},
		Presets: goPresets,
		Notes: []string{
			"通过 Go 自带的 go env -w 写入 GOENV 文件，不直接编辑文件，避免与 Go 自身逻辑冲突。",
			"进程环境变量（如 shell 中的 GOPROXY）优先级更高，可能覆盖这里的配置。",
		},
	}
	t.Read = func(ctx context.Context) (RawState, error) {
		vals, err := readValues(ctx)
		if err != nil {
			return RawState{}, err
		}
		origin := "go env"
		exists := false
		if goEnvPath != "" {
			if _, err := os.Stat(goEnvPath); err == nil {
				exists = true
				origin = goEnvPath
			}
		}
		return RawState{
			Values:  vals,
			Origins: map[string]string{"GOPROXY": origin, "GOSUMDB": origin, "GOPRIVATE": origin},
			Exists:  exists,
		}, nil
	}
	t.PlanWrite = func(ctx context.Context, desired map[string]string) (*planner.Plan, error) {
		if err := validateGoProxy(desired["GOPROXY"]); err != nil {
			return nil, err
		}
		if err := validateGoSumDB(desired["GOSUMDB"]); err != nil {
			return nil, err
		}
		priv := strings.TrimSpace(desired["GOPRIVATE"])
		if strings.ContainsAny(priv, " \t\r\n") {
			return nil, fmt.Errorf("GOPRIVATE 不能包含空白字符")
		}
		current, err := readValues(ctx)
		if err != nil {
			return nil, err
		}
		var commands [][]string
		var steps []domain.PlanStep
		for _, key := range []string{"GOPROXY", "GOSUMDB", "GOPRIVATE"} {
			want := strings.TrimSpace(desired[key])
			if want == current[key] {
				continue
			}
			var args []string
			if want == "" {
				args = []string{"env", "-u", key}
			} else {
				args = []string{"env", "-w", key + "=" + want}
			}
			commands = append(commands, args)
			steps = append(steps, planner.Step(
				fmt.Sprintf("设置 %s", key),
				"command",
				"go "+strings.Join(args, " "),
				"low",
				fmt.Sprintf("%s: %q → %q", key, current[key], want),
			))
		}
		if len(commands) == 0 {
			return nil, fmt.Errorf("配置没有变化")
		}
		desiredCopy := map[string]string{
			"GOPROXY":   strings.TrimSpace(desired["GOPROXY"]),
			"GOSUMDB":   strings.TrimSpace(desired["GOSUMDB"]),
			"GOPRIVATE": priv,
		}
		plan := planner.New(domain.Plan{
			Provider:          domain.ProviderGo,
			Operation:         "config.apply",
			Title:             "应用 Go 环境配置",
			Summary:           "通过 go env 更新模块代理与校验设置",
			Steps:             steps,
			TargetDescription: goEnvPath,
		}, func(ctx context.Context, rep planner.Reporter) (domain.PlanResult, error) {
			total := len(commands)
			for i, args := range commands {
				rep.Progress(i*100/total, "执行 go "+strings.Join(args, " "))
				out, stderr, err := run(ctx, goBinary, args, nil, 15*time.Second)
				if err != nil {
					msg := strings.TrimSpace(stderr)
					if msg == "" {
						msg = strings.TrimSpace(out)
					}
					return domain.PlanResult{}, fmt.Errorf("go %s 失败: %v: %s", strings.Join(args, " "), err, msg)
				}
			}
			final, err := readValues(ctx)
			if err != nil {
				return domain.PlanResult{}, err
			}
			for k, want := range desiredCopy {
				if final[k] != want {
					return domain.PlanResult{}, fmt.Errorf("配置校验失败：%s 期望 %q，实际 %q（可能存在更高优先级的环境变量）", k, want, final[k])
				}
			}
			rep.Progress(100, "Go 环境配置已更新")
			var changed []string
			if goEnvPath != "" {
				changed = []string{goEnvPath}
			}
			return domain.PlanResult{Message: "Go 环境配置已更新", ChangedPaths: changed}, nil
		})
		plan.SnapshotPaths = nonEmpty(goEnvPath)
		plan.SnapshotReason = "应用 Go 环境配置前自动备份"
		return plan, nil
	}
	t.Test = func(ctx context.Context, values map[string]string) domain.ConnectivityResult {
		proxy := strings.TrimSpace(values["GOPROXY"])
		if proxy == "" {
			if state, err := t.State(ctx); err == nil {
				proxy = state.Values["GOPROXY"]
			}
		}
		var endpoints []string
		for _, raw := range strings.Split(proxy, ",") {
			tok := strings.TrimSpace(raw)
			if strings.HasPrefix(tok, "https://") || strings.HasPrefix(tok, "http://") {
				endpoints = append(endpoints, strings.TrimRight(tok, "/")+"/github.com/stretchr/testify/@v/list")
			}
		}
		if len(endpoints) == 0 {
			return domain.ConnectivityResult{TargetID: TargetGoEnv, TestedAt: time.Now(), Reachable: true, Message: "当前 GOPROXY 不包含可测试的 HTTP 代理"}
		}
		var last domain.ConnectivityResult
		for _, ep := range endpoints {
			last = TestHTTP(ctx, client, TargetGoEnv, ep)
			if last.Reachable {
				return last
			}
		}
		return last
	}
	return t, nil
}

func nonEmpty(s string) []string {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	return []string{s}
}
