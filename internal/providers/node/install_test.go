package node

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
	"github.com/jeanhua/lambda/internal/planner"
)

func TestPlanInstallWindowsZip(t *testing.T) {
	rt, _ := newTestRuntime(t, &fakeExecutor{})
	rt.GOOS = "windows"
	rt.GOARCH = "amd64"
	version := "24.16.0"
	filename := "node-v24.16.0-win-x64.zip"
	archive := makeZipBytes(t, map[string]string{
		"node-v24.16.0-win-x64/node.exe":  "fake-node-binary",
		"node-v24.16.0-win-x64/npm.cmd":   "fake-npm",
		"node-v24.16.0-win-x64/README.md": "readme",
	})
	sum := sha256Hex(archive)
	index := `[{"version":"v24.16.0","date":"2025-05-20","lts":"Krypton","npm":"11.3.0"}]`

	var shasumsRequests, archiveRequests int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/dist/index.json":
			_, _ = w.Write([]byte(index))
		case "/dist/v24.16.0/SHASUMS256.txt":
			shasumsRequests++
			_, _ = fmt.Fprintf(w, "%s  %s\n%s  node-v24.16.0-win-arm64.zip\n", sum, filename, strings.Repeat("0", 64))
		case "/dist/v24.16.0/" + filename:
			archiveRequests++
			_, _ = w.Write(archive)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	rt.HTTP = srv.Client()
	p := newWithBase(srv.URL + "/dist/")

	plan, err := p.PlanInstall(context.Background(), rt, domain.InstallRequest{
		Provider: "node",
		Version:  "lts",
		Activate: true,
	})
	if err != nil {
		t.Fatalf("PlanInstall: %v", err)
	}
	targetDir := filepath.Join(rt.Paths.ManagedDir, "node", version)
	exePath := nodeExecutable(targetDir, rt.GOOS)

	if plan.Provider != providerID {
		t.Errorf("Provider = %q", plan.Provider)
	}
	if plan.Operation != "install" {
		t.Errorf("Operation = %q", plan.Operation)
	}
	if !strings.Contains(plan.Title, "24.16.0") {
		t.Errorf("Title = %q, want version in Chinese title", plan.Title)
	}
	if !strings.Contains(plan.Summary, "24.16.0") {
		t.Errorf("Summary = %q", plan.Summary)
	}
	if plan.Steps == nil || len(plan.Steps) == 0 {
		t.Fatal("Steps must be non-nil and non-empty")
	}
	if plan.Warnings == nil {
		t.Error("Warnings should be a non-nil slice")
	}
	if !plan.ActivateAfter {
		t.Error("ActivateAfter should mirror request Activate")
	}
	if plan.Target == nil {
		t.Fatal("Target is nil")
	}
	if plan.Target.ID != core.InstallationID(providerID, core.CanonicalPath(targetDir)) {
		t.Errorf("Target.ID = %q", plan.Target.ID)
	}
	if plan.Target.Version != version || plan.Target.Path != targetDir || plan.Target.Executable != exePath {
		t.Errorf("unexpected Target: %+v", plan.Target)
	}
	if plan.Target.Source != "managed" || !plan.Target.Managed || plan.Target.Active {
		t.Errorf("unexpected Target flags: source=%q managed=%v active=%v", plan.Target.Source, plan.Target.Managed, plan.Target.Active)
	}
	if plan.Target.Activation == nil || len(plan.Target.Activation.PathDirs) != 1 || plan.Target.Activation.PathDirs[0] != targetDir {
		t.Errorf("unexpected Target Activation: %+v", plan.Target.Activation)
	}
	if shasumsRequests != 1 {
		t.Errorf("SHASUMS requests during planning = %d, want 1", shasumsRequests)
	}
	if archiveRequests != 0 {
		t.Errorf("archive downloaded during planning = %d, want 0", archiveRequests)
	}
	if _, err := os.Stat(targetDir); !os.IsNotExist(err) {
		t.Fatalf("planning must be read-only; target dir exists: %v", err)
	}

	var progresses []int
	rep := planner.FuncReporter{
		OnProgress: func(percent int, message string) {
			if percent >= 0 {
				progresses = append(progresses, percent)
			}
		},
	}
	result, err := plan.Apply(context.Background(), rep)
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if len(progresses) == 0 || progresses[len(progresses)-1] != 100 {
		t.Errorf("progress did not finish at 100: %v", progresses)
	}
	if result.Message == "" || len(result.ChangedPaths) != 1 || result.ChangedPaths[0] != targetDir {
		t.Errorf("unexpected result: %+v", result)
	}
	if result.Outputs["version"] != version {
		t.Errorf("result version = %q", result.Outputs["version"])
	} else {
		// contents below
	}
	if data, err := os.ReadFile(exePath); err != nil || string(data) != "fake-node-binary" {
		t.Errorf("installed node.exe = (%q, %v)", string(data), err)
	}
	if _, err := os.Stat(npmExecutable(targetDir, rt.GOOS)); err != nil {
		t.Errorf("installed npm.cmd missing: %v", err)
	}
	if _, err := os.Stat(filepath.Join(targetDir, "README.md")); err != nil {
		t.Errorf("README.md missing after strip extraction: %v", err)
	}
	if _, err := os.Stat(filepath.Join(targetDir, "node-v24.16.0-win-x64")); !os.IsNotExist(err) {
		t.Error("archive top-level directory was not stripped")
	}
	cached := filepath.Join(rt.Paths.DownloadsDir, "node", filename)
	if data, err := os.ReadFile(cached); err != nil || string(data) != string(archive) {
		t.Errorf("archive cache missing or different: err=%v", err)
	}
	entries, err := os.ReadDir(filepath.Join(rt.Paths.ManagedDir, "node"))
	if err != nil {
		t.Fatalf("read managed root: %v", err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".staging") {
			t.Errorf("staging directory was not cleaned up: %s", entry.Name())
		}
	}

	// Refuse to plan an already installed version.
	if _, err := p.PlanInstall(context.Background(), rt, domain.InstallRequest{Provider: "node", Version: version}); err == nil {
		t.Fatal("expected PlanInstall to refuse an existing version directory")
	} else if !strings.Contains(err.Error(), "已安装") {
		t.Errorf("unexpected existing-version error: %v", err)
	}
}

func TestPlanInstallCustomRoot(t *testing.T) {
	rt, _ := newTestRuntime(t, &fakeExecutor{})
	rt.GOOS = "windows"
	rt.GOARCH = "amd64"
	version := "24.16.0"
	filename := "node-v24.16.0-win-x64.zip"
	archive := makeZipBytes(t, map[string]string{
		"node-v24.16.0-win-x64/node.exe": "fake-node-binary",
		"node-v24.16.0-win-x64/npm.cmd":  "fake-npm",
	})
	sum := sha256Hex(archive)
	index := `[{"version":"v24.16.0","date":"2025-05-20","lts":"Krypton","npm":"11.3.0"}]`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/dist/index.json":
			_, _ = w.Write([]byte(index))
		case "/dist/v24.16.0/SHASUMS256.txt":
			_, _ = fmt.Fprintf(w, "%s  %s\n", sum, filename)
		case "/dist/v24.16.0/" + filename:
			_, _ = w.Write(archive)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	rt.HTTP = srv.Client()
	p := newWithBase(srv.URL + "/dist/")
	customRoot := filepath.Join(t.TempDir(), "custom-node")
	targetDir := filepath.Join(customRoot, version)

	plan, err := p.PlanInstall(context.Background(), rt, domain.InstallRequest{Provider: "node", Version: "lts", InstallRoot: customRoot})
	if err != nil {
		t.Fatalf("PlanInstall: %v", err)
	}
	if plan.Target == nil || plan.Target.Path != targetDir || plan.Target.Managed {
		t.Fatalf("Target = %+v", plan.Target)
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
	if _, err := plan.Apply(context.Background(), planner.NopReporter{}); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if data, err := os.ReadFile(nodeExecutable(targetDir, rt.GOOS)); err != nil || string(data) != "fake-node-binary" {
		t.Errorf("installed node.exe = (%q, %v)", string(data), err)
	}
	if _, err := os.Stat(filepath.Join(rt.Paths.ManagedDir, "node")); !os.IsNotExist(err) {
		t.Errorf("managed root should not be created for custom install: %v", err)
	}
}

func TestPlanInstallLinuxTarGz(t *testing.T) {
	rt, _ := newTestRuntime(t, &fakeExecutor{})
	rt.GOOS = "linux"
	rt.GOARCH = "arm64"
	version := "22.14.0"
	filename := "node-v22.14.0-linux-arm64.tar.gz"
	archive := makeTarGzBytes(t, map[string]string{
		"node-v22.14.0-linux-arm64/bin/node": "fake-linux-node",
		"node-v22.14.0-linux-arm64/bin/npm":  "fake-linux-npm",
	})
	sum := sha256Hex(archive)
	index := `[{"version":"v22.14.0","date":"2025-02-11","lts":"Jod"}]`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/dist/index.json":
			_, _ = w.Write([]byte(index))
		case "/dist/v22.14.0/SHASUMS256.txt":
			_, _ = fmt.Fprintf(w, "%s  %s\n", sum, filename)
		case "/dist/v22.14.0/" + filename:
			_, _ = w.Write(archive)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	rt.HTTP = srv.Client()
	p := newWithBase(srv.URL + "/dist/")

	plan, err := p.PlanInstall(context.Background(), rt, domain.InstallRequest{Provider: "node", Version: "22"})
	if err != nil {
		t.Fatalf("PlanInstall: %v", err)
	}
	targetDir := filepath.Join(rt.Paths.ManagedDir, "node", version)
	binDir := filepath.Join(targetDir, "bin")
	if plan.Target == nil || plan.Target.Path != targetDir {
		t.Fatalf("target = %+v", plan.Target)
	}
	if plan.Target.Executable != filepath.Join(binDir, "node") {
		t.Errorf("Executable = %q", plan.Target.Executable)
	}
	if plan.Target.Activation == nil || len(plan.Target.Activation.PathDirs) != 1 || plan.Target.Activation.PathDirs[0] != binDir {
		t.Errorf("Activation = %+v", plan.Target.Activation)
	}
	if plan.ActivateAfter {
		t.Error("ActivateAfter should be false by default")
	}

	if _, err := plan.Apply(context.Background(), planner.NopReporter{}); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if data, err := os.ReadFile(filepath.Join(binDir, "node")); err != nil || string(data) != "fake-linux-node" {
		t.Errorf("installed bin/node = (%q, %v)", string(data), err)
	}
	if _, err := os.Stat(filepath.Join(binDir, "npm")); err != nil {
		t.Errorf("installed bin/npm missing: %v", err)
	}
	if _, err := os.Stat(filepath.Join(rt.Paths.DownloadsDir, "node", filename)); err != nil {
		t.Errorf("linux archive not cached: %v", err)
	}
}

func TestPlanInstallUnsupportedPlatform(t *testing.T) {
	rt, _ := newTestRuntime(t, &fakeExecutor{})
	p := newWithBase("http://127.0.0.1:1/dist/")

	rt.GOOS = "freebsd"
	rt.GOARCH = "amd64"
	if _, err := p.PlanInstall(context.Background(), rt, domain.InstallRequest{}); err == nil || !strings.Contains(err.Error(), "不支持的操作系统") {
		t.Errorf("unsupported GOOS error = %v", err)
	}

	rt.GOOS = "linux"
	rt.GOARCH = "riscv64"
	if _, err := p.PlanInstall(context.Background(), rt, domain.InstallRequest{}); err == nil || !strings.Contains(err.Error(), "不支持的处理器架构") {
		t.Errorf("unsupported GOARCH error = %v", err)
	}

	if _, err := p.PlanInstall(context.Background(), rt, domain.InstallRequest{Provider: "rust"}); err == nil {
		t.Error("expected error for mismatched provider")
	}
}

func TestPlanUpgrade(t *testing.T) {
	rt, _ := newTestRuntime(t, &fakeExecutor{})
	rt.GOOS = "windows"
	rt.GOARCH = "amd64"
	filename := "node-v25.2.0-win-x64.zip"
	archive := makeZipBytes(t, map[string]string{
		"node-v25.2.0-win-x64/node.exe": "new-node",
		"node-v25.2.0-win-x64/npm.cmd":  "new-npm",
	})
	sum := sha256Hex(archive)
	index := `[
		{"version":"v25.2.0","date":"2025-11-12","lts":false},
		{"version":"v24.16.0","date":"2025-05-20","lts":"Krypton"}
	]`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/dist/index.json":
			_, _ = w.Write([]byte(index))
		case "/dist/v25.2.0/SHASUMS256.txt":
			_, _ = fmt.Fprintf(w, "%s  %s\n", sum, filename)
		case "/dist/v25.2.0/" + filename:
			_, _ = w.Write(archive)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	rt.HTTP = srv.Client()
	p := newWithBase(srv.URL + "/dist/")

	oldDir := filepath.Join(rt.Paths.ManagedDir, "node", "24.16.0")
	oldExe, _ := createNodeRoot(t, oldDir, rt.GOOS, true)
	inst := domain.Installation{
		ID:         core.InstallationID(providerID, core.CanonicalPath(oldDir)),
		Provider:   providerID,
		Name:       nodeDisplayName,
		Version:    "24.16.0",
		Path:       oldDir,
		Executable: oldExe,
		Source:     "managed",
		Managed:    true,
	}

	// Neither active nor selected: do not activate the new version.
	inactivePlan, err := p.PlanUpgrade(context.Background(), rt, inst)
	if err != nil {
		t.Fatalf("PlanUpgrade (inactive): %v", err)
	}
	if inactivePlan.ActivateAfter {
		t.Error("inactive installation should not activate the upgrade target")
	}

	selected := inst
	selected.Selected = true
	plan, err := p.PlanUpgrade(context.Background(), rt, selected)
	if err != nil {
		t.Fatalf("PlanUpgrade (selected): %v", err)
	}
	if plan.Operation != "upgrade" {
		t.Errorf("Operation = %q", plan.Operation)
	}
	if !plan.ActivateAfter {
		t.Error("selected installation should activate the upgrade target")
	}
	if plan.Target == nil || plan.Target.Version != "25.2.0" {
		t.Fatalf("upgrade target = %+v", plan.Target)
	}
	if !strings.Contains(plan.Summary, "24.16.0") || !strings.Contains(plan.Summary, "25.2.0") {
		t.Errorf("Summary = %q", plan.Summary)
	}
	if len(plan.Warnings) == 0 {
		t.Error("expected a warning that the old version is kept")
	}

	if _, err := plan.Apply(context.Background(), planner.NopReporter{}); err != nil {
		t.Fatalf("Apply upgrade: %v", err)
	}
	newDir := filepath.Join(rt.Paths.ManagedDir, "node", "25.2.0")
	if _, err := os.Stat(filepath.Join(newDir, "node.exe")); err != nil {
		t.Errorf("new version not installed: %v", err)
	}
	if _, err := os.Stat(oldDir); err != nil {
		t.Errorf("old version should not be removed: %v", err)
	}

	// Already at the latest version.
	latest := inst
	latest.Version = "25.2.0"
	if _, err := p.PlanUpgrade(context.Background(), rt, latest); err == nil || !strings.Contains(err.Error(), "最新") {
		t.Errorf("already-latest error = %v", err)
	}
	latestWithV := inst
	latestWithV.Version = "v25.2.0"
	if _, err := p.PlanUpgrade(context.Background(), rt, latestWithV); err == nil {
		t.Error("expected already-latest error for version with leading v")
	}
}

func TestPlanUninstall(t *testing.T) {
	rt, _ := newTestRuntime(t, &fakeExecutor{})
	root := filepath.Join(rt.Paths.ManagedDir, "node")
	dir := filepath.Join(root, "24.16.0")
	exe, _ := createNodeRoot(t, dir, rt.GOOS, true)
	inst := domain.Installation{
		ID:         core.InstallationID(providerID, core.CanonicalPath(dir)),
		Provider:   providerID,
		Name:       nodeDisplayName,
		Version:    "24.16.0",
		Path:       dir,
		Executable: exe,
		Source:     "managed",
		Managed:    true,
	}
	p := &Provider{distBase: defaultDistBase}

	// Active installations must be refused.
	active := inst
	active.Active = true
	if _, err := p.PlanUninstall(context.Background(), rt, active); err == nil || !strings.Contains(err.Error(), "激活") {
		t.Errorf("active uninstall error = %v", err)
	}

	// Non-managed installations outside the managed root produce manual guidance.
	outerDir := filepath.Join(tempDir(t), "external-node")
	createNodeRoot(t, outerDir, rt.GOOS, true)
	nonManaged := inst
	nonManaged.Managed = false
	nonManaged.Path = outerDir
	manualPlan, err := p.PlanUninstall(context.Background(), rt, nonManaged)
	if err != nil {
		t.Fatalf("non-managed PlanUninstall: %v", err)
	}
	if !manualPlan.Manual || !manualPlan.Destructive || len(manualPlan.Commands) == 0 || !strings.Contains(manualPlan.Commands[0], outerDir) {
		t.Errorf("manual plan = %+v", manualPlan.Plan)
	}
	if _, err := manualPlan.Apply(context.Background(), planner.NopReporter{}); err == nil {
		t.Fatal("manual plan Apply should fail with ErrManualAction")
	}
	if _, err := os.Stat(outerDir); err != nil {
		t.Errorf("manual plan must not delete external dir: %v", err)
	}
	forgedManaged := nonManaged
	forgedManaged.Managed = true
	if _, err := p.PlanUninstall(context.Background(), rt, forgedManaged); err == nil {
		t.Error("path outside managed root should be refused even when Managed is set")
	}
	malformedNonManaged := inst
	malformedNonManaged.Managed = false
	if _, err := p.PlanUninstall(context.Background(), rt, malformedNonManaged); err == nil || !strings.Contains(err.Error(), "托管目录内") {
		t.Errorf("non-managed path inside managed root should be refused: %v", err)
	}

	// Nested paths and the root itself must be refused.
	nestedDir := filepath.Join(root, "sub", "24.16.0")
	createNodeRoot(t, nestedDir, rt.GOOS, false)
	nested := inst
	nested.Path = nestedDir
	nested.Executable = nodeExecutable(nestedDir, rt.GOOS)
	if _, err := p.PlanUninstall(context.Background(), rt, nested); err == nil {
		t.Error("nested path should be refused")
	}
	rootInst := inst
	rootInst.Path = root
	rootInst.Managed = true
	if _, err := p.PlanUninstall(context.Background(), rt, rootInst); err == nil {
		t.Error("managed node root itself should be refused")
	}

	// Selected installation gets a warning but is allowed.
	selected := inst
	selected.Selected = true
	selPlan, err := p.PlanUninstall(context.Background(), rt, selected)
	if err != nil {
		t.Fatalf("PlanUninstall (selected): %v", err)
	}
	if len(selPlan.Warnings) == 0 {
		t.Error("expected warning for selected installation")
	}

	plan, err := p.PlanUninstall(context.Background(), rt, inst)
	if err != nil {
		t.Fatalf("PlanUninstall: %v", err)
	}
	if !plan.Destructive {
		t.Error("uninstall plan must be destructive")
	}
	if plan.Operation != "uninstall" || plan.Provider != providerID {
		t.Errorf("plan metadata = %s/%s", plan.Provider, plan.Operation)
	}
	if plan.Steps == nil || len(plan.Steps) < 2 {
		t.Errorf("Steps = %+v", plan.Steps)
	}
	if _, err := os.Stat(dir); err != nil {
		t.Fatalf("planning must not delete anything: %v", err)
	}
	result, err := plan.Apply(context.Background(), planner.NopReporter{})
	if err != nil {
		t.Fatalf("Apply uninstall: %v", err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Errorf("target dir still exists after uninstall: %v", err)
	}
	if len(result.ChangedPaths) != 1 || result.ChangedPaths[0] != dir {
		t.Errorf("ChangedPaths = %v", result.ChangedPaths)
	}
}

func TestInstallApplyRefusesTargetCreatedAfterPlan(t *testing.T) {
	rt, _ := newTestRuntime(t, &fakeExecutor{})
	rt.GOOS = "windows"
	rt.GOARCH = "amd64"
	filename := "node-v24.16.0-win-x64.zip"
	archive := makeZipBytes(t, map[string]string{
		"node-v24.16.0-win-x64/node.exe": "fake-node",
	})
	sum := sha256Hex(archive)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/dist/index.json":
			_, _ = w.Write([]byte(`[{"version":"v24.16.0","date":"2025-05-20","lts":"Krypton"}]`))
		case "/dist/v24.16.0/SHASUMS256.txt":
			_, _ = fmt.Fprintf(w, "%s  %s\n", sum, filename)
		case "/dist/v24.16.0/" + filename:
			_, _ = w.Write(archive)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	rt.HTTP = srv.Client()
	p := newWithBase(srv.URL + "/dist/")

	plan, err := p.PlanInstall(context.Background(), rt, domain.InstallRequest{Provider: "node", Version: "24.16.0"})
	if err != nil {
		t.Fatalf("PlanInstall: %v", err)
	}
	targetDir := plan.Target.Path
	writeFile(t, filepath.Join(targetDir, "sentinel.txt"), "keep-me")
	if _, err := plan.Apply(context.Background(), planner.NopReporter{}); err == nil || !strings.Contains(err.Error(), "已存在") {
		t.Errorf("Apply error = %v", err)
	}
	if data, err := os.ReadFile(filepath.Join(targetDir, "sentinel.txt")); err != nil || string(data) != "keep-me" {
		t.Errorf("existing target was modified: (%q, %v)", string(data), err)
	}
}

func TestInstallRejectsChecksumMismatch(t *testing.T) {
	rt, _ := newTestRuntime(t, &fakeExecutor{})
	rt.GOOS = "windows"
	rt.GOARCH = "amd64"
	filename := "node-v24.16.0-win-x64.zip"
	archive := makeZipBytes(t, map[string]string{
		"node-v24.16.0-win-x64/node.exe": "fake-node",
	})
	wrongSum := strings.Repeat("a", 64)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/dist/index.json":
			_, _ = w.Write([]byte(`[{"version":"v24.16.0","date":"2025-05-20","lts":"Krypton"}]`))
		case "/dist/v24.16.0/SHASUMS256.txt":
			_, _ = fmt.Fprintf(w, "%s  %s\n", wrongSum, filename)
		case "/dist/v24.16.0/" + filename:
			_, _ = w.Write(archive)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	rt.HTTP = srv.Client()
	p := newWithBase(srv.URL + "/dist/")

	plan, err := p.PlanInstall(context.Background(), rt, domain.InstallRequest{Provider: "node", Version: "24.16.0"})
	if err != nil {
		t.Fatalf("PlanInstall: %v", err)
	}
	if _, err := plan.Apply(context.Background(), planner.NopReporter{}); err == nil || !strings.Contains(err.Error(), "SHA-256") {
		t.Errorf("Apply checksum error = %v", err)
	}
	targetDir := filepath.Join(rt.Paths.ManagedDir, "node", "24.16.0")
	if _, err := os.Stat(targetDir); !os.IsNotExist(err) {
		t.Errorf("target dir must not exist after checksum failure: %v", err)
	}
	entries, _ := os.ReadDir(filepath.Join(rt.Paths.ManagedDir, "node"))
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".staging") {
			t.Errorf("staging left behind: %s", entry.Name())
		}
	}
}

func TestInstallApplyCanceledContext(t *testing.T) {
	rt, _ := newTestRuntime(t, &fakeExecutor{})
	rt.GOOS = "windows"
	rt.GOARCH = "amd64"
	filename := "node-v24.16.0-win-x64.zip"
	archive := makeZipBytes(t, map[string]string{"node-v24.16.0-win-x64/node.exe": "x"})
	sum := sha256Hex(archive)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/dist/index.json":
			_, _ = w.Write([]byte(`[{"version":"v24.16.0","date":"2025-05-20","lts":"Krypton"}]`))
		case "/dist/v24.16.0/SHASUMS256.txt":
			_, _ = fmt.Fprintf(w, "%s  %s\n", sum, filename)
		default:
			_, _ = w.Write(archive)
		}
	}))
	defer srv.Close()
	rt.HTTP = srv.Client()
	p := newWithBase(srv.URL + "/dist/")
	plan, err := p.PlanInstall(context.Background(), rt, domain.InstallRequest{Provider: "node", Version: "24.16.0"})
	if err != nil {
		t.Fatalf("PlanInstall: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := plan.Apply(ctx, planner.NopReporter{}); err == nil {
		t.Fatal("expected canceled context error")
	}
	if _, err := os.Stat(plan.Target.Path); !os.IsNotExist(err) {
		t.Errorf("target dir must not exist after cancellation: %v", err)
	}
}
