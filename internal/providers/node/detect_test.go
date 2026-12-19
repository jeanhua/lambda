package node

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
)

func commandKey(command string, args ...string) string {
	return normCmdPath(command) + "|" + strings.Join(args, " ")
}

func TestDetectManagedAndPath(t *testing.T) {
	exec := &fakeExecutor{}
	rt, base := newTestRuntime(t, exec)
	fixed := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	rt.Now = func() time.Time { return fixed }
	goos := rt.GOOS

	managedDir := filepath.Join(rt.Paths.ManagedDir, "node", "24.16.0")
	managedExe, _ := createNodeRoot(t, managedDir, goos, true)

	extRoot := filepath.Join(base, "external", "nodejs")
	extExe, extNpm := createNodeRoot(t, extRoot, goos, true)
	prefix := filepath.Join(base, "npm-prefix")
	cacheDir := filepath.Join(base, "npm-cache")

	exec.lookPaths = map[string]string{"node": extExe}
	outputs := map[string]string{
		commandKey(managedExe, "--version"):          "v24.16.0\n",
		commandKey(extExe, "--version"):              "v22.14.0\n",
		commandKey(extNpm, "--version"):              "10.9.2\n",
		commandKey(extNpm, "prefix", "-g"):           prefix + "\n",
		commandKey(extNpm, "config", "get", "cache"): cacheDir + "\n",
	}
	exec.runFunc = func(ctx context.Context, req core.ExecRequest) (core.ExecResult, error) {
		if out, ok := outputs[commandKey(req.Command, req.Args...)]; ok {
			return core.ExecResult{Stdout: out}, nil
		}
		return core.ExecResult{ExitCode: 1}, fmt.Errorf("unexpected command %s %v", req.Command, req.Args)
	}

	p := &Provider{distBase: defaultDistBase}
	det, err := p.Detect(context.Background(), rt)
	if err != nil {
		t.Fatalf("Detect: %v", err)
	}
	if !det.Found {
		t.Fatal("Found = false")
	}
	if !det.ScannedAt.Equal(fixed) {
		t.Errorf("ScannedAt = %v, want injected clock", det.ScannedAt)
	}
	if len(det.Installations) != 2 {
		t.Fatalf("got %d installations: %+v", len(det.Installations), det.Installations)
	}

	var active, managed *domain.Installation
	for i := range det.Installations {
		inst := &det.Installations[i]
		if inst.Active {
			if active != nil {
				t.Errorf("multiple active installations: %+v and %+v", active, inst)
			}
			active = inst
		}
		if inst.Source == "managed" {
			managed = inst
		}
	}
	if active == nil {
		t.Fatal("no active installation")
	}
	if active.Path != extRoot || active.Version != "22.14.0" || active.Source != "path" || active.Managed {
		t.Errorf("unexpected active installation: %+v", active)
	}
	if det.ActiveID != active.ID {
		t.Errorf("ActiveID = %q, want %q", det.ActiveID, active.ID)
	}
	if active.Activation == nil || len(active.Activation.PathDirs) != 1 || active.Activation.PathDirs[0] != nodeBinDir(extRoot, goos) {
		t.Errorf("active activation = %+v", active.Activation)
	}
	if managed == nil {
		t.Fatal("managed installation not detected")
	}
	if managed.Path != managedDir || managed.Version != "24.16.0" || !managed.Managed || managed.Active {
		t.Errorf("unexpected managed installation: %+v", managed)
	}
	if managed.Executable != managedExe {
		t.Errorf("managed executable = %q, want %q", managed.Executable, managedExe)
	}
	if managed.Activation == nil || len(managed.Activation.PathDirs) != 1 || managed.Activation.PathDirs[0] != nodeBinDir(managedDir, goos) {
		t.Errorf("managed activation = %+v", managed.Activation)
	}

	if len(det.Tools) != 1 || det.Tools[0].ID != "npm" {
		t.Fatalf("Tools = %+v, want only npm", det.Tools)
	}
	if det.Tools[0].Path != extNpm || det.Tools[0].Version != "10.9.2" {
		t.Errorf("npm tool = %+v", det.Tools[0])
	}
	if det.Tools[0].Provider != providerID || det.Tools[0].Kind == "" {
		t.Errorf("npm tool metadata = %+v", det.Tools[0])
	}
	if det.Details["nodePath"] != extExe {
		t.Errorf("Details[nodePath] = %q, want %q", det.Details["nodePath"], extExe)
	}
	if det.Details["npmVersion"] != "10.9.2" {
		t.Errorf("Details[npmVersion] = %q", det.Details["npmVersion"])
	}
	if det.Details["npmPrefix"] != prefix {
		t.Errorf("Details[npmPrefix] = %q, want %q", det.Details["npmPrefix"], prefix)
	}
	if det.Details["npmCache"] != cacheDir {
		t.Errorf("Details[npmCache] = %q, want %q", det.Details["npmCache"], cacheDir)
	}
	if len(det.Issues) != 0 {
		t.Errorf("Issues = %v, want none", det.Issues)
	}

	// The npm probe environment must have the active node bin dir prepended.
	foundEnv := false
	for _, call := range exec.Calls() {
		if normCmdPath(call.Command) == normCmdPath(extNpm) && len(call.Args) == 1 && call.Args[0] == "--version" {
			foundEnv = true
			if call.Timeout <= 0 || call.Timeout > 10*time.Second {
				t.Errorf("npm --version timeout = %v", call.Timeout)
			}
			val, ok := envValue(call.Env, "PATH", goos)
			wantPrefix := nodeBinDir(extRoot, goos) + pathListSeparator(goos)
			if !ok || !strings.HasPrefix(val, wantPrefix) {
				t.Errorf("npm env PATH = %q (found=%v), want prefix %q", val, ok, wantPrefix)
			}
		}
	}
	if !foundEnv {
		t.Error("npm --version was not probed with an environment")
	}
}

func TestDetectManagedActiveDedup(t *testing.T) {
	exec := &fakeExecutor{}
	rt, _ := newTestRuntime(t, exec)
	goos := rt.GOOS
	managedDir := filepath.Join(rt.Paths.ManagedDir, "node", "24.16.0")
	managedExe, managedNpm := createNodeRoot(t, managedDir, goos, true)
	prefix := filepath.Join(rt.Paths.Home, ".npm-global")

	exec.lookPaths = map[string]string{"node": managedExe}
	outputs := map[string]string{
		commandKey(managedExe, "--version"):    "v24.16.0\n",
		commandKey(managedNpm, "--version"):    "11.3.0\n",
		commandKey(managedNpm, "prefix", "-g"): prefix + "\n",
	}
	exec.runFunc = func(ctx context.Context, req core.ExecRequest) (core.ExecResult, error) {
		if out, ok := outputs[commandKey(req.Command, req.Args...)]; ok {
			return core.ExecResult{Stdout: out}, nil
		}
		return core.ExecResult{ExitCode: 1}, fmt.Errorf("unexpected command %s %v", req.Command, req.Args)
	}

	p := &Provider{distBase: defaultDistBase}
	det, err := p.Detect(context.Background(), rt)
	if err != nil {
		t.Fatalf("Detect: %v", err)
	}
	if len(det.Installations) != 1 {
		t.Fatalf("expected exactly one deduplicated installation, got %+v", det.Installations)
	}
	inst := det.Installations[0]
	if inst.Source != "managed" || !inst.Active || !inst.Managed || inst.Path != managedDir {
		t.Errorf("unexpected installation: %+v", inst)
	}
	if det.ActiveID != inst.ID {
		t.Errorf("ActiveID = %q, want %q", det.ActiveID, inst.ID)
	}
	if len(det.Tools) != 1 || det.Tools[0].Path != managedNpm || det.Tools[0].Version != "11.3.0" {
		t.Errorf("Tools = %+v", det.Tools)
	}
	if det.Details["npmVersion"] != "11.3.0" || det.Details["npmPrefix"] != prefix || det.Details["nodePath"] != managedExe {
		t.Errorf("Details = %+v", det.Details)
	}
	if len(det.Issues) != 0 {
		t.Errorf("Issues = %v, want none", det.Issues)
	}
	// The managed executable was probed only once for the version.
	probeCount := 0
	for _, call := range exec.Calls() {
		if normCmdPath(call.Command) == normCmdPath(managedExe) && len(call.Args) == 1 && call.Args[0] == "--version" {
			probeCount++
		}
	}
	if probeCount != 1 {
		t.Errorf("managed node --version probe count = %d, want 1", probeCount)
	}
}

func TestDetectManagersAndIssues(t *testing.T) {
	exec := &fakeExecutor{}
	rt, base := newTestRuntime(t, exec)
	goos := rt.GOOS
	outputs := make(map[string]string)

	addNode := func(root, version string) {
		exe, _ := createNodeRoot(t, root, goos, false)
		outputs[commandKey(exe, "--version")] = "v" + version + "\n"
	}

	if goos == "windows" {
		nvmBase := filepath.Join(base, "nvm")
		overrideEnv(rt, map[string]string{
			"NVM_HOME":   nvmBase,
			"FNM_DIR":    filepath.Join(base, "fnm"),
			"VOLTA_HOME": filepath.Join(base, "volta"),
		})
		addNode(filepath.Join(nvmBase, "v20.11.0"), "20.11.0")
		addNode(filepath.Join(nvmBase, "v22.14.0"), "22.14.0")
		addNode(filepath.Join(base, "fnm", "node-versions", "v18.20.0", "installation"), "18.20.0")
		addNode(filepath.Join(base, "volta", "tools", "image", "node", "20.11.0"), "20.11.0")
	} else {
		nvmBase := filepath.Join(base, "nvm")
		overrideEnv(rt, map[string]string{
			"NVM_DIR":    nvmBase,
			"FNM_DIR":    filepath.Join(base, "fnm"),
			"VOLTA_HOME": filepath.Join(base, "volta"),
		})
		addNode(filepath.Join(nvmBase, "versions", "node", "v20.11.0"), "20.11.0")
		addNode(filepath.Join(nvmBase, "versions", "node", "v22.14.0"), "22.14.0")
		addNode(filepath.Join(base, "fnm", "node-versions", "v18.20.0", "installation"), "18.20.0")
		addNode(filepath.Join(base, "volta", "tools", "image", "node", "20.11.0"), "20.11.0")
	}

	exec.runFunc = func(ctx context.Context, req core.ExecRequest) (core.ExecResult, error) {
		if out, ok := outputs[commandKey(req.Command, req.Args...)]; ok {
			return core.ExecResult{Stdout: out}, nil
		}
		return core.ExecResult{ExitCode: 1}, fmt.Errorf("unexpected command %s %v", req.Command, req.Args)
	}

	p := &Provider{distBase: defaultDistBase}
	det, err := p.Detect(context.Background(), rt)
	if err != nil {
		t.Fatalf("Detect: %v", err)
	}
	if len(det.Installations) != 4 {
		t.Fatalf("got %d installations: %+v", len(det.Installations), det.Installations)
	}
	sources := map[string]int{}
	for _, inst := range det.Installations {
		sources[inst.Source]++
		if inst.Active {
			t.Errorf("no installation should be active without PATH node: %+v", inst)
		}
		if inst.Managed {
			t.Errorf("manager installation should not be managed: %+v", inst)
		}
	}
	if sources["nvm"] != 2 || sources["fnm"] != 1 || sources["volta"] != 1 {
		t.Errorf("source counts = %v", sources)
	}
	if det.ActiveID != "" {
		t.Errorf("ActiveID = %q, want empty", det.ActiveID)
	}
	if len(det.Tools) != 0 {
		t.Errorf("Tools = %+v, want none", det.Tools)
	}
	joined := strings.Join(det.Issues, "\n")
	if !strings.Contains(joined, "多个 Node.js 版本管理器") {
		t.Errorf("missing multiple-manager issue: %v", det.Issues)
	}
	for _, name := range []string{"nvm", "fnm", "volta"} {
		if !strings.Contains(joined, name) {
			t.Errorf("manager issue should mention %s: %v", name, det.Issues)
		}
	}
	if !strings.Contains(joined, "未找到 npm") {
		t.Errorf("missing npm issue: %v", det.Issues)
	}
}

func TestDetectDefaultManagerLocations(t *testing.T) {
	exec := &fakeExecutor{}
	rt, base := newTestRuntime(t, exec)
	goos := rt.GOOS
	outputs := make(map[string]string)
	addNode := func(root, version string) {
		exe, _ := createNodeRoot(t, root, goos, false)
		outputs[commandKey(exe, "--version")] = "v" + version + "\n"
	}

	switch goos {
	case "windows":
		appData := filepath.Join(base, "appdata")
		localAppData := filepath.Join(base, "localappdata")
		programFiles := filepath.Join(base, "programfiles")
		overrideEnv(rt, map[string]string{
			"APPDATA":      appData,
			"LOCALAPPDATA": localAppData,
			"ProgramFiles": programFiles,
		})
		addNode(filepath.Join(appData, "nvm", "v18.20.0"), "18.20.0")
		addNode(filepath.Join(appData, "fnm", "node-versions", "v20.11.0", "installation"), "20.11.0")
		addNode(filepath.Join(localAppData, "Volta", "tools", "image", "node", "22.14.0"), "22.14.0")
		addNode(filepath.Join(programFiles, "nodejs"), "23.1.0")
	case "darwin":
		addNode(filepath.Join(rt.Paths.Home, ".nvm", "versions", "node", "v18.20.0"), "18.20.0")
		addNode(filepath.Join(rt.Paths.Home, "Library", "Application Support", "fnm", "node-versions", "v20.11.0", "installation"), "20.11.0")
		addNode(filepath.Join(rt.Paths.Home, ".volta", "tools", "image", "node", "22.14.0"), "22.14.0")
	default:
		addNode(filepath.Join(rt.Paths.Home, ".nvm", "versions", "node", "v18.20.0"), "18.20.0")
		addNode(filepath.Join(rt.Paths.Home, ".local", "share", "fnm", "node-versions", "v20.11.0", "installation"), "20.11.0")
		addNode(filepath.Join(rt.Paths.Home, ".volta", "tools", "image", "node", "22.14.0"), "22.14.0")
	}

	exec.runFunc = func(ctx context.Context, req core.ExecRequest) (core.ExecResult, error) {
		if out, ok := outputs[commandKey(req.Command, req.Args...)]; ok {
			return core.ExecResult{Stdout: out}, nil
		}
		return core.ExecResult{ExitCode: 1}, fmt.Errorf("unexpected command %s %v", req.Command, req.Args)
	}

	p := &Provider{distBase: defaultDistBase}
	det, err := p.Detect(context.Background(), rt)
	if err != nil {
		t.Fatalf("Detect: %v", err)
	}
	found := map[string]string{}
	for _, inst := range det.Installations {
		found[inst.Source] = inst.Version
	}
	want := map[string]string{"nvm": "18.20.0", "fnm": "20.11.0", "volta": "22.14.0"}
	if goos == "windows" {
		want["system"] = "23.1.0"
	}
	for source, version := range want {
		if found[source] != version {
			t.Errorf("source %s version = %q, want %q (all: %v)", source, found[source], version, found)
		}
	}
	if goos != "windows" {
		if _, ok := found["system"]; ok {
			t.Logf("system node present on host: %v", found)
		}
	}
}

func TestDiagnoseFindings(t *testing.T) {
	rt, _ := newTestRuntime(t, &fakeExecutor{})
	p := &Provider{distBase: defaultDistBase}
	ctx := context.Background()

	activeDir := filepath.Join(tempDir(t), "active-node")
	managedDir := filepath.Join(rt.Paths.ManagedDir, "node", "24.16.0")
	activeInst := domain.Installation{
		ID:         core.InstallationID(providerID, core.CanonicalPath(activeDir)),
		Provider:   providerID,
		Name:       nodeDisplayName,
		Version:    "22.14.0",
		Path:       activeDir,
		Executable: nodeExecutable(activeDir, rt.GOOS),
		Source:     "path",
		Active:     true,
	}
	detection := domain.Detection{
		Provider:      providerID,
		Found:         true,
		ActiveID:      activeInst.ID,
		Installations: []domain.Installation{activeInst},
		Tools:         []domain.Tool{},
	}

	findings, err := p.Diagnose(ctx, rt, detection)
	if err != nil {
		t.Fatalf("Diagnose: %v", err)
	}
	if len(findings) != 1 {
		t.Fatalf("findings = %+v, want one npm warning", findings)
	}
	if findings[0].ID != "node.npm-missing" || findings[0].Severity != "warning" || findings[0].Provider != providerID {
		t.Errorf("unexpected warning finding: %+v", findings[0])
	}
	if findings[0].Title == "" || findings[0].Detail == "" {
		t.Errorf("finding should have Chinese title and detail: %+v", findings[0])
	}

	// With npm available and no selection, there are no findings.
	detection.Tools = []domain.Tool{{ID: "npm", Name: "npm", Kind: "package-manager", Version: "10.9.2", Path: filepath.Join(activeDir, "npm"), Provider: providerID}}
	findings, err = p.Diagnose(ctx, rt, detection)
	if err != nil {
		t.Fatalf("Diagnose: %v", err)
	}
	if len(findings) != 0 {
		t.Fatalf("findings = %+v, want none", findings)
	}

	// Selected managed version differs from the PATH installation.
	rt.SetSelected(providerID, domain.Installation{
		ID:       core.InstallationID(providerID, core.CanonicalPath(managedDir)),
		Provider: providerID,
		Version:  "24.16.0",
		Path:     managedDir,
		Source:   "managed",
		Managed:  true,
	})
	findings, err = p.Diagnose(ctx, rt, detection)
	if err != nil {
		t.Fatalf("Diagnose: %v", err)
	}
	if len(findings) != 1 || findings[0].ID != "node.path-mismatch" || findings[0].Severity != "info" {
		t.Fatalf("findings = %+v, want one path mismatch info", findings)
	}
	if !strings.Contains(findings[0].Detail, "22.14.0") || !strings.Contains(findings[0].Detail, "24.16.0") {
		t.Errorf("mismatch detail = %q", findings[0].Detail)
	}

	// Same installation active and selected: no mismatch.
	same := detection
	same.Installations = []domain.Installation{{
		ID:         core.InstallationID(providerID, core.CanonicalPath(managedDir)),
		Provider:   providerID,
		Version:    "24.16.0",
		Path:       managedDir,
		Executable: nodeExecutable(managedDir, rt.GOOS),
		Source:     "managed",
		Managed:    true,
		Active:     true,
	}}
	same.ActiveID = same.Installations[0].ID
	findings, err = p.Diagnose(ctx, rt, same)
	if err != nil {
		t.Fatalf("Diagnose: %v", err)
	}
	if len(findings) != 0 {
		t.Fatalf("findings = %+v, want none for matching selection", findings)
	}

	// A non-managed selection is not compared against PATH.
	externalSelected := filepath.Join(tempDir(t), "user-selected")
	rt.SetSelected(providerID, domain.Installation{
		ID:       core.InstallationID(providerID, core.CanonicalPath(externalSelected)),
		Provider: providerID,
		Version:  "24.16.0",
		Path:     externalSelected,
		Source:   "path",
		Managed:  false,
	})
	findings, err = p.Diagnose(ctx, rt, detection)
	if err != nil {
		t.Fatalf("Diagnose: %v", err)
	}
	if len(findings) != 0 {
		t.Fatalf("findings = %+v, want none for non-managed selection", findings)
	}

	// No active installation: no npm warning.
	rt.ClearSelected(providerID)
	noActive := detection
	noActive.Installations[0].Active = false
	noActive.Tools = []domain.Tool{}
	noActive.ActiveID = ""
	findings, err = p.Diagnose(ctx, rt, noActive)
	if err != nil {
		t.Fatalf("Diagnose: %v", err)
	}
	if len(findings) != 0 {
		t.Fatalf("findings = %+v, want none without an active installation", findings)
	}
}
