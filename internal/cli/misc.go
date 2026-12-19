package cli

import (
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
)

func newDoctorCommand(env *cliEnv) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "doctor",
		Short: "执行环境健康诊断并输出建议",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := env.getApp()
			if err != nil {
				return err
			}
			report, err := a.Engine.Doctor(cmd.Context())
			if err != nil {
				return err
			}
			if env.opts.JSON {
				return env.printJSON(report)
			}
			printDoctorReport(os.Stdout, report)
			return nil
		},
	}
	cmd.AddCommand(&cobra.Command{
		Use:   "optimize [finding-id...]",
		Short: "为诊断问题生成优化方案（不指定 ID 时优化全部可自动处理项）",
		Long:  "根据健康诊断结果生成可预览的优化方案。不指定诊断项 ID 时自动纳入所有可自动处理的优化项；手动项会生成只读命令方案。",
		Args:  cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := env.getApp()
			if err != nil {
				return err
			}
			plan, err := a.Engine.PlanDoctorFix(cmd.Context(), args)
			if err != nil {
				return err
			}
			return env.runPlan(cmd.Context(), plan, "诊断优化")
		},
	})
	return cmd
}

func newTasksCommand(env *cliEnv) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "task",
		Aliases: []string{"tasks"},
		Short:   "查看任务历史与日志",
	}
	cmd.AddCommand(
		&cobra.Command{
			Use:   "list",
			Short: "列出历史任务",
			Args:  cobra.NoArgs,
			RunE: func(cmd *cobra.Command, args []string) error {
				a, err := env.getApp()
				if err != nil {
					return err
				}
				tasks := a.Engine.Tasks.List()
				if tasks == nil {
					tasks = []domain.Task{}
				}
				if env.opts.JSON {
					return env.printJSON(tasks)
				}
				printTasks(os.Stdout, tasks)
				return nil
			},
		},
		&cobra.Command{
			Use:   "show <task-id>",
			Short: "查看任务详情与日志",
			Args:  cobra.ExactArgs(1),
			RunE: func(cmd *cobra.Command, args []string) error {
				a, err := env.getApp()
				if err != nil {
					return err
				}
				detail, err := a.Engine.Tasks.Get(args[0])
				if err != nil {
					return err
				}
				if env.opts.JSON {
					return env.printJSON(detail)
				}
				printTaskDetail(os.Stdout, detail)
				return nil
			},
		},
		&cobra.Command{
			Use:   "cancel <task-id>",
			Short: "取消当前进程中正在运行的任务",
			Args:  cobra.ExactArgs(1),
			RunE: func(cmd *cobra.Command, args []string) error {
				a, err := env.getApp()
				if err != nil {
					return err
				}
				if !a.Engine.Tasks.Cancel(args[0]) {
					return fmt.Errorf("无法取消任务 %s：任务不存在、已结束，或不是由当前进程启动", args[0])
				}
				fmt.Fprintf(os.Stdout, "已请求取消任务 %s\n", args[0])
				return nil
			},
		},
	)
	return cmd
}

func newSettingsCommand(env *cliEnv) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "settings",
		Short: "查看设置、数据目录与工作区目录",
	}
	cmd.AddCommand(
		&cobra.Command{
			Use:   "show",
			Short: "显示当前设置与数据目录",
			Args:  cobra.NoArgs,
			RunE: func(cmd *cobra.Command, args []string) error {
				a, err := env.getApp()
				if err != nil {
					return err
				}
				view, err := a.Engine.GetSettings(cmd.Context())
				if err != nil {
					return err
				}
				if env.opts.JSON {
					return env.printJSON(view)
				}
				printSettings(os.Stdout, view)
				return nil
			},
		},
		newWorkspaceCommand(env),
		newDataDirCommand(env),
		newScanDirCommand(env),
	)
	return cmd
}

func newDataDirCommand(env *cliEnv) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "data-dir",
		Aliases: []string{"datadir"},
		Short:   "查看或修改 Lambda 数据目录，并将现有数据迁移到新目录",
	}
	cmd.AddCommand(&cobra.Command{
		Use:   "show",
		Short: "显示当前数据目录配置",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := env.getApp()
			if err != nil {
				return err
			}
			view, err := a.Engine.GetSettings(cmd.Context())
			if err != nil {
				return err
			}
			if env.opts.JSON {
				return env.printJSON(view)
			}
			printSettings(os.Stdout, view)
			return nil
		},
	})
	setCmd := func(use, short string, resolveDest func(cmd *cobra.Command, args []string) (string, error), exactArgs cobra.PositionalArgs) *cobra.Command {
		var migrate bool
		var removeOld bool
		c := &cobra.Command{
			Use:   use,
			Short: short,
			Args:  exactArgs,
			RunE: func(cmd *cobra.Command, args []string) error {
				a, err := env.getApp()
				if err != nil {
					return err
				}
				dest, err := resolveDest(cmd, args)
				if err != nil {
					return err
				}
				plan, err := a.Engine.PlanSetDataDir(cmd.Context(), domain.DataDirChangeRequest{
					Destination: dest,
					Migrate:     migrate,
					RemoveOld:   removeOld,
				})
				if err != nil {
					return err
				}
				return env.runPlan(cmd.Context(), plan, "修改数据目录")
			},
		}
		c.Flags().BoolVar(&migrate, "migrate", true, "将现有数据复制到新数据目录（使用 --migrate=false 仅切换目录）")
		c.Flags().BoolVar(&removeOld, "remove-old", false, "迁移成功并校验后删除旧数据目录（破坏性操作）")
		return c
	}
	cmd.AddCommand(
		setCmd("set <directory>", "修改数据目录（默认迁移现有数据）", func(cmd *cobra.Command, args []string) (string, error) {
			return args[0], nil
		}, cobra.ExactArgs(1)),
		setCmd("default", "恢复默认数据目录（默认迁移现有数据）", func(cmd *cobra.Command, args []string) (string, error) {
			a, err := env.getApp()
			if err != nil {
				return "", err
			}
			view, err := a.Engine.GetSettings(cmd.Context())
			if err != nil {
				return "", err
			}
			if view.Portable {
				return "", fmt.Errorf("便携模式（LAMBDA_HOME）下数据目录固定为 %s，无法修改", view.Paths.DataDir)
			}
			if view.DefaultDataDir == "" {
				return "", fmt.Errorf("无法确定默认数据目录")
			}
			return view.DefaultDataDir, nil
		}, cobra.NoArgs),
	)
	return cmd
}

func printScanDirsOutput(env *cliEnv, cmd *cobra.Command, view domain.SettingsView) error {
	if env.opts.JSON {
		return env.printJSON(view)
	}
	printSettings(os.Stdout, view)
	return nil
}

func newScanDirCommand(env *cliEnv) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "scan-dir",
		Aliases: []string{"scandir"},
		Short:   "为工具链手动指定检测目录（未设置环境变量时也能发现工具链）",
	}
	outputView := func(cmd *cobra.Command) error {
		a, err := env.getApp()
		if err != nil {
			return err
		}
		view, err := a.Engine.GetSettings(cmd.Context())
		if err != nil {
			return err
		}
		return printScanDirsOutput(env, cmd, view)
	}
	cmd.AddCommand(
		&cobra.Command{
			Use:   "list [provider]",
			Short: "列出手动检测目录",
			Args:  cobra.MaximumNArgs(1),
			RunE: func(cmd *cobra.Command, args []string) error {
				a, err := env.getApp()
				if err != nil {
					return err
				}
				view, err := a.Engine.GetSettings(cmd.Context())
				if err != nil {
					return err
				}
				if len(args) == 1 {
					dirs := view.ScanDirs[args[0]]
					if dirs == nil {
						dirs = []string{}
					}
					if env.opts.JSON {
						return env.printJSON(dirs)
					}
					if len(dirs) == 0 {
						fmt.Fprintf(os.Stdout, "%s 未配置手动检测目录。\n", args[0])
						return nil
					}
					for _, d := range dirs {
						fmt.Fprintln(os.Stdout, d)
					}
					return nil
				}
				return printScanDirsOutput(env, cmd, view)
			},
		},
		&cobra.Command{
			Use:   "add <provider> <directory> [directory...]",
			Short: "为指定工具链添加手动检测目录",
			Args:  cobra.MinimumNArgs(2),
			RunE: func(cmd *cobra.Command, args []string) error {
				a, err := env.getApp()
				if err != nil {
					return err
				}
				view, err := a.Engine.GetSettings(cmd.Context())
				if err != nil {
					return err
				}
				provider := args[0]
				dirs := append([]string{}, view.ScanDirs[provider]...)
				dirs = append(dirs, args[1:]...)
				if _, err := a.Engine.SetScanDirs(cmd.Context(), provider, dirs); err != nil {
					return err
				}
				return outputView(cmd)
			},
		},
		&cobra.Command{
			Use:   "remove <provider> <directory> [directory...]",
			Short: "移除指定工具链的手动检测目录",
			Args:  cobra.MinimumNArgs(2),
			RunE: func(cmd *cobra.Command, args []string) error {
				a, err := env.getApp()
				if err != nil {
					return err
				}
				view, err := a.Engine.GetSettings(cmd.Context())
				if err != nil {
					return err
				}
				provider := args[0]
				current := view.ScanDirs[provider]
				var kept []string
				removed := 0
				for _, d := range current {
					drop := false
					for _, target := range args[1:] {
						if core.SamePath(d, target) || core.CanonicalPath(d) == core.CanonicalPath(target) {
							drop = true
							break
						}
					}
					if drop {
						removed++
						continue
					}
					kept = append(kept, d)
				}
				if removed == 0 {
					return fmt.Errorf("检测目录不在列表中: %s", args[1])
				}
				if _, err := a.Engine.SetScanDirs(cmd.Context(), provider, kept); err != nil {
					return err
				}
				return outputView(cmd)
			},
		},
		&cobra.Command{
			Use:   "set <provider> [directory...]",
			Short: "替换指定工具链的全部手动检测目录（不传目录则清空）",
			Args:  cobra.MinimumNArgs(1),
			RunE: func(cmd *cobra.Command, args []string) error {
				a, err := env.getApp()
				if err != nil {
					return err
				}
				if _, err := a.Engine.SetScanDirs(cmd.Context(), args[0], args[1:]); err != nil {
					return err
				}
				return outputView(cmd)
			},
		},
		&cobra.Command{
			Use:   "clear <provider> [provider...]",
			Short: "清空指定工具链的手动检测目录",
			Args:  cobra.MinimumNArgs(1),
			RunE: func(cmd *cobra.Command, args []string) error {
				a, err := env.getApp()
				if err != nil {
					return err
				}
				for _, provider := range args {
					if _, err := a.Engine.SetScanDirs(cmd.Context(), provider, nil); err != nil {
						return err
					}
				}
				return outputView(cmd)
			},
		},
	)
	return cmd
}

func newWorkspaceCommand(env *cliEnv) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "workspace",
		Short: "管理项目产物扫描的工作区目录（只扫描你添加的目录）",
	}
	outputView := func(cmd *cobra.Command) error {
		a, err := env.getApp()
		if err != nil {
			return err
		}
		view, err := a.Engine.GetSettings(cmd.Context())
		if err != nil {
			return err
		}
		if env.opts.JSON {
			return env.printJSON(view)
		}
		printSettings(os.Stdout, view)
		return nil
	}
	cmd.AddCommand(
		&cobra.Command{
			Use:   "add <directory>",
			Short: "添加工作区目录",
			Args:  cobra.ExactArgs(1),
			RunE: func(cmd *cobra.Command, args []string) error {
				a, err := env.getApp()
				if err != nil {
					return err
				}
				view, err := a.Engine.GetSettings(cmd.Context())
				if err != nil {
					return err
				}
				roots := append(view.WorkspaceRoots, args[0])
				if err := a.Engine.SetWorkspaceRoots(cmd.Context(), roots); err != nil {
					return err
				}
				return outputView(cmd)
			},
		},
		&cobra.Command{
			Use:   "remove <directory>",
			Short: "移除工作区目录",
			Args:  cobra.ExactArgs(1),
			RunE: func(cmd *cobra.Command, args []string) error {
				a, err := env.getApp()
				if err != nil {
					return err
				}
				view, err := a.Engine.GetSettings(cmd.Context())
				if err != nil {
					return err
				}
				target := args[0]
				var kept []string
				removed := false
				for _, r := range view.WorkspaceRoots {
					if core.SamePath(r, target) || core.CanonicalPath(r) == core.CanonicalPath(target) {
						removed = true
						continue
					}
					kept = append(kept, r)
				}
				if !removed {
					return fmt.Errorf("工作区目录不在列表中: %s", target)
				}
				if err := a.Engine.SetWorkspaceRoots(cmd.Context(), kept); err != nil {
					return err
				}
				return outputView(cmd)
			},
		},
		&cobra.Command{
			Use:   "set <directory> [directory...]",
			Short: "替换全部工作区目录",
			Args:  cobra.MinimumNArgs(1),
			RunE: func(cmd *cobra.Command, args []string) error {
				a, err := env.getApp()
				if err != nil {
					return err
				}
				if err := a.Engine.SetWorkspaceRoots(cmd.Context(), args); err != nil {
					return err
				}
				return outputView(cmd)
			},
		},
	)
	return cmd
}
