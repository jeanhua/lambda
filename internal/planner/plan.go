// Package planner defines executable plans built by providers and engines.
package planner

import (
	"context"
	"time"

	"github.com/jeanhua/lambda/internal/domain"
)

// Reporter receives progress updates and log lines from an executing plan.
type Reporter interface {
	Progress(percent int, message string)
	Log(level, message string)
}

// FuncReporter adapts callbacks to the Reporter interface.
type FuncReporter struct {
	OnProgress func(percent int, message string)
	OnLog      func(level, message string)
}

func (f FuncReporter) Progress(percent int, message string) {
	if f.OnProgress != nil {
		f.OnProgress(percent, message)
	}
}

func (f FuncReporter) Log(level, message string) {
	if f.OnLog != nil {
		f.OnLog(level, message)
	}
}

// NopReporter discards all progress output.
type NopReporter struct{}

func (NopReporter) Progress(int, string) {}
func (NopReporter) Log(string, string)   {}

// Plan wraps a serializable domain.Plan with its in-memory executor.
type Plan struct {
	domain.Plan

	// Apply performs the planned mutation. The engine assigns Plan.ID and
	// CreatedAt before the plan is exposed or stored.
	Apply func(ctx context.Context, rep Reporter) (domain.PlanResult, error) `json:"-"`

	// Target is the installation produced or activated by this plan. The engine
	// uses it to append activation steps and to persist the selected toolchain.
	Target *domain.Installation `json:"-"`

	// ActivateAfter requests activation of Target once Apply succeeds.
	ActivateAfter bool `json:"-"`

	// RegisterScanDir is an absolute detection directory that the engine adds
	// to the provider's persisted scan dirs after Apply succeeds. Providers set
	// it for custom installation roots so later scans find the new install.
	RegisterScanDir string `json:"-"`

	// SnapshotPaths are files that must be backed up before Apply runs. Used by
	// configuration and cleanup plans so a failed or regretted change can be
	// restored from Lambda's snapshot area.
	SnapshotPaths []string `json:"-"`

	// SnapshotReason is stored with snapshots created for SnapshotPaths.
	SnapshotReason string `json:"-"`

	// SnapshotTargetID groups snapshots created for SnapshotPaths under a
	// configuration target (for example "npm.user").
	SnapshotTargetID string `json:"-"`
}

// New builds a plan and fills in defaults.
func New(p domain.Plan, apply func(ctx context.Context, rep Reporter) (domain.PlanResult, error)) *Plan {
	if p.CreatedAt.IsZero() {
		p.CreatedAt = time.Now()
	}
	if p.Steps == nil {
		p.Steps = []domain.PlanStep{}
	}
	if apply == nil {
		apply = func(context.Context, Reporter) (domain.PlanResult, error) {
			return domain.PlanResult{}, nil
		}
	}
	return &Plan{Plan: p, Apply: apply}
}

// Step is a small helper for building plan steps.
func Step(title, kind, target, risk, description string) domain.PlanStep {
	return domain.PlanStep{
		Title:       title,
		Kind:        kind,
		Target:      target,
		Risk:        risk,
		Description: description,
	}
}

// ManualPlan creates a plan that documents commands the user must run
// themselves (for example system package managers requiring sudo).
func ManualPlan(p domain.Plan, commands []string, summary string) *Plan {
	p.Manual = true
	p.Commands = commands
	if p.Summary == "" {
		p.Summary = summary
	}
	for _, c := range commands {
		p.Steps = append(p.Steps, Step("手动执行命令", "command", c, "medium", "需要你在终端中执行，Lambda 不会自动提权。"))
	}
	return New(p, func(context.Context, Reporter) (domain.PlanResult, error) {
		return domain.PlanResult{}, ErrManualAction{Commands: commands}
	})
}

// ErrManualAction is returned when applying a plan that only documents
// commands for the user to run.
type ErrManualAction struct {
	Commands []string
}

func (e ErrManualAction) Error() string {
	return "该操作需要手动执行命令"
}
