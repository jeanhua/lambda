package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode"

	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
	"github.com/jeanhua/lambda/internal/fsutil"
	"github.com/jeanhua/lambda/internal/planner"
)

const quarantineIndexSchema = 1

type quarantineIndex struct {
	SchemaVersion int                       `json:"schemaVersion"`
	Records       []domain.QuarantineRecord `json:"records"`
}

func (e *Engine) quarantineIndexPath() string {
	return filepath.Join(e.Runtime.Paths.QuarantineDir, "index.json")
}

func (e *Engine) loadQuarantineLocked() (quarantineIndex, error) {
	idx := quarantineIndex{SchemaVersion: quarantineIndexSchema, Records: []domain.QuarantineRecord{}}
	path := e.quarantineIndexPath()
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return idx, nil
		}
		return idx, fmt.Errorf("读取隔离区索引失败: %w", err)
	}
	if len(strings.TrimSpace(string(data))) == 0 {
		return idx, nil
	}
	var loaded quarantineIndex
	if err := json.Unmarshal(data, &loaded); err != nil {
		return idx, fmt.Errorf("隔离区索引 %s 损坏: %w", path, err)
	}
	if loaded.SchemaVersion > quarantineIndexSchema {
		return idx, fmt.Errorf("隔离区索引版本 %d 高于当前支持的版本", loaded.SchemaVersion)
	}
	if loaded.Records == nil {
		loaded.Records = []domain.QuarantineRecord{}
	}
	return loaded, nil
}

func (e *Engine) saveQuarantineLocked(idx quarantineIndex) error {
	idx.SchemaVersion = quarantineIndexSchema
	if idx.Records == nil {
		idx.Records = []domain.QuarantineRecord{}
	}
	dir := e.Runtime.Paths.QuarantineDir
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("创建隔离区目录失败: %w", err)
	}
	data, err := json.MarshalIndent(idx, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return fsutil.AtomicWriteFile(e.quarantineIndexPath(), data, 0o600)
}

func quarantineName(name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return "item"
	}
	var b strings.Builder
	for _, r := range name {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '-' || r == '_' || r == '.' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
		if b.Len() >= 40 {
			break
		}
	}
	s := strings.Trim(b.String(), ".")
	if s == "" {
		return "item"
	}
	return s
}

func (e *Engine) validateQuarantinePath(path string) error {
	dir := e.Runtime.Paths.QuarantineDir
	if strings.TrimSpace(dir) == "" || strings.TrimSpace(path) == "" {
		return fmt.Errorf("隔离区路径为空")
	}
	if !core.IsWithin(dir, path) || core.SamePath(dir, path) {
		return fmt.Errorf("路径 %s 不在 Lambda 隔离区内，拒绝操作", path)
	}
	return nil
}

// movePath moves a file or directory, falling back to copy+remove when the
// rename crosses filesystems.
func movePath(ctx context.Context, src, dst string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if _, err := os.Lstat(dst); err == nil {
		return fmt.Errorf("目标路径已存在: %s", dst)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return fmt.Errorf("创建目标父目录失败: %w", err)
	}
	if err := os.Rename(src, dst); err == nil {
		return nil
	}
	info, err := os.Lstat(src)
	if err != nil {
		return err
	}
	if info.IsDir() {
		if err := fsutil.CopyDir(ctx, src, dst, nil); err != nil {
			_ = fsutil.SafeRemoveAll(dst)
			return err
		}
	} else {
		if err := fsutil.CopyFile(src, dst, info.Mode().Perm()); err != nil {
			_ = os.Remove(dst)
			return err
		}
	}
	if err := fsutil.SafeRemoveAll(src); err != nil {
		return fmt.Errorf("数据已复制到 %s，但移除源路径 %s 失败: %w", dst, src, err)
	}
	return nil
}

// quarantineLocation moves a cache directory into Lambda's quarantine area and
// records how to restore it.
func (e *Engine) quarantineLocation(ctx context.Context, loc domain.StorageLocation) (domain.QuarantineRecord, error) {
	e.quarantineMu.Lock()
	defer e.quarantineMu.Unlock()
	idx, err := e.loadQuarantineLocked()
	if err != nil {
		return domain.QuarantineRecord{}, err
	}
	now := e.Runtime.NowTime()
	id := "q-" + now.Format("20060102-150405") + "-" + randomSuffix(3)
	base := quarantineName(loc.Name)
	if base == "item" {
		base = quarantineName(filepath.Base(loc.Path))
	}
	dest := filepath.Join(e.Runtime.Paths.QuarantineDir, id+"-"+base)
	if err := os.MkdirAll(e.Runtime.Paths.QuarantineDir, 0o700); err != nil {
		return domain.QuarantineRecord{}, fmt.Errorf("创建隔离区失败: %w", err)
	}
	stats, err := fsutil.MeasureDir(ctx, loc.Path)
	if err != nil {
		return domain.QuarantineRecord{}, fmt.Errorf("计算 %s 占用失败: %w", loc.Path, err)
	}
	absOrig, err := filepath.Abs(loc.Path)
	if err != nil {
		return domain.QuarantineRecord{}, err
	}
	if err := movePath(ctx, absOrig, dest); err != nil {
		return domain.QuarantineRecord{}, err
	}
	rec := domain.QuarantineRecord{
		ID:             id,
		Provider:       loc.Provider,
		Name:           loc.Name,
		OriginalPath:   filepath.Clean(absOrig),
		QuarantinePath: dest,
		SizeBytes:      stats.Bytes,
		CreatedAt:      now,
	}
	idx.Records = append(idx.Records, rec)
	if err := e.saveQuarantineLocked(idx); err != nil {
		// Roll back the move so the original location keeps working.
		_ = movePath(context.Background(), dest, absOrig)
		return domain.QuarantineRecord{}, fmt.Errorf("保存隔离区记录失败: %w", err)
	}
	return rec, nil
}

// ListQuarantine returns all quarantine records newest first.
func (e *Engine) ListQuarantine(ctx context.Context) ([]domain.QuarantineRecord, error) {
	e.quarantineMu.Lock()
	idx, err := e.loadQuarantineLocked()
	e.quarantineMu.Unlock()
	if err != nil {
		return nil, err
	}
	out := append([]domain.QuarantineRecord{}, idx.Records...)
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].ID > out[j].ID
		}
		return out[i].CreatedAt.After(out[j].CreatedAt)
	})
	return out, nil
}

func (e *Engine) findQuarantineRecordLocked(id string) (quarantineIndex, int, error) {
	idx, err := e.loadQuarantineLocked()
	if err != nil {
		return idx, -1, err
	}
	for i := range idx.Records {
		if idx.Records[i].ID == id {
			return idx, i, nil
		}
	}
	return idx, -1, fmt.Errorf("隔离记录 %s 不存在", id)
}

// PlanRestoreQuarantine builds a plan that moves a quarantined directory back
// to its original path. It refuses to overwrite an existing path.
func (e *Engine) PlanRestoreQuarantine(ctx context.Context, quarantineID string) (domain.Plan, error) {
	quarantineID = strings.TrimSpace(quarantineID)
	if quarantineID == "" {
		return domain.Plan{}, fmt.Errorf("隔离记录 ID 不能为空")
	}
	e.quarantineMu.Lock()
	idx, pos, err := e.findQuarantineRecordLocked(quarantineID)
	var rec domain.QuarantineRecord
	if err == nil {
		rec = idx.Records[pos]
	}
	e.quarantineMu.Unlock()
	if err != nil {
		return domain.Plan{}, err
	}
	if err := e.validateQuarantinePath(rec.QuarantinePath); err != nil {
		return domain.Plan{}, err
	}
	if _, err := os.Lstat(rec.QuarantinePath); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return domain.Plan{}, fmt.Errorf("隔离目录已不存在: %s", rec.QuarantinePath)
		}
		return domain.Plan{}, fmt.Errorf("无法访问隔离目录: %w", err)
	}
	if _, err := os.Lstat(rec.OriginalPath); err == nil {
		return domain.Plan{}, fmt.Errorf("原位置已存在文件或目录，无法自动恢复: %s", rec.OriginalPath)
	} else if !errors.Is(err, os.ErrNotExist) {
		return domain.Plan{}, fmt.Errorf("无法检查原位置 %s: %w", rec.OriginalPath, err)
	}
	recID := rec.ID
	plan := planner.New(domain.Plan{
		Provider:  rec.Provider,
		Operation: "deps.restore",
		Title:     "恢复隔离目录: " + rec.Name,
		Summary:   fmt.Sprintf("将 %s 从 Lambda 隔离区移回原位置 %s。", rec.QuarantinePath, rec.OriginalPath),
		Steps: []domain.PlanStep{
			planner.Step("移回原位置", "restore", rec.OriginalPath, "low", "原位置不存在时才会恢复，不会覆盖现有文件。"),
			planner.Step("校验恢复结果并更新隔离区索引", "verify", rec.OriginalPath, "low", "确认原目录存在后删除隔离记录。"),
		},
		Warnings:          []string{"恢复后原位置的旧缓存会重新占用磁盘空间。"},
		TargetDescription: rec.OriginalPath,
	}, func(ctx context.Context, rep planner.Reporter) (domain.PlanResult, error) {
		e.quarantineMu.Lock()
		defer e.quarantineMu.Unlock()
		idx, pos, err := e.findQuarantineRecordLocked(recID)
		if err != nil {
			return domain.PlanResult{}, err
		}
		rec := idx.Records[pos]
		if err := e.validateQuarantinePath(rec.QuarantinePath); err != nil {
			return domain.PlanResult{}, err
		}
		if _, err := os.Lstat(rec.QuarantinePath); err != nil {
			return domain.PlanResult{}, fmt.Errorf("隔离目录不存在: %s", rec.QuarantinePath)
		}
		if _, err := os.Lstat(rec.OriginalPath); err == nil {
			return domain.PlanResult{}, fmt.Errorf("原位置已存在文件或目录，无法恢复: %s", rec.OriginalPath)
		}
		rep.Progress(20, "正在移回原位置...")
		if err := movePath(ctx, rec.QuarantinePath, rec.OriginalPath); err != nil {
			return domain.PlanResult{}, err
		}
		if _, err := os.Lstat(rec.OriginalPath); err != nil {
			return domain.PlanResult{}, fmt.Errorf("恢复校验失败: 原位置 %s 不存在", rec.OriginalPath)
		}
		rep.Progress(80, "正在更新隔离区索引...")
		idx.Records = append(idx.Records[:pos], idx.Records[pos+1:]...)
		if err := e.saveQuarantineLocked(idx); err != nil {
			return domain.PlanResult{}, fmt.Errorf("已恢复目录，但更新隔离区索引失败: %w", err)
		}
		rep.Progress(100, "隔离目录已恢复")
		return domain.PlanResult{
			Message:      "已恢复 " + rec.Name + " 到 " + rec.OriginalPath,
			ChangedPaths: []string{rec.OriginalPath, rec.QuarantinePath},
		}, nil
	})
	return e.registerPlan(plan), nil
}

// PlanPurgeQuarantine builds a destructive plan that permanently deletes a
// quarantined directory and removes its record.
func (e *Engine) PlanPurgeQuarantine(ctx context.Context, quarantineID string) (domain.Plan, error) {
	quarantineID = strings.TrimSpace(quarantineID)
	if quarantineID == "" {
		return domain.Plan{}, fmt.Errorf("隔离记录 ID 不能为空")
	}
	e.quarantineMu.Lock()
	idx, pos, err := e.findQuarantineRecordLocked(quarantineID)
	var rec domain.QuarantineRecord
	if err == nil {
		rec = idx.Records[pos]
	}
	e.quarantineMu.Unlock()
	if err != nil {
		return domain.Plan{}, err
	}
	if err := e.validateQuarantinePath(rec.QuarantinePath); err != nil {
		return domain.Plan{}, err
	}
	recID := rec.ID
	plan := planner.New(domain.Plan{
		Provider:  rec.Provider,
		Operation: "deps.purge",
		Title:     "永久删除隔离目录: " + rec.Name,
		Summary:   fmt.Sprintf("永久删除 %s 并移除隔离记录；此操作不可恢复。", rec.QuarantinePath),
		Steps: []domain.PlanStep{
			planner.Step("永久删除隔离数据", "delete", rec.QuarantinePath, "high", "删除后无法通过 Lambda 恢复。"),
			planner.Step("移除隔离记录", "cleanup", "quarantine/index.json", "low", ""),
		},
		Warnings:          []string{"永久删除后无法恢复，请确认不再需要该数据。"},
		Destructive:       true,
		TargetDescription: rec.QuarantinePath,
	}, func(ctx context.Context, rep planner.Reporter) (domain.PlanResult, error) {
		e.quarantineMu.Lock()
		defer e.quarantineMu.Unlock()
		idx, pos, err := e.findQuarantineRecordLocked(recID)
		if err != nil {
			return domain.PlanResult{}, err
		}
		rec := idx.Records[pos]
		if err := e.validateQuarantinePath(rec.QuarantinePath); err != nil {
			return domain.PlanResult{}, err
		}
		rep.Progress(20, "正在永久删除隔离数据...")
		if _, err := os.Lstat(rec.QuarantinePath); err == nil {
			if err := fsutil.SafeRemoveAll(rec.QuarantinePath); err != nil {
				return domain.PlanResult{}, fmt.Errorf("删除隔离目录失败: %w", err)
			}
			if _, err := os.Lstat(rec.QuarantinePath); err == nil {
				return domain.PlanResult{}, fmt.Errorf("删除后隔离目录仍然存在")
			}
		}
		idx.Records = append(idx.Records[:pos], idx.Records[pos+1:]...)
		if err := e.saveQuarantineLocked(idx); err != nil {
			return domain.PlanResult{}, fmt.Errorf("删除数据已成功，但更新隔离区索引失败: %w", err)
		}
		rep.Progress(100, "隔离数据已永久删除")
		return domain.PlanResult{Message: "已永久删除隔离目录 " + rec.QuarantinePath, ChangedPaths: []string{rec.QuarantinePath}}, nil
	})
	return e.registerPlan(plan), nil
}
