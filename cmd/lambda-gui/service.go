package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"

	"github.com/jeanhua/lambda/internal/app"
	"github.com/jeanhua/lambda/internal/domain"
	"github.com/jeanhua/lambda/internal/update"
)

// Service is the single Wails-bound service exposed to the frontend. Every
// method is a thin, explicit wrapper over the shared application core so the
// GUI and CLI cannot diverge in behaviour. Mutating workflows always go
// through plan → preview → apply; bound methods never change the machine
// outside an executable plan.
type Service struct {
	app     *app.App
	wails   *application.App
	updater *update.Update

	restartOnce sync.Once
}

// newService creates the bound service around the shared app.
func newService(a *app.App, u *update.Update) *Service {
	return &Service{app: a, updater: u}
}

// attach links the Wails application for dialog access and task events.
func (s *Service) attach(w *application.App) {
	s.wails = w
	s.app.Engine.OnTaskEvent(func(ev domain.TaskEvent) {
		if w != nil {
			w.Event.Emit("lambda:task", ev)
		}
		if ev.Type == "status" && ev.Task.Kind == "app.update" && ev.Task.Status == domain.TaskSucceeded {
			s.scheduleRestart()
		}
	})
	s.app.Engine.OnDepsUpdated(func(report domain.StorageReport) {
		if w != nil {
			w.Event.Emit("lambda:deps", report)
		}
	})
}

// scheduleRestart relaunches the updated executable once and then quits the
// current process so the new version can start cleanly.
func (s *Service) scheduleRestart() {
	if s.updater == nil {
		return
	}
	s.restartOnce.Do(func() {
		go func() {
			time.Sleep(700 * time.Millisecond)
			if err := s.updater.Relaunch(); err != nil {
				fmt.Fprintln(os.Stderr, "重启应用失败:", err)
				return
			}
			if s.wails != nil {
				s.wails.Quit()
			}
		}()
	})
}

// emitAppUpdate broadcasts the latest update state to the frontend.
func (s *Service) emitAppUpdate(info domain.AppUpdateInfo) {
	if s.wails != nil {
		s.wails.Event.Emit("lambda:update", info)
	}
}

// ---- Application updates ---------------------------------------------------

// GetAppUpdate returns the latest cached update check result.
func (s *Service) GetAppUpdate(ctx context.Context) (domain.AppUpdateInfo, error) {
	if s.updater == nil {
		return domain.AppUpdateInfo{}, nil
	}
	return s.updater.Last(), nil
}

// CheckAppUpdate queries GitHub Releases for a newer app version and emits the
// result through the "lambda:update" event.
func (s *Service) CheckAppUpdate(ctx context.Context) (domain.AppUpdateInfo, error) {
	if s.updater == nil {
		return domain.AppUpdateInfo{}, fmt.Errorf("自动更新不可用")
	}
	info, err := s.updater.Check(ctx)
	if err != nil {
		return domain.AppUpdateInfo{}, err
	}
	s.emitAppUpdate(info)
	return info, nil
}

// PlanAppUpdate builds a plan to download, verify and replace the running
// executable with the latest release. Applying the plan restarts the app.
func (s *Service) PlanAppUpdate(ctx context.Context) (domain.Plan, error) {
	if s.updater == nil {
		return domain.Plan{}, fmt.Errorf("自动更新不可用")
	}
	p, err := s.updater.PlanApply()
	if err != nil {
		return domain.Plan{}, err
	}
	return s.app.Engine.PublishPlan(p), nil
}

// ServiceName implements Wails' optional naming interface.
func (s *Service) ServiceName() string { return "Lambda" }

// ---- Application / overview ------------------------------------------------

// GetInfo returns application and host metadata.
func (s *Service) GetInfo(ctx context.Context) (domain.AppInfo, error) {
	return s.app.Info(), nil
}

// ListProviders returns metadata and capability flags for all toolchains.
func (s *Service) ListProviders(ctx context.Context) ([]domain.ProviderInfo, error) {
	return s.app.Engine.Providers(), nil
}

// Scan detects every installed toolchain, package manager and system tool.
func (s *Service) Scan(ctx context.Context) (domain.ScanResult, error) {
	return s.app.Engine.Scan(ctx), nil
}

// ScanProvider detects a single toolchain provider.
func (s *Service) ScanProvider(ctx context.Context, provider string) (domain.Detection, error) {
	return s.app.Engine.ScanProvider(ctx, provider)
}

// CheckUpdates checks all providers with an installation for newer versions.
func (s *Service) CheckUpdates(ctx context.Context) (domain.UpdateReport, error) {
	return s.app.Engine.CheckUpdates(ctx), nil
}

// Versions lists installable versions for a provider.
func (s *Service) Versions(ctx context.Context, provider string) ([]domain.VersionOption, error) {
	return s.app.Engine.Versions(ctx, provider)
}

// ---- Plans and tasks -------------------------------------------------------

// PlanInstall builds an executable install plan for user review.
func (s *Service) PlanInstall(ctx context.Context, req domain.InstallRequest) (domain.Plan, error) {
	return s.app.Engine.PlanInstall(ctx, req)
}

// PlanAdopt builds a plan to import an external installation into Lambda's
// managed directory.
func (s *Service) PlanAdopt(ctx context.Context, req domain.AdoptRequest) (domain.Plan, error) {
	return s.app.Engine.PlanAdopt(ctx, req)
}

// PlanUpgrade builds an upgrade plan for an installation.
func (s *Service) PlanUpgrade(ctx context.Context, provider, installationID string) (domain.Plan, error) {
	return s.app.Engine.PlanUpgrade(ctx, provider, installationID)
}

// PlanUninstall builds an uninstall plan for a managed installation.
func (s *Service) PlanUninstall(ctx context.Context, provider, installationID string) (domain.Plan, error) {
	return s.app.Engine.PlanUninstall(ctx, provider, installationID)
}

// PlanActivate builds a plan to write user PATH/env activation for an install.
func (s *Service) PlanActivate(ctx context.Context, provider, installationID string) (domain.Plan, error) {
	return s.app.Engine.PlanActivate(ctx, provider, installationID)
}

// PlanDeactivate builds a plan to remove Lambda's activation for a provider.
func (s *Service) PlanDeactivate(ctx context.Context, provider string) (domain.Plan, error) {
	return s.app.Engine.PlanDeactivate(ctx, provider)
}

// GetPlan returns a still-remembered plan (with its execution steps).
func (s *Service) GetPlan(ctx context.Context, id string) (domain.Plan, error) {
	return s.app.Engine.GetPlan(ctx, id)
}

// Apply executes a previously planned action asynchronously and returns the
// created task. Progress and logs are streamed through the "lambda:task" event.
func (s *Service) Apply(ctx context.Context, planID string) (domain.Task, error) {
	return s.app.Engine.Apply(ctx, planID)
}

// CancelTask requests cooperative cancellation of a running task.
func (s *Service) CancelTask(ctx context.Context, taskID string) (bool, error) {
	return s.app.Engine.Tasks.Cancel(taskID), nil
}

// ListTasks returns persisted task summaries, newest first.
func (s *Service) ListTasks(ctx context.Context) ([]domain.Task, error) {
	return s.app.Engine.Tasks.List(), nil
}

// GetTask returns a task with its log lines.
func (s *Service) GetTask(ctx context.Context, taskID string) (domain.TaskDetail, error) {
	return s.app.Engine.Tasks.Get(taskID)
}

// ---- Settings --------------------------------------------------------------

// GetSettings returns workspace roots and data directory locations.
func (s *Service) GetSettings(ctx context.Context) (domain.SettingsView, error) {
	return s.app.Engine.GetSettings(ctx)
}

// SetWorkspaceRoots replaces the workspace roots scanned for project artifacts.
func (s *Service) SetWorkspaceRoots(ctx context.Context, roots []string) error {
	return s.app.Engine.SetWorkspaceRoots(ctx, roots)
}

// SetScanDirs replaces the manually configured detection directories for one
// provider and returns the normalized directories.
func (s *Service) SetScanDirs(ctx context.Context, provider string, dirs []string) ([]string, error) {
	return s.app.Engine.SetScanDirs(ctx, provider, dirs)
}

// PlanSetDataDir builds a plan to change (and optionally migrate) Lambda's
// data directory.
func (s *Service) PlanSetDataDir(ctx context.Context, req domain.DataDirChangeRequest) (domain.Plan, error) {
	return s.app.Engine.PlanSetDataDir(ctx, req)
}

// PlanClearData builds a destructive plan to permanently wipe selected local
// data categories (task history, config snapshots, quarantine, download cache
// or local settings).
func (s *Service) PlanClearData(ctx context.Context, req domain.ClearDataRequest) (domain.Plan, error) {
	return s.app.Engine.PlanClearData(ctx, req)
}

// ---- Configuration / mirrors ----------------------------------------------

// ConfigList lists every configuration target contributed by providers.
func (s *Service) ConfigList(ctx context.Context) ([]domain.ConfigTargetInfo, error) {
	return s.app.Engine.ConfigList(ctx)
}

// ConfigState reads effective values and the active preset of a target.
func (s *Service) ConfigState(ctx context.Context, targetID string) (domain.ConfigState, error) {
	return s.app.Engine.ConfigState(ctx, targetID)
}

// PlanConfigSet builds a plan to update configuration fields (and optionally
// apply a preset first).
func (s *Service) PlanConfigSet(ctx context.Context, req domain.ConfigSetRequest) (domain.Plan, error) {
	return s.app.Engine.PlanConfigSet(ctx, req)
}

// ConfigTest checks connectivity for a target's effective or candidate values.
func (s *Service) ConfigTest(ctx context.Context, req domain.ConfigTestRequest) (domain.ConnectivityResult, error) {
	return s.app.Engine.ConfigTest(ctx, req)
}

// ConfigSnapshots lists configuration snapshots for a target, newest first.
func (s *Service) ConfigSnapshots(ctx context.Context, targetID string) ([]domain.ConfigSnapshot, error) {
	return s.app.Engine.ConfigSnapshots(ctx, targetID)
}

// PlanRestoreSnapshot builds a plan to restore a previous snapshot.
func (s *Service) PlanRestoreSnapshot(ctx context.Context, snapshotID string) (domain.Plan, error) {
	return s.app.Engine.PlanRestoreSnapshot(ctx, snapshotID)
}

// ConfigExport collects configuration values from all targets for migration.
func (s *Service) ConfigExport(ctx context.Context, includeSecrets bool) (domain.ConfigExport, error) {
	return s.app.Engine.ConfigExport(ctx, includeSecrets)
}

// ConfigExportText returns the export bundle as pretty-printed JSON.
func (s *Service) ConfigExportText(ctx context.Context, includeSecrets bool) (string, error) {
	bundle, err := s.app.Engine.ConfigExport(ctx, includeSecrets)
	if err != nil {
		return "", err
	}
	data, err := json.MarshalIndent(bundle, "", "  ")
	if err != nil {
		return "", fmt.Errorf("生成配置导出失败: %w", err)
	}
	return string(data) + "\n", nil
}

// PlanConfigImport builds a plan to import an already-parsed export bundle.
func (s *Service) PlanConfigImport(ctx context.Context, bundle domain.ConfigExport) (domain.Plan, error) {
	return s.app.Engine.PlanConfigImport(ctx, bundle)
}

// PlanConfigImportText parses JSON export text and builds an import plan.
func (s *Service) PlanConfigImportText(ctx context.Context, text string) (domain.Plan, error) {
	if strings.TrimSpace(text) == "" {
		return domain.Plan{}, fmt.Errorf("导入内容为空")
	}
	var bundle domain.ConfigExport
	dec := json.NewDecoder(strings.NewReader(text))
	if err := dec.Decode(&bundle); err != nil {
		return domain.Plan{}, fmt.Errorf("导入内容不是有效的 Lambda 配置 JSON: %w", err)
	}
	return s.app.Engine.PlanConfigImport(ctx, bundle)
}

// ---- Dependencies & storage ------------------------------------------------

// DepsScan returns cached storage statistics when still fresh, otherwise it
// measures caches, global package directories and project artifacts.
func (s *Service) DepsScan(ctx context.Context) (domain.StorageReport, error) {
	return s.app.Engine.DepsScanCached(ctx)
}

// DepsRefresh forces a fresh storage scan, ignoring the cached report.
func (s *Service) DepsRefresh(ctx context.Context) (domain.StorageReport, error) {
	return s.app.Engine.RefreshDepsCache(ctx)
}

// PlanCleanup builds a plan to quarantine or permanently delete storage.
func (s *Service) PlanCleanup(ctx context.Context, req domain.CleanupRequest) (domain.Plan, error) {
	return s.app.Engine.PlanCleanup(ctx, req)
}

// ListQuarantine lists items currently held in quarantine.
func (s *Service) ListQuarantine(ctx context.Context) ([]domain.QuarantineRecord, error) {
	return s.app.Engine.ListQuarantine(ctx)
}

// PlanRestoreQuarantine builds a plan to restore a quarantined item.
func (s *Service) PlanRestoreQuarantine(ctx context.Context, quarantineID string) (domain.Plan, error) {
	return s.app.Engine.PlanRestoreQuarantine(ctx, quarantineID)
}

// PlanPurgeQuarantine builds a plan to permanently delete a quarantined item.
func (s *Service) PlanPurgeQuarantine(ctx context.Context, quarantineID string) (domain.Plan, error) {
	return s.app.Engine.PlanPurgeQuarantine(ctx, quarantineID)
}

// PlanRelocate builds a plan to migrate a relocatable cache directory.
func (s *Service) PlanRelocate(ctx context.Context, req domain.RelocateRequest) (domain.Plan, error) {
	return s.app.Engine.PlanRelocate(ctx, req)
}

// PlanSetUserEnv builds a plan to set or remove one user-level environment
// variable (never a system-level variable).
func (s *Service) PlanSetUserEnv(ctx context.Context, req domain.UserEnvSetRequest) (domain.Plan, error) {
	return s.app.Engine.PlanSetUserEnv(ctx, req)
}

// PlanPackageUninstall builds a plan to remove one or more global packages.
func (s *Service) PlanPackageUninstall(ctx context.Context, req domain.PackageActionRequest) (domain.Plan, error) {
	return s.app.Engine.PlanPackageUninstall(ctx, req)
}

// PlanPackageUpgrade builds a plan to upgrade one or more global packages.
func (s *Service) PlanPackageUpgrade(ctx context.Context, req domain.PackageActionRequest) (domain.Plan, error) {
	return s.app.Engine.PlanPackageUpgrade(ctx, req)
}

// ---- Doctor ----------------------------------------------------------------

// Doctor runs read-only diagnostics and returns findings.
func (s *Service) Doctor(ctx context.Context) (domain.DoctorReport, error) {
	return s.app.Engine.Doctor(ctx)
}

// PlanDoctorFix builds a previewable optimization plan for the given doctor
// findings. An empty findingIDs slice plans every automatic fix (one-click
// optimization); manual findings produce a command-only plan.
func (s *Service) PlanDoctorFix(ctx context.Context, findingIDs []string) (domain.Plan, error) {
	return s.app.Engine.PlanDoctorFix(ctx, findingIDs)
}

// ---- Native dialogs --------------------------------------------------------

// PickDirectory opens the native directory chooser and returns the chosen path.
// An empty string means the user cancelled.
func (s *Service) PickDirectory(ctx context.Context, title string) (string, error) {
	if s.wails == nil {
		return "", fmt.Errorf("对话框不可用")
	}
	if strings.TrimSpace(title) == "" {
		title = "选择目录"
	}
	path, err := s.wails.Dialog.OpenFile().
		SetTitle(title).
		CanChooseDirectories(true).
		CanChooseFiles(false).
		PromptForSingleSelection()
	if err != nil {
		if isDialogCancelled(err) {
			return "", nil
		}
		return "", fmt.Errorf("打开目录选择框失败: %w", err)
	}
	return path, nil
}

// PickFile opens the native file chooser and returns the chosen path. An empty
// string means the user cancelled.
func (s *Service) PickFile(ctx context.Context, title string) (string, error) {
	if s.wails == nil {
		return "", fmt.Errorf("对话框不可用")
	}
	if strings.TrimSpace(title) == "" {
		title = "选择文件"
	}
	path, err := s.wails.Dialog.OpenFile().
		SetTitle(title).
		CanChooseDirectories(false).
		CanChooseFiles(true).
		PromptForSingleSelection()
	if err != nil {
		if isDialogCancelled(err) {
			return "", nil
		}
		return "", fmt.Errorf("打开文件选择框失败: %w", err)
	}
	return path, nil
}

// PickTextFile opens the native file chooser and returns the content of the
// chosen UTF-8 text file (at most 4 MiB). An empty string means the user
// cancelled.
func (s *Service) PickTextFile(ctx context.Context, title string) (string, error) {
	path, err := s.PickFile(ctx, title)
	if err != nil || strings.TrimSpace(path) == "" {
		return "", err
	}
	const maxBytes = 4 << 20
	info, err := os.Stat(path)
	if err != nil {
		return "", fmt.Errorf("读取文件信息失败: %w", err)
	}
	if info.IsDir() {
		return "", fmt.Errorf("所选路径是目录而不是文件")
	}
	if info.Size() > maxBytes {
		return "", fmt.Errorf("文件过大（%d 字节），最多支持 4 MiB 的文本文件", info.Size())
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("读取文件失败: %w", err)
	}
	return string(data), nil
}

// SaveTextFile asks for a destination with the native save dialog and writes
// content to it. It returns the saved path, or an empty string if cancelled.
func (s *Service) SaveTextFile(ctx context.Context, defaultName, content string) (string, error) {
	if s.wails == nil {
		return "", fmt.Errorf("对话框不可用")
	}
	if strings.TrimSpace(defaultName) == "" {
		defaultName = "lambda-export.json"
	}
	path, err := s.wails.Dialog.SaveFile().
		SetFilename(filepath.Base(defaultName)).
		PromptForSingleSelection()
	if err != nil {
		if isDialogCancelled(err) {
			return "", nil
		}
		return "", fmt.Errorf("打开保存对话框失败: %w", err)
	}
	if strings.TrimSpace(path) == "" {
		return "", nil
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		return "", fmt.Errorf("写入文件失败: %w", err)
	}
	return path, nil
}

// isDialogCancelled reports whether a native dialog error only means the user
// closed or cancelled the chooser (Wails surfaces this as "cancelled by user").
func isDialogCancelled(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.Canceled) {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "cancel") || strings.Contains(msg, "取消")
}
