package config

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jeanhua/lambda/internal/planner"
)

type fakePubEnv struct {
	values   map[string]string
	setCalls int
	failSet  bool
	ignore   map[string]bool
}

func (f *fakePubEnv) Getenv(key string) string {
	return f.values[key]
}

func (f *fakePubEnv) Update(ctx context.Context, set map[string]string, unset []string, _ string) ([]string, error) {
	f.setCalls++
	if f.failSet {
		return nil, context.DeadlineExceeded
	}
	for _, k := range unset {
		delete(f.values, k)
	}
	for k, v := range set {
		if f.ignore[k] {
			continue
		}
		f.values[k] = v
	}
	return []string{"/fake/env-file"}, nil
}

func TestPubTargetInfoAndRead(t *testing.T) {
	env := &fakePubEnv{values: map[string]string{}}
	target := NewPubTarget(nil, PubEnvHooks{Getenv: env.Getenv, UpdateUserEnv: env.Update})
	if target.Info.ID != TargetPubMirror || target.Info.Provider != "flutter" {
		t.Fatalf("target info = %+v", target.Info)
	}
	if target.Info.Name == "" || len(target.Info.Fields) != 2 || len(target.Info.Presets) < 3 {
		t.Fatalf("target info incomplete: %+v", target.Info)
	}
	state, err := target.State(context.Background())
	if err != nil {
		t.Fatalf("State: %v", err)
	}
	if state.Exists || state.Values["PUB_HOSTED_URL"] != "" || state.Values["FLUTTER_STORAGE_BASE_URL"] != "" {
		t.Fatalf("default state = %+v", state)
	}
	if state.ActivePreset != "official" {
		t.Fatalf("default preset = %q", state.ActivePreset)
	}

	env.values["PUB_HOSTED_URL"] = "https://pub.flutter-io.cn"
	env.values["FLUTTER_STORAGE_BASE_URL"] = "https://storage.flutter-io.cn"
	state, err = target.State(context.Background())
	if err != nil {
		t.Fatalf("State (mirror): %v", err)
	}
	if !state.Exists || state.ActivePreset != "flutter-io-cn" {
		t.Fatalf("mirror state = %+v", state)
	}
	if state.Origins["PUB_HOSTED_URL"] != "环境变量" {
		t.Fatalf("origin = %q", state.Origins["PUB_HOSTED_URL"])
	}
}

func TestPubTargetPlanWriteLifecycle(t *testing.T) {
	ctx := context.Background()
	env := &fakePubEnv{values: map[string]string{}}
	target := NewPubTarget(nil, PubEnvHooks{Getenv: env.Getenv, UpdateUserEnv: env.Update})

	if _, err := target.PlanWrite(ctx, map[string]string{"PUB_HOSTED_URL": "", "FLUTTER_STORAGE_BASE_URL": ""}); err == nil || !strings.Contains(err.Error(), "没有变化") {
		t.Fatalf("official default should be no-op, got %v", err)
	}
	for _, bad := range []string{"not-a-url", "ftp://bad", "https://example.com/a b", "https://example.com/\nX=1"} {
		if _, err := target.PlanWrite(ctx, map[string]string{"PUB_HOSTED_URL": bad, "FLUTTER_STORAGE_BASE_URL": ""}); err == nil {
			t.Errorf("PlanWrite accepted invalid URL %q", bad)
		}
		if res := target.TestValues(ctx, map[string]string{"PUB_HOSTED_URL": bad}); res.Reachable {
			t.Errorf("TestValues accepted invalid URL %q", bad)
		}
	}

	desired, err := MergePreset(map[string]string{"PUB_HOSTED_URL": "", "FLUTTER_STORAGE_BASE_URL": ""}, target.Info.Presets, "flutter-io-cn", nil)
	if err != nil {
		t.Fatalf("MergePreset: %v", err)
	}
	plan, err := target.PlanWrite(ctx, desired)
	if err != nil {
		t.Fatalf("PlanWrite: %v", err)
	}
	if len(plan.SnapshotPaths) != 0 {
		t.Fatalf("env target should not snapshot files: %v", plan.SnapshotPaths)
	}
	if !plan.RequiresRestart {
		t.Fatal("plan should require restart")
	}
	if len(plan.Steps) != 2 {
		t.Fatalf("plan steps = %+v", plan.Steps)
	}
	if env.setCalls != 0 {
		t.Fatal("PlanWrite must not apply changes")
	}
	applyPlan(t, plan)
	if env.values["PUB_HOSTED_URL"] != "https://pub.flutter-io.cn" || env.values["FLUTTER_STORAGE_BASE_URL"] != "https://storage.flutter-io.cn" {
		t.Fatalf("env after apply = %+v", env.values)
	}
	state, err := target.State(ctx)
	if err != nil || state.ActivePreset != "flutter-io-cn" || !state.Exists {
		t.Fatalf("state after apply = %+v err=%v", state, err)
	}
	if _, err := target.PlanWrite(ctx, state.Values); err == nil || !strings.Contains(err.Error(), "没有变化") {
		t.Fatalf("expected no-change error, got %v", err)
	}

	// Switching back to official clears both variables.
	official, err := MergePreset(state.Values, target.Info.Presets, "official", nil)
	if err != nil {
		t.Fatalf("MergePreset official: %v", err)
	}
	plan2, err := target.PlanWrite(ctx, official)
	if err != nil {
		t.Fatalf("PlanWrite official: %v", err)
	}
	applyPlan(t, plan2)
	if _, ok := env.values["PUB_HOSTED_URL"]; ok {
		t.Fatalf("PUB_HOSTED_URL should be cleared: %+v", env.values)
	}
	if _, ok := env.values["FLUTTER_STORAGE_BASE_URL"]; ok {
		t.Fatalf("FLUTTER_STORAGE_BASE_URL should be cleared: %+v", env.values)
	}
	state, err = target.State(ctx)
	if err != nil || state.ActivePreset != "official" || state.Exists {
		t.Fatalf("official state = %+v err=%v", state, err)
	}
}

func TestPubTargetWithoutUpdaterAndRollback(t *testing.T) {
	ctx := context.Background()
	env := &fakePubEnv{values: map[string]string{}}
	readOnly := NewPubTarget(nil, PubEnvHooks{Getenv: env.Getenv})
	_, err := readOnly.PlanWrite(ctx, map[string]string{"PUB_HOSTED_URL": "https://mirrors.tuna.tsinghua.edu.cn/dart-pub", "FLUTTER_STORAGE_BASE_URL": ""})
	if err == nil || !strings.Contains(err.Error(), "不支持自动更新用户环境变量") {
		t.Fatalf("expected updater error, got %v", err)
	}

	// UpdateUserEnv failure surfaces as an apply error.
	env.failSet = true
	target := NewPubTarget(nil, PubEnvHooks{Getenv: env.Getenv, UpdateUserEnv: env.Update})
	plan, err := target.PlanWrite(ctx, map[string]string{"PUB_HOSTED_URL": "https://pub.flutter-io.cn", "FLUTTER_STORAGE_BASE_URL": ""})
	if err != nil {
		t.Fatalf("PlanWrite: %v", err)
	}
	if _, err := plan.Apply(ctx, planner.NopReporter{}); err == nil || !strings.Contains(err.Error(), "更新用户环境变量失败") {
		t.Fatalf("expected apply failure, got %v", err)
	}

	// Read-back verification failure triggers rollback of the changed key.
	env2 := &fakePubEnv{values: map[string]string{"PUB_HOSTED_URL": "https://old.example"}, ignore: map[string]bool{"PUB_HOSTED_URL": true}}
	target2 := NewPubTarget(nil, PubEnvHooks{Getenv: env2.Getenv, UpdateUserEnv: env2.Update})
	plan2, err := target2.PlanWrite(ctx, map[string]string{"PUB_HOSTED_URL": "https://pub.flutter-io.cn", "FLUTTER_STORAGE_BASE_URL": ""})
	if err != nil {
		t.Fatalf("PlanWrite 2: %v", err)
	}
	if _, err := plan2.Apply(ctx, planner.NopReporter{}); err == nil || !strings.Contains(err.Error(), "配置校验失败") {
		t.Fatalf("expected verification failure, got %v", err)
	}
	if env2.values["PUB_HOSTED_URL"] != "https://old.example" {
		t.Fatalf("rollback should keep old value: %+v", env2.values)
	}
}

func TestPubTargetTestConnectivity(t *testing.T) {
	ctx := context.Background()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer ts.Close()
	target := NewPubTarget(ts.Client())
	res := target.TestValues(ctx, map[string]string{"PUB_HOSTED_URL": ts.URL})
	if !res.Reachable || res.StatusCode != http.StatusOK || res.TargetID != TargetPubMirror {
		t.Fatalf("connectivity result = %+v", res)
	}
	res = target.TestValues(ctx, map[string]string{"PUB_HOSTED_URL": "::bad"})
	if res.Reachable {
		t.Fatalf("invalid URL should not be reachable: %+v", res)
	}
}
