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
	"strconv"
	"strings"
	"time"
)

const (
	// maxRetries is the number of automatic retries after the initial attempt.
	maxRetries = 3
	// defaultAttemptTimeout bounds each metadata/API request attempt.
	defaultAttemptTimeout = 15 * time.Second
	// downloadAttemptTimeout bounds each download attempt. Large archives may
	// take several minutes, so the limit is generous while still preventing
	// requests from hanging forever.
	downloadAttemptTimeout = 30 * time.Minute
	// maxRetryAfter caps server-provided Retry-After delays.
	maxRetryAfter = 5 * time.Second
)

var (
	// retryBaseDelay is the initial backoff between retries; it doubles on
	// each subsequent attempt. Variable for tests.
	retryBaseDelay = 100 * time.Millisecond
	retryMaxDelay  = 2 * time.Second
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

// retryableStatus reports whether an HTTP status code is likely transient.
func retryableStatus(code int) bool {
	if code >= 500 && code <= 599 {
		return true
	}
	switch code {
	case http.StatusRequestTimeout, http.StatusTooEarly, http.StatusTooManyRequests:
		return true
	}
	return false
}

// retryAfterDelay parses a Retry-After response header and caps the wait.
func retryAfterDelay(resp *http.Response) time.Duration {
	if resp == nil {
		return 0
	}
	v := strings.TrimSpace(resp.Header.Get("Retry-After"))
	if v == "" {
		return 0
	}
	var d time.Duration
	if secs, err := strconv.Atoi(v); err == nil && secs > 0 {
		d = time.Duration(secs) * time.Second
	} else if t, err := http.ParseTime(v); err == nil {
		d = time.Until(t)
	}
	if d <= 0 {
		return 0
	}
	if d > maxRetryAfter {
		d = maxRetryAfter
	}
	return d
}

func retryDelay(attempt int, retryAfter time.Duration) time.Duration {
	if retryAfter > 0 {
		return retryAfter
	}
	d := retryBaseDelay
	for i := 0; i < attempt; i++ {
		d *= 2
		if d >= retryMaxDelay {
			return retryMaxDelay
		}
	}
	if d > retryMaxDelay {
		d = retryMaxDelay
	}
	return d
}

// waitRetry waits before the next attempt, aborting if ctx is done.
func waitRetry(ctx context.Context, delay time.Duration) error {
	if delay <= 0 {
		return ctx.Err()
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// GetBytes performs a bounded GET request with a per-attempt timeout and up
// to three automatic retries for transient network/server failures.
func GetBytes(ctx context.Context, client *http.Client, url string, maxBytes int64) ([]byte, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if maxBytes <= 0 {
		maxBytes = 16 << 20
	}
	c := newClient(client)
	var lastErr error
	var retryAfter time.Duration
	for attempt := 0; attempt <= maxRetries; attempt++ {
		if attempt > 0 {
			if err := waitRetry(ctx, retryDelay(attempt-1, retryAfter)); err != nil {
				return nil, err
			}
		}
		data, ra, retryable, err := getBytesAttempt(ctx, c, url, maxBytes)
		if err == nil {
			return data, nil
		}
		lastErr = err
		if !retryable || ctx.Err() != nil {
			return nil, err
		}
		retryAfter = ra
	}
	return nil, lastErr
}

func getBytesAttempt(ctx context.Context, client *http.Client, url string, maxBytes int64) ([]byte, time.Duration, bool, error) {
	attemptCtx, cancel := context.WithTimeout(ctx, defaultAttemptTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(attemptCtx, http.MethodGet, url, nil)
	if err != nil {
		return nil, 0, false, err
	}
	req.Header.Set("User-Agent", "Lambda-Toolchain-Manager")
	resp, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, 0, false, err
		}
		return nil, 0, true, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		statusErr := &HTTPStatusError{URL: url, StatusCode: resp.StatusCode}
		if retryableStatus(resp.StatusCode) {
			return nil, retryAfterDelay(resp), true, statusErr
		}
		return nil, 0, false, statusErr
	}
	limited := io.LimitReader(resp.Body, maxBytes+1)
	data, err := io.ReadAll(limited)
	if err != nil {
		if ctx.Err() != nil {
			return nil, 0, false, err
		}
		return nil, 0, true, err
	}
	if int64(len(data)) > maxBytes {
		return nil, 0, false, fmt.Errorf("响应体超过限制 (%d bytes): %s", maxBytes, url)
	}
	return data, 0, false, nil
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
// download is skipped. Transient network and HTTP failures are retried up to
// three times.
func DownloadFile(ctx context.Context, client *http.Client, url, dest string, opts DownloadOptions) error {
	if ctx == nil {
		ctx = context.Background()
	}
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
	c := newClient(client)
	var lastErr error
	var retryAfter time.Duration
	for attempt := 0; attempt <= maxRetries; attempt++ {
		if attempt > 0 {
			if err := waitRetry(ctx, retryDelay(attempt-1, retryAfter)); err != nil {
				return err
			}
		}
		ra, retryable, err := downloadAttempt(ctx, c, url, dest, opts, expected256, expected512)
		if err == nil {
			return nil
		}
		lastErr = err
		if !retryable || ctx.Err() != nil {
			return err
		}
		retryAfter = ra
	}
	return lastErr
}

func downloadAttempt(ctx context.Context, client *http.Client, url, dest string, opts DownloadOptions, expected256, expected512 string) (time.Duration, bool, error) {
	attemptCtx, cancel := context.WithTimeout(ctx, downloadAttemptTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(attemptCtx, http.MethodGet, url, nil)
	if err != nil {
		return 0, false, err
	}
	req.Header.Set("User-Agent", "Lambda-Toolchain-Manager")
	resp, err := client.Do(req)
	if err != nil {
		wrapped := fmt.Errorf("下载失败: %w", err)
		if ctx.Err() != nil {
			return 0, false, wrapped
		}
		return 0, true, wrapped
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		statusErr := &HTTPStatusError{URL: url, StatusCode: resp.StatusCode}
		if retryableStatus(resp.StatusCode) {
			return retryAfterDelay(resp), true, statusErr
		}
		return 0, false, statusErr
	}
	total := opts.ExpectedSize
	if total <= 0 {
		total = resp.ContentLength
	}
	tmp, err := os.CreateTemp(filepath.Dir(dest), ".lambda-download-*")
	if err != nil {
		return 0, false, err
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
			return 0, false, err
		}
		n, readErr := resp.Body.Read(buf)
		if n > 0 {
			if _, wErr := tmp.Write(buf[:n]); wErr != nil {
				_ = tmp.Close()
				return 0, false, wErr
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
			if ctx.Err() != nil {
				return 0, false, ctx.Err()
			}
			return 0, true, fmt.Errorf("下载中断: %w", readErr)
		}
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return 0, false, err
	}
	if err := tmp.Close(); err != nil {
		return 0, false, err
	}
	if opts.ExpectedSize > 0 && done != opts.ExpectedSize && total == opts.ExpectedSize {
		return 0, false, fmt.Errorf("下载大小不匹配: 期望 %d 字节，实际 %d 字节", opts.ExpectedSize, done)
	}
	got256 := hex.EncodeToString(h256.Sum(nil))
	if expected256 != "" && got256 != expected256 {
		return 0, false, fmt.Errorf("SHA-256 校验失败: 期望 %s，实际 %s", expected256, got256)
	}
	if expected512 != "" {
		got512 := hex.EncodeToString(h512.Sum(nil))
		if got512 != expected512 {
			return 0, false, fmt.Errorf("SHA-512 校验失败: 期望 %s，实际 %s", expected512, got512)
		}
	}
	_ = os.Chmod(tmpName, 0o644)
	if err := os.Rename(tmpName, dest); err != nil {
		// On Windows os.Rename does not overwrite an existing destination.
		// The verified temporary file is complete, so replace a stale or
		// corrupted cached file explicitly.
		if _, statErr := os.Lstat(dest); statErr == nil {
			if rmErr := os.Remove(dest); rmErr != nil {
				return 0, false, fmt.Errorf("替换已有文件 %s 失败: %v（重命名失败: %w）", dest, rmErr, err)
			}
			if retryErr := os.Rename(tmpName, dest); retryErr != nil {
				return 0, false, retryErr
			}
		} else {
			return 0, false, err
		}
	}
	cleanup = false
	if opts.Progress != nil {
		opts.Progress(done, done)
	}
	return 0, false, nil
}

// IsNotExist reports whether err indicates a missing file.
func IsNotExist(err error) bool {
	return errors.Is(err, os.ErrNotExist)
}
