package cli

import (
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/jeanhua/lambda/internal/domain"
)

func newDepsCommand(env *cliEnv) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "deps",
		Short: "管理依赖缓存、全局包与项目构建产物",
	}
	cmd.AddCommand(
		newDepsScanCommand(env),
		newDepsCleanCommand(env),
		newDepsRelocateCommand(env),
		newDepsQuarantineCommand(env),
		newDepsPackageCommand(env),
	)
	return cmd
}

func newDepsScanCommand(env *cliEnv) *cobra.Command {
	return &cobra.Command{
		Use:   "scan",
		Short: "扫描存储占用、全局 npm/cargo 包与工作区项目产物",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := env.getApp()
			if err != nil {
				return err
			}
			report, err := a.Engine.DepsScan(cmd.Context())
			if err != nil {
				return err
			}
			if env.opts.JSON {
				return env.printJSON(report)
			}
			printStorageReport(os.Stdout, report)
			return nil
		},
	}
}

func newDepsCleanCommand(env *cliEnv) *cobra.Command {
	var permanent bool
	cmd := &cobra.Command{
		Use:   "clean <location-id> [location-id...]",
		Short: "清理缓存或项目产物（默认移入隔离区，可恢复）",
		Args:  cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := env.getApp()
			if err != nil {
				return err
			}
			mode := "quarantine"
			if permanent {
				mode = "permanent"
			}
			plan, err := a.Engine.PlanCleanup(cmd.Context(), domain.CleanupRequest{IDs: args, Mode: mode})
			if err != nil {
				return err
			}
			return env.runPlan(cmd.Context(), plan, "清理")
		},
	}
	cmd.Flags().BoolVar(&permanent, "permanent", false, "永久删除而不移入隔离区（不可恢复）")
	return cmd
}

func isEnvKeyToken(s string) bool {
	if s == "" || s[0] < 'A' || s[0] > 'Z' {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'A' && c <= 'Z') || c == '_' || (i > 0 && c >= '0' && c <= '9') {
			continue
		}
		return false
	}
	return true
}

func parseRelocateLocation(arg string) (locationID, provider, envKey string) {
	locationID = strings.TrimSpace(arg)
	// <provider>:<KEY>（如 go:GOPATH、rust:CARGO_HOME、node:NPM_CONFIG_PREFIX）
	// 可直接按环境变量或配置键定位迁移目录，无需先扫描 storage location ID。
	if p, k, ok := strings.Cut(locationID, ":"); ok && p != "" && isEnvKeyToken(k) {
		return "", p, k
	}
	return locationID, "", ""
}

func newDepsRelocateCommand(env *cliEnv) *cobra.Command {
	var removeOld bool
	cmd := &cobra.Command{
		Use:   "relocate <location-id> <destination>",
		Short: "迁移可重定位缓存与目录（Go、Rust、Node.js、Java、Python、.NET）并更新配置或用户环境变量",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := env.getApp()
			if err != nil {
				return err
			}
			locationID, provider, envKey := parseRelocateLocation(args[0])
			plan, err := a.Engine.PlanRelocate(cmd.Context(), domain.RelocateRequest{
				LocationID:  locationID,
				Provider:    provider,
				EnvKey:      envKey,
				Destination: args[1],
				RemoveOld:   removeOld,
			})
			if err != nil {
				return err
			}
			return env.runPlan(cmd.Context(), plan, "迁移缓存")
		},
	}
	cmd.Flags().BoolVar(&removeOld, "remove-old", false, "配置验证成功后删除旧缓存/旧目录")
	return cmd
}

func newDepsQuarantineCommand(env *cliEnv) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "quarantine",
		Short: "查看、恢复或永久删除隔离区中的缓存",
	}
	cmd.AddCommand(
		&cobra.Command{
			Use:   "list",
			Short: "列出隔离区记录",
			Args:  cobra.NoArgs,
			RunE: func(cmd *cobra.Command, args []string) error {
				a, err := env.getApp()
				if err != nil {
					return err
				}
				records, err := a.Engine.ListQuarantine(cmd.Context())
				if err != nil {
					return err
				}
				if env.opts.JSON {
					return env.printJSON(records)
				}
				printQuarantine(os.Stdout, records)
				return nil
			},
		},
		&cobra.Command{
			Use:   "restore <quarantine-id>",
			Short: "将隔离目录恢复到原位置",
			Args:  cobra.ExactArgs(1),
			RunE: func(cmd *cobra.Command, args []string) error {
				a, err := env.getApp()
				if err != nil {
					return err
				}
				plan, err := a.Engine.PlanRestoreQuarantine(cmd.Context(), args[0])
				if err != nil {
					return err
				}
				return env.runPlan(cmd.Context(), plan, "恢复隔离目录")
			},
		},
		&cobra.Command{
			Use:   "purge <quarantine-id>",
			Short: "永久删除隔离区中的目录（不可恢复）",
			Args:  cobra.ExactArgs(1),
			RunE: func(cmd *cobra.Command, args []string) error {
				a, err := env.getApp()
				if err != nil {
					return err
				}
				plan, err := a.Engine.PlanPurgeQuarantine(cmd.Context(), args[0])
				if err != nil {
					return err
				}
				return env.runPlan(cmd.Context(), plan, "永久删除隔离目录")
			},
		},
	)
	return cmd
}

func newDepsPackageCommand(env *cliEnv) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "package",
		Short: "卸载或升级全局 npm/cargo 工具包",
	}
	cmd.AddCommand(
		&cobra.Command{
			Use:   "uninstall <package-id>",
			Short: "通过包管理器卸载全局包",
			Args:  cobra.ExactArgs(1),
			RunE: func(cmd *cobra.Command, args []string) error {
				a, err := env.getApp()
				if err != nil {
					return err
				}
				plan, err := a.Engine.PlanPackageUninstall(cmd.Context(), domain.PackageActionRequest{PackageID: args[0]})
				if err != nil {
					return err
				}
				return env.runPlan(cmd.Context(), plan, "卸载全局包")
			},
		},
		&cobra.Command{
			Use:   "upgrade <package-id>",
			Short: "通过包管理器升级全局包到最新版本",
			Args:  cobra.ExactArgs(1),
			RunE: func(cmd *cobra.Command, args []string) error {
				a, err := env.getApp()
				if err != nil {
					return err
				}
				plan, err := a.Engine.PlanPackageUpgrade(cmd.Context(), domain.PackageActionRequest{PackageID: args[0]})
				if err != nil {
					return err
				}
				return env.runPlan(cmd.Context(), plan, "升级全局包")
			},
		},
	)
	return cmd
}
