package golang

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
)

func TestDetectManagedAndPathActive(t *testing.T) {
	fake := &fakeExecutor{}
	rt := newTestRuntime(t, fake, nil)
	rt.GOOS = "windows"

	root12410 := filepath.Join(managedRoot(rt), "1.24.10")
	writeTestFile(t, filepath.Join(root12410, "bin", "go.exe"), "go12410")
	writeTestFile(t, filepath.Join(root12410, "VERSION"), "go1.24.10\n")

	root1242 := filepath.Join(managedRoot(rt), "1.24.2")
	writeTestFile(t, filepath.Join(root1242, "bin", "go.exe"), "go1242")
	writeTestFile(t, filepath.Join(root1242, "bin", "gofmt.exe"), "gofmt1242")
	writeTestFile(t, filepath.Join(root1242, "VERSION"), "go1.24.2\n")

	root1235 := filepath.Join(managedRoot(rt), "1.23.5")
	writeTestFile(t, filepath.Join(root1235, "bin", "go.exe"), "go1235")
	exe1235 := filepath.Join(root1235, "bin", "go.exe")

	exe1242 := filepath.Join(root1242, "bin", "go.exe")
	fake.paths = map[string]string{"go": exe1242}

	gopath := filepath.Join(t.TempDir(), "gopath")
	envValues := map[string]string{
		"GOROOT":     root1242,
		"GOPATH":     gopath,
		"GOMODCACHE": filepath.Join(gopath, "pkg", "mod"),
		"GOCACHE":    filepath.Join(t.TempDir(), "go-build"),
		"GOBIN":      filepath.Join(gopath, "bin"),
		"GOPROXY":    "https://goproxy.cn,direct",
		"GOSUMDB":    "sum.golang.google.cn",
		"GOENV":      filepath.Join(t.TempDir(), "env"),
		"GOVERSION":  "go1.24.2",
		"GOOS":       "windows", // ignored extra key
	}
	fake.runFn = func(ctx context.Context, req core.ExecRequest) (core.ExecResult, error) {
		switch {
		case req.Command == exe1235 && len(req.Args) == 1 && req.Args[0] == "version":
			// Non-zero exit must still be parsed for its version output.
			return core.ExecResult{Stdout: "go version go1.23.5 windows/amd64\n", ExitCode: 1}, errors.New("exit status 1")
		case req.Command == exe1242 && len(req.Args) == 2 && req.Args[0] == "env" && req.Args[1] == "-json":
			return core.ExecResult{Stdout: goEnvJSON(t, envValues), ExitCode: 1}, errors.New("exit status 1")
		default:
			return core.ExecResult{ExitCode: 1}, errors.New("unexpected command")
		}
	}

	p := &Provider{}
	det, err := p.Detect(context.Background(), rt)
	if err != nil {
		t.Fatalf("Detect: %v", err)
	}
	if !det.Found {
		t.Fatal("Found = false, want true")
	}
	if det.Provider != "go" {
		t.Fatalf("Provider = %q, want go", det.Provider)
	}
	if !det.ScannedAt.Equal(rt.NowTime()) {
		t.Fatalf("ScannedAt = %v, want %v", det.ScannedAt, rt.NowTime())
	}
	if len(det.Installations) != 3 {
		t.Fatalf("installations = %+v, want 3", det.Installations)
	}
	wantOrder := []string{"1.24.10", "1.24.2", "1.23.5"}
	for i, want := range wantOrder {
		if det.Installations[i].Version != want {
			t.Errorf("installation[%d].Version = %q, want %q", i, det.Installations[i].Version, want)
		}
	}

	active := det.Installations[1]
	if active.ID != core.InstallationID("go", core.CanonicalPath(root1242)) {
		t.Errorf("active ID = %q, want %q", active.ID, core.InstallationID("go", core.CanonicalPath(root1242)))
	}
	if det.ActiveID != active.ID {
		t.Errorf("ActiveID = %q, want %q", det.ActiveID, active.ID)
	}
	if !active.Active {
		t.Error("PATH-resolved managed installation must be Active")
	}
	if active.Source != "managed" || !active.Managed {
		t.Errorf("active source/managed = (%q, %v), want (managed, true)", active.Source, active.Managed)
	}
	if active.Path != root1242 || active.Executable != exe1242 {
		t.Errorf("active paths = (%q, %q)", active.Path, active.Executable)
	}
	if active.RawVersion != "go1.24.2" || active.Name != "Go 1.24.2" {
		t.Errorf("active raw/name = (%q, %q)", active.RawVersion, active.Name)
	}
	if active.Activation == nil || len(active.Activation.PathDirs) != 1 || active.Activation.PathDirs[0] != filepath.Join(root1242, "bin") {
		t.Fatalf("active Activation.PathDirs = %+v", active.Activation)
	}
	if active.Activation.Env["GOROOT"] != root1242 {
		t.Errorf("active Activation GOROOT = %q, want %q", active.Activation.Env["GOROOT"], root1242)
	}
	for _, key := range []string{"GOROOT", "GOPATH", "GOMODCACHE", "GOCACHE", "GOBIN", "GOPROXY", "GOSUMDB", "GOENV", "GOVERSION"} {
		if active.Details[key] != envValues[key] {
			t.Errorf("active Details[%s] = %q, want %q", key, active.Details[key], envValues[key])
		}
		if det.Details[key] != envValues[key] {
			t.Errorf("detection Details[%s] = %q, want %q", key, det.Details[key], envValues[key])
		}
	}
	if _, exists := det.Details["GOOS"]; exists {
		t.Error("Details should only include the documented go env keys")
	}

	for i, inst := range det.Installations {
		if i == 1 {
			continue
		}
		if inst.Active {
			t.Errorf("installation[%d] (%s) marked Active unexpectedly", i, inst.Version)
		}
		if inst.Source != "managed" || !inst.Managed {
			t.Errorf("installation[%d] source/managed = (%q, %v)", i, inst.Source, inst.Managed)
		}
		if inst.Activation == nil || inst.Activation.Env["GOROOT"] != inst.Path {
			t.Errorf("installation[%d] activation = %+v", i, inst.Activation)
		}
		if len(inst.Details) != 0 {
			t.Errorf("installation[%d] unexpectedly has details: %+v", i, inst.Details)
		}
	}
	if det.Installations[2].Activation == nil || det.Installations[2].Activation.Env["GOROOT"] != root1235 {
		t.Errorf("1.23.5 activation = %+v", det.Installations[2].Activation)
	}

	if len(det.Tools) != 1 {
		t.Fatalf("Tools = %+v, want 1 gofmt", det.Tools)
	}
	tool := det.Tools[0]
	if tool.ID != "gofmt" || tool.Name != "gofmt" || tool.Kind != "formatter" || tool.Provider != "go" {
		t.Errorf("Tool identity = %+v", tool)
	}
	if tool.Path != filepath.Join(root1242, "bin", "gofmt.exe") || tool.Version != "1.24.2" {
		t.Errorf("Tool path/version = (%q, %q)", tool.Path, tool.Version)
	}

	calls := fake.Calls()
	envCalls, versionCalls := 0, 0
	for _, call := range calls {
		if len(call.Args) == 2 && call.Args[0] == "env" && call.Args[1] == "-json" {
			envCalls++
			if call.Timeout <= 0 || call.Timeout > 10*time.Second {
				t.Errorf("env probe timeout = %v, want 0 < t <= 10s", call.Timeout)
			}
			if call.Command != exe1242 {
				t.Errorf("env probe command = %q, want active exe %q", call.Command, exe1242)
			}
		}
		if len(call.Args) == 1 && call.Args[0] == "version" {
			versionCalls++
			if call.Command != exe1235 {
				t.Errorf("version probe command = %q, want %q", call.Command, exe1235)
			}
			if call.Timeout <= 0 || call.Timeout > 10*time.Second {
				t.Errorf("version probe timeout = %v", call.Timeout)
			}
		}
	}
	if envCalls != 1 {
		t.Errorf("env -json calls = %d, want exactly 1 (calls: %+v)", envCalls, calls)
	}
	if versionCalls != 1 {
		t.Errorf("version calls = %d, want 1 (only for dir without VERSION)", versionCalls)
	}
	lookups := fake.Lookups()
	if len(lookups) != 1 || lookups[0] != "go" {
		t.Errorf("LookPath calls = %v, want [go]", lookups)
	}
}

func TestDetectSystemPathGorootCommonAndDedupe(t *testing.T) {
	fake := &fakeExecutor{}
	rt := newTestRuntime(t, fake, nil)
	rt.GOOS = "windows"

	pathRoot := filepath.Join(t.TempDir(), "syspath", "go")
	pathExe := filepath.Join(pathRoot, "bin", "go.exe")
	writeTestFile(t, pathExe, "path-go")
	writeTestFile(t, filepath.Join(pathRoot, "bin", "gofmt.exe"), "path-gofmt")
	writeTestFile(t, filepath.Join(pathRoot, "VERSION"), "go1.24.2\n")

	gorootExtra := filepath.Join(t.TempDir(), "extra-go")
	writeTestFile(t, filepath.Join(gorootExtra, "bin", "go.exe"), "extra-go")
	writeTestFile(t, filepath.Join(gorootExtra, "VERSION"), "go1.21.0\n")

	programFiles := t.TempDir()
	pfGoRoot := filepath.Join(programFiles, "Go")
	writeTestFile(t, filepath.Join(pfGoRoot, "bin", "go.exe"), "pf-go")
	writeTestFile(t, filepath.Join(pfGoRoot, "VERSION"), "go1.23.5\n")

	homeGoRoot := filepath.Join(rt.Paths.Home, "go")
	writeTestFile(t, filepath.Join(homeGoRoot, "bin", "go.exe"), "home-go")
	writeTestFile(t, filepath.Join(homeGoRoot, "VERSION"), "go1.22.1\n")

	setEnvOverrides(rt, map[string]string{
		"ProgramFiles": programFiles,
		"GOROOT":       pathRoot + string(os.PathListSeparator) + gorootExtra,
	})
	fake.paths = map[string]string{"go": pathExe}

	envValues := map[string]string{
		"GOROOT":     pathRoot,
		"GOPATH":     filepath.Join(rt.Paths.Home, "gopath"),
		"GOMODCACHE": filepath.Join(rt.Paths.Home, "gopath", "pkg", "mod"),
		"GOCACHE":    filepath.Join(t.TempDir(), "cache"),
		"GOBIN":      "",
		"GOPROXY":    "https://proxy.golang.org,direct",
		"GOSUMDB":    "sum.golang.org",
		"GOENV":      filepath.Join(t.TempDir(), "env"),
		"GOVERSION":  "go1.24.2",
	}
	fake.runFn = func(ctx context.Context, req core.ExecRequest) (core.ExecResult, error) {
		if core.SamePath(req.Command, pathExe) && len(req.Args) == 2 && req.Args[0] == "env" && req.Args[1] == "-json" {
			return core.ExecResult{Stdout: goEnvJSON(t, envValues)}, nil
		}
		return core.ExecResult{ExitCode: 1}, errors.New("unexpected command")
	}

	p := &Provider{}
	det, err := p.Detect(context.Background(), rt)
	if err != nil {
		t.Fatalf("Detect: %v", err)
	}
	if !det.Found {
		t.Fatal("Found = false, want true")
	}
	if len(det.Installations) != 4 {
		t.Fatalf("installations = %+v, want 4", det.Installations)
	}

	resolvedExe := pathExe
	if r, err := filepath.EvalSymlinks(pathExe); err == nil {
		resolvedExe = r
	}
	resolvedRoot := filepath.Dir(filepath.Dir(resolvedExe))

	pathInst := det.Installations[0]
	if pathInst.Source != "path" || pathInst.Managed {
		t.Errorf("PATH installation source/managed = (%q, %v), want (path, false)", pathInst.Source, pathInst.Managed)
	}
	if !pathInst.Active || det.ActiveID != pathInst.ID {
		t.Errorf("PATH installation active/ActiveID = (%v, %q vs %q)", pathInst.Active, det.ActiveID, pathInst.ID)
	}
	if !core.SamePath(pathInst.Path, pathRoot) || pathInst.Path != resolvedRoot {
		t.Errorf("PATH installation root = %q, want resolved %q", pathInst.Path, resolvedRoot)
	}
	if pathInst.Version != "1.24.2" {
		t.Errorf("PATH installation version = %q, want 1.24.2", pathInst.Version)
	}
	if pathInst.Activation == nil || pathInst.Activation.Env["GOROOT"] != resolvedRoot {
		t.Errorf("PATH installation activation = %+v", pathInst.Activation)
	}
	if len(pathInst.Details) == 0 || pathInst.Details["GOPROXY"] != envValues["GOPROXY"] {
		t.Errorf("PATH installation details = %+v", pathInst.Details)
	}

	wantSystem := []struct {
		root    string
		version string
	}{
		{gorootExtra, "1.21.0"},
		{pfGoRoot, "1.23.5"},
		{homeGoRoot, "1.22.1"},
	}
	for i, want := range wantSystem {
		inst := det.Installations[i+1]
		if inst.Source != "system" || inst.Managed {
			t.Errorf("installation[%d] source/managed = (%q, %v), want (system, false)", i+1, inst.Source, inst.Managed)
		}
		if inst.Active {
			t.Errorf("installation[%d] marked Active, only PATH go should be active", i+1)
		}
		if !core.SamePath(inst.Path, want.root) {
			t.Errorf("installation[%d].Path = %q, want %q", i+1, inst.Path, want.root)
		}
		if inst.Version != want.version {
			t.Errorf("installation[%d].Version = %q, want %q", i+1, inst.Version, want.version)
		}
		if inst.Activation == nil || len(inst.Activation.PathDirs) != 1 || !core.SamePath(inst.Activation.PathDirs[0], filepath.Join(want.root, "bin")) {
			t.Errorf("installation[%d].Activation = %+v", i+1, inst.Activation)
		}
	}
	// GOROOT listed the PATH root as well; it must be deduplicated.
	dupes := 0
	for _, inst := range det.Installations {
		if core.SamePath(inst.Path, pathRoot) {
			dupes++
		}
	}
	if dupes != 1 {
		t.Errorf("PATH/GOROOT root appears %d times, want 1", dupes)
	}

	if len(det.Tools) != 1 {
		t.Fatalf("Tools = %+v, want gofmt from PATH go", det.Tools)
	}
	if !core.SamePath(det.Tools[0].Path, filepath.Join(pathRoot, "bin", "gofmt.exe")) {
		t.Errorf("gofmt Path = %q", det.Tools[0].Path)
	}
	if det.Tools[0].Version != "1.24.2" {
		t.Errorf("gofmt Version = %q, want 1.24.2", det.Tools[0].Version)
	}

	envCalls := 0
	for _, call := range fake.Calls() {
		if len(call.Args) == 2 && call.Args[0] == "env" && call.Args[1] == "-json" {
			envCalls++
			if !core.SamePath(call.Command, pathExe) {
				t.Errorf("env probe command = %q, want PATH exe", call.Command)
			}
		} else {
			t.Errorf("unexpected command: %s %v", call.Command, call.Args)
		}
	}
	if envCalls != 1 {
		t.Errorf("env -json calls = %d, want 1", envCalls)
	}
}

func TestDetectSelectedManagedProbedWithoutPath(t *testing.T) {
	fake := &fakeExecutor{lookErr: errors.New("go not on PATH")}
	rt := newTestRuntime(t, fake, nil)
	rt.GOOS = "windows"

	root := filepath.Join(managedRoot(rt), "1.24.2")
	exe := filepath.Join(root, "bin", "go.exe")
	writeTestFile(t, exe, "go1242")
	writeTestFile(t, filepath.Join(root, "bin", "gofmt.exe"), "gofmt1242")
	writeTestFile(t, filepath.Join(root, "VERSION"), "go1.24.2\n")

	envValues := map[string]string{
		"GOROOT":     root,
		"GOPATH":     filepath.Join(t.TempDir(), "gp"),
		"GOMODCACHE": filepath.Join(t.TempDir(), "mod"),
		"GOCACHE":    filepath.Join(t.TempDir(), "cache"),
		"GOBIN":      "",
		"GOPROXY":    "direct",
		"GOSUMDB":    "off",
		"GOENV":      filepath.Join(t.TempDir(), "env"),
		"GOVERSION":  "go1.24.2",
	}
	fake.runFn = func(ctx context.Context, req core.ExecRequest) (core.ExecResult, error) {
		if req.Command == exe && len(req.Args) == 2 && req.Args[0] == "env" && req.Args[1] == "-json" {
			return core.ExecResult{Stdout: goEnvJSON(t, envValues)}, nil
		}
		return core.ExecResult{ExitCode: 1}, errors.New("unexpected command")
	}
	rt.SetSelected("go", domain.Installation{
		Provider: "go",
		Version:  "1.24.2",
		Path:     root,
		Source:   "managed",
		Managed:  true,
	})

	p := &Provider{}
	det, err := p.Detect(context.Background(), rt)
	if err != nil {
		t.Fatalf("Detect: %v", err)
	}
	if !det.Found || len(det.Installations) != 1 {
		t.Fatalf("detection = %+v, want one managed installation", det)
	}
	inst := det.Installations[0]
	if inst.Active {
		t.Error("selected but not on PATH installation must not be Active")
	}
	if det.ActiveID != "" {
		t.Errorf("ActiveID = %q, want empty", det.ActiveID)
	}
	if inst.Details["GOROOT"] != root || inst.Details["GOMODCACHE"] != envValues["GOMODCACHE"] {
		t.Errorf("selected installation details = %+v", inst.Details)
	}
	if det.Details["GOMODCACHE"] != envValues["GOMODCACHE"] {
		t.Errorf("detection details = %+v", det.Details)
	}
	if len(det.Tools) != 1 || det.Tools[0].Path != filepath.Join(root, "bin", "gofmt.exe") {
		t.Errorf("Tools = %+v", det.Tools)
	}
	calls := fake.Calls()
	if len(calls) != 1 || calls[0].Command != exe {
		t.Fatalf("calls = %+v, want one env probe on selected exe", calls)
	}
}

func TestDetectNoGoAndIncompleteManaged(t *testing.T) {
	fake := &fakeExecutor{lookErr: errors.New("go not found")}
	rt := newTestRuntime(t, fake, nil)
	rt.GOOS = "windows"

	p := &Provider{}
	det, err := p.Detect(context.Background(), rt)
	if err != nil {
		t.Fatalf("Detect: %v", err)
	}
	if det.Found {
		t.Fatal("Found = true, want false")
	}
	if det.Installations == nil || len(det.Installations) != 0 {
		t.Fatalf("Installations = %+v, want non-nil empty", det.Installations)
	}
	if det.ActiveID != "" {
		t.Errorf("ActiveID = %q, want empty", det.ActiveID)
	}
	if len(det.Details) != 0 {
		t.Errorf("Details = %+v, want empty", det.Details)
	}
	if len(fake.Calls()) != 0 {
		t.Errorf("no Go command should run, got %+v", fake.Calls())
	}
	if lookups := fake.Lookups(); len(lookups) != 1 || lookups[0] != "go" {
		t.Errorf("LookPath calls = %v, want [go]", lookups)
	}

	incomplete := filepath.Join(managedRoot(rt), "1.99.0")
	mkdirTest(t, filepath.Join(incomplete, "bin"))
	hidden := filepath.Join(managedRoot(rt), ".staging")
	writeTestFile(t, filepath.Join(hidden, "bin", "go.exe"), "hidden")

	det, err = p.Detect(context.Background(), rt)
	if err != nil {
		t.Fatalf("Detect with incomplete dir: %v", err)
	}
	if det.Found || len(det.Installations) != 0 {
		t.Fatalf("incomplete managed dir must be skipped: %+v", det.Installations)
	}
	if len(det.Issues) == 0 || !strings.Contains(det.Issues[0], incomplete) {
		t.Errorf("Issues = %v, want mention of %s", det.Issues, incomplete)
	}
}
