package engine

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jeanhua/lambda/internal/config"
	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
	"github.com/jeanhua/lambda/internal/fsutil"
	"github.com/jeanhua/lambda/internal/planner"
)

// newTestSecretTarget builds a config target with a sensitive field, a
// preset, and change detection used to exercise generic engine features.
func newTestSecretTarget(path string) *config.Target {
	t := &config.Target{}
	t.Info = domain.ConfigTargetInfo{
		ID:   "test.secrets",
		Name: "测试密钥配置",
		Path: path,
		Fields: []domain.ConfigField{
			{Key: "endpoint", Label: "服务地址", Type: "url", Required: true},
			{Key: "mode", Label: "模式", Type: "select"},
			{Key: "token", Label: "访问令牌", Type: "text", Sensitive: true},
		},
		Presets: []domain.ConfigPreset{
			{ID: "mirror-a", Name: "镜像 A", Values: map[string]string{"endpoint": "https://mirror.example/a", "mode": "a"}},
			{ID: "mirror-b", Name: "镜像 B", Values: map[string]string{"endpoint": "https://mirror.example/b", "mode": "b"}},
		},
	}
	known := func(key string) bool { return key == "endpoint" || key == "mode" || key == "token" }
	readValues := func() (map[string]string, bool, error) {
		vals := map[string]string{"endpoint": "", "mode": "a", "token": ""}
		b, err := os.ReadFile(path)
		if err != nil {
			if os.IsNotExist(err) {
				return vals, false, nil
			}
			return nil, false, err
		}
		for _, line := range strings.Split(string(b), "\n") {
			line = strings.TrimSpace(line)
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			k, v, ok := strings.Cut(line, "=")
			if !ok {
				continue
			}
			k = strings.TrimSpace(k)
			if known(k) {
				vals[k] = strings.TrimSpace(v)
			}
		}
		return vals, true, nil
	}
	t.Read = func(ctx context.Context) (config.RawState, error) {
		vals, exists, err := readValues()
		if err != nil {
			return config.RawState{}, err
		}
		return config.RawState{Values: vals, Exists: exists}, nil
	}
	t.PlanWrite = func(ctx context.Context, desired map[string]string) (*planner.Plan, error) {
		endpoint := strings.TrimSpace(desired["endpoint"])
		if !config.ValidHTTPURL(endpoint) {
			return nil, fmt.Errorf("endpoint 必须是 http(s) 地址")
		}
		current, _, err := readValues()
		if err != nil {
			return nil, err
		}
		oldBytes, _ := os.ReadFile(path)
		oldContent := string(oldBytes)
		var updates []config.KeyUpdate
		for _, key := range []string{"endpoint", "mode", "token"} {
			want := strings.TrimSpace(desired[key])
			if want == strings.TrimSpace(current[key]) {
				continue
			}
			if want == "" {
				updates = append(updates, config.KeyUpdate{Key: key, Value: nil})
			} else {
				v := want
				updates = append(updates, config.KeyUpdate{Key: key, Value: &v})
			}
		}
		if len(updates) == 0 {
			return nil, fmt.Errorf("配置没有变化")
		}
		newContent := config.UpdateKeyValueLines(oldContent, updates)
		plan := planner.New(domain.Plan{
			Provider:  "fake",
			Operation: "config.apply",
			Title:     "更新测试配置",
			Steps:     []domain.PlanStep{planner.Step("写入配置", "config", path, "low", "更新测试配置字段")},
			Summary:   "更新 " + path,
		}, func(ctx context.Context, rep planner.Reporter) (domain.PlanResult, error) {
			if err := fsutil.AtomicWriteFile(path, []byte(newContent), 0o600); err != nil {
				return domain.PlanResult{}, err
			}
			return domain.PlanResult{Message: "配置已更新", ChangedPaths: []string{path}}, nil
		})
		plan.SnapshotPaths = []string{path}
		plan.SnapshotTargetID = "test.secrets"
		plan.SnapshotReason = "应用配置前自动备份"
		return plan, nil
	}
	t.Test = func(ctx context.Context, values map[string]string) domain.ConnectivityResult {
		return config.TestHTTP(ctx, &http.Client{Timeout: 5 * time.Second}, "test.secrets", strings.TrimRight(values["endpoint"], "/")+"/health")
	}
	return t
}

func findExportTarget(t *testing.T, bundle domain.ConfigExport, id string) domain.ConfigExportTarget {
	t.Helper()
	for _, tg := range bundle.Targets {
		if tg.TargetID == id {
			return tg
		}
	}
	t.Fatalf("export bundle missing target %s: %+v", id, bundle.Targets)
	return domain.ConfigExportTarget{}
}

func TestConfigSetSnapshotsRestoreExportImportAndTest(t *testing.T) {
	ctx := context.Background()
	paths := testPaths(t)
	npmrcPath := filepath.Join(paths.Home, ".npmrc")
	originalNPM := "# user comment\nregistry=https://registry.npmjs.org/\n//registry.npmjs.org/:_authToken=keep-me\n"
	writeFile(t, npmrcPath, originalNPM)
	secretPath := filepath.Join(paths.Home, "secret.conf")

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("pong"))
	}))
	client := &http.Client{Timeout: 5 * time.Second}

	var secretTarget *config.Target
	secretTarget = newTestSecretTarget(secretPath)
	provider := &fakeProvider{id: "fake", name: "Fake"}
	provider.configFn = func(ctx context.Context, rt *core.Runtime) ([]*config.Target, error) {
		return []*config.Target{config.NewNPMTarget(npmrcPath, client), secretTarget}, nil
	}
	eng, _, _, _ := newTestEngine(t, provider)

	// Catalog and state.
	list, err := eng.ConfigList(ctx)
	if err != nil || len(list) != 2 {
		t.Fatalf("ConfigList = %+v, err=%v", list, err)
	}
	npmID := config.TargetNPMUser
	state, err := eng.ConfigState(ctx, npmID)
	if err != nil {
		t.Fatalf("ConfigState: %v", err)
	}
	if !state.Exists || state.Values["registry"] != config.DefaultNPMRegistry || state.ActivePreset != "official" {
		t.Fatalf("unexpected npm state: %+v", state)
	}
	if _, err := eng.ConfigState(ctx, "does.not.exist"); err == nil {
		t.Fatalf("expected unknown target error")
	}

	// Plan config set: mirror preset, read-only planning.
	plan, err := eng.PlanConfigSet(ctx, domain.ConfigSetRequest{TargetID: npmID, PresetID: "npmmirror"})
	if err != nil {
		t.Fatalf("PlanConfigSet: %v", err)
	}
	if plan.TargetDescription != npmrcPath || plan.Operation != "config.apply" || len(plan.Steps) == 0 {
		t.Fatalf("unexpected plan metadata: %+v", plan)
	}
	if got, _ := os.ReadFile(npmrcPath); string(got) != originalNPM {
		t.Fatalf("planning modified .npmrc")
	}
	if snaps, _ := eng.ConfigSnapshots(ctx, npmID); len(snaps) != 0 {
		t.Fatalf("planning must not create snapshots")
	}
	if _, err := eng.ApplyAndWait(ctx, plan.ID); err != nil {
		t.Fatalf("apply config set: %v", err)
	}
	content, _ := os.ReadFile(npmrcPath)
	if !strings.Contains(string(content), "registry=https://registry.npmmirror.com/") || !strings.Contains(string(content), "# user comment") || !strings.Contains(string(content), "_authToken=keep-me") {
		t.Fatalf("unexpected .npmrc after set:\n%s", content)
	}
	snaps, err := eng.ConfigSnapshots(ctx, npmID)
	if err != nil || len(snaps) != 1 || snaps[0].TargetID != npmID {
		t.Fatalf("snapshots after set = %+v, err=%v", snaps, err)
	}
	state, _ = eng.ConfigState(ctx, npmID)
	if state.ActivePreset != "npmmirror" || state.Values["registry"] != "https://registry.npmmirror.com/" {
		t.Fatalf("unexpected state after set: %+v", state)
	}

	// Validation errors.
	if _, err := eng.PlanConfigSet(ctx, domain.ConfigSetRequest{TargetID: npmID, PresetID: "npmmirror"}); err == nil || !strings.Contains(err.Error(), "没有变化") {
		t.Fatalf("expected no-change error, got %v", err)
	}
	if _, err := eng.PlanConfigSet(ctx, domain.ConfigSetRequest{TargetID: npmID, Values: map[string]string{"bogus": "x"}}); err == nil || !strings.Contains(err.Error(), "不存在配置项") {
		t.Fatalf("expected unknown key error, got %v", err)
	}
	if _, err := eng.PlanConfigSet(ctx, domain.ConfigSetRequest{TargetID: npmID, PresetID: "nope"}); err == nil || !strings.Contains(err.Error(), "未知的配置预设") {
		t.Fatalf("expected unknown preset error, got %v", err)
	}
	if _, err := eng.PlanConfigSet(ctx, domain.ConfigSetRequest{TargetID: npmID, PresetID: "npmmirror", Values: map[string]string{"registry": "ftp://invalid"}}); err == nil || !strings.Contains(err.Error(), "http(s)") {
		t.Fatalf("expected invalid url error, got %v", err)
	}
	if _, err := eng.PlanConfigSet(ctx, domain.ConfigSetRequest{TargetID: "nope"}); err == nil {
		t.Fatalf("expected unknown target error")
	}

	// Preset + custom value.
	plan2, err := eng.PlanConfigSet(ctx, domain.ConfigSetRequest{TargetID: npmID, PresetID: "npmmirror", Values: map[string]string{"proxy": "http://127.0.0.1:7890"}})
	if err != nil {
		t.Fatalf("PlanConfigSet proxy: %v", err)
	}
	if _, err := eng.ApplyAndWait(ctx, plan2.ID); err != nil {
		t.Fatalf("apply proxy: %v", err)
	}
	content, _ = os.ReadFile(npmrcPath)
	if !strings.Contains(string(content), "proxy=http://127.0.0.1:7890") {
		t.Fatalf("proxy not written:\n%s", content)
	}
	snaps, _ = eng.ConfigSnapshots(ctx, npmID)
	if len(snaps) != 2 {
		t.Fatalf("expected 2 npm snapshots, got %d", len(snaps))
	}

	// Restore the oldest snapshot (the original content), which takes a fresh backup first.
	originalSnap := snaps[len(snaps)-1]
	restorePlan, err := eng.PlanRestoreSnapshot(ctx, originalSnap.ID)
	if err != nil {
		t.Fatalf("PlanRestoreSnapshot: %v", err)
	}
	if got, _ := os.ReadFile(npmrcPath); !strings.Contains(string(got), "proxy=http://127.0.0.1:7890") {
		t.Fatalf("restore planning must not change file")
	}
	if _, err := eng.ApplyAndWait(ctx, restorePlan.ID); err != nil {
		t.Fatalf("apply restore: %v", err)
	}
	content, _ = os.ReadFile(npmrcPath)
	if string(content) != originalNPM {
		t.Fatalf("restored content mismatch:\n%s", content)
	}
	snaps, _ = eng.ConfigSnapshots(ctx, npmID)
	if len(snaps) != 3 {
		t.Fatalf("expected 3 npm snapshots after restore, got %d", len(snaps))
	}
	if _, err := eng.PlanRestoreSnapshot(ctx, "snap-missing"); err == nil {
		t.Fatalf("expected missing snapshot error")
	}

	// Secret target: file initially missing.
	plan3, err := eng.PlanConfigSet(ctx, domain.ConfigSetRequest{
		TargetID: "test.secrets", PresetID: "mirror-a", Values: map[string]string{"token": "s3cr3t"},
	})
	if err != nil {
		t.Fatalf("PlanConfigSet secret: %v", err)
	}
	if _, err := os.Stat(secretPath); !os.IsNotExist(err) {
		t.Fatalf("planning must not create secret file")
	}
	if _, err := eng.ApplyAndWait(ctx, plan3.ID); err != nil {
		t.Fatalf("apply secret: %v", err)
	}
	secretContent, _ := os.ReadFile(secretPath)
	for _, want := range []string{"endpoint=https://mirror.example/a", "token=s3cr3t"} {
		if !strings.Contains(string(secretContent), want) {
			t.Fatalf("secret file missing %q:\n%s", want, secretContent)
		}
	}
	secretState, err := eng.ConfigState(ctx, "test.secrets")
	if err != nil || !secretState.Exists || secretState.Values["mode"] != "a" || secretState.ActivePreset != "mirror-a" {
		t.Fatalf("unexpected secret state: %+v err=%v", secretState, err)
	}
	secretSnaps, _ := eng.ConfigSnapshots(ctx, "test.secrets")
	if len(secretSnaps) != 1 || !secretSnaps[0].Missing {
		t.Fatalf("expected a missing-file snapshot, got %+v", secretSnaps)
	}

	// Export redacts sensitive values unless requested.
	bundle, err := eng.ConfigExport(ctx, false)
	if err != nil {
		t.Fatalf("ConfigExport: %v", err)
	}
	if bundle.SchemaVersion != 1 || bundle.IncludeSecrets || len(bundle.Targets) != 2 {
		t.Fatalf("unexpected bundle header: %+v", bundle)
	}
	if tg := findExportTarget(t, bundle, "test.secrets"); tg.Values["token"] != "" || tg.Values["endpoint"] != "https://mirror.example/a" {
		t.Fatalf("secret export not redacted: %+v", tg)
	}
	if tg := findExportTarget(t, bundle, npmID); tg.Values["registry"] != config.DefaultNPMRegistry {
		t.Fatalf("unexpected npm export values: %+v", tg)
	}
	bundleWithSecrets, err := eng.ConfigExport(ctx, true)
	if err != nil {
		t.Fatalf("ConfigExport with secrets: %v", err)
	}
	if tg := findExportTarget(t, bundleWithSecrets, "test.secrets"); tg.Values["token"] != "s3cr3t" {
		t.Fatalf("secret export with secrets missing token: %+v", tg)
	}

	// Prepare local state: move npm to npmmirror and secret to mirror-b with local token.
	prepNPM, err := eng.PlanConfigSet(ctx, domain.ConfigSetRequest{TargetID: npmID, PresetID: "npmmirror"})
	if err != nil {
		t.Fatalf("prep npm: %v", err)
	}
	if _, err := eng.ApplyAndWait(ctx, prepNPM.ID); err != nil {
		t.Fatalf("apply prep npm: %v", err)
	}
	prepSecret, err := eng.PlanConfigSet(ctx, domain.ConfigSetRequest{TargetID: "test.secrets", PresetID: "mirror-b", Values: map[string]string{"token": "local-token"}})
	if err != nil {
		t.Fatalf("prep secret: %v", err)
	}
	if _, err := eng.ApplyAndWait(ctx, prepSecret.ID); err != nil {
		t.Fatalf("apply prep secret: %v", err)
	}

	// Restore the missing-file snapshot: file should be removed and a backup snapshot created.
	secretSnaps, _ = eng.ConfigSnapshots(ctx, "test.secrets")
	var missingSnapID string
	for _, sn := range secretSnaps {
		if sn.Missing {
			missingSnapID = sn.ID
			break
		}
	}
	if missingSnapID == "" {
		t.Fatalf("missing snapshot not found: %+v", secretSnaps)
	}
	removePlan, err := eng.PlanRestoreSnapshot(ctx, missingSnapID)
	if err != nil {
		t.Fatalf("PlanRestoreSnapshot missing: %v", err)
	}
	if _, err := eng.ApplyAndWait(ctx, removePlan.ID); err != nil {
		t.Fatalf("apply restore missing: %v", err)
	}
	if _, err := os.Stat(secretPath); !os.IsNotExist(err) {
		t.Fatalf("restoring missing snapshot should delete file (err=%v)", err)
	}
	st, _ := eng.ConfigState(ctx, "test.secrets")
	if st.Exists || st.Values["token"] != "" {
		t.Fatalf("state after deleting secret file: %+v", st)
	}
	secretSnaps, _ = eng.ConfigSnapshots(ctx, "test.secrets")
	if len(secretSnaps) != 3 {
		t.Fatalf("expected 3 secret snapshots after restore, got %+v", secretSnaps)
	}

	// Recreate local secret state, then import bundle: blank sensitive value keeps local token.
	prepSecret2, err := eng.PlanConfigSet(ctx, domain.ConfigSetRequest{TargetID: "test.secrets", PresetID: "mirror-a", Values: map[string]string{"token": "local-token"}})
	if err != nil {
		t.Fatalf("prep secret 2: %v", err)
	}
	if _, err := eng.ApplyAndWait(ctx, prepSecret2.ID); err != nil {
		t.Fatalf("apply prep secret 2: %v", err)
	}
	npmBefore, _ := eng.ConfigSnapshots(ctx, npmID)
	secretBefore, _ := eng.ConfigSnapshots(ctx, "test.secrets")

	importBundle := domain.ConfigExport{
		SchemaVersion: 1,
		Targets: []domain.ConfigExportTarget{
			{TargetID: "test.secrets", Provider: "fake", Values: map[string]string{"endpoint": "https://mirror.example/b", "mode": "b", "token": "", "mystery": "ignored"}},
			{TargetID: "unknown.target", Provider: "fake", Values: map[string]string{"x": "y"}},
			{TargetID: npmID, Provider: "node", Values: map[string]string{"registry": "https://registry.npmjs.org/", "proxy": ""}},
		},
	}
	importPlan, err := eng.PlanConfigImport(ctx, importBundle)
	if err != nil {
		t.Fatalf("PlanConfigImport: %v", err)
	}
	joinedWarnings := strings.Join(importPlan.Warnings, "\n")
	if !strings.Contains(joinedWarnings, "unknown.target") || !strings.Contains(joinedWarnings, "mystery") {
		t.Fatalf("missing import warnings: %v", importPlan.Warnings)
	}
	if got, _ := os.ReadFile(secretPath); !strings.Contains(string(got), "endpoint=https://mirror.example/a") {
		t.Fatalf("import planning must not modify files")
	}
	if _, err := eng.ApplyAndWait(ctx, importPlan.ID); err != nil {
		t.Fatalf("apply import: %v", err)
	}
	gotSecret, _ := os.ReadFile(secretPath)
	for _, want := range []string{"endpoint=https://mirror.example/b", "mode=b", "token=local-token"} {
		if !strings.Contains(string(gotSecret), want) {
			t.Fatalf("imported secret missing %q:\n%s", want, gotSecret)
		}
	}
	gotNPM, _ := os.ReadFile(npmrcPath)
	if !strings.Contains(string(gotNPM), "registry=https://registry.npmjs.org/") || strings.Contains(string(gotNPM), "proxy=") || strings.Contains(string(gotNPM), "registry.npmmirror.com") {
		t.Fatalf("unexpected npmrc after import:\n%s", gotNPM)
	}
	if !strings.Contains(string(gotNPM), "_authToken=keep-me") {
		t.Fatalf("auth token lost during import:\n%s", gotNPM)
	}
	npmAfter, _ := eng.ConfigSnapshots(ctx, npmID)
	secretAfter, _ := eng.ConfigSnapshots(ctx, "test.secrets")
	if len(npmAfter) != len(npmBefore)+1 || len(secretAfter) != len(secretBefore)+1 {
		t.Fatalf("import snapshots not created: npm %d→%d secret %d→%d", len(npmBefore), len(npmAfter), len(secretBefore), len(secretAfter))
	}

	// Re-importing the same bundle has no changes (warnings are surfaced).
	if _, err := eng.PlanConfigImport(ctx, importBundle); err == nil || !strings.Contains(err.Error(), "没有需要应用的配置变更") {
		t.Fatalf("expected no-change import error, got %v", err)
	}
	// Empty and future-schema bundles are rejected.
	if _, err := eng.PlanConfigImport(ctx, domain.ConfigExport{SchemaVersion: 1}); err == nil {
		t.Fatalf("expected empty bundle error")
	}
	if _, err := eng.PlanConfigImport(ctx, domain.ConfigExport{SchemaVersion: 99, Targets: importBundle.Targets}); err == nil || !strings.Contains(err.Error(), "版本") {
		t.Fatalf("expected schema error, got %v", err)
	}

	// Connectivity tests: reachable server, invalid URL, unreachable server.
	res, err := eng.ConfigTest(ctx, domain.ConfigTestRequest{TargetID: npmID, Values: map[string]string{"registry": server.URL}})
	if err != nil {
		t.Fatalf("ConfigTest: %v", err)
	}
	if !res.Reachable || res.StatusCode != http.StatusOK || res.TargetID != npmID || !strings.HasSuffix(res.Endpoint, "/-/ping") {
		t.Fatalf("unexpected reachable result: %+v", res)
	}
	bad, err := eng.ConfigTest(ctx, domain.ConfigTestRequest{TargetID: npmID, Values: map[string]string{"registry": "ftp://bad"}})
	if err != nil {
		t.Fatalf("ConfigTest invalid: %v", err)
	}
	if bad.Reachable || !strings.Contains(bad.Message, "http(s)") {
		t.Fatalf("unexpected invalid-url result: %+v", bad)
	}
	server.Close()
	dead, err := eng.ConfigTest(ctx, domain.ConfigTestRequest{TargetID: npmID, Values: map[string]string{"registry": server.URL}})
	if err != nil {
		t.Fatalf("ConfigTest closed server: %v", err)
	}
	if dead.Reachable {
		t.Fatalf("closed server should be unreachable: %+v", dead)
	}
	if _, err := eng.ConfigTest(ctx, domain.ConfigTestRequest{TargetID: "nope"}); err == nil {
		t.Fatalf("expected unknown target test error")
	}
}
