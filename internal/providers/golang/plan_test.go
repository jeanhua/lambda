package golang

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
)

func TestPlanInstallAndApplySuccess(t *testing.T) {
	ctx := context.Background()
	zipData := makeGoZip(t, "1.24.2")
	filename := "go1.24.2.windows-amd64.zip"
	release := testWindowsRelease("1.24.2", zipData, true)
	rs := newReleaseServer(t, []Release{release}, map[string][]byte{filename: zipData})
	rt := newTestRuntime(t, &fakeExecutor{lookErr: errors.New("go not found")}, rs.server.Client())
	p := rs.provider()

	target := filepath.Join(managedRoot(rt), "1.24.2")
	exePath := filepath.Join(target, "bin", "go.exe")
	archivePath := filepath.Join(downloadDir(rt), filename)

	plan, err := p.PlanInstall(ctx, rt, domain.InstallRequest{
		Provider: "go",
		Version:  "go1.24.2",
		Activate: true,
	})
	if err != nil {
		t.Fatalf("PlanInstall: %v", err)
	}
	if plan.Provider != "go" || plan.Operation != "install" {
		t.Errorf("plan provider/operation = (%q, %q)", plan.Provider, plan.Operation)
	}
	if !containsHan(plan.Title) || !strings.Contains(plan.Title, "1.24.2") {
		t.Errorf("Title = %q, want Chinese install title", plan.Title)
	}
	if !containsHan(plan.Summary) {
		t.Errorf("Summary = %q, want Chinese summary", plan.Summary)
	}
	if plan.Steps == nil || len(plan.Steps) == 0 {
		t.Fatal("Steps must be non-empty")
	}
	for i, step := range plan.Steps {
		if step.Title == "" || step.Target == "" {
			t.Errorf("step[%d] incomplete: %+v", i, step)
		}
		if !containsHan(step.Title) {
			t.Errorf("step[%d].Title = %q, want Chinese", i, step.Title)
		}
	}
	if plan.Warnings == nil {
		t.Error("Warnings should be non-nil")
	}
	if plan.EstimatedDownloadBytes != int64(len(zipData)) {
		t.Errorf("EstimatedDownloadBytes = %d, want %d", plan.EstimatedDownloadBytes, len(zipData))
	}
	if plan.EstimatedDiskBytes != int64(len(zipData))*diskExpansionFactor {
		t.Errorf("EstimatedDiskBytes = %d, want %d", plan.EstimatedDiskBytes, len(zipData)*diskExpansionFactor)
	}
	if !strings.Contains(plan.TargetDescription, "1.24.2") || !strings.Contains(plan.TargetDescription, "windows/amd64") {
		t.Errorf("TargetDescription = %q", plan.TargetDescription)
	}
	if !plan.CreatedAt.Equal(rt.NowTime()) {
		t.Errorf("CreatedAt = %v, want %v", plan.CreatedAt, rt.NowTime())
	}
	if !plan.ActivateAfter {
		t.Error("ActivateAfter = false, want true from req.Activate")
	}
	if plan.Destructive {
		t.Error("Destructive = true for install")
	}

	inst := plan.Target
	if inst == nil {
		t.Fatal("plan.Target is nil")
	}
	if inst.ID != core.InstallationID("go", core.CanonicalPath(target)) {
		t.Errorf("Target.ID = %q", inst.ID)
	}
	if inst.Provider != "go" || inst.Name != "Go 1.24.2" {
		t.Errorf("Target identity = (%q, %q)", inst.Provider, inst.Name)
	}
	if inst.Version != "1.24.2" || inst.RawVersion != "go1.24.2" {
		t.Errorf("Target versions = (%q, %q)", inst.Version, inst.RawVersion)
	}
	if inst.Path != target || inst.Executable != exePath {
		t.Errorf("Target paths = (%q, %q)", inst.Path, inst.Executable)
	}
	if inst.Source != "managed" || !inst.Managed {
		t.Errorf("Target source/managed = (%q, %v)", inst.Source, inst.Managed)
	}
	if inst.Active || inst.Selected {
		t.Errorf("Target active/selected = (%v, %v), want false", inst.Active, inst.Selected)
	}
	if inst.Activation == nil || len(inst.Activation.PathDirs) != 1 || inst.Activation.PathDirs[0] != filepath.Join(target, "bin") {
		t.Fatalf("Target.Activation = %+v", inst.Activation)
	}
	if inst.Activation.Env["GOROOT"] != target {
		t.Errorf("Target GOROOT = %q, want %q", inst.Activation.Env["GOROOT"], target)
	}

	// Planning must be read-only.
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Fatalf("target exists after planning: %v", err)
	}
	if _, err := os.Stat(downloadDir(rt)); !os.IsNotExist(err) {
		t.Fatalf("download dir exists after planning: %v", err)
	}
	if rs.ArchiveHits() != 0 || rs.ReleaseHits() != 1 {
		t.Errorf("HTTP hits after planning = (archive %d, release %d)", rs.ArchiveHits(), rs.ReleaseHits())
	}

	rep := &recordingReporter{}
	result, err := plan.Apply(ctx, rep)
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if !strings.Contains(result.Message, "1.24.2") || !containsHan(result.Message) {
		t.Errorf("result.Message = %q", result.Message)
	}
	if len(result.ChangedPaths) != 1 || result.ChangedPaths[0] != target {
		t.Errorf("ChangedPaths = %v, want [%s]", result.ChangedPaths, target)
	}
	if result.Outputs["path"] != target || result.Outputs["executable"] != exePath || result.Outputs["version"] != "1.24.2" {
		t.Errorf("Outputs = %v", result.Outputs)
	}
	if got := string(readAllFile(t, filepath.Join(target, "bin", "go.exe"))); got != "fake-go-1.24.2" {
		t.Errorf("installed go.exe = %q", got)
	}
	if got := string(readAllFile(t, filepath.Join(target, "VERSION"))); got != "go1.24.2\n" {
		t.Errorf("installed VERSION = %q", got)
	}
	if _, err := os.Stat(filepath.Join(target, "src", "hello", "hello.go")); err != nil {
		t.Errorf("expected extracted source file: %v", err)
	}
	if _, err := os.Stat(filepath.Join(target, "go")); !os.IsNotExist(err) {
		t.Errorf("top-level go/ dir should be stripped, stat err = %v", err)
	}
	if got := readAllFile(t, archivePath); string(got) != string(zipData) {
		t.Errorf("cached archive content mismatch")
	}
	if rs.ArchiveHits() != 1 {
		t.Errorf("archive hits = %d, want 1", rs.ArchiveHits())
	}
	if entries := managedEntries(t, rt); len(entries) != 1 || entries[0] != "1.24.2" {
		t.Errorf("managed entries = %v, want [1.24.2]", entries)
	}
	if entries := downloadEntries(t, rt); len(entries) != 1 || entries[0] != filename {
		t.Errorf("download entries = %v, want [%s]", entries, filename)
	}
	if len(rep.progress) == 0 || rep.progress[len(rep.progress)-1] != 100 {
		t.Errorf("final progress = %v, want 100", rep.progress)
	}
	for _, pct := range rep.progress {
		if pct < -1 || pct > 100 {
			t.Errorf("progress out of range: %d", pct)
		}
	}

	// Installing the same version again is refused.
	if _, err := p.PlanInstall(ctx, rt, domain.InstallRequest{Version: "1.24.2"}); err == nil || !strings.Contains(err.Error(), "已存在") {
		t.Fatalf("duplicate install error = %v, want 已存在", err)
	}

	// Cached archive is reused after the target is removed.
	if err := os.RemoveAll(target); err != nil {
		t.Fatalf("remove target: %v", err)
	}
	hitsBefore := rs.ArchiveHits()
	plan2, err := p.PlanInstall(ctx, rt, domain.InstallRequest{Version: "1.24.2", Activate: false})
	if err != nil {
		t.Fatalf("second PlanInstall: %v", err)
	}
	if plan2.ActivateAfter {
		t.Error("second plan ActivateAfter = true, want false")
	}
	if _, err := plan2.Apply(ctx, &recordingReporter{}); err != nil {
		t.Fatalf("second Apply (cached): %v", err)
	}
	if rs.ArchiveHits() != hitsBefore {
		t.Errorf("cached archive hit network: before=%d after=%d", hitsBefore, rs.ArchiveHits())
	}
	if _, err := os.Stat(exePath); err != nil {
		t.Errorf("cached reinstall missing executable: %v", err)
	}
}

func TestPlanInstallCustomRoot(t *testing.T) {
	ctx := context.Background()
	zipData := makeGoZip(t, "1.24.2")
	filename := "go1.24.2.windows-amd64.zip"
	release := testWindowsRelease("1.24.2", zipData, true)
	rs := newReleaseServer(t, []Release{release}, map[string][]byte{filename: zipData})
	rt := newTestRuntime(t, &fakeExecutor{lookErr: errors.New("go not found")}, rs.server.Client())
	p := rs.provider()
	customRoot := filepath.Join(t.TempDir(), "custom-go")
	target := filepath.Join(customRoot, "1.24.2")

	plan, err := p.PlanInstall(ctx, rt, domain.InstallRequest{Version: "go1.24.2", InstallRoot: customRoot})
	if err != nil {
		t.Fatalf("PlanInstall: %v", err)
	}
	if plan.Target == nil || plan.Target.Path != target {
		t.Fatalf("Target = %+v, want path %s", plan.Target, target)
	}
	if plan.Target.Managed {
		t.Errorf("Target.Managed = true, want false for custom root")
	}
	if plan.RegisterScanDir != customRoot {
		t.Errorf("RegisterScanDir = %q, want %q", plan.RegisterScanDir, customRoot)
	}
	if !strings.Contains(strings.Join(plan.Warnings, "\n"), customRoot) {
		t.Errorf("Warnings missing custom root note: %v", plan.Warnings)
	}
	if _, err := os.Stat(customRoot); !os.IsNotExist(err) {
		t.Fatalf("planning must not create custom root: %v", err)
	}
	if _, err := plan.Apply(ctx, &recordingReporter{}); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if got := string(readAllFile(t, filepath.Join(target, "bin", "go.exe"))); got != "fake-go-1.24.2" {
		t.Errorf("installed go.exe = %q", got)
	}
	if _, err := os.Stat(managedRoot(rt)); !os.IsNotExist(err) {
		t.Errorf("managed root should not be created for custom install: %v", err)
	}
}

func TestPlanInstallCustomRootRejectsProtectedDir(t *testing.T) {
	rs := newReleaseServer(t, nil, nil)
	rt := newTestRuntime(t, &fakeExecutor{lookErr: errors.New("go not found")}, rs.server.Client())
	p := rs.provider()
	if _, err := p.PlanInstall(context.Background(), rt, domain.InstallRequest{Version: "go1.24.2", InstallRoot: rt.Paths.DataDir}); err == nil || !strings.Contains(err.Error(), "不能是 Lambda") {
		t.Fatalf("expected protected dir error, got %v", err)
	}
}

func TestPlanInstallLatestInvalidAndPlatform(t *testing.T) {
	ctx := context.Background()
	zipData := makeGoZip(t, "1.24.2")
	releases := []Release{
		testWindowsRelease("1.25rc1", zipData, false),
		testWindowsRelease("1.24.2", zipData, true),
		testWindowsRelease("1.23.5", zipData, true),
	}
	rs := newReleaseServer(t, releases, map[string][]byte{"go1.24.2.windows-amd64.zip": zipData})
	rt := newTestRuntime(t, &fakeExecutor{lookErr: errors.New("no go")}, rs.server.Client())
	p := rs.provider()

	before := rs.ReleaseHits()
	if _, err := p.PlanInstall(ctx, rt, domain.InstallRequest{Version: "../1.24.2"}); err == nil || !strings.Contains(err.Error(), "无效") {
		t.Fatalf("invalid version error = %v", err)
	}
	if rs.ReleaseHits() != before {
		t.Fatal("invalid version should fail before contacting go.dev")
	}

	for _, input := range []string{"", "latest"} {
		plan, err := p.PlanInstall(ctx, rt, domain.InstallRequest{Version: input})
		if err != nil {
			t.Fatalf("PlanInstall(%q): %v", input, err)
		}
		if plan.Target == nil || plan.Target.Version != "1.24.2" {
			t.Fatalf("PlanInstall(%q) target = %+v, want latest stable 1.24.2", input, plan.Target)
		}
		if plan.ActivateAfter {
			t.Errorf("PlanInstall(%q) ActivateAfter = true, want false", input)
		}
	}

	if _, err := p.PlanInstall(ctx, rt, domain.InstallRequest{Version: "1.99.9"}); err == nil || !strings.Contains(err.Error(), "未找到") {
		t.Fatalf("missing version error = %v", err)
	}

	rt.GOARCH = "riscv64"
	if _, err := p.PlanInstall(ctx, rt, domain.InstallRequest{Version: "1.24.2"}); err == nil || !strings.Contains(err.Error(), "没有适用于") {
		t.Fatalf("unsupported platform error = %v", err)
	}
}

func TestPlanInstallFailureCleanup(t *testing.T) {
	ctx := context.Background()
	target := func(rt *core.Runtime) string { return filepath.Join(managedRoot(rt), "1.24.2") }

	t.Run("checksum mismatch", func(t *testing.T) {
		zipData := makeGoZip(t, "1.24.2")
		release := testWindowsRelease("1.24.2", zipData, true)
		release.Files[2].SHA256 = strings.Repeat("a", 64)
		rs := newReleaseServer(t, []Release{release}, map[string][]byte{"go1.24.2.windows-amd64.zip": zipData})
		rt := newTestRuntime(t, &fakeExecutor{lookErr: errors.New("no go")}, rs.server.Client())
		plan, err := rs.provider().PlanInstall(ctx, rt, domain.InstallRequest{Version: "1.24.2"})
		if err != nil {
			t.Fatalf("PlanInstall: %v", err)
		}
		rep := &recordingReporter{}
		if _, err := plan.Apply(ctx, rep); err == nil || !strings.Contains(err.Error(), "SHA-256") {
			t.Fatalf("Apply error = %v, want SHA-256 failure", err)
		}
		if _, err := os.Stat(target(rt)); !os.IsNotExist(err) {
			t.Errorf("target should not exist after failure: %v", err)
		}
		if entries := managedEntries(t, rt); len(entries) != 0 {
			t.Errorf("staging left behind: %v", entries)
		}
		if entries := downloadEntries(t, rt); len(entries) != 0 {
			t.Errorf("download temp/archive left behind: %v", entries)
		}
		for _, pct := range rep.progress {
			if pct == 100 {
				t.Error("progress reached 100 despite failure")
			}
		}
	})

	t.Run("size mismatch", func(t *testing.T) {
		zipData := makeGoZip(t, "1.24.2")
		release := testWindowsRelease("1.24.2", zipData, true)
		release.Files[2].Size = int64(len(zipData)) + 100
		rs := newReleaseServer(t, []Release{release}, map[string][]byte{"go1.24.2.windows-amd64.zip": zipData})
		rt := newTestRuntime(t, &fakeExecutor{lookErr: errors.New("no go")}, rs.server.Client())
		plan, err := rs.provider().PlanInstall(ctx, rt, domain.InstallRequest{Version: "1.24.2"})
		if err != nil {
			t.Fatalf("PlanInstall: %v", err)
		}
		if _, err := plan.Apply(ctx, &recordingReporter{}); err == nil || !strings.Contains(err.Error(), "大小") {
			t.Fatalf("Apply error = %v, want size failure", err)
		}
		if _, err := os.Stat(target(rt)); !os.IsNotExist(err) {
			t.Errorf("target should not exist after failure")
		}
		if entries := managedEntries(t, rt); len(entries) != 0 {
			t.Errorf("staging left behind: %v", entries)
		}
		if entries := downloadEntries(t, rt); len(entries) != 0 {
			t.Errorf("download temp left behind: %v", entries)
		}
	})

	t.Run("invalid archive cleans staging", func(t *testing.T) {
		bad := []byte("this is definitely not a zip archive")
		filename := "go1.24.2.windows-amd64.zip"
		release := testWindowsRelease("1.24.2", bad, true)
		rs := newReleaseServer(t, []Release{release}, map[string][]byte{filename: bad})
		rt := newTestRuntime(t, &fakeExecutor{lookErr: errors.New("no go")}, rs.server.Client())
		plan, err := rs.provider().PlanInstall(ctx, rt, domain.InstallRequest{Version: "1.24.2"})
		if err != nil {
			t.Fatalf("PlanInstall: %v", err)
		}
		if _, err := plan.Apply(ctx, &recordingReporter{}); err == nil || !strings.Contains(err.Error(), "解压") {
			t.Fatalf("Apply error = %v, want extraction failure", err)
		}
		if _, err := os.Stat(target(rt)); !os.IsNotExist(err) {
			t.Errorf("target should not exist after extraction failure")
		}
		if entries := managedEntries(t, rt); len(entries) != 0 {
			t.Errorf("staging left behind: %v", entries)
		}
		entries := downloadEntries(t, rt)
		if len(entries) != 1 || entries[0] != filename {
			t.Errorf("download entries = %v, want cached archive only", entries)
		}
	})

	t.Run("target appears after planning", func(t *testing.T) {
		zipData := makeGoZip(t, "1.24.2")
		filename := "go1.24.2.windows-amd64.zip"
		release := testWindowsRelease("1.24.2", zipData, true)
		rs := newReleaseServer(t, []Release{release}, map[string][]byte{filename: zipData})
		rt := newTestRuntime(t, &fakeExecutor{lookErr: errors.New("no go")}, rs.server.Client())
		plan, err := rs.provider().PlanInstall(ctx, rt, domain.InstallRequest{Version: "1.24.2"})
		if err != nil {
			t.Fatalf("PlanInstall: %v", err)
		}
		marker := filepath.Join(target(rt), "keep.txt")
		writeTestFile(t, marker, "precious")
		if _, err := plan.Apply(ctx, &recordingReporter{}); err == nil || !strings.Contains(err.Error(), "已存在") {
			t.Fatalf("Apply error = %v, want 已存在", err)
		}
		if got := string(readAllFile(t, marker)); got != "precious" {
			t.Fatalf("existing target was modified: %q", got)
		}
		if rs.ArchiveHits() != 0 {
			t.Errorf("archive downloaded despite existing target: hits=%d", rs.ArchiveHits())
		}
		if entries := managedEntries(t, rt); len(entries) != 1 || entries[0] != "1.24.2" {
			t.Errorf("managed entries = %v, want existing target only", entries)
		}
	})

	t.Run("canceled context", func(t *testing.T) {
		zipData := makeGoZip(t, "1.24.2")
		filename := "go1.24.2.windows-amd64.zip"
		release := testWindowsRelease("1.24.2", zipData, true)
		rs := newReleaseServer(t, []Release{release}, map[string][]byte{filename: zipData})
		rt := newTestRuntime(t, &fakeExecutor{lookErr: errors.New("no go")}, rs.server.Client())
		plan, err := rs.provider().PlanInstall(ctx, rt, domain.InstallRequest{Version: "1.24.2"})
		if err != nil {
			t.Fatalf("PlanInstall: %v", err)
		}
		canceled, cancel := context.WithCancel(ctx)
		cancel()
		if _, err := plan.Apply(canceled, &recordingReporter{}); !errors.Is(err, context.Canceled) {
			t.Fatalf("Apply canceled error = %v, want context.Canceled", err)
		}
		if _, err := os.Stat(target(rt)); !os.IsNotExist(err) {
			t.Errorf("target should not exist when canceled")
		}
		if rs.ArchiveHits() != 0 {
			t.Errorf("archive downloaded despite canceled context")
		}
	})
}

func TestPlanUpgrade(t *testing.T) {
	ctx := context.Background()
	zipNew := makeGoZip(t, "1.24.2")
	zipOld := makeGoZip(t, "1.23.5")
	releases := []Release{
		testWindowsRelease("1.24.2", zipNew, true),
		testWindowsRelease("1.23.5", zipOld, true),
	}
	rs := newReleaseServer(t, releases, map[string][]byte{"go1.24.2.windows-amd64.zip": zipNew})
	rt := newTestRuntime(t, &fakeExecutor{lookErr: errors.New("no go")}, rs.server.Client())
	p := rs.provider()

	oldRoot := filepath.Join(managedRoot(rt), "1.23.5")
	oldExe := filepath.Join(oldRoot, "bin", "go.exe")
	writeTestFile(t, oldExe, "old-go")
	writeTestFile(t, filepath.Join(oldRoot, "VERSION"), "go1.23.5\n")
	oldMarker := filepath.Join(oldRoot, "keep.txt")
	writeTestFile(t, oldMarker, "old-version-marker")

	newRoot := filepath.Join(managedRoot(rt), "1.24.2")
	newExe := filepath.Join(newRoot, "bin", "go.exe")

	activeInst := domain.Installation{
		Provider:   "go",
		Version:    "go1.23.5",
		Path:       oldRoot,
		Executable: oldExe,
		Source:     "managed",
		Managed:    true,
		Active:     true,
	}
	activePlan, err := p.PlanUpgrade(ctx, rt, activeInst)
	if err != nil {
		t.Fatalf("PlanUpgrade active: %v", err)
	}
	if activePlan.Operation != "upgrade" {
		t.Errorf("Operation = %q, want upgrade", activePlan.Operation)
	}
	if activePlan.Provider != "go" {
		t.Errorf("Provider = %q", activePlan.Provider)
	}
	if !containsHan(activePlan.Title) || !strings.Contains(activePlan.Title, "1.24.2") {
		t.Errorf("Title = %q", activePlan.Title)
	}
	if !containsHan(activePlan.Summary) {
		t.Errorf("Summary = %q", activePlan.Summary)
	}
	if activePlan.Steps == nil || len(activePlan.Steps) == 0 {
		t.Error("Steps must be non-empty")
	}
	if len(activePlan.Warnings) == 0 || !containsHan(activePlan.Warnings[0]) || !strings.Contains(activePlan.Warnings[0], "保留") {
		t.Errorf("Warnings = %v, want old version retention warning", activePlan.Warnings)
	}
	if !activePlan.ActivateAfter {
		t.Error("ActivateAfter = false for active installation")
	}
	if activePlan.Destructive {
		t.Error("upgrade should not be destructive")
	}
	target := activePlan.Target
	if target == nil {
		t.Fatal("upgrade Target is nil")
	}
	if target.Version != "1.24.2" || target.RawVersion != "go1.24.2" || target.Path != newRoot || target.Executable != newExe {
		t.Errorf("upgrade Target = %+v", target)
	}
	if target.Source != "managed" || !target.Managed || target.Active || target.Selected {
		t.Errorf("upgrade Target flags = %+v", target)
	}
	if target.Activation == nil || target.Activation.Env["GOROOT"] != newRoot {
		t.Errorf("upgrade Target activation = %+v", target.Activation)
	}
	if _, err := os.Stat(newRoot); !os.IsNotExist(err) {
		t.Fatalf("upgrade planning created target")
	}

	selectedInst := activeInst
	selectedInst.Active = false
	selectedInst.Selected = true
	selectedPlan, err := p.PlanUpgrade(ctx, rt, selectedInst)
	if err != nil {
		t.Fatalf("PlanUpgrade selected: %v", err)
	}
	if !selectedPlan.ActivateAfter {
		t.Error("ActivateAfter = false for selected installation")
	}

	// Applying the upgrade keeps the old version intact.
	rep := &recordingReporter{}
	result, err := activePlan.Apply(ctx, rep)
	if err != nil {
		t.Fatalf("Apply upgrade: %v", err)
	}
	if len(result.ChangedPaths) != 1 || result.ChangedPaths[0] != newRoot {
		t.Errorf("ChangedPaths = %v, want [%s]", result.ChangedPaths, newRoot)
	}
	if got := string(readAllFile(t, filepath.Join(newRoot, "bin", "go.exe"))); got != "fake-go-1.24.2" {
		t.Errorf("new go.exe = %q", got)
	}
	if got := string(readAllFile(t, oldMarker)); got != "old-version-marker" {
		t.Errorf("old version marker = %q, want untouched", got)
	}
	if entries := managedEntries(t, rt); len(entries) != 2 {
		t.Errorf("managed entries = %v, want old and new versions", entries)
	}

	// Already latest is refused with the exact expected error.
	for _, version := range []string{"go1.24.2", "1.24.2", " GO1.24.2 "} {
		upToDate := activeInst
		upToDate.Version = version
		plan, err := p.PlanUpgrade(ctx, rt, upToDate)
		if plan != nil || err == nil {
			t.Fatalf("PlanUpgrade(%q) = (%v, %v), want error", version, plan, err)
		}
		if !errors.Is(err, ErrAlreadyLatest) {
			t.Errorf("PlanUpgrade(%q) error = %v, want ErrAlreadyLatest", version, err)
		}
		if err.Error() != "已是最新版本" {
			t.Errorf("error text = %q, want 已是最新版本", err.Error())
		}
	}
}

func TestPlanUninstallManualNonManaged(t *testing.T) {
	ctx := context.Background()
	rt := newTestRuntime(t, &fakeExecutor{lookErr: errors.New("no go")}, nil)
	p := &Provider{}
	external := filepath.Join(t.TempDir(), "external-go")
	writeTestFile(t, filepath.Join(external, "bin", "go.exe"), "external-go")
	inst := domain.Installation{
		Provider: "go",
		Name:     "Go 1.24.2",
		Version:  "go1.24.2",
		Path:     external,
		Managed:  false,
		Active:   true,
	}
	plan, err := p.PlanUninstall(ctx, rt, inst)
	if err != nil {
		t.Fatalf("PlanUninstall: %v", err)
	}
	if !plan.Manual || !plan.Destructive || plan.Operation != "uninstall" || plan.Provider != "go" {
		t.Errorf("manual plan metadata = %+v", plan.Plan)
	}
	if len(plan.Commands) != 1 || !strings.Contains(plan.Commands[0], external) {
		t.Errorf("Commands = %v", plan.Commands)
	}
	if !strings.Contains(strings.Join(plan.Warnings, "\n"), "激活") {
		t.Errorf("Warnings missing active note: %v", plan.Warnings)
	}
	if _, err := plan.Apply(ctx, &recordingReporter{}); err == nil || !strings.Contains(err.Error(), "手动执行命令") {
		t.Errorf("Apply error = %v, want ErrManualAction", err)
	}
	if _, err := os.Stat(external); err != nil {
		t.Errorf("manual plan must not delete external dir: %v", err)
	}
}

func TestPlanUninstallSafety(t *testing.T) {
	ctx := context.Background()
	rt := newTestRuntime(t, &fakeExecutor{lookErr: errors.New("no go")}, nil)
	p := &Provider{}

	validRoot := filepath.Join(managedRoot(rt), "1.23.5")
	writeTestFile(t, filepath.Join(validRoot, "bin", "go.exe"), "go1235")
	writeTestFile(t, filepath.Join(validRoot, "VERSION"), "go1.23.5\n")
	otherRoot := filepath.Join(managedRoot(rt), "1.24.2")
	otherMarker := filepath.Join(otherRoot, "marker.txt")
	writeTestFile(t, otherMarker, "other")

	inst := domain.Installation{
		Provider: "go",
		Version:  "1.23.5",
		Path:     validRoot,
		Managed:  true,
	}
	plan, err := p.PlanUninstall(ctx, rt, inst)
	if err != nil {
		t.Fatalf("PlanUninstall: %v", err)
	}
	if plan.Operation != "uninstall" {
		t.Errorf("Operation = %q, want uninstall", plan.Operation)
	}
	if !plan.Destructive {
		t.Error("Destructive = false, want true")
	}
	if plan.Provider != "go" {
		t.Errorf("Provider = %q", plan.Provider)
	}
	if !containsHan(plan.Title) || !strings.Contains(plan.Title, "1.23.5") {
		t.Errorf("Title = %q", plan.Title)
	}
	if !containsHan(plan.Summary) {
		t.Errorf("Summary = %q", plan.Summary)
	}
	if plan.Steps == nil || len(plan.Steps) == 0 {
		t.Error("Steps must be non-empty")
	}
	if len(plan.Warnings) == 0 || !containsHan(plan.Warnings[0]) {
		t.Errorf("Warnings = %v", plan.Warnings)
	}
	if plan.Target != nil {
		t.Errorf("uninstall Target = %+v, want nil", plan.Target)
	}
	if plan.ActivateAfter {
		t.Error("uninstall ActivateAfter = true")
	}
	if !plan.CreatedAt.Equal(rt.NowTime()) {
		t.Errorf("CreatedAt = %v", plan.CreatedAt)
	}

	rep := &recordingReporter{}
	result, err := plan.Apply(ctx, rep)
	if err != nil {
		t.Fatalf("Apply uninstall: %v", err)
	}
	if !containsHan(result.Message) || !strings.Contains(result.Message, "已卸载") {
		t.Errorf("result.Message = %q", result.Message)
	}
	if len(result.ChangedPaths) != 1 || result.ChangedPaths[0] != validRoot {
		t.Errorf("ChangedPaths = %v", result.ChangedPaths)
	}
	if _, err := os.Lstat(validRoot); !os.IsNotExist(err) {
		t.Errorf("validRoot still exists: %v", err)
	}
	if got := string(readAllFile(t, otherMarker)); got != "other" {
		t.Errorf("sibling version modified: %q", got)
	}
	if entries := managedEntries(t, rt); len(entries) != 1 || entries[0] != "1.24.2" {
		t.Errorf("managed entries = %v, want [1.24.2]", entries)
	}
	if len(rep.progress) == 0 || rep.progress[len(rep.progress)-1] != 100 {
		t.Errorf("progress = %v, want final 100", rep.progress)
	}

	// Applying again is idempotent.
	if _, err := plan.Apply(ctx, &recordingReporter{}); err != nil {
		t.Fatalf("second Apply (already gone): %v", err)
	}

	activeRoot := filepath.Join(managedRoot(rt), "1.23.6")
	writeTestFile(t, filepath.Join(activeRoot, "bin", "go.exe"), "go1236")
	outsideRoot := filepath.Join(tempDir(t), "outside-go")
	writeTestFile(t, filepath.Join(outsideRoot, "bin", "go.exe"), "outside")
	nestedRoot := filepath.Join(otherRoot, "sub")
	writeTestFile(t, filepath.Join(nestedRoot, "file.txt"), "nested")
	escapeRoot := filepath.Join(filepath.Dir(managedRoot(rt)), "escape-go")
	writeTestFile(t, filepath.Join(escapeRoot, "file.txt"), "escape")

	refusals := []struct {
		name     string
		inst     domain.Installation
		wantText []string
	}{
		{
			name:     "active installation",
			inst:     domain.Installation{Provider: "go", Version: "1.23.6", Path: activeRoot, Managed: true, Active: true},
			wantText: []string{"激活", "切换"},
		},
		{
			name:     "not managed",
			inst:     domain.Installation{Provider: "go", Version: "1.23.6", Path: activeRoot, Managed: false},
			wantText: []string{"托管"},
		},
		{
			name:     "outside managed dir",
			inst:     domain.Installation{Provider: "go", Version: "1.0.0", Path: outsideRoot, Managed: true},
			wantText: []string{"不在"},
		},
		{
			name:     "provider root",
			inst:     domain.Installation{Provider: "go", Path: managedRoot(rt), Managed: true},
			wantText: []string{"根目录"},
		},
		{
			name:     "managed dir root",
			inst:     domain.Installation{Provider: "go", Path: rt.Paths.ManagedDir, Managed: true},
			wantText: []string{"根目录"},
		},
		{
			name:     "nested subdirectory",
			inst:     domain.Installation{Provider: "go", Version: "1.24.2", Path: nestedRoot, Managed: true},
			wantText: []string{"版本目录"},
		},
		{
			name:     "relative path",
			inst:     domain.Installation{Provider: "go", Version: "1.0.0", Path: "relative/go", Managed: true},
			wantText: []string{"绝对路径"},
		},
		{
			name:     "empty path",
			inst:     domain.Installation{Provider: "go", Version: "1.0.0", Managed: true},
			wantText: []string{"路径为空"},
		},
		{
			name:     "path traversal escape",
			inst:     domain.Installation{Provider: "go", Version: "1.0.0", Path: filepath.Join(managedRoot(rt), "..", "escape-go"), Managed: true},
			wantText: []string{"不在"},
		},
	}
	for _, tc := range refusals {
		t.Run(tc.name, func(t *testing.T) {
			plan, err := p.PlanUninstall(ctx, rt, tc.inst)
			if err == nil || plan != nil {
				t.Fatalf("PlanUninstall = (%v, %v), want error", plan, err)
			}
			for _, text := range tc.wantText {
				if !strings.Contains(err.Error(), text) {
					t.Errorf("error = %q, want it to contain %q", err.Error(), text)
				}
			}
		})
	}

	// Nothing protected was removed by refused plans.
	for _, keeper := range []string{activeRoot, outsideRoot, nestedRoot, escapeRoot, otherMarker} {
		if _, err := os.Stat(keeper); err != nil {
			t.Errorf("protected path %s removed: %v", keeper, err)
		}
	}

	// Apply re-validates: a plan whose installation is not managed is never built,
	// and a directory outside the provider root cannot be removed even by a forged plan.
	if _, err := p.PlanUninstall(ctx, rt, domain.Installation{Path: outsideRoot, Managed: true}); err == nil {
		t.Fatal("forged outside uninstall plan unexpectedly succeeded")
	}
	if _, err := p.PlanUninstall(ctx, rt, domain.Installation{Path: validRoot, Managed: false}); err == nil {
		t.Fatal("non-managed uninstall plan unexpectedly succeeded")
	}
}
