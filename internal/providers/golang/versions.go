package golang

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
	"github.com/jeanhua/lambda/internal/fetch"
)

const (
	// ReleasesURL is the official Go release metadata endpoint. It includes
	// unstable releases so that exact pre-release lookups are possible while
	// ListVersions filters them out.
	ReleasesURL = "https://go.dev/dl/?mode=json&include=all"
	// DownloadBaseURL is the official prefix for Go release downloads.
	DownloadBaseURL = "https://go.dev/dl/"

	maxReleasesBytes = 8 << 20
)

// Release is one entry of the go.dev release metadata list.
type Release struct {
	Version string        `json:"version"`
	Stable  bool          `json:"stable"`
	Files   []ReleaseFile `json:"files"`
}

// ReleaseFile is one downloadable artifact of a Go release.
type ReleaseFile struct {
	Filename string `json:"filename"`
	OS       string `json:"os"`
	Arch     string `json:"arch"`
	Version  string `json:"version"`
	SHA256   string `json:"sha256"`
	Size     int64  `json:"size"`
	Kind     string `json:"kind"`
}

var goVersionPattern = regexp.MustCompile(`(?i)\bgo\s+version\s+(?:devel\s+)?(go[0-9][^\s]*)`)

// NormalizeVersion strips surrounding whitespace and a leading "go" prefix,
// returning the canonical version form used in paths and metadata
// (for example "go1.24.2" -> "1.24.2").
func NormalizeVersion(version string) string {
	v := strings.TrimSpace(version)
	if len(v) > 2 && strings.EqualFold(v[:2], "go") && v[2] >= '0' && v[2] <= '9' {
		v = v[2:]
	}
	return strings.TrimSpace(v)
}

// ValidateVersion checks that version only contains letters, digits, dots,
// underscores and hyphens and cannot escape the managed directory.
func ValidateVersion(version string) error {
	if version == "" {
		return errors.New("版本号不能为空")
	}
	for i, r := range version {
		allowed := (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') ||
			(r >= '0' && r <= '9') || r == '.' || r == '_' || r == '-'
		if !allowed {
			return fmt.Errorf("版本号包含非法字符 %q，只允许字母、数字、点、下划线和连字符", r)
		}
		if i == 0 && (r == '.' || r == '_' || r == '-') {
			return errors.New("版本号必须以字母或数字开头")
		}
	}
	if version == "." || version == ".." {
		return errors.New("版本号不能为 . 或 ..")
	}
	return nil
}

// parseVersionToken parses a single token such as "go1.24.2" or "1.24.2".
func parseVersionToken(token string) (raw, version string, ok bool) {
	tok := strings.TrimSpace(token)
	if tok == "" {
		return "", "", false
	}
	if fields := strings.Fields(tok); len(fields) > 0 {
		tok = fields[0]
	}
	norm := NormalizeVersion(tok)
	if err := ValidateVersion(norm); err != nil {
		return "", "", false
	}
	// Real Go versions always start with a digit; this prevents directory
	// names like "vendor" from being mistaken for version numbers.
	if norm[0] < '0' || norm[0] > '9' {
		return "", "", false
	}
	return "go" + norm, norm, true
}

// ParseGoVersion parses the output of `go version` (or the first line of a Go
// VERSION file). It accepts forms such as
// "go version go1.24.2 windows/amd64" and "go version devel go1.26-abc ...".
func ParseGoVersion(output string) (rawVersion, version string, ok bool) {
	return parseGoVersionOutput(output)
}

func parseGoVersionOutput(output string) (rawVersion, version string, ok bool) {
	if m := goVersionPattern.FindStringSubmatch(output); len(m) == 2 {
		return parseVersionToken(m[1])
	}
	for _, field := range strings.Fields(output) {
		if len(field) > 2 && strings.EqualFold(field[:2], "go") && field[2] >= '0' && field[2] <= '9' {
			if raw, v, ok := parseVersionToken(field); ok {
				return raw, v, true
			}
		}
	}
	return "", "", false
}

// CompareVersions compares two Go version strings numerically, treating a
// release without a pre-release suffix (e.g. 1.25) as newer than 1.25rc1.
func CompareVersions(a, b string) int {
	aNorm, bNorm := NormalizeVersion(a), NormalizeVersion(b)
	aMain, aSuffix := splitNumericPrefix(aNorm)
	bMain, bSuffix := splitNumericPrefix(bNorm)
	if aMain == "" || bMain == "" {
		return strings.Compare(aNorm, bNorm)
	}
	aParts := strings.Split(aMain, ".")
	bParts := strings.Split(bMain, ".")
	n := len(aParts)
	if len(bParts) > n {
		n = len(bParts)
	}
	for i := 0; i < n; i++ {
		av, bv := 0, 0
		if i < len(aParts) {
			av, _ = strconv.Atoi(aParts[i])
		}
		if i < len(bParts) {
			bv, _ = strconv.Atoi(bParts[i])
		}
		if av != bv {
			if av < bv {
				return -1
			}
			return 1
		}
	}
	if aSuffix == bSuffix {
		return 0
	}
	if aSuffix == "" {
		return 1
	}
	if bSuffix == "" {
		return -1
	}
	return strings.Compare(aSuffix, bSuffix)
}

func splitNumericPrefix(v string) (main, suffix string) {
	i := 0
	for i < len(v) {
		c := v[i]
		if (c >= '0' && c <= '9') || c == '.' {
			i++
			continue
		}
		break
	}
	main = strings.TrimRight(v[:i], ".")
	suffix = v[len(main):]
	if main == "" {
		return "", v
	}
	return main, suffix
}

func isPrereleaseVersion(version string) bool {
	lower := strings.ToLower(NormalizeVersion(version))
	return strings.Contains(lower, "rc") ||
		strings.Contains(lower, "beta") ||
		strings.Contains(lower, "alpha")
}

func (p *Provider) releasesEndpoint() string {
	if p != nil && strings.TrimSpace(p.ReleasesURL) != "" {
		return strings.TrimSpace(p.ReleasesURL)
	}
	return ReleasesURL
}

func (p *Provider) downloadBase() string {
	if p != nil && strings.TrimSpace(p.DownloadBaseURL) != "" {
		return strings.TrimSpace(p.DownloadBaseURL)
	}
	return DownloadBaseURL
}

// FetchReleases downloads the raw Go release metadata list from go.dev.
func FetchReleases(ctx context.Context, rt *core.Runtime) ([]Release, error) {
	p := &Provider{ReleasesURL: ReleasesURL, DownloadBaseURL: DownloadBaseURL}
	return p.fetchReleases(ctx, rt)
}

func (p *Provider) fetchReleases(ctx context.Context, rt *core.Runtime) ([]Release, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if rt == nil {
		return nil, errors.New("缺少运行时")
	}
	var releases []Release
	if err := fetch.GetJSON(ctx, rt.HTTP, p.releasesEndpoint(), maxReleasesBytes, &releases); err != nil {
		return nil, fmt.Errorf("获取 Go 版本列表失败: %w", err)
	}
	if releases == nil {
		releases = []Release{}
	}
	return releases, nil
}

// FetchRelease fetches release metadata using the default go.dev endpoint.
// An empty version or "latest" selects the newest stable release; an exact
// version accepts both "1.24.2" and "go1.24.2".
func FetchRelease(ctx context.Context, rt *core.Runtime, version string) (Release, error) {
	p := &Provider{ReleasesURL: ReleasesURL, DownloadBaseURL: DownloadBaseURL}
	return p.FetchRelease(ctx, rt, version)
}

// FetchRelease resolves one release by exact version or the latest stable
// release.
func (p *Provider) FetchRelease(ctx context.Context, rt *core.Runtime, version string) (Release, error) {
	if _, _, err := validateVersionInput(version); err != nil {
		return Release{}, err
	}
	releases, err := p.fetchReleases(ctx, rt)
	if err != nil {
		return Release{}, err
	}
	return pickRelease(releases, version)
}

func validateVersionInput(input string) (normalized string, isLatest bool, err error) {
	trimmed := strings.TrimSpace(input)
	if trimmed == "" || strings.EqualFold(trimmed, "latest") {
		return "", true, nil
	}
	normalized = NormalizeVersion(trimmed)
	if err := ValidateVersion(normalized); err != nil {
		return "", false, fmt.Errorf("无效的 Go 版本号 %q: %w", trimmed, err)
	}
	return normalized, false, nil
}

func pickRelease(releases []Release, input string) (Release, error) {
	norm, isLatest, err := validateVersionInput(input)
	if err != nil {
		return Release{}, err
	}
	if isLatest {
		for _, rel := range releases {
			if !rel.Stable {
				continue
			}
			if isPrereleaseVersion(rel.Version) {
				continue
			}
			return rel, nil
		}
		return Release{}, errors.New("未找到可用的 Go 稳定版本")
	}
	for _, rel := range releases {
		if NormalizeVersion(rel.Version) == norm {
			return rel, nil
		}
	}
	return Release{}, fmt.Errorf("未找到 Go 版本 %q（官方发布列表中不存在该版本）", strings.TrimSpace(input))
}

// ListVersions returns stable Go releases with a downloadable archive for the
// runtime platform, newest first in the order reported by go.dev.
func (p *Provider) ListVersions(ctx context.Context, rt *core.Runtime) ([]domain.VersionOption, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	releases, err := p.fetchReleases(ctx, rt)
	if err != nil {
		return nil, err
	}
	goos, goarch := effectiveGOOS(rt), effectiveGOARCH(rt)
	options := make([]domain.VersionOption, 0)
	for _, rel := range releases {
		if !rel.Stable {
			continue
		}
		norm := NormalizeVersion(rel.Version)
		if err := ValidateVersion(norm); err != nil {
			continue
		}
		if norm[0] < '0' || norm[0] > '9' {
			continue
		}
		if isPrereleaseVersion(norm) {
			continue
		}
		if _, ok := selectArchiveFile(rel.Files, goos, goarch); !ok {
			continue
		}
		options = append(options, domain.VersionOption{
			Version:    norm,
			Label:      "go" + norm,
			Latest:     len(options) == 0,
			Prerelease: isPrereleaseVersion(norm),
		})
	}
	return options, nil
}

func selectArchiveFile(files []ReleaseFile, goos, goarch string) (ReleaseFile, bool) {
	ext := ".tar.gz"
	if goos == "windows" {
		ext = ".zip"
	}
	for _, f := range files {
		if f.Kind != "archive" {
			continue
		}
		if f.OS != goos || !archMatches(f.Arch, goarch) {
			continue
		}
		if !strings.HasSuffix(strings.ToLower(f.Filename), ext) {
			continue
		}
		return f, true
	}
	return ReleaseFile{}, false
}

func archMatches(fileArch, goarch string) bool {
	if fileArch == goarch {
		return true
	}
	// The download site uses armv6l (and occasionally armv7l) for GOARCH=arm.
	if goarch == "arm" && (fileArch == "armv6l" || fileArch == "armv7l") {
		return true
	}
	return false
}

func validateArchiveFilename(name string) error {
	if name == "" || name != filepath.Base(name) || strings.ContainsAny(name, `/\`) ||
		strings.Contains(name, "..") || strings.HasPrefix(name, ".") {
		return fmt.Errorf("Go 发布包文件名无效: %q", name)
	}
	return nil
}

// resolvedRelease carries everything needed to plan and apply an install.
type resolvedRelease struct {
	Release     Release
	File        ReleaseFile
	Version     string // normalized, e.g. "1.24.2"
	RawVersion  string // upstream form, e.g. "go1.24.2"
	URL         string
	ArchivePath string
}

func (p *Provider) resolveInstallRelease(ctx context.Context, rt *core.Runtime, input string) (resolvedRelease, error) {
	if _, _, err := validateVersionInput(input); err != nil {
		return resolvedRelease{}, err
	}
	releases, err := p.fetchReleases(ctx, rt)
	if err != nil {
		return resolvedRelease{}, err
	}
	rel, err := pickRelease(releases, input)
	if err != nil {
		return resolvedRelease{}, err
	}
	norm := NormalizeVersion(rel.Version)
	if err := ValidateVersion(norm); err != nil {
		return resolvedRelease{}, fmt.Errorf("Go 发布信息中的版本号无效 %q: %w", rel.Version, err)
	}
	if norm == "" || norm[0] < '0' || norm[0] > '9' {
		return resolvedRelease{}, fmt.Errorf("Go 发布信息中的版本号无效 %q", rel.Version)
	}
	goos, goarch := effectiveGOOS(rt), effectiveGOARCH(rt)
	file, ok := selectArchiveFile(rel.Files, goos, goarch)
	if !ok {
		return resolvedRelease{}, fmt.Errorf("Go %s 没有适用于 %s/%s 的归档安装包", rel.Version, goos, goarch)
	}
	if err := validateArchiveFilename(file.Filename); err != nil {
		return resolvedRelease{}, err
	}
	url := strings.TrimRight(p.downloadBase(), "/") + "/" + file.Filename
	return resolvedRelease{
		Release:     rel,
		File:        file,
		Version:     norm,
		RawVersion:  "go" + norm,
		URL:         url,
		ArchivePath: filepath.Join(downloadDir(rt), file.Filename),
	}, nil
}
