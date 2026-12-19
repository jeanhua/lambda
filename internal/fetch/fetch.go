// Package fetch provides verified HTTP downloads and safe archive extraction.
package fetch

import (
	"context"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// HTTPStatusError reports an unexpected HTTP response.
type HTTPStatusError struct {
	URL        string
	StatusCode int
}

func (e *HTTPStatusError) Error() string {
	return fmt.Sprintf("请求 %s 返回 HTTP %d", e.URL, e.StatusCode)
}

func newClient(client *http.Client) *http.Client {
	if client == nil {
		return &http.Client{Timeout: 120 * time.Second}
	}
	return client
}

// GetBytes performs a bounded GET request.
func GetBytes(ctx context.Context, client *http.Client, url string, maxBytes int64) ([]byte, error) {
	if maxBytes <= 0 {
		maxBytes = 16 << 20
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Lambda-Toolchain-Manager")
	resp, err := newClient(client).Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, &HTTPStatusError{URL: url, StatusCode: resp.StatusCode}
	}
	limited := io.LimitReader(resp.Body, maxBytes+1)
	data, err := io.ReadAll(limited)
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("响应体超过限制 (%d bytes): %s", maxBytes, url)
	}
	return data, nil
}

// GetJSON downloads and decodes a JSON document.
func GetJSON(ctx context.Context, client *http.Client, url string, maxBytes int64, out any) error {
	data, err := GetBytes(ctx, client, url, maxBytes)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("解析 JSON 失败 (%s): %w", url, err)
	}
	return nil
}

// DownloadOptions configures verified download behavior.
type DownloadOptions struct {
	ExpectedSHA256 string
	// ExpectedSHA512 is used by upstreams (such as Apache Maven) that publish
	// SHA-512 checksums instead of SHA-256. Both checksums are enforced when
	// both are supplied.
	ExpectedSHA512 string
	ExpectedSize   int64
	// Progress receives bytes downloaded and total size (-1 if unknown).
	Progress func(done, total int64)
}

// SHA256File computes the lowercase SHA-256 of a file.
func SHA256File(path string) (string, error) {
	return hashFile(path, "sha256")
}

// SHA512File computes the lowercase SHA-512 of a file.
func SHA512File(path string) (string, error) {
	return hashFile(path, "sha512")
}

func hashFile(path, algorithm string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	var h hash.Hash
	if algorithm == "sha512" {
		h = sha512.New()
	} else {
		h = sha256.New()
	}
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func hashMatches(path, expectedSHA256, expectedSHA512 string) bool {
	expected256 := strings.ToLower(strings.TrimSpace(expectedSHA256))
	expected512 := strings.ToLower(strings.TrimSpace(expectedSHA512))
	if expected256 == "" && expected512 == "" {
		return false
	}
	if expected256 != "" {
		got, err := SHA256File(path)
		if err != nil || got != expected256 {
			return false
		}
	}
	if expected512 != "" {
		got, err := SHA512File(path)
		if err != nil || got != expected512 {
			return false
		}
	}
	return true
}

// DownloadFile downloads url to dest, verifies the checksum(s) and atomically
// moves it into place. If dest already exists with the expected checksum the
// download is skipped.
func DownloadFile(ctx context.Context, client *http.Client, url, dest string, opts DownloadOptions) error {
	expected256 := strings.ToLower(strings.TrimSpace(opts.ExpectedSHA256))
	expected512 := strings.ToLower(strings.TrimSpace(opts.ExpectedSHA512))
	if hashMatches(dest, expected256, expected512) {
		if opts.Progress != nil {
			if info, err := os.Stat(dest); err == nil {
				opts.Progress(info.Size(), info.Size())
			}
		}
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "Lambda-Toolchain-Manager")
	resp, err := newClient(client).Do(req)
	if err != nil {
		return fmt.Errorf("下载失败: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return &HTTPStatusError{URL: url, StatusCode: resp.StatusCode}
	}
	total := opts.ExpectedSize
	if total <= 0 {
		total = resp.ContentLength
	}
	tmp, err := os.CreateTemp(filepath.Dir(dest), ".lambda-download-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	h256 := sha256.New()
	var h512 hash.Hash
	if expected512 != "" {
		h512 = sha512.New()
	}
	buf := make([]byte, 256*1024)
	var done int64
	for {
		if err := ctx.Err(); err != nil {
			_ = tmp.Close()
			return err
		}
		n, readErr := resp.Body.Read(buf)
		if n > 0 {
			if _, wErr := tmp.Write(buf[:n]); wErr != nil {
				_ = tmp.Close()
				return wErr
			}
			_, _ = h256.Write(buf[:n])
			if h512 != nil {
				_, _ = h512.Write(buf[:n])
			}
			done += int64(n)
			if opts.Progress != nil {
				opts.Progress(done, total)
			}
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			_ = tmp.Close()
			return fmt.Errorf("下载中断: %w", readErr)
		}
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if opts.ExpectedSize > 0 && done != opts.ExpectedSize && total == opts.ExpectedSize {
		return fmt.Errorf("下载大小不匹配: 期望 %d 字节，实际 %d 字节", opts.ExpectedSize, done)
	}
	got256 := hex.EncodeToString(h256.Sum(nil))
	if expected256 != "" && got256 != expected256 {
		return fmt.Errorf("SHA-256 校验失败: 期望 %s，实际 %s", expected256, got256)
	}
	if expected512 != "" {
		got512 := hex.EncodeToString(h512.Sum(nil))
		if got512 != expected512 {
			return fmt.Errorf("SHA-512 校验失败: 期望 %s，实际 %s", expected512, got512)
		}
	}
	_ = os.Chmod(tmpName, 0o644)
	if err := os.Rename(tmpName, dest); err != nil {
		// On Windows os.Rename does not overwrite an existing destination.
		// The verified temporary file is complete, so replace a stale or
		// corrupted cached file explicitly.
		if _, statErr := os.Lstat(dest); statErr == nil {
			if rmErr := os.Remove(dest); rmErr != nil {
				return fmt.Errorf("替换已有文件 %s 失败: %v（重命名失败: %w）", dest, rmErr, err)
			}
			if retryErr := os.Rename(tmpName, dest); retryErr != nil {
				return retryErr
			}
		} else {
			return err
		}
	}
	cleanup = false
	if opts.Progress != nil {
		opts.Progress(done, done)
	}
	return nil
}

// IsNotExist reports whether err indicates a missing file.
func IsNotExist(err error) bool {
	return errors.Is(err, os.ErrNotExist)
}
