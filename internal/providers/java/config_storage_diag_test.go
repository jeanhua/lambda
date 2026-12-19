package java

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

func TestConfigTargetsExposeMaven(t *testing.T) {
	fake := newFakeExecutor()
	rt, paths, _ := newTestRuntime(t, fake)
	p := &Provider{}

	targets, err := p.ConfigTargets(context.Background(), rt)
	if err != nil {
		t.Fatalf("ConfigTargets error: %v", err)
	}
	if len(targets) != 1 {
		t.Fatalf("len(targets) = %d, want 1", len(targets))
	}
	target := targets[0]
	wantPath := filepath.Join(paths.Home, ".m2", "settings.xml")
	if target.Info.ID != config.TargetMavenSettings || target.Info.Provider != "java" {
		t.Errorf("Info = %+v", target.Info)
	}
	if target.Info.Name == "" || target.Info.Description == "" {
		t.Errorf("Info missing name/description: %+v", target.Info)
	}
	if target.Info.Path != wantPath {
		t.Errorf("Path = %q, want %q", target.Info.Path, wantPath)
	}
	if target.Read == nil || target.PlanWrite == nil || target.Test == nil {
		t.Errorf("target callbacks incomplete")
	}
	// Maven is not installed: no commands may be executed during discovery.
	if calls := fake.callsSnapshot(); len(calls) != 0 {
		t.Errorf("ConfigTargets executed commands: %+v", calls)
	}

	state, err := target.State(context.Background())
	if err != nil {
		t.Fatalf("State error: %v", err)
	}
	if state.Exists {
		t.Errorf("Exists = true, want false before settings.xml is created")
	}
	if state.Values["url"] != "" {
		t.Errorf("url = %q, want empty", state.Values["url"])
	}

	res := target.TestValues(context.Background(), map[string]string{"url": ""})
	if !res.Reachable {
		t.Errorf("official Maven Central test should be reachable: %+v", res)
	}
	if res.TargetID != config.TargetMavenSettings || res.Message == "" {
		t.Errorf("TestValues result = %+v", res)
	}

	// Applying a mirror through the target must round-trip via State.
	mirror := "https://maven.aliyun.com/repository/public"
	plan, err := target.PlanWrite(context.Background(), map[string]string{"url": mirror})
	if err != nil {
		t.Fatalf("PlanWrite error: %v", err)
	}
	if plan == nil || len(plan.Steps) == 0 {
		t.Fatalf("PlanWrite returned invalid plan: %+v", plan)
	}
	if plan.SnapshotPaths == nil || len(plan.SnapshotPaths) != 1 || plan.SnapshotPaths[0] != wantPath {
		t.Errorf("SnapshotPaths = %v, want [%q]", plan.SnapshotPaths, wantPath)
	}
	if _, err := plan.Apply(context.Background(), planner.NopReporter{}); err != nil {
		t.Fatalf("PlanWrite apply error: %v", err)
	}
	state, err = target.State(context.Background())
	if err != nil {
		t.Fatalf("State after write error: %v", err)
	}
	if !state.Exists || state.Values["url"] != mirror {
		t.Errorf("state after write = %+v", state)
	}
	if _, err := os.Stat(wantPath); err != nil {
		t.Errorf("settings.xml not written: %v", err)
	}
	if calls := fake.callsSnapshot(); len(calls) != 0 {
		t.Errorf("unexpected commands during config flow: %+v", calls)
	}
}

func TestStorageLocations(t *testing.T) {
	fake := newFakeExecutor()
	rt, paths, _ := newTestRuntime(t, fake)
	p := &Provider{}

	wantMaven := filepath.Join(paths.Home, ".m2", "repository")
	wantGradle := filepath.Join(paths.Home, ".gradle", "caches")

	locations, err := p.StorageLocations(context.Background(), rt)
	if err != nil {
		t.Fatalf("StorageLocations error: %v", err)
	}
	if len(locations) != 2 {
		t.Fatalf("len(locations) = %d, want 2", len(locations))
	}
	for i, want := range []struct {
		path string
		risk string
	}{
		{wantMaven, "medium"},
		{wantGradle, "low"},
	} {
		loc := locations[i]
		if loc.Provider != "java" || loc.Kind != "cache" {
			t.Errorf("locations[%d] provider/kind = %q/%q", i, loc.Provider, loc.Kind)
		}
		if loc.Path != want.path {
			t.Errorf("locations[%d].Path = %q, want %q", i, loc.Path, want.path)
		}
		if loc.ID != core.LocationID("java", "cache", want.path) {
			t.Errorf("locations[%d].ID = %q", i, loc.ID)
		}
		if !loc.Cleanable {
			t.Errorf("locations[%d].Cleanable = false, want true", i)
		}
		if loc.Risk != want.risk {
			t.Errorf("locations[%d].Risk = %q, want %q", i, loc.Risk, want.risk)
		}
		if loc.Name == "" || loc.Description == "" {
			t.Errorf("locations[%d] missing name/description", i)
		}
		if loc.Exists {
			t.Errorf("locations[%d].Exists = true, want false before dirs exist", i)
		}
	}

	if err := os.MkdirAll(wantMaven, 0o755); err != nil {
		t.Fatalf("mkdir maven: %v", err)
	}
	if err := os.MkdirAll(wantGradle, 0o755); err != nil {
		t.Fatalf("mkdir gradle: %v", err)
	}
	locations, err = p.StorageLocations(context.Background(), rt)
	if err != nil {
		t.Fatalf("StorageLocations error: %v", err)
	}
	if !locations[0].Exists || !locations[1].Exists {
		t.Errorf("Exists flags after mkdir = %v, %v; want true, true", locations[0].Exists, locations[1].Exists)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := p.StorageLocations(ctx, rt); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled StorageLocations error = %v, want context.Canceled", err)
	}
}

func TestDiagnose(t *testing.T) {
	t.Run("no JDK found yields info suggestion", func(t *testing.T) {
		fake := newFakeExecutor()
		rt, _, _ := newTestRuntime(t, fake)
		det := domain.Detection{
			Provider:      "java",
			Found:         false,
			Installations: []domain.Installation{},
			Details:       map[string]string{"detected": "0"},
		}
		findings, err := (&Provider{}).Diagnose(context.Background(), rt, det)
		if err != nil {
			t.Fatalf("Diagnose error: %v", err)
		}
		if len(findings) != 1 {
			t.Fatalf("findings = %+v, want 1", findings)
		}
		f := findings[0]
		if f.ID != "java.no_jdk" || f.Severity != "info" || f.Provider != "java" {
			t.Errorf("finding = %+v", f)
		}
		if f.Title == "" || f.Detail == "" || f.Suggestion == "" {
			t.Errorf("finding missing text: %+v", f)
		}
	})

	t.Run("invalid JAVA_HOME from detection details", func(t *testing.T) {
		fake := newFakeExecutor()
		rt, _, root := newTestRuntime(t, fake)
		missing := filepath.Join(root, "missing-jdk")
		det := domain.Detection{
			Found:         false,
			Installations: []domain.Installation{},
			Details: map[string]string{
				"detected":      "0",
				"javaHome":      missing,
				"javaHomeValid": "false",
			},
		}
		findings, err := (&Provider{}).Diagnose(context.Background(), rt, det)
		if err != nil {
			t.Fatalf("Diagnose error: %v", err)
		}
		if len(findings) != 2 {
			t.Fatalf("findings = %+v, want invalid warning + no JDK info", findings)
		}
		invalid := findings[0]
		if invalid.ID != "java.java_home.invalid" || invalid.Severity != "warning" {
			t.Errorf("first finding = %+v", invalid)
		}
		if !strings.Contains(invalid.Detail, missing) || invalid.Suggestion == "" {
			t.Errorf("invalid finding detail/suggestion = %+v", invalid)
		}
		if findings[1].ID != "java.no_jdk" || findings[1].Severity != "info" {
			t.Errorf("second finding = %+v", findings[1])
		}
		for _, f := range findings {
			if f.ID == "java.java_home.mismatch" {
				t.Errorf("mismatch warning should be suppressed when JAVA_HOME is invalid")
			}
		}
	})

	t.Run("invalid JAVA_HOME computed when details lack validity", func(t *testing.T) {
		fake := newFakeExecutor()
		rt, _, root := newTestRuntime(t, fake)
		missing := filepath.Join(root, "missing-jdk")
		overrideEnv(rt, map[string]string{"JAVA_HOME": missing})
		det := domain.Detection{
			Found:         false,
			Installations: []domain.Installation{},
			Details:       map[string]string{"detected": "0"},
		}
		findings, err := (&Provider{}).Diagnose(context.Background(), rt, det)
		if err != nil {
			t.Fatalf("Diagnose error: %v", err)
		}
		found := false
		for _, f := range findings {
			if f.ID == "java.java_home.invalid" && f.Severity == "warning" {
				found = true
			}
		}
		if !found {
			t.Fatalf("findings = %+v, want invalid JAVA_HOME warning", findings)
		}
	})

	t.Run("invalid JAVA_HOME suppresses mismatch even with PATH java", func(t *testing.T) {
		fake := newFakeExecutor()
		rt, _, root := newTestRuntime(t, fake)
		missing := filepath.Join(root, "missing-jdk")
		homeB, exeB := makeJDKHome(t, filepath.Join(root, "jdkB"), "windows")
		fake.setLookPath("java", exeB)
		det := domain.Detection{
			Found: true,
			Installations: []domain.Installation{{
				Provider: "java", Version: "21.0.5", Path: homeB, Active: true,
			}},
			Details: map[string]string{
				"detected":      "1",
				"javaHome":      missing,
				"javaHomeValid": "false",
				"pathJava":      exeB,
				"pathJavaHome":  homeB,
			},
		}
		findings, err := (&Provider{}).Diagnose(context.Background(), rt, det)
		if err != nil {
			t.Fatalf("Diagnose error: %v", err)
		}
		if len(findings) != 1 || findings[0].ID != "java.java_home.invalid" {
			t.Fatalf("findings = %+v, want only invalid JAVA_HOME warning", findings)
		}
	})

	t.Run("JAVA_HOME differs from PATH java", func(t *testing.T) {
		fake := newFakeExecutor()
		rt, _, root := newTestRuntime(t, fake)
		homeA, _ := makeJDKHome(t, filepath.Join(root, "jdkA"), "windows")
		homeB, exeB := makeJDKHome(t, filepath.Join(root, "jdkB"), "windows")
		overrideEnv(rt, map[string]string{"JAVA_HOME": filepath.Join(root, "jdkA")})
		fake.setLookPath("java", exeB)
		det := domain.Detection{
			Found: true,
			Installations: []domain.Installation{
				{Provider: "java", Version: "21.0.5", Path: homeA},
				{Provider: "java", Version: "17.0.13", Path: homeB, Active: true},
			},
			Details: map[string]string{
				"detected":      "2",
				"javaHome":      filepath.Join(root, "jdkA"),
				"javaHomeValid": "true",
				"pathJava":      exeB,
				"pathJavaHome":  homeB,
			},
		}
		findings, err := (&Provider{}).Diagnose(context.Background(), rt, det)
		if err != nil {
			t.Fatalf("Diagnose error: %v", err)
		}
		if len(findings) != 1 {
			t.Fatalf("findings = %+v, want 1 mismatch warning", findings)
		}
		f := findings[0]
		if f.ID != "java.java_home.mismatch" || f.Severity != "warning" || f.Provider != "java" {
			t.Errorf("finding = %+v", f)
		}
		if !strings.Contains(f.Detail, homeA) || !strings.Contains(f.Detail, homeB) {
			t.Errorf("detail = %q, want both homes", f.Detail)
		}
		if !strings.Contains(f.Suggestion, "激活") || !strings.Contains(f.Suggestion, "JAVA_HOME") {
			t.Errorf("suggestion = %q", f.Suggestion)
		}
	})

	t.Run("mismatch derived from pathJava detail", func(t *testing.T) {
		fake := newFakeExecutor()
		rt, _, root := newTestRuntime(t, fake)
		homeA, _ := makeJDKHome(t, filepath.Join(root, "jdkA"), "windows")
		homeB, exeB := makeJDKHome(t, filepath.Join(root, "jdkB"), "windows")
		det := domain.Detection{
			Found: true,
			Installations: []domain.Installation{{
				Provider: "java", Version: "21.0.5", Path: homeA,
			}},
			Details: map[string]string{
				"detected":      "1",
				"javaHome":      homeA,
				"javaHomeValid": "true",
				"pathJava":      exeB,
			},
		}
		findings, err := (&Provider{}).Diagnose(context.Background(), rt, det)
		if err != nil {
			t.Fatalf("Diagnose error: %v", err)
		}
		if len(findings) != 1 || findings[0].ID != "java.java_home.mismatch" {
			t.Fatalf("findings = %+v, want mismatch warning", findings)
		}
		if !strings.Contains(findings[0].Detail, homeB) {
			t.Errorf("detail = %q, want PATH home %q", findings[0].Detail, homeB)
		}
	})

	t.Run("consistent configuration has no findings", func(t *testing.T) {
		fake := newFakeExecutor()
		rt, _, root := newTestRuntime(t, fake)
		homeA, exeA := makeJDKHome(t, filepath.Join(root, "jdkA"), "windows")
		overrideEnv(rt, map[string]string{"JAVA_HOME": homeA})
		fake.setLookPath("java", exeA)
		det := domain.Detection{
			Found: true,
			Installations: []domain.Installation{{
				Provider: "java", Version: "21.0.5", Path: homeA, Active: true, Managed: true,
			}},
			Details: map[string]string{
				"detected":      "1",
				"javaHome":      homeA,
				"javaHomeValid": "true",
				"pathJava":      exeA,
				"pathJavaHome":  homeA,
			},
		}
		findings, err := (&Provider{}).Diagnose(context.Background(), rt, det)
		if err != nil {
			t.Fatalf("Diagnose error: %v", err)
		}
		if len(findings) != 0 {
			t.Fatalf("findings = %+v, want none", findings)
		}
	})

	t.Run("fallback without details uses live env and active install", func(t *testing.T) {
		fake := newFakeExecutor()
		rt, _, root := newTestRuntime(t, fake)
		homeA, _ := makeJDKHome(t, filepath.Join(root, "jdkA"), "windows")
		overrideEnv(rt, map[string]string{"JAVA_HOME": homeA})
		det := domain.Detection{
			Found: true,
			Installations: []domain.Installation{{
				Provider: "java", Version: "21.0.5", Path: homeA, Active: true,
			}},
		}
		findings, err := (&Provider{}).Diagnose(context.Background(), rt, det)
		if err != nil {
			t.Fatalf("Diagnose error: %v", err)
		}
		if len(findings) != 0 {
			t.Fatalf("findings = %+v, want none for consistent fallback", findings)
		}
	})

	t.Run("cancelled context", func(t *testing.T) {
		fake := newFakeExecutor()
		rt, _, _ := newTestRuntime(t, fake)
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if _, err := (&Provider{}).Diagnose(ctx, rt, domain.Detection{}); !errors.Is(err, context.Canceled) {
			t.Errorf("error = %v, want context.Canceled", err)
		}
	})
}
