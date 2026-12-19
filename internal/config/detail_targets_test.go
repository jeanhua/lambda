package config

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRustupTargetLifecycle(t *testing.T) {
	ctx := context.Background()
	rustupHome := filepath.Join(t.TempDir(), "rustup")
	target := NewRustupTarget(TargetRustupUser, "Rustup 配置（默认）", "desc", rustupHome)

	state, err := target.State(ctx)
	if err != nil {
		t.Fatalf("State missing: %v", err)
	}
	if state.Exists || state.Values["default_toolchain"] != "" {
		t.Fatalf("missing state = %+v", state)
	}
	if state.ActivePreset != "" {
		t.Errorf("ActivePreset = %q, want empty", state.ActivePreset)
	}

	settings := filepath.Join(rustupHome, "settings.toml")
	if err := os.MkdirAll(rustupHome, 0o755); err != nil {
		t.Fatal(err)
	}
	original := "# rustup settings\r\n# keep me\r\ndefault_toolchain = \"old\"\r\n\r\n[overrides]\r\n" + `"D:\\work" = "nightly-x86_64-pc-windows-msvc"` + "\r\n"
	if err := os.WriteFile(settings, []byte(original), 0o644); err != nil {
		t.Fatal(err)
	}
	state, err = target.State(ctx)
	if err != nil {
		t.Fatalf("State: %v", err)
	}
	if !state.Exists || state.Values["default_toolchain"] != "old" {
		t.Fatalf("state = %+v", state)
	}
	plan, err := target.PlanWrite(ctx, map[string]string{"default_toolchain": "stable"})
	if err != nil {
		t.Fatalf("PlanWrite: %v", err)
	}
	if len(plan.SnapshotPaths) != 1 || plan.SnapshotPaths[0] != settings {
		t.Fatalf("snapshot paths = %v", plan.SnapshotPaths)
	}
	if got, _ := os.ReadFile(settings); string(got) != original {
		t.Fatalf("PlanWrite modified settings.toml")
	}
	applyPlan(t, plan)
	got, _ := os.ReadFile(settings)
	text := string(got)
	for _, want := range []string{"# rustup settings", "# keep me", `default_toolchain = "stable"`, "[overrides]", `"D:\\work" = "nightly-x86_64-pc-windows-msvc"`} {
		if !strings.Contains(text, want) {
			t.Fatalf("settings.toml missing %q:\n%s", want, text)
		}
	}
	if !strings.Contains(text, "\r\n") {
		t.Errorf("CRLF line endings were not preserved: %q", text)
	}
	if strings.Contains(text, `"old"`) {
		t.Errorf("old default_toolchain should be replaced:\n%s", text)
	}
	state, err = target.State(ctx)
	if err != nil || state.Values["default_toolchain"] != "stable" {
		t.Fatalf("state after write = %+v err=%v", state, err)
	}
	if state.ActivePreset != "stable" {
		t.Errorf("ActivePreset = %q, want stable", state.ActivePreset)
	}
	if _, err := target.PlanWrite(ctx, map[string]string{"default_toolchain": "stable"}); err == nil || !strings.Contains(err.Error(), "没有变化") {
		t.Fatalf("expected no-change error, got %v", err)
	}
	if _, err := target.PlanWrite(ctx, map[string]string{"default_toolchain": "bad name"}); err == nil {
		t.Fatalf("expected invalid toolchain name rejection")
	}

	// Clearing removes only default_toolchain and keeps [overrides].
	plan, err = target.PlanWrite(ctx, map[string]string{"default_toolchain": ""})
	if err != nil {
		t.Fatalf("PlanWrite clear: %v", err)
	}
	applyPlan(t, plan)
	got, _ = os.ReadFile(settings)
	text = string(got)
	if strings.Contains(text, "default_toolchain") {
		t.Fatalf("default_toolchain should be removed:\n%s", text)
	}
	if !strings.Contains(text, "[overrides]") || !strings.Contains(text, "# keep me") {
		t.Fatalf("clearing removed unrelated content:\n%s", text)
	}

	// Missing file creation inserts the key at top level.
	missingHome := filepath.Join(t.TempDir(), "fresh-rustup")
	fresh := NewRustupTarget(TargetRustupManaged, "Rustup 配置（Lambda 托管）", "desc", missingHome)
	plan, err = fresh.PlanWrite(ctx, map[string]string{"default_toolchain": "beta"})
	if err != nil {
		t.Fatalf("PlanWrite missing file: %v", err)
	}
	applyPlan(t, plan)
	created, err := os.ReadFile(filepath.Join(missingHome, "settings.toml"))
	if err != nil || string(created) != "default_toolchain = \"beta\"\n" {
		t.Fatalf("created settings.toml = %q err=%v", created, err)
	}
	res := fresh.TestValues(ctx, map[string]string{"default_toolchain": "beta"})
	if !res.Reachable || res.Message == "" {
		t.Errorf("TestValues = %+v", res)
	}
	if nilRes := fresh.TestValues(ctx, map[string]string{"default_toolchain": "bad name"}); nilRes.Reachable {
		t.Errorf("invalid toolchain should not be reachable: %+v", nilRes)
	}
}

func TestNPMTargetPrefixAndCache(t *testing.T) {
	ctx := context.Background()
	npmrc := filepath.Join(t.TempDir(), ".npmrc")
	original := "# keep\nregistry=https://registry.npmmirror.com/\n//registry.npmjs.org/:_authToken=secret\nstrict-ssl=false\n"
	if err := os.WriteFile(npmrc, []byte(original), 0o644); err != nil {
		t.Fatal(err)
	}
	target := NewNPMTarget(npmrc, nil)
	state, err := target.State(ctx)
	if err != nil {
		t.Fatalf("State: %v", err)
	}
	if state.Values["prefix"] != "" || state.Values["cache"] != "" {
		t.Fatalf("default prefix/cache = %+v", state.Values)
	}
	prefix := filepath.Join(t.TempDir(), "npm-global")
	cache := filepath.Join(t.TempDir(), "npm-cache")
	desired, err := MergePreset(state.Values, target.Info.Presets, "", map[string]string{
		"prefix": prefix,
		"cache":  cache,
	})
	if err != nil {
		t.Fatalf("MergePreset: %v", err)
	}
	plan, err := target.PlanWrite(ctx, desired)
	if err != nil {
		t.Fatalf("PlanWrite: %v", err)
	}
	if plan.Title != "应用 npm 目录配置" {
		t.Errorf("PlanWrite title = %q, want 应用 npm 目录配置", plan.Title)
	}
	if got, _ := os.ReadFile(npmrc); string(got) != original {
		t.Fatalf("PlanWrite modified .npmrc")
	}
	applyPlan(t, plan)
	got, _ := os.ReadFile(npmrc)
	text := string(got)
	for _, want := range []string{
		"# keep",
		"registry=https://registry.npmmirror.com/",
		"//registry.npmjs.org/:_authToken=secret",
		"strict-ssl=false",
		"prefix=" + prefix,
		"cache=" + cache,
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing %q in:\n%s", want, text)
		}
	}
	state, err = target.State(ctx)
	if err != nil || state.Values["prefix"] != prefix || state.Values["cache"] != cache {
		t.Fatalf("state after write = %+v err=%v", state, err)
	}
	if _, err := target.PlanWrite(ctx, state.Values); err == nil || !strings.Contains(err.Error(), "没有变化") {
		t.Fatalf("expected no-change error, got %v", err)
	}
	if _, err := target.PlanWrite(ctx, map[string]string{"registry": state.Values["registry"], "prefix": "relative/path"}); err == nil {
		t.Fatalf("expected relative prefix rejection")
	}
	if _, err := target.PlanWrite(ctx, map[string]string{"registry": state.Values["registry"], "cache": "bad\nvalue"}); err == nil {
		t.Fatalf("expected newline cache rejection")
	}
	// Empty values remove prefix/cache lines.
	cleared, _ := MergePreset(state.Values, target.Info.Presets, "", map[string]string{"prefix": "", "cache": ""})
	planClear, err := target.PlanWrite(ctx, cleared)
	if err != nil {
		t.Fatalf("PlanWrite clear: %v", err)
	}
	applyPlan(t, planClear)
	got, _ = os.ReadFile(npmrc)
	text = string(got)
	if strings.Contains(text, "prefix=") || strings.Contains(text, "cache=") {
		t.Fatalf("prefix/cache should be removed:\n%s", text)
	}
	if !strings.Contains(text, "//registry.npmjs.org/:_authToken=secret") {
		t.Fatalf("auth token lost:\n%s", text)
	}
}

func TestMavenTargetLocalRepository(t *testing.T) {
	ctx := context.Background()
	settings := filepath.Join(t.TempDir(), "settings.xml")
	original := `<?xml version="1.0" encoding="UTF-8"?>
<settings xmlns="http://maven.apache.org/SETTINGS/1.0.0">
  <!-- keep comment -->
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
	state, err := target.State(ctx)
	if err != nil {
		t.Fatalf("State: %v", err)
	}
	if state.Values["localRepository"] != "" {
		t.Fatalf("default localRepository = %q", state.Values["localRepository"])
	}
	repo := filepath.Join(t.TempDir(), "m2repo")
	desired, err := MergePreset(state.Values, target.Info.Presets, "aliyun", map[string]string{"localRepository": repo})
	if err != nil {
		t.Fatalf("MergePreset: %v", err)
	}
	plan, err := target.PlanWrite(ctx, desired)
	if err != nil {
		t.Fatalf("PlanWrite: %v", err)
	}
	if got, _ := os.ReadFile(settings); string(got) != original {
		t.Fatalf("PlanWrite modified settings.xml")
	}
	applyPlan(t, plan)
	got, _ := os.ReadFile(settings)
	text := string(got)
	for _, want := range []string{
		"<!-- keep comment -->",
		"<id>other</id>",
		"<id>lambda-mirror</id>",
		"<localRepository>" + repo + "</localRepository>",
		"<id>p1</id>",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("settings.xml missing %q:\n%s", want, text)
		}
	}
	state, err = target.State(ctx)
	if err != nil || state.Values["localRepository"] != repo || state.Values["url"] != "https://maven.aliyun.com/repository/public" {
		t.Fatalf("state after write = %+v err=%v", state, err)
	}
	if _, err := target.PlanWrite(ctx, state.Values); err == nil || !strings.Contains(err.Error(), "没有变化") {
		t.Fatalf("expected no-change error, got %v", err)
	}
	if _, err := target.PlanWrite(ctx, map[string]string{"url": state.Values["url"], "localRepository": "relative/repo"}); err == nil {
		t.Fatalf("expected relative localRepository rejection")
	}
	if _, err := target.PlanWrite(ctx, map[string]string{"url": state.Values["url"], "localRepository": repo + "\nX"}); err == nil {
		t.Fatalf("expected newline localRepository rejection")
	}

	// Partial desired map preserves existing mirror/localRepository values.
	plan2, err := target.PlanWrite(ctx, map[string]string{"localRepository": filepath.Join(t.TempDir(), "other-repo")})
	if err != nil {
		t.Fatalf("PlanWrite partial: %v", err)
	}
	applyPlan(t, plan2)
	content, _ := os.ReadFile(settings)
	if n := strings.Count(string(content), "<id>lambda-mirror</id>"); n != 1 {
		t.Fatalf("lambda-mirror count = %d:\n%s", n, content)
	}
	// Clearing removes localRepository only.
	state, _ = target.State(ctx)
	cleared, _ := MergePreset(state.Values, target.Info.Presets, "", map[string]string{"localRepository": ""})
	plan3, err := target.PlanWrite(ctx, cleared)
	if err != nil {
		t.Fatalf("PlanWrite clear: %v", err)
	}
	applyPlan(t, plan3)
	content, _ = os.ReadFile(settings)
	if strings.Contains(string(content), "localRepository") {
		t.Fatalf("localRepository should be removed:\n%s", content)
	}
	if !strings.Contains(string(content), "<id>lambda-mirror</id>") || !strings.Contains(string(content), "<id>p1</id>") {
		t.Fatalf("clearing localRepository lost other content:\n%s", content)
	}

	// Effective local repository helper.
	effective, err := MavenLocalRepository("/home/u", "")
	if err != nil || effective != filepath.Join("/home/u", ".m2", "repository") {
		t.Fatalf("default MavenLocalRepository = %q err=%v", effective, err)
	}
	effective, err = MavenLocalRepository("/home/u", `<settings><localRepository>`+repo+`</localRepository></settings>`)
	if err != nil || effective != repo {
		t.Fatalf("custom MavenLocalRepository = %q err=%v", effective, err)
	}
	if _, err := MavenLocalRepository("/home/u", `<settings><localRepository>relative</localRepository></settings>`); err == nil {
		t.Fatalf("expected relative localRepository error")
	}
	if _, err := MavenLocalRepository("/home/u", `<settings><broken`); err == nil {
		t.Fatalf("expected malformed XML error")
	}
	if _, err := SetMavenLocalRepository(`<settings></settings>`, "relative"); err == nil {
		t.Fatalf("expected SetMavenLocalRepository relative rejection")
	}
}
