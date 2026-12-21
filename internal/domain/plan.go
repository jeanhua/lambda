package domain

import "time"

// Plan is a previewable, serializable description of a mutation. Steps are
// informative; execution is attached by the engine in memory.
type Plan struct {
	ID                     string     `json:"id"`
	Provider               string     `json:"provider,omitempty"`
	Operation              string     `json:"operation"`
	Title                  string     `json:"title"`
	Summary                string     `json:"summary,omitempty"`
	Warnings               []string   `json:"warnings,omitempty"`
	Steps                  []PlanStep `json:"steps"`
	RequiresElevation      bool       `json:"requiresElevation,omitempty"`
	RequiresRestart        bool       `json:"requiresRestart,omitempty"`
	Destructive            bool       `json:"destructive,omitempty"`
	Manual                 bool       `json:"manual,omitempty"`
	Commands               []string   `json:"commands,omitempty"`
	EstimatedDownloadBytes int64      `json:"estimatedDownloadBytes,omitempty"`
	EstimatedDiskBytes     int64      `json:"estimatedDiskBytes,omitempty"`
	TargetDescription      string     `json:"targetDescription,omitempty"`
	CreatedAt              time.Time  `json:"createdAt"`
	// ReadOnly marks a plan reconstructed from persisted task history. It can
	// still be previewed, but cannot be applied after the app restarted because
	// its executable closure only exists in memory.
	ReadOnly bool `json:"readOnly,omitempty"`
}

// PlanStep is one human-readable step of a plan.
type PlanStep struct {
	Title       string `json:"title"`
	Description string `json:"description,omitempty"`
	Kind        string `json:"kind,omitempty"`
	Target      string `json:"target,omitempty"`
	Risk        string `json:"risk,omitempty"`
}

// PlanResult summarizes a completed operation.
type PlanResult struct {
	Message      string            `json:"message,omitempty"`
	Outputs      map[string]string `json:"outputs,omitempty"`
	ChangedPaths []string          `json:"changedPaths,omitempty"`
}

// TaskStatus is the lifecycle state of an asynchronous operation.
type TaskStatus string

const (
	TaskPending   TaskStatus = "pending"
	TaskRunning   TaskStatus = "running"
	TaskSucceeded TaskStatus = "succeeded"
	TaskFailed    TaskStatus = "failed"
	TaskCanceled  TaskStatus = "canceled"
)

// Task is a persisted operation record.
type Task struct {
	ID         string     `json:"id"`
	Kind       string     `json:"kind"`
	Title      string     `json:"title"`
	Provider   string     `json:"provider,omitempty"`
	Status     TaskStatus `json:"status"`
	Progress   int        `json:"progress"`
	Message    string     `json:"message,omitempty"`
	Error      string     `json:"error,omitempty"`
	PlanID     string     `json:"planId,omitempty"`
	CreatedAt  time.Time  `json:"createdAt"`
	StartedAt  time.Time  `json:"startedAt,omitempty"`
	FinishedAt time.Time  `json:"finishedAt,omitempty"`
}

// TaskEvent is emitted while a task runs.
type TaskEvent struct {
	Type    string    `json:"type"` // status, progress, log
	Task    Task      `json:"task"`
	Message string    `json:"message,omitempty"`
	Level   string    `json:"level,omitempty"`
	Time    time.Time `json:"time"`
}

// TaskDetail includes the log lines of a task.
type TaskDetail struct {
	Task Task     `json:"task"`
	Logs []string `json:"logs"`
}
