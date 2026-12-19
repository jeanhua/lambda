package config

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/jeanhua/lambda/internal/domain"
	"github.com/jeanhua/lambda/internal/planner"
)

// CommandRunner executes a tool command and returns stdout/stderr.
// For non-zero exits, err is non-nil and stdout/stderr are still populated.
type CommandRunner func(ctx context.Context, name string, args []string, env map[string]string, timeout time.Duration) (stdout, stderr string, err error)

// GoEnvHooks lets the Go config target cooperate with the environment that
// hosts go commands: reading effective runtime environment variables (which may
// override `go env` values) and updating user-level environment variables for
// overridden keys.
type GoEnvHooks struct {
	Getenv        func(string) string
	UpdateUserEnv func(ctx context.Context, set map[string]string, unset []string, reason string) ([]string, error)
}

var goConfigKeys = []string{"GOPROXY", "GOSUMDB", "GOPRIVATE", "GOPATH", "GOBIN", "GOCACHE", "GOMODCACHE"}

var goPathKeys = map[string]bool{
	"GOPATH":     true,
	"GOBIN":      true,
	"GOCACHE":    true,
	"GOMODCACHE": true,
}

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

func validateGoEnvPath(key, value string) error {
	value = strings.TrimSpace(value)
	if value == "" {
		return nil
	}
	for _, r := range value {
		if r < 0x20 || r == 0x7f {
			return fmt.Errorf("%s 不能包含控制字符", key)
		}
	}
	if key == "GOCACHE" && strings.EqualFold(value, "off") {
		return nil
	}
	if key == "GOPATH" {
		parts := filepath.SplitList(value)
		if len(parts) == 0 {
			return fmt.Errorf("GOPATH 不能为空")
		}
		for _, raw := range parts {
			part := strings.TrimSpace(raw)
			if part == "" {
				return fmt.Errorf("GOPATH 中包含空路径")
			}
			if !filepath.IsAbs(part) {
				return fmt.Errorf("GOPATH 必须是绝对路径: %s", part)
			}
		}
		return nil
	}
	if !filepath.IsAbs(value) {
		return fmt.Errorf("%s 必须是绝对路径: %s", key, value)
	}
	return nil
}

// validateGoDesired validates all trimmed values for the Go env target.
func validateGoDesired(values map[string]string) error {
	if err := validateGoProxy(values["GOPROXY"]); err != nil {
		return err
	}
	if err := validateGoSumDB(values["GOSUMDB"]); err != nil {
		return err
	}
	priv := strings.TrimSpace(values["GOPRIVATE"])
	if strings.ContainsAny(priv, " \t\r\n") {
		return fmt.Errorf("GOPRIVATE 不能包含空白字符")
	}
	for _, key := range []string{"GOPATH", "GOBIN", "GOCACHE", "GOMODCACHE"} {
		if err := validateGoEnvPath(key, values[key]); err != nil {
			return err
		}
	}
	return nil
}

func canonicalGoPath(raw string) string {
	p := strings.Trim(strings.TrimSpace(raw), `"`)
	if p == "" {
		return ""
	}
	p = filepath.Clean(p)
	if runtime.GOOS == "windows" {
		p = strings.ToLower(p)
	}
	return p
}

func goEnvValuesEqual(key, a, b string) bool {
	a = strings.TrimSpace(a)
	b = strings.TrimSpace(b)
	if !goPathKeys[key] {
		return a == b
	}
	if key == "GOCACHE" && strings.EqualFold(a, "off") && strings.EqualFold(b, "off") {
		return true
	}
	if key == "GOPATH" {
		ap := filepath.SplitList(a)
		bp := filepath.SplitList(b)
		if len(ap) != len(bp) {
			return false
		}
		for i := range ap {
			if canonicalGoPath(ap[i]) != canonicalGoPath(bp[i]) {
				return false
			}
		}
		return true
	}
	return canonicalGoPath(a) == canonicalGoPath(b)
}

type goEnvCommand struct {
	key  string
	args []string
	old  string
	want string
}

// NewGoTarget creates the `go env` target backed by `go env -w/-u`. Optional
// hooks allow runtime environment overrides to be surfaced and updated through
// the hosting engine's user environment management.
func NewGoTarget(goBinary string, run CommandRunner, client *http.Client, hooks ...GoEnvHooks) (*Target, error) {
	if strings.TrimSpace(goBinary) == "" {
		return nil, fmt.Errorf("未找到 go 可执行文件")
	}
	if run == nil {
		return nil, fmt.Errorf("缺少命令执行器")
	}
	var hook GoEnvHooks
	if len(hooks) > 0 {
		hook = hooks[0]
	}
	envValue := func(key string) string {
		if hook.Getenv == nil {
			return ""
		}
		return strings.TrimSpace(hook.Getenv(key))
	}
	readValues := func(ctx context.Context) (map[string]string, error) {
		args := append([]string{"env", "-json"}, goConfigKeys...)
		out, stderr, err := run(ctx, goBinary, args, nil, 10*time.Second)
		if err != nil {
			return nil, fmt.Errorf("执行 go env 失败: %v: %s", err, strings.TrimSpace(stderr))
		}
		vals := map[string]string{}
		if err := json.Unmarshal([]byte(out), &vals); err != nil {
			return nil, fmt.Errorf("解析 go env 输出失败: %w", err)
		}
		for _, k := range goConfigKeys {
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
		Name:        "Go 环境变量与缓存目录",
		Description: "通过 go env -w 管理模块代理、校验、私有模块规则与 GOPATH、GOBIN、GOCACHE、GOMODCACHE 目录，对所有 Go 安装生效。",
		Path:        goEnvPath,
		Fields: []domain.ConfigField{
			{Key: "GOPROXY", Label: "GOPROXY", Type: "text", Placeholder: "https://goproxy.cn,direct", Required: true, Description: "逗号分隔的模块代理列表，以 direct 或 off 结尾"},
			{Key: "GOSUMDB", Label: "GOSUMDB", Type: "text", Placeholder: "sum.golang.org", Description: "校验数据库地址，使用 off 可关闭（不推荐）"},
			{Key: "GOPRIVATE", Label: "GOPRIVATE", Type: "text", Placeholder: "example.com/private/*", Description: "私有模块通配模式，留空表示不设置"},
			{Key: "GOPATH", Label: "GOPATH", Type: "text", Placeholder: "例如 D:\\Go", Description: "Go 工作区根目录（可多个绝对路径，用路径分隔符分隔）；留空恢复默认 ~/go"},
			{Key: "GOBIN", Label: "GOBIN", Type: "text", Placeholder: "例如 D:\\Go\\bin", Description: "go install 生成的工具二进制目录；留空使用 GOPATH/bin"},
			{Key: "GOCACHE", Label: "GOCACHE", Type: "text", Placeholder: "例如 D:\\Go\\cache，或 off", Description: "Go 构建缓存目录；填写 off 可关闭构建缓存"},
			{Key: "GOMODCACHE", Label: "GOMODCACHE", Type: "text", Placeholder: "例如 D:\\Go\\pkg\\mod", Description: "Go 模块下载缓存目录；留空使用 GOPATH/pkg/mod"},
		},
		Presets: goPresets,
		Notes: []string{
			"通过 Go 自带的 go env -w/-u 写入 GOENV 文件，不直接编辑文件，避免与 Go 自身逻辑冲突。",
			"进程环境变量（如 shell 中的 GOPROXY、GOPATH）优先级更高；检测到覆盖时会同步更新当前用户环境变量，不修改系统级配置。",
			"迁移或修改目录后，已打开的终端和正在运行的 Go 工具需要重新启动才能使用新目录。",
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
		origins := map[string]string{}
		var overridden []string
		for _, key := range goConfigKeys {
			if envValue(key) != "" {
				origins[key] = "环境变量"
				overridden = append(overridden, key)
			} else {
				origins[key] = origin
			}
		}
		var warnings []string
		if len(overridden) > 0 {
			warnings = append(warnings, fmt.Sprintf(
				"检测到环境变量覆盖：%s。在此修改会同步更新当前用户环境变量（不修改系统级配置）。",
				strings.Join(overridden, "、"),
			))
		}
		return RawState{
			Values:   vals,
			Origins:  origins,
			Exists:   exists,
			Warnings: warnings,
		}, nil
	}
	t.PlanWrite = func(ctx context.Context, desired map[string]string) (*planner.Plan, error) {
		current, err := readValues(ctx)
		if err != nil {
			return nil, err
		}
		desiredTrimmed := map[string]string{}
		for _, key := range goConfigKeys {
			if raw, ok := desired[key]; ok {
				desiredTrimmed[key] = strings.TrimSpace(raw)
			} else {
				desiredTrimmed[key] = strings.TrimSpace(current[key])
			}
		}
		if err := validateGoDesired(desiredTrimmed); err != nil {
			return nil, err
		}

		var commands []goEnvCommand
		envSet := map[string]string{}
		envOld := map[string]string{}
		var envUnset []string
		var steps []domain.PlanStep
		var warnings []string
		envTouched := false
		for _, key := range goConfigKeys {
			want := desiredTrimmed[key]
			old := strings.TrimSpace(current[key])
			if goEnvValuesEqual(key, old, want) {
				continue
			}
			var args []string
			if want == "" {
				args = []string{"env", "-u", key}
			} else {
				args = []string{"env", "-w", key + "=" + want}
			}
			commands = append(commands, goEnvCommand{key: key, args: args, old: old, want: want})
			title := "设置 " + key
			if want == "" {
				title = "清除 " + key
			}
			steps = append(steps, planner.Step(
				title,
				"command",
				"go "+strings.Join(args, " "),
				"low",
				fmt.Sprintf("%s: %q → %q", key, old, want),
			))
			if envVal := envValue(key); envVal != "" {
				envTouched = true
				envOld[key] = envVal
				if want == "" {
					envUnset = append(envUnset, key)
					steps = append(steps, planner.Step(
						"移除用户环境变量 "+key,
						"env",
						key,
						"medium",
						fmt.Sprintf("检测到环境变量 %s 覆盖 go env 配置，将从当前用户环境变量中移除（原值 %q 会保存到环境备份）。", key, envVal),
					))
				} else {
					envSet[key] = want
					steps = append(steps, planner.Step(
						"同步用户环境变量 "+key,
						"env",
						key+"="+want,
						"low",
						fmt.Sprintf("检测到环境变量 %s 覆盖 go env 配置（当前 %q），将更新当前用户环境变量；不修改系统级配置。", key, envVal),
					))
				}
			}
		}
		if envTouched && hook.UpdateUserEnv == nil {
			var keys []string
			for k := range envOld {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			return nil, fmt.Errorf("环境变量 %s 已覆盖 go env 配置，且当前运行环境不支持自动更新用户环境变量；请手动调整该环境变量后重试", strings.Join(keys, "、"))
		}
		if len(commands) == 0 && !envTouched {
			return nil, fmt.Errorf("配置没有变化")
		}
		if envTouched {
			warnings = append(warnings,
				"将修改当前用户环境变量；已打开的终端和应用需要重新启动才能读取新值。",
				"不会自动提升权限，也不会修改系统级环境变量；变更前的值保存在环境备份中。",
			)
		}

		desiredCopy := map[string]string{}
		for _, key := range goConfigKeys {
			desiredCopy[key] = desiredTrimmed[key]
		}
		envOldCopy := map[string]string{}
		for k, v := range envOld {
			envOldCopy[k] = v
		}
		envSetCopy := map[string]string{}
		for k, v := range envSet {
			envSetCopy[k] = v
		}
		envUnsetCopy := append([]string(nil), envUnset...)
		sort.Strings(envUnsetCopy)

		// Compute expected effective values after clearing GOENV entries. Go's
		// `go env -u` falls back to defaults, which can be non-empty for path
		// variables. This runs after applying commands (with GOENV disabled) so
		// it reflects the post-change environment.
		fallbackExpected := func(ctx context.Context) map[string]string {
			out := map[string]string{}
			var emptyKeys []string
			for _, key := range goConfigKeys {
				if desiredCopy[key] == "" {
					emptyKeys = append(emptyKeys, key)
				}
			}
			if len(emptyKeys) == 0 {
				return out
			}
			probeEnv := map[string]string{"GOENV": "off"}
			for _, key := range goConfigKeys {
				probeEnv[key] = desiredCopy[key]
			}
			probeArgs := append([]string{"env", "-json"}, emptyKeys...)
			if stdout, _, err := run(ctx, goBinary, probeArgs, probeEnv, 10*time.Second); err == nil {
				parsed := map[string]string{}
				if json.Unmarshal([]byte(stdout), &parsed) == nil {
					for _, key := range emptyKeys {
						out[key] = parsed[key]
					}
				}
			}
			return out
		}

		plan := planner.New(domain.Plan{
			Provider:          domain.ProviderGo,
			Operation:         "config.apply",
			Title:             "应用 Go 环境配置",
			Summary:           "通过 go env 更新模块代理、校验与缓存目录设置，并同步必要的用户环境变量",
			Steps:             steps,
			Warnings:          warnings,
			RequiresRestart:   envTouched,
			TargetDescription: goEnvPath,
		}, func(ctx context.Context, rep planner.Reporter) (domain.PlanResult, error) {
			total := len(commands) + 1
			var applied []goEnvCommand
			rollbackGo := func() string {
				var errs []string
				for i := len(applied) - 1; i >= 0; i-- {
					item := applied[i]
					var args []string
					if strings.TrimSpace(item.old) == "" {
						args = []string{"env", "-u", item.key}
					} else {
						args = []string{"env", "-w", item.key + "=" + item.old}
					}
					if _, stderr, err := run(context.Background(), goBinary, args, nil, 15*time.Second); err != nil {
						msg := strings.TrimSpace(stderr)
						if msg == "" {
							msg = err.Error()
						}
						errs = append(errs, fmt.Sprintf("恢复 %s 失败: %s", item.key, msg))
					}
				}
				if len(errs) > 0 {
					return strings.Join(errs, "；")
				}
				return ""
			}
			for i, cmd := range commands {
				rep.Progress(i*80/total, "执行 go "+strings.Join(cmd.args, " "))
				out, stderr, err := run(ctx, goBinary, cmd.args, nil, 15*time.Second)
				if err != nil {
					msg := strings.TrimSpace(stderr)
					if msg == "" {
						msg = strings.TrimSpace(out)
					}
					rb := rollbackGo()
					if rb != "" {
						return domain.PlanResult{}, fmt.Errorf("go %s 失败: %v: %s；回滚失败：%s", strings.Join(cmd.args, " "), err, msg, rb)
					}
					return domain.PlanResult{}, fmt.Errorf("go %s 失败: %v: %s", strings.Join(cmd.args, " "), err, msg)
				}
				applied = append(applied, cmd)
			}
			var changedPaths []string
			envChanged := false
			if envTouched {
				rep.Progress(80, "正在更新用户环境变量...")
				paths, err := hook.UpdateUserEnv(ctx, envSetCopy, envUnsetCopy, "应用 Go 环境配置")
				if err != nil {
					rb := rollbackGo()
					if rb != "" {
						return domain.PlanResult{}, fmt.Errorf("更新用户环境变量失败: %v；回滚 go env 失败：%s", err, rb)
					}
					return domain.PlanResult{}, fmt.Errorf("更新用户环境变量失败: %v", err)
				}
				envChanged = true
				for _, p := range paths {
					if strings.TrimSpace(p) != "" {
						changedPaths = append(changedPaths, p)
					}
				}
			}
			final, err := readValues(ctx)
			if err != nil {
				return domain.PlanResult{}, err
			}
			fallback := fallbackExpected(ctx)
			rollbackAll := func() string {
				var parts []string
				if rb := rollbackGo(); rb != "" {
					parts = append(parts, "回滚 go env 失败："+rb)
				}
				if envChanged {
					revSet := map[string]string{}
					var revUnset []string
					for key, old := range envOldCopy {
						if strings.TrimSpace(old) != "" {
							revSet[key] = old
						} else {
							revUnset = append(revUnset, key)
						}
					}
					sort.Strings(revUnset)
					if _, err := hook.UpdateUserEnv(context.Background(), revSet, revUnset, "回滚 Go 环境配置"); err != nil {
						parts = append(parts, fmt.Sprintf("回滚用户环境变量失败: %v", err))
					}
				}
				if len(parts) > 0 {
					return "；" + strings.Join(parts, "；")
				}
				return ""
			}
			for _, key := range goConfigKeys {
				want := desiredCopy[key]
				expected := want
				if want == "" {
					expected = fallback[key]
				}
				if !goEnvValuesEqual(key, final[key], expected) {
					extra := rollbackAll()
					return domain.PlanResult{}, fmt.Errorf(
						"配置校验失败：%s 期望 %q，实际 %q（可能存在更高优先级的环境变量）%s",
						key, expected, final[key], extra,
					)
				}
			}
			rep.Progress(100, "Go 环境配置已更新")
			if goEnvPath != "" {
				changedPaths = append(changedPaths, goEnvPath)
			}
			return domain.PlanResult{Message: "Go 环境配置已更新", ChangedPaths: changedPaths}, nil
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
