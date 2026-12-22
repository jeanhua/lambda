package fsutil

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

func TestAtomicWriteFilePreservesModeAndOverwrites(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "nested", "config.ini")
	if err := AtomicWriteFile(path, []byte("first=1\n"), 0o640); err != nil {
		t.Fatalf("AtomicWriteFile create: %v", err)
	}
	if got, _ := os.ReadFile(path); string(got) != "first=1\n" {
		t.Fatalf("content = %q", got)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := AtomicWriteFile(path, []byte("second=2\n"), 0o666); err != nil {
		t.Fatalf("AtomicWriteFile overwrite: %v", err)
	}
	if got, _ := os.ReadFile(path); string(got) != "second=2\n" {
		t.Fatalf("content after overwrite = %q", got)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("existing permissions not preserved: %o", info.Mode().Perm())
	}
	entries, _ := os.ReadDir(filepath.Dir(path))
	if len(entries) != 1 {
		t.Fatalf("temp files left behind: %v", entries)
	}
}

func TestMeasureDirConcurrentAggregationAndCancellation(t *testing.T) {
	root := t.TempDir()
	var wantBytes int64
	var wantFiles int64
	for i := 0; i < 16; i++ {
		dir := filepath.Join(root, "dir", strings.Repeat("x", i%5), "n"+strconv.Itoa(i))
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		for j := 0; j < 8; j++ {
			name := filepath.Join(dir, "f"+strconv.Itoa(j)+".bin")
			content := bytes.Repeat([]byte{'a'}, 100+i+j)
			if err := os.WriteFile(name, content, 0o644); err != nil {
				t.Fatal(err)
			}
			wantBytes += int64(len(content))
			wantFiles++
		}
	}
	if err := os.Symlink(filepath.Join(root, "dir"), filepath.Join(root, "link")); err == nil {
		// Symlinks must not be followed or counted.
	}
	stats, err := MeasureDir(context.Background(), root)
	if err != nil {
		t.Fatalf("MeasureDir: %v", err)
	}
	if stats.Bytes != wantBytes || stats.Files != wantFiles {
		t.Fatalf("stats = %+v, want bytes=%d files=%d", stats, wantBytes, wantFiles)
	}
	if stats.LastModified.IsZero() {
		t.Fatal("LastModified should be set")
	}

	filePath := filepath.Join(root, "single.bin")
	if err := os.WriteFile(filePath, []byte("12345"), 0o644); err != nil {
		t.Fatal(err)
	}
	fileStats, err := MeasureDir(context.Background(), filePath)
	if err != nil {
		t.Fatalf("MeasureDir file: %v", err)
	}
	if fileStats.Bytes != 5 || fileStats.Files != 1 {
		t.Fatalf("file stats = %+v", fileStats)
	}

	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := MeasureDir(cancelled, root); err == nil {
		t.Fatal("expected cancellation error for directory")
	}
}

func TestMeasureDirAndCopyDirWithReadOnlyFiles(t *testing.T) {
	ctx := context.Background()
	src := filepath.Join(t.TempDir(), "src")
	if err := os.MkdirAll(filepath.Join(src, "sub", "deep"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "a.txt"), []byte("12345"), 0o644); err != nil {
		t.Fatal(err)
	}
	roPath := filepath.Join(src, "sub", "deep", "ro.bin")
	if err := os.WriteFile(roPath, bytes.Repeat([]byte("r"), 100), 0o444); err != nil {
		t.Fatal(err)
	}
	_ = os.Chmod(filepath.Join(src, "sub", "deep"), 0o555)
	defer func() {
		_ = os.Chmod(filepath.Join(src, "sub", "deep"), 0o755)
		_ = os.Chmod(roPath, 0o644)
	}()

	stats, err := MeasureDir(ctx, src)
	if err != nil {
		t.Fatalf("MeasureDir: %v", err)
	}
	if stats.Bytes != 105 || stats.Files != 2 {
		t.Fatalf("stats = %+v", stats)
	}
	if _, err := MeasureDir(ctx, filepath.Join(src, "missing")); err == nil {
		t.Fatalf("expected missing dir error")
	}

	dst := filepath.Join(t.TempDir(), "dst")
	var lastCopied int64
	calls := 0
	if err := CopyDir(ctx, src, dst, func(copied int64) { calls++; lastCopied = copied }); err != nil {
		t.Fatalf("CopyDir: %v", err)
	}
	if calls == 0 || lastCopied != 105 {
		t.Fatalf("progress calls=%d last=%d", calls, lastCopied)
	}
	if got, err := os.ReadFile(filepath.Join(dst, "a.txt")); err != nil || string(got) != "12345" {
		t.Fatalf("copied a.txt = %q err=%v", got, err)
	}
	copiedRO := filepath.Join(dst, "sub", "deep", "ro.bin")
	if got, err := os.ReadFile(copiedRO); err != nil || len(got) != 100 {
		t.Fatalf("copied ro.bin = %d bytes err=%v", len(got), err)
	}
	if runtime.GOOS != "windows" {
		info, _ := os.Stat(copiedRO)
		if info.Mode().Perm() != 0o444 {
			t.Fatalf("read-only permission not restored: %o", info.Mode().Perm())
		}
	}
	// Copying into an existing destination is refused.
	if err := CopyDir(ctx, src, dst, nil); err == nil || !strings.Contains(err.Error(), "已存在") {
		t.Fatalf("expected existing destination error, got %v", err)
	}
	// Cancelled context aborts.
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if err := CopyDir(cancelled, src, filepath.Join(t.TempDir(), "cancelled"), nil); err == nil {
		t.Fatalf("expected cancellation error")
	}

	// Symlink preservation (skip if the platform/user cannot create symlinks).
	linkSrc := filepath.Join(t.TempDir(), "links")
	if err := os.MkdirAll(linkSrc, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(linkSrc, "target.txt"), []byte("target"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("target.txt", filepath.Join(linkSrc, "link.txt")); err == nil {
		linkDst := filepath.Join(t.TempDir(), "links-dst")
		if err := CopyDir(ctx, linkSrc, linkDst, nil); err != nil {
			t.Fatalf("CopyDir with symlink: %v", err)
		}
		li, err := os.Lstat(filepath.Join(linkDst, "link.txt"))
		if err != nil || li.Mode()&os.ModeSymlink == 0 {
			t.Fatalf("symlink not preserved: %v mode=%v", err, li)
		}
	}

	// SafeRemoveAll handles read-only trees and refuses dangerous paths.
	_ = os.Chmod(copiedRO, 0o444)
	if err := SafeRemoveAll(dst); err != nil {
		t.Fatalf("SafeRemoveAll: %v", err)
	}
	if _, err := os.Stat(dst); !os.IsNotExist(err) {
		t.Fatalf("dst should be removed (err=%v)", err)
	}
	if err := SafeRemoveAll(""); err == nil {
		t.Fatalf("expected empty path error")
	}
	if runtime.GOOS != "windows" {
		if err := SafeRemoveAll("/"); err == nil {
			t.Fatalf("expected root refusal")
		}
	}
}

func TestCopyDirSkipsAtomicTempFiles(t *testing.T) {
	ctx := context.Background()
	src := filepath.Join(t.TempDir(), "src")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{
		"data.json":          "{}",
		".hidden":            "keep",
		".lambda-123.tmp":    "partial",
		".lambda-keep.tmp.b": "not-a-temp",
	} {
		if err := os.WriteFile(filepath.Join(src, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	dst := filepath.Join(t.TempDir(), "dst")
	if err := CopyDir(ctx, src, dst, nil); err != nil {
		t.Fatalf("CopyDir: %v", err)
	}
	for _, name := range []string{"data.json", ".hidden", ".lambda-keep.tmp.b"} {
		if _, err := os.Stat(filepath.Join(dst, name)); err != nil {
			t.Errorf("expected %s to be copied: %v", name, err)
		}
	}
	if _, err := os.Stat(filepath.Join(dst, ".lambda-123.tmp")); !os.IsNotExist(err) {
		t.Errorf("atomic temp file should be skipped, stat err = %v", err)
	}
}

func TestCopyFile(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "src.txt")
	if err := os.WriteFile(src, []byte("copy-me"), 0o644); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(dir, "sub", "dst.txt")
	if err := CopyFile(src, dst, 0o600); err != nil {
		t.Fatalf("CopyFile: %v", err)
	}
	if got, _ := os.ReadFile(dst); string(got) != "copy-me" {
		t.Fatalf("dst = %q", got)
	}
	if err := CopyFile(filepath.Join(dir, "missing"), filepath.Join(dir, "x"), 0o644); err == nil {
		t.Fatalf("expected missing source error")
	}
}
