package planner

import (
	"context"
	"errors"
	"testing"

	"github.com/jeanhua/lambda/internal/domain"
)

func TestNewAndStepDefaults(t *testing.T) {
	p := New(domain.Plan{Title: "t"}, nil)
	if p.Steps == nil {
		t.Fatalf("Steps must be non-nil")
	}
	if p.CreatedAt.IsZero() {
		t.Fatalf("CreatedAt must be filled")
	}
	res, err := p.Apply(context.Background(), NopReporter{})
	if err != nil || res.Message != "" {
		t.Fatalf("nil apply = %+v, %v", res, err)
	}
	step := Step("title", "config", "target", "low", "desc")
	if step.Title != "title" || step.Kind != "config" || step.Target != "target" || step.Risk != "low" || step.Description != "desc" {
		t.Fatalf("unexpected step: %+v", step)
	}
	now := p.CreatedAt
	if p2 := New(domain.Plan{CreatedAt: now}, nil); !p2.CreatedAt.Equal(now) {
		t.Fatalf("existing CreatedAt overridden")
	}
}

func TestManualPlanRefusesApply(t *testing.T) {
	var gotProgress []int
	var gotLogs []string
	rep := FuncReporter{
		OnProgress: func(p int, m string) { gotProgress = append(gotProgress, p) },
		OnLog:      func(l, m string) { gotLogs = append(gotLogs, l+":"+m) },
	}
	rep.Progress(10, "x")
	rep.Log("warn", "y")
	if len(gotProgress) != 1 || len(gotLogs) != 1 {
		t.Fatalf("FuncReporter did not forward callbacks")
	}
	FuncReporter{}.Progress(1, "noop")
	FuncReporter{}.Log("info", "noop")

	p := ManualPlan(domain.Plan{Title: "manual"}, []string{"apt install foo", "sudo systemctl restart foo"}, "summary")
	if !p.Manual || p.Summary != "summary" || len(p.Commands) != 2 || len(p.Steps) != 2 {
		t.Fatalf("unexpected manual plan: %+v", p)
	}
	_, err := p.Apply(context.Background(), NopReporter{})
	var manual ErrManualAction
	if !errors.As(err, &manual) {
		t.Fatalf("expected ErrManualAction, got %v", err)
	}
	if len(manual.Commands) != 2 || manual.Commands[0] != "apt install foo" {
		t.Fatalf("unexpected commands: %v", manual.Commands)
	}
	if manual.Error() == "" {
		t.Fatalf("empty error text")
	}
}
