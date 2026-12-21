package store

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/jeanhua/lambda/internal/domain"
	"github.com/jeanhua/lambda/internal/fsutil"
)

type snapshotRecord struct {
	domain.ConfigSnapshot
	ContentFile string `json:"contentFile,omitempty"`
	Mode        uint32 `json:"mode,omitempty"`
}

// SnapshotStore stores copies of configuration files before they are changed.
type SnapshotStore struct {
	dir    string
	mu     sync.Mutex
	loaded bool
	items  []snapshotRecord
}

// NewSnapshotStore creates a snapshot store rooted at dir.
func NewSnapshotStore(dir string) *SnapshotStore {
	return &SnapshotStore{dir: dir}
}

func (s *SnapshotStore) indexPath() string { return filepath.Join(s.dir, "index.json") }

// SetDir switches the snapshot directory used for future loads and writes.
func (s *SnapshotStore) SetDir(dir string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.dir = dir
}

// Clear permanently removes every snapshot and its content files and resets
// the in-memory index. The directory is recreated lazily on the next load or
// write.
func (s *SnapshotStore) Clear() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if strings.TrimSpace(s.dir) == "" {
		return fmt.Errorf("快照目录为空")
	}
	if err := fsutil.SafeRemoveAll(s.dir); err != nil {
		return fmt.Errorf("清空配置快照失败: %w", err)
	}
	s.items = nil
	s.loaded = false
	return nil
}

func (s *SnapshotStore) loadLocked() error {
	if s.loaded {
		return nil
	}
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return err
	}
	data, err := os.ReadFile(s.indexPath())
	if err != nil {
		if os.IsNotExist(err) {
			s.loaded = true
			return nil
		}
		return fmt.Errorf("读取快照索引失败: %w", err)
	}
	if len(data) == 0 {
		s.loaded = true
		return nil
	}
	var items []snapshotRecord
	if err := json.Unmarshal(data, &items); err != nil {
		return fmt.Errorf("快照索引损坏: %w", err)
	}
	s.items = items
	s.loaded = true
	return nil
}

func (s *SnapshotStore) saveIndexLocked() error {
	data, err := json.MarshalIndent(s.items, "", "  ")
	if err != nil {
		return err
	}
	return fsutil.AtomicWriteFile(s.indexPath(), append(data, '\n'), 0o600)
}

func newSnapshotID(now time.Time) string {
	var b [3]byte
	_, _ = rand.Read(b[:])
	return fmt.Sprintf("snap-%s-%s", now.Format("20060102-150405"), hex.EncodeToString(b[:]))
}

// Create snapshots the file at path before a mutation. A missing file is
// recorded with Missing=true so a restore can remove a newly created file.
func (s *SnapshotStore) Create(targetID, path, reason string) (domain.ConfigSnapshot, error) {
	if strings.TrimSpace(targetID) == "" {
		return domain.ConfigSnapshot{}, fmt.Errorf("targetID 不能为空")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.loadLocked(); err != nil {
		return domain.ConfigSnapshot{}, err
	}
	now := time.Now()
	id := newSnapshotID(now)
	rec := snapshotRecord{
		ConfigSnapshot: domain.ConfigSnapshot{
			ID:        id,
			TargetID:  targetID,
			Path:      path,
			Reason:    reason,
			CreatedAt: now,
		},
	}
	if path != "" {
		info, err := os.Stat(path)
		switch {
		case err == nil && !info.IsDir():
			content, readErr := os.ReadFile(path)
			if readErr != nil {
				return domain.ConfigSnapshot{}, fmt.Errorf("读取待快照文件失败: %w", readErr)
			}
			name := id + ".bak"
			if err := fsutil.AtomicWriteFile(filepath.Join(s.dir, name), content, 0o600); err != nil {
				return domain.ConfigSnapshot{}, err
			}
			rec.ContentFile = name
			rec.SizeBytes = int64(len(content))
			rec.Mode = uint32(info.Mode().Perm())
		case os.IsNotExist(err):
			rec.Missing = true
		case err != nil:
			return domain.ConfigSnapshot{}, err
		default:
			// Directories are not snapshot-able config files.
			rec.Missing = true
		}
	} else {
		rec.Missing = true
	}
	s.items = append(s.items, rec)
	if err := s.saveIndexLocked(); err != nil {
		s.items = s.items[:len(s.items)-1]
		return domain.ConfigSnapshot{}, err
	}
	return rec.ConfigSnapshot, nil
}

// List returns snapshots newest first, optionally filtered by target ID.
func (s *SnapshotStore) List(targetID string) ([]domain.ConfigSnapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.loadLocked(); err != nil {
		return nil, err
	}
	out := make([]domain.ConfigSnapshot, 0, len(s.items))
	for i := len(s.items) - 1; i >= 0; i-- {
		it := s.items[i]
		if targetID != "" && it.TargetID != targetID {
			continue
		}
		out = append(out, it.ConfigSnapshot)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out, nil
}

// Read returns the snapshot metadata and, when the file existed, its content
// and permission mode.
func (s *SnapshotStore) Read(id string) (domain.ConfigSnapshot, []byte, os.FileMode, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.loadLocked(); err != nil {
		return domain.ConfigSnapshot{}, nil, 0, err
	}
	for _, it := range s.items {
		if it.ID != id {
			continue
		}
		if it.Missing || it.ContentFile == "" {
			return it.ConfigSnapshot, nil, 0o644, nil
		}
		data, err := os.ReadFile(filepath.Join(s.dir, it.ContentFile))
		if err != nil {
			return domain.ConfigSnapshot{}, nil, 0, fmt.Errorf("读取快照内容失败: %w", err)
		}
		mode := os.FileMode(it.Mode)
		if mode == 0 {
			mode = 0o644
		}
		return it.ConfigSnapshot, data, mode, nil
	}
	return domain.ConfigSnapshot{}, nil, 0, fmt.Errorf("快照 %s 不存在", id)
}
