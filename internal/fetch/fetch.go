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
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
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
	// defaultGitHubProxy is prepended to GitHub URLs when direct access fails.
	// It can be overridden with LAMBDA_GITHUB_PROXY (comma-separated, or
	// "off"/"none" to disable proxying).
	defaultGitHubProxy = "https://gh-proxy.com"
	// githubProxyCooldown controls how long subsequent GitHub requests prefer
	// the proxy after a direct request failed.
	githubProxyCooldown = 5 * time.Minute
)

var (
	// retryBaseDelay is the initial backoff between retries; it doubles on
	// each subsequent attempt. Variable for tests.
	retryBaseDelay = 100 * time.Millisecond
	retryMaxDelay  = 2 * time.Second

	// githubProxyPrefixes lists fallback proxies used for GitHub URLs.
	githubProxyPrefixes = []string{defaultGitHubProxy}
	githubProxyMu       sync.Mutex
	githubProxyUntil    time.Time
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

// attemptOutcome describes how the caller should react to a failed attempt.
type attemptOutcome struct {
	retryAfter time.Duration
	// retryable means retrying the same URL may succeed.
	retryable bool
	// fallback means switching to another candidate (such as a GitHub proxy)
	// may succeed.
	fallback bool
}

// isGitHubURL reports whether rawURL points at a GitHub host that can be
// proxied through gh-proxy-style mirrors.
func isGitHubURL(rawURL string) bool {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u == nil || u.Host == "" {
		return false
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return false
	}
	host := strings.ToLower(u.Hostname())
	switch host {
	case "github.com", "api.github.com", "codeload.github.com", "raw.githubusercontent.com":
		return true
	}
	return strings.HasSuffix(host, ".githubusercontent.com")
}

// configuredGitHubProxies returns the proxy prefixes in use. Set
// LAMBDA_GITHUB_PROXY to a comma-separated list to override the default, or
// to "off"/"none" to disable proxy fallback.
func configuredGitHubProxies() []string {
	if raw, ok := os.LookupEnv("LAMBDA_GITHUB_PROXY"); ok {
		raw = strings.TrimSpace(raw)
		if raw == "" || strings.EqualFold(raw, "off") || strings.EqualFold(raw, "none") {
			return nil
		}
		parts := strings.FieldsFunc(raw, func(r rune) bool { return r == ',' || r == ';' })
		out := make([]string, 0, len(parts))
		for _, part := range parts {
			part = strings.TrimSpace(part)
			if part == "" {
				continue
			}
			if !strings.HasPrefix(part, "http://") && !strings.HasPrefix(part, "https://") {
				part = "https://" + part
			}
			out = append(out, strings.TrimRight(part, "/"))
		}
		return out
	}
	return githubProxyPrefixes
}

func githubProxyURL(prefix, rawURL string) string {
	return strings.TrimRight(strings.TrimSpace(prefix), "/") + "/" + rawURL
}

// requestCandidates returns the URLs to try in order for a request. Non-GitHub
// URLs only use the original address. GitHub URLs fall back to configured
// proxies, and once direct access has failed recently, proxies are preferred
// first to avoid waiting on repeated direct timeouts.
func requestCandidates(rawURL string) []string {
	if !isGitHubURL(rawURL) {
		return []string{rawURL}
	}
	proxies := configuredGitHubProxies()
	if len(proxies) == 0 {
		return []string{rawURL}
	}
	candidates := make([]string, 0, len(proxies)+1)
	for _, prefix := range proxies {
		if strings.TrimSpace(prefix) != "" {
			candidates = append(candidates, githubProxyURL(prefix, rawURL))
		}
	}
	if len(candidates) == 0 {
		return []string{rawURL}
	}
	if githubProxyPreferred() {
		return append(candidates, rawURL)
	}
	return append([]string{rawURL}, candidates...)
}

func githubProxyPreferred() bool {
	githubProxyMu.Lock()
	defer githubProxyMu.Unlock()
	return !githubProxyUntil.IsZero() && time.Now().Before(githubProxyUntil)
}

func markGitHubDirectFailure() {
	githubProxyMu.Lock()
	githubProxyUntil = time.Now().Add(githubProxyCooldown)
	githubProxyMu.Unlock()
}

func markGitHubDirectSuccess() {
	githubProxyMu.Lock()
	githubProxyUntil = time.Time{}
	githubProxyMu.Unlock()
}

func statusOutcome(code int, resp *http.Response) attemptOutcome {
	if retryableStatus(code) {
		return attemptOutcome{retryAfter: retryAfterDelay(resp), retryable: true, fallback: true}
	}
	if code == http.StatusForbidden {
		// GitHub returns 403 when the unauthenticated API rate limit is hit;
		// switching to a proxy gives the request a different egress path.
		return attemptOutcome{fallback: true}
	}
	return attemptOutcome{}
}

// GetBytes performs a bounded GET request with a per-attempt timeout, up to
// three automatic retries for transient failures, and GitHub proxy fallback.
func GetBytes(ctx context.Context, client *http.Client, rawURL string, maxBytes int64) ([]byte, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if maxBytes <= 0 {
		maxBytes = 16 << 20
	}
	c := newClient(client)
	github := isGitHubURL(rawURL)
	candidates := requestCandidates(rawURL)
	idx := 0
	var lastErr error
	var retryAfter time.Duration
	for attempt := 0; attempt <= maxRetries; attempt++ {
		if attempt > 0 {
			if err := waitRetry(ctx, retryDelay(attempt-1, retryAfter)); err != nil {
				return nil, err
			}
		}
		target := candidates[idx]
		data, outcome, err := getBytesAttempt(ctx, c, target, maxBytes)
		if err == nil {
			if github && target == rawURL {
				markGitHubDirectSuccess()
			}
			return data, nil
		}
		lastErr = err
		if ctx.Err() != nil {
			return nil, err
		}
		if github && target == rawURL && outcome.fallback {
			markGitHubDirectFailure()
		}
		if outcome.fallback && idx+1 < len(candidates) {
			idx++
			retryAfter = 0
			continue
		}
		if !outcome.retryable {
			return nil, err
		}
		retryAfter = outcome.retryAfter
	}
	return nil, lastErr
}

func getBytesAttempt(ctx context.Context, client *http.Client, targetURL string, maxBytes int64) ([]byte, attemptOutcome, error) {
	attemptCtx, cancel := context.WithTimeout(ctx, defaultAttemptTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(attemptCtx, http.MethodGet, targetURL, nil)
	if err != nil {
		return nil, attemptOutcome{}, err
	}
	req.Header.Set("User-Agent", "Lambda-Toolchain-Manager")
	resp, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, attemptOutcome{}, err
		}
		return nil, attemptOutcome{retryable: true, fallback: true}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		statusErr := &HTTPStatusError{URL: targetURL, StatusCode: resp.StatusCode}
		return nil, statusOutcome(resp.StatusCode, resp), statusErr
	}
	limited := io.LimitReader(resp.Body, maxBytes+1)
	data, err := io.ReadAll(limited)
	if err != nil {
		if ctx.Err() != nil {
			return nil, attemptOutcome{}, err
		}
		return nil, attemptOutcome{retryable: true, fallback: true}, err
	}
	if int64(len(data)) > maxBytes {
		return nil, attemptOutcome{}, fmt.Errorf("响应体超过限制 (%d bytes): %s", maxBytes, targetURL)
	}
	return data, attemptOutcome{}, nil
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
func DownloadFile(ctx context.Context, client *http.Client, rawURL, dest string, opts DownloadOptions) error {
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
	github := isGitHubURL(rawURL)
	candidates := requestCandidates(rawURL)
	idx := 0
	var lastErr error
	var retryAfter time.Duration
	for attempt := 0; attempt <= maxRetries; attempt++ {
		if attempt > 0 {
			if err := waitRetry(ctx, retryDelay(attempt-1, retryAfter)); err != nil {
				return err
			}
		}
		target := candidates[idx]
		outcome, err := downloadAttempt(ctx, c, target, dest, opts, expected256, expected512)
		if err == nil {
			if github && target == rawURL {
				markGitHubDirectSuccess()
			}
			return nil
		}
		lastErr = err
		if ctx.Err() != nil {
			return err
		}
		if github && target == rawURL && outcome.fallback {
			markGitHubDirectFailure()
		}
		if outcome.fallback && idx+1 < len(candidates) {
			idx++
			retryAfter = 0
			continue
		}
		if !outcome.retryable {
			return err
		}
		retryAfter = outcome.retryAfter
	}
	return lastErr
}

func downloadAttempt(ctx context.Context, client *http.Client, targetURL, dest string, opts DownloadOptions, expected256, expected512 string) (attemptOutcome, error) {
	attemptCtx, cancel := context.WithTimeout(ctx, downloadAttemptTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(attemptCtx, http.MethodGet, targetURL, nil)
	if err != nil {
		return attemptOutcome{}, err
	}
	req.Header.Set("User-Agent", "Lambda-Toolchain-Manager")
	resp, err := client.Do(req)
	if err != nil {
		wrapped := fmt.Errorf("下载失败: %w", err)
		if ctx.Err() != nil {
			return attemptOutcome{}, wrapped
		}
		return attemptOutcome{retryable: true, fallback: true}, wrapped
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		statusErr := &HTTPStatusError{URL: targetURL, StatusCode: resp.StatusCode}
		return statusOutcome(resp.StatusCode, resp), statusErr
	}
	total := opts.ExpectedSize
	if total <= 0 {
		total = resp.ContentLength
	}
	tmp, err := os.CreateTemp(filepath.Dir(dest), ".lambda-download-*")
	if err != nil {
		return attemptOutcome{}, err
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
			return attemptOutcome{}, err
		}
		n, readErr := resp.Body.Read(buf)
		if n > 0 {
			if _, wErr := tmp.Write(buf[:n]); wErr != nil {
				_ = tmp.Close()
				return attemptOutcome{}, wErr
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
				return attemptOutcome{}, ctx.Err()
			}
			return attemptOutcome{retryable: true, fallback: true}, fmt.Errorf("下载中断: %w", readErr)
		}
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return attemptOutcome{}, err
	}
	if err := tmp.Close(); err != nil {
		return attemptOutcome{}, err
	}
	if opts.ExpectedSize > 0 && done != opts.ExpectedSize && total == opts.ExpectedSize {
		return attemptOutcome{fallback: true}, fmt.Errorf("下载大小不匹配: 期望 %d 字节，实际 %d 字节", opts.ExpectedSize, done)
	}
	got256 := hex.EncodeToString(h256.Sum(nil))
	if expected256 != "" && got256 != expected256 {
		return attemptOutcome{fallback: true}, fmt.Errorf("SHA-256 校验失败: 期望 %s，实际 %s", expected256, got256)
	}
	if expected512 != "" {
		got512 := hex.EncodeToString(h512.Sum(nil))
		if got512 != expected512 {
			return attemptOutcome{fallback: true}, fmt.Errorf("SHA-512 校验失败: 期望 %s，实际 %s", expected512, got512)
		}
	}
	_ = os.Chmod(tmpName, 0o644)
	if err := os.Rename(tmpName, dest); err != nil {
		// On Windows os.Rename does not overwrite an existing destination.
		// The verified temporary file is complete, so replace a stale or
		// corrupted cached file explicitly.
		if _, statErr := os.Lstat(dest); statErr == nil {
			if rmErr := os.Remove(dest); rmErr != nil {
				return attemptOutcome{}, fmt.Errorf("替换已有文件 %s 失败: %v（重命名失败: %w）", dest, rmErr, err)
			}
			if retryErr := os.Rename(tmpName, dest); retryErr != nil {
				return attemptOutcome{}, retryErr
			}
		} else {
			return attemptOutcome{}, err
		}
	}
	cleanup = false
	if opts.Progress != nil {
		opts.Progress(done, done)
	}
	return attemptOutcome{}, nil
}

// IsNotExist reports whether err indicates a missing file.
func IsNotExist(err error) bool {
	return errors.Is(err, os.ErrNotExist)
}
