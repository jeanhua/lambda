package uv

import (
	"context"
	"errors"
	"fmt"
	"net/url"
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
	// ReleaseURL lists uv releases published by Astral on GitHub.
	ReleaseURL = "https://api.github.com/repos/astral-sh/uv/releases?per_page=100"

	maxReleasesBytes = 24 << 20
	maxChecksumBytes = 1 << 20
	checksumTimeout  = 30 * time.Second
	versionFetchTime = 30 * time.Second

	githubReleasesPerPage = 100
	maxReleasePages       = 10
)

// ErrAlreadyLatest is returned by PlanUpgrade when the installation already
// runs the newest stable uv release.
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
	Draft       bool          `json:"draft"`
	Prerelease  bool          `json:"prerelease"`
	PublishedAt string        `json:"published_at"`
	Assets      []githubAsset `json:"assets"`
}

// releaseAsset is one installable uv archive for the current platform.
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

func releasePageURL(endpoint string, page int) (string, error) {
	u, err := url.Parse(strings.TrimSpace(endpoint))
	if err != nil {
		return "", fmt.Errorf("无效的版本列表地址 %q: %w", endpoint, err)
	}
	if u.Scheme == "" || u.Host == "" {
		return "", fmt.Errorf("无效的版本列表地址 %q", endpoint)
	}
	q := u.Query()
	q.Set("per_page", strconv.Itoa(githubReleasesPerPage))
	q.Set("page", strconv.Itoa(page))
	u.RawQuery = q.Encode()
	return u.String(), nil
}

func (p *Provider) fetchReleases(ctx context.Context, rt *core.Runtime) ([]githubRelease, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if rt == nil {
		return nil, errNoRuntime
	}
	reqCtx, cancel := context.WithTimeout(ctx, versionFetchTime)
	defer cancel()
	endpoint := p.releasesEndpoint()
	all := make([]githubRelease, 0, githubReleasesPerPage)
	seen := map[string]bool{}
	for page := 1; page <= maxReleasePages; page++ {
		pageURL, err := releasePageURL(endpoint, page)
		if err != nil {
			return nil, fmt.Errorf("获取 uv 版本列表失败: %w", err)
		}
		var releases []githubRelease
		if err := fetch.GetJSON(reqCtx, rt.HTTP, pageURL, maxReleasesBytes, &releases); err != nil {
			return nil, fmt.Errorf("获取 uv 版本列表失败: %w", err)
		}
		added := 0
		for _, rel := range releases {
			key := strings.TrimSpace(rel.TagName) + "\x00" + strings.TrimSpace(rel.PublishedAt) + "\x00" + strconv.FormatBool(rel.Draft) + "\x00" + strconv.FormatBool(rel.Prerelease)
			if seen[key] {
				continue
			}
			seen[key] = true
			all = append(all, rel)
			added++
		}
		if len(releases) < githubReleasesPerPage || added == 0 {
			break
		}
	}
	return all, nil
}

// hostAssetName maps GOOS/GOARCH to the official uv release asset name.
func hostAssetName(goos, goarch string) (string, error) {
	switch normalizeGOOS(goos) + "/" + normalizeGOARCH(goarch) {
	case "windows/amd64":
		return "uv-x86_64-pc-windows-msvc.zip", nil
	case "windows/arm64":
		return "uv-aarch64-pc-windows-msvc.zip", nil
	case "windows/386":
		return "uv-i686-pc-windows-msvc.zip", nil
	case "linux/amd64":
		return "uv-x86_64-unknown-linux-gnu.tar.gz", nil
	case "linux/arm64":
		return "uv-aarch64-unknown-linux-gnu.tar.gz", nil
	case "linux/386":
		return "uv-i686-unknown-linux-gnu.tar.gz", nil
	case "linux/arm":
		return "uv-armv7-unknown-linux-gnueabihf.tar.gz", nil
	case "linux/ppc64le":
		return "uv-powerpc64le-unknown-linux-gnu.tar.gz", nil
	case "linux/riscv64":
		return "uv-riscv64gc-unknown-linux-gnu.tar.gz", nil
	case "darwin/amd64":
		return "uv-x86_64-apple-darwin.tar.gz", nil
	case "darwin/arm64":
		return "uv-aarch64-apple-darwin.tar.gz", nil
	default:
		return "", fmt.Errorf("不支持的平台：%s/%s（无法映射 uv 发行包）", goos, goarch)
	}
}

// NormalizeVersion strips common prefixes and whitespace from a uv version.
func NormalizeVersion(raw string) string {
	v := strings.TrimSpace(raw)
	v = strings.Trim(v, `"'`)
	low := strings.ToLower(v)
	for _, prefix := range []string{"uv-", "uv"} {
		if strings.HasPrefix(low, prefix) {
			rest := strings.TrimSpace(v[len(prefix):])
			if rest != "" && rest[0] >= '0' && rest[0] <= '9' {
				v = rest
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

var uvSafeVersionRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]*$`)

// ValidateVersion checks that version only contains safe filename chars.
func ValidateVersion(version string) error {
	version = strings.TrimSpace(version)
	if version == "" {
		return errors.New("版本号不能为空")
	}
	if strings.Contains(version, "..") || !uvSafeVersionRe.MatchString(version) {
		return fmt.Errorf("无效的版本号 %q", version)
	}
	return nil
}

func hasVersionShape(v string) bool {
	if v == "" || v[0] < '0' || v[0] > '9' || !strings.Contains(v, ".") {
		return false
	}
	return ValidateVersion(v) == nil
}

var uvPrereleaseRe = regexp.MustCompile(`(?i)(?:a|b|rc|alpha|beta|dev|pre|preview)[0-9]*$`)

// IsPrerelease reports whether a uv version is a pre-release.
func IsPrerelease(version string) bool {
	v := NormalizeVersion(version)
	if v == "" {
		return false
	}
	return uvPrereleaseRe.MatchString(strings.ToLower(v))
}

func versionTokens(v string) []string {
	var tokens []string
	for i := 0; i < len(v); {
		c := v[i]
		var kind byte
		switch {
		case c >= '0' && c <= '9':
			kind = 'd'
		case (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z'):
			kind = 'a'
		default:
			i++
			continue
		}
		j := i + 1
		for j < len(v) {
			d := v[j]
			var k byte
			switch {
			case d >= '0' && d <= '9':
				k = 'd'
			case (d >= 'a' && d <= 'z') || (d >= 'A' && d <= 'Z'):
				k = 'a'
			default:
				k = 0
			}
			if k != kind {
				break
			}
			j++
		}
		tokens = append(tokens, v[i:j])
		i = j
	}
	return tokens
}

func compareNumericTokens(a, b string) int {
	ta := strings.TrimLeft(a, "0")
	tb := strings.TrimLeft(b, "0")
	if ta == "" {
		ta = "0"
	}
	if tb == "" {
		tb = "0"
	}
	if len(ta) != len(tb) {
		if len(ta) < len(tb) {
			return -1
		}
		return 1
	}
	return strings.Compare(ta, tb)
}

func trimLeadingV(v string) string {
	v = strings.TrimSpace(v)
	if len(v) >= 2 && (v[0] == 'v' || v[0] == 'V') && v[1] >= '0' && v[1] <= '9' {
		return v[1:]
	}
	return v
}

// CompareVersions compares two uv version strings.
func CompareVersions(a, b string) int {
	a = trimLeadingV(NormalizeVersion(a))
	b = trimLeadingV(NormalizeVersion(b))
	ta, tb := versionTokens(a), versionTokens(b)
	max := len(ta)
	if len(tb) > max {
		max = len(tb)
	}
	for i := 0; i < max; i++ {
		if i >= len(ta) || i >= len(tb) {
			longer := ta
			if i >= len(ta) {
				longer = tb
			}
			next := longer[i]
			isDigits := next != "" && next[0] >= '0' && next[0] <= '9'
			if i >= len(ta) {
				if isDigits {
					return -1
				}
				return 1
			}
			if isDigits {
				return 1
			}
			return -1
		}
		sa, sb := ta[i], tb[i]
		da := sa[0] >= '0' && sa[0] <= '9'
		db := sb[0] >= '0' && sb[0] <= '9'
		var c int
		switch {
		case da && db:
			c = compareNumericTokens(sa, sb)
		case da:
			c = 1
		case db:
			c = -1
		default:
			c = strings.Compare(strings.ToLower(sa), strings.ToLower(sb))
		}
		if c != 0 {
			return c
		}
	}
	return 0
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

// parseUVVersionOutput extracts a version from `uv --version` output such as
// "uv 0.14.0 (hash date)".
func parseUVVersionOutput(output string) (version string, ok bool) {
	output = strings.TrimSpace(output)
	if output == "" {
		return "", false
	}
	if m := uvVersionOutputRe.FindStringSubmatch(output); len(m) == 2 {
		v := NormalizeVersion(m[1])
		if ValidateVersion(v) == nil {
			return v, true
		}
	}
	for _, field := range strings.Fields(output) {
		tok := strings.Trim(field, `"'(),;:`)
		v := NormalizeVersion(tok)
		if !hasVersionShape(v) {
			continue
		}
		return v, true
	}
	return "", false
}

var uvVersionOutputRe = regexp.MustCompile(`(?i)\buv\s+v?([0-9][0-9A-Za-z._+-]*)`)

func (p *Provider) listReleaseAssets(ctx context.Context, rt *core.Runtime) ([]releaseAsset, error) {
	assetName, err := hostAssetName(effectiveGOOS(rt), effectiveGOARCH(rt))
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
		if rel.Draft {
			continue
		}
		rawTag := strings.TrimSpace(rel.TagName)
		version := NormalizeVersion(rawTag)
		if !hasVersionShape(version) || seen[version] {
			continue
		}
		var asset *githubAsset
		for i := range rel.Assets {
			if rel.Assets[i].Name == assetName {
				asset = &rel.Assets[i]
				break
			}
		}
		if asset == nil {
			continue
		}
		url := strings.TrimSpace(asset.BrowserDownloadURL)
		if url == "" {
			continue
		}
		seen[version] = true
		date := ""
		if ts, parseErr := time.Parse(time.RFC3339, strings.TrimSpace(rel.PublishedAt)); parseErr == nil {
			date = ts.Format("2006-01-02")
		}
		out = append(out, releaseAsset{
			Version:     version,
			RawVersion:  rawTag,
			Filename:    asset.Name,
			URL:         url,
			SHA256:      assetSHA256(*asset),
			Size:        asset.Size,
			Prerelease:  rel.Prerelease || IsPrerelease(version),
			ReleaseDate: date,
		})
	}
	sort.SliceStable(out, func(i, j int) bool {
		if c := CompareVersions(out[i].Version, out[j].Version); c != 0 {
			return c > 0
		}
		return out[i].Version < out[j].Version
	})
	return out, nil
}

// ListVersions lists installable uv versions for the host.
func (p *Provider) ListVersions(ctx context.Context, rt *core.Runtime) ([]domain.VersionOption, error) {
	if rt == nil {
		return nil, errNoRuntime
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	assets, err := p.listReleaseAssets(ctx, rt)
	if err != nil {
		return nil, err
	}
	if len(assets) == 0 {
		return nil, fmt.Errorf("没有找到适用于当前平台的 uv 发行包")
	}
	options := make([]domain.VersionOption, 0, len(assets))
	latestMarked := false
	for _, a := range assets {
		latest := !latestMarked && !a.Prerelease
		if latest {
			latestMarked = true
		}
		label := "uv " + a.Version
		if a.Prerelease {
			label += "（预发布）"
		}
		options = append(options, domain.VersionOption{
			Version:     a.Version,
			Label:       label,
			Latest:      latest,
			Prerelease:  a.Prerelease,
			ReleaseDate: a.ReleaseDate,
		})
	}
	if !latestMarked && len(options) > 0 {
		options[0].Latest = true
	}
	return options, nil
}

func (p *Provider) resolveRelease(ctx context.Context, rt *core.Runtime, requested string) (releaseAsset, error) {
	assets, err := p.listReleaseAssets(ctx, rt)
	if err != nil {
		return releaseAsset{}, err
	}
	if len(assets) == 0 {
		return releaseAsset{}, fmt.Errorf("没有找到适用于当前平台的 uv 发行包")
	}
	raw := strings.TrimSpace(requested)
	req := NormalizeVersion(raw)
	key := strings.ToLower(strings.TrimSpace(req))
	var chosen *releaseAsset
	switch key {
	case "", "latest", "stable", "current":
		for i := range assets {
			if !assets[i].Prerelease {
				chosen = &assets[i]
				break
			}
		}
		if chosen == nil {
			chosen = &assets[0]
		}
	default:
		for i := range assets {
			if strings.EqualFold(assets[i].Version, req) {
				chosen = &assets[i]
				break
			}
		}
		if chosen == nil {
			prefix := strings.TrimSuffix(key, ".") + "."
			for i := range assets {
				if !strings.HasPrefix(strings.ToLower(assets[i].Version), prefix) {
					continue
				}
				if chosen == nil || (chosen.Prerelease && !assets[i].Prerelease) {
					chosen = &assets[i]
				}
			}
		}
		if chosen == nil {
			return releaseAsset{}, fmt.Errorf("未找到可安装的 uv 版本 %q", requested)
		}
	}
	res := *chosen
	if res.SHA256 == "" {
		sum, err := p.fetchAssetChecksum(ctx, rt, res.URL+".sha256", res.Filename)
		if err != nil {
			return releaseAsset{}, fmt.Errorf("获取 uv %s 的 SHA-256 校验值失败: %w", res.Version, err)
		}
		res.SHA256 = sum
	}
	if parseSHA256Digest(res.SHA256) == "" {
		return releaseAsset{}, fmt.Errorf("uv %s 的 SHA-256 校验值无效", res.Version)
	}
	return res, nil
}

func (p *Provider) fetchAssetChecksum(ctx context.Context, rt *core.Runtime, url, filename string) (string, error) {
	reqCtx, cancel := context.WithTimeout(ctx, checksumTimeout)
	defer cancel()
	data, err := fetch.GetBytes(reqCtx, rt.HTTP, url, maxChecksumBytes)
	if err != nil {
		return "", err
	}
	content := strings.TrimPrefix(string(data), "\ufeff")
	for _, raw := range strings.Split(content, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		sum := parseSHA256Digest(fields[0])
		if sum == "" {
			continue
		}
		if len(fields) >= 2 {
			name := strings.TrimPrefix(fields[1], "*")
			if filename != "" && name != filename {
				continue
			}
		}
		return sum, nil
	}
	if m := checksumHex64Re.FindString(content); m != "" {
		return parseSHA256Digest(m), nil
	}
	return "", fmt.Errorf("校验文件中未找到 %s 的 SHA-256", filename)
}

var checksumHex64Re = regexp.MustCompile(`\b[0-9a-fA-F]{64}\b`)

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

func versionFromDirName(name string) (string, bool) {
	v := NormalizeVersion(name)
	if !hasVersionShape(v) {
		return "", false
	}
	return v, true
}

func sortVersionNamesDesc(names []string) {
	sort.SliceStable(names, func(i, j int) bool {
		c := CompareVersions(names[i], names[j])
		if c != 0 {
			return c > 0
		}
		return names[i] > names[j]
	})
}
