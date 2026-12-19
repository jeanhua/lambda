// Package store persists application state, configuration snapshots and
// task metadata in plain JSON files with atomic writes.
package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/jeanhua/lambda/internal/domain"
	"github.com/jeanhua/lambda/internal/fsutil"
)

const StateSchemaVersion = 1

// ActivationState records the user environment changes Lambda last applied.
type ActivationState struct {
	PathPrefix  []string          `json:"pathPrefix,omitempty"`
	Env         map[string]string `json:"env,omitempty"`
	ExtraPath   []string          `json:"extraPath,omitempty"`
	ExtraEnv    map[string]string `json:"extraEnv,omitempty"`
	UpdatedAt   time.Time         `json:"updatedAt,omitempty"`
	ShellRCPath string            `json:"shellRcPath,omitempty"`
	EnvFile     string            `json:"envFile,omitempty"`
	BackupPath  string            `json:"backupPath,omitempty"`
}

// State is the persistent application state.
type State struct {
	SchemaVersion int                            `json:"schemaVersion"`
	Settings      domain.Settings                `json:"settings"`
	Selections    map[string]domain.Installation `json:"selections,omitempty"`
	Activation    ActivationState                `json:"activation"`
	EnvOverrides  map[string]string              `json:"envOverrides,omitempty"`
}

func defaultState() State {
	return State{
		SchemaVersion: StateSchemaVersion,
		Settings:      domain.Settings{WorkspaceRoots: []string{}, ScanDirs: map[string][]string{}},
		Selections:    map[string]domain.Installation{},
		Activation: ActivationState{
			PathPrefix: []string{},
			Env:        map[string]string{},
			ExtraPath:  []string{},
			ExtraEnv:   map[string]string{},
		},
		EnvOverrides: map[string]string{},
	}
}

// Store provides synchronized access to State.
type Store struct {
	path  string
	mu    sync.Mutex
	state State
}

// Open loads state from path or creates default state when the file does not
// exist. The file is not written until the first mutation.
func Open(path string) (*Store, error) {
	s := &Store{path: path, state: defaultState()}
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return s, nil
		}
		return nil, fmt.Errorf("读取状态文件失败: %w", err)
	}
	if len(data) == 0 {
		return s, nil
	}
	var st State
	if err := json.Unmarshal(data, &st); err != nil {
		return nil, fmt.Errorf("状态文件 %s 损坏: %w", path, err)
	}
	if st.SchemaVersion == 0 {
		st.SchemaVersion = StateSchemaVersion
	}
	if st.SchemaVersion > StateSchemaVersion {
		return nil, fmt.Errorf("状态文件版本 %d 高于当前支持的版本 %d，请升级 Lambda", st.SchemaVersion, StateSchemaVersion)
	}
	if st.Settings.WorkspaceRoots == nil {
		st.Settings.WorkspaceRoots = []string{}
	}
	if st.Settings.ScanDirs == nil {
		st.Settings.ScanDirs = map[string][]string{}
	}
	if st.Selections == nil {
		st.Selections = map[string]domain.Installation{}
	}
	if st.Activation.PathPrefix == nil {
		st.Activation.PathPrefix = []string{}
	}
	if st.Activation.Env == nil {
		st.Activation.Env = map[string]string{}
	}
	if st.Activation.ExtraPath == nil {
		st.Activation.ExtraPath = []string{}
	}
	if st.Activation.ExtraEnv == nil {
		st.Activation.ExtraEnv = map[string]string{}
	}
	if st.EnvOverrides == nil {
		st.EnvOverrides = map[string]string{}
	}
	s.state = st
	return s, nil
}

func cloneState(st State) State {
	data, err := json.Marshal(st)
	if err != nil {
		return st
	}
	var out State
	if err := json.Unmarshal(data, &out); err != nil {
		return st
	}
	if out.Settings.WorkspaceRoots == nil {
		out.Settings.WorkspaceRoots = []string{}
	}
	if out.Settings.ScanDirs == nil {
		out.Settings.ScanDirs = map[string][]string{}
	}
	if out.Selections == nil {
		out.Selections = map[string]domain.Installation{}
	}
	if out.Activation.PathPrefix == nil {
		out.Activation.PathPrefix = []string{}
	}
	if out.Activation.Env == nil {
		out.Activation.Env = map[string]string{}
	}
	if out.Activation.ExtraPath == nil {
		out.Activation.ExtraPath = []string{}
	}
	if out.Activation.ExtraEnv == nil {
		out.Activation.ExtraEnv = map[string]string{}
	}
	if out.EnvOverrides == nil {
		out.EnvOverrides = map[string]string{}
	}
	return out
}

// Snapshot returns a deep copy of the state.
func (s *Store) Snapshot() State {
	s.mu.Lock()
	defer s.mu.Unlock()
	return cloneState(s.state)
}

// Mutate applies fn to a copy of the state and persists it atomically. If fn
// or the write fails, the in-memory state is left unchanged.
func (s *Store) Mutate(fn func(*State) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := cloneState(s.state)
	if err := fn(&next); err != nil {
		return err
	}
	next.SchemaVersion = StateSchemaVersion
	data, err := json.MarshalIndent(next, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	if err := os.MkdirAll(filepath.Dir(s.path), 0o755); err != nil {
		return err
	}
	if err := fsutil.AtomicWriteFile(s.path, data, 0o600); err != nil {
		return fmt.Errorf("保存状态失败: %w", err)
	}
	s.state = next
	return nil
}

// WriteStateFile atomically persists st at path using the same schema and
// formatting as Store.Mutate.
func WriteStateFile(path string, st State) error {
	st.SchemaVersion = StateSchemaVersion
	if st.Settings.WorkspaceRoots == nil {
		st.Settings.WorkspaceRoots = []string{}
	}
	if st.Settings.ScanDirs == nil {
		st.Settings.ScanDirs = map[string][]string{}
	}
	if st.Selections == nil {
		st.Selections = map[string]domain.Installation{}
	}
	if st.EnvOverrides == nil {
		st.EnvOverrides = map[string]string{}
	}
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	if err := fsutil.AtomicWriteFile(path, data, 0o600); err != nil {
		return fmt.Errorf("保存状态失败: %w", err)
	}
	return nil
}

// SwitchTo switches the store's backing path and in-memory state to st. The
// file at path is assumed to have been persisted by the caller.
func (s *Store) SwitchTo(path string, st State) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.path = path
	s.state = cloneState(st)
}
