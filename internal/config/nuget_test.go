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

func TestNuGetTargetLifecycle(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "NuGet", "NuGet.Config")
	target := NewNuGetTarget(path, nil)
	if target.Info.ID != TargetNuGetConfig || target.Info.Provider != "dotnet" {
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
	if state.Values["url"] != DefaultNuGetSource || state.ActivePreset != "official" {
		t.Fatalf("missing state = %+v", state)
	}
	if _, err := target.PlanWrite(ctx, map[string]string{"url": DefaultNuGetSource}); err == nil || !strings.Contains(err.Error(), "没有变化") {
		t.Fatalf("official on missing file should be no-op, got %v", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("PlanWrite must not create file: %v", err)
	}
	for _, bad := range []string{"not-a-url", "ftp://bad", "https://example.com/has space", "https://example.com/\n<add/>"} {
		if _, err := target.PlanWrite(ctx, map[string]string{"url": bad}); err == nil {
			t.Errorf("PlanWrite accepted invalid url %q", bad)
		}
		if res := target.TestValues(ctx, map[string]string{"url": bad}); res.Reachable {
			t.Errorf("TestValues accepted invalid url %q", bad)
		}
	}
	if _, err := target.PlanWrite(ctx, map[string]string{"url": ""}); err == nil {
		t.Errorf("PlanWrite accepted empty url")
	}

	desired, err := MergePreset(state.Values, target.Info.Presets, "huawei", nil)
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
		t.Fatalf("read NuGet.Config: %v", err)
	}
	text := string(data)
	if !strings.Contains(text, "<?xml") || !strings.Contains(text, "<configuration>") || !strings.Contains(text, "<packageSources>") {
		t.Fatalf("created NuGet.Config = %q", text)
	}
	doc, err := parseNuGetConfig(text)
	if err != nil {
		t.Fatalf("parse created NuGet.Config: %v", err)
	}
	const huawei = "https://repo.huaweicloud.com/repository/nuget/v3/index.json"
	if vals := nugetSourceValues(doc); len(vals) != 1 || vals[0] != huawei {
		t.Fatalf("created package sources = %v, want [%s]", vals, huawei)
	}
	if !strings.Contains(text, `key="nuget.org"`) || !strings.Contains(text, `protocolVersion="3"`) {
		t.Fatalf("created NuGet.Config missing nuget.org attributes: %q", text)
	}
	state2, err := target.State(ctx)
	if err != nil || !state2.Exists || state2.Values["url"] != huawei || state2.ActivePreset != "huawei" {
		t.Fatalf("state after write = %+v err=%v", state2, err)
	}
	if len(state2.Warnings) != 0 {
		t.Errorf("unexpected warnings: %v", state2.Warnings)
	}
	if _, err := target.PlanWrite(ctx, state2.Values); err == nil || !strings.Contains(err.Error(), "没有变化") {
		t.Fatalf("expected no-change error, got %v", err)
	}

	desired2, err := MergePreset(state2.Values, target.Info.Presets, "tencent", nil)
	if err != nil {
		t.Fatalf("MergePreset tencent: %v", err)
	}
	plan2, err := target.PlanWrite(ctx, desired2)
	if err != nil {
		t.Fatalf("PlanWrite tencent: %v", err)
	}
	applyPlan(t, plan2)
	data, _ = os.ReadFile(path)
	doc, err = parseNuGetConfig(string(data))
	if err != nil {
		t.Fatalf("parse switched NuGet.Config: %v", err)
	}
	const tencent = "https://mirrors.cloud.tencent.com/nuget/v3/index.json"
	if vals := nugetSourceValues(doc); len(vals) != 1 || vals[0] != tencent {
		t.Fatalf("switched package sources = %v, want [%s]", vals, tencent)
	}
	if strings.Contains(string(data), "huaweicloud") {
		t.Fatalf("old mirror URL should be replaced:\n%s", data)
	}
}

func TestNuGetTargetPreservesContentAndWarnsDisabled(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "NuGet.Config")
	original := "<?xml version=\"1.0\" encoding=\"utf-8\"?>\r\n" +
		"<!-- keep this comment -->\r\n" +
		"<configuration>\r\n" +
		"  <packageSources>\r\n" +
		"    <!-- custom feed comment -->\r\n" +
		"    <clear />\r\n" +
		"    <add key=\"custom\" value=\"https://my.example/v3/index.json\" protocolVersion=\"3\" />\r\n" +
		"    <add key=\"nuget.org\" value=\"https://api.nuget.org/v3/index.json\" protocolVersion=\"3\" />\r\n" +
		"  </packageSources>\r\n" +
		"  <disabledPackageSources>\r\n" +
		"    <add key=\"nuget.org\" value=\"true\" />\r\n" +
		"  </disabledPackageSources>\r\n" +
		"  <config>\r\n" +
		"    <add key=\"globalPackagesFolder\" value=\"/tmp/packages\" />\r\n" +
		"  </config>\r\n" +
		"</configuration>\r\n"
	writeTestFile(t, path, original)

	target := NewNuGetTarget(path, nil)
	state, err := target.State(ctx)
	if err != nil {
		t.Fatalf("State: %v", err)
	}
	if !state.Exists || state.Values["url"] != DefaultNuGetSource || state.ActivePreset != "official" {
		t.Fatalf("state = %+v", state)
	}
	if len(state.Warnings) == 0 || !strings.Contains(strings.Join(state.Warnings, "\n"), "禁用") {
		t.Fatalf("expected disabled-source warning, got %v", state.Warnings)
	}
	const aliyun = "https://mirrors.aliyun.com/nuget/v3/index.json"
	plan, err := target.PlanWrite(ctx, map[string]string{"url": aliyun})
	if err != nil {
		t.Fatalf("PlanWrite: %v", err)
	}
	if got, _ := os.ReadFile(path); string(got) != original {
		t.Fatalf("PlanWrite modified NuGet.Config")
	}
	applyPlan(t, plan)
	raw, _ := os.ReadFile(path)
	text := string(raw)
	for _, want := range []string{
		"<!-- keep this comment -->",
		"<!-- custom feed comment -->",
		"<clear />",
		`<add key="custom" value="https://my.example/v3/index.json" protocolVersion="3" />`,
		`<add key="nuget.org" value="` + aliyun + `" protocolVersion="3" />`,
		`<add key="nuget.org" value="true" />`,
		`<add key="globalPackagesFolder" value="/tmp/packages" />`,
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing %q in:\n%s", want, text)
		}
	}
	if strings.Contains(strings.ReplaceAll(text, "\r\n", ""), "\n") {
		t.Errorf("CRLF line endings were not preserved: %q", text)
	}
	doc, err := parseNuGetConfig(text)
	if err != nil {
		t.Fatalf("parse result: %v", err)
	}
	if vals := nugetSourceValues(doc); len(vals) != 1 || vals[0] != aliyun {
		t.Fatalf("package sources = %v, want [%s]", vals, aliyun)
	}
	state2, err := target.State(ctx)
	if err != nil || state2.Values["url"] != aliyun || state2.ActivePreset != "aliyun" {
		t.Fatalf("state after write = %+v err=%v", state2, err)
	}
}

func TestNuGetTargetDuplicatesUpdatedTogether(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "NuGet.Config")
	writeTestFile(t, path, `<configuration>
  <packageSources>
    <add key="nuget.org" value="https://old1.example/index.json" />
    <add key="NuGet.org" value="https://old2.example/index.json" />
  </packageSources>
</configuration>
`)
	target := NewNuGetTarget(path, nil)
	state, err := target.State(ctx)
	if err != nil {
		t.Fatalf("State: %v", err)
	}
	if len(state.Warnings) == 0 {
		t.Fatalf("expected duplicate-source warning: %+v", state)
	}
	const mirror = "https://repo.huaweicloud.com/repository/nuget/v3/index.json"
	plan, err := target.PlanWrite(ctx, map[string]string{"url": mirror})
	if err != nil {
		t.Fatalf("PlanWrite: %v", err)
	}
	applyPlan(t, plan)
	raw, _ := os.ReadFile(path)
	doc, err := parseNuGetConfig(string(raw))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	vals := nugetSourceValues(doc)
	if len(vals) != 2 || vals[0] != mirror || vals[1] != mirror {
		t.Fatalf("duplicate sources = %v, want both %q", vals, mirror)
	}
	if strings.Contains(string(raw), "old1") || strings.Contains(string(raw), "old2") {
		t.Fatalf("old URLs should be replaced:\n%s", raw)
	}
	if _, err := target.PlanWrite(ctx, map[string]string{"url": mirror}); err == nil || !strings.Contains(err.Error(), "没有变化") {
		t.Fatalf("expected no-change error, got %v", err)
	}
}

func TestEditNuGetSourceShapes(t *testing.T) {
	const mirror = "https://mirrors.cloud.tencent.com/nuget/v3/index.json"
	cases := []struct {
		name     string
		original string
		wantSub  []string
	}{
		{
			name:     "empty file creates skeleton",
			original: "",
			wantSub:  []string{"<?xml", "<configuration>", "<packageSources>", `key="nuget.org"`, mirror},
		},
		{
			name:     "existing packageSources without nuget.org inserts",
			original: "<configuration>\n  <packageSources>\n    <clear />\n    <add key=\"custom\" value=\"https://custom.example/index.json\" />\n  </packageSources>\n</configuration>\n",
			wantSub:  []string{`<add key="custom" value="https://custom.example/index.json" />`, `key="nuget.org"`, mirror},
		},
		{
			name:     "self closing packageSources expands",
			original: "<configuration>\n  <packageSources />\n</configuration>\n",
			wantSub:  []string{"<packageSources>", "</packageSources>", `key="nuget.org"`, mirror},
		},
		{
			name:     "same line packageSources expands",
			original: "<configuration><packageSources></packageSources></configuration>\n",
			wantSub:  []string{"<packageSources>", "</packageSources>", `key="nuget.org"`, mirror},
		},
		{
			name:     "self closing configuration expands",
			original: "<configuration />\n",
			wantSub:  []string{"<configuration>", "</configuration>", "<packageSources>", `key="nuget.org"`, mirror},
		},
		{
			name:     "missing value attribute is inserted",
			original: "<configuration><packageSources><add key=\"nuget.org\" protocolVersion=\"3\" /></packageSources></configuration>\n",
			wantSub:  []string{`key="nuget.org"`, `value="` + mirror + `"`, `protocolVersion="3"`},
		},
		{
			name:     "single quoted and paired add tags updated",
			original: "<configuration><packageSources><add key='nuget.org' value='https://old.example/index.json'></add></packageSources></configuration>\n",
			wantSub:  []string{`key='nuget.org'`, `value='` + mirror + `'`, "</add>"},
		},
		{
			name:     "commented tags do not confuse editor",
			original: "<configuration>\n  <!-- <packageSources><add key=\"nuget.org\" value=\"https://fake.example/index.json\" /></packageSources> -->\n  <packageSources>\n    <add key=\"custom\" value=\"https://custom.example/index.json\" />\n  </packageSources>\n</configuration>\n",
			wantSub:  []string{`<!-- <packageSources><add key="nuget.org" value="https://fake.example/index.json" /></packageSources> -->`, `key="nuget.org"`, mirror},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := editNuGetSource(tc.original, mirror)
			if err != nil {
				t.Fatalf("editNuGetSource: %v", err)
			}
			doc, err := parseNuGetConfig(got)
			if err != nil {
				t.Fatalf("parse result: %v", err)
			}
			vals := nugetSourceValues(doc)
			if len(vals) == 0 {
				t.Fatalf("result has no nuget.org source:\n%s", got)
			}
			for _, v := range vals {
				if v != mirror {
					t.Fatalf("nuget.org source = %q, want %q\n%s", v, mirror, got)
				}
			}
			for _, want := range tc.wantSub {
				if !strings.Contains(got, want) {
					t.Fatalf("missing %q in:\n%s", want, got)
				}
			}
		})
	}
}

func TestEditNuGetSourceRejectsInvalidInput(t *testing.T) {
	if _, err := editNuGetSource("<configuration></configuration>", "not-a-url"); err == nil {
		t.Fatal("expected invalid URL rejection")
	}
	if _, err := editNuGetSource("<configuration><foo />", DefaultNuGetSource); err == nil {
		t.Fatal("expected missing configuration error")
	}
	if _, err := editNuGetSource("<configuration><packageSources></configuration>", DefaultNuGetSource); err == nil {
		t.Fatal("expected missing packageSources close error")
	}
	path := filepath.Join(t.TempDir(), "NuGet.Config")
	writeTestFile(t, path, "<configuration><packageSources>")
	target := NewNuGetTarget(path, nil)
	if _, err := target.State(context.Background()); err == nil {
		t.Fatal("State should reject malformed NuGet.Config")
	}
	if _, err := target.PlanWrite(context.Background(), map[string]string{"url": DefaultNuGetSource}); err == nil {
		t.Fatal("PlanWrite should reject malformed NuGet.Config")
	}
}

func TestNuGetTargetConnectivity(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	target := NewNuGetTarget(filepath.Join(t.TempDir(), "NuGet.Config"), srv.Client())
	res := target.TestValues(context.Background(), map[string]string{"url": srv.URL})
	if !res.Reachable || res.StatusCode != http.StatusOK || res.TargetID != TargetNuGetConfig {
		t.Fatalf("NuGet mirror test = %+v", res)
	}
	if res.Message == "" || res.TestedAt.IsZero() {
		t.Fatalf("NuGet mirror test metadata missing: %+v", res)
	}
}
