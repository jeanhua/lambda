package rust

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
)

func findInstall(t *testing.T, det domain.Detection, name string) domain.Installation {
	t.Helper()
	for _, inst := range det.Installations {
		if inst.Name == name {
			return inst
		}
	}
	t.Fatalf("installation %q not found; have %+v", name, det.Installations)
	return domain.Installation{}
}

func findTool(det domain.Detection, id string) (domain.Tool, bool) {
	for _, tool := range det.Tools {
		if tool.ID == id {
			return tool, true
		}
	}
	return domain.Tool{}, false
}

func TestDetectionManagedAndSystem(t *testing.T) {
	env := newTestRuntime(t, "linux", "amd64")
	rt := env.rt
	triple := "x86_64-unknown-linux-gnu"
	managedRustup := managedRustupHome(rt)
	managedCargo := managedCargoHome(rt)
	stableDir := createToolchain(t, managedRustup, "stable-"+triple, "linux")
	pinnedDir := createToolchain(t, managedRustup, "1.84.0-"+triple, "linux")
	writeFile(t, filepath.Join(managedRustup, "settings.toml"),
		"version = \"12\"\ndefault_toolchain = \"stable-"+triple+"\"\nprofile = \"default\"\n", 0o644)
	writeFile(t, filepath.Join(stableDir, "bin", "cargo"), "fake cargo", 0o755)
	writeFile(t, filepath.Join(stableDir, "bin", "rustfmt"), "fake rustfmt", 0o755)
	writeFile(t, filepath.Join(stableDir, "bin", "cargo-clippy"), "fake clippy", 0o755)
	writeFile(t, filepath.Join(managedCargo, "bin", "rustup"), "fake rustup", 0o755)
	writeFile(t, filepath.Join(managedCargo, "bin", "cargo"), "proxy cargo", 0o755)
	writeFile(t, filepath.Join(managedCargo, "bin", "rustc"), "proxy rustc", 0o755)

	systemRustup := systemRustupHome(rt)
	systemCargo := systemCargoHome(rt)
	betaDir := createToolchain(t, systemRustup, "beta-"+triple, "linux")
	writeFile(t, filepath.Join(systemRustup, "settings.toml"), "default_toolchain = \"1.84.0-"+triple+"\"\n", 0o644)

	env.exec.setLookPath("cargo", filepath.Join(managedCargo, "bin", "cargo"))
	env.exec.setLookPath("rustc", filepath.Join(managedCargo, "bin", "rustc"))
	env.exec.runFn = versionRunFn(map[string]string{
		filepath.Join(stableDir, "bin", "rustc"): "rustc 1.85.0 (4d91de4e4 2025-02-17)\n",
		filepath.Join(pinnedDir, "bin", "rustc"): "rustc 1.84.0 (aaaa 2024-01-01)\n",
		filepath.Join(betaDir, "bin", "rustc"):   "rustc 1.86.0-beta (bbbb 2025-01-01)\n",
	})

	p := &provider{}
	det, err := p.Detect(testContext(t), rt)
	if err != nil {
		t.Fatalf("Detect error: %v", err)
	}
	if !det.Found {
		t.Fatal("Found = false, want true")
	}
	if len(det.Installations) != 3 {
		t.Fatalf("installations = %d, want 3: %+v", len(det.Installations), det.Installations)
	}

	stable := findInstall(t, det, "stable-"+triple)
	if stable.Version != "1.85.0" || stable.RawVersion != "rustc 1.85.0 (4d91de4e4 2025-02-17)" {
		t.Errorf("stable version = %q raw = %q", stable.Version, stable.RawVersion)
	}
	if stable.Source != sourceManaged || !stable.Managed || !stable.Active {
		t.Errorf("stable flags source=%q managed=%v active=%v", stable.Source, stable.Managed, stable.Active)
	}
	if stable.Path != stableDir || stable.Executable != filepath.Join(stableDir, "bin", "rustc") {
		t.Errorf("stable paths path=%q exe=%q", stable.Path, stable.Executable)
	}
	if stable.Activation == nil || len(stable.Activation.PathDirs) != 1 || stable.Activation.PathDirs[0] != filepath.Join(managedCargo, "bin") {
		t.Errorf("stable activation path dirs = %+v", stable.Activation)
	}
	if stable.Activation.Env["RUSTUP_HOME"] != managedRustup ||
		stable.Activation.Env["CARGO_HOME"] != managedCargo ||
		stable.Activation.Env["RUSTUP_TOOLCHAIN"] != "stable-"+triple {
		t.Errorf("stable activation env = %+v", stable.Activation.Env)
	}
	if stable.Details["rustupHome"] != managedRustup || stable.Details["cargoHome"] != managedCargo {
		t.Errorf("stable details = %+v", stable.Details)
	}
	if stable.ID != testInstallationID(stable.Path) {
		t.Errorf("stable ID = %q, want %q", stable.ID, testInstallationID(stable.Path))
	}

	pinned := findInstall(t, det, "1.84.0-"+triple)
	if pinned.Active || pinned.Version != "1.84.0" {
		t.Errorf("pinned active=%v version=%q", pinned.Active, pinned.Version)
	}
	beta := findInstall(t, det, "beta-"+triple)
	if beta.Source != sourceRustup || beta.Managed || beta.Active || beta.Version != "1.86.0-beta" {
		t.Errorf("beta source=%q managed=%v active=%v version=%q", beta.Source, beta.Managed, beta.Active, beta.Version)
	}
	if beta.Activation.Env["RUSTUP_HOME"] != systemRustup || beta.Activation.Env["CARGO_HOME"] != systemCargo {
		t.Errorf("beta activation env = %+v", beta.Activation.Env)
	}
	if det.ActiveID != stable.ID {
		t.Errorf("ActiveID = %q, want stable ID %q", det.ActiveID, stable.ID)
	}

	tools := map[string]domain.Tool{}
	for _, tool := range det.Tools {
		tools[tool.ID] = tool
	}
	for id, wantVersion := range map[string]string{
		"rustc":        "1.85.0",
		"cargo":        "1.85.0",
		"rustup":       "1.27.1",
		"rustfmt":      "1.8.0-stable",
		"cargo-clippy": "0.1.85",
	} {
		tool, ok := tools[id]
		if !ok {
			t.Errorf("tool %q not detected; tools=%+v", id, det.Tools)
			continue
		}
		if tool.Version != wantVersion {
			t.Errorf("tool %q version = %q, want %q", id, tool.Version, wantVersion)
		}
		if tool.Provider != providerID {
			t.Errorf("tool %q provider = %q", id, tool.Provider)
		}
	}
	if tool, ok := tools["rustc"]; ok && !coreSamePath(tool.Path, filepath.Join(stableDir, "bin", "rustc")) {
		t.Errorf("rustc tool path = %q", tool.Path)
	}
	if tool, ok := tools["rustup"]; ok && !coreSamePath(tool.Path, filepath.Join(managedCargo, "bin", "rustup")) {
		t.Errorf("rustup tool path = %q", tool.Path)
	}

	for key, want := range map[string]string{
		"rustupVersion":    "1.27.1",
		"activeToolchain":  "stable-" + triple,
		"defaultToolchain": "stable-" + triple,
		"rustupHome":       managedRustup,
		"cargoHome":        managedCargo,
		"hostTriple":       triple,
	} {
		if got := det.Details[key]; got != want {
			t.Errorf("details[%q] = %q, want %q", key, got, want)
		}
	}
	if len(det.Issues) != 0 {
		t.Errorf("issues = %v, want none", det.Issues)
	}

	runs := env.exec.recordedRuns()
	toolchainProbes := 0
	for _, run := range runs {
		if len(run.Args) == 1 && run.Args[0] == "--version" {
			toolchainProbes++
		}
		if run.Timeout != probeTimeout {
			t.Errorf("probe %s timeout = %v, want %v", run.Command, run.Timeout, probeTimeout)
		}
	}
	if toolchainProbes < 3 {
		t.Errorf("--version probes = %d, want at least 3", toolchainProbes)
	}
	cargoProbeEnvChecked := false
	for _, run := range runs {
		if !core.SamePath(run.Command, filepath.Join(stableDir, "bin", "cargo")) {
			continue
		}
		cargoProbeEnvChecked = true
		if got := envLookupMust(t, run.Env, "RUSTUP_HOME"); got != managedRustup {
			t.Errorf("cargo tool probe RUSTUP_HOME = %q, want %q", got, managedRustup)
		}
		if got := envLookupMust(t, run.Env, "CARGO_HOME"); got != managedCargo {
			t.Errorf("cargo tool probe CARGO_HOME = %q, want %q", got, managedCargo)
		}
		if got := envLookupMust(t, run.Env, "RUSTUP_TOOLCHAIN"); got != "stable-"+triple {
			t.Errorf("cargo tool probe RUSTUP_TOOLCHAIN = %q, want %q", got, "stable-"+triple)
		}
	}
	if !cargoProbeEnvChecked {
		t.Errorf("expected cargo tool probe for managed toolchain; runs=%+v", runs)
	}

	// RUSTUP_TOOLCHAIN takes precedence over settings.toml.
	env.setEnv(map[string]string{"RUSTUP_TOOLCHAIN": "1.84.0-" + triple})
	det2, err := p.Detect(testContext(t), rt)
	if err != nil {
		t.Fatalf("Detect with env override error: %v", err)
	}
	pinned2 := findInstall(t, det2, "1.84.0-"+triple)
	stable2 := findInstall(t, det2, "stable-"+triple)
	if !pinned2.Active || stable2.Active || det2.ActiveID != pinned2.ID {
		t.Errorf("env override active mismatch: pinned active=%v stable active=%v activeID=%q", pinned2.Active, stable2.Active, det2.ActiveID)
	}
	if det2.Details["activeToolchain"] != "1.84.0-"+triple {
		t.Errorf("activeToolchain = %q", det2.Details["activeToolchain"])
	}

	// An unmatched RUSTUP_TOOLCHAIN does not silently fall back to the default.
	env.setEnv(map[string]string{"RUSTUP_TOOLCHAIN": "nightly"})
	det3, err := p.Detect(testContext(t), rt)
	if err != nil {
		t.Fatalf("Detect with unmatched env error: %v", err)
	}
	if det3.ActiveID != "" {
		t.Errorf("ActiveID = %q, want empty for unmatched env toolchain", det3.ActiveID)
	}
	for _, inst := range det3.Installations {
		if inst.Active {
			t.Errorf("installation %q active with unmatched env toolchain", inst.Name)
		}
	}
}

func TestDetectionManagedNotOnPath(t *testing.T) {
	env := newTestRuntime(t, "linux", "amd64")
	rt := env.rt
	triple := "x86_64-unknown-linux-gnu"
	managedRustup := managedRustupHome(rt)
	managedCargo := managedCargoHome(rt)
	createToolchain(t, managedRustup, "stable-"+triple, "linux")
	writeFile(t, filepath.Join(managedRustup, "settings.toml"), "default_toolchain = \"stable-"+triple+"\"\n", 0o644)
	writeFile(t, filepath.Join(managedCargo, "bin", "rustup"), "fake rustup", 0o755)
	env.exec.runFn = versionRunFn(nil)

	det, err := (&provider{}).Detect(testContext(t), rt)
	if err != nil {
		t.Fatalf("Detect error: %v", err)
	}
	if len(det.Installations) != 1 {
		t.Fatalf("installations = %d, want 1", len(det.Installations))
	}
	inst := det.Installations[0]
	if inst.Active || det.ActiveID != "" {
		t.Errorf("managed toolchain should not be active without PATH: active=%v activeID=%q", inst.Active, det.ActiveID)
	}
	if len(det.Issues) != 2 {
		t.Fatalf("issues = %v, want cargo and rustc issues", det.Issues)
	}
	joined := strings.Join(det.Issues, "\n")
	if !strings.Contains(joined, "cargo") || !strings.Contains(joined, "rustc") {
		t.Errorf("issues should mention cargo and rustc: %v", det.Issues)
	}
	if tool, ok := findTool(det, "rustup"); !ok || tool.Version != "1.27.1" {
		t.Errorf("rustup tool = %+v, ok=%v", tool, ok)
	}
	if det.Details["rustupHome"] != managedRustup || det.Details["cargoHome"] != managedCargo {
		t.Errorf("details homes = %q / %q", det.Details["rustupHome"], det.Details["cargoHome"])
	}
}

func TestDetectionProxyOnlyCargoOnPath(t *testing.T) {
	env := newTestRuntime(t, "linux", "amd64")
	rt := env.rt
	triple := "x86_64-unknown-linux-gnu"
	systemRustup := systemRustupHome(rt)
	systemCargo := systemCargoHome(rt)
	createToolchain(t, systemRustup, "beta-"+triple, "linux")
	writeFile(t, filepath.Join(systemRustup, "settings.toml"), "default_toolchain = \"beta-"+triple+"\"\n", 0o644)
	writeFile(t, filepath.Join(systemCargo, "bin", "cargo"), "proxy cargo", 0o755)
	env.exec.setLookPath("cargo", filepath.Join(systemCargo, "bin", "cargo"))
	env.exec.runFn = versionRunFn(nil)

	det, err := (&provider{}).Detect(testContext(t), rt)
	if err != nil {
		t.Fatalf("Detect error: %v", err)
	}
	beta := findInstall(t, det, "beta-"+triple)
	if !beta.Active || det.ActiveID != beta.ID {
		t.Errorf("beta active=%v activeID=%q", beta.Active, det.ActiveID)
	}
	if len(det.Issues) != 1 || !strings.Contains(det.Issues[0], "rustc") {
		t.Errorf("issues = %v, want only missing rustc", det.Issues)
	}
}

func TestDetectionStandalonePath(t *testing.T) {
	env := newTestRuntime(t, "linux", "amd64")
	rt := env.rt
	standalone := filepath.Join(env.root, "standalone")
	binDir := filepath.Join(standalone, "bin")
	rustcPath := filepath.Join(binDir, "rustc")
	writeFile(t, rustcPath, "standalone rustc", 0o755)
	writeFile(t, filepath.Join(binDir, "cargo"), "standalone cargo", 0o755)
	env.exec.setLookPath("rustc", rustcPath)
	env.exec.setLookPath("cargo", filepath.Join(binDir, "cargo"))
	env.exec.runFn = versionRunFn(map[string]string{
		rustcPath: "rustc 1.85.0 (4d91de4e4 2025-02-17)\n",
	})

	det, err := (&provider{}).Detect(testContext(t), rt)
	if err != nil {
		t.Fatalf("Detect error: %v", err)
	}
	if !det.Found || len(det.Installations) != 1 {
		t.Fatalf("found=%v installations=%+v", det.Found, det.Installations)
	}
	inst := det.Installations[0]
	if inst.Source != sourcePath || !inst.Active || inst.Managed {
		t.Errorf("standalone source=%q active=%v managed=%v", inst.Source, inst.Active, inst.Managed)
	}
	if inst.Path != standalone || inst.Executable != rustcPath || inst.Version != "1.85.0" {
		t.Errorf("standalone path=%q exe=%q version=%q", inst.Path, inst.Executable, inst.Version)
	}
	if inst.Activation == nil || len(inst.Activation.PathDirs) != 1 || inst.Activation.PathDirs[0] != binDir {
		t.Errorf("standalone activation = %+v", inst.Activation)
	}
	if inst.Activation != nil && len(inst.Activation.Env) != 0 {
		t.Errorf("standalone activation env should be empty: %+v", inst.Activation.Env)
	}
	if det.ActiveID != inst.ID {
		t.Errorf("ActiveID = %q, want %q", det.ActiveID, inst.ID)
	}
	if tool, ok := findTool(det, "rustc"); !ok || tool.Version != "1.85.0" {
		t.Errorf("rustc tool = %+v, ok=%v", tool, ok)
	}
	if tool, ok := findTool(det, "cargo"); !ok || tool.Version != "1.85.0" {
		t.Errorf("cargo tool = %+v, ok=%v", tool, ok)
	}
	if _, ok := findTool(det, "rustup"); ok {
		t.Errorf("rustup should not be discovered for standalone install")
	}
}

func TestDetectionStandaloneWinsOverToolchainProxy(t *testing.T) {
	env := newTestRuntime(t, "linux", "amd64")
	rt := env.rt
	triple := "x86_64-unknown-linux-gnu"
	managedRustup := managedRustupHome(rt)
	managedCargo := managedCargoHome(rt)
	stableDir := createToolchain(t, managedRustup, "stable-"+triple, "linux")
	writeFile(t, filepath.Join(managedRustup, "settings.toml"), "default_toolchain = \"stable-"+triple+"\"\n", 0o644)
	writeFile(t, filepath.Join(managedCargo, "bin", "cargo"), "proxy cargo", 0o755)
	standalone := filepath.Join(env.root, "standalone")
	rustcPath := filepath.Join(standalone, "bin", "rustc")
	writeFile(t, rustcPath, "standalone rustc", 0o755)
	env.exec.setLookPath("rustc", rustcPath)
	env.exec.setLookPath("cargo", filepath.Join(managedCargo, "bin", "cargo"))
	env.exec.runFn = versionRunFn(map[string]string{
		rustcPath: "rustc 1.85.0 (4d91de4e4 2025-02-17)\n",
	})

	det, err := (&provider{}).Detect(testContext(t), rt)
	if err != nil {
		t.Fatalf("Detect error: %v", err)
	}
	if len(det.Installations) != 2 {
		t.Fatalf("installations = %d, want 2 (standalone + managed)", len(det.Installations))
	}
	var standaloneInst, stableInst domain.Installation
	for _, inst := range det.Installations {
		switch inst.Source {
		case sourcePath:
			standaloneInst = inst
		case sourceManaged:
			stableInst = inst
		}
	}
	if standaloneInst.ID == "" || !standaloneInst.Active {
		t.Errorf("standalone should be active: %+v", standaloneInst)
	}
	if stableInst.ID == "" || stableInst.Active {
		t.Errorf("managed toolchain should not be active: %+v", stableInst)
	}
	if det.ActiveID != standaloneInst.ID {
		t.Errorf("ActiveID = %q, want standalone %q", det.ActiveID, standaloneInst.ID)
	}
	_ = stableDir
}

func TestDetectionDirectToolchainOnPath(t *testing.T) {
	env := newTestRuntime(t, "linux", "amd64")
	rt := env.rt
	triple := "x86_64-unknown-linux-gnu"
	managedRustup := managedRustupHome(rt)
	stableDir := createToolchain(t, managedRustup, "stable-"+triple, "linux")
	createToolchain(t, managedRustup, "1.84.0-"+triple, "linux")
	// settings default is the pinned toolchain, but PATH points directly at stable.
	writeFile(t, filepath.Join(managedRustup, "settings.toml"), "default_toolchain = \"1.84.0-"+triple+"\"\n", 0o644)
	env.exec.setLookPath("rustc", filepath.Join(stableDir, "bin", "rustc"))
	env.exec.runFn = versionRunFn(nil)

	det, err := (&provider{}).Detect(testContext(t), rt)
	if err != nil {
		t.Fatalf("Detect error: %v", err)
	}
	stable := findInstall(t, det, "stable-"+triple)
	pinned := findInstall(t, det, "1.84.0-"+triple)
	if !stable.Active || pinned.Active || det.ActiveID != stable.ID {
		t.Errorf("direct toolchain should be active: stable=%v pinned=%v activeID=%q", stable.Active, pinned.Active, det.ActiveID)
	}
}

func TestDetectionSystemOnly(t *testing.T) {
	env := newTestRuntime(t, "windows", "amd64")
	rt := env.rt
	triple := "x86_64-pc-windows-msvc"
	systemRustup := systemRustupHome(rt)
	systemCargo := systemCargoHome(rt)
	dir := createToolchain(t, systemRustup, "stable-"+triple, "windows")
	writeFile(t, filepath.Join(systemRustup, "settings.toml"), "default_toolchain = \"stable-"+triple+"\"\n", 0o644)
	writeFile(t, filepath.Join(systemCargo, "bin", "cargo.exe"), "proxy", 0o755)
	writeFile(t, filepath.Join(systemCargo, "bin", "rustc.exe"), "proxy", 0o755)
	writeFile(t, filepath.Join(systemCargo, "bin", "rustup.exe"), "rustup", 0o755)
	env.exec.setLookPath("cargo", filepath.Join(systemCargo, "bin", "cargo.exe"))
	env.exec.setLookPath("rustc", filepath.Join(systemCargo, "bin", "rustc.exe"))
	env.exec.setLookPath("rustup", filepath.Join(systemCargo, "bin", "rustup.exe"))
	env.exec.runFn = versionRunFn(map[string]string{
		filepath.Join(dir, "bin", "rustc.exe"): "rustc 1.85.0 (4d91de4e4 2025-02-17)\n",
	})

	det, err := (&provider{}).Detect(testContext(t), rt)
	if err != nil {
		t.Fatalf("Detect error: %v", err)
	}
	inst := findInstall(t, det, "stable-"+triple)
	if inst.Source != sourceRustup || inst.Managed || !inst.Active {
		t.Errorf("inst source=%q managed=%v active=%v", inst.Source, inst.Managed, inst.Active)
	}
	if inst.Executable != filepath.Join(dir, "bin", "rustc.exe") {
		t.Errorf("Executable = %q", inst.Executable)
	}
	if inst.Activation.Env["RUSTUP_HOME"] != systemRustup || inst.Activation.Env["CARGO_HOME"] != systemCargo {
		t.Errorf("activation env = %+v", inst.Activation.Env)
	}
	if det.Details["rustupVersion"] != "1.27.1" {
		t.Errorf("rustupVersion = %q", det.Details["rustupVersion"])
	}
	if len(det.Issues) != 0 {
		t.Errorf("issues = %v", det.Issues)
	}
}

func TestDetectionDedupeSystemEqualsManaged(t *testing.T) {
	env := newTestRuntime(t, "linux", "amd64")
	rt := env.rt
	triple := "x86_64-unknown-linux-gnu"
	managedRustup := managedRustupHome(rt)
	managedCargo := managedCargoHome(rt)
	createToolchain(t, managedRustup, "stable-"+triple, "linux")
	env.setEnv(map[string]string{"RUSTUP_HOME": managedRustup, "CARGO_HOME": managedCargo})
	env.exec.runFn = versionRunFn(nil)

	det, err := (&provider{}).Detect(testContext(t), rt)
	if err != nil {
		t.Fatalf("Detect error: %v", err)
	}
	if len(det.Installations) != 1 {
		t.Fatalf("installations = %d, want 1 (duplicate rustup home must be skipped)", len(det.Installations))
	}
	if det.Installations[0].Source != sourceManaged {
		t.Errorf("source = %q, want managed", det.Installations[0].Source)
	}
}

func TestDetectionUnsupportedPlatform(t *testing.T) {
	env := newTestRuntime(t, "freebsd", "amd64")
	det, err := (&provider{}).Detect(testContext(t), env.rt)
	if err == nil {
		t.Fatal("expected error for unsupported platform")
	}
	if det.Error == "" || det.Found {
		t.Errorf("det.Error=%q Found=%v", det.Error, det.Found)
	}
	if det.Installations == nil {
		t.Errorf("Installations should be non-nil")
	}
}

func TestDetectionReadOnly(t *testing.T) {
	env := newTestRuntime(t, "linux", "amd64")
	rt := env.rt
	triple := "x86_64-unknown-linux-gnu"
	managedRustup := managedRustupHome(rt)
	createToolchain(t, managedRustup, "stable-"+triple, "linux")
	before, err := os.ReadDir(rt.Paths.ManagedDir)
	if err != nil {
		t.Fatal(err)
	}
	env.exec.runFn = versionRunFn(nil)
	if _, err := (&provider{}).Detect(testContext(t), rt); err != nil {
		t.Fatalf("Detect error: %v", err)
	}
	after, err := os.ReadDir(rt.Paths.ManagedDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(before) != len(after) {
		t.Errorf("Detect modified managed dir: before=%d after=%d", len(before), len(after))
	}
}
