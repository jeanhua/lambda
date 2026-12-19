package rust

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
	"github.com/jeanhua/lambda/internal/fetch"
	"github.com/jeanhua/lambda/internal/planner"
)

var rustupDistBaseURL = "https://static.rust-lang.org/rustup/dist"

func rustupInitURL(triple, goos string) string {
	return strings.TrimRight(rustupDistBaseURL, "/") + "/" + triple + "/" + exeName("rustup-init", goos)
}

func rustupInitCachePath(rt *core.Runtime) string {
	return filepath.Join(rt.Paths.DownloadsDir, providerID, exeName("rustup-init", rt.GOOS))
}

func ensureInstallTargetsAbsent(toolchainsRoot, dirName, altDirName string) error {
	for _, name := range []string{dirName, altDirName} {
		if name == "" {
			continue
		}
		p := filepath.Join(toolchainsRoot, name)
		_, err := os.Lstat(p)
		if err == nil {
			return fmt.Errorf("Rust 工具链已安装：目标目录已存在（%s）", p)
		}
		if !os.IsNotExist(err) {
			return fmt.Errorf("检查工具链目录失败（%s）：%w", p, err)
		}
	}
	return nil
}

func verifyInstalledToolchain(toolchainsRoot, dirName, altDirName, goos string) (string, string, error) {
	for _, name := range []string{dirName, altDirName} {
		if name == "" {
			continue
		}
		dir := filepath.Join(toolchainsRoot, name)
		if !dirExists(dir) {
			continue
		}
		if exe, ok := findExecutable(filepath.Join(dir, "bin"), "rustc", goos); ok {
			return dir, exe, nil
		}
	}
	return "", "", fmt.Errorf("安装后校验失败：未找到工具链目录或 bin/rustc 可执行文件（预期 %s）", filepath.Join(toolchainsRoot, dirName))
}

// PlanInstall implements core.Installer. It either bootstraps a managed
// rustup with rustup-init or delegates to the existing managed rustup binary.
func (p *provider) PlanInstall(ctx context.Context, rt *core.Runtime, req domain.InstallRequest) (*planner.Plan, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	triple, err := hostTriple(rt.GOOS, rt.GOARCH)
	if err != nil {
		return nil, err
	}
	arg, err := normalizeToolchainArg(req.Version)
	if err != nil {
		return nil, err
	}
	canonical := canonicalToolchainVersion(arg)
	dirName := canonical + "-" + triple
	altDirName := ""
	if arg != canonical {
		altDirName = arg + "-" + triple
	}

	managedRoot, customRoot, err := core.ResolveInstallRoot(rt, req.InstallRoot, managedRootFor(rt))
	if err != nil {
		return nil, err
	}
	rustupHome := filepath.Join(managedRoot, "rustup")
	cargoHome := filepath.Join(managedRoot, "cargo")
	toolchainsRoot := filepath.Join(rustupHome, "toolchains")
	toolchainDir := filepath.Join(toolchainsRoot, dirName)
	if err := ensureInstallTargetsAbsent(toolchainsRoot, dirName, altDirName); err != nil {
		return nil, err
	}

	rustcPath := filepath.Join(toolchainDir, "bin", exeName("rustc", rt.GOOS))
	managedRustupPath := filepath.Join(cargoHome, "bin", exeName("rustup", rt.GOOS))
	needBootstrap := !fileExists(managedRustupPath)

	predictedVersion := arg
	if versionToolchainRe.MatchString(arg) {
		predictedVersion = canonical
	}
	target := domain.Installation{
		ID:         core.InstallationID(providerID, core.CanonicalPath(toolchainDir)),
		Provider:   providerID,
		Name:       dirName,
		Version:    predictedVersion,
		Path:       toolchainDir,
		Executable: rustcPath,
		Source:     sourceManaged,
		Managed:    !customRoot,
		Activation: &domain.Activation{
			PathDirs: []string{filepath.Join(cargoHome, "bin")},
			Env: map[string]string{
				"RUSTUP_HOME":      rustupHome,
				"CARGO_HOME":       cargoHome,
				"RUSTUP_TOOLCHAIN": dirName,
			},
		},
		Details: map[string]string{
			"rustupHome": rustupHome,
			"cargoHome":  cargoHome,
			"toolchain":  dirName,
		},
	}

	warnings := []string{
		fmt.Sprintf("安装仅写入目标目录（%s），不会修改系统 PATH 或用户环境变量。", managedRoot),
	}
	if customRoot {
		warnings = append(warnings, core.CustomInstallRootWarning(managedRoot))
	}
	steps := make([]domain.PlanStep, 0, 3)
	initURL := rustupInitURL(triple, rt.GOOS)
	if needBootstrap {
		warnings = append(warnings, "尚未安装 Lambda 托管的 rustup，将先下载 rustup-init 并初始化托管环境。")
		steps = append(steps,
			planner.Step("下载并校验 rustup-init", "download", rustupInitCachePath(rt), "low",
				fmt.Sprintf("从 %s 下载 rustup-init 并校验 SHA-256，缓存到 Lambda 下载目录。", initURL)),
			planner.Step("初始化托管 rustup 并安装工具链", "install", toolchainDir, "medium",
				fmt.Sprintf("运行 rustup-init（-y --no-modify-path --profile default --default-toolchain %s），RUSTUP_HOME=%s，CARGO_HOME=%s。", arg, rustupHome, cargoHome)),
			planner.Step("校验工具链安装结果", "verify", toolchainDir, "low",
				"确认工具链目录与 bin/rustc 可执行文件已创建。"),
		)
	} else {
		steps = append(steps,
			planner.Step("安装 Rust 工具链", "install", toolchainDir, "medium",
				fmt.Sprintf("运行托管 rustup toolchain install %s --profile default，RUSTUP_HOME=%s，CARGO_HOME=%s。", arg, rustupHome, cargoHome)),
			planner.Step("校验工具链安装结果", "verify", toolchainDir, "low",
				"确认工具链目录与 bin/rustc 可执行文件已创建。"),
		)
	}

	summary := fmt.Sprintf("使用 Lambda 托管的 rustup 安装 Rust 工具链 %s（profile: default），安装到 %s。", arg, toolchainDir)
	if needBootstrap {
		summary = fmt.Sprintf("下载并校验 rustup-init 后，在 %s 中安装 Rust 工具链 %s（profile: default）。", managedRoot, arg)
	}
	planSpec := domain.Plan{
		Provider:           providerID,
		Operation:          "install",
		Title:              fmt.Sprintf("安装 Rust 工具链（%s）", arg),
		Summary:            summary,
		Warnings:           warnings,
		Steps:              steps,
		EstimatedDiskBytes: toolchainDiskEstimate,
		TargetDescription:  toolchainDir,
	}
	if needBootstrap {
		planSpec.EstimatedDownloadBytes = rustupInitEstimatedBytes
	}

	apply := func(ctx context.Context, rep planner.Reporter) (domain.PlanResult, error) {
		if err := ctx.Err(); err != nil {
			return domain.PlanResult{}, err
		}
		if err := ensureInstallTargetsAbsent(toolchainsRoot, dirName, altDirName); err != nil {
			return domain.PlanResult{}, err
		}
		rep.Progress(0, "正在准备安装 Rust 工具链...")

		if needBootstrap {
			cachePath := rustupInitCachePath(rt)
			rep.Progress(-1, "正在获取 rustup-init 校验和...")
			dlErr := func() error {
				lock := rt.DownloadLock(cachePath)
				lock.Lock()
				defer lock.Unlock()

				checksumData, err := fetch.GetBytes(ctx, rt.HTTP, initURL+".sha256", maxChecksumBytes)
				if err != nil {
					return fmt.Errorf("获取 rustup-init SHA-256 校验和失败: %w", err)
				}
				expected, err := parseSHA256Checksum(checksumData)
				if err != nil {
					return fmt.Errorf("解析 rustup-init SHA-256 校验和失败: %w", err)
				}
				rep.Progress(5, "正在下载 rustup-init...")
				err = fetch.DownloadFile(ctx, rt.HTTP, initURL, cachePath, fetch.DownloadOptions{
					ExpectedSHA256: expected,
					Progress: func(done, total int64) {
						if total > 0 {
							pct := 5 + int(done*55/total)
							if pct > 60 {
								pct = 60
							}
							if pct < 5 {
								pct = 5
							}
							rep.Progress(pct, fmt.Sprintf("正在下载 rustup-init（%d%%）", pct))
						} else {
							rep.Progress(-1, "正在下载 rustup-init...")
						}
					},
				})
				if err != nil {
					return fmt.Errorf("下载 rustup-init 失败: %w", err)
				}
				return nil
			}()
			if dlErr != nil {
				return domain.PlanResult{}, dlErr
			}
			if rt.GOOS != "windows" {
				if err := os.Chmod(cachePath, 0o755); err != nil {
					return domain.PlanResult{}, fmt.Errorf("设置 rustup-init 可执行权限失败: %w", err)
				}
			}
			rep.Progress(65, "正在初始化 rustup 并安装工具链...")
			res, runErr := rt.Exec.Run(ctx, core.ExecRequest{
				Command: cachePath,
				Args:    []string{"-y", "--no-modify-path", "--profile", "default", "--default-toolchain", arg},
				Env:     rustupCommandEnv(rt, rustupHome, cargoHome),
				Timeout: installTimeout,
			})
			if runErr != nil {
				return domain.PlanResult{}, fmt.Errorf("rustup-init 初始化 Rust 工具链失败: %s", describeExecError(res, runErr))
			}
		} else {
			rep.Progress(20, "正在使用托管 rustup 安装工具链...")
			res, runErr := rt.Exec.Run(ctx, core.ExecRequest{
				Command: managedRustupPath,
				Args:    []string{"toolchain", "install", arg, "--profile", "default"},
				Env:     rustupCommandEnv(rt, rustupHome, cargoHome),
				Timeout: installTimeout,
			})
			if runErr != nil {
				return domain.PlanResult{}, fmt.Errorf("rustup 安装 Rust 工具链失败: %s", describeExecError(res, runErr))
			}
		}

		rep.Progress(90, "正在校验工具链安装结果...")
		actualDir, rustcExe, err := verifyInstalledToolchain(toolchainsRoot, dirName, altDirName, rt.GOOS)
		if err != nil {
			return domain.PlanResult{}, err
		}
		if !core.SamePath(actualDir, target.Path) {
			target.Path = actualDir
			target.Name = filepath.Base(actualDir)
			target.ID = core.InstallationID(providerID, core.CanonicalPath(actualDir))
			target.Details["toolchain"] = target.Name
			target.Activation.Env["RUSTUP_TOOLCHAIN"] = target.Name
		}
		target.Executable = rustcExe
		if ctx.Err() == nil {
			if version, rawVersion := probeRustcVersion(ctx, rt, rustcExe); version != "" {
				target.Version = version
				target.RawVersion = rawVersion
			}
		}
		rep.Progress(100, "Rust 工具链安装完成")
		return domain.PlanResult{
			Message: fmt.Sprintf("Rust 工具链 %s 已安装", target.Name),
			Outputs: map[string]string{
				"toolchain":  target.Name,
				"rustupHome": rustupHome,
				"cargoHome":  cargoHome,
			},
			ChangedPaths: []string{actualDir},
		}, nil
	}

	plan := planner.New(planSpec, apply)
	plan.Target = &target
	plan.ActivateAfter = req.Activate
	if customRoot {
		plan.RegisterScanDir = rustupHome
	}
	return plan, nil
}

// PlanUpgrade implements core.Installer. Only rolling rustup channels
// (stable/beta/nightly, including dated forms) are updated in place.
func (p *provider) PlanUpgrade(ctx context.Context, rt *core.Runtime, inst domain.Installation) (*planner.Plan, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	switch inst.Source {
	case sourceManaged, sourceRustup:
	case sourcePath:
		return nil, fmt.Errorf("独立安装（PATH）的 Rust 工具链 %q 不支持原地升级；请安装新版本工具链后切换使用。", installationLabel(inst))
	default:
		return nil, fmt.Errorf("来源为 %q 的 Rust 工具链不支持原地升级；请安装新版本工具链后切换使用。", inst.Source)
	}
	triple, err := hostTriple(rt.GOOS, rt.GOARCH)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(inst.Path) == "" {
		return nil, fmt.Errorf("工具链 %q 缺少安装路径，无法升级", installationLabel(inst))
	}
	dirName := filepath.Base(filepath.Clean(inst.Path))
	if dirName == "." || dirName == string(filepath.Separator) || dirName == "" {
		dirName = strings.TrimSpace(inst.Name)
	}
	channel := channelFromDirName(dirName, triple)
	if channel == "" {
		// Installation.Name mirrors the toolchain directory name detected in
		// managed/system homes; use it when the caller's path basename does not
		// carry a recognizable channel (for example a relocated directory).
		if name := strings.TrimSpace(inst.Name); name != "" && !core.SamePath(filepath.Base(filepath.Clean(inst.Path)), name) {
			if nameChannel := channelFromDirName(name, triple); nameChannel != "" {
				channel = nameChannel
			}
			dirName = name
		}
	}
	if !isUpgradableChannel(channel) {
		return nil, fmt.Errorf("工具链 %q 是固定版本、自定义工具链或无法识别的通道，Lambda 不会原地升级固定版本；请安装较新的 Rust 版本后切换使用。", dirName)
	}

	rustupHome := ""
	cargoHome := ""
	if inst.Details != nil {
		rustupHome = strings.TrimSpace(inst.Details["rustupHome"])
		cargoHome = strings.TrimSpace(inst.Details["cargoHome"])
	}
	if rustupHome == "" && inst.Activation != nil {
		rustupHome = strings.TrimSpace(inst.Activation.Env["RUSTUP_HOME"])
	}
	if cargoHome == "" && inst.Activation != nil {
		cargoHome = strings.TrimSpace(inst.Activation.Env["CARGO_HOME"])
	}
	if rustupHome == "" {
		parent := filepath.Dir(filepath.Clean(inst.Path))
		if strings.EqualFold(filepath.Base(parent), "toolchains") {
			rustupHome = filepath.Dir(parent)
		}
	}
	if inst.Source == sourceManaged {
		if rustupHome == "" {
			rustupHome = managedRustupHome(rt)
		}
		if cargoHome == "" {
			cargoHome = managedCargoHome(rt)
		}
	} else {
		if rustupHome == "" {
			rustupHome = systemRustupHome(rt)
		}
		if cargoHome == "" {
			cargoHome = systemCargoHome(rt)
		}
	}

	var rustupPath string
	if inst.Source == sourceManaged {
		candidate := filepath.Join(cargoHome, "bin", exeName("rustup", rt.GOOS))
		if !fileExists(candidate) {
			return nil, fmt.Errorf("未找到 Lambda 托管的 rustup 可执行文件：%s；请重新安装 Rust 工具链。", candidate)
		}
		rustupPath = candidate
	} else {
		if p, err := rt.Exec.LookPath("rustup"); err == nil && strings.TrimSpace(p) != "" {
			rustupPath = strings.TrimSpace(p)
		} else {
			candidate := filepath.Join(cargoHome, "bin", exeName("rustup", rt.GOOS))
			if fileExists(candidate) {
				rustupPath = candidate
			}
		}
		if rustupPath == "" {
			return nil, fmt.Errorf("未找到 rustup 可执行文件（PATH 与 %s 中均不存在）；请确认 rustup 已正确安装。", filepath.Join(cargoHome, "bin", exeName("rustup", rt.GOOS)))
		}
	}

	rustcPath := filepath.Join(inst.Path, "bin", exeName("rustc", rt.GOOS))
	steps := []domain.PlanStep{
		planner.Step("更新 Rust 工具链通道", "upgrade", inst.Path, "medium",
			fmt.Sprintf("运行 rustup update %s（RUSTUP_HOME=%s，CARGO_HOME=%s）。", channel, rustupHome, cargoHome)),
		planner.Step("校验 rustc 可执行文件", "verify", rustcPath, "low",
			"确认原地更新后工具链目录中的 rustc 仍然可用。"),
	}
	warnings := []string{
		"原地升级会更新该通道当前安装的文件；若正在使用该工具链，建议先结束相关构建进程。",
	}

	target := inst
	apply := func(ctx context.Context, rep planner.Reporter) (domain.PlanResult, error) {
		if err := ctx.Err(); err != nil {
			return domain.PlanResult{}, err
		}
		rep.Progress(5, "正在更新 Rust 工具链...")
		res, runErr := rt.Exec.Run(ctx, core.ExecRequest{
			Command: rustupPath,
			Args:    []string{"update", channel},
			Env:     rustupCommandEnv(rt, rustupHome, cargoHome),
			Timeout: upgradeTimeout,
		})
		if runErr != nil {
			return domain.PlanResult{}, fmt.Errorf("升级 Rust 工具链失败: %s", describeExecError(res, runErr))
		}
		rep.Progress(90, "正在校验 rustc 可执行文件...")
		exe, ok := findExecutable(filepath.Join(inst.Path, "bin"), "rustc", rt.GOOS)
		if !ok {
			return domain.PlanResult{}, fmt.Errorf("升级后校验失败：未找到 rustc 可执行文件（%s）", rustcPath)
		}
		target.Executable = exe
		if ctx.Err() == nil {
			if version, rawVersion := probeRustcVersion(ctx, rt, exe); version != "" {
				target.Version = version
				target.RawVersion = rawVersion
			}
		}
		rep.Progress(100, "Rust 工具链已更新")
		return domain.PlanResult{
			Message: fmt.Sprintf("Rust 工具链 %s 已更新", dirName),
			Outputs: map[string]string{
				"toolchain":  dirName,
				"channel":    channel,
				"rustupHome": rustupHome,
				"cargoHome":  cargoHome,
			},
			ChangedPaths: []string{inst.Path},
		}, nil
	}

	plan := planner.New(domain.Plan{
		Provider:          providerID,
		Operation:         "upgrade",
		Title:             fmt.Sprintf("升级 Rust 工具链（%s）", dirName),
		Summary:           fmt.Sprintf("通过 rustup update %s 原地更新工具链 %s（RUSTUP_HOME=%s）。", channel, dirName, rustupHome),
		Warnings:          warnings,
		Steps:             steps,
		TargetDescription: inst.Path,
	}, apply)
	plan.Target = &target
	plan.ActivateAfter = inst.Active || inst.Selected
	return plan, nil
}

// PlanUninstall implements core.Installer. It removes managed toolchains
// inside Lambda's rust root and refuses active installations. Non-managed
// installations produce manual uninstall guidance (rustup command for system
// rustup toolchains, directory removal otherwise).
func (p *provider) PlanUninstall(ctx context.Context, rt *core.Runtime, inst domain.Installation) (*planner.Plan, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if rt == nil {
		return nil, fmt.Errorf("缺少运行时")
	}
	if !inst.Managed || (inst.Source != sourceManaged && inst.Source != "") {
		return p.planManualUninstall(rt, inst)
	}
	managedRoot := managedRootFor(rt)
	managedRustup := managedRustupHome(rt)
	managedCargo := managedCargoHome(rt)
	if strings.TrimSpace(inst.Path) == "" || !core.IsWithin(managedRoot, inst.Path) {
		return nil, fmt.Errorf("拒绝卸载位于 Lambda 托管目录之外的 Rust 工具链：%s", inst.Path)
	}
	toolchainsRoot := filepath.Join(managedRustup, "toolchains")
	if core.SamePath(inst.Path, managedRoot) ||
		core.SamePath(inst.Path, managedRustup) ||
		core.SamePath(inst.Path, managedCargo) ||
		core.SamePath(inst.Path, toolchainsRoot) {
		return nil, fmt.Errorf("拒绝卸载 Lambda 托管目录本身：%s", inst.Path)
	}
	if inst.Active {
		return nil, fmt.Errorf("无法卸载当前激活的 Rust 工具链 %q；请先切换到其他工具链或取消激活。", installationLabel(inst))
	}
	name := strings.TrimSpace(inst.Name)
	if name == "" {
		name = filepath.Base(filepath.Clean(inst.Path))
	}
	if err := validateToolchainDirName(name); err != nil {
		return nil, err
	}
	rustupPath := filepath.Join(managedCargo, "bin", exeName("rustup", rt.GOOS))

	steps := []domain.PlanStep{
		planner.Step("卸载 Lambda 托管的 Rust 工具链", "remove", inst.Path, "high",
			fmt.Sprintf("运行 rustup toolchain uninstall %s（RUSTUP_HOME=%s，CARGO_HOME=%s）。", name, managedRustup, managedCargo)),
		planner.Step("校验工具链目录已删除", "verify", inst.Path, "medium",
			"确认该工具链目录已从磁盘移除。"),
	}
	warnings := []string{
		"卸载会永久删除该工具链及其组件，且不会自动清理通过 cargo install 安装的全局工具；若仍有项目依赖该工具链，请谨慎操作。",
	}

	apply := func(ctx context.Context, rep planner.Reporter) (domain.PlanResult, error) {
		if err := ctx.Err(); err != nil {
			return domain.PlanResult{}, err
		}
		rep.Progress(5, "正在卸载 Rust 工具链...")
		res, runErr := rt.Exec.Run(ctx, core.ExecRequest{
			Command: rustupPath,
			Args:    []string{"toolchain", "uninstall", name},
			Env:     rustupCommandEnv(rt, managedRustup, managedCargo),
			Timeout: uninstallTimeout,
		})
		if runErr != nil {
			return domain.PlanResult{}, fmt.Errorf("卸载 Rust 工具链 %s 失败: %s", name, describeExecError(res, runErr))
		}
		rep.Progress(90, "正在校验工具链目录已删除...")
		if _, err := os.Lstat(inst.Path); err == nil {
			return domain.PlanResult{}, fmt.Errorf("卸载命令已执行，但工具链目录仍然存在：%s", inst.Path)
		} else if !os.IsNotExist(err) {
			return domain.PlanResult{}, fmt.Errorf("检查工具链目录失败（%s）：%w", inst.Path, err)
		}
		rep.Progress(100, "Rust 工具链已卸载")
		return domain.PlanResult{
			Message:      fmt.Sprintf("Rust 工具链 %s 已卸载", name),
			Outputs:      map[string]string{"toolchain": name, "path": inst.Path},
			ChangedPaths: []string{inst.Path},
		}, nil
	}

	return planner.New(domain.Plan{
		Provider:          providerID,
		Operation:         "uninstall",
		Title:             fmt.Sprintf("卸载 Rust 工具链（%s）", name),
		Summary:           fmt.Sprintf("使用 Lambda 托管的 rustup 卸载工具链 %s 并删除 %s。", name, inst.Path),
		Warnings:          warnings,
		Steps:             steps,
		Destructive:       true,
		TargetDescription: inst.Path,
	}, apply), nil
}

func (p *provider) planManualUninstall(rt *core.Runtime, inst domain.Installation) (*planner.Plan, error) {
	target, err := core.ValidateManualUninstallPath(rt, inst.Path)
	if err != nil {
		return nil, err
	}
	name := strings.TrimSpace(inst.Name)
	if inst.Details != nil {
		if toolchain := strings.TrimSpace(inst.Details["toolchain"]); toolchain != "" {
			name = toolchain
		}
	}
	if name == "" {
		name = filepath.Base(target)
	}
	warnings := []string{
		"该 Rust 工具链不属于 Lambda 托管安装，Lambda 不会自动删除它。",
		"卸载会永久删除该工具链及其组件，且不会自动清理通过 cargo install 安装的全局工具。",
	}
	if inst.Source == sourceRustup && validateToolchainDirName(name) == nil {
		rustupHome := ""
		cargoHome := ""
		if inst.Details != nil {
			rustupHome = strings.TrimSpace(inst.Details["rustupHome"])
			cargoHome = strings.TrimSpace(inst.Details["cargoHome"])
		}
		if rustupHome == "" {
			rustupHome = systemRustupHome(rt)
		}
		if cargoHome == "" {
			cargoHome = systemCargoHome(rt)
		}
		if inst.Active {
			warnings = append(warnings, "该工具链当前处于激活状态，请先切换工具链或取消激活并关闭占用该目录的进程。")
		}
		warnings = append(warnings, "请确认命令中的 RUSTUP_HOME 与 CARGO_HOME；Lambda 不会自动执行该命令。")
		command := rustupManualUninstallCommand(rt, rustupHome, cargoHome, name)
		summary := fmt.Sprintf("该 Rust 工具链（%s）由系统 rustup 管理，Lambda 不会自动卸载；请确认环境后手动执行卸载命令。", name)
		return planner.ManualPlan(domain.Plan{
			Provider:          providerID,
			Operation:         "uninstall",
			Title:             fmt.Sprintf("手动卸载 Rust 工具链（%s）", name),
			Summary:           summary,
			Warnings:          warnings,
			Destructive:       true,
			TargetDescription: target,
			CreatedAt:         rt.NowTime(),
		}, []string{command}, summary), nil
	}
	if inst.Active {
		warnings = append(warnings, "该工具链当前处于激活状态，请先切换工具链或取消激活并关闭占用该目录的进程。")
	}
	warnings = append(warnings,
		"该工具链可能是独立安装或由其他工具管理；若由 rustup 管理，建议优先使用 rustup toolchain uninstall。",
		"直接删除目录不会自动清理 PATH、RUSTUP_HOME 或 CARGO_HOME 等环境变量。",
	)
	command := core.ManualRemoveCommand(rt.GOOS, target)
	summary := fmt.Sprintf("该 Rust 工具链（%s）位于 Lambda 托管目录之外，Lambda 不会自动删除；请确认路径后手动执行卸载命令。", target)
	return planner.ManualPlan(domain.Plan{
		Provider:          providerID,
		Operation:         "uninstall",
		Title:             fmt.Sprintf("手动卸载 Rust 工具链（%s）", name),
		Summary:           summary,
		Warnings:          warnings,
		Destructive:       true,
		TargetDescription: target,
		CreatedAt:         rt.NowTime(),
	}, []string{command}, summary), nil
}

func rustupManualUninstallCommand(rt *core.Runtime, rustupHome, cargoHome, toolchain string) string {
	quote := func(value string) string { return core.ManualShellQuote(rt.GOOS, value) }
	if strings.EqualFold(rt.GOOS, "windows") {
		return fmt.Sprintf("$env:RUSTUP_HOME=%s; $env:CARGO_HOME=%s; rustup toolchain uninstall %s",
			quote(rustupHome), quote(cargoHome), quote(toolchain))
	}
	return fmt.Sprintf("RUSTUP_HOME=%s CARGO_HOME=%s rustup toolchain uninstall %s",
		quote(rustupHome), quote(cargoHome), quote(toolchain))
}
