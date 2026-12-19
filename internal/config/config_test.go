package config

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jeanhua/lambda/internal/planner"
)

func applyPlan(t *testing.T, plan *planner.Plan) {
	t.Helper()
	res, err := plan.Apply(context.Background(), planner.NopReporter{})
	if err != nil {
		t.Fatalf("plan apply failed: %v", err)
	}
	if res.Message == "" {
		t.Fatalf("apply returned empty message")
	}
}

func TestUpdateKeyValueLines(t *testing.T) {
	content := "# comment\r\nregistry=https://registry.npmjs.org/\r\ncache=/old\r\n//registry.npmjs.org/:_authToken=abc\r\n"
	proxy := "http://127.0.0.1:7890"
	out := UpdateKeyValueLines(content, []KeyUpdate{
		{Key: "registry", Value: &proxy},
		{Key: "cache", Value: nil},
		{Key: "proxy", Value: &proxy},
		{Key: "zed", Value: &proxy},
	})
	wantLines := []string{
		"# comment",
		"registry=http://127.0.0.1:7890",
		"//registry.npmjs.org/:_authToken=abc",
		"proxy=http://127.0.0.1:7890",
		"zed=http://127.0.0.1:7890",
	}
	lines := strings.Split(strings.TrimSuffix(out, "\r\n"), "\r\n")
	if len(lines) != len(wantLines) {
		t.Fatalf("lines = %q", lines)
	}
	for i, w := range wantLines {
		if lines[i] != w {
			t.Fatalf("line %d = %q, want %q (full=%q)", i, lines[i], w, out)
		}
	}
	if strings.Contains(strings.ReplaceAll(out, "\r\n", ""), "\n") {
		t.Fatalf("CRLF not preserved: %q", out)
	}
	// Removing a missing key and adding nothing is a no-op.
	if got := UpdateKeyValueLines("# a\nfoo=bar", []KeyUpdate{{Key: "missing", Value: nil}}); got != "# a\nfoo=bar\n" {
		t.Fatalf("unexpected no-op result %q", got)
	}
}

func TestNPMTargetPlanWriteAndPreserve(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	npmrc := filepath.Join(dir, ".npmrc")
	original := "# keep\nregistry=https://registry.npmjs.org/\n//registry.npmjs.org/:_authToken=secret\nstrict-ssl=false\n"
	if err := os.WriteFile(npmrc, []byte(original), 0o644); err != nil {
		t.Fatal(err)
	}
	target := NewNPMTarget(npmrc, &http.Client{Timeout: 5 * time.Second})
	state, err := target.State(ctx)
	if err != nil {
		t.Fatalf("State: %v", err)
	}
	if !state.Exists || state.Values["registry"] != DefaultNPMRegistry || state.ActivePreset != "official" {
		t.Fatalf("unexpected state: %+v", state)
	}
	desired, err := MergePreset(state.Values, target.Info.Presets, "npmmirror", map[string]string{"proxy": "http://127.0.0.1:7890"})
	if err != nil {
		t.Fatalf("MergePreset: %v", err)
	}
	plan, err := target.PlanWrite(ctx, desired)
	if err != nil {
		t.Fatalf("PlanWrite: %v", err)
	}
	if len(plan.SnapshotPaths) != 1 || plan.SnapshotPaths[0] != npmrc {
		t.Fatalf("PlanWrite should request a snapshot of %s: %v", npmrc, plan.SnapshotPaths)
	}
	// Planning must not touch the file.
	if got, _ := os.ReadFile(npmrc); string(got) != original {
		t.Fatalf("PlanWrite modified file")
	}
	applyPlan(t, plan)
	got, _ := os.ReadFile(npmrc)
	text := string(got)
	for _, want := range []string{
		"# keep",
		"registry=https://registry.npmmirror.com/",
		"proxy=http://127.0.0.1:7890",
		"//registry.npmjs.org/:_authToken=secret",
		"strict-ssl=false",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing %q in:\n%s", want, text)
		}
	}
	state2, _ := target.State(ctx)
	if state2.ActivePreset != "npmmirror" || state2.Values["proxy"] != "http://127.0.0.1:7890" {
		t.Fatalf("unexpected state after write: %+v", state2)
	}
	// No-change and invalid values.
	if _, err := target.PlanWrite(ctx, state2.Values); err == nil || !strings.Contains(err.Error(), "没有变化") {
		t.Fatalf("expected no-change error, got %v", err)
	}
	if _, err := target.PlanWrite(ctx, map[string]string{"registry": "not-a-url"}); err == nil {
		t.Fatalf("expected invalid registry error")
	}
	if _, err := target.PlanWrite(ctx, map[string]string{"registry": DefaultNPMRegistry, "proxy": "ftp://bad"}); err == nil {
		t.Fatalf("expected invalid proxy error")
	}
	// Missing file defaults.
	missing := NewNPMTarget(filepath.Join(dir, "absent.npmrc"), nil)
	st, err := missing.State(ctx)
	if err != nil || st.Exists || st.Values["registry"] != DefaultNPMRegistry {
		t.Fatalf("missing npmrc state: %+v err=%v", st, err)
	}
}

func TestCargoTargetMirrorLifecycle(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	target := NewCargoTarget("cargo.user", "Cargo 镜像", "test", home, nil)
	cfg := filepath.Join(home, "config.toml")

	// Missing config: applying a mirror creates config.toml.
	plan, err := target.PlanWrite(ctx, map[string]string{"registry": "sparse+https://rsproxy.cn/index/"})
	if err != nil {
		t.Fatalf("PlanWrite new file: %v", err)
	}
	applyPlan(t, plan)
	content, err := os.ReadFile(cfg)
	if err != nil {
		t.Fatalf("config.toml not created: %v", err)
	}
	text := string(content)
	for _, want := range []string{"[source.crates-io]", `replace-with = "lambda-mirror"`, "[source.lambda-mirror]", `registry = "sparse+https://rsproxy.cn/index/"`} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing %q in:\n%s", want, text)
		}
	}
	st, err := target.State(ctx)
	if err != nil || !st.Exists || st.Values["registry"] != "sparse+https://rsproxy.cn/index/" || st.ActivePreset != "rsproxy" {
		t.Fatalf("unexpected cargo state: %+v err=%v", st, err)
	}
	if _, err := target.PlanWrite(ctx, st.Values); err == nil || !strings.Contains(err.Error(), "没有变化") {
		t.Fatalf("expected no-change error, got %v", err)
	}
	if _, err := target.PlanWrite(ctx, map[string]string{"registry": "ftp://bad"}); err == nil {
		t.Fatalf("expected invalid registry rejection")
	}

	// Switching mirrors preserves unrelated TOML content and custom sources.
	existing := "[build]\njobs = 4\n\n[source.crates-io]\nreplace-with = \"my-mirror\"\n\n[source.my-mirror]\nregistry = \"https://example.com/index\"\n"
	if err := os.WriteFile(cfg, []byte(existing), 0o644); err != nil {
		t.Fatal(err)
	}
	st, err = target.State(ctx)
	if err != nil {
		t.Fatalf("State custom: %v", err)
	}
	if st.Values["registry"] != "https://example.com/index" || len(st.Warnings) == 0 {
		t.Fatalf("expected custom source detection with warning: %+v", st)
	}
	desired, err := MergePreset(st.Values, target.Info.Presets, "ustc", nil)
	if err != nil {
		t.Fatalf("MergePreset: %v", err)
	}
	plan2, err := target.PlanWrite(ctx, desired)
	if err != nil {
		t.Fatalf("PlanWrite switch: %v", err)
	}
	applyPlan(t, plan2)
	content, _ = os.ReadFile(cfg)
	text = string(content)
	for _, want := range []string{"[build]", "jobs = 4", "[source.my-mirror]", "registry = \"sparse+https://mirrors.ustc.edu.cn/crates.io-index/\""} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing %q after switch:\n%s", want, text)
		}
	}
	if strings.Contains(text, "replace-with = \"my-mirror\"") {
		t.Fatalf("old replace-with not replaced:\n%s", text)
	}

	// Restoring official removes the Lambda-managed mirror.
	st, err = target.State(ctx)
	if err != nil {
		t.Fatal(err)
	}
	official, err := MergePreset(st.Values, target.Info.Presets, "official", nil)
	if err != nil {
		t.Fatal(err)
	}
	plan3, err := target.PlanWrite(ctx, official)
	if err != nil {
		t.Fatalf("PlanWrite official: %v", err)
	}
	applyPlan(t, plan3)
	content, _ = os.ReadFile(cfg)
	text = string(content)
	if strings.Contains(text, "source.lambda-mirror") || strings.Contains(text, `replace-with = "lambda-mirror"`) {
		t.Fatalf("lambda mirror not removed:\n%s", text)
	}
	if !strings.Contains(text, "jobs = 4") || !strings.Contains(text, "[source.my-mirror]") {
		t.Fatalf("unrelated content lost:\n%s", text)
	}
	st, err = target.State(ctx)
	if err != nil || st.Values["registry"] != "" || st.ActivePreset != "official" {
		t.Fatalf("state after official restore: %+v err=%v", st, err)
	}
}

func TestMavenTargetMirrorLifecycle(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	settings := filepath.Join(dir, "settings.xml")
	original := `<?xml version="1.0" encoding="UTF-8"?>
<settings xmlns="http://maven.apache.org/SETTINGS/1.0.0">
  <servers>
    <server><id>private</id><username>u</username></server>
  </servers>
  <mirrors>
    <mirror>
      <id>other</id>
      <url>https://other.example/repo</url>
      <mirrorOf>other-repo</mirrorOf>
    </mirror>
  </mirrors>
  <profiles><profile><id>p1</id></profile></profiles>
</settings>
`
	if err := os.WriteFile(settings, []byte(original), 0o644); err != nil {
		t.Fatal(err)
	}
	target := NewMavenTarget(settings, nil)
	st, err := target.State(ctx)
	if err != nil || !st.Exists || st.Values["url"] != "" {
		t.Fatalf("initial maven state: %+v err=%v", st, err)
	}
	if len(st.Warnings) != 0 {
		t.Fatalf("unexpected warnings: %v", st.Warnings)
	}
	plan, err := target.PlanWrite(ctx, map[string]string{"url": "https://maven.aliyun.com/repository/public"})
	if err != nil {
		t.Fatalf("PlanWrite: %v", err)
	}
	applyPlan(t, plan)
	content, _ := os.ReadFile(settings)
	text := string(content)
	for _, want := range []string{"<id>lambda-mirror</id>", "<url>https://maven.aliyun.com/repository/public</url>", "<id>other</id>", "<username>u</username>", "<id>p1</id>"} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing %q after maven write:\n%s", want, text)
		}
	}
	st, _ = target.State(ctx)
	if st.Values["url"] != "https://maven.aliyun.com/repository/public" || st.ActivePreset != "aliyun" {
		t.Fatalf("unexpected state: %+v", st)
	}
	if _, err := target.PlanWrite(ctx, st.Values); err == nil || !strings.Contains(err.Error(), "没有变化") {
		t.Fatalf("expected no-change error, got %v", err)
	}
	// Switching URL replaces the lambda-mirror block exactly once.
	plan2, err := target.PlanWrite(ctx, map[string]string{"url": "https://mirrors.cloud.tencent.com/nexus/repository/maven-public/"})
	if err != nil {
		t.Fatalf("PlanWrite switch: %v", err)
	}
	applyPlan(t, plan2)
	content, _ = os.ReadFile(settings)
	if n := strings.Count(string(content), "<id>lambda-mirror</id>"); n != 1 {
		t.Fatalf("lambda-mirror block count = %d:\n%s", n, content)
	}
	// Removing the mirror restores original structure.
	plan3, err := target.PlanWrite(ctx, map[string]string{"url": ""})
	if err != nil {
		t.Fatalf("PlanWrite remove: %v", err)
	}
	applyPlan(t, plan3)
	content, _ = os.ReadFile(settings)
	text = string(content)
	if strings.Contains(text, "lambda-mirror") {
		t.Fatalf("lambda-mirror not removed:\n%s", text)
	}
	for _, want := range []string{"<id>other</id>", "<id>p1</id>", "<server>"} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing %q after removal:\n%s", want, text)
		}
	}
	if _, err := target.PlanWrite(ctx, map[string]string{"url": "not a url"}); err == nil {
		t.Fatalf("expected invalid URL rejection")
	}
	// Missing file: created on demand with proper structure.
	missingPath := filepath.Join(dir, "new-settings.xml")
	missing := NewMavenTarget(missingPath, nil)
	st, err = missing.State(ctx)
	if err != nil || st.Exists {
		t.Fatalf("missing maven state: %+v err=%v", st, err)
	}
	plan4, err := missing.PlanWrite(ctx, map[string]string{"url": "https://repo.huaweicloud.com/repository/maven/"})
	if err != nil {
		t.Fatalf("PlanWrite missing: %v", err)
	}
	applyPlan(t, plan4)
	created, err := os.ReadFile(missingPath)
	if err != nil || !strings.Contains(string(created), "<id>lambda-mirror</id>") {
		t.Fatalf("new settings.xml invalid: %v\n%s", err, created)
	}
}

type fakeGoCmd struct {
	mu        sync.Mutex
	values    map[string]string
	defaults  map[string]string
	goenvPath string
	calls     [][]string
	failOn    string
}

func (f *fakeGoCmd) run(ctx context.Context, name string, args []string, env map[string]string, timeout time.Duration) (string, string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, append([]string{}, args...))
	if len(args) == 0 || args[0] != "env" {
		return "", "unexpected args", os.ErrInvalid
	}
	if f.failOn != "" && strings.Contains(strings.Join(args, " "), f.failOn) {
		return "", "simulated failure", os.ErrInvalid
	}
	switch {
	case len(args) == 2 && args[1] == "GOENV":
		return f.goenvPath + "\n", "", nil
	case len(args) >= 2 && args[1] == "-json":
		out := map[string]string{}
		goenvOff := env != nil && strings.EqualFold(env["GOENV"], "off")
		for _, k := range args[2:] {
			if goenvOff {
				if v := env[k]; v != "" {
					out[k] = v
				} else {
					out[k] = f.defaults[k]
				}
				continue
			}
			if v, ok := f.values[k]; ok {
				out[k] = v
			} else {
				out[k] = f.defaults[k]
			}
		}
		b, _ := json.Marshal(out)
		return string(b), "", nil
	case len(args) == 3 && args[1] == "-w":
		kv := strings.SplitN(args[2], "=", 2)
		if len(kv) != 2 {
			return "", "bad assignment", os.ErrInvalid
		}
		f.values[kv[0]] = kv[1]
		return "", "", nil
	case len(args) == 3 && args[1] == "-u":
		delete(f.values, args[2])
		return "", "", nil
	}
	return "", "unsupported", os.ErrInvalid
}

func TestGoEnvTargetThroughRunner(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	goenvPath := filepath.Join(dir, "env")
	if err := os.WriteFile(goenvPath, []byte("GOPROXY=https://proxy.golang.org,direct\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	fake := &fakeGoCmd{
		values:    map[string]string{"GOPROXY": "https://proxy.golang.org,direct", "GOSUMDB": "sum.golang.org", "GOPRIVATE": ""},
		goenvPath: goenvPath,
	}
	target, err := NewGoTarget("go", fake.run, nil)
	if err != nil {
		t.Fatalf("NewGoTarget: %v", err)
	}
	if target.Info.Path != goenvPath {
		t.Fatalf("Info.Path = %q, want %q", target.Info.Path, goenvPath)
	}
	st, err := target.State(ctx)
	if err != nil || !st.Exists || st.ActivePreset != "official" || st.Values["GOPROXY"] != "https://proxy.golang.org,direct" {
		t.Fatalf("go state: %+v err=%v", st, err)
	}
	desired, err := MergePreset(st.Values, target.Info.Presets, "goproxy.cn", map[string]string{"GOPRIVATE": "example.com/private/*"})
	if err != nil {
		t.Fatal(err)
	}
	plan, err := target.PlanWrite(ctx, desired)
	if err != nil {
		t.Fatalf("PlanWrite: %v", err)
	}
	if len(plan.SnapshotPaths) != 1 || plan.SnapshotPaths[0] != goenvPath {
		t.Fatalf("go target should snapshot %s: %v", goenvPath, plan.SnapshotPaths)
	}
	// Planning runs only read commands.
	if fake.values["GOPROXY"] != "https://proxy.golang.org,direct" {
		t.Fatalf("PlanWrite modified values: %v", fake.values)
	}
	applyPlan(t, plan)
	if fake.values["GOPROXY"] != "https://goproxy.cn,direct" || fake.values["GOSUMDB"] != "sum.golang.google.cn" || fake.values["GOPRIVATE"] != "example.com/private/*" {
		t.Fatalf("unexpected go values after apply: %v", fake.values)
	}
	st, _ = target.State(ctx)
	if st.ActivePreset != "goproxy.cn" || st.Values["GOPRIVATE"] != "example.com/private/*" {
		t.Fatalf("state after apply: %+v", st)
	}
	if _, err := target.PlanWrite(ctx, st.Values); err == nil || !strings.Contains(err.Error(), "没有变化") {
		t.Fatalf("expected no-change error, got %v", err)
	}
	// Clearing GOPRIVATE issues `go env -u GOPRIVATE`.
	plan2, err := target.PlanWrite(ctx, map[string]string{"GOPROXY": "https://goproxy.cn,direct", "GOSUMDB": "sum.golang.google.cn", "GOPRIVATE": ""})
	if err != nil {
		t.Fatalf("PlanWrite clear private: %v", err)
	}
	applyPlan(t, plan2)
	if _, ok := fake.values["GOPRIVATE"]; ok {
		t.Fatalf("GOPRIVATE should be unset: %v", fake.values)
	}
	// Validation errors.
	cases := []struct {
		name string
		vals map[string]string
		want string
	}{
		{"empty proxy", map[string]string{"GOPROXY": "", "GOSUMDB": "sum.golang.org"}, "GOPROXY"},
		{"bad proxy token", map[string]string{"GOPROXY": "https://a.example,ftp://b", "GOSUMDB": "sum.golang.org"}, "无效"},
		{"empty sumdb", map[string]string{"GOPROXY": "direct", "GOSUMDB": ""}, "GOSUMDB"},
		{"bad sumdb", map[string]string{"GOPROXY": "direct", "GOSUMDB": "ftp://bad"}, "GOSUMDB"},
		{"bad sumdb host", map[string]string{"GOPROXY": "direct", "GOSUMDB": "notahost"}, "GOSUMDB"},
		{"space in private", map[string]string{"GOPROXY": "direct", "GOSUMDB": "off", "GOPRIVATE": "a b"}, "空白"},
	}
	for _, tc := range cases {
		if _, err := target.PlanWrite(ctx, tc.vals); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("%s: expected error containing %q, got %v", tc.name, tc.want, err)
		}
	}
	// Apply failure propagates.
	plan3, err := target.PlanWrite(ctx, map[string]string{"GOPROXY": "direct", "GOSUMDB": "off"})
	if err != nil {
		t.Fatalf("PlanWrite failure case: %v", err)
	}
	fake.failOn = "GOPROXY=direct"
	if _, err := plan3.Apply(ctx, planner.NopReporter{}); err == nil || !strings.Contains(err.Error(), "失败") {
		t.Fatalf("expected apply failure, got %v", err)
	}
	if _, err := NewGoTarget("", fake.run, nil); err == nil {
		t.Fatalf("expected missing binary error")
	}
	if _, err := NewGoTarget("go", nil, nil); err == nil {
		t.Fatalf("expected missing runner error")
	}
}

func TestTestHTTPAndValidURL(t *testing.T) {
	ctx := context.Background()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/500" {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer ts.Close()
	client := &http.Client{Timeout: 3 * time.Second}
	res := TestHTTP(ctx, client, "t", ts.URL)
	if !res.Reachable || res.StatusCode != http.StatusNoContent || res.TargetID != "t" {
		t.Fatalf("unexpected result: %+v", res)
	}
	res500 := TestHTTP(ctx, client, "t", ts.URL+"/500")
	if !res500.Reachable || !strings.Contains(res500.Message, "500") {
		t.Fatalf("unexpected 500 result: %+v", res500)
	}
	empty := TestHTTP(ctx, client, "t", "")
	if empty.Reachable || empty.Message == "" {
		t.Fatalf("unexpected empty endpoint result: %+v", empty)
	}
	bad := TestHTTP(ctx, client, "t", "://bad url")
	if bad.Reachable {
		t.Fatalf("bad url should not be reachable")
	}
	for _, u := range []string{"http://a", "https://b"} {
		if !ValidHTTPURL(u) {
			t.Fatalf("%q should be valid", u)
		}
	}
	for _, u := range []string{"", "ftp://x", "file:///c:/x", "registry.npmjs.org"} {
		if ValidHTTPURL(u) {
			t.Fatalf("%q should be invalid", u)
		}
	}
}

func TestGoEnvTargetPathFieldsAndDefaults(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	goenvPath := filepath.Join(dir, "env")
	if err := os.WriteFile(goenvPath, []byte(""), 0o644); err != nil {
		t.Fatal(err)
	}
	defaultGopath := filepath.Join(dir, "default-go")
	defaultMod := filepath.Join(defaultGopath, "pkg", "mod")
	defaultBuild := filepath.Join(dir, "default-build")
	fake := &fakeGoCmd{
		values:    map[string]string{"GOPROXY": "https://proxy.golang.org,direct", "GOSUMDB": "sum.golang.org", "GOPRIVATE": ""},
		defaults:  map[string]string{"GOPATH": defaultGopath, "GOMODCACHE": defaultMod, "GOCACHE": defaultBuild, "GOBIN": ""},
		goenvPath: goenvPath,
	}
	target, err := NewGoTarget("go", fake.run, nil)
	if err != nil {
		t.Fatalf("NewGoTarget: %v", err)
	}
	wantFields := []string{"GOPROXY", "GOSUMDB", "GOPRIVATE", "GOPATH", "GOBIN", "GOCACHE", "GOMODCACHE"}
	fieldKeys := map[string]bool{}
	for _, f := range target.Info.Fields {
		fieldKeys[f.Key] = true
	}
	for _, key := range wantFields {
		if !fieldKeys[key] {
			t.Errorf("missing config field %s", key)
		}
	}
	st, err := target.State(ctx)
	if err != nil {
		t.Fatalf("State: %v", err)
	}
	if st.Values["GOPATH"] != defaultGopath || st.Values["GOMODCACHE"] != defaultMod || st.Values["GOCACHE"] != defaultBuild {
		t.Fatalf("state path defaults = %+v", st.Values)
	}

	newGopath := filepath.Join(dir, "workspace-go")
	newMod := filepath.Join(newGopath, "pkg", "mod")
	newGobin := filepath.Join(dir, "gobin")
	plan, err := target.PlanWrite(ctx, map[string]string{
		"GOPATH":     newGopath,
		"GOBIN":      newGobin,
		"GOCACHE":    "off",
		"GOMODCACHE": newMod,
	})
	if err != nil {
		t.Fatalf("PlanWrite paths: %v", err)
	}
	if len(plan.SnapshotPaths) != 1 || plan.SnapshotPaths[0] != goenvPath {
		t.Fatalf("SnapshotPaths = %v", plan.SnapshotPaths)
	}
	for _, call := range fake.calls {
		if len(call) >= 2 && call[1] == "-w" {
			t.Fatalf("planning must not write go env: %v", call)
		}
	}
	applyPlan(t, plan)
	if fake.values["GOPATH"] != newGopath || fake.values["GOBIN"] != newGobin || fake.values["GOCACHE"] != "off" || fake.values["GOMODCACHE"] != newMod {
		t.Fatalf("values after path apply = %+v", fake.values)
	}
	st, err = target.State(ctx)
	if err != nil {
		t.Fatalf("State after apply: %v", err)
	}
	if st.Values["GOPATH"] != newGopath || st.Values["GOBIN"] != newGobin || st.Values["GOCACHE"] != "off" || st.Values["GOMODCACHE"] != newMod {
		t.Fatalf("state after apply = %+v", st.Values)
	}
	// Case-insensitive "off" is treated as unchanged for GOCACHE.
	if _, err := target.PlanWrite(ctx, map[string]string{"GOCACHE": "OFF"}); err == nil || !strings.Contains(err.Error(), "没有变化") {
		t.Fatalf("expected no-change for GOCACHE=OFF, got %v", err)
	}

	// Clearing GOPATH issues `go env -u GOPATH` and verifies the Go default.
	planClear, err := target.PlanWrite(ctx, map[string]string{"GOPATH": ""})
	if err != nil {
		t.Fatalf("PlanWrite clear GOPATH: %v", err)
	}
	if planClear.RequiresRestart {
		t.Errorf("clearing go env without env override should not require restart")
	}
	applyPlan(t, planClear)
	if _, ok := fake.values["GOPATH"]; ok {
		t.Fatalf("GOPATH should be unset in GOENV: %+v", fake.values)
	}
	st, err = target.State(ctx)
	if err != nil {
		t.Fatalf("State after clear: %v", err)
	}
	if st.Values["GOPATH"] != defaultGopath {
		t.Fatalf("GOPATH after clear = %q, want default %q", st.Values["GOPATH"], defaultGopath)
	}

	// Path validation.
	invalid := []struct {
		name string
		vals map[string]string
		want string
	}{
		{"relative GOPATH", map[string]string{"GOPATH": "relative/go"}, "GOPATH"},
		{"relative GOBIN", map[string]string{"GOBIN": "bin"}, "GOBIN"},
		{"relative GOMODCACHE", map[string]string{"GOMODCACHE": "mod"}, "GOMODCACHE"},
		{"relative GOCACHE", map[string]string{"GOCACHE": "cache"}, "GOCACHE"},
		{"control char GOBIN", map[string]string{"GOBIN": filepath.Join(dir, "bin") + "\nnext"}, "控制字符"},
		{"empty GOPATH entry", map[string]string{"GOPATH": newGopath + string(os.PathListSeparator)}, "空路径"},
	}
	for _, tc := range invalid {
		if _, err := target.PlanWrite(ctx, tc.vals); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("%s: expected error containing %q, got %v", tc.name, tc.want, err)
		}
	}
}

func TestGoEnvTargetEnvOverrideHooks(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	goenvPath := filepath.Join(dir, "env")
	if err := os.WriteFile(goenvPath, []byte(""), 0o644); err != nil {
		t.Fatal(err)
	}
	defaultGopath := filepath.Join(dir, "default-go")
	envGopath := filepath.Join(dir, "env-go")
	envGobin := filepath.Join(dir, "env-bin")
	newGopath := filepath.Join(dir, "new-go")
	fake := &fakeGoCmd{
		values: map[string]string{
			"GOPROXY":   "https://proxy.golang.org,direct",
			"GOSUMDB":   "sum.golang.org",
			"GOPRIVATE": "",
			"GOPATH":    envGopath,
			"GOBIN":     envGobin,
		},
		defaults:  map[string]string{"GOPATH": defaultGopath, "GOMODCACHE": "", "GOCACHE": "", "GOBIN": ""},
		goenvPath: goenvPath,
	}
	var mu sync.Mutex
	hookCalls := 0
	var lastSet map[string]string
	var lastUnset []string
	hookErr := error(nil)
	hooks := GoEnvHooks{
		Getenv: func(key string) string {
			switch key {
			case "GOPATH":
				return envGopath
			case "GOBIN":
				return envGobin
			default:
				return ""
			}
		},
		UpdateUserEnv: func(ctx context.Context, set map[string]string, unset []string, reason string) ([]string, error) {
			mu.Lock()
			defer mu.Unlock()
			hookCalls++
			if hookErr != nil {
				return nil, hookErr
			}
			lastSet = map[string]string{}
			for k, v := range set {
				lastSet[k] = v
			}
			lastUnset = append([]string(nil), unset...)
			return []string{filepath.Join(dir, "env-backup")}, nil
		},
	}
	target, err := NewGoTarget("go", fake.run, nil, hooks)
	if err != nil {
		t.Fatalf("NewGoTarget: %v", err)
	}
	st, err := target.State(ctx)
	if err != nil {
		t.Fatalf("State: %v", err)
	}
	if st.Origins["GOPATH"] != "环境变量" || st.Origins["GOBIN"] != "环境变量" || st.Origins["GOPROXY"] != goenvPath {
		t.Fatalf("origins = %+v", st.Origins)
	}
	if len(st.Warnings) == 0 || !strings.Contains(strings.Join(st.Warnings, " "), "GOPATH") || !strings.Contains(strings.Join(st.Warnings, " "), "GOBIN") {
		t.Fatalf("warnings = %v", st.Warnings)
	}

	plan, err := target.PlanWrite(ctx, map[string]string{"GOPATH": newGopath})
	if err != nil {
		t.Fatalf("PlanWrite overridden GOPATH: %v", err)
	}
	if !plan.RequiresRestart || len(plan.Warnings) < 2 {
		t.Fatalf("plan flags/warnings = %+v", plan)
	}
	if hookCalls != 0 {
		t.Fatalf("planning must not update user env")
	}
	applyPlan(t, plan)
	if hookCalls != 1 || lastSet["GOPATH"] != newGopath || len(lastUnset) != 0 {
		t.Fatalf("hook call = %d set=%v unset=%v", hookCalls, lastSet, lastUnset)
	}
	if fake.values["GOPATH"] != newGopath {
		t.Fatalf("go env GOPATH = %q", fake.values["GOPATH"])
	}
	hasEnvStep := false
	for _, step := range plan.Steps {
		if step.Kind == "env" {
			hasEnvStep = true
			break
		}
	}
	if !hasEnvStep {
		t.Fatalf("expected an env update step: %+v", plan.Steps)
	}

	// Clearing an overridden key unsets both go env and the user variable.
	hookCalls = 0
	lastSet = nil
	lastUnset = nil
	planClear, err := target.PlanWrite(ctx, map[string]string{"GOBIN": ""})
	if err != nil {
		t.Fatalf("PlanWrite clear overridden GOBIN: %v", err)
	}
	applyPlan(t, planClear)
	if hookCalls != 1 || len(lastSet) != 0 || len(lastUnset) != 1 || lastUnset[0] != "GOBIN" {
		t.Fatalf("clear hook call = %d set=%v unset=%v", hookCalls, lastSet, lastUnset)
	}
	if _, ok := fake.values["GOBIN"]; ok {
		t.Fatalf("GOBIN should be unset: %+v", fake.values)
	}

	// Clearing an overridden GOPATH restores the Go default after unsetting.
	planClearPath, err := target.PlanWrite(ctx, map[string]string{"GOPATH": ""})
	if err != nil {
		t.Fatalf("PlanWrite clear overridden GOPATH: %v", err)
	}
	applyPlan(t, planClearPath)
	if _, ok := fake.values["GOPATH"]; ok {
		t.Fatalf("GOPATH should be unset: %+v", fake.values)
	}
	st, err = target.State(ctx)
	if err != nil {
		t.Fatalf("State after clear: %v", err)
	}
	if st.Values["GOPATH"] != defaultGopath {
		t.Fatalf("GOPATH after clear = %q, want default %q", st.Values["GOPATH"], defaultGopath)
	}

	// Missing UpdateUserEnv must fail at planning time when an override exists.
	noHookTarget, err := NewGoTarget("go", fake.run, nil, GoEnvHooks{Getenv: hooks.Getenv})
	if err != nil {
		t.Fatalf("NewGoTarget without updater: %v", err)
	}
	fake.values["GOPATH"] = envGopath
	if _, err := noHookTarget.PlanWrite(ctx, map[string]string{"GOPATH": newGopath}); err == nil || !strings.Contains(err.Error(), "环境变量") {
		t.Fatalf("expected env override plan error, got %v", err)
	}

	// User env update failure rolls back the go env write.
	planFail, err := target.PlanWrite(ctx, map[string]string{"GOPATH": newGopath})
	if err != nil {
		t.Fatalf("PlanWrite before hook failure: %v", err)
	}
	hookErr = os.ErrInvalid
	if _, err := planFail.Apply(ctx, planner.NopReporter{}); err == nil || !strings.Contains(err.Error(), "更新用户环境变量失败") {
		t.Fatalf("expected user env failure, got %v", err)
	}
	if fake.values["GOPATH"] != envGopath {
		t.Fatalf("GOPATH should be rolled back to %q, got %q", envGopath, fake.values["GOPATH"])
	}
}
