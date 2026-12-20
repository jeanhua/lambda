package uv

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
	"github.com/jeanhua/lambda/internal/planner"
)

func TestPlanInstallApplyAndCache(t *testing.T) {
	ctx := context.Background()
	archive, sum := makeFakeArchive(t, map[string]string{
		"uv.exe":  "stub-uv-014",
		"uvx.exe": "stub-uvx-014",
		"uvw.exe": "stub-uvw-014",
	})
	var hits int32
	srv := newReleaseServer(t, archive, sum, "uv-x86_64-pc-windows-msvc.zip", &hits)
	exec := &fakeExecutor{look: map[string]string{}}
	rt, paths := newTestRuntime(t, exec, srv.Client())
	p := &Provider{ReleasesURL: srv.URL + "/releases"}

	plan, err := p.PlanInstall(ctx, rt, domain.InstallRequest{Activate: true})
	if err != nil {
		t.Fatalf("PlanInstall: %v", err)
	}
	if hits != 0 {
		t.Fatalf("PlanInstall must not download archive, hits=%d", hits)
	}
	target := filepath.Join(paths.ManagedDir, "uv", "0.14.0")
	if plan.Operation != "install" || plan.Title == "" || plan.Summary == "" || len(plan.Steps) < 4 {
		t.Fatalf("plan = %+v", plan.Plan)
	}
	if !plan.ActivateAfter || plan.Destructive || len(plan.SnapshotPaths) != 0 {
		t.Fatalf("plan flags = %+v", plan.Plan)
	}
	if plan.Target == nil || plan.Target.Path != target || plan.Target.Version != "0.14.0" || !plan.Target.Managed || plan.Target.Source != sourceManaged {
		t.Fatalf("target = %+v", plan.Target)
	}
	if plan.Target.Executable != filepath.Join(target, "uv.exe") || len(plan.Target.Activation.PathDirs) != 1 || plan.Target.Activation.PathDirs[0] != target {
		t.Fatalf("target executable/activation = %+v", plan.Target)
	}
	if len(plan.Warnings) == 0 || !strings.Contains(strings.Join(plan.Warnings, " "), "激活") {
		t.Fatalf("warnings = %v", plan.Warnings)
	}
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Fatalf("PlanInstall must not create target: %v", err)
	}

	res, err := plan.Apply(ctx, planner.NopReporter{})
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if hits != 1 {
		t.Fatalf("archive download hits = %d", hits)
	}
	if res.Message == "" || res.Outputs["version"] != "0.14.0" || res.Outputs["path"] != target || res.Outputs["executable"] != filepath.Join(target, "uv.exe") {
		t.Fatalf("result = %+v", res)
	}
	if len(res.ChangedPaths) != 1 || res.ChangedPaths[0] != target {
		t.Fatalf("changed paths = %v", res.ChangedPaths)
	}
	for name, content := range map[string]string{"uv.exe": "stub-uv-014", "uvx.exe": "stub-uvx-014", "uvw.exe": "stub-uvw-014"} {
		b, err := os.ReadFile(filepath.Join(target, name))
		if err != nil || string(b) != content {
			t.Fatalf("%s content = %q err=%v", name, string(b), err)
		}
	}
	if _, err := os.Stat(filepath.Join(paths.DownloadsDir, "uv", "uv-x86_64-pc-windows-msvc.zip")); err != nil {
		t.Fatalf("archive cache missing: %v", err)
	}
	// Reinstall into the existing version directory is rejected before Apply.
	if _, err := p.PlanInstall(ctx, rt, domain.InstallRequest{}); err == nil || !strings.Contains(err.Error(), "目标目录已存在") {
		t.Fatalf("expected existing target error, got %v", err)
	}
}

func TestPlanInstallCustomRootWrappedArchive(t *testing.T) {
	ctx := context.Background()
	archive, sum := makeFakeArchive(t, map[string]string{
		"uv-installer/uv.exe":  "stub-uv",
		"uv-installer/uvx.exe": "stub-uvx",
	})
	srv := newReleaseServer(t, archive, sum, "uv-x86_64-pc-windows-msvc.zip", new(int32))
	rt, _ := newTestRuntime(t, &fakeExecutor{look: map[string]string{}}, srv.Client())
	customRoot := filepath.Join(t.TempDir(), "custom-uv-root")
	p := &Provider{ReleasesURL: srv.URL + "/releases"}
	plan, err := p.PlanInstall(ctx, rt, domain.InstallRequest{InstallRoot: customRoot})
	if err != nil {
		t.Fatalf("PlanInstall custom: %v", err)
	}
	target := filepath.Join(customRoot, "0.14.0")
	if plan.Target == nil || plan.Target.Path != target || plan.Target.Managed {
		t.Fatalf("custom target = %+v", plan.Target)
	}
	if plan.RegisterScanDir != customRoot {
		t.Fatalf("RegisterScanDir = %q", plan.RegisterScanDir)
	}
	if len(plan.Warnings) == 0 || !strings.Contains(strings.Join(plan.Warnings, " "), customRoot) {
		t.Fatalf("expected custom root warning: %v", plan.Warnings)
	}
	if _, err := plan.Apply(ctx, nil); err != nil {
		t.Fatalf("Apply custom: %v", err)
	}
	if _, err := os.Stat(filepath.Join(target, "uv.exe")); err != nil {
		t.Fatalf("flattened uv.exe missing: %v", err)
	}
	if _, err := os.Stat(filepath.Join(target, "uvx.exe")); err != nil {
		t.Fatalf("flattened uvx.exe missing: %v", err)
	}
	if _, err := os.Stat(filepath.Join(target, "uv-installer")); !os.IsNotExist(err) {
		t.Fatalf("wrapper directory should be removed: %v", err)
	}
}

func TestPlanInstallPreflightAndFailurePaths(t *testing.T) {
	ctx := context.Background()
	archive, sum := makeFakeArchive(t, map[string]string{"uv.exe": "stub-uv"})
	srv := newReleaseServer(t, archive, sum, "uv-x86_64-pc-windows-msvc.zip", new(int32))
	rt, paths := newTestRuntime(t, &fakeExecutor{look: map[string]string{}}, srv.Client())
	p := &Provider{ReleasesURL: srv.URL + "/releases"}

	if _, err := p.PlanInstall(ctx, rt, domain.InstallRequest{Provider: "python"}); err == nil {
		t.Fatal("expected provider mismatch error")
	}
	if _, err := (&Provider{ReleasesURL: srv.URL + "/releases"}).PlanInstall(ctx, nil, domain.InstallRequest{}); err == nil {
		t.Fatal("expected missing runtime error")
	}
	// Invalid checksum material is rejected before planning.
	badChecksumPlan, err := p.resolveRelease(ctx, rt, "0.14.0")
	if err != nil || badChecksumPlan.SHA256 != sum {
		t.Fatalf("resolveRelease = %+v err=%v", badChecksumPlan, err)
	}
	if err := verifyUVArchive(filepath.Join(t.TempDir(), "missing"), badChecksumPlan); err == nil {
		t.Fatal("expected missing archive error")
	}
	tempArchive := filepath.Join(t.TempDir(), "wrong.zip")
	writeTestFile(t, tempArchive, "wrong")
	if err := verifyUVArchive(tempArchive, badChecksumPlan); err == nil || !strings.Contains(err.Error(), "校验失败") {
		t.Fatalf("expected checksum failure, got %v", err)
	}

	// Downloaded archive mismatch leaves no target or staging directories.
	wrongArchive, _ := makeFakeArchive(t, map[string]string{"uv.exe": "tampered"})
	var hits int32
	badSrv := newReleaseServer(t, wrongArchive, sum, "uv-x86_64-pc-windows-msvc.zip", &hits)
	badRT, badPaths := newTestRuntime(t, &fakeExecutor{look: map[string]string{}}, badSrv.Client())
	badPlan, err := (&Provider{ReleasesURL: badSrv.URL + "/releases"}).PlanInstall(ctx, badRT, domain.InstallRequest{})
	if err != nil {
		t.Fatalf("PlanInstall mismatch: %v", err)
	}
	if _, err := badPlan.Apply(ctx, nil); err == nil {
		t.Fatal("expected checksum mismatch failure")
	}
	if _, err := os.Stat(filepath.Join(badPaths.ManagedDir, "uv", "0.14.0")); !os.IsNotExist(err) {
		t.Fatalf("failed install must not create target: %v", err)
	}
	if entries, err := os.ReadDir(filepath.Join(badPaths.ManagedDir, "uv")); err == nil {
		for _, entry := range entries {
			if strings.Contains(entry.Name(), "staging") {
				t.Fatalf("staging directory left behind: %s", entry.Name())
			}
		}
	}

	// Archive without uv executable fails after extraction and cleans staging.
	noExeArchive, noExeSum := makeFakeArchive(t, map[string]string{"README.txt": "no binary"})
	noExeSrv := newReleaseServer(t, noExeArchive, noExeSum, "uv-x86_64-pc-windows-msvc.zip", new(int32))
	noExeRT, _ := newTestRuntime(t, &fakeExecutor{look: map[string]string{}}, noExeSrv.Client())
	noExePlan, err := (&Provider{ReleasesURL: noExeSrv.URL + "/releases"}).PlanInstall(ctx, noExeRT, domain.InstallRequest{})
	if err != nil {
		t.Fatalf("PlanInstall no-exe: %v", err)
	}
	if _, err := noExePlan.Apply(ctx, nil); err == nil || !strings.Contains(err.Error(), "未找到可执行文件") {
		t.Fatalf("expected missing executable failure, got %v", err)
	}
	if entries, err := os.ReadDir(filepath.Join(paths.ManagedDir, "uv")); err == nil {
		for _, entry := range entries {
			if strings.Contains(entry.Name(), "staging") {
				t.Fatalf("staging directory left behind after extract failure: %s", entry.Name())
			}
		}
	}
}

func TestPlanUpgradeUninstallAndManualGuidance(t *testing.T) {
	ctx := context.Background()
	archive, sum := makeFakeArchive(t, map[string]string{"uv.exe": "stub-uv-014", "uvx.exe": "stub-uvx"})
	srv := newReleaseServer(t, archive, sum, "uv-x86_64-pc-windows-msvc.zip", new(int32))
	rt, paths := newTestRuntime(t, &fakeExecutor{look: map[string]string{}}, srv.Client())
	p := &Provider{ReleasesURL: srv.URL + "/releases"}

	oldDir := filepath.Join(paths.ManagedDir, "uv", "0.13.9")
	writeTestFile(t, filepath.Join(oldDir, "uv.exe"), "stub-uv-0139")
	oldInst := domain.Installation{
		ID:       "uv-old",
		Provider: providerID,
		Version:  "0.13.9",
		Path:     oldDir,
		Managed:  true,
		Active:   true,
	}
	plan, err := p.PlanUpgrade(ctx, rt, oldInst)
	if err != nil {
		t.Fatalf("PlanUpgrade: %v", err)
	}
	if plan.Operation != "upgrade" || plan.Target == nil || plan.Target.Version != "0.14.0" || plan.Target.Path != filepath.Join(paths.ManagedDir, "uv", "0.14.0") {
		t.Fatalf("upgrade plan = %+v target=%+v", plan.Plan, plan.Target)
	}
	if !plan.ActivateAfter || len(plan.Warnings) == 0 || !strings.Contains(strings.Join(plan.Warnings, " "), "0.13.9") {
		t.Fatalf("upgrade flags/warnings = %+v", plan.Plan)
	}
	already := oldInst
	already.Version = "0.14.0"
	if _, err := p.PlanUpgrade(ctx, rt, already); !errors.Is(err, ErrAlreadyLatest) {
		t.Fatalf("expected ErrAlreadyLatest, got %v", err)
	}
	if _, err := p.PlanUpgrade(ctx, rt, domain.Installation{Provider: providerID, Version: "0.13.9", Path: oldDir, Managed: false}); err == nil {
		t.Fatal("non-managed upgrade should be rejected")
	}
	if _, err := p.PlanUpgrade(ctx, rt, domain.Installation{Provider: "python", Version: "0.13.9", Path: oldDir, Managed: true}); err == nil {
		t.Fatal("foreign provider upgrade should be rejected")
	}
	if _, err := plan.Apply(ctx, nil); err != nil {
		t.Fatalf("apply upgrade: %v", err)
	}
	newDir := filepath.Join(paths.ManagedDir, "uv", "0.14.0")
	if _, err := os.Stat(filepath.Join(newDir, "uv.exe")); err != nil {
		t.Fatalf("upgraded install missing: %v", err)
	}
	if _, err := os.Stat(filepath.Join(oldDir, "uv.exe")); err != nil {
		t.Fatalf("old version should be retained: %v", err)
	}

	newInst := domain.Installation{
		ID:       "uv-new",
		Provider: providerID,
		Version:  "0.14.0",
		Path:     newDir,
		Managed:  true,
		Active:   true,
	}
	if _, err := p.PlanUninstall(ctx, rt, newInst); err == nil || !strings.Contains(err.Error(), "当前激活") {
		t.Fatalf("active uninstall error = %v", err)
	}
	selectedInst := newInst
	selectedInst.Active = false
	rt.SetSelected(providerID, selectedInst)
	if _, err := p.PlanUninstall(ctx, rt, selectedInst); err == nil || !strings.Contains(err.Error(), "当前已被") {
		t.Fatalf("selected uninstall error = %v", err)
	}
	rt.ClearSelected(providerID)
	oldInst.Active = false

	uninstallPlan, err := p.PlanUninstall(ctx, rt, oldInst)
	if err != nil {
		t.Fatalf("PlanUninstall managed: %v", err)
	}
	if !uninstallPlan.Destructive || uninstallPlan.Operation != "uninstall" || uninstallPlan.Title == "" {
		t.Fatalf("uninstall plan = %+v", uninstallPlan.Plan)
	}
	if _, err := uninstallPlan.Apply(ctx, nil); err != nil {
		t.Fatalf("apply uninstall: %v", err)
	}
	if _, err := os.Stat(oldDir); !os.IsNotExist(err) {
		t.Fatalf("uninstalled directory still exists: %v", err)
	}
	if _, err := os.Stat(filepath.Join(paths.ManagedDir, "uv")); err != nil {
		t.Fatalf("provider root should remain: %v", err)
	}

	// Managed path validation: nested, provider root and outside paths fail.
	for _, bad := range []domain.Installation{
		{Provider: providerID, Managed: true, Path: filepath.Join(newDir, "nested"), Version: "nested"},
		{Provider: providerID, Managed: true, Path: filepath.Join(paths.ManagedDir, "uv"), Version: "root"},
		{Provider: providerID, Managed: true, Path: filepath.Join(t.TempDir(), "outside"), Version: "outside"},
	} {
		if _, err := p.PlanUninstall(ctx, rt, bad); err == nil {
			t.Errorf("accepted invalid managed path %+v", bad)
		}
	}
	if _, err := p.PlanUninstall(ctx, rt, domain.Installation{Provider: "python", Managed: false, Path: t.TempDir()}); err == nil {
		t.Error("foreign provider uninstall should be rejected")
	}

	// Non-managed dedicated uv directory: recursive removal is only offered
	// for a directory containing nothing but uv components.
	extBin := filepath.Join(t.TempDir(), "extbin")
	extExe := filepath.Join(extBin, "uv.exe")
	writeTestFile(t, extExe, "stub-ext")
	writeTestFile(t, filepath.Join(extBin, "uvx.exe"), "stub-ext-uvx")
	manualPlan, err := p.PlanUninstall(ctx, rt, domain.Installation{Provider: providerID, Version: "0.10.0", Path: extBin, Executable: extExe, Managed: false, Active: true})
	if err != nil {
		t.Fatalf("PlanUninstall manual: %v", err)
	}
	if !manualPlan.Manual || !manualPlan.Destructive || len(manualPlan.Commands) != 1 || manualPlan.Commands[0] != core.ManualRemoveCommand(rt.GOOS, extBin) {
		t.Fatalf("manual plan = %+v", manualPlan.Plan)
	}
	if strings.Contains(strings.Join(manualPlan.Commands, " "), "self uninstall") {
		t.Fatalf("manual plan must not suggest unsupported self uninstall: %v", manualPlan.Commands)
	}
	if _, err := manualPlan.Apply(ctx, nil); err == nil {
		t.Fatal("manual plan must not apply automatically")
	}
	if _, err := os.Stat(extExe); err != nil {
		t.Fatalf("manual plan must not delete files: %v", err)
	}
	if _, err := os.Stat(filepath.Join(extBin, "uvx.exe")); err != nil {
		t.Fatalf("manual plan must not delete companion binaries: %v", err)
	}

	// Shared directory fallback: even when Executable is missing, only the uv
	// binaries are targeted and the shared directory itself is never removed.
	sharedDir := filepath.Join(t.TempDir(), "shared-bin")
	sharedUV := filepath.Join(sharedDir, "uv.exe")
	writeTestFile(t, sharedUV, "stub-uv")
	writeTestFile(t, filepath.Join(sharedDir, "other-tool.exe"), "stub-other")
	noExePlan, err := p.PlanUninstall(ctx, rt, domain.Installation{Provider: providerID, Version: "0.10.0", Path: sharedDir, Executable: filepath.Join(sharedDir, "missing.exe"), Managed: false})
	if err != nil {
		t.Fatalf("PlanUninstall manual fallback: %v", err)
	}
	if !noExePlan.Manual || len(noExePlan.Commands) != 1 || noExePlan.Commands[0] != core.ManualRemoveCommand(rt.GOOS, sharedUV) {
		t.Fatalf("manual fallback plan = %+v", noExePlan.Plan)
	}
	if noExePlan.Commands[0] == core.ManualRemoveCommand(rt.GOOS, sharedDir) {
		t.Fatalf("manual fallback must not delete the shared directory: %v", noExePlan.Commands)
	}
	if strings.Contains(strings.Join(noExePlan.Commands, " "), "self uninstall") {
		t.Fatalf("manual fallback must not suggest unsupported self uninstall: %v", noExePlan.Commands)
	}
	if len(noExePlan.Warnings) == 0 || !strings.Contains(strings.Join(noExePlan.Warnings, " "), "共享目录") {
		t.Fatalf("manual fallback warnings = %v", noExePlan.Warnings)
	}

	// A directory without uv executables is refused instead of being removed.
	otherDir := filepath.Join(t.TempDir(), "other")
	writeTestFile(t, filepath.Join(otherDir, "other-tool.exe"), "stub-other")
	if _, err := p.PlanUninstall(ctx, rt, domain.Installation{Provider: providerID, Version: "0.10.0", Path: otherDir, Managed: false}); err == nil || !strings.Contains(err.Error(), "未在") {
		t.Fatalf("expected refusal for directory without uv binaries, got %v", err)
	}
}

func TestCustomRootUnderManagedDirIsRejectedAndUnmanaged(t *testing.T) {
	ctx := context.Background()
	archive, sum := makeFakeArchive(t, map[string]string{"uv.exe": "stub-uv-014"})
	srv := newReleaseServer(t, archive, sum, "uv-x86_64-pc-windows-msvc.zip", new(int32))
	rt, paths := newTestRuntime(t, &fakeExecutor{look: map[string]string{}}, srv.Client())
	customRoot := filepath.Join(paths.ManagedDir, "uv-custom")
	p := &Provider{ReleasesURL: srv.URL + "/releases"}
	if _, err := p.PlanInstall(ctx, rt, domain.InstallRequest{InstallRoot: customRoot}); err == nil || !strings.Contains(err.Error(), "不能位于 Lambda 托管目录内") {
		t.Fatalf("custom root inside ManagedDir must be rejected, got %v", err)
	}

	// A pre-existing installation in an allowed-but-unmanaged location under
	// ManagedDir is detected as non-managed, matching upgrade/uninstall checks.
	installDir := filepath.Join(customRoot, "0.14.0")
	writeTestFile(t, filepath.Join(installDir, "uv.exe"), "stub-uv-014")
	rt.SetScanDirs(map[string][]string{providerID: {customRoot}})
	det, err := p.Detect(ctx, rt)
	if err != nil {
		t.Fatalf("Detect: %v", err)
	}
	var found *domain.Installation
	for i := range det.Installations {
		if det.Installations[i].Version == "0.14.0" {
			found = &det.Installations[i]
			break
		}
	}
	if found == nil {
		t.Fatalf("custom installation not detected: %+v", det.Installations)
	}
	if found.Managed {
		t.Fatalf("custom root inside ManagedDir must not be marked managed: %+v", found)
	}
	if _, err := p.PlanUpgrade(ctx, rt, *found); err == nil || !strings.Contains(err.Error(), "仅支持升级") {
		t.Fatalf("non-managed upgrade should be rejected, got %v", err)
	}
	if _, err := p.PlanUninstall(ctx, rt, *found); err == nil || !strings.Contains(err.Error(), "托管目录内") {
		t.Fatalf("uninstall inside ManagedDir should be refused by path validation, got %v", err)
	}
}

func TestSymlinkedManagedRootInstallDetectMatches(t *testing.T) {
	ctx := context.Background()
	archive, sum := makeFakeArchive(t, map[string]string{"uv.exe": "stub-uv-014"})
	srv := newReleaseServer(t, archive, sum, "uv-x86_64-pc-windows-msvc.zip", new(int32))
	rt, paths := newTestRuntime(t, &fakeExecutor{look: map[string]string{}}, srv.Client())
	realManaged := resolveCanonicalPath(paths.ManagedDir)
	link := filepath.Join(t.TempDir(), "managed-link")
	if err := os.Symlink(realManaged, link); err != nil {
		t.Skipf("symlink unavailable on this platform: %v", err)
	}
	rt.Paths.ManagedDir = link
	p := &Provider{ReleasesURL: srv.URL + "/releases"}
	plan, err := p.PlanInstall(ctx, rt, domain.InstallRequest{})
	if err != nil {
		t.Fatalf("PlanInstall: %v", err)
	}
	if _, err := plan.Apply(ctx, nil); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	det, err := p.Detect(ctx, rt)
	if err != nil {
		t.Fatalf("Detect: %v", err)
	}
	var found *domain.Installation
	for i := range det.Installations {
		if det.Installations[i].ID == plan.Target.ID {
			found = &det.Installations[i]
			break
		}
	}
	if found == nil {
		t.Fatalf("installed ID %q not detected through symlinked managed root: %+v", plan.Target.ID, det.Installations)
	}
	if !found.Managed {
		t.Fatalf("detected installation via symlink should be managed: %+v", found)
	}
	if _, err := p.PlanUpgrade(ctx, rt, *found); !errors.Is(err, ErrAlreadyLatest) {
		t.Fatalf("PlanUpgrade through symlink = %v, want ErrAlreadyLatest", err)
	}
	rt.SetSelected(providerID, *found)
	if _, err := p.PlanUninstall(ctx, rt, *found); err == nil || !strings.Contains(err.Error(), "当前已被") {
		t.Fatalf("expected selected rejection after path validation, got %v", err)
	}
	rt.ClearSelected(providerID)
	uninstallPlan, err := p.PlanUninstall(ctx, rt, *found)
	if err != nil {
		t.Fatalf("PlanUninstall through symlink: %v", err)
	}
	if uninstallPlan.Manual || !uninstallPlan.Destructive {
		t.Fatalf("uninstall plan = %+v", uninstallPlan.Plan)
	}
}

func TestManualPlanTimestampAndVersionHelpers(t *testing.T) {
	rt, _ := newTestRuntime(t, &fakeExecutor{look: map[string]string{}}, nil)
	rt.SetOverrides(map[string]string{})
	rt.GOOS = "windows"
	extDir := filepath.Join(t.TempDir(), "bin")
	writeTestFile(t, filepath.Join(extDir, "uv.exe"), "stub")
	plan, err := (&Provider{}).PlanUninstall(context.Background(), rt, domain.Installation{Provider: providerID, Path: extDir, Executable: filepath.Join(extDir, "uv.exe")})
	if err != nil {
		t.Fatalf("PlanUninstall: %v", err)
	}
	if plan.CreatedAt.IsZero() || !plan.CreatedAt.Equal(rt.NowTime()) {
		t.Fatalf("createdAt = %v", plan.CreatedAt)
	}
	if got := NormalizeVersion("uv-0.14.0"); got != "0.14.0" {
		t.Fatalf("NormalizeVersion = %q", got)
	}
	if IsPrerelease("0.15.0rc1") != true || IsPrerelease("0.15.0") != false {
		t.Fatal("IsPrerelease mismatch")
	}
	if CompareVersions("0.14.0", "0.13.10") <= 0 || CompareVersions("0.14.0", "0.14.0rc1") <= 0 {
		t.Fatal("CompareVersions ordering mismatch")
	}
	if v, ok := parseUVVersionOutput("uv 0.14.0 (abc123 2026-12-17)"); !ok || v != "0.14.0" {
		t.Fatalf("parseUVVersionOutput = %q %v", v, ok)
	}
}
