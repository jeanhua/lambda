package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/jeanhua/lambda/internal/domain"
	"github.com/jeanhua/lambda/internal/fsutil"
)

func parseSetFlags(items []string) (map[string]string, error) {
	out := map[string]string{}
	for _, raw := range items {
		k, v, ok := strings.Cut(raw, "=")
		if !ok {
			return nil, fmt.Errorf("--set 参数格式应为 key=value: %q", raw)
		}
		k = strings.TrimSpace(k)
		if k == "" {
			return nil, fmt.Errorf("--set 参数缺少配置项名称: %q", raw)
		}
		out[k] = v
	}
	return out, nil
}

func newConfigCommand(env *cliEnv) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "config",
		Short: "管理工具链配置（镜像、代理、预设、快照与迁移）",
	}
	cmd.AddCommand(
		newConfigListCommand(env),
		newConfigShowCommand(env),
		newConfigSetCommand(env),
		newConfigTestCommand(env),
		newConfigExportCommand(env),
		newConfigImportCommand(env),
		newConfigSnapshotsCommand(env),
		newConfigRestoreCommand(env),
	)
	return cmd
}

func newConfigListCommand(env *cliEnv) *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "列出可管理的配置目标与预设",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := env.getApp()
			if err != nil {
				return err
			}
			targets, err := a.Engine.ConfigList(cmd.Context())
			if err != nil {
				return err
			}
			if env.opts.JSON {
				return env.printJSON(targets)
			}
			printConfigList(os.Stdout, targets)
			return nil
		},
	}
}

func newConfigShowCommand(env *cliEnv) *cobra.Command {
	return &cobra.Command{
		Use:   "show <target-id>",
		Short: "查看配置目标的当前有效值与来源",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := env.getApp()
			if err != nil {
				return err
			}
			st, err := a.Engine.ConfigState(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			if env.opts.JSON {
				return env.printJSON(st)
			}
			printConfigState(os.Stdout, st)
			return nil
		},
	}
}

func newConfigSetCommand(env *cliEnv) *cobra.Command {
	var preset string
	var sets []string
	cmd := &cobra.Command{
		Use:   "set <target-id>",
		Short: "使用预设或自定义值修改配置（先生成方案，确认后写入）",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			values, err := parseSetFlags(sets)
			if err != nil {
				return err
			}
			if preset == "" && len(values) == 0 {
				return fmt.Errorf("请通过 --preset 或 --set key=value 指定要应用的配置")
			}
			a, err := env.getApp()
			if err != nil {
				return err
			}
			plan, err := a.Engine.PlanConfigSet(cmd.Context(), domain.ConfigSetRequest{
				TargetID: args[0],
				PresetID: preset,
				Values:   values,
			})
			if err != nil {
				return err
			}
			return env.runPlan(cmd.Context(), plan, "应用配置")
		},
	}
	cmd.Flags().StringVar(&preset, "preset", "", "使用内置预设（如 npmmirror、goproxy.cn）")
	cmd.Flags().StringArrayVar(&sets, "set", nil, "设置配置项，格式 key=value，可重复指定；留空值可清除可选配置")
	return cmd
}

func newConfigTestCommand(env *cliEnv) *cobra.Command {
	var sets []string
	cmd := &cobra.Command{
		Use:   "test <target-id>",
		Short: "测试配置目标对应镜像/服务的连通性",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			values, err := parseSetFlags(sets)
			if err != nil {
				return err
			}
			a, err := env.getApp()
			if err != nil {
				return err
			}
			var vals map[string]string
			if len(values) > 0 {
				vals = values
			}
			res, err := a.Engine.ConfigTest(cmd.Context(), domain.ConfigTestRequest{TargetID: args[0], Values: vals})
			if err != nil {
				return err
			}
			if env.opts.JSON {
				return env.printJSON(res)
			}
			reachable := "不可达"
			if res.Reachable {
				reachable = "可达"
			}
			fmt.Fprintf(os.Stdout, "目标: %s\n地址: %s\n结果: %s\n", res.TargetID, valueDash(res.Endpoint), reachable)
			if res.StatusCode != 0 {
				fmt.Fprintf(os.Stdout, "HTTP 状态码: %d\n", res.StatusCode)
			}
			fmt.Fprintf(os.Stdout, "延迟: %d ms\n消息: %s\n", res.LatencyMS, res.Message)
			return nil
		},
	}
	cmd.Flags().StringArrayVar(&sets, "set", nil, "使用临时值测试，格式 key=value，可重复指定")
	return cmd
}

func newConfigExportCommand(env *cliEnv) *cobra.Command {
	var includeSecrets bool
	var output string
	cmd := &cobra.Command{
		Use:   "export",
		Short: "导出配置迁移包（默认遮盖敏感字段）",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := env.getApp()
			if err != nil {
				return err
			}
			bundle, err := a.Engine.ConfigExport(cmd.Context(), includeSecrets)
			if err != nil {
				return err
			}
			data, err := json.MarshalIndent(bundle, "", "  ")
			if err != nil {
				return err
			}
			data = append(data, '\n')
			if output != "" {
				abs, err := filepath.Abs(output)
				if err != nil {
					return err
				}
				if err := fsutil.AtomicWriteFile(abs, data, 0o600); err != nil {
					return fmt.Errorf("写入导出文件失败: %w", err)
				}
				if !env.opts.JSON {
					if includeSecrets {
						fmt.Fprintln(os.Stderr, "警告：导出包包含敏感字段，请妥善保管。")
					}
					fmt.Fprintf(os.Stdout, "已导出 %d 个配置目标到 %s\n", len(bundle.Targets), abs)
					return nil
				}
			}
			if _, err := os.Stdout.Write(data); err != nil {
				return err
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&includeSecrets, "include-secrets", false, "包含敏感字段（默认遮盖）")
	cmd.Flags().StringVarP(&output, "output", "o", "", "写入文件而不是仅输出到标准输出")
	return cmd
}

func newConfigImportCommand(env *cliEnv) *cobra.Command {
	return &cobra.Command{
		Use:   "import <bundle.json>",
		Short: "从配置迁移包生成导入方案并应用",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			path := args[0]
			info, err := os.Stat(path)
			if err != nil {
				return fmt.Errorf("无法读取导入文件: %w", err)
			}
			if info.IsDir() {
				return fmt.Errorf("导入路径是目录: %s", path)
			}
			if info.Size() > 4<<20 {
				return fmt.Errorf("导入文件过大（超过 4MB）")
			}
			data, err := os.ReadFile(path)
			if err != nil {
				return fmt.Errorf("无法读取导入文件: %w", err)
			}
			var bundle domain.ConfigExport
			if err := json.Unmarshal(data, &bundle); err != nil {
				return fmt.Errorf("解析导入文件失败: %w", err)
			}
			a, err := env.getApp()
			if err != nil {
				return err
			}
			plan, err := a.Engine.PlanConfigImport(cmd.Context(), bundle)
			if err != nil {
				return err
			}
			return env.runPlan(cmd.Context(), plan, "导入配置")
		},
	}
}

func newConfigSnapshotsCommand(env *cliEnv) *cobra.Command {
	return &cobra.Command{
		Use:   "snapshots [target-id]",
		Short: "列出配置快照",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			target := ""
			if len(args) == 1 {
				target = args[0]
			}
			a, err := env.getApp()
			if err != nil {
				return err
			}
			snaps, err := a.Engine.ConfigSnapshots(cmd.Context(), target)
			if err != nil {
				return err
			}
			if env.opts.JSON {
				return env.printJSON(snaps)
			}
			printSnapshots(os.Stdout, snaps)
			return nil
		},
	}
}

func newConfigRestoreCommand(env *cliEnv) *cobra.Command {
	return &cobra.Command{
		Use:   "restore <snapshot-id>",
		Short: "从快照恢复配置文件（恢复前再次自动快照）",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := env.getApp()
			if err != nil {
				return err
			}
			plan, err := a.Engine.PlanRestoreSnapshot(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			return env.runPlan(cmd.Context(), plan, "恢复快照")
		},
	}
}
