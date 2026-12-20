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

func TestPipTargetLifecycle(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "pip", "pip.conf")
	target := NewPipTarget(path, nil)
	if target.Info.ID != TargetPipConfig || target.Info.Provider != "python" {
		t.Fatalf("target info = %+v", target.Info)
	}
	if target.Info.Name == "" || len(target.Info.Fields) == 0 || len(target.Info.Presets) == 0 {
		t.Fatalf("target info incomplete: %+v", target.Info)
	}
	state, err := target.State(ctx)
	if err != nil {
		t.Fatalf("State (missing): %v", err)
	}
	if state.Exists {
		t.Fatal("missing state should not exist")
	}
	if state.Values["index-url"] != DefaultPipIndexURL || state.ActivePreset != "official" {
		t.Fatalf("missing state = %+v", state)
	}
	if _, err := target.PlanWrite(ctx, map[string]string{"index-url": DefaultPipIndexURL}); err == nil || !strings.Contains(err.Error(), "没有变化") {
		t.Fatalf("official on missing file should be no-op, got %v", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("PlanWrite must not create file: %v", err)
	}
	for _, bad := range []string{"not-a-url", "ftp://bad", "https://example.com/has space", "https://example.com/\n[global]"} {
		if _, err := target.PlanWrite(ctx, map[string]string{"index-url": bad}); err == nil {
			t.Errorf("PlanWrite accepted invalid index-url %q", bad)
		}
		if res := target.TestValues(ctx, map[string]string{"index-url": bad}); res.Reachable {
			t.Errorf("TestValues accepted invalid index-url %q", bad)
		}
	}
	if _, err := target.PlanWrite(ctx, map[string]string{"index-url": ""}); err == nil {
		t.Errorf("PlanWrite accepted empty index-url")
	}

	desired, err := MergePreset(state.Values, target.Info.Presets, "tsinghua", nil)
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
		t.Fatalf("read pip config: %v", err)
	}
	text := string(data)
	const tsinghua = "https://pypi.tuna.tsinghua.edu.cn/simple"
	if !strings.Contains(text, "[global]") || !strings.Contains(text, "index-url = "+tsinghua) {
		t.Fatalf("created pip config = %q", text)
	}
	state2, err := target.State(ctx)
	if err != nil || !state2.Exists || state2.Values["index-url"] != tsinghua || state2.ActivePreset != "tsinghua" {
		t.Fatalf("state after write = %+v err=%v", state2, err)
	}
	if _, err := target.PlanWrite(ctx, state2.Values); err == nil || !strings.Contains(err.Error(), "没有变化") {
		t.Fatalf("expected no-change error, got %v", err)
	}

	desired2, err := MergePreset(state2.Values, target.Info.Presets, "aliyun", nil)
	if err != nil {
		t.Fatalf("MergePreset aliyun: %v", err)
	}
	plan2, err := target.PlanWrite(ctx, desired2)
	if err != nil {
		t.Fatalf("PlanWrite aliyun: %v", err)
	}
	applyPlan(t, plan2)
	data, _ = os.ReadFile(path)
	text = string(data)
	if !strings.Contains(text, "https://mirrors.aliyun.com/pypi/simple/") || strings.Contains(text, "pypi.tuna.tsinghua.edu.cn") {
		t.Fatalf("pip config after switch = %q", text)
	}
}

func TestPipTargetPreservesSectionsAndFormatting(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "pip.conf")
	original := "\ufeff# keep comment\r\n[global]\r\ntimeout = 30\r\nindex-url = https://old.example/simple\r\nextra-index-url = https://extra.example/simple\r\n\r\n[install]\r\nindex-url = https://install-old.example/simple\r\n"
	writeTestFile(t, path, original)

	target := NewPipTarget(path, nil)
	state, err := target.State(ctx)
	if err != nil {
		t.Fatalf("State: %v", err)
	}
	if !state.Exists || state.Values["index-url"] != "https://install-old.example/simple" {
		t.Fatalf("state = %+v", state)
	}
	if len(state.Warnings) == 0 {
		t.Fatalf("expected warning about conflicting index-url values: %+v", state)
	}
	const mirror = "https://pypi.tuna.tsinghua.edu.cn/simple"
	plan, err := target.PlanWrite(ctx, map[string]string{"index-url": mirror})
	if err != nil {
		t.Fatalf("PlanWrite: %v", err)
	}
	if got, _ := os.ReadFile(path); string(got) != original {
		t.Fatalf("PlanWrite modified pip.conf")
	}
	applyPlan(t, plan)
	raw, _ := os.ReadFile(path)
	text := string(raw)
	for _, want := range []string{
		"\ufeff# keep comment",
		"[global]",
		"timeout = 30",
		"index-url = " + mirror,
		"extra-index-url = https://extra.example/simple",
		"[install]",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing %q in:\n%s", want, text)
		}
	}
	if strings.Contains(text, "old.example") {
		t.Fatalf("old index-url should be replaced:\n%s", text)
	}
	if strings.Contains(strings.ReplaceAll(text, "\r\n", ""), "\n") {
		t.Errorf("CRLF line endings were not preserved: %q", text)
	}
	state2, err := target.State(ctx)
	if err != nil || state2.Values["index-url"] != mirror || state2.ActivePreset != "tsinghua" {
		t.Fatalf("state after write = %+v err=%v", state2, err)
	}
	if len(state2.Warnings) != 0 {
		t.Errorf("unexpected warnings after normalization: %v", state2.Warnings)
	}
}

func TestPipTargetInsertsIntoGlobalSection(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name     string
		original string
		want     string
	}{
		{
			name:     "global before install",
			original: "[global]\ntimeout = 60\n\n[install]\nno-cache-dir = true\n",
			want:     "[global]\ntimeout = 60\nindex-url = https://mirrors.aliyun.com/pypi/simple/\n\n[install]\nno-cache-dir = true\n",
		},
		{
			name:     "only download section adds global",
			original: "[download]\nindex-url = https://old.example/simple\n",
			want:     "[download]\nindex-url = https://mirrors.aliyun.com/pypi/simple/\n\n[global]\nindex-url = https://mirrors.aliyun.com/pypi/simple/\n",
		},
		{
			name:     "install only is updated without adding global",
			original: "[install]\nindex-url = https://old.example/simple\n",
			want:     "[install]\nindex-url = https://mirrors.aliyun.com/pypi/simple/\n",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "pip.conf")
			writeTestFile(t, path, tc.original)
			target := NewPipTarget(path, nil)
			plan, err := target.PlanWrite(ctx, map[string]string{"index-url": "https://mirrors.aliyun.com/pypi/simple/"})
			if err != nil {
				t.Fatalf("PlanWrite: %v", err)
			}
			applyPlan(t, plan)
			raw, _ := os.ReadFile(path)
			if string(raw) != tc.want {
				t.Fatalf("content =\n%q\nwant\n%q", string(raw), tc.want)
			}
		})
	}
}

func TestPipTargetConnectivity(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	target := NewPipTarget(filepath.Join(t.TempDir(), "pip.conf"), srv.Client())
	res := target.TestValues(context.Background(), map[string]string{"index-url": srv.URL})
	if !res.Reachable || res.StatusCode != http.StatusOK || res.TargetID != TargetPipConfig {
		t.Fatalf("pip mirror test = %+v", res)
	}
	if res.Message == "" || res.TestedAt.IsZero() {
		t.Fatalf("pip mirror test metadata missing: %+v", res)
	}
}
