package engine

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/jeanhua/lambda/internal/domain"
	"github.com/jeanhua/lambda/internal/fsutil"
	"github.com/jeanhua/lambda/internal/planner"
)

type taskEntry struct {
	task   domain.Task
	cancel context.CancelFunc
	done   chan struct{}
}

// TaskManager persists task metadata and logs under a directory and emits
// progress events to registered listeners.
type TaskManager struct {
	dir string
	now func() time.Time

	mu       sync.Mutex
	loaded   bool
	entries  map[string]*taskEntry
	emitter  func(domain.TaskEvent)
	logLimit int
}

// NewTaskManager creates a task manager rooted at dir. Tasks are loaded
// lazily from disk so previous sessions remain visible.
func NewTaskManager(dir string, now func() time.Time) *TaskManager {
	if now == nil {
		now = time.Now
	}
	return &TaskManager{
		dir:      dir,
		now:      now,
		entries:  map[string]*taskEntry{},
		logLimit: 2000,
	}
}

// SetEmitter registers the single event callback used for live updates.
func (m *TaskManager) SetEmitter(fn func(domain.TaskEvent)) {
	m.mu.Lock()
	m.emitter = fn
	m.mu.Unlock()
}

// SetDir switches the directory used to persist task metadata and logs.
// Entries already loaded stay in memory; future writes go to dir.
func (m *TaskManager) SetDir(dir string) {
	m.mu.Lock()
	m.dir = dir
	m.mu.Unlock()
}

func (m *TaskManager) loadLocked() {
	if m.loaded {
		return
	}
	m.loaded = true
	if m.dir == "" {
		return
	}
	entries, err := os.ReadDir(m.dir)
	if err != nil {
		return
	}
	for _, de := range entries {
		if de.IsDir() || !strings.HasSuffix(de.Name(), ".json") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(m.dir, de.Name()))
		if err != nil {
			continue
		}
		var t domain.Task
		if err := json.Unmarshal(data, &t); err != nil || t.ID == "" {
			continue
		}
		if _, exists := m.entries[t.ID]; exists {
			continue
		}
		m.entries[t.ID] = &taskEntry{task: t}
	}
}

func (m *TaskManager) taskPath(id string) string {
	return filepath.Join(m.dir, id+".json")
}

func (m *TaskManager) logPath(id string) string {
	return filepath.Join(m.dir, id+".log")
}

func validPlanFileID(id string) bool {
	if id == "" || len(id) > 100 {
		return false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_' {
			continue
		}
		return false
	}
	return true
}

// SavePlan persists a plan snapshot under the tasks directory so the plan can
// still be previewed from task history after the application restarts.
func (m *TaskManager) SavePlan(plan domain.Plan) error {
	if !validPlanFileID(plan.ID) {
		return fmt.Errorf("无效的方案 ID %q", plan.ID)
	}
	m.mu.Lock()
	dir := m.dir
	m.mu.Unlock()
	if dir == "" {
		return nil
	}
	plansDir := filepath.Join(dir, "plans")
	if err := os.MkdirAll(plansDir, 0o700); err != nil {
		return err
	}
	plan.ReadOnly = false
	data, err := json.MarshalIndent(plan, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return fsutil.AtomicWriteFile(filepath.Join(plansDir, plan.ID+".json"), data, 0o600)
}

// LoadPlan loads a persisted plan snapshot from task history and marks it
// read-only because it cannot be applied after a restart.
func (m *TaskManager) LoadPlan(id string) (domain.Plan, error) {
	if !validPlanFileID(id) {
		return domain.Plan{}, fmt.Errorf("方案 %q 不存在或已过期，请重新生成", id)
	}
	m.mu.Lock()
	dir := m.dir
	m.mu.Unlock()
	if dir == "" {
		return domain.Plan{}, fmt.Errorf("方案 %q 不存在或已过期，请重新生成", id)
	}
	data, err := os.ReadFile(filepath.Join(dir, "plans", id+".json"))
	if err != nil {
		return domain.Plan{}, fmt.Errorf("方案 %q 不存在或已过期，请重新生成", id)
	}
	var plan domain.Plan
	if err := json.Unmarshal(data, &plan); err != nil || plan.ID != id {
		return domain.Plan{}, fmt.Errorf("方案 %q 不存在或已过期，请重新生成", id)
	}
	plan.ReadOnly = true
	return plan, nil
}

func (m *TaskManager) saveTaskLocked(t domain.Task) {
	if m.dir == "" {
		return
	}
	if err := os.MkdirAll(m.dir, 0o700); err != nil {
		return
	}
	data, err := json.MarshalIndent(t, "", "  ")
	if err != nil {
		return
	}
	data = append(data, '\n')
	_ = fsutil.AtomicWriteFile(m.taskPath(t.ID), data, 0o600)
}

func (m *TaskManager) emit(ev domain.TaskEvent) {
	m.mu.Lock()
	fn := m.emitter
	m.mu.Unlock()
	if fn != nil {
		fn(ev)
	}
}

func newTaskID(now time.Time) string {
	var b [3]byte
	_, _ = rand.Read(b[:])
	return "task-" + now.Format("20060102-150405") + "-" + hex.EncodeToString(b[:])
}

// Create registers a new pending task and persists it.
func (m *TaskManager) Create(kind, title, provider, planID string) domain.Task {
	m.mu.Lock()
	m.loadLocked()
	now := m.now()
	id := newTaskID(now)
	for {
		if _, exists := m.entries[id]; !exists {
			break
		}
		id = newTaskID(now)
	}
	t := domain.Task{
		ID:        id,
		Kind:      kind,
		Title:     title,
		Provider:  provider,
		Status:    domain.TaskPending,
		PlanID:    planID,
		CreatedAt: now,
	}
	m.entries[id] = &taskEntry{task: t, done: make(chan struct{})}
	m.saveTaskLocked(t)
	m.mu.Unlock()
	m.emit(domain.TaskEvent{Type: "status", Task: t, Message: t.Message, Time: m.now()})
	return t
}

// SetCancel attaches a cancel function to a pending or running task.
func (m *TaskManager) SetCancel(id string, cancel context.CancelFunc) {
	m.mu.Lock()
	if e, ok := m.entries[id]; ok {
		e.cancel = cancel
	}
	m.mu.Unlock()
}

// MarkRunning transitions a task to running.
func (m *TaskManager) MarkRunning(id string, cancel context.CancelFunc) {
	m.mu.Lock()
	m.loadLocked()
	e, ok := m.entries[id]
	if !ok {
		m.mu.Unlock()
		return
	}
	e.cancel = cancel
	now := m.now()
	e.task.Status = domain.TaskRunning
	e.task.StartedAt = now
	e.task.Progress = 0
	if e.task.Message == "" {
		e.task.Message = "任务已开始"
	}
	t := e.task
	m.saveTaskLocked(t)
	m.mu.Unlock()
	m.emit(domain.TaskEvent{Type: "status", Task: t, Message: t.Message, Time: now})
}

// Progress updates a task's progress and message.
func (m *TaskManager) Progress(id string, percent int, message string) {
	if percent < 0 {
		percent = 0
	}
	if percent > 100 {
		percent = 100
	}
	m.mu.Lock()
	m.loadLocked()
	e, ok := m.entries[id]
	if !ok {
		m.mu.Unlock()
		return
	}
	changed := e.task.Progress != percent || (message != "" && e.task.Message != message)
	if !changed {
		m.mu.Unlock()
		return
	}
	e.task.Progress = percent
	if message != "" {
		e.task.Message = message
	}
	t := e.task
	m.saveTaskLocked(t)
	m.mu.Unlock()
	m.emit(domain.TaskEvent{Type: "progress", Task: t, Message: message, Time: m.now()})
}

// Log appends a timestamped line to the task's log file and emits a log event.
func (m *TaskManager) Log(id string, level, message string) {
	level = strings.ToLower(strings.TrimSpace(level))
	if level == "" {
		level = "info"
	}
	m.mu.Lock()
	m.loadLocked()
	e, ok := m.entries[id]
	if !ok {
		m.mu.Unlock()
		return
	}
	t := e.task
	now := m.now()
	line := fmt.Sprintf("%s [%s] %s", now.Format("2006-01-02 15:04:05"), strings.ToUpper(level), message)
	if m.dir != "" {
		_ = os.MkdirAll(m.dir, 0o700)
		if f, err := os.OpenFile(m.logPath(id), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600); err == nil {
			_, _ = f.WriteString(line + "\n")
			_ = f.Close()
		}
	}
	m.mu.Unlock()
	m.emit(domain.TaskEvent{Type: "log", Task: t, Message: message, Level: level, Time: now})
}

// Finish moves a task to a terminal status and closes its done channel.
func (m *TaskManager) Finish(id string, status domain.TaskStatus, message, errText string) {
	m.mu.Lock()
	m.loadLocked()
	e, ok := m.entries[id]
	if !ok {
		m.mu.Unlock()
		return
	}
	now := m.now()
	e.task.Status = status
	e.task.FinishedAt = now
	if message != "" {
		e.task.Message = message
	}
	e.task.Error = errText
	if status == domain.TaskSucceeded {
		e.task.Progress = 100
	}
	if status == domain.TaskFailed && errText != "" {
		// Write the failure to the log as well for later inspection.
		if m.dir != "" {
			_ = os.MkdirAll(m.dir, 0o700)
			if f, err := os.OpenFile(m.logPath(id), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600); err == nil {
				_, _ = f.WriteString(fmt.Sprintf("%s [ERROR] %s\n", now.Format("2006-01-02 15:04:05"), errText))
				_ = f.Close()
			}
		}
	}
	e.cancel = nil
	if e.done != nil {
		close(e.done)
		e.done = nil
	}
	t := e.task
	m.saveTaskLocked(t)
	m.mu.Unlock()
	m.emit(domain.TaskEvent{Type: "status", Task: t, Message: t.Message, Level: "error", Time: now})
}

func terminalStatus(s domain.TaskStatus) bool {
	return s == domain.TaskSucceeded || s == domain.TaskFailed || s == domain.TaskCanceled
}

// ActiveCount returns the number of pending or running tasks.
func (m *TaskManager) ActiveCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.loadLocked()
	count := 0
	for _, e := range m.entries {
		if !terminalStatus(e.task.Status) {
			count++
		}
	}
	return count
}

// ClearHistory removes every finished task record, its log file and its plan
// snapshot. Pending or running tasks and the files they still need are kept so
// in-flight execution keeps reporting progress. It returns the number of
// removed task records.
func (m *TaskManager) ClearHistory() (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.loadLocked()
	active := map[string]bool{}
	keptPlans := map[string]bool{}
	removed := 0
	for id, e := range m.entries {
		if !terminalStatus(e.task.Status) {
			active[id] = true
			if e.task.PlanID != "" {
				keptPlans[e.task.PlanID] = true
			}
			continue
		}
		delete(m.entries, id)
		removed++
	}
	dir := m.dir
	if dir == "" {
		return removed, nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return removed, nil
		}
		return removed, fmt.Errorf("读取任务目录失败: %w", err)
	}
	var firstErr error
	recordErr := func(err error) {
		if err != nil && firstErr == nil {
			firstErr = err
		}
	}
	for _, de := range entries {
		name := de.Name()
		full := filepath.Join(dir, name)
		if de.IsDir() {
			if name == "plans" {
				recordErr(clearTaskPlanDir(full, keptPlans))
				continue
			}
			recordErr(fsutil.SafeRemoveAll(full))
			continue
		}
		id := strings.TrimSuffix(strings.TrimSuffix(name, ".json"), ".log")
		if active[id] {
			continue
		}
		recordErr(fsutil.SafeRemoveAll(full))
	}
	return removed, firstErr
}

func clearTaskPlanDir(dir string, keep map[string]bool) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("读取方案记录目录失败: %w", err)
	}
	for _, de := range entries {
		name := de.Name()
		full := filepath.Join(dir, name)
		if !de.IsDir() {
			planID := strings.TrimSuffix(name, ".json")
			if keep[planID] {
				continue
			}
		}
		if err := fsutil.SafeRemoveAll(full); err != nil {
			return err
		}
	}
	return nil
}

// Cancel requests cancellation of a running or pending task.
func (m *TaskManager) Cancel(id string) bool {
	m.mu.Lock()
	m.loadLocked()
	e, ok := m.entries[id]
	if !ok || terminalStatus(e.task.Status) || e.cancel == nil {
		m.mu.Unlock()
		return false
	}
	cancel := e.cancel
	m.mu.Unlock()
	cancel()
	return true
}

// Wait blocks until the task reaches a terminal state or ctx is canceled.
func (m *TaskManager) Wait(ctx context.Context, id string) (domain.Task, error) {
	m.mu.Lock()
	m.loadLocked()
	e, ok := m.entries[id]
	if !ok {
		m.mu.Unlock()
		return domain.Task{}, fmt.Errorf("任务 %s 不存在", id)
	}
	if terminalStatus(e.task.Status) {
		t := e.task
		m.mu.Unlock()
		return t, nil
	}
	done := e.done
	m.mu.Unlock()
	if done == nil {
		return m.Task(id)
	}
	select {
	case <-ctx.Done():
		t, _ := m.Task(id)
		return t, ctx.Err()
	case <-done:
		return m.Task(id)
	}
}

// Task returns a task's current metadata.
func (m *TaskManager) Task(id string) (domain.Task, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.loadLocked()
	e, ok := m.entries[id]
	if !ok {
		return domain.Task{}, fmt.Errorf("任务 %s 不存在", id)
	}
	return e.task, nil
}

// List returns all tasks newest first.
func (m *TaskManager) List() []domain.Task {
	m.mu.Lock()
	m.loadLocked()
	out := make([]domain.Task, 0, len(m.entries))
	for _, e := range m.entries {
		out = append(out, e.task)
	}
	m.mu.Unlock()
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].ID > out[j].ID
		}
		return out[i].CreatedAt.After(out[j].CreatedAt)
	})
	return out
}

// Get returns a task together with its log lines.
func (m *TaskManager) Get(id string) (domain.TaskDetail, error) {
	m.mu.Lock()
	m.loadLocked()
	e, ok := m.entries[id]
	if !ok {
		m.mu.Unlock()
		return domain.TaskDetail{}, fmt.Errorf("任务 %s 不存在", id)
	}
	t := e.task
	dir := m.dir
	m.mu.Unlock()
	logs := []string{}
	if dir != "" {
		if data, err := os.ReadFile(filepath.Join(dir, id+".log")); err == nil {
			text := strings.TrimRight(string(data), "\r\n")
			if text != "" {
				logs = strings.Split(text, "\n")
				if m.logLimit > 0 && len(logs) > m.logLimit {
					logs = logs[len(logs)-m.logLimit:]
				}
			}
		}
	}
	return domain.TaskDetail{Task: t, Logs: logs}, nil
}

// taskReporter adapts a task to planner.Reporter.
type taskReporter struct {
	engine *Engine
	id     string
}

func (r taskReporter) Progress(percent int, message string) {
	r.engine.Tasks.Progress(r.id, percent, message)
}

func (r taskReporter) Log(level, message string) {
	r.engine.Tasks.Log(r.id, level, message)
}

var _ planner.Reporter = taskReporter{}
