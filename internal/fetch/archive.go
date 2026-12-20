package fetch

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/ulikunitz/xz"
)

const (
	maxArchiveEntryBytes = 4 << 30 // 4 GiB per entry
	maxArchiveTotalBytes = 16 << 30
)

// ExtractArchive extracts .zip, .tar, .tar.gz, .tgz, .tar.xz or .txz archives into destDir
// after stripping strip leading path components. Entries escaping destDir are
// rejected. destDir must not exist or must be empty.
func ExtractArchive(ctx context.Context, archivePath, destDir string, strip int, progress func(done, total int64)) error {
	if strip < 0 {
		return fmt.Errorf("strip 不能为负数")
	}
	if entries, err := os.ReadDir(destDir); err == nil {
		if len(entries) > 0 {
			return fmt.Errorf("解压目标 %s 非空", destDir)
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	if err := os.MkdirAll(destDir, 0o755); err != nil {
		return err
	}
	lower := strings.ToLower(archivePath)
	switch {
	case strings.HasSuffix(lower, ".zip"):
		return extractZip(ctx, archivePath, destDir, strip, progress)
	case strings.HasSuffix(lower, ".tar.gz"), strings.HasSuffix(lower, ".tgz"):
		return extractTarGz(ctx, archivePath, destDir, strip, progress)
	case strings.HasSuffix(lower, ".tar.xz"), strings.HasSuffix(lower, ".txz"):
		return extractTarXz(ctx, archivePath, destDir, strip, progress)
	case strings.HasSuffix(lower, ".tar"):
		f, err := os.Open(archivePath)
		if err != nil {
			return err
		}
		defer f.Close()
		return extractTar(ctx, f, destDir, strip, progress)
	default:
		return fmt.Errorf("不支持的压缩格式: %s", filepath.Base(archivePath))
	}
}

func cleanArchiveName(name string) (string, bool) {
	name = strings.ReplaceAll(name, "\\", "/")
	if strings.HasPrefix(name, "/") {
		return "", false
	}
	if len(name) >= 2 && name[1] == ':' {
		return "", false // Windows drive letter
	}
	cleaned := path.Clean(name)
	if cleaned == "." || cleaned == "" {
		return "", true
	}
	if cleaned == ".." || strings.HasPrefix(cleaned, "../") || strings.Contains(cleaned, "/../") {
		return "", false
	}
	return cleaned, true
}

func stripName(name string, strip int) (string, bool) {
	cleaned, ok := cleanArchiveName(name)
	if !ok {
		return "", false
	}
	if cleaned == "" {
		return "", true
	}
	parts := strings.Split(cleaned, "/")
	if len(parts) <= strip {
		return "", true
	}
	rel := path.Join(parts[strip:]...)
	if rel == "." || rel == "" {
		return "", true
	}
	return rel, true
}

func safeJoin(root, rel string) (string, error) {
	target := filepath.Join(root, filepath.FromSlash(rel))
	r, err := filepath.Rel(root, target)
	if err != nil {
		return "", err
	}
	if r == ".." || strings.HasPrefix(r, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("归档路径越界: %s", rel)
	}
	return target, nil
}

func validateSymlink(root, rel, linkname string) error {
	if filepath.IsAbs(linkname) || strings.HasPrefix(linkname, "/") || strings.HasPrefix(linkname, "\\") {
		return fmt.Errorf("归档包含绝对符号链接 %s -> %s", rel, linkname)
	}
	if len(linkname) >= 2 && linkname[1] == ':' {
		return fmt.Errorf("归档包含带盘符的符号链接 %s -> %s", rel, linkname)
	}
	resolved := filepath.Clean(filepath.Join(filepath.Dir(filepath.Join(root, filepath.FromSlash(rel))), filepath.FromSlash(linkname)))
	r, err := filepath.Rel(root, resolved)
	if err != nil || r == ".." || strings.HasPrefix(r, ".."+string(filepath.Separator)) {
		return fmt.Errorf("符号链接越界: %s -> %s", rel, linkname)
	}
	return nil
}

type pendingSymlink struct {
	rel  string
	link string
}

func extractZip(ctx context.Context, archivePath, destDir string, strip int, progress func(done, total int64)) error {
	zr, err := zip.OpenReader(archivePath)
	if err != nil {
		return fmt.Errorf("打开 zip 失败: %w", err)
	}
	defer zr.Close()
	total := int64(len(zr.File))
	var done int64
	var totalBytes int64
	var links []pendingSymlink
	for _, f := range zr.File {
		if err := ctx.Err(); err != nil {
			return err
		}
		rel, ok := stripName(f.Name, strip)
		if !ok {
			return fmt.Errorf("归档包含危险路径: %s", f.Name)
		}
		if rel == "" {
			done++
			if progress != nil {
				progress(done, total)
			}
			continue
		}
		target, err := safeJoin(destDir, rel)
		if err != nil {
			return err
		}
		mode := f.Mode()
		if mode&os.ModeSymlink != 0 {
			rc, err := f.Open()
			if err != nil {
				return err
			}
			linkBytes, err := io.ReadAll(io.LimitReader(rc, 4096))
			_ = rc.Close()
			if err != nil {
				return err
			}
			link := string(linkBytes)
			if err := validateSymlink(destDir, rel, link); err != nil {
				return err
			}
			links = append(links, pendingSymlink{rel: rel, link: link})
			done++
			continue
		}
		if f.FileInfo().IsDir() {
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
			done++
			if progress != nil {
				progress(done, total)
			}
			continue
		}
		if f.UncompressedSize64 > maxArchiveEntryBytes {
			return fmt.Errorf("归档条目过大: %s", f.Name)
		}
		totalBytes += int64(f.UncompressedSize64)
		if totalBytes > maxArchiveTotalBytes {
			return fmt.Errorf("归档解压体积超过限制")
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		rc, err := f.Open()
		if err != nil {
			return err
		}
		perm := mode.Perm()
		if perm == 0 {
			perm = 0o644
		}
		perm = perm | 0o600
		out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, perm)
		if err != nil {
			_ = rc.Close()
			return err
		}
		if _, err := io.Copy(out, io.LimitReader(rc, maxArchiveEntryBytes+1)); err != nil {
			_ = out.Close()
			_ = rc.Close()
			return err
		}
		if err := out.Close(); err != nil {
			_ = rc.Close()
			return err
		}
		_ = rc.Close()
		_ = os.Chmod(target, perm)
		done++
		if progress != nil {
			progress(done, total)
		}
	}
	for _, l := range links {
		target, err := safeJoin(destDir, l.rel)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		_ = os.Remove(target)
		if err := os.Symlink(l.link, target); err != nil {
			return fmt.Errorf("创建符号链接 %s 失败: %w", l.rel, err)
		}
	}
	return nil
}

func extractTarGz(ctx context.Context, archivePath, destDir string, strip int, progress func(done, total int64)) error {
	f, err := os.Open(archivePath)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return fmt.Errorf("打开 gzip 失败: %w", err)
	}
	defer gz.Close()
	return extractTar(ctx, gz, destDir, strip, progress)
}

func extractTarXz(ctx context.Context, archivePath, destDir string, strip int, progress func(done, total int64)) error {
	f, err := os.Open(archivePath)
	if err != nil {
		return err
	}
	defer f.Close()
	xr, err := xz.NewReader(f)
	if err != nil {
		return fmt.Errorf("打开 xz 失败: %w", err)
	}
	return extractTar(ctx, xr, destDir, strip, progress)
}

func extractTar(ctx context.Context, r io.Reader, destDir string, strip int, progress func(done, total int64)) error {
	tr := tar.NewReader(r)
	var links []pendingSymlink
	var totalBytes int64
	var entries int64
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fmt.Errorf("读取 tar 失败: %w", err)
		}
		rel, ok := stripName(hdr.Name, strip)
		if !ok {
			return fmt.Errorf("归档包含危险路径: %s", hdr.Name)
		}
		if rel == "" {
			continue
		}
		target, err := safeJoin(destDir, rel)
		if err != nil {
			return err
		}
		mode := os.FileMode(hdr.Mode).Perm()
		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, mode|0o700); err != nil {
				return err
			}
		case tar.TypeReg, tar.TypeRegA:
			if hdr.Size > maxArchiveEntryBytes {
				return fmt.Errorf("归档条目过大: %s", hdr.Name)
			}
			totalBytes += hdr.Size
			if totalBytes > maxArchiveTotalBytes {
				return fmt.Errorf("归档解压体积超过限制")
			}
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			if mode == 0 {
				mode = 0o644
			}
			perm := mode | 0o600
			out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, perm)
			if err != nil {
				return err
			}
			if _, err := io.Copy(out, io.LimitReader(tr, maxArchiveEntryBytes+1)); err != nil {
				_ = out.Close()
				return err
			}
			if err := out.Close(); err != nil {
				return err
			}
			_ = os.Chmod(target, perm)
		case tar.TypeSymlink:
			if err := validateSymlink(destDir, rel, hdr.Linkname); err != nil {
				return err
			}
			links = append(links, pendingSymlink{rel: rel, link: hdr.Linkname})
		case tar.TypeXGlobalHeader, tar.TypeXHeader:
			continue
		default:
			return fmt.Errorf("归档包含不支持的条目类型 %d: %s", hdr.Typeflag, hdr.Name)
		}
		entries++
		if progress != nil {
			progress(entries, 0)
		}
	}
	for _, l := range links {
		target, err := safeJoin(destDir, l.rel)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		_ = os.Remove(target)
		if err := os.Symlink(l.link, target); err != nil {
			return fmt.Errorf("创建符号链接 %s 失败: %w", l.rel, err)
		}
	}
	return nil
}
