// Package cli implements the `lambda` command line interface on top of the
// shared engine and app packages.
package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/jeanhua/lambda/internal/app"
	"github.com/jeanhua/lambda/internal/domain"
	"github.com/jeanhua/lambda/internal/planner"
)

// Options holds global CLI flags.
type Options struct {
	JSON    bool
	Yes     bool
	DryRun  bool
	NoColor bool
}

type cliEnv struct {
	version   string
	commit    string
	buildDate string
	opts      *Options

	once sync.Once
	app  *app.App
	err  error

	mu            sync.Mutex
	printingPlans map[string]bool
	stderrTTY     bool
	stdinTTY      bool
}

func newCLIEnv(opts *Options, version, commit, buildDate string) *cliEnv {
	return &cliEnv{
		version:       version,
		commit:        commit,
		buildDate:     buildDate,
		opts:          opts,
		printingPlans: map[string]bool{},
		stderrTTY:     term.IsTerminal(int(os.Stderr.Fd())),
		stdinTTY:      term.IsTerminal(int(os.Stdin.Fd())),
	}
}

func (e *cliEnv) getApp() (*app.App, error) {
	e.once.Do(func() {
		a, err := app.New(app.Options{
			Version:   e.version,
			Commit:    e.commit,
			BuildDate: e.buildDate,
		})
		if err != nil {
			e.err = err
			return
		}
		a.Engine.OnTaskEvent(e.handleTaskEvent)
		e.app = a
	})
	return e.app, e.err
}

func (e *cliEnv) setPrinting(planID string, on bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if on {
		e.printingPlans[planID] = true
	} else {
		delete(e.printingPlans, planID)
	}
}

func (e *cliEnv) isPrinting(planID string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.printingPlans[planID]
}

// handleTaskEvent renders live task progress and logs to stderr while a plan
// is being applied by this process. JSON mode stays clean.
func (e *cliEnv) handleTaskEvent(ev domain.TaskEvent) {
	if e.opts.JSON || !e.isPrinting(ev.Task.PlanID) {
		return
	}
	switch ev.Type {
	case "log":
		fmt.Fprintf(os.Stderr, "  [%s] %s\n", strings.ToUpper(ev.Level), ev.Message)
	case "status":
		switch ev.Task.Status {
		case domain.TaskRunning:
			fmt.Fprintf(os.Stderr, "任务 %s 开始执行...\n", ev.Task.ID)
		case domain.TaskFailed:
			fmt.Fprintf(os.Stderr, "任务失败: %s\n", ev.Task.Error)
		case domain.TaskCanceled:
			fmt.Fprintln(os.Stderr, "任务已取消")
		}
	case "progress":
		if e.stderrTTY {
			msg := ev.Task.Message
			if r := []rune(msg); len(r) > 70 {
				msg = string(r[:70]) + "…"
			}
			fmt.Fprintf(os.Stderr, "\r  %3d%% %s\033[K", ev.Task.Progress, msg)
		}
	}
}

func (e *cliEnv) printJSON(v any) error {
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	return enc.Encode(v)
}

func (e *cliEnv) confirm(plan domain.Plan) (bool, error) {
	if e.opts.Yes {
		return true, nil
	}
	if !e.stdinTTY {
		return false, fmt.Errorf("当前输入不是交互终端，执行前需要通过 --yes 明确确认")
	}
	if plan.Destructive {
		fmt.Fprintf(os.Stderr, "此操作包含破坏性变更（不可自动撤销）。如确认执行请输入 yes: ")
	} else {
		fmt.Fprintf(os.Stderr, "确认执行该方案？[y/N]: ")
	}
	reader := bufio.NewReader(os.Stdin)
	line, err := reader.ReadString('\n')
	if err != nil && strings.TrimSpace(line) == "" {
		fmt.Fprintln(os.Stderr)
		return false, nil
	}
	ans := strings.ToLower(strings.TrimSpace(line))
	if plan.Destructive {
		return ans == "yes", nil
	}
	return ans == "y" || ans == "yes", nil
}

type appliedPlanResult struct {
	Plan domain.Plan `json:"plan"`
	Task domain.Task `json:"task"`
}

// runPlan previews and applies a plan according to the global flags.
func (e *cliEnv) runPlan(ctx context.Context, plan domain.Plan, action string) error {
	if e.opts.DryRun || plan.Manual {
		if e.opts.JSON {
			return e.printJSON(plan)
		}
		printPlan(os.Stdout, plan)
		fmt.Fprintln(os.Stdout)
		if plan.Manual {
			fmt.Fprintln(os.Stdout, "该方案需要手动执行，Lambda 不会自动运行以上命令。")
		} else {
			fmt.Fprintln(os.Stdout, "（dry-run：未执行任何修改）")
		}
		return nil
	}
	if !e.opts.JSON {
		printPlan(os.Stdout, plan)
		fmt.Fprintln(os.Stdout)
	}
	ok, err := e.confirm(plan)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("已取消")
	}
	a, err := e.getApp()
	if err != nil {
		return err
	}
	e.setPrinting(plan.ID, true)
	defer e.setPrinting(plan.ID, false)
	if !e.opts.JSON {
		fmt.Fprintln(os.Stderr, "正在执行方案...")
	}
	task, err := a.Engine.ApplyAndWait(ctx, plan.ID)
	if e.stderrTTY && !e.opts.JSON {
		fmt.Fprint(os.Stderr, "\r\033[K")
	}
	if err != nil {
		return err
	}
	if e.opts.JSON {
		return e.printJSON(appliedPlanResult{Plan: plan, Task: task})
	}
	fmt.Fprintf(os.Stdout, "✓ %s\n", task.Message)
	fmt.Fprintf(os.Stdout, "任务 %s 已完成。\n", task.ID)
	return nil
}

// NewRootCommand builds the root cobra command.
func NewRootCommand(version, commit, buildDate string) *cobra.Command {
	opts := &Options{}
	env := newCLIEnv(opts, version, commit, buildDate)
	root := &cobra.Command{
		Use:           "lambda",
		Short:         "Lambda 工具链管理器",
		Long:          "Lambda 是一个模块化的本机工具链管理器：检测、安装、升级、激活工具链，管理镜像配置、依赖缓存与健康诊断。",
		SilenceUsage:  true,
		SilenceErrors: true,
		PersistentPreRunE: func(cmd *cobra.Command, args []string) error {
			// Commands that need the app will initialize it lazily; validate flags here.
			return nil
		},
	}
	root.CompletionOptions.DisableDefaultCmd = true
	root.PersistentFlags().BoolVar(&opts.JSON, "json", false, "以 JSON 格式输出结果")
	root.PersistentFlags().BoolVarP(&opts.Yes, "yes", "y", false, "跳过交互确认（脚本/CI 中必须显式提供）")
	root.PersistentFlags().BoolVar(&opts.DryRun, "dry-run", false, "只生成并展示方案，不执行任何修改")
	root.PersistentFlags().BoolVar(&opts.NoColor, "no-color", false, "禁用终端颜色输出")

	root.AddCommand(
		newVersionCommand(env),
		newProvidersCommand(env),
		newScanCommand(env),
		newListCommand(env),
		newVersionsCommand(env),
		newInstallCommand(env),
		newAdoptCommand(env),
		newUpgradeCommand(env),
		newUninstallCommand(env),
		newActivateCommand(env),
		newDeactivateCommand(env),
		newUpdatesCommand(env),
		newConfigCommand(env),
		newDepsCommand(env),
		newDoctorCommand(env),
		newTasksCommand(env),
		newSettingsCommand(env),
	)
	return root
}

// Execute runs the CLI and returns the process exit code.
func Execute(ctx context.Context, version, commit, buildDate string) int {
	root := NewRootCommand(version, commit, buildDate)
	root.SetOut(os.Stdout)
	root.SetErr(os.Stderr)
	err := root.ExecuteContext(ctx)
	if err == nil {
		return 0
	}
	if errors.Is(err, context.Canceled) {
		fmt.Fprintln(os.Stderr, "操作已取消")
		return 130
	}
	var manualErr planner.ErrManualAction
	if errors.As(err, &manualErr) {
		fmt.Fprintln(os.Stderr, "该操作需要手动执行以下命令：")
		for _, c := range manualErr.Commands {
			fmt.Fprintln(os.Stderr, "  "+c)
		}
		return 0
	}
	fmt.Fprintf(os.Stderr, "错误: %v\n", err)
	return 1
}

func printPlan(w io.Writer, p domain.Plan) {
	fmt.Fprintf(w, "方案 %s\n", p.ID)
	fmt.Fprintf(w, "标题: %s\n", p.Title)
	if p.Provider != "" {
		fmt.Fprintf(w, "工具链: %s    操作: %s\n", p.Provider, p.Operation)
	} else {
		fmt.Fprintf(w, "操作: %s\n", p.Operation)
	}
	if p.Summary != "" {
		fmt.Fprintf(w, "摘要: %s\n", p.Summary)
	}
	if p.TargetDescription != "" {
		fmt.Fprintf(w, "目标: %s\n", p.TargetDescription)
	}
	var flags []string
	if p.Destructive {
		flags = append(flags, "破坏性操作")
	}
	if p.RequiresElevation {
		flags = append(flags, "需要管理员权限")
	}
	if p.RequiresRestart {
		flags = append(flags, "需要重启终端/应用")
	}
	if p.Manual {
		flags = append(flags, "需手动执行")
	}
	if len(flags) > 0 {
		fmt.Fprintf(w, "标记: %s\n", strings.Join(flags, " / "))
	}
	if p.EstimatedDownloadBytes > 0 {
		fmt.Fprintf(w, "预计下载: %s\n", formatBytes(p.EstimatedDownloadBytes))
	}
	if p.EstimatedDiskBytes > 0 {
		fmt.Fprintf(w, "预计占用磁盘: %s\n", formatBytes(p.EstimatedDiskBytes))
	}
	fmt.Fprintln(w, "步骤:")
	if len(p.Steps) == 0 {
		fmt.Fprintln(w, "  （无步骤说明）")
	}
	for i, s := range p.Steps {
		line := fmt.Sprintf("  %d. %s", i+1, s.Title)
		if s.Kind != "" {
			line += fmt.Sprintf(" [%s]", s.Kind)
		}
		if s.Risk != "" && s.Risk != "low" {
			line += fmt.Sprintf(" (风险: %s)", s.Risk)
		}
		fmt.Fprintln(w, line)
		if s.Target != "" {
			fmt.Fprintf(w, "     目标: %s\n", s.Target)
		}
		if s.Description != "" {
			fmt.Fprintf(w, "     %s\n", s.Description)
		}
	}
	if len(p.Commands) > 0 {
		fmt.Fprintln(w, "手动命令:")
		for _, c := range p.Commands {
			fmt.Fprintf(w, "  $ %s\n", c)
		}
	}
	if len(p.Warnings) > 0 {
		fmt.Fprintln(w, "警告:")
		for _, warning := range p.Warnings {
			fmt.Fprintf(w, "  ! %s\n", warning)
		}
	}
}
