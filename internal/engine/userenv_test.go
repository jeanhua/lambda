package engine

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
	"github.com/jeanhua/lambda/internal/store"
)

func TestApplyUserEnvChangeThroughRuntimeHook(t *testing.T) {
	ctx := context.Background()
	paths := testPaths(t)
	rt := core.NewRuntime(paths, core.NoopExecutor{}, nil, "test")
	eng, st, fe := newEngineWithRuntime(t, paths, rt)
	if eng == nil || rt.UserEnv == nil {
		t.Fatal("Engine.New must wire Runtime.UserEnv")
	}

	gopath := filepath.Join(t.TempDir(), "gopath")
	gobin := filepath.Join(t.TempDir(), "gobin")
	changed, err := rt.UserEnv(ctx, core.UserEnvUpdate{
		Set:    map[string]string{"GOPATH": gopath, "GOBIN": gobin},
		Reason: "测试设置",
	})
	if err != nil {
		t.Fatalf("UserEnv set: %v", err)
	}
	if fe.count() != 1 {
		t.Fatalf("Env.Apply calls = %d, want 1", fe.count())
	}
	update := fe.last()
	if update.Reason != "测试设置" || update.Set["GOPATH"] != gopath || update.Set["GOBIN"] != gobin {
		t.Fatalf("env update = %+v", update)
	}
	if len(changed) == 0 || !strings.Contains(strings.Join(changed, "|"), "env-backups") {
		t.Fatalf("changed paths = %v, want backup path", changed)
	}
	snap := st.Snapshot()
	if snap.Activation.ExtraEnv["GOPATH"] != gopath || snap.Activation.ExtraEnv["GOBIN"] != gobin {
		t.Fatalf("ExtraEnv = %+v", snap.Activation.ExtraEnv)
	}
	if snap.Activation.UpdatedAt.IsZero() || snap.Activation.BackupPath == "" {
		t.Fatalf("activation metadata not updated: %+v", snap.Activation)
	}
	if got := rt.Getenv("GOPATH"); got != gopath {
		t.Fatalf("runtime Getenv(GOPATH) = %q, want %q", got, gopath)
	}

	// Unsetting removes the extra and masks the key in runtime env.
	if _, err := rt.UserEnv(ctx, core.UserEnvUpdate{Unset: []string{"GOBIN"}, Reason: "测试移除"}); err != nil {
		t.Fatalf("UserEnv unset: %v", err)
	}
	if fe.count() != 2 {
		t.Fatalf("Env.Apply calls = %d, want 2", fe.count())
	}
	update = fe.last()
	if _, ok := update.Set["GOBIN"]; ok {
		t.Fatalf("GOBIN should not be in Set: %+v", update.Set)
	}
	if len(update.Unset) != 1 || update.Unset[0] != "GOBIN" {
		t.Fatalf("Unset = %v, want [GOBIN]", update.Unset)
	}
	snap = st.Snapshot()
	if _, ok := snap.Activation.ExtraEnv["GOBIN"]; ok {
		t.Fatalf("GOBIN should be removed from ExtraEnv: %+v", snap.Activation.ExtraEnv)
	}
	if got := rt.Getenv("GOBIN"); got != "" {
		t.Fatalf("runtime Getenv(GOBIN) after unset = %q, want empty", got)
	}
	// Setting an empty value behaves as unset.
	if _, err := rt.UserEnv(ctx, core.UserEnvUpdate{Set: map[string]string{"GOPATH": ""}, Reason: "清空"}); err != nil {
		t.Fatalf("UserEnv clear: %v", err)
	}
	snap = st.Snapshot()
	if _, ok := snap.Activation.ExtraEnv["GOPATH"]; ok {
		t.Fatalf("empty value should remove ExtraEnv entry: %+v", snap.Activation.ExtraEnv)
	}
	if got := rt.Getenv("GOPATH"); got != "" {
		t.Fatalf("runtime Getenv(GOPATH) after clear = %q, want empty", got)
	}

	// No-op update does not touch the environment.
	before := fe.count()
	if changed, err := rt.UserEnv(ctx, core.UserEnvUpdate{}); err != nil || len(changed) != 0 || fe.count() != before {
		t.Fatalf("no-op update = (%v, %v), env calls %d -> %d", changed, err, before, fe.count())
	}

	// PATH is never managed through this hook.
	if _, err := rt.UserEnv(ctx, core.UserEnvUpdate{Set: map[string]string{"PATH": "/bin"}}); err == nil || !strings.Contains(err.Error(), "PATH") {
		t.Fatalf("expected PATH set rejection, got %v", err)
	}
	if _, err := rt.UserEnv(ctx, core.UserEnvUpdate{Unset: []string{"PATH"}}); err == nil || !strings.Contains(err.Error(), "PATH") {
		t.Fatalf("expected PATH unset rejection, got %v", err)
	}

	// Keys owned by an active toolchain selection cannot be changed or removed.
	if err := st.Mutate(func(s *store.State) error {
		s.Selections["go"] = domain.Installation{
			ID:         "go:1",
			Provider:   "go",
			Activation: &domain.Activation{Env: map[string]string{"GOROOT": "/managed/go"}},
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := rt.UserEnv(ctx, core.UserEnvUpdate{Set: map[string]string{"GOROOT": "/other"}}); err == nil || !strings.Contains(err.Error(), "由已激活的工具链") {
		t.Fatalf("expected selection conflict on set, got %v", err)
	}
	if _, err := rt.UserEnv(ctx, core.UserEnvUpdate{Unset: []string{"GOROOT"}}); err == nil || !strings.Contains(err.Error(), "由已激活的工具链") {
		t.Fatalf("expected selection conflict on unset, got %v", err)
	}
	if fe.count() != before {
		t.Fatalf("rejected updates must not apply env changes: %d -> %d", before, fe.count())
	}
}
