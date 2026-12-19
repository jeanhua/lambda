package golang

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jeanhua/lambda/internal/config"
	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
)

func TestConfigTargetsNoGo(t *testing.T) {
	fake := &fakeExecutor{lookErr: errors.New("go not found")}
	rt := newTestRuntime(t, fake, nil)
	targets, err := (&Provider{}).ConfigTargets(context.Background(), rt)
	if err != nil {
		t.Fatalf("ConfigTargets: %v", err)
	}
	if targets != nil {
		t.Fatalf("targets = %+v, want nil when no Go binary exists", targets)
	}
	if len(fake.Calls()) != 0 {
		t.Errorf("unexpected commands: %+v", fake.Calls())
	}
}

func TestConfigTargetsSelectedPriorityAndState(t *testing.T) {
	ctx := context.Background()
	base := tempDir(t)
	selectedExe := filepath.Join(base, "selected", "bin", "go.exe")
	writeTestFile(t, selectedExe, "selected-go")
	altExe := filepath.Join(base, "alt", "go.exe")
	goEnvFile := filepath.Join(base, "goenv")
	writeTestFile(t, goEnvFile, "")

	fake := &fakeExecutor{paths: map[string]string{"go": altExe}}
	fake.runFn = func(ctx context.Context, req core.ExecRequest) (core.ExecResult, error) {
		switch {
		case req.Command == selectedExe && len(req.Args) == 2 && req.Args[0] == "env" && req.Args[1] == "GOENV":
			return core.ExecResult{Stdout: goEnvFile + "\n"}, nil
		case req.Command == selectedExe && len(req.Args) == 9 && req.Args[0] == "env" && req.Args[1] == "-json":
			return core.ExecResult{Stdout: `{"GOPROXY":"https://goproxy.cn,direct","GOSUMDB":"sum.golang.google.cn","GOPRIVATE":"example.com/*"}`}, nil
		default:
			return core.ExecResult{ExitCode: 1}, errors.New("unexpected command")
		}
	}
	rt := newTestRuntime(t, fake, nil)
	rt.SetSelected("go", domain.Installation{
		ID:         "go:selected",
		Provider:   "go",
		Version:    "1.24.2",
		Path:       filepath.Dir(filepath.Dir(selectedExe)),
		Executable: selectedExe,
		Source:     "managed",
		Managed:    true,
	})

	targets, err := (&Provider{}).ConfigTargets(ctx, rt)
	if err != nil {
		t.Fatalf("ConfigTargets: %v", err)
	}
	if len(targets) != 1 {
		t.Fatalf("targets len = %d, want 1", len(targets))
	}
	if lookups := fake.Lookups(); len(lookups) != 0 {
		t.Errorf("LookPath calls = %v, want none when selected executable exists", lookups)
	}
	tgt := targets[0]
	if tgt.Info.ID != config.TargetGoEnv || tgt.Info.Provider != "go" {
		t.Errorf("target Info = (%q, %q)", tgt.Info.ID, tgt.Info.Provider)
	}
	if tgt.Info.Name == "" || !containsHan(tgt.Info.Name) {
		t.Errorf("target Name = %q, want Chinese label", tgt.Info.Name)
	}
	if tgt.Info.Path != goEnvFile {
		t.Errorf("target Path = %q, want %q", tgt.Info.Path, goEnvFile)
	}
	if tgt.Read == nil || tgt.PlanWrite == nil || tgt.Test == nil {
		t.Fatal("config target callbacks must be populated")
	}

	calls := fake.Calls()
	if len(calls) == 0 {
		t.Fatal("expected go env GOENV probe during target construction")
	}
	first := calls[0]
	if first.Command != selectedExe {
		t.Errorf("GOENV probe command = %q, want selected %q", first.Command, selectedExe)
	}
	if len(first.Args) != 2 || first.Args[0] != "env" || first.Args[1] != "GOENV" {
		t.Errorf("GOENV probe args = %v", first.Args)
	}
	if first.Timeout != 8*time.Second {
		t.Errorf("GOENV probe timeout = %v, want 8s (passed through runner)", first.Timeout)
	}

	state, err := tgt.State(ctx)
	if err != nil {
		t.Fatalf("target.State: %v", err)
	}
	if !state.Exists {
		t.Error("state.Exists = false, want true (GOENV file exists)")
	}
	wantValues := map[string]string{
		"GOPROXY":   "https://goproxy.cn,direct",
		"GOSUMDB":   "sum.golang.google.cn",
		"GOPRIVATE": "example.com/*",
	}
	for k, want := range wantValues {
		if state.Values[k] != want {
			t.Errorf("state.Values[%s] = %q, want %q", k, state.Values[k], want)
		}
	}

	jsonCallFound := false
	for _, call := range fake.Calls() {
		if call.Command == selectedExe && len(call.Args) == 9 && call.Args[0] == "env" && call.Args[1] == "-json" {
			jsonCallFound = true
			if call.Timeout != 10*time.Second {
				t.Errorf("go env -json timeout = %v, want 10s", call.Timeout)
			}
			wantArgs := []string{"GOPROXY", "GOSUMDB", "GOPRIVATE", "GOPATH", "GOBIN", "GOCACHE", "GOMODCACHE"}
			for i, key := range wantArgs {
				if call.Args[2+i] != key {
					t.Errorf("unexpected env args: %v", call.Args)
					break
				}
			}
		}
	}
	if !jsonCallFound {
		t.Errorf("expected go env -json call on selected binary; calls = %+v", fake.Calls())
	}
}

func TestConfigTargetsFallbackOrder(t *testing.T) {
	t.Run("selected file missing falls back to PATH", func(t *testing.T) {
		altExe := "/fake/path/go"
		fake := &fakeExecutor{paths: map[string]string{"go": altExe}}
		fake.runFn = func(ctx context.Context, req core.ExecRequest) (core.ExecResult, error) {
			return core.ExecResult{ExitCode: 1}, errors.New("go env failed")
		}
		rt := newTestRuntime(t, fake, nil)
		missingExe := filepath.Join(tempDir(t), "missing", "bin", "go.exe")
		rt.SetSelected("go", domain.Installation{
			ID:         "go:missing",
			Provider:   "go",
			Version:    "1.24.2",
			Path:       filepath.Dir(filepath.Dir(missingExe)),
			Executable: missingExe,
			Source:     "managed",
			Managed:    true,
		})
		targets, err := (&Provider{}).ConfigTargets(context.Background(), rt)
		if err != nil {
			t.Fatalf("ConfigTargets: %v", err)
		}
		if len(targets) != 1 {
			t.Fatalf("targets len = %d, want 1", len(targets))
		}
		calls := fake.Calls()
		if len(calls) == 0 || calls[0].Command != altExe {
			t.Fatalf("calls = %+v, want PATH binary %q", calls, altExe)
		}
		if lookups := fake.Lookups(); len(lookups) != 1 || lookups[0] != "go" {
			t.Errorf("LookPath calls = %v, want [go]", lookups)
		}
	})

	t.Run("PATH missing falls back to newest managed", func(t *testing.T) {
		fake := &fakeExecutor{lookErr: errors.New("go not found")}
		fake.runFn = func(ctx context.Context, req core.ExecRequest) (core.ExecResult, error) {
			return core.ExecResult{ExitCode: 1}, errors.New("go env failed")
		}
		rt := newTestRuntime(t, fake, nil)
		root := managedRoot(rt)
		for _, version := range []string{"1.23.5", "1.24.2"} {
			dir := filepath.Join(root, version)
			writeTestFile(t, filepath.Join(dir, "bin", "go.exe"), "go-"+version)
			writeTestFile(t, filepath.Join(dir, "VERSION"), "go"+version+"\n")
		}
		newest := filepath.Join(root, "1.25.0")
		writeTestFile(t, filepath.Join(newest, "bin", "go.exe"), "go-1.25.0") // no VERSION: name is used
		mkdirTest(t, filepath.Join(root, "1.99.0"))                           // no executable: ignored
		writeTestFile(t, filepath.Join(root, ".9.9.9", "bin", "go.exe"), "hidden")
		wantExe := filepath.Join(newest, "bin", "go.exe")

		targets, err := (&Provider{}).ConfigTargets(context.Background(), rt)
		if err != nil {
			t.Fatalf("ConfigTargets: %v", err)
		}
		if len(targets) != 1 {
			t.Fatalf("targets len = %d, want 1", len(targets))
		}
		calls := fake.Calls()
		if len(calls) == 0 || calls[0].Command != wantExe {
			t.Fatalf("calls = %+v, want newest managed binary %q", calls, wantExe)
		}
	})
}

func TestCommandRunnerMergesEnvAndDefaultTimeout(t *testing.T) {
	fake := &fakeExecutor{}
	fake.runFn = func(ctx context.Context, req core.ExecRequest) (core.ExecResult, error) {
		return core.ExecResult{Stdout: "out", Stderr: "err"}, nil
	}
	rt := newTestRuntime(t, fake, nil)
	runner := newCommandRunner(rt)

	stdout, stderr, err := runner(context.Background(), "go", []string{"env", "-json", "GOPROXY"},
		map[string]string{"GOPROXY": "https://example.invalid", "LAMBDA_TEST_MARKER": "1"}, 0)
	if err != nil || stdout != "out" || stderr != "err" {
		t.Fatalf("runner = (%q, %q, %v)", stdout, stderr, err)
	}
	calls := fake.Calls()
	if len(calls) != 1 {
		t.Fatalf("calls len = %d, want 1", len(calls))
	}
	req := calls[0]
	if req.Command != "go" {
		t.Errorf("Command = %q, want go", req.Command)
	}
	if len(req.Args) != 3 || req.Args[0] != "env" || req.Args[1] != "-json" || req.Args[2] != "GOPROXY" {
		t.Errorf("Args = %v", req.Args)
	}
	if req.Timeout != defaultRunnerTimeout {
		t.Errorf("Timeout = %v, want default %v", req.Timeout, defaultRunnerTimeout)
	}
	if len(req.Env) == 0 {
		t.Fatal("Env must be populated when env map is non-empty")
	}
	if !envHasPair(req.Env, "LAMBDA_TEST_MARKER", "1") {
		t.Errorf("Env missing merged marker: %v", req.Env)
	}
	if !envHasPair(req.Env, "GOPROXY", "https://example.invalid") {
		t.Errorf("Env missing merged GOPROXY: %v", req.Env)
	}
	goproxyCount := 0
	for _, kv := range req.Env {
		if strings.HasPrefix(kv, "GOPROXY=") {
			goproxyCount++
		}
	}
	if goproxyCount != 1 {
		t.Errorf("GOPROXY appears %d times in merged env, want 1", goproxyCount)
	}

	rt.SetOverrides(nil)
	if _, _, err := runner(context.Background(), "go", nil, nil, 7*time.Second); err != nil {
		t.Fatalf("runner explicit timeout: %v", err)
	}
	calls = fake.Calls()
	req2 := calls[len(calls)-1]
	if req2.Timeout != 7*time.Second {
		t.Errorf("explicit timeout = %v, want 7s", req2.Timeout)
	}
	if len(req2.Env) != 0 {
		t.Errorf("Env = %v, want empty when env map is empty and no overlay exists", req2.Env)
	}

	overlayGopath := filepath.Join(t.TempDir(), "overlay-go")
	rt.SetOverrides(map[string]string{"GOPATH": overlayGopath})
	if _, _, err := runner(context.Background(), "go", []string{"env", "GOPATH"}, nil, time.Second); err != nil {
		t.Fatalf("runner overlay: %v", err)
	}
	calls = fake.Calls()
	req3 := calls[len(calls)-1]
	if !envHasPair(req3.Env, "GOPATH", overlayGopath) {
		t.Errorf("Env missing runtime overlay GOPATH: %v", req3.Env)
	}
}

func envHasPair(env []string, key, value string) bool {
	prefix := key + "="
	for _, kv := range env {
		if strings.HasPrefix(kv, prefix) && strings.TrimPrefix(kv, prefix) == value {
			return true
		}
	}
	return false
}

func TestStorageLocationsNoGoDefaults(t *testing.T) {
	ctx := context.Background()
	fake := &fakeExecutor{lookErr: errors.New("go not found")}
	rt := newTestRuntime(t, fake, nil)
	localAppData := filepath.Join(tempDir(t), "localappdata")
	setEnvOverrides(rt, map[string]string{"LOCALAPPDATA": localAppData})

	modDir := filepath.Join(rt.Paths.Home, "go", "pkg", "mod")
	buildDir := filepath.Join(localAppData, "go-build")
	toolsDir := filepath.Join(rt.Paths.Home, "go", "bin")
	mkdirTest(t, modDir)
	mkdirTest(t, buildDir)

	locs, err := (&Provider{}).StorageLocations(ctx, rt)
	if err != nil {
		t.Fatalf("StorageLocations: %v", err)
	}
	if len(locs) != 3 {
		t.Fatalf("locations len = %d, want 3: %+v", len(locs), locs)
	}

	mod := locs[0]
	if mod.ID != core.LocationID("go", "cache", core.CanonicalPath(modDir)) {
		t.Errorf("mod ID = %q", mod.ID)
	}
	if mod.Provider != "go" || mod.Kind != "cache" || mod.Name != "Go 模块缓存" || mod.Path != modDir {
		t.Errorf("mod location = %+v", mod)
	}
	if !mod.Cleanable || !mod.Relocatable || mod.RelocateKind != "go.modcache" || mod.Risk != "medium" || !mod.Exists {
		t.Errorf("mod flags = %+v", mod)
	}
	if !containsHan(mod.Description) {
		t.Errorf("mod Description = %q", mod.Description)
	}

	build := locs[1]
	if build.ID != core.LocationID("go", "cache", core.CanonicalPath(buildDir)) {
		t.Errorf("build ID = %q", build.ID)
	}
	if build.Provider != "go" || build.Kind != "cache" || build.Name != "Go 构建缓存" || build.Path != buildDir {
		t.Errorf("build location = %+v", build)
	}
	if !build.Cleanable || !build.Relocatable || build.RelocateKind != "go.cache" || build.Risk != "low" || !build.Exists {
		t.Errorf("build flags = %+v", build)
	}

	tools := locs[2]
	if tools.ID != core.LocationID("go", "tools", core.CanonicalPath(toolsDir)) {
		t.Errorf("tools ID = %q", tools.ID)
	}
	if tools.Provider != "go" || tools.Kind != "tools" || tools.Name != "Go 工具二进制" || tools.Path != toolsDir {
		t.Errorf("tools location = %+v", tools)
	}
	if tools.Cleanable || !tools.Relocatable || tools.RelocateKind != "go.gobin" || tools.Exists {
		t.Errorf("tools flags = %+v, want non-cleanable, relocatable, non-existing", tools)
	}
	if len(fake.Calls()) != 0 {
		t.Errorf("no go command should run without a binary, got %+v", fake.Calls())
	}
}

func TestStorageLocationsFromGoEnv(t *testing.T) {
	ctx := context.Background()

	t.Run("uses go env -json output", func(t *testing.T) {
		tmp := tempDir(t)
		exe := filepath.Join(tmp, "go.exe")
		modDir := filepath.Join(tmp, "modcache")
		buildDir := filepath.Join(tmp, "buildcache")
		gopath := filepath.Join(tmp, "gopath")
		gobin := filepath.Join(tmp, "gobin")
		mkdirTest(t, modDir)
		mkdirTest(t, buildDir)
		mkdirTest(t, gobin)

		fake := &fakeExecutor{paths: map[string]string{"go": exe}}
		fake.runFn = func(ctx context.Context, req core.ExecRequest) (core.ExecResult, error) {
			if req.Command != exe {
				return core.ExecResult{ExitCode: 1}, errors.New("wrong binary")
			}
			wantArgs := []string{"env", "-json", "GOMODCACHE", "GOCACHE", "GOPATH", "GOBIN"}
			if len(req.Args) != len(wantArgs) {
				return core.ExecResult{ExitCode: 1}, errors.New("wrong args")
			}
			for i := range wantArgs {
				if req.Args[i] != wantArgs[i] {
					return core.ExecResult{ExitCode: 1}, errors.New("wrong args")
				}
			}
			jsonOut := goEnvJSON(t, map[string]string{
				"GOMODCACHE": modDir,
				"GOCACHE":    buildDir,
				"GOPATH":     gopath,
				"GOBIN":      gobin,
			})
			// Non-zero exit with valid stdout JSON must still be used.
			return core.ExecResult{Stdout: jsonOut, ExitCode: 1}, errors.New("exit status 1")
		}
		rt := newTestRuntime(t, fake, nil)

		locs, err := (&Provider{}).StorageLocations(ctx, rt)
		if err != nil {
			t.Fatalf("StorageLocations: %v", err)
		}
		if len(locs) != 3 {
			t.Fatalf("locations len = %d, want 3", len(locs))
		}
		if locs[0].Path != modDir || !locs[0].Exists {
			t.Errorf("mod location = %+v, want path %s exists", locs[0], modDir)
		}
		if locs[1].Path != buildDir || !locs[1].Exists {
			t.Errorf("build location = %+v, want path %s exists", locs[1], buildDir)
		}
		if locs[2].Path != gobin || !locs[2].Exists || locs[2].Cleanable {
			t.Errorf("tools location = %+v, want GOBIN %s exists", locs[2], gobin)
		}
		if locs[0].ID != core.LocationID("go", "cache", core.CanonicalPath(modDir)) ||
			locs[1].ID != core.LocationID("go", "cache", core.CanonicalPath(buildDir)) ||
			locs[2].ID != core.LocationID("go", "tools", core.CanonicalPath(gobin)) {
			t.Errorf("location IDs do not match LocationID formula: %+v", locs)
		}
		calls := fake.Calls()
		if len(calls) != 1 {
			t.Fatalf("calls len = %d, want 1", len(calls))
		}
		if calls[0].Timeout != envProbeTimeout {
			t.Errorf("probe timeout = %v, want %v", calls[0].Timeout, envProbeTimeout)
		}
	})

	t.Run("empty GOBIN falls back to first GOPATH bin", func(t *testing.T) {
		tmp := tempDir(t)
		exe := filepath.Join(tmp, "go.exe")
		modDir := filepath.Join(tmp, "mod")
		buildDir := filepath.Join(tmp, "build")
		gopathA := filepath.Join(tmp, "gopath-a")
		gopathB := filepath.Join(tmp, "gopath-b")
		binA := filepath.Join(gopathA, "bin")
		mkdirTest(t, modDir)
		mkdirTest(t, buildDir)
		mkdirTest(t, binA)

		fake := &fakeExecutor{paths: map[string]string{"go": exe}}
		fake.runFn = func(ctx context.Context, req core.ExecRequest) (core.ExecResult, error) {
			return core.ExecResult{Stdout: goEnvJSON(t, map[string]string{
				"GOMODCACHE": modDir,
				"GOCACHE":    buildDir,
				"GOPATH":     gopathA + string(os.PathListSeparator) + gopathB,
				"GOBIN":      "",
			})}, nil
		}
		rt := newTestRuntime(t, fake, nil)

		locs, err := (&Provider{}).StorageLocations(ctx, rt)
		if err != nil {
			t.Fatalf("StorageLocations: %v", err)
		}
		if locs[2].Path != binA || !locs[2].Exists {
			t.Errorf("tools location = %+v, want %s exists", locs[2], binA)
		}
		if locs[0].Path != modDir || locs[1].Path != buildDir {
			t.Errorf("cache paths = (%q, %q)", locs[0].Path, locs[1].Path)
		}
	})

	t.Run("probe failure falls back to defaults", func(t *testing.T) {
		fake := &fakeExecutor{paths: map[string]string{"go": "/fake/go"}}
		fake.runFn = func(ctx context.Context, req core.ExecRequest) (core.ExecResult, error) {
			return core.ExecResult{ExitCode: 1}, errors.New("go env failed")
		}
		rt := newTestRuntime(t, fake, nil)
		localAppData := filepath.Join(tempDir(t), "localappdata")
		setEnvOverrides(rt, map[string]string{"LOCALAPPDATA": localAppData})

		locs, err := (&Provider{}).StorageLocations(ctx, rt)
		if err != nil {
			t.Fatalf("StorageLocations: %v", err)
		}
		if locs[0].Path != filepath.Join(rt.Paths.Home, "go", "pkg", "mod") {
			t.Errorf("mod fallback path = %q", locs[0].Path)
		}
		if locs[1].Path != filepath.Join(localAppData, "go-build") {
			t.Errorf("build fallback path = %q", locs[1].Path)
		}
		if locs[2].Path != filepath.Join(rt.Paths.Home, "go", "bin") {
			t.Errorf("tools fallback path = %q", locs[2].Path)
		}
		if len(fake.Calls()) != 1 {
			t.Errorf("expected one go env probe, got %d", len(fake.Calls()))
		}
	})
}

func TestDefaultGoBuildCachePlatforms(t *testing.T) {
	rt := newTestRuntime(t, nil, nil)
	customLocal := filepath.Join(tempDir(t), "localappdata")
	customXDG := filepath.Join(tempDir(t), "xdgcache")
	setEnvOverrides(rt, map[string]string{"LOCALAPPDATA": customLocal, "XDG_CACHE_HOME": customXDG})

	rt.GOOS = "windows"
	if got, want := defaultGoBuildCache(rt), filepath.Join(customLocal, "go-build"); got != want {
		t.Errorf("windows default = %q, want %q", got, want)
	}
	setEnvOverrides(rt, map[string]string{"LOCALAPPDATA": ""})
	if got, want := defaultGoBuildCache(rt), filepath.Join(rt.Paths.Home, "AppData", "Local", "go-build"); got != want {
		t.Errorf("windows default without LOCALAPPDATA = %q, want %q", got, want)
	}

	rt.GOOS = "darwin"
	if got, want := defaultGoBuildCache(rt), filepath.Join(rt.Paths.Home, "Library", "Caches", "go-build"); got != want {
		t.Errorf("darwin default = %q, want %q", got, want)
	}

	rt.GOOS = "linux"
	if got, want := defaultGoBuildCache(rt), filepath.Join(customXDG, "go-build"); got != want {
		t.Errorf("linux XDG default = %q, want %q", got, want)
	}
	setEnvOverrides(rt, map[string]string{"XDG_CACHE_HOME": ""})
	if got, want := defaultGoBuildCache(rt), filepath.Join(rt.Paths.Home, ".cache", "go-build"); got != want {
		t.Errorf("linux fallback default = %q, want %q", got, want)
	}
}

func TestDiagnoseGOROOTMismatch(t *testing.T) {
	ctx := context.Background()
	base := tempDir(t)
	actual := filepath.Join(base, "go-actual")
	other := filepath.Join(base, "go-other")
	mkdirTest(t, actual)
	mkdirTest(t, other)
	gopath := filepath.Join(base, "gopath")
	mkdirTest(t, filepath.Join(gopath, "bin"))

	rt := newTestRuntime(t, nil, nil)
	setEnvOverrides(rt, map[string]string{"GOROOT": other, "GOPATH": gopath, "PATH": ""})
	det := domain.Detection{
		Provider: "go",
		Found:    true,
		Installations: []domain.Installation{{
			ID:      "go:active",
			Active:  true,
			Path:    actual,
			Details: map[string]string{"GOROOT": actual, "GOPATH": gopath},
		}},
		ActiveID: "go:active",
	}
	findings, err := (&Provider{}).Diagnose(ctx, rt, det)
	if err != nil {
		t.Fatalf("Diagnose: %v", err)
	}
	if len(findings) != 1 {
		t.Fatalf("findings = %+v, want 1", findings)
	}
	finding := findings[0]
	if finding.Severity != "warning" || finding.Provider != "go" {
		t.Errorf("finding severity/provider = (%q, %q)", finding.Severity, finding.Provider)
	}
	if !strings.Contains(finding.Title, "GOROOT") || !containsHan(finding.Title) {
		t.Errorf("finding Title = %q", finding.Title)
	}
	if !strings.Contains(finding.Detail, other) || !strings.Contains(finding.Detail, actual) {
		t.Errorf("finding Detail = %q, want both %q and %q", finding.Detail, other, actual)
	}
	if finding.Suggestion == "" || !containsHan(finding.Suggestion) {
		t.Errorf("finding Suggestion = %q", finding.Suggestion)
	}

	// Trailing separator on the same directory is not a mismatch.
	setEnvOverrides(rt, map[string]string{"GOROOT": actual + string(filepath.Separator)})
	findings, err = (&Provider{}).Diagnose(ctx, rt, det)
	if err != nil {
		t.Fatalf("Diagnose same GOROOT: %v", err)
	}
	if findings == nil || len(findings) != 0 {
		t.Errorf("findings for matching GOROOT = %+v, want non-nil empty", findings)
	}

	// No GOROOT env -> no mismatch warning.
	setEnvOverrides(rt, map[string]string{"GOROOT": ""})
	findings, err = (&Provider{}).Diagnose(ctx, rt, det)
	if err != nil || len(findings) != 0 {
		t.Errorf("findings with empty GOROOT = (%+v, %v), want empty", findings, err)
	}

	// ActiveID alone identifies the active installation.
	setEnvOverrides(rt, map[string]string{"GOROOT": other})
	det.ActiveID = "go:active"
	det.Installations[0].Active = false
	findings, err = (&Provider{}).Diagnose(ctx, rt, det)
	if err != nil || len(findings) != 1 || !strings.Contains(findings[0].Title, "GOROOT") {
		t.Errorf("findings via ActiveID = (%+v, %v), want GOROOT warning", findings, err)
	}

	// Detection.Details fallback when no installation carries details.
	detNoInst := domain.Detection{Provider: "go", Details: map[string]string{"GOROOT": actual, "GOPATH": gopath}}
	findings, err = (&Provider{}).Diagnose(ctx, rt, detNoInst)
	if err != nil || len(findings) != 1 || !strings.Contains(findings[0].Title, "GOROOT") {
		t.Errorf("findings via Detection.Details = (%+v, %v), want GOROOT warning", findings, err)
	}
}

func TestDiagnoseGOPATHBinNotOnPATH(t *testing.T) {
	ctx := context.Background()
	base := tempDir(t)
	gopath := filepath.Join(base, "gopath")
	binDir := filepath.Join(gopath, "bin")
	toolPath := filepath.Join(binDir, "mytool.exe")
	writeTestFile(t, toolPath, "tool")
	goRoot := filepath.Join(base, "go-root")
	mkdirTest(t, goRoot)

	rt := newTestRuntime(t, nil, nil)
	setEnvOverrides(rt, map[string]string{
		"GOROOT": goRoot,
		"GOPATH": gopath,
		"PATH":   filepath.Join(base, "elsewhere"),
	})
	det := domain.Detection{
		Provider: "go",
		Found:    true,
		ActiveID: "go:1",
		Installations: []domain.Installation{{
			ID:      "go:1",
			Active:  true,
			Path:    goRoot,
			Details: map[string]string{"GOROOT": goRoot, "GOPATH": gopath},
		}},
	}
	findings, err := (&Provider{}).Diagnose(ctx, rt, det)
	if err != nil {
		t.Fatalf("Diagnose: %v", err)
	}
	if len(findings) != 1 {
		t.Fatalf("findings = %+v, want 1", findings)
	}
	finding := findings[0]
	if finding.Severity != "warning" || finding.Provider != "go" {
		t.Errorf("finding severity/provider = (%q, %q)", finding.Severity, finding.Provider)
	}
	if !strings.Contains(finding.Title, "GOPATH/bin") || !containsHan(finding.Title) {
		t.Errorf("Title = %q", finding.Title)
	}
	if !strings.Contains(finding.Detail, binDir) {
		t.Errorf("Detail = %q, want mention of %s", finding.Detail, binDir)
	}
	if !strings.Contains(finding.Suggestion, binDir) {
		t.Errorf("Suggestion = %q, want mention of %s", finding.Suggestion, binDir)
	}
	if _, err := os.Stat(toolPath); err != nil {
		t.Errorf("diagnose mutated tool file: %v", err)
	}

	// Adding GOPATH/bin to PATH (with trailing separator) resolves the warning.
	setEnvOverrides(rt, map[string]string{
		"PATH": filepath.Join(base, "first") + string(os.PathListSeparator) + binDir + string(filepath.Separator),
	})
	findings, err = (&Provider{}).Diagnose(ctx, rt, det)
	if err != nil {
		t.Fatalf("Diagnose with PATH fixed: %v", err)
	}
	if len(findings) != 0 {
		t.Errorf("findings = %+v, want none when GOPATH/bin is on PATH", findings)
	}

	// Quoted PATH entries are normalized too.
	setEnvOverrides(rt, map[string]string{"PATH": `"` + binDir + `"`})
	findings, err = (&Provider{}).Diagnose(ctx, rt, det)
	if err != nil || len(findings) != 0 {
		t.Errorf("findings with quoted PATH = (%+v, %v), want none", findings, err)
	}

	// An empty (or directory-only) GOPATH/bin produces no warning.
	if err := os.Remove(toolPath); err != nil {
		t.Fatalf("remove tool: %v", err)
	}
	mkdirTest(t, filepath.Join(binDir, "subdir"))
	setEnvOverrides(rt, map[string]string{"PATH": filepath.Join(base, "elsewhere")})
	findings, err = (&Provider{}).Diagnose(ctx, rt, det)
	if err != nil || len(findings) != 0 {
		t.Errorf("findings with no binaries = (%+v, %v), want none", findings, err)
	}
}

func TestDiagnoseBothIssues(t *testing.T) {
	ctx := context.Background()
	base := tempDir(t)
	gopath := filepath.Join(base, "gopath")
	gopathBin := filepath.Join(gopath, "bin")
	writeTestFile(t, filepath.Join(gopathBin, "tool.exe"), "tool")
	actualRoot := filepath.Join(base, "actual-go")
	otherRoot := filepath.Join(base, "other-go")
	mkdirTest(t, actualRoot)
	mkdirTest(t, otherRoot)

	rt := newTestRuntime(t, nil, nil)
	setEnvOverrides(rt, map[string]string{
		"GOROOT": otherRoot,
		"GOPATH": gopath,
		"PATH":   filepath.Join(base, "somewhere"),
	})
	det := domain.Detection{
		Provider: "go",
		Found:    true,
		ActiveID: "go:1",
		Details:  map[string]string{"GOROOT": actualRoot, "GOPATH": gopath},
		Installations: []domain.Installation{{
			ID:      "go:1",
			Active:  true,
			Path:    actualRoot,
			Details: map[string]string{"GOROOT": actualRoot, "GOPATH": gopath},
		}},
	}
	findings, err := (&Provider{}).Diagnose(ctx, rt, det)
	if err != nil {
		t.Fatalf("Diagnose: %v", err)
	}
	if len(findings) != 2 {
		t.Fatalf("findings = %+v, want 2", findings)
	}
	ids := map[string]bool{}
	for _, f := range findings {
		if f.Severity != "warning" || f.Provider != "go" {
			t.Errorf("unexpected finding: %+v", f)
		}
		if f.ID == "" {
			t.Error("finding ID must be non-empty")
		}
		if ids[f.ID] {
			t.Errorf("duplicate finding ID %q", f.ID)
		}
		ids[f.ID] = true
	}
	if !ids["go.goroot-mismatch"] || !ids["go.gopath-bin-not-in-path"] {
		t.Errorf("finding IDs = %v", ids)
	}

	// Detection.Details provides GOPATH when no installation does.
	rt2 := newTestRuntime(t, nil, nil)
	setEnvOverrides(rt2, map[string]string{
		"GOROOT": "",
		"GOPATH": gopath,
		"PATH":   filepath.Join(base, "somewhere"),
	})
	det2 := domain.Detection{Provider: "go", Details: map[string]string{"GOPATH": gopath}}
	findings, err = (&Provider{}).Diagnose(ctx, rt2, det2)
	if err != nil || len(findings) != 1 || !strings.Contains(findings[0].Title, "GOPATH/bin") {
		t.Errorf("findings via Detection.Details GOPATH = (%+v, %v), want GOPATH/bin warning", findings, err)
	}
}

func TestResolveRelocationGoEnvKeys(t *testing.T) {
	ctx := context.Background()
	tmp := tempDir(t)
	exe := filepath.Join(tmp, "go.exe")
	gopath := filepath.Join(tmp, "gopath")
	modDir := filepath.Join(gopath, "pkg", "mod")
	buildDir := filepath.Join(tmp, "gocache")
	gobin := filepath.Join(tmp, "gobin")
	mkdirTest(t, gopath)
	mkdirTest(t, modDir)
	mkdirTest(t, buildDir)
	mkdirTest(t, gobin)

	fake := &fakeExecutor{paths: map[string]string{"go": exe}}
	gocache := buildDir
	fake.runFn = func(ctx context.Context, req core.ExecRequest) (core.ExecResult, error) {
		return core.ExecResult{Stdout: goEnvJSON(t, map[string]string{
			"GOMODCACHE": modDir,
			"GOCACHE":    gocache,
			"GOPATH":     gopath,
			"GOBIN":      gobin,
		})}, nil
	}
	rt := newTestRuntime(t, fake, nil)
	p := &Provider{}

	cases := []struct {
		key          string
		wantPath     string
		wantKind     string
		wantRelocate string
		wantName     string
	}{
		{"GOMODCACHE", modDir, "cache", "go.modcache", "Go 模块缓存"},
		{"GOCACHE", buildDir, "cache", "go.cache", "Go 构建缓存"},
		{"GOBIN", gobin, "tools", "go.gobin", "Go 工具二进制"},
		{"GOPATH", gopath, "workspace", "go.gopath", "Go 工作区（GOPATH）"},
		{"gopath", gopath, "workspace", "go.gopath", "Go 工作区（GOPATH）"},
	}
	for _, tc := range cases {
		loc, ok, err := p.ResolveRelocation(ctx, rt, tc.key)
		if err != nil || !ok {
			t.Fatalf("ResolveRelocation(%s) = (%+v, %v, %v)", tc.key, loc, ok, err)
		}
		if loc.Path != tc.wantPath || loc.Kind != tc.wantKind || loc.RelocateKind != tc.wantRelocate || loc.Name != tc.wantName {
			t.Errorf("ResolveRelocation(%s) = %+v", tc.key, loc)
		}
		if !loc.Relocatable || !loc.Exists || loc.Provider != "go" || loc.ID == "" {
			t.Errorf("ResolveRelocation(%s) flags = %+v", tc.key, loc)
		}
		if tc.key == "GOMODCACHE" || tc.key == "GOCACHE" {
			if !loc.Cleanable {
				t.Errorf("%s should stay cleanable", tc.key)
			}
		} else if loc.Cleanable {
			t.Errorf("%s must not be cleanable", tc.key)
		}
	}

	if _, ok, err := p.ResolveRelocation(ctx, rt, "GOROOT"); err != nil || ok {
		t.Errorf("ResolveRelocation(GOROOT) = (%v, %v), want unsupported", ok, err)
	}
	if _, _, err := p.ResolveRelocation(ctx, nil, "GOPATH"); err == nil {
		t.Errorf("ResolveRelocation with nil runtime should fail")
	}

	gocache = "off"
	if _, ok, err := p.ResolveRelocation(ctx, rt, "GOCACHE"); err == nil || ok || !strings.Contains(err.Error(), "off") {
		t.Errorf("ResolveRelocation(GOCACHE=off) = (%v, %v), want error", ok, err)
	}
}
