package rust

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
)

func overrideRustupDistURL(t *testing.T, url string) {
	t.Helper()
	old := rustupDistBaseURL
	rustupDistBaseURL = url
	t.Cleanup(func() { rustupDistBaseURL = old })
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// rustupInitServer serves rustup-init and its checksum for tests.
type rustupInitServer struct {
	server     *httptest.Server
	payload    []byte
	exe        string
	checksum   string
	initHits   atomic.Int32
	shaHits    atomic.Int32
	statusInit int
}

func newRustupInitServer(t *testing.T, triple, exe string, payload []byte) *rustupInitServer {
	t.Helper()
	s := &rustupInitServer{payload: payload, exe: exe, checksum: sha256Hex(payload)}
	mux := http.NewServeMux()
	base := "/" + triple + "/" + exe
	mux.HandleFunc(base+".sha256", func(w http.ResponseWriter, r *http.Request) {
		s.shaHits.Add(1)
		_, _ = w.Write([]byte(s.checksum + "  " + exe + "\n"))
	})
	mux.HandleFunc(base, func(w http.ResponseWriter, r *http.Request) {
		s.initHits.Add(1)
		if s.statusInit != 0 {
			http.Error(w, "download failed", s.statusInit)
			return
		}
		_, _ = w.Write(s.payload)
	})
	s.server = httptest.NewServer(mux)
	t.Cleanup(s.server.Close)
	return s
}

func TestPlanInstallBootstrapAndApply(t *testing.T) {
	env := newTestRuntime(t, "linux", "amd64")
	rt := env.rt
	triple := "x86_64-unknown-linux-gnu"
	payload := []byte("#!/bin/sh\necho fake rustup-init\n")
	srv := newRustupInitServer(t, triple, "rustup-init", payload)
	overrideRustupDistURL(t, srv.server.URL)

	ctx := testContext(t)
	plan, err := (&provider{}).PlanInstall(ctx, rt, domain.InstallRequest{Version: "stable", Activate: true})
	if err != nil {
		t.Fatalf("PlanInstall error: %v", err)
	}
	if srv.initHits.Load() != 0 || srv.shaHits.Load() != 0 {
		t.Errorf("PlanInstall must not perform network requests: init=%d sha=%d", srv.initHits.Load(), srv.shaHits.Load())
	}
	if len(env.exec.recordedRuns()) != 0 {
		t.Errorf("PlanInstall must not execute commands: %+v", env.exec.recordedRuns())
	}
	if plan.Provider != providerID || plan.Operation != "install" {
		t.Errorf("plan provider=%q operation=%q", plan.Provider, plan.Operation)
	}
	if !strings.Contains(plan.Title, "stable") {
		t.Errorf("plan title = %q", plan.Title)
	}
	if len(plan.Steps) != 3 {
		t.Errorf("steps = %d, want 3: %+v", len(plan.Steps), plan.Steps)
	}
	if len(plan.Warnings) < 2 {
		t.Errorf("warnings = %v, want bootstrap warning", plan.Warnings)
	}
	if plan.EstimatedDownloadBytes != rustupInitEstimatedBytes || plan.EstimatedDiskBytes != toolchainDiskEstimate {
		t.Errorf("estimates download=%d disk=%d", plan.EstimatedDownloadBytes, plan.EstimatedDiskBytes)
	}
	if !plan.ActivateAfter {
		t.Errorf("ActivateAfter = false, want true")
	}
	managedRustup := managedRustupHome(rt)
	managedCargo := managedCargoHome(rt)
	wantDir := filepath.Join(managedRustup, "toolchains", "stable-"+triple)
	if plan.Target == nil {
		t.Fatal("plan.Target is nil")
	}
	if plan.Target.Path != wantDir || plan.Target.Name != "stable-"+triple || plan.Target.Version != "stable" {
		t.Errorf("target path=%q name=%q version=%q", plan.Target.Path, plan.Target.Name, plan.Target.Version)
	}
	if plan.Target.Source != sourceManaged || !plan.Target.Managed || plan.Target.Provider != providerID {
		t.Errorf("target flags = %+v", plan.Target)
	}
	if plan.Target.Activation == nil || plan.Target.Activation.Env["RUSTUP_HOME"] != managedRustup ||
		plan.Target.Activation.Env["CARGO_HOME"] != managedCargo ||
		plan.Target.Activation.Env["RUSTUP_TOOLCHAIN"] != "stable-"+triple {
		t.Errorf("target activation = %+v", plan.Target.Activation)
	}

	cachePath := rustupInitCachePath(rt)
	baseRun := versionRunFn(nil)
	var initRun *core.ExecRequest
	env.exec.runFn = func(ctx context.Context, req core.ExecRequest) (core.ExecResult, error) {
		if core.SamePath(req.Command, cachePath) {
			copied := req
			initRun = &copied
			createToolchain(t, managedRustup, "stable-"+triple, "linux")
			writeFile(t, filepath.Join(managedCargo, "bin", "rustup"), "managed rustup", 0o755)
			return core.ExecResult{ExitCode: 0}, nil
		}
		return baseRun(ctx, req)
	}

	rep := &testReporter{}
	result, err := plan.Apply(ctx, rep)
	if err != nil {
		t.Fatalf("Apply error: %v", err)
	}
	if initRun == nil {
		t.Fatal("rustup-init was not executed")
	}
	wantArgs := []string{"-y", "--no-modify-path", "--profile", "default", "--default-toolchain", "stable"}
	if strings.Join(initRun.Args, " ") != strings.Join(wantArgs, " ") {
		t.Errorf("rustup-init args = %v, want %v", initRun.Args, wantArgs)
	}
	if initRun.Timeout != installTimeout {
		t.Errorf("rustup-init timeout = %v, want %v", initRun.Timeout, installTimeout)
	}
	if got := envLookupMust(t, initRun.Env, "RUSTUP_HOME"); got != managedRustup {
		t.Errorf("RUSTUP_HOME = %q, want %q", got, managedRustup)
	}
	if got := envLookupMust(t, initRun.Env, "CARGO_HOME"); got != managedCargo {
		t.Errorf("CARGO_HOME = %q, want %q", got, managedCargo)
	}
	if envContainsKey(initRun.Env, "RUSTUP_TOOLCHAIN") {
		t.Errorf("rustup-init env must not contain RUSTUP_TOOLCHAIN: %v", initRun.Env)
	}

	cached, err := os.ReadFile(cachePath)
	if err != nil {
		t.Fatalf("cached rustup-init missing: %v", err)
	}
	if string(cached) != string(payload) {
		t.Errorf("cached rustup-init content mismatch")
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(cachePath)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm()&0o111 == 0 {
			t.Errorf("rustup-init mode = %v, want executable", info.Mode().Perm())
		}
	}
	if srv.initHits.Load() != 1 || srv.shaHits.Load() != 1 {
		t.Errorf("requests init=%d sha=%d, want 1/1", srv.initHits.Load(), srv.shaHits.Load())
	}

	if plan.Target.Version != "1.85.0" || plan.Target.RawVersion == "" {
		t.Errorf("target after apply version=%q raw=%q", plan.Target.Version, plan.Target.RawVersion)
	}
	if !core.SamePath(plan.Target.Executable, filepath.Join(wantDir, "bin", "rustc")) {
		t.Errorf("target executable = %q", plan.Target.Executable)
	}
	if result.Message == "" || !strings.Contains(result.Message, "stable-"+triple) {
		t.Errorf("result message = %q", result.Message)
	}
	if len(result.ChangedPaths) != 1 || !core.SamePath(result.ChangedPaths[0], wantDir) {
		t.Errorf("ChangedPaths = %v", result.ChangedPaths)
	}
	if result.Outputs["toolchain"] != "stable-"+triple || result.Outputs["rustupHome"] != managedRustup || result.Outputs["cargoHome"] != managedCargo {
		t.Errorf("Outputs = %v", result.Outputs)
	}
	if len(rep.progresses) == 0 || rep.progresses[len(rep.progresses)-1] != 100 {
		t.Errorf("progresses = %v, want final 100", rep.progresses)
	}
	if len(env.exec.recordedRuns()) < 2 {
		t.Errorf("runs = %d, want rustup-init + rustc probe", len(env.exec.recordedRuns()))
	}
}

func envLookupMust(t *testing.T, env []string, key string) string {
	t.Helper()
	v, ok := envLookup(env, key)
	if !ok {
		t.Fatalf("env missing %s: %v", key, env)
	}
	return v
}

func TestPlanInstallCustomRoot(t *testing.T) {
	env := newTestRuntime(t, "linux", "amd64")
	rt := env.rt
	customRoot := filepath.Join(t.TempDir(), "custom-rust")
	plan, err := (&provider{}).PlanInstall(testContext(t), rt, domain.InstallRequest{Version: "1.85.0", InstallRoot: customRoot})
	if err != nil {
		t.Fatalf("PlanInstall error: %v", err)
	}
	wantRustup := filepath.Join(customRoot, "rustup")
	wantDir := filepath.Join(wantRustup, "toolchains", "1.85.0-x86_64-unknown-linux-gnu")
	if plan.Target == nil || plan.Target.Path != wantDir {
		t.Fatalf("Target = %+v, want path %s", plan.Target, wantDir)
	}
	if plan.Target.Managed {
		t.Errorf("Target.Managed = true, want false for custom root")
	}
	if plan.Target.Activation == nil || plan.Target.Activation.Env["RUSTUP_HOME"] != wantRustup ||
		plan.Target.Activation.Env["CARGO_HOME"] != filepath.Join(customRoot, "cargo") {
		t.Errorf("Activation = %+v", plan.Target.Activation)
	}
	if plan.RegisterScanDir != wantRustup {
		t.Errorf("RegisterScanDir = %q, want %q", plan.RegisterScanDir, wantRustup)
	}
	if !strings.Contains(strings.Join(plan.Warnings, "\n"), customRoot) {
		t.Errorf("Warnings missing custom root note: %v", plan.Warnings)
	}
	if _, err := os.Stat(customRoot); !os.IsNotExist(err) {
		t.Fatalf("planning must not create custom root: %v", err)
	}
}

func TestPlanInstallBootstrapWindows(t *testing.T) {
	env := newTestRuntime(t, "windows", "amd64")
	rt := env.rt
	triple := "x86_64-pc-windows-msvc"
	payload := []byte("MZ fake rustup-init")
	srv := newRustupInitServer(t, triple, "rustup-init.exe", payload)
	overrideRustupDistURL(t, srv.server.URL)

	plan, err := (&provider{}).PlanInstall(testContext(t), rt, domain.InstallRequest{Version: "1.85"})
	if err != nil {
		t.Fatalf("PlanInstall error: %v", err)
	}
	if plan.ActivateAfter {
		t.Errorf("ActivateAfter = true, want false")
	}
	wantDir := filepath.Join(managedRustupHome(rt), "toolchains", "1.85.0-"+triple)
	if plan.Target == nil || plan.Target.Path != wantDir || plan.Target.Name != "1.85.0-"+triple || plan.Target.Version != "1.85.0" {
		t.Fatalf("target = %+v, want dir %q", plan.Target, wantDir)
	}
	if plan.Target.Executable != filepath.Join(wantDir, "bin", "rustc.exe") {
		t.Errorf("target executable = %q", plan.Target.Executable)
	}
	cachePath := rustupInitCachePath(rt)
	if filepath.Base(cachePath) != "rustup-init.exe" {
		t.Errorf("cache path = %q", cachePath)
	}

	baseRun := versionRunFn(nil)
	env.exec.runFn = func(ctx context.Context, req core.ExecRequest) (core.ExecResult, error) {
		if core.SamePath(req.Command, cachePath) {
			createToolchain(t, managedRustupHome(rt), "1.85.0-"+triple, "windows")
			return core.ExecResult{}, nil
		}
		return baseRun(ctx, req)
	}
	rep := &testReporter{}
	if _, err := plan.Apply(testContext(t), rep); err != nil {
		t.Fatalf("Apply error: %v", err)
	}
	runs := env.exec.recordedRuns()
	if len(runs) == 0 || !core.SamePath(runs[0].Command, cachePath) {
		t.Fatalf("first run = %+v, want %q", runs, cachePath)
	}
	if runs[0].Args[5] != "1.85" {
		t.Errorf("default toolchain arg = %q, want 1.85", runs[0].Args[5])
	}
	if srv.initHits.Load() != 1 || srv.shaHits.Load() != 1 {
		t.Errorf("requests init=%d sha=%d, want 1/1", srv.initHits.Load(), srv.shaHits.Load())
	}
	if plan.Target.Version != "1.85.0" {
		t.Errorf("target version = %q", plan.Target.Version)
	}
}

func TestPlanInstallWithExistingManagedRustup(t *testing.T) {
	env := newTestRuntime(t, "linux", "amd64")
	rt := env.rt
	triple := "x86_64-unknown-linux-gnu"
	managedRustup := managedRustupHome(rt)
	managedCargo := managedCargoHome(rt)
	rustupPath := filepath.Join(managedCargo, "bin", "rustup")
	writeFile(t, rustupPath, "managed rustup", 0o755)

	plan, err := (&provider{}).PlanInstall(testContext(t), rt, domain.InstallRequest{Version: "1.85", Activate: true})
	if err != nil {
		t.Fatalf("PlanInstall error: %v", err)
	}
	if plan.EstimatedDownloadBytes != 0 {
		t.Errorf("EstimatedDownloadBytes = %d, want 0 when rustup exists", plan.EstimatedDownloadBytes)
	}
	if len(plan.Steps) != 2 {
		t.Errorf("steps = %d, want 2: %+v", len(plan.Steps), plan.Steps)
	}
	wantDir := filepath.Join(managedRustup, "toolchains", "1.85.0-"+triple)
	if plan.Target == nil || plan.Target.Path != wantDir || plan.Target.Name != "1.85.0-"+triple {
		t.Fatalf("target = %+v", plan.Target)
	}
	if plan.Target.Version != "1.85.0" {
		t.Errorf("target version = %q", plan.Target.Version)
	}

	baseRun := versionRunFn(nil)
	var installRun core.ExecRequest
	env.exec.runFn = func(ctx context.Context, req core.ExecRequest) (core.ExecResult, error) {
		if core.SamePath(req.Command, rustupPath) {
			installRun = req
			createToolchain(t, managedRustup, "1.85.0-"+triple, "linux")
			return core.ExecResult{ExitCode: 0}, nil
		}
		return baseRun(ctx, req)
	}
	rep := &testReporter{}
	result, err := plan.Apply(testContext(t), rep)
	if err != nil {
		t.Fatalf("Apply error: %v", err)
	}
	if installRun.Command == "" {
		t.Fatal("managed rustup was not executed")
	}
	wantArgs := []string{"toolchain", "install", "1.85", "--profile", "default"}
	if strings.Join(installRun.Args, " ") != strings.Join(wantArgs, " ") {
		t.Errorf("args = %v, want %v", installRun.Args, wantArgs)
	}
	if installRun.Timeout != installTimeout {
		t.Errorf("timeout = %v, want %v", installRun.Timeout, installTimeout)
	}
	if got := envLookupMust(t, installRun.Env, "RUSTUP_HOME"); got != managedRustup {
		t.Errorf("RUSTUP_HOME = %q", got)
	}
	if got := envLookupMust(t, installRun.Env, "CARGO_HOME"); got != managedCargo {
		t.Errorf("CARGO_HOME = %q", got)
	}
	if envContainsKey(installRun.Env, "RUSTUP_TOOLCHAIN") {
		t.Errorf("install env must not contain RUSTUP_TOOLCHAIN: %v", installRun.Env)
	}
	if result.Outputs["toolchain"] != "1.85.0-"+triple {
		t.Errorf("Outputs = %v", result.Outputs)
	}
	if plan.Target.Version != "1.85.0" || plan.Target.RawVersion == "" {
		t.Errorf("target version after apply = %q raw=%q", plan.Target.Version, plan.Target.RawVersion)
	}
}

func TestPlanInstallPartialVersionUsesActualDirectory(t *testing.T) {
	env := newTestRuntime(t, "linux", "amd64")
	rt := env.rt
	triple := "x86_64-unknown-linux-gnu"
	managedRustup := managedRustupHome(rt)
	managedCargo := managedCargoHome(rt)
	rustupPath := filepath.Join(managedCargo, "bin", "rustup")
	writeFile(t, rustupPath, "managed rustup", 0o755)

	plan, err := (&provider{}).PlanInstall(testContext(t), rt, domain.InstallRequest{Version: "1.85"})
	if err != nil {
		t.Fatalf("PlanInstall error: %v", err)
	}
	// Simulate rustup actually creating the unconverted directory name.
	actualDir := filepath.Join(managedRustup, "toolchains", "1.85-"+triple)
	baseRun := versionRunFn(nil)
	env.exec.runFn = func(ctx context.Context, req core.ExecRequest) (core.ExecResult, error) {
		if core.SamePath(req.Command, rustupPath) {
			createToolchain(t, managedRustup, "1.85-"+triple, "linux")
			return core.ExecResult{}, nil
		}
		return baseRun(ctx, req)
	}
	result, err := plan.Apply(testContext(t), &testReporter{})
	if err != nil {
		t.Fatalf("Apply error: %v", err)
	}
	if plan.Target.Path != actualDir || plan.Target.Name != "1.85-"+triple {
		t.Errorf("target path=%q name=%q, want %q", plan.Target.Path, plan.Target.Name, actualDir)
	}
	if plan.Target.Activation.Env["RUSTUP_TOOLCHAIN"] != "1.85-"+triple {
		t.Errorf("activation RUSTUP_TOOLCHAIN = %q", plan.Target.Activation.Env["RUSTUP_TOOLCHAIN"])
	}
	if plan.Target.ID != testInstallationID(actualDir) {
		t.Errorf("target ID = %q, want %q", plan.Target.ID, testInstallationID(actualDir))
	}
	if !core.SamePath(plan.Target.Executable, filepath.Join(actualDir, "bin", "rustc")) {
		t.Errorf("target executable = %q", plan.Target.Executable)
	}
	if len(result.ChangedPaths) != 1 || !core.SamePath(result.ChangedPaths[0], actualDir) {
		t.Errorf("ChangedPaths = %v", result.ChangedPaths)
	}
}

func TestPlanInstallTargetExists(t *testing.T) {
	env := newTestRuntime(t, "linux", "amd64")
	rt := env.rt
	triple := "x86_64-unknown-linux-gnu"
	managedRustup := managedRustupHome(rt)
	createToolchain(t, managedRustup, "1.85.0-"+triple, "linux")

	_, err := (&provider{}).PlanInstall(testContext(t), rt, domain.InstallRequest{Version: "1.85"})
	if err == nil || !strings.Contains(err.Error(), "已安装") {
		t.Fatalf("PlanInstall error = %v, want target-exists error", err)
	}

	// The unconverted directory name is also treated as installed.
	env2 := newTestRuntime(t, "linux", "amd64")
	createToolchain(t, managedRustupHome(env2.rt), "1.85-"+triple, "linux")
	_, err = (&provider{}).PlanInstall(testContext(t), env2.rt, domain.InstallRequest{Version: "1.85"})
	if err == nil || !strings.Contains(err.Error(), "已安装") {
		t.Fatalf("PlanInstall alt-dir error = %v, want target-exists error", err)
	}

	// Stable target exists.
	env3 := newTestRuntime(t, "linux", "amd64")
	createToolchain(t, managedRustupHome(env3.rt), "stable-"+triple, "linux")
	_, err = (&provider{}).PlanInstall(testContext(t), env3.rt, domain.InstallRequest{Version: "stable"})
	if err == nil || !strings.Contains(err.Error(), "已安装") {
		t.Fatalf("PlanInstall stable error = %v, want target-exists error", err)
	}
}

func TestPlanInstallRejectsInvalidRequests(t *testing.T) {
	env := newTestRuntime(t, "linux", "amd64")
	if _, err := (&provider{}).PlanInstall(testContext(t), env.rt, domain.InstallRequest{Version: "foo"}); err == nil {
		t.Error("expected invalid version error")
	}
	if _, err := (&provider{}).PlanInstall(testContext(t), env.rt, domain.InstallRequest{Version: "nightly-2025-99-99"}); err == nil {
		t.Error("expected invalid nightly date error")
	}
	freebsd := newTestRuntime(t, "freebsd", "amd64")
	if _, err := (&provider{}).PlanInstall(testContext(t), freebsd.rt, domain.InstallRequest{Version: "stable"}); err == nil {
		t.Error("expected unsupported platform error")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := (&provider{}).PlanInstall(ctx, env.rt, domain.InstallRequest{Version: "stable"}); err == nil {
		t.Error("expected context canceled error")
	}
	if len(env.exec.recordedRuns()) != 0 {
		t.Errorf("invalid requests executed commands: %+v", env.exec.recordedRuns())
	}
}

func TestPlanInstallApplyFailureLeavesNoToolchainAndCanRetry(t *testing.T) {
	env := newTestRuntime(t, "linux", "amd64")
	rt := env.rt
	triple := "x86_64-unknown-linux-gnu"
	managedRustup := managedRustupHome(rt)
	payload := []byte("#!/bin/sh\necho fake rustup-init\n")
	srv := newRustupInitServer(t, triple, "rustup-init", payload)
	overrideRustupDistURL(t, srv.server.URL)
	cachePath := rustupInitCachePath(rt)

	plan, err := (&provider{}).PlanInstall(testContext(t), rt, domain.InstallRequest{Version: "stable"})
	if err != nil {
		t.Fatalf("PlanInstall error: %v", err)
	}
	env.exec.runFn = func(ctx context.Context, req core.ExecRequest) (core.ExecResult, error) {
		if core.SamePath(req.Command, cachePath) {
			return core.ExecResult{ExitCode: 1, Stderr: "network error while syncing"}, context.DeadlineExceeded
		}
		return core.ExecResult{}, nil
	}
	_, err = plan.Apply(testContext(t), &testReporter{})
	if err == nil {
		t.Fatal("Apply error = nil, want rustup-init failure")
	}
	if !strings.Contains(err.Error(), "rustup-init 初始化 Rust 工具链失败") || !strings.Contains(err.Error(), "network error while syncing") {
		t.Errorf("Apply error = %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(managedRustup, "toolchains", "stable-"+triple)); statErr == nil {
		t.Errorf("toolchain dir should not exist after failed bootstrap")
	}
	if _, statErr := os.Stat(cachePath); statErr != nil {
		t.Errorf("verified rustup-init should remain cached for retry: %v", statErr)
	}

	// Retry after the failure: cached rustup-init is reused and install completes.
	baseRun := versionRunFn(nil)
	env.exec.runFn = func(ctx context.Context, req core.ExecRequest) (core.ExecResult, error) {
		if core.SamePath(req.Command, cachePath) {
			createToolchain(t, managedRustup, "stable-"+triple, "linux")
			return core.ExecResult{}, nil
		}
		return baseRun(ctx, req)
	}
	result, err := plan.Apply(testContext(t), &testReporter{})
	if err != nil {
		t.Fatalf("retry Apply error: %v", err)
	}
	if !strings.Contains(result.Message, "stable-"+triple) {
		t.Errorf("retry result = %+v", result)
	}
	if plan.Target.Version != "1.85.0" {
		t.Errorf("retry target version = %q", plan.Target.Version)
	}
}

func TestPlanInstallRetryReusesCachedRustupInit(t *testing.T) {
	env := newTestRuntime(t, "linux", "amd64")
	rt := env.rt
	triple := "x86_64-unknown-linux-gnu"
	managedRustup := managedRustupHome(rt)
	payload := []byte("#!/bin/sh\necho cached rustup-init\n")
	srv := newRustupInitServer(t, triple, "rustup-init", payload)
	overrideRustupDistURL(t, srv.server.URL)
	cachePath := rustupInitCachePath(rt)

	first, err := (&provider{}).PlanInstall(testContext(t), rt, domain.InstallRequest{Version: "stable"})
	if err != nil {
		t.Fatalf("PlanInstall error: %v", err)
	}
	env.exec.runFn = func(ctx context.Context, req core.ExecRequest) (core.ExecResult, error) {
		if core.SamePath(req.Command, cachePath) {
			return core.ExecResult{ExitCode: 1, Stderr: "temporary failure"}, context.DeadlineExceeded
		}
		return core.ExecResult{}, nil
	}
	if _, err := first.Apply(testContext(t), &testReporter{}); err == nil {
		t.Fatal("first Apply error = nil, want failure")
	}
	if srv.initHits.Load() != 1 || srv.shaHits.Load() != 1 {
		t.Fatalf("after first attempt init=%d sha=%d, want 1/1", srv.initHits.Load(), srv.shaHits.Load())
	}

	// A fresh PlanInstall retries the bootstrap and reuses the verified cache.
	second, err := (&provider{}).PlanInstall(testContext(t), rt, domain.InstallRequest{Version: "stable"})
	if err != nil {
		t.Fatalf("second PlanInstall error: %v", err)
	}
	if srv.initHits.Load() != 1 || srv.shaHits.Load() != 1 {
		t.Errorf("second PlanInstall must not perform network requests")
	}
	baseRun := versionRunFn(nil)
	env.exec.runFn = func(ctx context.Context, req core.ExecRequest) (core.ExecResult, error) {
		if core.SamePath(req.Command, cachePath) {
			createToolchain(t, managedRustup, "stable-"+triple, "linux")
			writeFile(t, filepath.Join(managedCargoHome(rt), "bin", "rustup"), "managed rustup", 0o755)
			return core.ExecResult{}, nil
		}
		return baseRun(ctx, req)
	}
	result, err := second.Apply(testContext(t), &testReporter{})
	if err != nil {
		t.Fatalf("second Apply error: %v", err)
	}
	if !strings.Contains(result.Message, "stable-"+triple) {
		t.Errorf("result = %+v", result)
	}
	if srv.initHits.Load() != 1 {
		t.Errorf("rustup-init should be served from cache; init hits = %d, want 1", srv.initHits.Load())
	}
	if srv.shaHits.Load() != 2 {
		t.Errorf("checksum hits = %d, want 2", srv.shaHits.Load())
	}
	if second.Target.Version != "1.85.0" {
		t.Errorf("target version = %q", second.Target.Version)
	}
}

func TestPlanInstallVerifyFailureThenRetry(t *testing.T) {
	env := newTestRuntime(t, "linux", "amd64")
	rt := env.rt
	triple := "x86_64-unknown-linux-gnu"
	managedRustup := managedRustupHome(rt)
	payload := []byte("#!/bin/sh\necho fake rustup-init\n")
	srv := newRustupInitServer(t, triple, "rustup-init", payload)
	overrideRustupDistURL(t, srv.server.URL)
	cachePath := rustupInitCachePath(rt)

	plan, err := (&provider{}).PlanInstall(testContext(t), rt, domain.InstallRequest{Version: "stable"})
	if err != nil {
		t.Fatalf("PlanInstall error: %v", err)
	}
	// rustup-init reports success but fails to create the toolchain.
	env.exec.runFn = func(ctx context.Context, req core.ExecRequest) (core.ExecResult, error) {
		if core.SamePath(req.Command, cachePath) {
			return core.ExecResult{}, nil
		}
		return core.ExecResult{}, nil
	}
	_, err = plan.Apply(testContext(t), &testReporter{})
	if err == nil || !strings.Contains(err.Error(), "安装后校验失败") {
		t.Fatalf("Apply error = %v, want verification error", err)
	}

	// Second attempt (rustup state is preserved) succeeds when the directory exists.
	env.exec.runFn = func(ctx context.Context, req core.ExecRequest) (core.ExecResult, error) {
		if core.SamePath(req.Command, cachePath) {
			createToolchain(t, managedRustup, "stable-"+triple, "linux")
			return core.ExecResult{}, nil
		}
		return versionRunFn(nil)(ctx, req)
	}
	if _, err := plan.Apply(testContext(t), &testReporter{}); err != nil {
		t.Fatalf("retry Apply error: %v", err)
	}
}

func TestPlanInstallChecksumMismatch(t *testing.T) {
	env := newTestRuntime(t, "linux", "amd64")
	rt := env.rt
	triple := "x86_64-unknown-linux-gnu"
	srv := newRustupInitServer(t, triple, "rustup-init", []byte("payload"))
	srv.checksum = strings.Repeat("00", 32)
	overrideRustupDistURL(t, srv.server.URL)

	plan, err := (&provider{}).PlanInstall(testContext(t), rt, domain.InstallRequest{Version: "stable"})
	if err != nil {
		t.Fatalf("PlanInstall error: %v", err)
	}
	_, err = plan.Apply(testContext(t), &testReporter{})
	if err == nil {
		t.Fatal("Apply error = nil, want checksum mismatch")
	}
	if !strings.Contains(err.Error(), "下载 rustup-init 失败") || !strings.Contains(err.Error(), "SHA-256") {
		t.Errorf("error = %v, want checksum failure", err)
	}
	if len(env.exec.recordedRuns()) != 0 {
		t.Errorf("checksum mismatch must not execute rustup-init: %+v", env.exec.recordedRuns())
	}
	if _, statErr := os.Stat(rustupInitCachePath(rt)); statErr == nil {
		t.Errorf("cache file must not exist after checksum mismatch")
	}
	entries, _ := os.ReadDir(filepath.Dir(rustupInitCachePath(rt)))
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".lambda-download-") {
			t.Errorf("leftover temp download file: %s", entry.Name())
		}
	}
}

func TestPlanInstallChecksumParseAndHTTPFailures(t *testing.T) {
	t.Run("invalid checksum", func(t *testing.T) {
		env := newTestRuntime(t, "linux", "amd64")
		triple := "x86_64-unknown-linux-gnu"
		srv := newRustupInitServer(t, triple, "rustup-init", []byte("payload"))
		srv.checksum = "not-a-valid-checksum"
		overrideRustupDistURL(t, srv.server.URL)
		plan, err := (&provider{}).PlanInstall(testContext(t), env.rt, domain.InstallRequest{Version: "stable"})
		if err != nil {
			t.Fatalf("PlanInstall error: %v", err)
		}
		_, err = plan.Apply(testContext(t), &testReporter{})
		if err == nil || !strings.Contains(err.Error(), "解析 rustup-init SHA-256 校验和失败") {
			t.Fatalf("Apply error = %v, want checksum parse error", err)
		}
		if len(env.exec.recordedRuns()) != 0 {
			t.Errorf("commands should not run after checksum parse error")
		}
	})

	t.Run("checksum http 404", func(t *testing.T) {
		env := newTestRuntime(t, "linux", "amd64")
		server := httptest.NewServer(http.NotFoundHandler())
		t.Cleanup(server.Close)
		overrideRustupDistURL(t, server.URL)
		plan, err := (&provider{}).PlanInstall(testContext(t), env.rt, domain.InstallRequest{Version: "stable"})
		if err != nil {
			t.Fatalf("PlanInstall error: %v", err)
		}
		_, err = plan.Apply(testContext(t), &testReporter{})
		if err == nil || !strings.Contains(err.Error(), "获取 rustup-init SHA-256 校验和失败") {
			t.Fatalf("Apply error = %v, want checksum fetch error", err)
		}
	})

	t.Run("init download http 500", func(t *testing.T) {
		env := newTestRuntime(t, "linux", "amd64")
		triple := "x86_64-unknown-linux-gnu"
		srv := newRustupInitServer(t, triple, "rustup-init", []byte("payload"))
		srv.statusInit = http.StatusInternalServerError
		overrideRustupDistURL(t, srv.server.URL)
		plan, err := (&provider{}).PlanInstall(testContext(t), env.rt, domain.InstallRequest{Version: "stable"})
		if err != nil {
			t.Fatalf("PlanInstall error: %v", err)
		}
		_, err = plan.Apply(testContext(t), &testReporter{})
		if err == nil || !strings.Contains(err.Error(), "下载 rustup-init 失败") {
			t.Fatalf("Apply error = %v, want init download error", err)
		}
	})
}

func TestPlanInstallApplyContextCanceled(t *testing.T) {
	env := newTestRuntime(t, "linux", "amd64")
	rt := env.rt
	managedCargo := managedCargoHome(rt)
	writeFile(t, filepath.Join(managedCargo, "bin", "rustup"), "managed rustup", 0o755)

	plan, err := (&provider{}).PlanInstall(testContext(t), rt, domain.InstallRequest{Version: "stable"})
	if err != nil {
		t.Fatalf("PlanInstall error: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := plan.Apply(ctx, &testReporter{}); err == nil {
		t.Fatal("Apply error = nil, want context canceled")
	}
	if len(env.exec.recordedRuns()) != 0 {
		t.Errorf("canceled apply executed commands: %+v", env.exec.recordedRuns())
	}
}
