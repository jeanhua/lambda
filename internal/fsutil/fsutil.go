// Package fsutil provides safe filesystem helpers shared by the engine,
// providers and storage management.
package fsutil

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"
)

// AtomicWriteFile writes data to path via a temporary file in the same
// directory and renames it into place. Existing permission bits are preserved.
func AtomicWriteFile(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("创建目录失败: %w", err)
	}
	if info, err := os.Stat(path); err == nil {
		perm = info.Mode().Perm()
	}
	tmp, err := os.CreateTemp(dir, ".lambda-*.tmp")
	if err != nil {
		return fmt.Errorf("创建临时文件失败: %w", err)
	}
	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("写入临时文件失败: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("同步临时文件失败: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("关闭临时文件失败: %w", err)
	}
	_ = os.Chmod(tmpName, perm)
	if err := os.Rename(tmpName, path); err != nil {
		return fmt.Errorf("替换文件失败: %w", err)
	}
	return nil
}

// DirStats is the result of measuring a directory tree.
type DirStats struct {
	Bytes        int64
	Files        int64
	LastModified time.Time
	Skipped      int
}

// measureDirWorkers bounds how many directories are listed concurrently by
// MeasureDir. Walking large caches is latency bound (one readdir/stat batch per
// directory), so a small worker pool cuts scan time noticeably without
// saturating the disk.
func measureDirWorkers() int {
	workers := runtime.GOMAXPROCS(0)
	if workers > 4 {
		workers = 4
	}
	if workers < 1 {
		workers = 1
	}
	return workers
}

// readDirUnsorted reads every entry of dir without sorting them; MeasureDir
// only aggregates sizes so ordering is irrelevant.
func readDirUnsorted(dir string) ([]os.DirEntry, error) {
	f, err := os.Open(dir)
	if err != nil {
		return nil, err
	}
	entries, err := f.ReadDir(-1)
	_ = f.Close()
	if err != nil {
		return nil, err
	}
	return entries, nil
}

// MeasureDir walks root without following symlinks and computes total size,
// file count and the most recent modification time. Directories are visited
// concurrently and cancellation is respected.
func MeasureDir(ctx context.Context, root string) (DirStats, error) {
	var stats DirStats
	if ctx == nil {
		ctx = context.Background()
	}
	info, err := os.Lstat(root)
	if err != nil {
		return stats, err
	}
	if !info.IsDir() {
		stats.Bytes = info.Size()
		stats.Files = 1
		stats.LastModified = info.ModTime()
		return stats, nil
	}

	var (
		mu       sync.Mutex
		queue    = []string{root}
		active   = 1
		walkErr  error
		cond     = sync.NewCond(&mu)
		workers  = measureDirWorkers()
		workerWG sync.WaitGroup
	)
	stats.LastModified = info.ModTime()

	for i := 0; i < workers; i++ {
		workerWG.Add(1)
		go func() {
			defer workerWG.Done()
			for {
				mu.Lock()
				for len(queue) == 0 && active > 0 && walkErr == nil {
					cond.Wait()
				}
				if walkErr != nil || (len(queue) == 0 && active == 0) {
					mu.Unlock()
					return
				}
				dir := queue[len(queue)-1]
				queue = queue[:len(queue)-1]
				mu.Unlock()

				if err := ctx.Err(); err != nil {
					mu.Lock()
					walkErr = err
					queue = nil
					active = 0
					cond.Broadcast()
					mu.Unlock()
					return
				}

				var local DirStats
				var childDirs []string
				entries, readErr := readDirUnsorted(dir)
				if readErr != nil {
					local.Skipped++
				}
				var cancelErr error
				for idx, d := range entries {
					if idx%128 == 127 {
						if err := ctx.Err(); err != nil {
							cancelErr = err
							break
						}
					}
					if d.Type()&os.ModeSymlink != 0 {
						continue
					}
					entryInfo, err := d.Info()
					if err != nil {
						local.Skipped++
						continue
					}
					if entryInfo.ModTime().After(local.LastModified) {
						local.LastModified = entryInfo.ModTime()
					}
					if d.IsDir() {
						childDirs = append(childDirs, filepath.Join(dir, d.Name()))
					} else {
						local.Bytes += entryInfo.Size()
						local.Files++
					}
				}

				mu.Lock()
				stats.Bytes += local.Bytes
				stats.Files += local.Files
				stats.Skipped += local.Skipped
				if local.LastModified.After(stats.LastModified) {
					stats.LastModified = local.LastModified
				}
				if cancelErr != nil {
					walkErr = cancelErr
					queue = nil
					active = 0
					cond.Broadcast()
				} else if walkErr == nil {
					queue = append(queue, childDirs...)
					active += len(childDirs) - 1
					cond.Broadcast()
				}
				mu.Unlock()
			}
		}()
	}
	workerWG.Wait()
	return stats, walkErr
}

// SafeRemoveAll removes path recursively, handling read-only files (common in
// Go module caches) by relaxing permissions and retrying.
func SafeRemoveAll(path string) error {
	if path == "" {
		return fmt.Errorf("拒绝删除空路径")
	}
	clean := filepath.Clean(path)
	if clean == "." || clean == string(filepath.Separator) || clean == filepath.VolumeName(clean)+string(filepath.Separator) {
		return fmt.Errorf("拒绝删除根目录 %q", path)
	}
	if err := os.RemoveAll(clean); err == nil {
		return nil
	}
	// Relax permissions and retry once.
	_ = filepath.WalkDir(clean, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d == nil {
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		if d.IsDir() {
			_ = os.Chmod(p, 0o700)
		} else {
			_ = os.Chmod(p, 0o600)
		}
		return nil
	})
	return os.RemoveAll(clean)
}

// CopyFile copies src to dst atomically (via a temp file and rename).
func CopyFile(src, dst string, perm os.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(dst), ".lambda-copy-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }()
	if _, err := io.Copy(tmp, in); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	_ = os.Chmod(tmpName, perm)
	return os.Rename(tmpName, dst)
}

// isAtomicTempName reports whether name is a temporary file created by
// AtomicWriteFile.
func isAtomicTempName(name string) bool {
	return strings.HasPrefix(name, ".lambda-") && strings.HasSuffix(name, ".tmp")
}

// isTransientSharingError reports whether err is a Windows sharing/lock
// violation that typically clears immediately when a file is being rotated.
func isTransientSharingError(err error) bool {
	if runtime.GOOS != "windows" {
		return false
	}
	var errno syscall.Errno
	if !errors.As(err, &errno) {
		return false
	}
	// ERROR_SHARING_VIOLATION (32), ERROR_LOCK_VIOLATION (33).
	return errno == 32 || errno == 33
}

// openForCopy opens a source file for reading, retrying brief Windows sharing
// violations caused by concurrent atomic renames of live files.
func openForCopy(ctx context.Context, path string) (*os.File, error) {
	const attempts = 6
	for i := 0; ; i++ {
		f, err := os.Open(path)
		if err == nil || !isTransientSharingError(err) || i >= attempts-1 {
			return f, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(time.Duration(i+1) * 10 * time.Millisecond):
		}
	}
}

// CopyDir copies src recursively into dst (which must not exist or be empty).
// Symlinks are recreated as symlinks. progress receives copied byte counts.
// Directories and read-only files are created writable first and have their
// original permission bits restored after the copy completes, so read-only
// caches (such as Go module caches) can be copied on every platform.
// Regular files are copied concurrently without per-file fsync, which keeps
// large caches with many small files fast on Windows. Files that disappear
// from src while the copy is running are skipped, and lambda atomic-write temp
// files are ignored, so live trees can be copied safely.
func CopyDir(ctx context.Context, src, dst string, progress func(copied int64)) error {
	info, err := os.Stat(src)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("%s 不是目录", src)
	}
	if _, err := os.Lstat(dst); err == nil {
		return fmt.Errorf("目标目录 %s 已存在", dst)
	} else if !os.IsNotExist(err) {
		return err
	}
	if err := os.MkdirAll(dst, 0o755); err != nil {
		return err
	}
	type dirMode struct {
		path string
		mode os.FileMode
	}
	type copyJob struct {
		src  string
		dst  string
		mode os.FileMode
	}
	var dirModes []dirMode

	copyCtx, cancelCopy := context.WithCancel(ctx)
	defer cancelCopy()

	workers := runtime.GOMAXPROCS(0)
	if workers < 1 {
		workers = 1
	}
	if workers > 8 {
		workers = 8
	}
	jobs := make(chan copyJob, workers*4)

	var (
		firstErr    error
		errOnce     sync.Once
		progressMu  sync.Mutex
		copiedBytes int64
		wg          sync.WaitGroup
	)
	recordErr := func(err error) {
		errOnce.Do(func() {
			firstErr = err
			cancelCopy()
		})
	}
	addProgress := func(n int64) {
		if progress == nil {
			progressMu.Lock()
			copiedBytes += n
			progressMu.Unlock()
			return
		}
		progressMu.Lock()
		copiedBytes += n
		progress(copiedBytes)
		progressMu.Unlock()
	}

	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			buf := make([]byte, 256*1024)
			for job := range jobs {
				if copyCtx.Err() != nil {
					continue
				}
				if err := copyFileNoSync(copyCtx, job.src, job.dst, job.mode, buf, addProgress); err != nil {
					recordErr(err)
				}
			}
		}()
	}

	walkErr := filepath.WalkDir(src, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			// Live source trees (task files, caches) may remove entries while
			// the walk is in progress; skip vanished entries instead of failing.
			if errors.Is(walkErr, os.ErrNotExist) && path != src {
				return nil
			}
			return walkErr
		}
		if err := copyCtx.Err(); err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		// AtomicWriteFile temp files are transient and may be renamed away at
		// any moment; never copy them as data.
		if !d.IsDir() && isAtomicTempName(d.Name()) {
			return nil
		}
		target := filepath.Join(dst, rel)
		if d.Type()&os.ModeSymlink != 0 {
			link, err := os.Readlink(path)
			if err != nil {
				if errors.Is(err, os.ErrNotExist) {
					return nil
				}
				return err
			}
			return os.Symlink(link, target)
		}
		info, err := d.Info()
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil
			}
			return err
		}
		if d.IsDir() {
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
			dirModes = append(dirModes, dirMode{path: target, mode: info.Mode().Perm()})
			return nil
		}
		select {
		case jobs <- copyJob{src: path, dst: target, mode: info.Mode().Perm()}:
			return nil
		case <-copyCtx.Done():
			return copyCtx.Err()
		}
	})
	close(jobs)
	wg.Wait()
	if firstErr != nil {
		return firstErr
	}
	if walkErr != nil {
		return walkErr
	}
	if err := os.Chmod(dst, info.Mode().Perm()); err != nil {
		return err
	}
	for i := len(dirModes) - 1; i >= 0; i-- {
		if err := os.Chmod(dirModes[i].path, dirModes[i].mode); err != nil {
			return err
		}
	}
	return nil
}

// copyFileNoSync copies one regular file using buf as scratch space. It skips
// fsync because callers only rename the completed tree into place after the
// whole copy succeeds, and cache data does not need per-file durability.
func copyFileNoSync(ctx context.Context, src, dst string, perm os.FileMode, buf []byte, addProgress func(int64)) error {
	in, err := openForCopy(ctx, src)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		_ = in.Close()
		return err
	}
	fail := func(err error) error {
		_ = out.Close()
		_ = in.Close()
		return err
	}
	for {
		if err := ctx.Err(); err != nil {
			return fail(err)
		}
		n, readErr := in.Read(buf)
		if n > 0 {
			if _, wErr := out.Write(buf[:n]); wErr != nil {
				return fail(wErr)
			}
			addProgress(int64(n))
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return fail(readErr)
		}
	}
	if err := out.Close(); err != nil {
		_ = in.Close()
		return err
	}
	if err := in.Close(); err != nil {
		return err
	}
	return os.Chmod(dst, perm)
}
