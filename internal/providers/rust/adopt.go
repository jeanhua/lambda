package rust

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/jeanhua/lambda/internal/adopt"
	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
	"github.com/jeanhua/lambda/internal/fsutil"
	"github.com/jeanhua/lambda/internal/planner"
)

var _ core.Adopter = (*provider)(nil)

// rustupProxies lists the proxy entry points normally created by rustup-init.
// They are hard links (or copies on filesystems without hard links) to the
// rustup binary; rustup dispatches based on argv[0].
var rustupProxies = []string{
	"cargo", "rustc", "rustdoc",
	"rustfmt", "cargo-fmt",
	"cargo-clippy", "clippy-driver", "cargo-miri",
	"rust-gdb", "rust-gdbgui", "rust-lldb", "rls",
}

// PlanAdopt implements core.Adopter for external toolchains installed under a
// rustup toolchains directory. Standalone Rust installs are rejected because
// they do not carry the rustup metadata needed by the managed layout.
func (p *provider) PlanAdopt(ctx context.Context, rt *core.Runtime, inst domain.Installation, req domain.AdoptRequest) (*planner.Plan, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if rt == nil {
		return nil, fmt.Errorf("缺少运行时")
	}
	if req.Provider != "" && req.Provider != providerID {
		return nil, fmt.Errorf("请求的 provider %q 与 Rust 不匹配", req.Provider)
	}
	if inst.Managed || inst.Source == sourceManaged {
		return nil, fmt.Errorf("工具链 %q 已由 Lambda 托管，无需重复转入", installationLabel(inst))
	}
	if inst.Source != sourceRustup {
		return nil, fmt.Errorf("仅支持转入由 rustup 管理的外部 Rust 工具链；%q 不属于 rustup 安装，暂不支持自动转入托管", installationLabel(inst))
	}
	source := strings.TrimSpace(inst.Path)
	if source == "" {
		return nil, fmt.Errorf("工具链 %q 缺少安装路径，无法转入托管", installationLabel(inst))
	}
	toolchain := strings.TrimSpace(installationDetail(&inst, "toolchain"))
	if toolchain == "" {
		toolchain = filepath.Base(filepath.Clean(source))
	}
	if err := validateToolchainDirName(toolchain); err != nil {
		return nil, err
	}
	if !core.SamePath(filepath.Base(filepath.Clean(source)), toolchain) {
		return nil, fmt.Errorf("工具链名称 %q 与安装目录 %s 不一致，无法安全转入托管", toolchain, source)
	}
	version := strings.TrimSpace(inst.Version)
	if version == "" {
		return nil, fmt.Errorf("无法确定 Rust 工具链 %q 的版本，无法转入托管", toolchain)
	}

	extCargoHome := installationDetail(&inst, "cargoHome")
	if extCargoHome == "" && inst.Activation != nil {
		extCargoHome = strings.TrimSpace(inst.Activation.Env["CARGO_HOME"])
	}
	if extCargoHome == "" {
		extCargoHome = systemCargoHome(rt)
	}
	rustupSrc, _, err := findExternalRustup(rt, extCargoHome)
	if err != nil {
		return nil, err
	}

	rustupHome := managedRustupHome(rt)
	cargoHome := managedCargoHome(rt)
	toolchainsRoot := filepath.Join(rustupHome, "toolchains")
	target := filepath.Join(toolchainsRoot, toolchain)
	cargoBin := filepath.Join(cargoHome, "bin")
	rustcRel := filepath.Join("bin", exeName("rustc", rt.GOOS))

	activation := &domain.Activation{
		PathDirs: []string{cargoBin},
		Env: map[string]string{
			"RUSTUP_HOME":      rustupHome,
			"CARGO_HOME":       cargoHome,
			"RUSTUP_TOOLCHAIN": toolchain,
		},
		Notes: []string{
			"将 Lambda 托管的 Cargo bin 目录加入用户 PATH，并设置 RUSTUP_HOME、CARGO_HOME 与 RUSTUP_TOOLCHAIN。",
		},
	}
	extraSteps := []domain.PlanStep{
		planner.Step("准备托管 rustup 环境", "install", cargoBin, "low",
			fmt.Sprintf("复用外部 rustup 可执行文件（%s），在 %s 中创建 rustup、cargo、rustc 等代理入口，使托管工具链可被激活与升级。", rustupSrc, cargoBin)),
	}
	warnings := []string{
		"Lambda 使用独立的 RUSTUP_HOME 与 CARGO_HOME 管理转入的工具链，不会复用外部 Cargo 中已安装的全局工具或配置。",
		"删除原安装目录时仅移除该 Rust 工具链目录，不会修改或清理外部 rustup 的 settings.toml 与元数据；外部 rustup 后续可能仍将其视为已安装工具链。",
	}

	afterCommit := func(ctx context.Context, _ string, rep planner.Reporter) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		currentRustup, _, err := findExternalRustup(rt, extCargoHome)
		if err != nil {
			return err
		}
		if err := prepareManagedRustupProxy(rt.GOOS, currentRustup, cargoBin); err != nil {
			return err
		}
		if rep != nil {
			rep.Log("info", fmt.Sprintf("已在 %s 中准备托管 rustup 代理入口", cargoBin))
		}
		return nil
	}

	return adopt.Build(ctx, rt, adopt.Options{
		Provider:      providerID,
		Name:          toolchain,
		Label:         fmt.Sprintf("Rust 工具链（%s）", toolchain),
		Version:       version,
		RawVersion:    inst.RawVersion,
		SourcePath:    source,
		ManagedRoot:   toolchainsRoot,
		TargetPath:    target,
		ExecutableRel: rustcRel,
		Activation:    activation,
		Details: map[string]string{
			"rustupHome": rustupHome,
			"cargoHome":  cargoHome,
			"toolchain":  toolchain,
		},
		Warnings:                warnings,
		ExtraSteps:              extraSteps,
		RemoveSource:            req.RemoveSource,
		RemoveSourceDescription: fmt.Sprintf("永久删除外部 rustup 工具链目录 %s；不会修改外部 rustup 的 settings.toml。", source),
		AfterCommit:             afterCommit,
		ExtraOutputs: map[string]string{
			"toolchain":      toolchain,
			"rustupHome":     rustupHome,
			"cargoHome":      cargoHome,
			"externalRustup": rustupSrc,
		},
	})
}

// findExternalRustup locates the rustup binary for an external installation.
// It prefers the system Cargo home and falls back to PATH resolution.
func findExternalRustup(rt *core.Runtime, extCargoHome string) (rustupPath, proxyDir string, err error) {
	checked := filepath.Join(strings.TrimSpace(extCargoHome), "bin", exeName("rustup", rt.GOOS))
	candidates := make([]string, 0, 2)
	if strings.TrimSpace(extCargoHome) != "" {
		candidates = append(candidates, checked)
	}
	if p, lookErr := rt.LookPath("rustup"); lookErr == nil && strings.TrimSpace(p) != "" {
		candidates = append(candidates, strings.TrimSpace(p))
	}
	for _, candidate := range candidates {
		if !fileExists(candidate) {
			continue
		}
		raw := filepath.Clean(candidate)
		resolved := raw
		if evaluated, evalErr := filepath.EvalSymlinks(raw); evalErr == nil && strings.TrimSpace(evaluated) != "" {
			resolved = evaluated
		}
		return resolved, filepath.Dir(raw), nil
	}
	return "", "", fmt.Errorf("未找到外部 rustup 可执行文件（已检查 %s 与 PATH）；请确认 rustup 已正确安装", checked)
}

// prepareManagedRustupProxy installs the rustup binary and its proxy entry
// points into the managed Cargo bin directory without overwriting existing
// managed files. On failure, files and directories created by this call are
// rolled back.
func prepareManagedRustupProxy(goos, rustupSrc, cargoBin string) error {
	if strings.TrimSpace(rustupSrc) == "" || !fileExists(rustupSrc) {
		return fmt.Errorf("外部 rustup 可执行文件不存在或已变化: %s", rustupSrc)
	}
	createdFiles := make([]string, 0, len(rustupProxies)+1)
	createdDirs := make([]string, 0, 2)
	cleanup := func() {
		for i := len(createdFiles) - 1; i >= 0; i-- {
			_ = os.Remove(createdFiles[i])
		}
		for i := len(createdDirs) - 1; i >= 0; i-- {
			_ = os.Remove(createdDirs[i])
		}
	}
	if err := ensureDirTracked(cargoBin, &createdDirs); err != nil {
		return fmt.Errorf("创建托管 Cargo bin 目录失败: %w", err)
	}
	rustupName := exeName("rustup", goos)
	managedRustup := filepath.Join(cargoBin, rustupName)
	if !fileExists(managedRustup) {
		info, statErr := os.Stat(rustupSrc)
		if statErr != nil {
			cleanup()
			return fmt.Errorf("读取外部 rustup 可执行文件信息失败: %w", statErr)
		}
		mode := info.Mode().Perm()
		if goos != "windows" && mode&0o111 == 0 {
			mode |= 0o755
		}
		if copyErr := fsutil.CopyFile(rustupSrc, managedRustup, mode); copyErr != nil {
			cleanup()
			return fmt.Errorf("复制 rustup 到托管目录失败: %w", copyErr)
		}
		createdFiles = append(createdFiles, managedRustup)
	}
	linkSource := managedRustup
	if resolved, evalErr := filepath.EvalSymlinks(managedRustup); evalErr == nil && strings.TrimSpace(resolved) != "" {
		linkSource = resolved
	}
	for _, proxy := range rustupProxies {
		dst := filepath.Join(cargoBin, exeName(proxy, goos))
		if fileExists(dst) {
			continue
		}
		if linkErr := os.Link(linkSource, dst); linkErr != nil {
			info, statErr := os.Stat(linkSource)
			if statErr != nil {
				cleanup()
				return fmt.Errorf("读取托管 rustup 文件信息失败: %w", statErr)
			}
			if copyErr := fsutil.CopyFile(linkSource, dst, info.Mode().Perm()); copyErr != nil {
				cleanup()
				return fmt.Errorf("创建 rustup 代理 %s 失败: %w", proxy, copyErr)
			}
		}
		createdFiles = append(createdFiles, dst)
	}
	return nil
}

// ensureDirTracked creates dir and records each directory it creates so that
// callers can remove them on rollback.
func ensureDirTracked(dir string, createdDirs *[]string) error {
	clean := filepath.Clean(dir)
	missing := make([]string, 0, 2)
	for cur := clean; ; {
		if _, err := os.Stat(cur); err == nil {
			break
		} else if !os.IsNotExist(err) {
			return err
		}
		missing = append(missing, cur)
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		cur = parent
	}
	if len(missing) == 0 {
		return nil
	}
	if err := os.MkdirAll(clean, 0o755); err != nil {
		return err
	}
	// Record from the outermost created directory inward so reverse iteration
	// removes children before parents.
	for i := len(missing) - 1; i >= 0; i-- {
		*createdDirs = append(*createdDirs, missing[i])
	}
	return nil
}
