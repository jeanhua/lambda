package cli

import (
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"github.com/jeanhua/lambda/internal/domain"
)

func newVersionCommand(env *cliEnv) *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "显示 Lambda 版本、构建信息与数据目录",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := env.getApp()
			if err != nil {
				return err
			}
			info := a.Info()
			if env.opts.JSON {
				return env.printJSON(info)
			}
			fmt.Fprintf(os.Stdout, "Lambda %s\n", info.Version)
			fmt.Fprintf(os.Stdout, "应用标识: %s\n", info.Identifier)
			if info.Commit != "" {
				fmt.Fprintf(os.Stdout, "提交: %s\n", info.Commit)
			}
			if info.BuildDate != "" {
				fmt.Fprintf(os.Stdout, "构建时间: %s\n", info.BuildDate)
			}
			fmt.Fprintf(os.Stdout, "运行环境: %s/%s  %s\n", info.OS, info.Arch, info.GoVersion)
			fmt.Fprintf(os.Stdout, "配置目录: %s\n", info.Paths.ConfigDir)
			fmt.Fprintf(os.Stdout, "数据目录: %s\n", info.Paths.DataDir)
			fmt.Fprintf(os.Stdout, "缓存目录: %s\n", info.Paths.CacheDir)
			return nil
		},
	}
}

func newProvidersCommand(env *cliEnv) *cobra.Command {
	return &cobra.Command{
		Use:   "providers",
		Short: "列出已注册的工具链 provider 及其能力",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := env.getApp()
			if err != nil {
				return err
			}
			infos := a.Engine.Providers()
			if env.opts.JSON {
				return env.printJSON(infos)
			}
			printProviders(os.Stdout, infos)
			return nil
		},
	}
}

func (env *cliEnv) scanWithContext(cmd *cobra.Command, provider string) error {
	a, err := env.getApp()
	if err != nil {
		return err
	}
	ctx := cmd.Context()
	if provider != "" {
		det, err := a.Engine.ScanProvider(ctx, provider)
		if err != nil {
			return err
		}
		if env.opts.JSON {
			return env.printJSON(det)
		}
		printDetection(os.Stdout, det)
		return nil
	}
	res := a.Engine.Scan(ctx)
	if env.opts.JSON {
		return env.printJSON(res)
	}
	printScanResult(os.Stdout, res)
	return nil
}

func newScanCommand(env *cliEnv) *cobra.Command {
	var provider string
	cmd := &cobra.Command{
		Use:   "scan",
		Short: "一键只读检测本机所有工具链",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return env.scanWithContext(cmd, provider)
		},
	}
	cmd.Flags().StringVar(&provider, "provider", "", "只检测指定的工具链（如 go、rust、node、java、cpp）")
	return cmd
}

func newListCommand(env *cliEnv) *cobra.Command {
	return &cobra.Command{
		Use:   "list [provider]",
		Short: "列出已检测到的工具链安装与相关工具",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			provider := ""
			if len(args) == 1 {
				provider = args[0]
			}
			return env.scanWithContext(cmd, provider)
		},
	}
}

func newVersionsCommand(env *cliEnv) *cobra.Command {
	return &cobra.Command{
		Use:   "versions <provider>",
		Short: "列出工具链可安装的版本",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := env.getApp()
			if err != nil {
				return err
			}
			opts, err := a.Engine.Versions(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			if env.opts.JSON {
				return env.printJSON(opts)
			}
			printVersions(os.Stdout, args[0], opts)
			return nil
		},
	}
}

func newInstallCommand(env *cliEnv) *cobra.Command {
	var activate bool
	var installRoot string
	cmd := &cobra.Command{
		Use:   "install <provider> [version]",
		Short: "安装指定工具链版本（先生成可预览方案）",
		Args:  cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := env.getApp()
			if err != nil {
				return err
			}
			version := ""
			if len(args) == 2 {
				version = args[1]
			}
			plan, err := a.Engine.PlanInstall(cmd.Context(), domain.InstallRequest{
				Provider:    args[0],
				Version:     version,
				Activate:    activate,
				InstallRoot: installRoot,
			})
			if err != nil {
				return err
			}
			return env.runPlan(cmd.Context(), plan, "安装")
		},
	}
	cmd.Flags().BoolVar(&activate, "activate", false, "安装成功后立即激活该版本")
	cmd.Flags().StringVar(&installRoot, "install-root", "", "自定义安装根目录（留空使用 Lambda 托管目录）")
	return cmd
}

func newAdoptCommand(env *cliEnv) *cobra.Command {
	var removeSource bool
	var activate bool
	cmd := &cobra.Command{
		Use:   "adopt <provider> <installation-id>",
		Short: "将外部工具链安装转入 Lambda 托管目录（先生成可预览方案）",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := env.getApp()
			if err != nil {
				return err
			}
			plan, err := a.Engine.PlanAdopt(cmd.Context(), domain.AdoptRequest{
				Provider:       args[0],
				InstallationID: args[1],
				RemoveSource:   removeSource,
				Activate:       activate,
			})
			if err != nil {
				return err
			}
			return env.runPlan(cmd.Context(), plan, "转入托管")
		},
	}
	cmd.Flags().BoolVar(&removeSource, "remove-source", false, "托管副本校验通过后删除原安装目录（不可撤销）")
	cmd.Flags().BoolVar(&activate, "activate", false, "转入完成后激活新的托管安装")
	return cmd
}

func newUpgradeCommand(env *cliEnv) *cobra.Command {
	return &cobra.Command{
		Use:   "upgrade <provider> <installation-id>",
		Short: "升级指定的工具链安装",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := env.getApp()
			if err != nil {
				return err
			}
			plan, err := a.Engine.PlanUpgrade(cmd.Context(), args[0], args[1])
			if err != nil {
				return err
			}
			return env.runPlan(cmd.Context(), plan, "升级")
		},
	}
}

func newUninstallCommand(env *cliEnv) *cobra.Command {
	return &cobra.Command{
		Use:   "uninstall <provider> <installation-id>",
		Short: "卸载工具链安装（非 Lambda 托管安装仅生成手动卸载指引）",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := env.getApp()
			if err != nil {
				return err
			}
			plan, err := a.Engine.PlanUninstall(cmd.Context(), args[0], args[1])
			if err != nil {
				return err
			}
			return env.runPlan(cmd.Context(), plan, "卸载")
		},
	}
}

func newActivateCommand(env *cliEnv) *cobra.Command {
	return &cobra.Command{
		Use:   "activate <provider> <installation-id>",
		Short: "将指定安装设为 Lambda 当前选择并更新用户 PATH/环境变量",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := env.getApp()
			if err != nil {
				return err
			}
			plan, err := a.Engine.PlanActivate(cmd.Context(), args[0], args[1])
			if err != nil {
				return err
			}
			return env.runPlan(cmd.Context(), plan, "激活")
		},
	}
}

func newDeactivateCommand(env *cliEnv) *cobra.Command {
	return &cobra.Command{
		Use:   "deactivate <provider>",
		Short: "取消 Lambda 对指定工具链的激活并移除其管理的环境项",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := env.getApp()
			if err != nil {
				return err
			}
			plan, err := a.Engine.PlanDeactivate(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			return env.runPlan(cmd.Context(), plan, "取消激活")
		},
	}
}

func newUpdatesCommand(env *cliEnv) *cobra.Command {
	return &cobra.Command{
		Use:   "updates",
		Short: "检查各工具链是否有可用更新",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := env.getApp()
			if err != nil {
				return err
			}
			report := a.Engine.CheckUpdates(cmd.Context())
			if env.opts.JSON {
				return env.printJSON(report)
			}
			printUpdates(os.Stdout, report)
			return nil
		},
	}
}
