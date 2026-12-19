package python

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
	"github.com/jeanhua/lambda/internal/fetch"
)

const (
	// ReleaseURL lists python-build-standalone releases. Each release carries
	// prebuilt CPython archives for all maintained Python branches (Windows,
	// Linux and macOS) with SHA-256 digests. A single release is several
	// megabytes of JSON, so only fetch the latest one; fetching dozens of
	// releases both exceeds the response limit and times out on slow networks.
	ReleaseURL = "https://api.github.com/repos/astral-sh/python-build-standalone/releases?per_page=1"

	maxReleasesBytes = 24 << 20
)

// ErrAlreadyLatest is returned by PlanUpgrade when the installation already
// runs the newest stable Python release.
var ErrAlreadyLatest = errors.New("已是最新版本")

type githubAsset struct {
	Name               string `json:"name"`
	BrowserDownloadURL string `json:"browser_download_url"`
	Digest             string `json:"digest"`
	SHA256             string `json:"sha256"`
	Size               int64  `json:"size"`
}

type githubRelease struct {
	TagName     string        `json:"tag_name"`
	Name        string        `json:"name"`
	PublishedAt string        `json:"published_at"`
	Assets      []githubAsset `json:"assets"`
}

// releaseAsset is one installable Python archive for the current platform.
type releaseAsset struct {
	Version     string
	RawVersion  string
	Filename    string
	URL         string
	SHA256      string
	Size        int64
	Prerelease  bool
	ReleaseDate string
}

func (p *Provider) releasesEndpoint() string {
	if p != nil && strings.TrimSpace(p.ReleasesURL) != "" {
		return strings.TrimSpace(p.ReleasesURL)
	}
	return ReleaseURL
}

func (p *Provider) fetchReleases(ctx context.Context, rt *core.Runtime) ([]githubRelease, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if rt == nil {
		return nil, errNoRuntime
	}
	var releases []githubRelease
	if err := fetch.GetJSON(ctx, rt.HTTP, p.releasesEndpoint(), maxReleasesBytes, &releases); err != nil {
		return nil, fmt.Errorf("获取 Python 版本列表失败: %w", err)
	}
	return releases, nil
}

// hostTriple maps GOOS/GOARCH to the python-build-standalone target triple.
func hostTriple(goos, goarch string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(goos)) + "/" + strings.ToLower(strings.TrimSpace(goarch)) {
	case "windows/amd64":
		return "x86_64-pc-windows-msvc", nil
	case "windows/arm64":
		return "aarch64-pc-windows-msvc", nil
	case "linux/amd64":
		return "x86_64-unknown-linux-gnu", nil
	case "linux/arm64":
		return "aarch64-unknown-linux-gnu", nil
	case "darwin/amd64":
		return "x86_64-apple-darwin", nil
	case "darwin/arm64":
		return "aarch64-apple-darwin", nil
	default:
		return "", fmt.Errorf("不支持的平台：%s/%s（无法映射 Python 预编译发行包）", goos, goarch)
	}
}

// NormalizeVersion strips common prefixes and whitespace from a Python
// version string (for example "Python 3.12.7" -> "3.12.7").
func NormalizeVersion(raw string) string {
	v := strings.TrimSpace(raw)
	v = strings.Trim(v, `"'`)
	low := strings.ToLower(v)
	for _, prefix := range []string{"cpython-", "cpython", "python-", "python"} {
		if strings.HasPrefix(low, prefix) {
			rest := v[len(prefix):]
			rest = strings.TrimSpace(rest)
			if rest != "" && rest[0] >= '0' && rest[0] <= '9' {
				v = strings.TrimPrefix(rest, "-")
				low = strings.ToLower(v)
			}
			break
		}
	}
	if len(v) > 1 && (v[0] == 'v' || v[0] == 'V') && v[1] >= '0' && v[1] <= '9' {
		v = v[1:]
	}
	return strings.TrimSpace(v)
}

// ValidateVersion checks that version only contains safe filename chars.
func ValidateVersion(version string) error {
	if version == "" {
		return errors.New("版本号不能为空")
	}
	for i, r := range version {
		allowed := (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') ||
			(r >= '0' && r <= '9') || r == '.' || r == '_' || r == '-' || r == '+'
		if !allowed {
			return fmt.Errorf("版本号包含非法字符 %q，只允许字母、数字、点、下划线、加号和连字符", r)
		}
		if i == 0 && (r == '.' || r == '_' || r == '-' || r == '+') {
			return errors.New("版本号必须以字母或数字开头")
		}
	}
	if version == "." || version == ".." {
		return errors.New("版本号不能为 . 或 ..")
	}
	return nil
}

func parseSHA256Digest(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	for _, prefix := range []string{"sha256:", "sha256-", "sha256/"} {
		if strings.HasPrefix(s, prefix) {
			s = strings.TrimSpace(s[len(prefix):])
			break
		}
	}
	if len(s) != 64 {
		return ""
	}
	for _, r := range s {
		if !((r >= '0' && r <= '9') || (r >= 'a' && r <= 'f')) {
			return ""
		}
	}
	return s
}

func assetSHA256(asset githubAsset) string {
	if v := parseSHA256Digest(asset.Digest); v != "" {
		return v
	}
	return parseSHA256Digest(asset.SHA256)
}

var pythonVersionRe = regexp.MustCompile(`^[0-9]+\.[0-9]+(?:\.[0-9]+)?(?:[A-Za-z0-9._+-]*)$`)

func parseAssetVersion(name, triple string) (string, string, bool) {
	const prefix = "cpython-"
	suffix := "-" + triple + "-install_only.tar.gz"
	if !strings.HasPrefix(name, prefix) || !strings.HasSuffix(name, suffix) {
		return "", "", false
	}
	mid := name[len(prefix) : len(name)-len(suffix)]
	version := mid
	if i := strings.Index(mid, "+"); i >= 0 {
		version = mid[:i]
	}
	version = strings.TrimSpace(version)
	if version == "" || !pythonVersionRe.MatchString(version) {
		return "", "", false
	}
	if err := ValidateVersion(version); err != nil {
		return "", "", false
	}
	return version, mid, true
}

var prereleaseSuffixRe = regexp.MustCompile(`(?i)(a|b|rc|alpha|beta|dev)[0-9]*$`)

// IsPrerelease reports whether a Python version is a pre-release such as
// 3.14.0a1, 3.14.0b2 or 3.14.0rc1.
func IsPrerelease(version string) bool {
	v := NormalizeVersion(version)
	if v == "" {
		return false
	}
	return prereleaseSuffixRe.MatchString(strings.ToLower(v))
}

func pythonVersionParts(v string) (main []int64, suffix string) {
	v = NormalizeVersion(v)
	i := 0
	for i < len(v) {
		c := v[i]
		if (c >= '0' && c <= '9') || c == '.' {
			i++
			continue
		}
		break
	}
	mainStr := strings.TrimRight(v[:i], ".")
	suffix = v[len(mainStr):]
	if mainStr == "" {
		return nil, strings.ToLower(v)
	}
	for _, part := range strings.Split(mainStr, ".") {
		if part == "" {
			main = append(main, 0)
			continue
		}
		n, _ := strconv.ParseInt(part, 10, 64)
		main = append(main, n)
	}
	return main, strings.ToLower(suffix)
}

func suffixRank(suffix string) int {
	if suffix == "" {
		return 5
	}
	low := strings.ToLower(suffix)
	switch {
	case strings.HasPrefix(low, "rc"):
		return 4
	case strings.HasPrefix(low, "b") || strings.HasPrefix(low, "beta"):
		return 3
	case strings.HasPrefix(low, "a") || strings.HasPrefix(low, "alpha"):
		return 2
	case strings.HasPrefix(low, "dev"):
		return 1
	default:
		return 0
	}
}

// CompareVersions compares two Python version strings; a final release is
// newer than a pre-release of the same numeric version.
func CompareVersions(a, b string) int {
	am, as := pythonVersionParts(a)
	bm, bs := pythonVersionParts(b)
	n := len(am)
	if len(bm) > n {
		n = len(bm)
	}
	for i := 0; i < n; i++ {
		var av, bv int64
		if i < len(am) {
			av = am[i]
		}
		if i < len(bm) {
			bv = bm[i]
		}
		if av != bv {
			if av < bv {
				return -1
			}
			return 1
		}
	}
	if as == bs {
		return 0
	}
	if ar, br := suffixRank(as), suffixRank(bs); ar != br {
		if ar < br {
			return -1
		}
		return 1
	}
	return strings.Compare(as, bs)
}

func (p *Provider) listReleaseAssets(ctx context.Context, rt *core.Runtime) ([]releaseAsset, error) {
	triple, err := hostTriple(effectiveGOOS(rt), effectiveGOARCH(rt))
	if err != nil {
		return nil, err
	}
	releases, err := p.fetchReleases(ctx, rt)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var out []releaseAsset
	for _, rel := range releases {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		date := ""
		if ts, err := time.Parse(time.RFC3339, strings.TrimSpace(rel.PublishedAt)); err == nil {
			date = ts.Format("2006-01-02")
		}
		for _, asset := range rel.Assets {
			version, rawVersion, ok := parseAssetVersion(asset.Name, triple)
			if !ok {
				continue
			}
			if seen[version] {
				continue
			}
			seen[version] = true
			url := strings.TrimSpace(asset.BrowserDownloadURL)
			if url == "" {
				continue
			}
			out = append(out, releaseAsset{
				Version:     version,
				RawVersion:  rawVersion,
				Filename:    asset.Name,
				URL:         url,
				SHA256:      assetSHA256(asset),
				Size:        asset.Size,
				Prerelease:  IsPrerelease(version),
				ReleaseDate: date,
			})
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if c := CompareVersions(out[i].Version, out[j].Version); c != 0 {
			return c > 0
		}
		return out[i].Filename < out[j].Filename
	})
	return out, nil
}

// ListVersions lists installable standalone CPython versions for the host.
func (p *Provider) ListVersions(ctx context.Context, rt *core.Runtime) ([]domain.VersionOption, error) {
	assets, err := p.listReleaseAssets(ctx, rt)
	if err != nil {
		return nil, err
	}
	if len(assets) == 0 {
		return nil, fmt.Errorf("没有找到适用于当前平台的 Python 发行包")
	}
	options := make([]domain.VersionOption, 0, len(assets))
	latestMarked := false
	for _, a := range assets {
		latest := !latestMarked && !a.Prerelease
		if latest {
			latestMarked = true
		}
		label := "Python " + a.Version
		if a.Prerelease {
			label += "（预发布）"
		}
		options = append(options, domain.VersionOption{
			Version:     a.Version,
			Label:       label,
			Latest:      latest,
			LTS:         false,
			Prerelease:  a.Prerelease,
			ReleaseDate: a.ReleaseDate,
		})
	}
	if !latestMarked && len(options) > 0 {
		options[0].Latest = true
	}
	return options, nil
}

func (p *Provider) resolveInstallRelease(ctx context.Context, rt *core.Runtime, raw string) (releaseAsset, error) {
	assets, err := p.listReleaseAssets(ctx, rt)
	if err != nil {
		return releaseAsset{}, err
	}
	if len(assets) == 0 {
		return releaseAsset{}, fmt.Errorf("没有找到适用于当前平台的 Python 发行包")
	}
	req := NormalizeVersion(raw)
	key := strings.ToLower(strings.TrimSpace(req))
	switch key {
	case "", "latest", "stable", "current":
		for _, a := range assets {
			if !a.Prerelease {
				return a, nil
			}
		}
		return assets[0], nil
	}
	for _, a := range assets {
		if strings.EqualFold(a.Version, req) {
			return a, nil
		}
	}
	prefix := strings.TrimSuffix(key, ".") + "."
	found := false
	var chosen releaseAsset
	for _, a := range assets {
		low := strings.ToLower(a.Version)
		if !strings.HasPrefix(low, prefix) {
			continue
		}
		if !found || (chosen.Prerelease && !a.Prerelease) {
			chosen = a
			found = true
		}
	}
	if found {
		return chosen, nil
	}
	return releaseAsset{}, fmt.Errorf("未找到可安装的 Python 版本 %q", raw)
}

var pythonVersionParseRe = regexp.MustCompile(`(?i)\bpython\s+([0-9]+\.[0-9]+(?:\.[0-9]+)?(?:[A-Za-z0-9._+-]*))`)

func parsePythonVersionOutput(output string) (version string, ok bool) {
	output = strings.TrimSpace(output)
	if output == "" {
		return "", false
	}
	if m := pythonVersionParseRe.FindStringSubmatch(output); len(m) == 2 {
		v := NormalizeVersion(m[1])
		if ValidateVersion(v) == nil {
			return v, true
		}
	}
	for _, field := range strings.Fields(output) {
		tok := strings.Trim(field, `"'(),;:`)
		v := NormalizeVersion(tok)
		if !strings.Contains(v, ".") || ValidateVersion(v) != nil {
			continue
		}
		if v[0] >= '0' && v[0] <= '9' {
			return v, true
		}
	}
	return "", false
}

func firstNonEmptyLine(s string) string {
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(line)
		if line != "" {
			return line
		}
	}
	return ""
}

func safeArchiveFilename(name string) bool {
	name = strings.TrimSpace(name)
	if name == "" || name != filepath.Base(name) {
		return false
	}
	if strings.ContainsAny(name, `/\`) || name == "." || name == ".." {
		return false
	}
	return true
}
