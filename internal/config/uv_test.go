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

func TestUVTargetLifecycle(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "uv", "uv.toml")
	target := NewUVTarget(path, nil)
	if target.Info.ID != TargetUVConfig || target.Info.Provider != "uv" {
		t.Fatalf("target info = %+v", target.Info)
	}
	if target.Info.Name == "" || len(target.Info.Fields) != 2 || len(target.Info.Presets) < 3 {
		t.Fatalf("target info incomplete: %+v", target.Info)
	}
	state, err := target.State(ctx)
	if err != nil {
		t.Fatalf("State (missing): %v", err)
	}
	if state.Exists {
		t.Fatal("missing state should not exist")
	}
	if state.Values["index-url"] != DefaultUVIndexURL || state.Values["python-install-mirror"] != "" || state.ActivePreset != "official" {
		t.Fatalf("missing state = %+v", state)
	}
	if _, err := target.PlanWrite(ctx, map[string]string{"index-url": DefaultUVIndexURL}); err == nil || !strings.Contains(err.Error(), "没有变化") {
		t.Fatalf("official on missing file should be no-op, got %v", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("PlanWrite must not create file: %v", err)
	}
	for _, bad := range []string{"", "not-a-url", "ftp://bad", "https://example.com/has space", "https://example.com/\n[[index]]"} {
		if _, err := target.PlanWrite(ctx, map[string]string{"index-url": bad}); err == nil {
			t.Errorf("PlanWrite accepted invalid index-url %q", bad)
		}
		if res := target.TestValues(ctx, map[string]string{"index-url": bad}); res.Reachable {
			t.Errorf("TestValues accepted invalid index-url %q", bad)
		}
	}
	for _, bad := range []string{"ftp://mirror.example/python", "https://mirror.example/has space", "https://mirror.example/\n[key]"} {
		if _, err := target.PlanWrite(ctx, map[string]string{"index-url": DefaultUVIndexURL, "python-install-mirror": bad}); err == nil {
			t.Errorf("PlanWrite accepted invalid python-install-mirror %q", bad)
		}
	}

	// Mirror-only change on a missing file writes python-install-mirror and
	// leaves the official index as the default.
	plan, err := target.PlanWrite(ctx, map[string]string{"index-url": DefaultUVIndexURL, "python-install-mirror": "https://mirror.example/python"})
	if err != nil {
		t.Fatalf("PlanWrite mirror: %v", err)
	}
	if len(plan.SnapshotPaths) != 1 || plan.SnapshotPaths[0] != path {
		t.Fatalf("snapshot paths = %v", plan.SnapshotPaths)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("PlanWrite must not create file before Apply: %v", err)
	}
	applyPlan(t, plan)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read uv.toml: %v", err)
	}
	text := string(data)
	if !strings.Contains(text, "python-install-mirror = \"https://mirror.example/python\"") || strings.Contains(text, "[[index]]") {
		t.Fatalf("mirror-only uv.toml = %q", text)
	}
	state, err = target.State(ctx)
	if err != nil || !state.Exists || state.Values["python-install-mirror"] != "https://mirror.example/python" || state.Values["index-url"] != DefaultUVIndexURL {
		t.Fatalf("state after mirror write = %+v err=%v", state, err)
	}

	const tsinghua = "https://pypi.tuna.tsinghua.edu.cn/simple"
	desired, err := MergePreset(state.Values, target.Info.Presets, "tsinghua", nil)
	if err != nil {
		t.Fatalf("MergePreset: %v", err)
	}
	if desired["python-install-mirror"] != "https://mirror.example/python" {
		t.Fatalf("preset merge must preserve python-install-mirror: %v", desired)
	}
	plan, err = target.PlanWrite(ctx, desired)
	if err != nil {
		t.Fatalf("PlanWrite tsinghua: %v", err)
	}
	applyPlan(t, plan)
	data, _ = os.ReadFile(path)
	text = string(data)
	for _, want := range []string{
		"[[index]]",
		"name = \"lambda-mirror\"",
		"url = \"" + tsinghua + "\"",
		"default = true",
		"python-install-mirror = \"https://mirror.example/python\"",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing %q in:\n%s", want, text)
		}
	}
	state, err = target.State(ctx)
	if err != nil || state.Values["index-url"] != tsinghua || state.ActivePreset != "tsinghua" || state.Values["python-install-mirror"] != "https://mirror.example/python" {
		t.Fatalf("state after tsinghua = %+v err=%v", state, err)
	}
	if _, err := target.PlanWrite(ctx, state.Values); err == nil || !strings.Contains(err.Error(), "没有变化") {
		t.Fatalf("expected no-change error, got %v", err)
	}

	const aliyun = "https://mirrors.aliyun.com/pypi/simple/"
	desired, err = MergePreset(state.Values, target.Info.Presets, "aliyun", nil)
	if err != nil {
		t.Fatalf("MergePreset aliyun: %v", err)
	}
	plan, err = target.PlanWrite(ctx, desired)
	if err != nil {
		t.Fatalf("PlanWrite aliyun: %v", err)
	}
	applyPlan(t, plan)
	data, _ = os.ReadFile(path)
	text = string(data)
	if strings.Count(text, "[[index]]") != 1 || !strings.Contains(text, aliyun) || strings.Contains(text, tsinghua) {
		t.Fatalf("managed index should be updated in place:\n%s", text)
	}

	// Restoring official removes the Lambda-managed index while preserving the
	// Python install mirror.
	state, _ = target.State(ctx)
	desired, _ = MergePreset(state.Values, target.Info.Presets, "official", nil)
	plan, err = target.PlanWrite(ctx, desired)
	if err != nil {
		t.Fatalf("PlanWrite official: %v", err)
	}
	applyPlan(t, plan)
	data, _ = os.ReadFile(path)
	text = string(data)
	if strings.Contains(text, "[[index]]") || strings.Contains(text, "lambda-mirror") || strings.Contains(text, "aliyun") {
		t.Fatalf("official restore left managed index:\n%s", text)
	}
	if !strings.Contains(text, "python-install-mirror") {
		t.Fatalf("official restore removed mirror key:\n%s", text)
	}

	// Clearing the last key deletes the now-empty config file via a snapshot.
	plan, err = target.PlanWrite(ctx, map[string]string{"index-url": DefaultUVIndexURL, "python-install-mirror": ""})
	if err != nil {
		t.Fatalf("PlanWrite clear: %v", err)
	}
	if len(plan.SnapshotPaths) != 1 {
		t.Fatalf("delete plan snapshot paths = %v", plan.SnapshotPaths)
	}
	applyPlan(t, plan)
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("empty uv.toml should be removed: %v", err)
	}
	state, err = target.State(ctx)
	if err != nil || state.Exists || state.Values["index-url"] != DefaultUVIndexURL {
		t.Fatalf("state after clear = %+v err=%v", state, err)
	}
}

func TestUVTargetPreservesLegacyConfigAndFormatting(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "uv.toml")
	original := "\ufeff# keep comment\r\ncache-dir = \"D:\\\\uv-cache\"\r\nindex-url = \"https://old.example/simple\"\r\n\r\n[python]\r\npreferred = \"3.12\"\r\n"
	writeTestFile(t, path, original)
	target := NewUVTarget(path, nil)
	state, err := target.State(ctx)
	if err != nil {
		t.Fatalf("State: %v", err)
	}
	if !state.Exists || state.Values["index-url"] != "https://old.example/simple" {
		t.Fatalf("state = %+v", state)
	}
	if len(state.Warnings) == 0 || !strings.Contains(strings.Join(state.Warnings, " "), "index-url") {
		t.Fatalf("expected legacy index-url warning: %v", state.Warnings)
	}
	const mirror = "https://mirror.example/python"
	const index = "https://pypi.tuna.tsinghua.edu.cn/simple"
	plan, err := target.PlanWrite(ctx, map[string]string{"index-url": index, "python-install-mirror": mirror})
	if err != nil {
		t.Fatalf("PlanWrite: %v", err)
	}
	if got, _ := os.ReadFile(path); string(got) != original {
		t.Fatalf("PlanWrite modified uv.toml")
	}
	applyPlan(t, plan)
	raw, _ := os.ReadFile(path)
	text := string(raw)
	for _, want := range []string{
		"\ufeff# keep comment",
		"cache-dir = \"D:\\\\uv-cache\"",
		"index-url = \"" + index + "\"",
		"python-install-mirror = \"" + mirror + "\"",
		"[python]",
		"preferred = \"3.12\"",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing %q in:\n%s", want, text)
		}
	}
	if strings.Contains(text, "old.example") || strings.Contains(text, "[[index]]") {
		t.Fatalf("legacy line should be updated in place:\n%s", text)
	}
	if strings.Contains(strings.ReplaceAll(text, "\r\n", ""), "\n") {
		t.Fatalf("CRLF line endings were not preserved: %q", text)
	}

	state, err = target.State(ctx)
	if err != nil || state.Values["index-url"] != index || state.Values["python-install-mirror"] != mirror {
		t.Fatalf("state after write = %+v err=%v", state, err)
	}
	// Restoring official removes the legacy key and keeps the unrelated table.
	plan, err = target.PlanWrite(ctx, map[string]string{"index-url": DefaultUVIndexURL, "python-install-mirror": ""})
	if err != nil {
		t.Fatalf("PlanWrite official: %v", err)
	}
	applyPlan(t, plan)
	raw, _ = os.ReadFile(path)
	text = string(raw)
	if strings.Contains(text, "index-url") || strings.Contains(text, "python-install-mirror") {
		t.Fatalf("official restore left legacy keys:\n%s", text)
	}
	for _, want := range []string{"# keep comment", "cache-dir", "[python]", "preferred = \"3.12\""} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing unrelated content %q in:\n%s", want, text)
		}
	}
}

func TestUVTargetPreservesInlineCommentsOnRewrite(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "uv.toml")
	writeTestFile(t, path, "index-url = \"https://old.example/simple\" # legacy keep\npython-install-mirror = \"https://old.example/python\" # mirror keep\n")
	target := NewUVTarget(path, nil)
	const index = "https://pypi.tuna.tsinghua.edu.cn/simple"
	const mirror = "https://mirror.example/python"
	plan, err := target.PlanWrite(ctx, map[string]string{"index-url": index, "python-install-mirror": mirror})
	if err != nil {
		t.Fatalf("PlanWrite: %v", err)
	}
	applyPlan(t, plan)
	raw, _ := os.ReadFile(path)
	text := string(raw)
	for _, want := range []string{
		"index-url = \"" + index + "\" # legacy keep",
		"python-install-mirror = \"" + mirror + "\" # mirror keep",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing %q in:\n%s", want, text)
		}
	}
}

func TestUVTargetUpdatesExternalDefaultIndexInPlace(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "uv.toml")
	original := "[[index]]\nname = \"corp\"\nurl = \"https://corp.example/simple\" # keep inline\ndefault = true\nextra = \"value\"\n\n# next table comment\n[tool.uv]\noffline = false\n"
	writeTestFile(t, path, original)
	target := NewUVTarget(path, nil)
	state, err := target.State(ctx)
	if err != nil {
		t.Fatalf("State: %v", err)
	}
	if state.Values["index-url"] != "https://corp.example/simple" || len(state.Warnings) == 0 {
		t.Fatalf("state = %+v", state)
	}
	const mirror = "https://pypi.tuna.tsinghua.edu.cn/simple"
	plan, err := target.PlanWrite(ctx, map[string]string{"index-url": mirror, "python-install-mirror": ""})
	if err != nil {
		t.Fatalf("PlanWrite: %v", err)
	}
	if len(plan.Warnings) == 0 {
		t.Fatalf("expected current config warnings on plan: %+v", plan)
	}
	applyPlan(t, plan)
	raw, _ := os.ReadFile(path)
	text := string(raw)
	for _, want := range []string{
		"name = \"corp\"",
		"url = \"" + mirror + "\" # keep inline",
		"default = true",
		"extra = \"value\"",
		"# next table comment",
		"[tool.uv]",
		"offline = false",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing %q in:\n%s", want, text)
		}
	}
	if strings.Contains(text, "corp.example") || strings.Contains(text, "lambda-mirror") {
		t.Fatalf("external default should be updated in place:\n%s", text)
	}
	// Restoring official removes the default entry but preserves trailing
	// comments and unrelated tables.
	plan, err = target.PlanWrite(ctx, map[string]string{"index-url": DefaultUVIndexURL, "python-install-mirror": ""})
	if err != nil {
		t.Fatalf("PlanWrite official: %v", err)
	}
	applyPlan(t, plan)
	raw, _ = os.ReadFile(path)
	text = string(raw)
	if strings.Contains(text, "[[index]]") || strings.Contains(text, "corp") {
		t.Fatalf("official restore left default entry:\n%s", text)
	}
	for _, want := range []string{"# next table comment", "[tool.uv]", "offline = false"} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing %q in:\n%s", want, text)
		}
	}
}

func TestUVTargetRejectsConflictingDefaultsAndMalformedTOML(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "uv.toml")
	writeTestFile(t, path, "[[index]]\nname = \"one\"\nurl = \"https://one.example/simple\"\ndefault = true\n\n[[index]]\nname = \"two\"\nurl = \"https://two.example/simple\"\ndefault = true\n")
	target := NewUVTarget(path, nil)
	state, err := target.State(ctx)
	if err != nil {
		t.Fatalf("State: %v", err)
	}
	if len(state.Warnings) == 0 {
		t.Fatalf("expected duplicate default warning: %+v", state)
	}
	if _, err := target.PlanWrite(ctx, map[string]string{"index-url": "https://pypi.tuna.tsinghua.edu.cn/simple", "python-install-mirror": ""}); err == nil {
		t.Fatalf("expected conflicting default entry error")
	}

	badPath := filepath.Join(t.TempDir(), "bad.toml")
	writeTestFile(t, badPath, "[[index]\nthis is not toml\n")
	badTarget := NewUVTarget(badPath, nil)
	if _, err := badTarget.State(ctx); err == nil {
		t.Fatalf("expected TOML parse error")
	}
	if _, err := badTarget.PlanWrite(ctx, map[string]string{"index-url": DefaultUVIndexURL}); err == nil {
		t.Fatalf("expected TOML parse error on PlanWrite")
	}
}

func TestUVTargetInlineIndexArray(t *testing.T) {
	ctx := context.Background()
	const tsinghua = "https://pypi.tuna.tsinghua.edu.cn/simple"

	t.Run("update default and restore official", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "uv.toml")
		original := "index = [{ name = \"corp\", url = \"https://corp.example/simple\", default = true, extra = \"keep\" }]\n# keep trailing comment\ncache-dir = \"/tmp/cache\"\n"
		writeTestFile(t, path, original)
		target := NewUVTarget(path, nil)
		state, err := target.State(ctx)
		if err != nil || state.Values["index-url"] != "https://corp.example/simple" || len(state.Warnings) == 0 {
			t.Fatalf("state = %+v err=%v", state, err)
		}
		plan, err := target.PlanWrite(ctx, map[string]string{"index-url": tsinghua, "python-install-mirror": ""})
		if err != nil {
			t.Fatalf("PlanWrite: %v", err)
		}
		applyPlan(t, plan)
		raw, _ := os.ReadFile(path)
		text := string(raw)
		for _, want := range []string{
			"index = [{ name = \"corp\", url = \"" + tsinghua + "\", default = true, extra = \"keep\" }]",
			"# keep trailing comment",
			"cache-dir = \"/tmp/cache\"",
		} {
			if !strings.Contains(text, want) {
				t.Fatalf("missing %q in:\n%s", want, text)
			}
		}
		if strings.Contains(text, "corp.example") || strings.Contains(text, "[[index]]") {
			t.Fatalf("unexpected output:\n%s", text)
		}
		state, err = target.State(ctx)
		if err != nil || state.Values["index-url"] != tsinghua {
			t.Fatalf("state after update = %+v err=%v", state, err)
		}
		plan, err = target.PlanWrite(ctx, map[string]string{"index-url": DefaultUVIndexURL, "python-install-mirror": ""})
		if err != nil {
			t.Fatalf("PlanWrite official: %v", err)
		}
		applyPlan(t, plan)
		raw, _ = os.ReadFile(path)
		text = string(raw)
		if strings.Contains(text, "index =") || strings.Contains(text, "corp.example") || strings.Contains(text, "lambda-mirror") {
			t.Fatalf("official restore should remove inline index:\n%s", text)
		}
		if !strings.Contains(text, "cache-dir = \"/tmp/cache\"") || !strings.Contains(text, "# keep trailing comment") {
			t.Fatalf("unrelated content lost:\n%s", text)
		}
		state, err = target.State(ctx)
		if err != nil || state.Values["index-url"] != DefaultUVIndexURL {
			t.Fatalf("state after restore = %+v err=%v", state, err)
		}
	})

	t.Run("restore official keeps non-default entries", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "uv.toml")
		original := "index = [{ name = \"extra\", url = \"https://extra.example/simple\" }, { name = \"corp\", url = \"https://corp.example/simple\", default = true }]\n"
		writeTestFile(t, path, original)
		target := NewUVTarget(path, nil)
		plan, err := target.PlanWrite(ctx, map[string]string{"index-url": DefaultUVIndexURL, "python-install-mirror": ""})
		if err != nil {
			t.Fatalf("PlanWrite official: %v", err)
		}
		applyPlan(t, plan)
		raw, _ := os.ReadFile(path)
		text := string(raw)
		if !strings.Contains(text, "name = \"extra\"") || !strings.Contains(text, "https://extra.example/simple") {
			t.Fatalf("non-default entry lost:\n%s", text)
		}
		if strings.Contains(text, "corp") || strings.Contains(text, "default = true") {
			t.Fatalf("default entry should be removed:\n%s", text)
		}
		state, err := target.State(ctx)
		if err != nil || state.Values["index-url"] != DefaultUVIndexURL {
			t.Fatalf("state = %+v err=%v", state, err)
		}
	})

	t.Run("append managed entry when no default exists", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "uv.toml")
		original := "index = [{ name = \"extra\", url = \"https://extra.example/simple\" }]\n"
		writeTestFile(t, path, original)
		target := NewUVTarget(path, nil)
		plan, err := target.PlanWrite(ctx, map[string]string{"index-url": tsinghua, "python-install-mirror": ""})
		if err != nil {
			t.Fatalf("PlanWrite: %v", err)
		}
		applyPlan(t, plan)
		raw, _ := os.ReadFile(path)
		text := string(raw)
		for _, want := range []string{
			"name = \"extra\"",
			"https://extra.example/simple",
			"name = \"lambda-mirror\"",
			tsinghua,
			"default = true",
		} {
			if !strings.Contains(text, want) {
				t.Fatalf("missing %q in:\n%s", want, text)
			}
		}
		if strings.Contains(text, "[[index]]") {
			t.Fatalf("inline array should be edited in place:\n%s", text)
		}
		state, err := target.State(ctx)
		if err != nil || state.Values["index-url"] != tsinghua {
			t.Fatalf("state = %+v err=%v", state, err)
		}
	})

	t.Run("multiline inline array", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "uv.toml")
		original := "index = [\n  { name = \"corp\", url = \"https://corp.example/simple\", default = true },\n]\n"
		writeTestFile(t, path, original)
		target := NewUVTarget(path, nil)
		plan, err := target.PlanWrite(ctx, map[string]string{"index-url": tsinghua, "python-install-mirror": ""})
		if err != nil {
			t.Fatalf("PlanWrite: %v", err)
		}
		applyPlan(t, plan)
		raw, _ := os.ReadFile(path)
		text := string(raw)
		if !strings.Contains(text, tsinghua) || strings.Contains(text, "corp.example") {
			t.Fatalf("multiline inline index not updated:\n%s", text)
		}
		state, err := target.State(ctx)
		if err != nil || state.Values["index-url"] != tsinghua {
			t.Fatalf("state = %+v err=%v", state, err)
		}
	})
}

func TestUVTargetDeletePlanKeepsEnvWarnings(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "uv.toml")
	writeTestFile(t, path, "[[index]]\nname = \"lambda-mirror\"\nurl = \"https://mirrors.aliyun.com/pypi/simple/\"\ndefault = true\n")
	env := map[string]string{"UV_INDEX_URL": "https://env.example/simple"}
	target := NewUVTarget(path, nil, UVConfigHooks{Getenv: func(k string) string { return env[k] }})
	plan, err := target.PlanWrite(ctx, map[string]string{"index-url": DefaultUVIndexURL, "python-install-mirror": ""})
	if err != nil {
		t.Fatalf("PlanWrite: %v", err)
	}
	if len(plan.Warnings) == 0 || !strings.Contains(strings.Join(plan.Warnings, " "), "UV_INDEX_URL") {
		t.Fatalf("delete plan lost env override warnings: %v", plan.Warnings)
	}
	applyPlan(t, plan)
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("managed-only uv.toml should be removed: %v", err)
	}
}

func TestUVTargetEnvOverrideWarnings(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "uv.toml")
	env := map[string]string{
		"UV_DEFAULT_INDEX":         "https://env.example/simple",
		"UV_INDEX_URL":             "https://env-index.example/simple",
		"UV_PYTHON_INSTALL_MIRROR": "https://env-mirror.example/python",
	}
	target := NewUVTarget(path, nil, UVConfigHooks{Getenv: func(k string) string { return env[k] }})
	state, err := target.State(ctx)
	if err != nil {
		t.Fatalf("State: %v", err)
	}
	joined := strings.Join(state.Warnings, " ")
	for key := range env {
		if !strings.Contains(joined, key) {
			t.Fatalf("missing env override warning for %s: %v", key, state.Warnings)
		}
	}
	plan, err := target.PlanWrite(ctx, map[string]string{"index-url": "https://mirrors.aliyun.com/pypi/simple/", "python-install-mirror": ""})
	if err != nil {
		t.Fatalf("PlanWrite: %v", err)
	}
	if len(plan.Warnings) == 0 {
		t.Fatalf("expected env warnings on the plan")
	}
}

func TestUVTargetConnectivity(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	target := NewUVTarget(filepath.Join(t.TempDir(), "uv.toml"), srv.Client())
	res := target.TestValues(context.Background(), map[string]string{"index-url": srv.URL + "/simple"})
	if !res.Reachable || res.StatusCode != http.StatusOK || res.TargetID != TargetUVConfig || res.Endpoint != srv.URL+"/simple" {
		t.Fatalf("uv mirror test = %+v", res)
	}
	if res.Message == "" || res.TestedAt.IsZero() {
		t.Fatalf("uv mirror test metadata missing: %+v", res)
	}
}
