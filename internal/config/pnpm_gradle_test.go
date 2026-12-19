package config

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestChoosePNPMConfigFile(t *testing.T) {
	cases := []struct {
		name  string
		setup func(dir string)
		want  string
	}{
		{
			name:  "empty falls back to auth.ini",
			setup: func(string) {},
			want:  "auth.ini",
		},
		{
			name: "config.yaml with registry wins",
			setup: func(dir string) {
				writeTestFile(t, filepath.Join(dir, "config.yaml"), "registry: 'https://registry.npmmirror.com/'\n")
				writeTestFile(t, filepath.Join(dir, "auth.ini"), "registry=https://example.com/\n")
			},
			want: "config.yaml",
		},
		{
			name: "config.yaml without registry prefers existing auth.ini",
			setup: func(dir string) {
				writeTestFile(t, filepath.Join(dir, "config.yaml"), "storeDir: /tmp/store\n")
				writeTestFile(t, filepath.Join(dir, "auth.ini"), "registry=https://example.com/\n")
			},
			want: "auth.ini",
		},
		{
			name: "config.yaml only uses auth.ini for CLI compatibility",
			setup: func(dir string) {
				writeTestFile(t, filepath.Join(dir, "config.yaml"), "storeDir: /tmp/store\n")
			},
			want: "auth.ini",
		},
		{
			name: "legacy rc when only rc exists",
			setup: func(dir string) {
				writeTestFile(t, filepath.Join(dir, "rc"), "registry=https://example.com/\n")
			},
			want: "rc",
		},
		{
			name: "auth.ini beats legacy rc",
			setup: func(dir string) {
				writeTestFile(t, filepath.Join(dir, "auth.ini"), "registry=https://example.com/\n")
				writeTestFile(t, filepath.Join(dir, "rc"), "registry=https://legacy.example.com/\n")
			},
			want: "auth.ini",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			tc.setup(dir)
			got := ChoosePNPMConfigFile(dir)
			if filepath.Base(got) != tc.want {
				t.Errorf("ChoosePNPMConfigFile = %q, want base %q", got, tc.want)
			}
		})
	}
}

func TestChoosePNPMConfigFileForMajor(t *testing.T) {
	dir := t.TempDir()
	if got := filepath.Base(ChoosePNPMConfigFileForMajor(dir, 10)); got != "rc" {
		t.Errorf("pnpm 10 config file = %q, want rc", got)
	}
	if got := filepath.Base(ChoosePNPMConfigFileForMajor(dir, 12)); got != "auth.ini" {
		t.Errorf("pnpm 12 config file = %q, want auth.ini", got)
	}
	// A legacy pnpm version always edits rc even if modern files linger.
	writeTestFile(t, filepath.Join(dir, "config.yaml"), "registry: 'https://registry.npmmirror.com/'\n")
	if got := filepath.Base(ChoosePNPMConfigFileForMajor(dir, 10)); got != "rc" {
		t.Errorf("pnpm 10 config file with config.yaml = %q, want rc", got)
	}
	if got := filepath.Base(ChoosePNPMConfigFileForMajor(dir, 12)); got != "config.yaml" {
		t.Errorf("pnpm 12 config file with config.yaml = %q, want config.yaml", got)
	}
	if !PNPMConfigFilesExist(dir) {
		t.Error("PNPMConfigFilesExist should report true")
	}
	if PNPMConfigFilesExist(t.TempDir()) {
		t.Error("PNPMConfigFilesExist should report false for empty dir")
	}
}

func TestPNPMTargetBOM(t *testing.T) {
	ctx := context.Background()
	bom := "\xef\xbb\xbf"
	dir := t.TempDir()
	yamlPath := filepath.Join(dir, "config.yaml")
	writeTestFile(t, yamlPath, bom+"registry: 'https://registry.npmmirror.com/'\ncacheDir: /tmp/cache\n")
	if got := filepath.Base(ChoosePNPMConfigFile(dir)); got != "config.yaml" {
		t.Fatalf("ChoosePNPMConfigFile with BOM config.yaml = %q, want config.yaml", got)
	}
	target := NewPNPMTarget(yamlPath, nil)
	state, err := target.State(ctx)
	if err != nil {
		t.Fatalf("State: %v", err)
	}
	if state.Values["registry"] != "https://registry.npmmirror.com/" {
		t.Fatalf("BOM config.yaml registry = %q", state.Values["registry"])
	}
	desired, err := MergePreset(state.Values, target.Info.Presets, "official", nil)
	if err != nil {
		t.Fatalf("MergePreset: %v", err)
	}
	plan, err := target.PlanWrite(ctx, desired)
	if err != nil {
		t.Fatalf("PlanWrite: %v", err)
	}
	applyPlan(t, plan)
	data, _ := os.ReadFile(yamlPath)
	if !strings.HasPrefix(string(data), bom) {
		t.Errorf("BOM was not preserved: %q", string(data))
	}
	if !strings.Contains(string(data), "registry: 'https://registry.npmjs.org/'") || !strings.Contains(string(data), "cacheDir: /tmp/cache") {
		t.Errorf("unexpected BOM config.yaml after write:\n%s", data)
	}

	iniPath := filepath.Join(dir, "auth.ini")
	writeTestFile(t, iniPath, bom+"registry=https://registry.npmmirror.com/\n@scope:registry=https://registry.npmjs.org/\n")
	iniTarget := NewPNPMTarget(iniPath, nil)
	iniState, err := iniTarget.State(ctx)
	if err != nil || iniState.Values["registry"] != "https://registry.npmmirror.com/" {
		t.Fatalf("BOM auth.ini state = %+v, err=%v", iniState, err)
	}
	iniDesired, _ := MergePreset(iniState.Values, iniTarget.Info.Presets, "official", nil)
	iniPlan, err := iniTarget.PlanWrite(ctx, iniDesired)
	if err != nil {
		t.Fatalf("PlanWrite BOM auth.ini: %v", err)
	}
	applyPlan(t, iniPlan)
	data, _ = os.ReadFile(iniPath)
	text := string(data)
	if !strings.HasPrefix(text, bom) {
		t.Errorf("auth.ini BOM was not preserved: %q", text)
	}
	if !strings.Contains(text, "registry=https://registry.npmjs.org/") || !strings.Contains(text, "@scope:registry=https://registry.npmjs.org/") {
		t.Errorf("unexpected auth.ini after write:\n%s", text)
	}
}

func TestPNPMYAMLCommentOnlyAndNullValues(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		line        string
		wantComment string
		wantValue   string
	}{
		{"registry: # 使用默认源", "# 使用默认源", ""},
		{"registry: null", "", ""},
		{"registry: NULL # keep", "# keep", ""},
		{"registry: ~", "", ""},
	}
	for i, tc := range cases {
		path := filepath.Join(t.TempDir(), "config.yaml")
		writeTestFile(t, path, "cacheDir: /tmp/cache\n"+tc.line+"\n")
		target := NewPNPMTarget(path, nil)
		state, err := target.State(ctx)
		if err != nil {
			t.Fatalf("case %d State: %v", i, err)
		}
		if state.Values["registry"] != DefaultPNPMRegistry {
			t.Errorf("case %d registry = %q, want default official", i, state.Values["registry"])
		}
		desired, err := MergePreset(state.Values, target.Info.Presets, "npmmirror", nil)
		if err != nil {
			t.Fatalf("case %d MergePreset: %v", i, err)
		}
		plan, err := target.PlanWrite(ctx, desired)
		if err != nil {
			t.Fatalf("case %d PlanWrite: %v", i, err)
		}
		applyPlan(t, plan)
		data, _ := os.ReadFile(path)
		text := string(data)
		if !strings.Contains(text, "registry: 'https://registry.npmmirror.com/'") {
			t.Errorf("case %d missing registry update:\n%s", i, text)
		}
		if tc.wantComment != "" && !strings.Contains(text, tc.wantComment) {
			t.Errorf("case %d comment %q was dropped:\n%s", i, tc.wantComment, text)
		}
		if strings.Contains(text, "registry: #") || strings.Contains(text, "registry: null") || strings.Contains(text, "registry: ~") {
			t.Errorf("case %d old line not replaced:\n%s", i, text)
		}
	}
}

func TestPNPMINIDuplicateRegistryLastWins(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "auth.ini")
	writeTestFile(t, path, "registry=https://registry.npmjs.org/\nregistry=https://registry.npmmirror.com/\n")
	target := NewPNPMTarget(path, nil)
	state, err := target.State(ctx)
	if err != nil {
		t.Fatalf("State: %v", err)
	}
	if state.Values["registry"] != "https://registry.npmmirror.com/" || state.ActivePreset != "npmmirror" {
		t.Fatalf("duplicate registry state = %+v, want last line npmmirror", state)
	}
	writeTestFile(t, path, "registry=https://registry.npmmirror.com/\nregistry=https://registry.npmjs.org/\n")
	state, err = target.State(ctx)
	if err != nil {
		t.Fatalf("State reverse: %v", err)
	}
	if state.Values["registry"] != "https://registry.npmjs.org/" || state.ActivePreset != "official" {
		t.Fatalf("reverse duplicate registry state = %+v, want last line official", state)
	}
}

func writeTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func TestPNPMTargetYAML(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	original := "cacheDir: /tmp/cache\r\nregistry: https://registry.npmjs.org/ # keep-me\r\nstoreDir: /tmp/store\r\n"
	writeTestFile(t, path, original)
	target := NewPNPMTarget(path, nil)
	if target.Info.ID != TargetPNPMRegistry || target.Info.Provider != "node" {
		t.Fatalf("target info = %+v", target.Info)
	}
	state, err := target.State(ctx)
	if err != nil {
		t.Fatalf("State: %v", err)
	}
	if !state.Exists || state.Values["registry"] != DefaultPNPMRegistry || state.ActivePreset != "official" {
		t.Fatalf("state = %+v", state)
	}
	desired, err := MergePreset(state.Values, target.Info.Presets, "npmmirror", nil)
	if err != nil {
		t.Fatalf("MergePreset: %v", err)
	}
	plan, err := target.PlanWrite(ctx, desired)
	if err != nil {
		t.Fatalf("PlanWrite: %v", err)
	}
	if len(plan.SnapshotPaths) != 1 || plan.SnapshotPaths[0] != path {
		t.Fatalf("snapshot paths = %v", plan.SnapshotPaths)
	}
	if got, _ := os.ReadFile(path); string(got) != original {
		t.Fatal("PlanWrite modified config.yaml")
	}
	applyPlan(t, plan)
	data, _ := os.ReadFile(path)
	text := string(data)
	for _, want := range []string{
		"cacheDir: /tmp/cache",
		"registry: 'https://registry.npmmirror.com/' # keep-me",
		"storeDir: /tmp/store",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing %q in:\n%s", want, text)
		}
	}
	if strings.Contains(strings.ReplaceAll(text, "\r\n", ""), "\n") {
		t.Fatalf("CRLF not preserved: %q", text)
	}
	state2, err := target.State(ctx)
	if err != nil || state2.ActivePreset != "npmmirror" {
		t.Fatalf("state after write = %+v, err=%v", state2, err)
	}
	if _, err := target.PlanWrite(ctx, state2.Values); err == nil || !strings.Contains(err.Error(), "没有变化") {
		t.Fatalf("expected no-change error, got %v", err)
	}
	if _, err := target.PlanWrite(ctx, map[string]string{"registry": "ftp://bad"}); err == nil {
		t.Fatal("expected invalid registry rejection")
	}

	// config.yaml without a registry gets the key appended while preserving
	// other top-level keys.
	otherDir := t.TempDir()
	otherPath := filepath.Join(otherDir, "config.yaml")
	writeTestFile(t, otherPath, "cacheDir: /tmp/cache\nstoreDir: /tmp/store\n")
	other := NewPNPMTarget(otherPath, nil)
	otherState, err := other.State(ctx)
	if err != nil || otherState.Values["registry"] != DefaultPNPMRegistry || !otherState.Exists {
		t.Fatalf("other state = %+v err=%v", otherState, err)
	}
	otherDesired, _ := MergePreset(otherState.Values, other.Info.Presets, "tencent", nil)
	plan2, err := other.PlanWrite(ctx, otherDesired)
	if err != nil {
		t.Fatalf("PlanWrite append: %v", err)
	}
	applyPlan(t, plan2)
	data, _ = os.ReadFile(otherPath)
	text = string(data)
	if !strings.Contains(text, "cacheDir: /tmp/cache") || !strings.Contains(text, "storeDir: /tmp/store") ||
		!strings.Contains(text, "registry: 'https://mirrors.cloud.tencent.com/npm/'") {
		t.Fatalf("unexpected config.yaml after append:\n%s", text)
	}
}

func TestPNPMTargetINIPreservesAuthAndScopes(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "auth.ini")
	original := "# pnpm auth\nregistry=https://registry.npmjs.org/\n@pnpm:registry=https://registry.npmjs.org/\n//registry.npmjs.org/:_authToken=secret\n"
	writeTestFile(t, path, original)
	target := NewPNPMTarget(path, nil)
	state, err := target.State(ctx)
	if err != nil {
		t.Fatalf("State: %v", err)
	}
	if state.Values["registry"] != DefaultPNPMRegistry || state.ActivePreset != "official" {
		t.Fatalf("state = %+v", state)
	}
	desired, err := MergePreset(state.Values, target.Info.Presets, "huawei", nil)
	if err != nil {
		t.Fatalf("MergePreset: %v", err)
	}
	plan, err := target.PlanWrite(ctx, desired)
	if err != nil {
		t.Fatalf("PlanWrite: %v", err)
	}
	applyPlan(t, plan)
	data, _ := os.ReadFile(path)
	text := string(data)
	for _, want := range []string{
		"# pnpm auth",
		"registry=https://repo.huaweicloud.com/repository/npm/",
		"@pnpm:registry=https://registry.npmjs.org/",
		"//registry.npmjs.org/:_authToken=secret",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing %q in:\n%s", want, text)
		}
	}
	state2, err := target.State(ctx)
	if err != nil || state2.ActivePreset != "huawei" {
		t.Fatalf("state after write = %+v err=%v", state2, err)
	}
	if _, err := target.PlanWrite(ctx, state2.Values); err == nil || !strings.Contains(err.Error(), "没有变化") {
		t.Fatalf("expected no-change error, got %v", err)
	}
}

func TestPNPMTargetConnectivity(t *testing.T) {
	var gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	target := NewPNPMTarget(filepath.Join(t.TempDir(), "auth.ini"), srv.Client())
	res := target.TestValues(context.Background(), map[string]string{"registry": srv.URL + "/"})
	if !res.Reachable || gotPath != "/-/ping" {
		t.Fatalf("connectivity result = %+v, path = %q", res, gotPath)
	}
	bad := target.TestValues(context.Background(), map[string]string{"registry": "ftp://bad"})
	if bad.Reachable {
		t.Errorf("invalid registry reported reachable: %+v", bad)
	}
}

func TestGradleInitTargetLifecycle(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), ".gradle", "init.d", "lambda-repositories.gradle")
	target := NewGradleInitTarget(path, nil)
	if target.Info.ID != TargetGradleInit || target.Info.Provider != "gradle" {
		t.Fatalf("target info = %+v", target.Info)
	}
	state, err := target.State(ctx)
	if err != nil {
		t.Fatalf("State (missing): %v", err)
	}
	if state.Exists || state.Values["url"] != "" || state.ActivePreset != "official" {
		t.Fatalf("missing state = %+v", state)
	}
	if _, err := target.PlanWrite(ctx, map[string]string{"url": ""}); err == nil || !strings.Contains(err.Error(), "没有变化") {
		t.Fatalf("official on missing file should be no-op, got %v", err)
	}
	if _, err := target.PlanWrite(ctx, map[string]string{"url": "ftp://bad"}); err == nil {
		t.Fatal("expected invalid url rejection")
	}

	desired, err := MergePreset(state.Values, target.Info.Presets, "aliyun", nil)
	if err != nil {
		t.Fatalf("MergePreset: %v", err)
	}
	plan, err := target.PlanWrite(ctx, desired)
	if err != nil {
		t.Fatalf("PlanWrite: %v", err)
	}
	if len(plan.SnapshotPaths) != 1 || plan.SnapshotPaths[0] != path {
		t.Fatalf("snapshot paths = %v", plan.SnapshotPaths)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("PlanWrite must not create file: %v", err)
	}
	applyPlan(t, plan)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read init script: %v", err)
	}
	text := string(data)
	for _, want := range []string{
		"Managed by Lambda Toolchain Manager",
		"https://maven.aliyun.com/repository/public",
		"gradle.beforeSettings",
		"gradle.beforeProject",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing %q in:\n%s", want, text)
		}
	}
	state2, err := target.State(ctx)
	if err != nil || !state2.Exists || state2.Values["url"] != "https://maven.aliyun.com/repository/public" || state2.ActivePreset != "aliyun" {
		t.Fatalf("state after write = %+v err=%v", state2, err)
	}
	if len(state2.Warnings) != 0 {
		t.Errorf("unexpected warnings: %v", state2.Warnings)
	}
	if _, err := target.PlanWrite(ctx, state2.Values); err == nil || !strings.Contains(err.Error(), "没有变化") {
		t.Fatalf("expected no-change error, got %v", err)
	}

	// Switch mirror and verify the old URL is gone.
	desired2, _ := MergePreset(state2.Values, target.Info.Presets, "tencent", nil)
	plan2, err := target.PlanWrite(ctx, desired2)
	if err != nil {
		t.Fatalf("PlanWrite switch: %v", err)
	}
	applyPlan(t, plan2)
	data, _ = os.ReadFile(path)
	text = string(data)
	if !strings.Contains(text, "https://mirrors.cloud.tencent.com/nexus/repository/maven-public/") || strings.Contains(text, "maven.aliyun.com") {
		t.Fatalf("unexpected script after switch:\n%s", text)
	}

	// Restoring official removes Lambda's dedicated script.
	state3, _ := target.State(ctx)
	official, err := MergePreset(state3.Values, target.Info.Presets, "official", nil)
	if err != nil {
		t.Fatalf("MergePreset official: %v", err)
	}
	plan3, err := target.PlanWrite(ctx, official)
	if err != nil {
		t.Fatalf("PlanWrite official: %v", err)
	}
	if len(plan3.SnapshotPaths) != 1 || plan3.SnapshotPaths[0] != path {
		t.Errorf("delete plan snapshot paths = %v", plan3.SnapshotPaths)
	}
	applyPlan(t, plan3)
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("init script should be removed: %v", err)
	}
	if _, err := target.PlanWrite(ctx, map[string]string{"url": ""}); err == nil || !strings.Contains(err.Error(), "没有变化") {
		t.Fatalf("expected no-change error after delete, got %v", err)
	}

	// Unrecognized existing script is read with a warning and can be replaced.
	writeTestFile(t, path, "// custom script managed by someone else\n")
	state4, err := target.State(ctx)
	if err != nil {
		t.Fatalf("State unrecognized: %v", err)
	}
	if !state4.Exists || state4.Values["url"] != "" || len(state4.Warnings) == 0 {
		t.Fatalf("unrecognized state = %+v", state4)
	}
	plan4, err := target.PlanWrite(ctx, map[string]string{"url": "https://maven.aliyun.com/repository/public"})
	if err != nil {
		t.Fatalf("PlanWrite replace: %v", err)
	}
	applyPlan(t, plan4)
	data, _ = os.ReadFile(path)
	if !strings.Contains(string(data), "https://maven.aliyun.com/repository/public") {
		t.Fatalf("script not replaced:\n%s", data)
	}
}

func TestGradleInitRejectsInvalidMirrorURLs(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), ".gradle", "init.d", "lambda-repositories.gradle")
	target := NewGradleInitTarget(path, nil)
	invalid := []string{
		"https://maven.aliyun.com/repository/my repo",
		`https://example.com/a\b`,
		"https://example.com/100%",
		"https://example.com/a|b",
		"https://example.com/`x`",
		"not-a-url",
		"ftp://example.com/repo",
		"http://",
	}
	for _, u := range invalid {
		if _, err := target.PlanWrite(ctx, map[string]string{"url": u}); err == nil {
			t.Errorf("PlanWrite accepted invalid URL %q", u)
		}
		if res := target.TestValues(ctx, map[string]string{"url": u}); res.Reachable {
			t.Errorf("TestValues accepted invalid URL %q", u)
		}
	}
	valid := []string{
		"https://maven.aliyun.com/repository/public",
		"http://localhost:8080/repo/",
		"https://example.com/a'b",
	}
	for _, u := range valid {
		if _, err := target.PlanWrite(ctx, map[string]string{"url": u}); err != nil {
			t.Errorf("PlanWrite rejected valid URL %q: %v", u, err)
		}
	}
}

func TestGradleScriptEscapingRoundTrip(t *testing.T) {
	urls := []string{
		"https://maven.aliyun.com/repository/public",
		"https://example.com/a'b\\c",
	}
	for _, url := range urls {
		script := buildGradleMirrorScript(url)
		got, ok := readGradleMirrorURL(script)
		if !ok || got != url {
			t.Errorf("roundtrip %q -> %q (ok=%v)\n%s", url, got, ok, script)
		}
	}
	if _, ok := readGradleMirrorURL("// nothing here\n"); ok {
		t.Error("unrecognized script must not parse")
	}
}

func TestGradleInitConnectivity(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()
	target := NewGradleInitTarget(filepath.Join(t.TempDir(), "script.gradle"), srv.Client())
	res := target.TestValues(context.Background(), map[string]string{"url": srv.URL})
	if !res.Reachable || res.StatusCode != http.StatusNoContent {
		t.Fatalf("mirror test = %+v", res)
	}
	official := target.TestValues(context.Background(), map[string]string{"url": ""})
	if !official.Reachable || official.Endpoint == "" {
		t.Fatalf("official test = %+v", official)
	}
	bad := target.TestValues(context.Background(), map[string]string{"url": "ftp://bad"})
	if bad.Reachable {
		t.Errorf("invalid url reported reachable: %+v", bad)
	}
}
