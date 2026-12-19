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
