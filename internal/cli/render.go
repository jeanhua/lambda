package cli

import (
	"fmt"
	"io"
	"sort"
	"strings"
	"time"

	"github.com/jeanhua/lambda/internal/domain"
)

func formatBytes(n int64) string {
	if n < 0 {
		n = 0
	}
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	units := [...]string{"KB", "MB", "GB", "TB", "PB", "EB"}
	value := float64(n) / unit
	i := 0
	for value >= unit && i < len(units)-1 {
		value /= unit
		i++
	}
	return fmt.Sprintf("%.1f %s", value, units[i])
}

func formatTime(t time.Time) string {
	if t.IsZero() {
		return "-"
	}
	return t.Local().Format("2006-01-02 15:04:05")
}

func printProviders(w io.Writer, infos []domain.ProviderInfo) {
	for _, p := range infos {
		fmt.Fprintf(w, "%-6s %s\n", p.ID, p.Name)
		if p.Description != "" {
			fmt.Fprintf(w, "       %s\n", p.Description)
		}
		fmt.Fprintf(w, "       能力: %s\n", strings.Join(p.Capabilities, ", "))
		if p.Homepage != "" {
			fmt.Fprintf(w, "       主页: %s\n", p.Homepage)
		}
		fmt.Fprintln(w)
	}
}

func printDetection(w io.Writer, det domain.Detection) {
	title := det.Provider
	if !det.Found {
		title += "（未检测到）"
	}
	fmt.Fprintf(w, "=== %s ===\n", title)
	if det.Error != "" {
		fmt.Fprintf(w, "检测错误: %s\n", det.Error)
	}
	if len(det.Installations) > 0 {
		fmt.Fprintf(w, "安装 (%d):\n", len(det.Installations))
		for _, inst := range det.Installations {
			var tags []string
			if inst.Active {
				tags = append(tags, "PATH生效")
			}
			if inst.Selected {
				tags = append(tags, "Lambda激活")
			}
			if inst.Managed {
				tags = append(tags, "Lambda托管")
			}
			suffix := ""
			if len(tags) > 0 {
				suffix = " [" + strings.Join(tags, ",") + "]"
			}
			name := inst.Name
			if name == "" {
				name = det.Provider
			}
			fmt.Fprintf(w, "  - %s %s%s\n", name, inst.Version, suffix)
			if inst.Path != "" {
				fmt.Fprintf(w, "    ID: %s\n    路径: %s\n", inst.ID, inst.Path)
			}
			if inst.Source != "" {
				fmt.Fprintf(w, "    来源: %s\n", inst.Source)
			}
			if len(inst.Notes) > 0 {
				fmt.Fprintf(w, "    说明: %s\n", strings.Join(inst.Notes, "；"))
			}
		}
	} else if det.Error == "" {
		fmt.Fprintln(w, "未找到已安装的版本。")
	}
	if len(det.Tools) > 0 {
		fmt.Fprintln(w, "相关工具:")
		for _, tool := range det.Tools {
			v := tool.Version
			if v == "" {
				v = "未知版本"
			}
			fmt.Fprintf(w, "  - %s %s", tool.Name, v)
			if tool.Kind != "" {
				fmt.Fprintf(w, " (%s)", tool.Kind)
			}
			if tool.Path != "" {
				fmt.Fprintf(w, "  %s", tool.Path)
			}
			fmt.Fprintln(w)
		}
	}
	if len(det.Details) > 0 {
		keys := make([]string, 0, len(det.Details))
		for k := range det.Details {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		fmt.Fprintln(w, "详情:")
		for _, k := range keys {
			fmt.Fprintf(w, "  %s: %s\n", k, det.Details[k])
		}
	}
	if len(det.Issues) > 0 {
		fmt.Fprintln(w, "提示:")
		for _, issue := range det.Issues {
			fmt.Fprintf(w, "  ! %s\n", issue)
		}
	}
	fmt.Fprintln(w)
}

func printScanResult(w io.Writer, res domain.ScanResult) {
	fmt.Fprintf(w, "Lambda 工具链扫描  %s\n", formatTime(res.GeneratedAt))
	fmt.Fprintf(w, "系统: %s/%s  主机: %s  Go: %s\n\n", res.System.OS, res.System.Arch, res.System.Hostname, res.System.GoVersion)
	for _, det := range res.Providers {
		printDetection(w, det)
	}
	if len(res.Warnings) > 0 {
		fmt.Fprintln(w, "警告:")
		for _, warning := range res.Warnings {
			fmt.Fprintf(w, "  ! %s\n", warning)
		}
	}
}

func printVersions(w io.Writer, provider string, opts []domain.VersionOption) {
	fmt.Fprintf(w, "%s 可安装版本 (%d):\n", provider, len(opts))
	for _, opt := range opts {
		var tags []string
		if opt.Latest {
			tags = append(tags, "latest")
		}
		if opt.LTS {
			tags = append(tags, "LTS")
		}
		if opt.Prerelease {
			tags = append(tags, "预发布")
		}
		label := opt.Label
		if label == "" {
			label = opt.Version
		}
		fmt.Fprintf(w, "  %-24s %s", opt.Version, label)
		if len(tags) > 0 {
			fmt.Fprintf(w, " [%s]", strings.Join(tags, ","))
		}
		if opt.ReleaseDate != "" {
			fmt.Fprintf(w, "  %s", opt.ReleaseDate)
		}
		fmt.Fprintln(w)
	}
}

func printDoctorReport(w io.Writer, rep domain.DoctorReport) {
	fmt.Fprintf(w, "Lambda 健康诊断  %s\n", formatTime(rep.GeneratedAt))
	fmt.Fprintf(w, "错误: %d  警告: %d  提示: %d\n\n", rep.Summary.Errors, rep.Summary.Warnings, rep.Summary.Infos)
	if len(rep.Findings) == 0 {
		fmt.Fprintln(w, "未发现问题，所有检查均通过。")
		return
	}
	for _, f := range rep.Findings {
		fmt.Fprintf(w, "[%s] %s", strings.ToUpper(f.Severity), f.Title)
		if f.Provider != "" {
			fmt.Fprintf(w, " (%s)", f.Provider)
		}
		if f.ID != "" {
			fmt.Fprintf(w, "  %s", f.ID)
		}
		fmt.Fprintln(w)
		if f.Detail != "" {
			fmt.Fprintf(w, "  详情: %s\n", f.Detail)
		}
		if f.Suggestion != "" {
			fmt.Fprintf(w, "  建议: %s\n", f.Suggestion)
		}
		if f.Fix != nil {
			mode := "手动"
			if f.Fix.Automatic {
				mode = "自动"
			}
			fmt.Fprintf(w, "  优化 [%s]: %s", mode, f.Fix.Label)
			if f.Fix.Summary != "" {
				fmt.Fprintf(w, " — %s", f.Fix.Summary)
			}
			fmt.Fprintln(w)
		}
		for _, c := range f.Commands {
			fmt.Fprintf(w, "  命令: %s\n", c)
		}
		fmt.Fprintln(w)
	}
}

func printStorageReport(w io.Writer, rep domain.StorageReport) {
	fmt.Fprintf(w, "依赖与存储扫描  %s\n", formatTime(rep.ScannedAt))
	fmt.Fprintf(w, "总计: %s | 缓存: %s | 工具: %s | 项目产物: %s | 全局包: %s\n\n",
		formatBytes(rep.TotalBytes), formatBytes(rep.CacheBytes), formatBytes(rep.ToolsBytes),
		formatBytes(rep.ArtifactBytes), formatBytes(rep.PackageBytes))
	fmt.Fprintf(w, "存储位置 (%d):\n", len(rep.Locations))
	for _, loc := range rep.Locations {
		state := "不存在"
		if loc.Exists {
			state = formatBytes(loc.SizeBytes)
			if loc.FileCount > 0 {
				state += fmt.Sprintf("，%d 个文件", loc.FileCount)
			}
		}
		var tags []string
		if loc.Cleanable {
			tags = append(tags, "可清理")
		}
		if loc.Relocatable {
			tags = append(tags, "可迁移")
		}
		if len(tags) > 0 {
			state += " [" + strings.Join(tags, ",") + "]"
		}
		fmt.Fprintf(w, "  %-6s %-18s %s\n", loc.Provider, loc.Name, state)
		fmt.Fprintf(w, "    ID: %s\n    路径: %s\n", loc.ID, loc.Path)
		if loc.ScanError != "" {
			fmt.Fprintf(w, "    扫描错误: %s\n", loc.ScanError)
		}
	}
	fmt.Fprintln(w)
	fmt.Fprintf(w, "全局包 (%d):\n", len(rep.Packages))
	for _, pkg := range rep.Packages {
		latest := ""
		if pkg.LatestVersion != "" {
			if pkg.Outdated {
				latest = " → 最新 " + pkg.LatestVersion
			} else {
				latest = " [已是最新]"
			}
		}
		fmt.Fprintf(w, "  - [%s/%s] %s %s%s (%s)\n", pkg.Provider, pkg.Manager, pkg.Name, pkg.Version, latest, formatBytes(pkg.SizeBytes))
		fmt.Fprintf(w, "    ID: %s\n", pkg.ID)
		if pkg.Path != "" {
			fmt.Fprintf(w, "    路径: %s\n", pkg.Path)
		}
	}
	if len(rep.Warnings) > 0 {
		fmt.Fprintln(w, "警告:")
		for _, warning := range rep.Warnings {
			fmt.Fprintf(w, "  ! %s\n", warning)
		}
	}
}

func printQuarantine(w io.Writer, records []domain.QuarantineRecord) {
	if len(records) == 0 {
		fmt.Fprintln(w, "隔离区为空。")
		return
	}
	fmt.Fprintf(w, "隔离区记录 (%d):\n", len(records))
	for _, r := range records {
		fmt.Fprintf(w, "  - %s  %s  %s  %s\n", r.ID, r.Name, formatBytes(r.SizeBytes), formatTime(r.CreatedAt))
		fmt.Fprintf(w, "    原位置: %s\n    隔离位置: %s\n", r.OriginalPath, r.QuarantinePath)
	}
}

func printTasks(w io.Writer, tasks []domain.Task) {
	if len(tasks) == 0 {
		fmt.Fprintln(w, "暂无任务记录。")
		return
	}
	for _, t := range tasks {
		fmt.Fprintf(w, "%s  [%s] %s", t.ID, t.Status, t.Title)
		if t.Provider != "" {
			fmt.Fprintf(w, " (%s)", t.Provider)
		}
		fmt.Fprintf(w, "  %s\n", formatTime(t.CreatedAt))
		if t.Message != "" {
			fmt.Fprintf(w, "   %s\n", t.Message)
		}
		if t.Error != "" {
			fmt.Fprintf(w, "   错误: %s\n", t.Error)
		}
	}
}

func printTaskDetail(w io.Writer, d domain.TaskDetail) {
	t := d.Task
	fmt.Fprintf(w, "任务: %s\n标题: %s\n状态: %s\n类型: %s\n", t.ID, t.Title, t.Status, t.Kind)
	if t.Provider != "" {
		fmt.Fprintf(w, "工具链: %s\n", t.Provider)
	}
	if t.PlanID != "" {
		fmt.Fprintf(w, "方案: %s\n", t.PlanID)
	}
	fmt.Fprintf(w, "进度: %d%%\n", t.Progress)
	fmt.Fprintf(w, "创建时间: %s\n", formatTime(t.CreatedAt))
	if !t.StartedAt.IsZero() {
		fmt.Fprintf(w, "开始时间: %s\n", formatTime(t.StartedAt))
	}
	if !t.FinishedAt.IsZero() {
		fmt.Fprintf(w, "结束时间: %s\n", formatTime(t.FinishedAt))
	}
	if t.Message != "" {
		fmt.Fprintf(w, "消息: %s\n", t.Message)
	}
	if t.Error != "" {
		fmt.Fprintf(w, "错误: %s\n", t.Error)
	}
	fmt.Fprintf(w, "日志 (%d 行):\n", len(d.Logs))
	for _, l := range d.Logs {
		fmt.Fprintf(w, "  %s\n", l)
	}
}

func printUpdates(w io.Writer, rep domain.UpdateReport) {
	fmt.Fprintf(w, "更新检查  %s\n\n", formatTime(rep.CheckedAt))
	for _, it := range rep.Items {
		status := "已是最新"
		if it.Error != "" {
			status = "检查失败: " + it.Error
		} else if it.UpdateAvailable {
			status = "有可用更新"
		} else if it.Current == "" {
			status = "未安装"
		}
		fmt.Fprintf(w, "%s: %s\n", it.Provider, status)
		fmt.Fprintf(w, "  当前: %s  最新: %s  LTS: %s\n", valueDash(it.Current), valueDash(it.Latest), valueDash(it.LatestLTS))
		if it.InstallationID != "" {
			fmt.Fprintf(w, "  安装 ID: %s\n", it.InstallationID)
		}
	}
}

func valueDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

func printSettings(w io.Writer, v domain.SettingsView) {
	fmt.Fprintf(w, "平台: %s\n", v.Platform)
	fmt.Fprintln(w, "工作区目录:")
	if len(v.WorkspaceRoots) == 0 {
		fmt.Fprintln(w, "  （未设置；项目产物扫描只在添加工作区后启用）")
	}
	for _, r := range v.WorkspaceRoots {
		fmt.Fprintf(w, "  - %s\n", r)
	}
	fmt.Fprintln(w, "手动检测目录:")
	if len(v.ScanDirs) == 0 {
		fmt.Fprintln(w, "  （未设置；可在 settings scan-dir 中按工具链添加）")
	} else {
		providers := make([]string, 0, len(v.ScanDirs))
		for provider := range v.ScanDirs {
			providers = append(providers, provider)
		}
		sort.Strings(providers)
		for _, provider := range providers {
			fmt.Fprintf(w, "  %s:\n", provider)
			for _, dir := range v.ScanDirs[provider] {
				fmt.Fprintf(w, "    - %s\n", dir)
			}
		}
	}
	dataMode := "默认"
	if v.Portable {
		dataMode = "便携模式（LAMBDA_HOME）"
	} else if v.DataDirCustom {
		dataMode = "自定义"
	}
	fmt.Fprintf(w, "数据目录（%s）:\n", dataMode)
	if v.Portable {
		fmt.Fprintf(w, "  便携模式下数据目录固定为: %s\n", v.Paths.DataDir)
	} else {
		if v.DataDirCustom {
			fmt.Fprintf(w, "  默认数据目录: %s\n", v.DefaultDataDir)
		}
		fmt.Fprintf(w, "  修改命令: lambda settings data-dir set <目录> [--migrate] [--remove-old]\n")
	}
	fmt.Fprintf(w, "  配置: %s\n  数据: %s\n  缓存: %s\n  托管工具链: %s\n  下载缓存: %s\n  快照: %s\n  隔离区: %s\n  任务: %s\n",
		v.Paths.ConfigDir, v.Paths.DataDir, v.Paths.CacheDir, v.Paths.ManagedDir,
		v.Paths.DownloadsDir, v.Paths.SnapshotsDir, v.Paths.QuarantineDir, v.Paths.TasksDir)
}

func printConfigList(w io.Writer, targets []domain.ConfigTargetInfo) {
	if len(targets) == 0 {
		fmt.Fprintln(w, "当前没有可用的配置目标。")
		return
	}
	for _, t := range targets {
		fmt.Fprintf(w, "%-16s %-6s %s\n", t.ID, t.Provider, t.Name)
		if t.Path != "" {
			fmt.Fprintf(w, "                 文件/位置: %s\n", t.Path)
		}
		var presets []string
		for _, p := range t.Presets {
			label := p.ID
			if p.Recommended {
				label += "*"
			}
			presets = append(presets, label)
		}
		if len(presets) > 0 {
			fmt.Fprintf(w, "                 预设: %s\n", strings.Join(presets, ", "))
		}
	}
}

func printConfigState(w io.Writer, st domain.ConfigState) {
	t := st.Target
	fmt.Fprintf(w, "%s (%s) - %s\n", t.Name, t.ID, t.Provider)
	if t.Path != "" {
		fmt.Fprintf(w, "路径: %s\n", t.Path)
	}
	exists := "文件尚未创建"
	if st.Exists {
		exists = "文件存在"
	}
	fmt.Fprintf(w, "状态: %s\n", exists)
	if st.ActivePreset != "" {
		fmt.Fprintf(w, "匹配预设: %s\n", st.ActivePreset)
	}
	fmt.Fprintln(w, "字段:")
	for _, f := range t.Fields {
		val := st.Values[f.Key]
		if f.Sensitive && val != "" {
			val = "******"
		}
		if val == "" {
			val = "（空）"
		}
		fmt.Fprintf(w, "  %s (%s): %s\n", f.Key, f.Label, val)
		if f.Description != "" {
			fmt.Fprintf(w, "    %s\n", f.Description)
		}
		if origin := st.Origins[f.Key]; origin != "" {
			fmt.Fprintf(w, "    来源: %s\n", origin)
		}
	}
	if len(t.Presets) > 0 {
		fmt.Fprintln(w, "预设:")
		for _, p := range t.Presets {
			mark := ""
			if p.Recommended {
				mark = " [推荐]"
			}
			fmt.Fprintf(w, "  %s%s - %s", p.ID, mark, p.Name)
			if p.Description != "" {
				fmt.Fprintf(w, "（%s）", p.Description)
			}
			fmt.Fprintln(w)
		}
	}
	if len(st.Warnings) > 0 {
		fmt.Fprintln(w, "提示:")
		for _, warning := range st.Warnings {
			fmt.Fprintf(w, "  ! %s\n", warning)
		}
	}
}

func printSnapshots(w io.Writer, snaps []domain.ConfigSnapshot) {
	if len(snaps) == 0 {
		fmt.Fprintln(w, "没有配置快照。")
		return
	}
	for _, s := range snaps {
		state := fmt.Sprintf("%s", formatBytes(s.SizeBytes))
		if s.Missing {
			state = "文件当时不存在"
		}
		fmt.Fprintf(w, "%s  %s  %s  %s\n", s.ID, formatTime(s.CreatedAt), s.TargetID, state)
		fmt.Fprintf(w, "  路径: %s\n", s.Path)
		if s.Reason != "" {
			fmt.Fprintf(w, "  原因: %s\n", s.Reason)
		}
	}
}
