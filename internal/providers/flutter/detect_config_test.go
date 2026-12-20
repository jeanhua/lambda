package flutter

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jeanhua/lambda/internal/config"
	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
	"github.com/jeanhua/lambda/internal/planner"
)

func TestDetectManagedPathEnvAndScanDir(t *testing.T) {
	exec := &fakeExecutor{look: map[string]string{}}
	rt, paths := newTestRuntime(t, exec, nil)

	managedRootDir := filepath.Join(paths.ManagedDir, "flutter", "3.32.0")
	managedWrapper, managedDart := makeFlutterRoot(t, managedRootDir, "windows", "3.32.0", "3.8.1", true)

	pathRootDir := filepath.Join(t.TempDir(), "flutter-sdk")
	pathWrapper, pathDart := makeFlutterRoot(t, pathRootDir, "windows", "3.29.3", "3.7.0", true)
	exec.look["flutter"] = pathWrapper

	envRootDir := filepath.Join(t.TempDir(), "env-flutter")
	envWrapper, _ := makeFlutterRoot(t, envRootDir, "windows", "3.30.0", "3.7.3", false)
	_ = envWrapper

	scanParent := t.TempDir()
	customRootDir := filepath.Join(scanParent, "customFlutter")
	makeFlutterRoot(t, customRootDir, "windows", "3.27.4", "3.6.2", false)
	rt.SetScanDirs(map[string][]string{providerID: {scanParent}})

	ov := rt.Overrides()
	ov["FLUTTER_ROOT"] = envRootDir
	rt.SetOverrides(ov)

	p := NewWithBase("http://invalid.invalid/releases")
	det, err := p.Detect(context.Background(), rt)
	if err != nil {
		t.Fatalf("Detect: %v", err)
	}
	if !det.Found || len(det.Installations) != 4 {
		t.Fatalf("Found=%v installations=%d: %+v", det.Found, len(det.Installations), det.Installations)
	}
	if !det.ScannedAt.Equal(testNow) {
		t.Errorf("ScannedAt = %v", det.ScannedAt)
	}
	bySource := map[string]domain.Installation{}
	for _, inst := range det.Installations {
		bySource[inst.Source] = inst
		if inst.Provider != providerID || inst.ID == "" || inst.Activation == nil {
			t.Errorf("incomplete installation: %+v", inst)
		}
		if len(inst.Activation.PathDirs) != 1 || inst.Activation.PathDirs[0] != filepath.Join(inst.Path, "bin") {
			t.Errorf("activation = %+v", inst.Activation)
		}
	}
	managed := bySource[sourceManaged]
	if !managed.Managed || managed.Active || managed.Version != "3.32.0" || managed.Details["dartSdkVersion"] != "3.8.1" {
		t.Errorf("managed = %+v", managed)
	}
	if !core.SamePath(managed.Executable, managedWrapper) || !core.SamePath(managed.Path, managedRootDir) {
		t.Errorf("managed paths = %+v", managed)
	}
	_ = managedDart
	pathInst := bySource[sourcePath]
	if !pathInst.Active || pathInst.Managed || pathInst.Version != "3.29.3" || pathInst.Details["dartSdkVersion"] != "3.7.0" {
		t.Errorf("path = %+v", pathInst)
	}
	if det.ActiveID != pathInst.ID || det.ActiveID == "" {
		t.Errorf("ActiveID = %q, path ID = %q", det.ActiveID, pathInst.ID)
	}
	envInst := bySource[sourceFlutterRoot]
	if envInst.Version != "3.30.0" || envInst.Managed {
		t.Errorf("FLUTTER_ROOT inst = %+v", envInst)
	}
	customInst := bySource[sourceCustom]
	if customInst.Version != "3.27.4" {
		t.Errorf("custom inst = %+v", customInst)
	}
	if det.Details["pathFlutter"] == "" || det.Details["pathFlutterRoot"] == "" {
		t.Errorf("pth details = %+v", det.Details)
	}
	if det.Details["flutterRoot"] != envRootDir || det.Details["flutterRootValid"] != "true" {
		t.Errorf("flutter root details = %+v", det.Details)
	}
	if det.Details["activeVersion"] != "3.29.3" || det.Details["dartVersion"] != "3.7.0" {
		t.Errorf("version details = %+v", det.Details)
	}
	wantPubCache := filepath.Join(paths.Home, "AppData", "Local", "Pub", "Cache")
	if det.Details["pubCache"] != wantPubCache {
		t.Errorf("pubCache = %q, want %q", det.Details["pubCache"], wantPubCache)
	}
	if !containsString(det.Issues, "不一致") {
		t.Errorf("expected PATH/FLUTTER_ROOT mismatch issue: %v", det.Issues)
	}
	var dartTool, pubTool *domain.Tool
	for i := range det.Tools {
		switch det.Tools[i].ID {
		case "dart":
			dartTool = &det.Tools[i]
		case "pub":
			pubTool = &det.Tools[i]
		}
	}
	if dartTool == nil || pubTool == nil {
		t.Fatalf("tools = %+v", det.Tools)
	}
	if dartTool.Version != "3.7.0" || pubTool.Version != "3.7.0" {
		t.Errorf("tool versions = %+v / %+v", dartTool, pubTool)
	}
	if !core.SamePath(dartTool.Path, pathDart) {
		t.Errorf("dart tool path = %q, want %q", dartTool.Path, pathDart)
	}
	if pubTool.Kind != "package-manager" || pubTool.Provider != providerID {
		t.Errorf("pub tool = %+v", pubTool)
	}
}

func TestDetectVersionFallbackAndInvalidFlutterRoot(t *testing.T) {
	exec := &fakeExecutor{look: map[string]string{}}
	rt, paths := newTestRuntime(t, exec, nil)

	legacyDir := filepath.Join(paths.ManagedDir, "flutter", "3.24.5")
	wrapper := filepath.Join(legacyDir, "bin", "flutter.bat")
	writeTestFile(t, wrapper, "stub")
	writeTestFile(t, filepath.Join(legacyDir, "version"), "Flutter 3.24.5\n")

	unknownDir := filepath.Join(paths.ManagedDir, "flutter", "custom-build")
	writeTestFile(t, filepath.Join(unknownDir, "bin", "flutter.bat"), "stub")

	badRoot := filepath.Join(t.TempDir(), "missing-flutter")
	ov := rt.Overrides()
	ov["FLUTTER_ROOT"] = badRoot
	rt.SetOverrides(ov)

	p := NewWithBase("http://invalid.invalid/releases")
	det, err := p.Detect(context.Background(), rt)
	if err != nil {
		t.Fatalf("Detect: %v", err)
	}
	if len(det.Installations) != 2 {
		t.Fatalf("installations = %+v", det.Installations)
	}
	versions := map[string]bool{}
	for _, inst := range det.Installations {
		versions[inst.Version] = true
	}
	if !versions["3.24.5"] || !versions["未知"] {
		t.Fatalf("versions = %+v", versions)
	}
	if det.Details["flutterRootValid"] != "false" {
		t.Errorf("flutterRootValid = %q", det.Details["flutterRootValid"])
	}
	if !containsString(det.Issues, "FLUTTER_ROOT 指向的目录无效") {
		t.Errorf("issues = %v", det.Issues)
	}
	// No dart executable is present, so both tools are absent.
	if len(det.Tools) != 0 {
		t.Errorf("tools = %+v", det.Tools)
	}
}

func TestDetectFlutterRootBinDirAndNoRuntime(t *testing.T) {
	exec := &fakeExecutor{look: map[string]string{}}
	rt, _ := newTestRuntime(t, exec, nil)
	rootDir := filepath.Join(t.TempDir(), "sdk")
	makeFlutterRoot(t, rootDir, "windows", "3.32.0", "3.8.1", true)
	ov := rt.Overrides()
	ov["FLUTTER_ROOT"] = filepath.Join(rootDir, "bin")
	rt.SetOverrides(ov)
	p := NewWithBase("http://invalid.invalid/releases")
	det, err := p.Detect(context.Background(), rt)
	if err != nil {
		t.Fatalf("Detect: %v", err)
	}
	if len(det.Installations) != 1 || det.Installations[0].Source != sourceFlutterRoot {
		t.Fatalf("installations = %+v", det.Installations)
	}
	if det.Details["flutterRootValid"] != "true" {
		t.Fatalf("invalid bin FLUTTER_ROOT: %+v", det.Details)
	}
	detNil, err := p.Detect(context.Background(), nil)
	if err != nil || detNil.Error == "" || detNil.Found {
		t.Fatalf("nil runtime detection = %+v err=%v", detNil, err)
	}
}

func TestConfigTargetsPubMirror(t *testing.T) {
	exec := &fakeExecutor{look: map[string]string{}}
	rt, _ := newTestRuntime(t, exec, nil)
	rt.UserEnv = func(ctx context.Context, update core.UserEnvUpdate) ([]string, error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		ov := rt.Overrides()
		for _, k := range update.Unset {
			ov[k] = ""
		}
		for k, v := range update.Set {
			ov[k] = v
		}
		rt.SetOverrides(ov)
		return []string{"/fake/state.json"}, nil
	}
	p := NewWithBase("http://invalid.invalid/releases")
	targets, err := p.ConfigTargets(context.Background(), rt)
	if err != nil {
		t.Fatalf("ConfigTargets: %v", err)
	}
	if len(targets) != 1 {
		t.Fatalf("targets = %d, want 1", len(targets))
	}
	target := targets[0]
	if target.Info.ID != config.TargetPubMirror || target.Info.Provider != providerID || target.Info.Path != "" {
		t.Fatalf("target info = %+v", target.Info)
	}
	state, err := target.State(context.Background())
	if err != nil || state.ActivePreset != "official" || state.Exists {
		t.Fatalf("state = %+v err=%v", state, err)
	}
	desired, err := config.MergePreset(state.Values, target.Info.Presets, "flutter-io-cn", nil)
	if err != nil {
		t.Fatalf("MergePreset: %v", err)
	}
	plan, err := target.PlanWrite(context.Background(), desired)
	if err != nil {
		t.Fatalf("PlanWrite: %v", err)
	}
	if _, err := plan.Apply(context.Background(), planner.NopReporter{}); err != nil {
		t.Fatalf("apply: %v", err)
	}
	if rt.Getenv("PUB_HOSTED_URL") != "https://pub.flutter-io.cn" || rt.Getenv("FLUTTER_STORAGE_BASE_URL") != "https://storage.flutter-io.cn" {
		t.Fatalf("runtime env = %q / %q", rt.Getenv("PUB_HOSTED_URL"), rt.Getenv("FLUTTER_STORAGE_BASE_URL"))
	}
	state, err = target.State(context.Background())
	if err != nil || state.ActivePreset != "flutter-io-cn" || !state.Exists {
		t.Fatalf("state after apply = %+v err=%v", state, err)
	}
	if _, err := target.PlanWrite(context.Background(), state.Values); err == nil || !strings.Contains(err.Error(), "没有变化") {
		t.Fatalf("expected no-change error, got %v", err)
	}

	rt2, _ := newTestRuntime(t, exec, nil)
	targets2, err := p.ConfigTargets(context.Background(), rt2)
	if err != nil {
		t.Fatalf("ConfigTargets 2: %v", err)
	}
	if _, err := targets2[0].PlanWrite(context.Background(), desired); err == nil || !strings.Contains(err.Error(), "不支持自动更新用户环境变量") {
		t.Fatalf("expected updater error, got %v", err)
	}
	if _, err := p.ConfigTargets(context.Background(), nil); err == nil {
		t.Fatal("expected error for nil runtime")
	}
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := p.ConfigTargets(canceled, rt); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled ctx err = %v", err)
	}
}

func TestStorageAndRelocation(t *testing.T) {
	exec := &fakeExecutor{look: map[string]string{}}
	rt, paths := newTestRuntime(t, exec, nil)
	customCache := filepath.Join(t.TempDir(), "pub-cache")
	if err := os.MkdirAll(customCache, 0o755); err != nil {
		t.Fatal(err)
	}
	ov := rt.Overrides()
	ov["PUB_CACHE"] = customCache
	rt.SetOverrides(ov)

	p := NewWithBase("http://invalid.invalid/releases")
	locs, err := p.StorageLocations(context.Background(), rt)
	if err != nil {
		t.Fatalf("StorageLocations: %v", err)
	}
	if len(locs) != 1 {
		t.Fatalf("locations = %+v", locs)
	}
	loc := locs[0]
	if loc.Provider != providerID || loc.Kind != "cache" || loc.RelocateKind != "env:PUB_CACHE" || !loc.Cleanable || !loc.Relocatable || !loc.Exists {
		t.Errorf("location = %+v", loc)
	}
	if !core.SamePath(loc.Path, customCache) || !strings.HasPrefix(loc.ID, providerID+":cache:") {
		t.Errorf("location path/id = %+v", loc)
	}
	for _, key := range []string{"pubCache", "pub.cache", "PUB_CACHE", "pub_cache_dir"} {
		resolved, ok, err := p.ResolveRelocation(context.Background(), rt, key)
		if err != nil || !ok || !core.SamePath(resolved.Path, customCache) {
			t.Errorf("ResolveRelocation(%q) = %+v ok=%v err=%v", key, resolved, ok, err)
		}
	}
	if _, ok, err := p.ResolveRelocation(context.Background(), rt, "other"); err != nil || ok {
		t.Errorf("unknown key resolved: ok=%v err=%v", ok, err)
	}
	if _, _, err := p.ResolveRelocation(context.Background(), nil, "pubCache"); err == nil {
		t.Error("expected nil runtime error")
	}

	// Default paths on each platform.
	ov = rt.Overrides()
	ov["PUB_CACHE"] = ""
	local := filepath.Join(t.TempDir(), "LocalAppData")
	ov["LOCALAPPDATA"] = local
	rt.SetOverrides(ov)
	if got := pubCacheDir(rt); got != filepath.Join(local, "Pub", "Cache") {
		t.Errorf("windows default pub cache = %q", got)
	}
	rt.GOOS = "linux"
	if got := pubCacheDir(rt); got != filepath.Join(paths.Home, ".pub-cache") {
		t.Errorf("linux default pub cache = %q", got)
	}
	rt.GOOS = "darwin"
	if got := pubCacheDir(rt); got != filepath.Join(paths.Home, ".pub-cache") {
		t.Errorf("darwin default pub cache = %q", got)
	}
	if _, err := p.StorageLocations(context.Background(), nil); err == nil {
		t.Error("expected nil runtime storage error")
	}
	locs, err = p.StorageLocations(context.Background(), rt)
	if err != nil || len(locs) != 1 || locs[0].Exists {
		t.Errorf("default storage = %+v err=%v", locs, err)
	}
}

func TestDiagnoseFindings(t *testing.T) {
	exec := &fakeExecutor{look: map[string]string{}}
	rt, paths := newTestRuntime(t, exec, nil)
	p := NewWithBase("http://invalid.invalid/releases")

	// No Flutter at all.
	det, err := p.Detect(context.Background(), rt)
	if err != nil {
		t.Fatalf("Detect: %v", err)
	}
	findings, err := p.Diagnose(context.Background(), rt, det)
	if err != nil {
		t.Fatalf("Diagnose: %v", err)
	}
	if len(findings) != 1 || findings[0].ID != "flutter.not-found" || findings[0].Severity != "info" {
		t.Fatalf("not-found findings = %+v", findings)
	}

	// Invalid FLUTTER_ROOT.
	ov := rt.Overrides()
	ov["FLUTTER_ROOT"] = filepath.Join(t.TempDir(), "nope")
	rt.SetOverrides(ov)
	det, _ = p.Detect(context.Background(), rt)
	findings, _ = p.Diagnose(context.Background(), rt, det)
	foundInvalid := false
	for _, f := range findings {
		if f.ID == "flutter.flutter-root-invalid" && f.Severity == "warning" {
			foundInvalid = true
		}
	}
	if !foundInvalid {
		t.Fatalf("expected invalid FLUTTER_ROOT finding: %+v", findings)
	}

	// Found Flutter but bundled Dart SDK is missing.
	rootDir := filepath.Join(paths.ManagedDir, "flutter", "3.32.0")
	makeFlutterRoot(t, rootDir, "windows", "3.32.0", "3.8.1", false)
	ov = rt.Overrides()
	ov["FLUTTER_ROOT"] = ""
	rt.SetOverrides(ov)
	det, _ = p.Detect(context.Background(), rt)
	findings, _ = p.Diagnose(context.Background(), rt, det)
	foundMissingDart := false
	for _, f := range findings {
		if f.ID == "flutter.dart-missing" && f.Severity == "warning" {
			foundMissingDart = true
		}
	}
	if !foundMissingDart {
		t.Fatalf("expected dart-missing finding: %+v", findings)
	}

	// FLUTTER_ROOT valid but differs from PATH.
	envRoot := filepath.Join(t.TempDir(), "env-sdk")
	makeFlutterRoot(t, envRoot, "windows", "3.30.0", "3.7.3", true)
	ov = rt.Overrides()
	ov["FLUTTER_ROOT"] = envRoot
	rt.SetOverrides(ov)
	findings, err = p.Diagnose(context.Background(), rt, domain.Detection{
		Found: true,
		Details: map[string]string{
			"flutterRoot":      envRoot,
			"flutterRootValid": "true",
			"pathFlutterRoot":  rootDir,
		},
		Tools: []domain.Tool{{ID: "dart", Path: "dart"}},
	})
	if err != nil {
		t.Fatalf("Diagnose mismatch: %v", err)
	}
	foundMismatch := false
	for _, f := range findings {
		if f.ID == "flutter.flutter-root-mismatch" {
			foundMismatch = true
		}
	}
	if !foundMismatch {
		t.Fatalf("expected FLUTTER_ROOT mismatch finding: %+v", findings)
	}
}

func TestDiagnoseSelectedPathMismatchFix(t *testing.T) {
	exec := &fakeExecutor{look: map[string]string{}}
	rt, paths := newTestRuntime(t, exec, nil)
	oldRoot := filepath.Join(paths.ManagedDir, "flutter", "3.31.0")
	oldWrapper, _ := makeFlutterRoot(t, oldRoot, "windows", "3.31.0", "3.7.1", true)
	newRoot := filepath.Join(paths.ManagedDir, "flutter", "3.32.0")
	makeFlutterRoot(t, newRoot, "windows", "3.32.0", "3.8.1", true)
	exec.look["flutter"] = oldWrapper

	selected := domain.Installation{
		ID:       core.InstallationID(providerID, core.CanonicalPath(newRoot)),
		Provider: providerID,
		Name:     "Flutter 3.32.0",
		Version:  "3.32.0",
		Path:     newRoot,
		Managed:  true,
	}
	rt.SetSelected(providerID, selected)

	p := NewWithBase("http://invalid.invalid/releases")
	det, err := p.Detect(context.Background(), rt)
	if err != nil {
		t.Fatalf("Detect: %v", err)
	}
	findings, err := p.Diagnose(context.Background(), rt, det)
	if err != nil {
		t.Fatalf("Diagnose: %v", err)
	}
	var mismatch *domain.Finding
	for i := range findings {
		if findings[i].ID == "flutter.path-mismatch" {
			mismatch = &findings[i]
		}
	}
	if mismatch == nil {
		t.Fatalf("expected path-mismatch finding: %+v", findings)
	}
	if mismatch.Fix == nil || !mismatch.Fix.Automatic || mismatch.Fix.Kind != domain.FixKindActivate || mismatch.Fix.InstallationID != selected.ID {
		t.Fatalf("fix = %+v", mismatch.Fix)
	}

	// Once the runtime PATH overlay leads with the selected bin, the finding disappears.
	ov := rt.Overrides()
	ov["PATH"] = filepath.Join(newRoot, "bin")
	rt.SetOverrides(ov)
	findings, err = p.Diagnose(context.Background(), rt, det)
	if err != nil {
		t.Fatalf("Diagnose after overlay: %v", err)
	}
	for _, f := range findings {
		if f.ID == "flutter.path-mismatch" {
			t.Fatalf("unexpected path-mismatch after overlay: %+v", f)
		}
	}
	// Canceled context propagates.
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := p.Diagnose(canceled, rt, det); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled diagnose err = %v", err)
	}
	if _, err := p.Detect(canceled, rt); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled detect err = %v", err)
	}
}
