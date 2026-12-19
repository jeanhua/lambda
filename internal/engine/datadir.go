package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
	"github.com/jeanhua/lambda/internal/fsutil"
	"github.com/jeanhua/lambda/internal/planner"
	"github.com/jeanhua/lambda/internal/platform"
	"github.com/jeanhua/lambda/internal/store"
)

type dataDirSpec struct {
	oldPaths  core.Paths
	newPaths  core.Paths
	src       string
	dest      string
	migrate   bool
	removeOld bool
	size      int64
}

func isRootPath(path string) bool {
	clean := filepath.Clean(path)
	return clean == "." || clean == string(filepath.Separator) ||
		clean == filepath.VolumeName(clean)+string(filepath.Separator)
}

func pathsOverlap(a, b string) bool {
	if strings.TrimSpace(a) == "" || strings.TrimSpace(b) == "" {
		return false
	}
	return core.SamePath(a, b) || core.IsWithin(a, b) || core.IsWithin(b, a)
}

func validateDataDirDestination(raw string, paths core.Paths) (string, error) {
	if paths.Portable {
		return "", fmt.Errorf("便携模式（LAMBDA_HOME）下数据目录固定为 %s，无法修改", paths.DataDir)
	}
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", fmt.Errorf("数据目录路径不能为空")
	}
	if !filepath.IsAbs(raw) {
		return "", fmt.Errorf("数据目录必须是绝对路径: %s", raw)
	}
	dest, err := filepath.Abs(raw)
	if err != nil {
		return "", fmt.Errorf("无效的数据目录路径 %q: %w", raw, err)
	}
	dest = filepath.Clean(dest)
	if isRootPath(dest) {
		return "", fmt.Errorf("数据目录不能是根目录: %s", dest)
	}
	if core.SamePath(dest, paths.DataDir) {
		return "", fmt.Errorf("数据目录已经是 %s", dest)
	}
	if pathsOverlap(dest, paths.DataDir) {
		return "", fmt.Errorf("数据目录 %s 不能与当前数据目录 %s 互相包含", dest, paths.DataDir)
	}
	if sameOrAncestor(dest, paths.Home) {
		return "", fmt.Errorf("数据目录不能是用户主目录或其上级目录: %s", dest)
	}
	if pathsOverlap(dest, paths.ConfigDir) {
		return "", fmt.Errorf("数据目录不能与配置目录 %s 重叠", paths.ConfigDir)
	}
	if pathsOverlap(dest, paths.CacheDir) {
		return "", fmt.Errorf("数据目录不能与缓存目录 %s 重叠", paths.CacheDir)
	}
	if strings.TrimSpace(paths.ManagedDir) != "" && pathsOverlap(dest, paths.ManagedDir) {
		return "", fmt.Errorf("数据目录不能与工具链托管目录 %s 重叠", paths.ManagedDir)
	}
	return dest, nil
}

// sameOrAncestor reports whether path equals root or is an ancestor of root.
func sameOrAncestor(path, root string) bool {
	if strings.TrimSpace(root) == "" {
		return false
	}
	return core.SamePath(path, root) || core.IsWithin(path, root)
}

func checkDataDirTargetEmpty(dest string) error {
	info, err := os.Lstat(dest)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("无法检查目标路径 %s: %w", dest, err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("目标路径不能是符号链接: %s", dest)
	}
	if !info.IsDir() {
		return fmt.Errorf("目标路径不是目录: %s", dest)
	}
	entries, err := os.ReadDir(dest)
	if err != nil {
		return fmt.Errorf("无法读取目标目录 %s: %w", dest, err)
	}
	if len(entries) > 0 {
		return fmt.Errorf("目标目录已存在且不为空: %s", dest)
	}
	return nil
}

// PlanSetDataDir builds a plan to switch Lambda's data directory, optionally
// copying existing data and updating state/env references. Planning is
// strictly read-only; all copying and switching happens in Apply.
func (e *Engine) PlanSetDataDir(ctx context.Context, req domain.DataDirChangeRequest) (domain.Plan, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return domain.Plan{}, err
	}
	paths := e.Runtime.Paths
	if !req.Migrate && req.RemoveOld {
		return domain.Plan{}, fmt.Errorf("未启用迁移时不能删除旧数据目录")
	}
	if req.RemoveOld && pathsOverlap(paths.DataDir, paths.ConfigDir) {
		return domain.Plan{}, fmt.Errorf("当前配置目录位于数据目录内（%s），无法安全删除旧数据目录；请取消删除旧目录选项", paths.ConfigDir)
	}
	dest, err := validateDataDirDestination(req.Destination, paths)
	if err != nil {
		return domain.Plan{}, err
	}
	if err := checkDataDirTargetEmpty(dest); err != nil {
		return domain.Plan{}, err
	}
	if req.Migrate {
		info, err := os.Stat(paths.DataDir)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return domain.Plan{}, fmt.Errorf("当前数据目录不存在: %s", paths.DataDir)
			}
			return domain.Plan{}, fmt.Errorf("无法访问当前数据目录 %s: %w", paths.DataDir, err)
		}
		if !info.IsDir() {
			return domain.Plan{}, fmt.Errorf("当前数据目录不是目录: %s", paths.DataDir)
		}
	}
	var size int64
	if req.Migrate {
		stats, err := fsutil.MeasureDir(ctx, paths.DataDir)
		if err != nil {
			return domain.Plan{}, fmt.Errorf("计算当前数据目录占用失败: %w", err)
		}
		size = stats.Bytes
	}
	newPaths := platform.PathsForDataDir(paths, dest)
	spec := dataDirSpec{
		oldPaths:  paths,
		newPaths:  newPaths,
		src:       paths.DataDir,
		dest:      dest,
		migrate:   req.Migrate,
		removeOld: req.RemoveOld,
		size:      size,
	}

	var steps []domain.PlanStep
	warnings := []string{
		"修改数据目录前，请关闭正在写入 Lambda 数据目录的工具链任务或安装任务。",
		"目标目录必须为空或尚不存在；不能是用户主目录本身，也不能与当前数据目录、配置目录或缓存目录重叠。",
		"本次变更会立即在当前运行实例中生效，同时写入配置文件供下次启动使用；已打开的终端需要重新加载环境变量。",
	}
	if req.Migrate {
		steps = append(steps, planner.Step(
			"复制现有数据到新目录",
			"copy",
			dest,
			"low",
			fmt.Sprintf("约 %s；先复制到目标同级临时目录，完成后原子移动到目标位置。", formatBytesSimple(size)),
		))
	} else {
		steps = append(steps, planner.Step(
			"创建新的数据目录",
			"mkdir",
			dest,
			"low",
			"不迁移旧数据；新目录将作为空白数据目录初始化。",
		))
	}
	steps = append(steps,
		planner.Step(
			"更新数据目录配置",
			"config",
			paths.ConfigFile,
			"low",
			"在 Lambda 配置文件中记录新的数据目录（保留其他配置项）；已激活的工具链路径会同步映射到新目录，并刷新用户 PATH 与环境变量。",
		),
		planner.Step(
			"切换当前运行实例",
			"config",
			dest,
			"low",
			"将状态存储、任务目录、快照目录与运行时路径切换到新数据目录。",
		),
	)
	if req.RemoveOld {
		steps = append(steps, planner.Step(
			"删除旧数据目录",
			"delete",
			paths.DataDir,
			"medium",
			"仅在新目录复制、配置写入与环境更新全部成功后永久删除旧数据目录。",
		))
		warnings = append(warnings, "已选择删除旧目录：验证成功后旧数据目录将被永久删除，无法恢复。")
	} else if req.Migrate {
		steps = append(steps, planner.Step(
			"保留旧数据目录",
			"keep",
			paths.DataDir,
			"low",
			"旧数据不会被自动删除；确认新目录工作正常后可自行清理。",
		))
		warnings = append(warnings, "未选择删除旧目录：旧数据会保留在原位置，但 Lambda 后续只使用新目录。")
	} else {
		warnings = append(warnings, "未选择迁移：新数据目录将从全新状态开始，旧数据目录不会被 Lambda 使用。")
	}
	if req.Migrate {
		warnings = append(warnings, "迁移会复制 toolchains、state.json、snapshots、quarantine、tasks 等数据；如已激活托管的工具链，将同步更新用户环境变量。")
	}

	plan := planner.New(domain.Plan{
		Operation:          "settings.data-dir",
		Title:              "修改数据目录: " + dest,
		Summary:            fmt.Sprintf("将 Lambda 数据目录从 %s 切换到 %s。", paths.DataDir, dest),
		Steps:              steps,
		Warnings:           warnings,
		Destructive:        req.RemoveOld,
		EstimatedDiskBytes: size,
		TargetDescription:  dest,
	}, func(ctx context.Context, rep planner.Reporter) (domain.PlanResult, error) {
		return e.applyDataDirChange(ctx, spec, rep)
	})
	return e.registerPlan(plan), nil
}

func (e *Engine) applyDataDirChange(ctx context.Context, spec dataDirSpec, rep planner.Reporter) (domain.PlanResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	e.activationMu.Lock()
	defer e.activationMu.Unlock()
	if err := ctx.Err(); err != nil {
		return domain.PlanResult{}, err
	}
	cur := e.Runtime.Paths
	if cur.Portable {
		return domain.PlanResult{}, fmt.Errorf("便携模式（LAMBDA_HOME）下数据目录固定为 %s，无法修改", cur.DataDir)
	}
	if !core.SamePath(cur.DataDir, spec.src) || !core.SamePath(cur.ConfigDir, spec.oldPaths.ConfigDir) {
		return domain.PlanResult{}, fmt.Errorf("数据目录配置已发生变化，请重新生成方案")
	}
	if _, err := validateDataDirDestination(spec.dest, cur); err != nil {
		return domain.PlanResult{}, err
	}
	if err := checkDataDirTargetEmpty(spec.dest); err != nil {
		return domain.PlanResult{}, err
	}
	newPaths := platform.PathsForDataDir(cur, spec.dest)
	// Keep the state location aligned with the freshly derived paths.
	spec.oldPaths = cur
	spec.newPaths = newPaths
	spec.src = cur.DataDir
	spec.dest = newPaths.DataDir

	rep.Progress(5, "正在准备新的数据目录...")
	cleanupDest := false
	if spec.migrate {
		if err := checkDataDirTargetEmpty(spec.dest); err != nil {
			return domain.PlanResult{}, err
		}
		if info, err := os.Lstat(spec.dest); err == nil && info.IsDir() {
			// copyToNewDestination requires a non-existent destination; the
			// directory was verified empty above.
			if err := os.Remove(spec.dest); err != nil {
				return domain.PlanResult{}, fmt.Errorf("无法移除空目标目录 %s: %w", spec.dest, err)
			}
		}
		cleanupDest = true
		if err := e.copyToNewDestination(ctx, spec.src, spec.dest, spec.size, func(pct int) {
			rep.Progress(5+pct*65/100, "正在复制数据目录...")
		}); err != nil {
			return domain.PlanResult{}, err
		}
	} else {
		created := false
		if _, err := os.Lstat(spec.dest); errors.Is(err, os.ErrNotExist) {
			created = true
		}
		if err := os.MkdirAll(spec.dest, 0o755); err != nil {
			return domain.PlanResult{}, fmt.Errorf("创建数据目录 %s 失败: %w", spec.dest, err)
		}
		cleanupDest = true
		if err := platform.EnsureBaseDirs(newPaths); err != nil {
			_ = fsutil.SafeRemoveAll(spec.dest)
			_ = created
			return domain.PlanResult{}, fmt.Errorf("初始化数据目录失败: %w", err)
		}
	}
	if err := ctx.Err(); err != nil {
		if cleanupDest {
			_ = fsutil.SafeRemoveAll(spec.dest)
		}
		return domain.PlanResult{}, err
	}

	rep.Progress(75, "正在更新隔离区索引...")
	if err := remapQuarantineIndex(filepath.Join(newPaths.QuarantineDir, "index.json"), spec.src, newPaths.DataDir); err != nil {
		if cleanupDest {
			_ = fsutil.SafeRemoveAll(spec.dest)
		}
		return domain.PlanResult{}, err
	}

	oldState := e.Store.Snapshot()
	newState := remapStateForDataDir(oldState, spec.oldPaths, newPaths)
	needEnv := dataDirEnvNeeded(oldState, newState)
	var update platform.EnvUpdate
	var applyRes platform.EnvApplyResult
	if needEnv {
		update = e.computeEnvUpdate(newState, newState.Selections)
		update.PreviousPath = append([]string{}, oldState.Activation.PathPrefix...)
		update.Reason = "数据目录变更后更新工具链环境"
		rep.Progress(80, "正在更新用户 PATH 与环境变量...")
		var err error
		applyRes, err = e.Env.Apply(ctx, newPaths, update)
		if err != nil {
			if cleanupDest {
				_ = fsutil.SafeRemoveAll(spec.dest)
			}
			return domain.PlanResult{}, fmt.Errorf("更新用户环境失败: %w", err)
		}
		now := e.Runtime.NowTime()
		newState.Activation.PathPrefix = append([]string{}, update.PathPrepend...)
		newState.Activation.Env = cloneStringMap(update.Set)
		newState.Activation.UpdatedAt = now
		newState.Activation.BackupPath = applyRes.BackupPath
		newState.Activation.ShellRCPath = applyRes.ShellRCPath
		newState.Activation.EnvFile = applyRes.EnvFile
	}

	defaultData := newPaths.DefaultDataDir
	if defaultData == "" {
		defaultData = spec.oldPaths.DefaultDataDir
	}
	override := ""
	if defaultData == "" || !core.SamePath(newPaths.DataDir, defaultData) {
		override = newPaths.DataDir
	}
	oldOverride := ""
	if cur.DataDirCustom {
		oldOverride = cur.DataDir
	}
	confFile := cur.ConfigFile
	rep.Progress(85, "正在保存数据目录配置...")
	if err := platform.WriteDataDirConfig(confFile, override); err != nil {
		e.rollbackDataDirEnv(ctx, cur, oldState, newState, needEnv)
		if cleanupDest {
			_ = fsutil.SafeRemoveAll(spec.dest)
		}
		return domain.PlanResult{}, err
	}
	rep.Progress(90, "正在保存状态文件...")
	if err := store.WriteStateFile(newPaths.StateFile, newState); err != nil {
		rollbackErr := platform.WriteDataDirConfig(confFile, oldOverride)
		e.rollbackDataDirEnv(ctx, cur, oldState, newState, needEnv)
		if cleanupDest {
			_ = fsutil.SafeRemoveAll(spec.dest)
		}
		if rollbackErr != nil {
			return domain.PlanResult{}, fmt.Errorf("保存状态文件失败: %v；恢复配置失败: %v", err, rollbackErr)
		}
		return domain.PlanResult{}, err
	}

	// Commit the in-process switch. The store, task manager and snapshot
	// store keep their pointers so concurrent callers see a consistent view.
	e.Store.SwitchTo(newPaths.StateFile, newState)
	e.Runtime.Paths = newPaths
	e.Snapshots.SetDir(filepath.Join(newPaths.SnapshotsDir, "config"))
	e.Tasks.SetDir(newPaths.TasksDir)
	e.Runtime.SetScanDirs(newState.Settings.ScanDirs)
	if needEnv {
		e.applyRuntimeEnvLocked(newState, update, applyRes.AppliedPath)
	} else {
		e.Runtime.SetSelections(newState.Selections)
		e.Runtime.SetOverrides(newState.EnvOverrides)
	}

	message := fmt.Sprintf("数据目录已切换到 %s", newPaths.DataDir)
	if spec.migrate {
		message += "（已迁移现有数据）"
	}
	if spec.removeOld {
		rep.Progress(95, "正在删除旧数据目录...")
		if err := fsutil.SafeRemoveAll(spec.src); err != nil {
			message += fmt.Sprintf("；但删除旧数据目录 %s 失败: %v", spec.src, err)
		} else {
			message += "，旧数据目录已删除"
		}
	}
	changed := []string{confFile, newPaths.StateFile}
	if spec.removeOld {
		changed = append(changed, spec.src)
	}
	rep.Progress(100, message)
	return domain.PlanResult{
		Message:      message,
		ChangedPaths: changed,
		Outputs: map[string]string{
			"dataDir":    newPaths.DataDir,
			"configFile": confFile,
		},
	}, nil
}

func (e *Engine) rollbackDataDirEnv(ctx context.Context, oldPaths core.Paths, oldState, newState store.State, applied bool) {
	if !applied {
		return
	}
	oldUpdate := e.computeEnvUpdate(oldState, oldState.Selections)
	oldUpdate.PreviousPath = append([]string{}, newState.Activation.PathPrefix...)
	oldUpdate.Reason = "回滚数据目录变更环境"
	if ctx != nil && ctx.Err() != nil {
		ctx = context.Background()
	}
	_, _ = e.Env.Apply(ctx, oldPaths, oldUpdate)
}

func dataDirEnvNeeded(oldState, newState store.State) bool {
	if len(oldState.Activation.PathPrefix) > 0 || len(oldState.Activation.Env) > 0 ||
		len(oldState.Activation.ExtraPath) > 0 || len(oldState.Activation.ExtraEnv) > 0 {
		return true
	}
	for _, inst := range newState.Selections {
		if activationUsable(activationFor(inst)) {
			return true
		}
	}
	return false
}

func remapPath(oldRoot, newRoot, value string) string {
	if strings.TrimSpace(value) == "" || oldRoot == "" || newRoot == "" {
		return value
	}
	if !filepath.IsAbs(value) {
		return value
	}
	if !core.IsWithin(oldRoot, value) {
		return value
	}
	rel, err := filepath.Rel(filepath.Clean(oldRoot), filepath.Clean(value))
	if err != nil {
		return value
	}
	if rel == "." {
		return newRoot
	}
	return filepath.Join(newRoot, rel)
}

func remapPathValue(oldRoot, newRoot, value string) string {
	if strings.TrimSpace(value) == "" {
		return value
	}
	sep := string(os.PathListSeparator)
	if !strings.Contains(value, sep) {
		return remapPath(oldRoot, newRoot, value)
	}
	parts := strings.Split(value, sep)
	changed := false
	for i, part := range parts {
		trimmed := strings.Trim(strings.TrimSpace(part), `"`)
		if trimmed == "" {
			continue
		}
		mapped := remapPath(oldRoot, newRoot, trimmed)
		if mapped != trimmed {
			parts[i] = mapped
			changed = true
		}
	}
	if !changed {
		return value
	}
	return strings.Join(parts, sep)
}

func remapPathSlice(oldRoot, newRoot string, list []string) []string {
	if list == nil {
		return nil
	}
	out := make([]string, len(list))
	for i, item := range list {
		out[i] = remapPath(oldRoot, newRoot, item)
	}
	return out
}

func remapEnvMap(oldRoot, newRoot string, values map[string]string) map[string]string {
	if values == nil {
		return nil
	}
	out := make(map[string]string, len(values))
	for k, v := range values {
		out[k] = remapPathValue(oldRoot, newRoot, v)
	}
	return out
}

func remapInstallationForDataDir(inst domain.Installation, provider, oldRoot, newRoot string) domain.Installation {
	out := cloneInstallation(inst)
	if out.Provider == "" {
		out.Provider = provider
	}
	oldPath := out.Path
	out.Path = remapPath(oldRoot, newRoot, out.Path)
	out.Executable = remapPath(oldRoot, newRoot, out.Executable)
	if out.Activation != nil {
		out.Activation.PathDirs = remapPathSlice(oldRoot, newRoot, out.Activation.PathDirs)
		out.Activation.Env = remapEnvMap(oldRoot, newRoot, out.Activation.Env)
	}
	if out.Details != nil {
		details := make(map[string]string, len(out.Details))
		for k, v := range out.Details {
			details[k] = remapPathValue(oldRoot, newRoot, v)
		}
		out.Details = details
	}
	if out.Path != oldPath && out.Provider != "" {
		out.ID = core.InstallationID(out.Provider, core.CanonicalPath(out.Path))
	}
	return out
}

func remapStateForDataDir(st store.State, oldPaths, newPaths core.Paths) store.State {
	oldRoot, newRoot := oldPaths.DataDir, newPaths.DataDir
	out := st
	roots := make([]string, len(st.Settings.WorkspaceRoots))
	for i, r := range st.Settings.WorkspaceRoots {
		roots[i] = remapPath(oldRoot, newRoot, r)
	}
	out.Settings.WorkspaceRoots = roots
	scanDirs := map[string][]string{}
	for provider, dirs := range st.Settings.ScanDirs {
		mapped := make([]string, len(dirs))
		for i, d := range dirs {
			mapped[i] = remapPath(oldRoot, newRoot, d)
		}
		if len(mapped) > 0 {
			scanDirs[provider] = mapped
		}
	}
	out.Settings.ScanDirs = scanDirs

	selections := make(map[string]domain.Installation, len(st.Selections))
	for provider, inst := range st.Selections {
		selections[provider] = remapInstallationForDataDir(inst, provider, oldRoot, newRoot)
	}
	out.Selections = selections

	act := st.Activation
	act.PathPrefix = remapPathSlice(oldRoot, newRoot, st.Activation.PathPrefix)
	act.ExtraPath = remapPathSlice(oldRoot, newRoot, st.Activation.ExtraPath)
	act.Env = remapEnvMap(oldRoot, newRoot, st.Activation.Env)
	act.ExtraEnv = remapEnvMap(oldRoot, newRoot, st.Activation.ExtraEnv)
	act.BackupPath = remapPath(oldRoot, newRoot, st.Activation.BackupPath)
	act.ShellRCPath = remapPath(oldRoot, newRoot, st.Activation.ShellRCPath)
	act.EnvFile = remapPath(oldRoot, newRoot, st.Activation.EnvFile)
	out.Activation = act
	out.EnvOverrides = remapEnvMap(oldRoot, newRoot, st.EnvOverrides)
	return out
}

func remapQuarantineIndex(path, oldRoot, newRoot string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("读取隔离区索引失败: %w", err)
	}
	if len(strings.TrimSpace(string(data))) == 0 {
		return nil
	}
	idx := quarantineIndex{}
	if err := json.Unmarshal(data, &idx); err != nil {
		return fmt.Errorf("隔离区索引 %s 损坏: %w", path, err)
	}
	for i := range idx.Records {
		idx.Records[i].QuarantinePath = remapPath(oldRoot, newRoot, idx.Records[i].QuarantinePath)
		idx.Records[i].OriginalPath = remapPath(oldRoot, newRoot, idx.Records[i].OriginalPath)
	}
	idx.SchemaVersion = quarantineIndexSchema
	out, err := json.MarshalIndent(idx, "", "  ")
	if err != nil {
		return err
	}
	out = append(out, '\n')
	return fsutil.AtomicWriteFile(path, out, 0o600)
}
