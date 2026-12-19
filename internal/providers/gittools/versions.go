package gittools

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
	"github.com/jeanhua/lambda/internal/fetch"
)

var (
	gitOutputRe    = regexp.MustCompile(`(?i)git version\s+([0-9][^\s]*)`)
	ghOutputRe     = regexp.MustCompile(`(?i)gh version\s+([0-9][^\s]*)`)
	gitLFSOutputRe = regexp.MustCompile(`(?i)git-lfs/([0-9][^\s]*)`)

	gitWindowsTokenRe  = regexp.MustCompile(`(?i)^([0-9]+(?:\.[0-9]+)+)\.windows\.([0-9]+)$`)
	gitForWindowsTagRe = regexp.MustCompile(`(?i)^v?([0-9]+(?:\.[0-9]+)+)\.windows\.([0-9]+)$`)
	prereleaseRe       = regexp.MustCompile(`(?i)(?:^|[._-])(alpha|beta|rc|milestone|snapshot|preview|m[0-9]+)(?:[._-]?[0-9]+)?(?:$|[._-])`)
	hexStringRe        = regexp.MustCompile(`^[0-9a-fA-F]+$`)
	checksumHex64Re    = regexp.MustCompile(`\b[0-9a-fA-F]{64}\b`)
)

// parseToolVersionOutput extracts a comparable version from a tool's version
// command output. Git for Windows reports versions such as
// "2.56.1.windows.2", which are normalized to "2.56.1.2" so they compare
// against release tags ("v2.56.1.windows.2").
func parseToolVersionOutput(id, output string) (version, raw string, ok bool) {
	raw = firstNonEmptyLine(output)
	var re *regexp.Regexp
	switch id {
	case domain.ProviderGit:
		m := gitOutputRe.FindStringSubmatch(output)
		if len(m) != 2 {
			return "", raw, false
		}
		v, ok := normalizeGitVersionToken(m[1])
		if !ok {
			return "", raw, false
		}
		return v, raw, true
	case domain.ProviderGitHubCLI:
		re = ghOutputRe
	case domain.ProviderGitLFS:
		re = gitLFSOutputRe
	default:
		return "", raw, false
	}
	m := re.FindStringSubmatch(output)
	if len(m) != 2 {
		return "", raw, false
	}
	v := normalizeGenericVersionToken(m[1])
	if v == "" {
		return "", raw, false
	}
	return v, raw, true
}

func normalizeGenericVersionToken(token string) string {
	token = strings.TrimSpace(token)
	token = strings.TrimRight(token, ".,;:)")
	token = normalizeRequestedVersion(token)
	if token == "" || token[0] < '0' || token[0] > '9' {
		return ""
	}
	if validateVersion(token) != nil {
		return ""
	}
	return token
}

func normalizeGitVersionToken(token string) (string, bool) {
	token = strings.TrimSpace(strings.TrimRight(token, ".,;:)"))
	if m := gitWindowsTokenRe.FindStringSubmatch(token); len(m) == 3 {
		build, err := strconv.Atoi(m[2])
		if err != nil || build < 1 {
			return "", false
		}
		return gitForWindowsVersion(m[1], build), true
	}
	v := normalizeGenericVersionToken(token)
	if v == "" {
		return "", false
	}
	return v, true
}

// gitForWindowsVersion maps a Git for Windows tag (v2.56.1.windows.2) to the
// comparable version used by release assets (2.56.1.2). The first Windows
// build of a release keeps the base version (2.47.1.windows.1 -> 2.47.1).
func gitForWindowsVersion(base string, build int) string {
	if build <= 1 {
		return base
	}
	return base + "." + strconv.Itoa(build)
}

func isPrereleaseVersion(v string) bool {
	return prereleaseRe.MatchString(v)
}

func isHexString(s string) bool {
	return s != "" && hexStringRe.MatchString(s)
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

func compareVersions(a, b string) int {
	a = trimLeadingV(a)
	b = trimLeadingV(b)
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

func sortVersionsDesc(options []domain.VersionOption) {
	sort.SliceStable(options, func(i, j int) bool {
		return compareVersions(options[i].Version, options[j].Version) > 0
	})
}

func markLatest(options []domain.VersionOption, preferred string) {
	preferred = strings.TrimSpace(preferred)
	if preferred != "" {
		for i := range options {
			if options[i].Version == preferred && !options[i].Prerelease {
				options[i].Latest = true
				return
			}
		}
	}
	for i := range options {
		if !options[i].Prerelease {
			options[i].Latest = true
			return
		}
	}
	if len(options) > 0 {
		options[0].Latest = true
	}
}

// ListVersions implements core.VersionLister.
func (p *Provider) ListVersions(ctx context.Context, rt *core.Runtime) ([]domain.VersionOption, error) {
	if rt == nil {
		return nil, fmt.Errorf("缺少运行时")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	switch p.spec.id {
	case domain.ProviderGit:
		if isWindows(goosOf(rt)) {
			releases, err := p.fetchGitForWindowsReleases(ctx, rt)
			if err != nil {
				return nil, err
			}
			return gitForWindowsVersionOptions(releases), nil
		}
		return p.listTagVersions(ctx, rt, "git/git", "Git")
	case domain.ProviderGitHubCLI:
		return p.listTagVersions(ctx, rt, "cli/cli", "GitHub CLI")
	case domain.ProviderGitLFS:
		return p.listTagVersions(ctx, rt, "git-lfs/git-lfs", "Git LFS")
	default:
		return nil, fmt.Errorf("未知的工具提供方 %q", p.spec.id)
	}
}

type githubTag struct {
	Name   string `json:"name"`
	Commit struct {
		SHA string `json:"sha"`
	} `json:"commit"`
}

const (
	githubTagsPerPage = 100
	maxGitHubTagPages = 10
)

func (p *Provider) fetchGitHubTags(ctx context.Context, rt *core.Runtime, repo string) ([]githubTag, error) {
	reqCtx, cancel := withContextTimeout(ctx, versionFetchWindow)
	defer cancel()
	baseURL := fmt.Sprintf("%s/repos/%s/tags", p.apiBase(), repo)
	all := make([]githubTag, 0, githubTagsPerPage)
	seen := map[string]bool{}
	for page := 1; page <= maxGitHubTagPages; page++ {
		apiURL := fmt.Sprintf("%s?per_page=%d&page=%d", baseURL, githubTagsPerPage, page)
		data, err := fetch.GetBytes(reqCtx, rt.HTTP, apiURL, maxVersionBytes)
		if err != nil {
			return nil, fmt.Errorf("获取 %s 标签列表失败: %w", repo, err)
		}
		var tags []githubTag
		if err := json.Unmarshal(data, &tags); err != nil {
			return nil, fmt.Errorf("解析 %s 标签列表失败: %w", repo, err)
		}
		added := 0
		for _, tag := range tags {
			key := tag.Name + "\x00" + tag.Commit.SHA
			if seen[key] {
				continue
			}
			seen[key] = true
			all = append(all, tag)
			added++
		}
		if len(tags) < githubTagsPerPage || added == 0 {
			break
		}
	}
	return all, nil
}

func (p *Provider) listTagVersions(ctx context.Context, rt *core.Runtime, repo, label string) ([]domain.VersionOption, error) {
	tags, err := p.fetchGitHubTags(ctx, rt, repo)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	options := make([]domain.VersionOption, 0, len(tags))
	for _, tag := range tags {
		name := strings.TrimSpace(tag.Name)
		if len(name) >= 2 && (name[0] == 'v' || name[0] == 'V') && name[1] >= '0' && name[1] <= '9' {
			name = name[1:]
		}
		if name == "" || name[0] < '0' || name[0] > '9' {
			continue
		}
		if validateVersion(name) != nil || seen[name] {
			continue
		}
		seen[name] = true
		pre := isPrereleaseVersion(name)
		opt := domain.VersionOption{Version: name, Prerelease: pre}
		if pre {
			opt.Label = "候选 / 预发布"
		}
		options = append(options, opt)
	}
	if len(options) == 0 {
		return nil, fmt.Errorf("未获取到 %s 的可用版本", label)
	}
	sortVersionsDesc(options)
	markLatest(options, "")
	return options, nil
}

type githubRelease struct {
	TagName     string `json:"tag_name"`
	Body        string `json:"body"`
	Draft       bool   `json:"draft"`
	Prerelease  bool   `json:"prerelease"`
	PublishedAt string `json:"published_at"`
}

type gitForWindowsRelease struct {
	Tag         string
	Version     string
	Body        string
	PublishedAt string
}

func (p *Provider) fetchGitForWindowsReleases(ctx context.Context, rt *core.Runtime) ([]gitForWindowsRelease, error) {
	tags, err := p.fetchGitHubTags(ctx, rt, "git-for-windows/git")
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	out := make([]gitForWindowsRelease, 0, len(tags))
	for _, tag := range tags {
		name := strings.TrimSpace(tag.Name)
		m := gitForWindowsTagRe.FindStringSubmatch(name)
		if len(m) != 3 {
			continue
		}
		build, err := strconv.Atoi(m[2])
		if err != nil || build < 1 {
			continue
		}
		version := gitForWindowsVersion(m[1], build)
		if seen[version] {
			continue
		}
		seen[version] = true
		out = append(out, gitForWindowsRelease{
			Tag:     name,
			Version: version,
		})
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("未获取到 Git for Windows 的可用版本")
	}
	sort.SliceStable(out, func(i, j int) bool {
		if c := compareVersions(out[i].Version, out[j].Version); c != 0 {
			return c > 0
		}
		return out[i].Tag > out[j].Tag
	})
	return out, nil
}

// fetchGitForWindowsRelease loads the release notes for a specific Git for
// Windows tag. The notes carry the SHA-256 checksums for MinGit archives and
// are only requested once a target version has been resolved.
func (p *Provider) fetchGitForWindowsRelease(ctx context.Context, rt *core.Runtime, tag string) (gitForWindowsRelease, error) {
	tag = strings.TrimSpace(tag)
	if tag == "" {
		return gitForWindowsRelease{}, fmt.Errorf("缺少 Git for Windows 发布标签")
	}
	reqCtx, cancel := withContextTimeout(ctx, versionFetchWindow)
	defer cancel()
	apiURL := fmt.Sprintf("%s/repos/git-for-windows/git/releases/tags/%s", p.apiBase(), url.PathEscape(tag))
	data, err := fetch.GetBytes(reqCtx, rt.HTTP, apiURL, maxVersionBytes)
	if err != nil {
		return gitForWindowsRelease{}, fmt.Errorf("获取 Git for Windows %s 发布信息失败: %w", tag, err)
	}
	var rel githubRelease
	if err := json.Unmarshal(data, &rel); err != nil {
		return gitForWindowsRelease{}, fmt.Errorf("解析 Git for Windows %s 发布信息失败: %w", tag, err)
	}
	resolvedTag := strings.TrimSpace(rel.TagName)
	if resolvedTag == "" {
		resolvedTag = tag
	}
	m := gitForWindowsTagRe.FindStringSubmatch(resolvedTag)
	if len(m) != 3 {
		return gitForWindowsRelease{}, fmt.Errorf("Git for Windows 发布标签 %q 无效", resolvedTag)
	}
	build, err := strconv.Atoi(m[2])
	if err != nil || build < 1 {
		return gitForWindowsRelease{}, fmt.Errorf("Git for Windows 发布标签 %q 无效", resolvedTag)
	}
	published := ""
	if t, err := time.Parse(time.RFC3339, strings.TrimSpace(rel.PublishedAt)); err == nil {
		published = t.Format("2006-01-02")
	}
	return gitForWindowsRelease{
		Tag:         resolvedTag,
		Version:     gitForWindowsVersion(m[1], build),
		Body:        rel.Body,
		PublishedAt: published,
	}, nil
}

func gitForWindowsVersionOptions(releases []gitForWindowsRelease) []domain.VersionOption {
	options := make([]domain.VersionOption, 0, len(releases))
	for _, rel := range releases {
		options = append(options, domain.VersionOption{
			Version:     rel.Version,
			ReleaseDate: rel.PublishedAt,
		})
	}
	markLatest(options, "")
	return options
}

func resolveVersionOption(options []domain.VersionOption, requested string) (domain.VersionOption, error) {
	if len(options) == 0 {
		return domain.VersionOption{}, fmt.Errorf("没有可用的版本")
	}
	wanted := normalizeRequestedVersion(requested)
	if wanted == "" || strings.EqualFold(wanted, "latest") {
		for _, opt := range options {
			if opt.Latest {
				return opt, nil
			}
		}
		return options[0], nil
	}
	for _, opt := range options {
		if opt.Version == wanted || strings.EqualFold(opt.Version, wanted) {
			return opt, nil
		}
	}
	return domain.VersionOption{}, fmt.Errorf("不支持的版本 %q；请从可用版本列表中选择", requested)
}

func resolveGitForWindowsRelease(releases []gitForWindowsRelease, requested string) (gitForWindowsRelease, error) {
	if len(releases) == 0 {
		return gitForWindowsRelease{}, fmt.Errorf("没有可用的 Git for Windows 版本")
	}
	wanted := normalizeRequestedVersion(requested)
	if wanted == "" || strings.EqualFold(wanted, "latest") {
		return releases[0], nil
	}
	for _, rel := range releases {
		if rel.Version == wanted || strings.EqualFold(rel.Version, wanted) {
			return rel, nil
		}
		if tag := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(rel.Tag)), "v"); tag == strings.ToLower(wanted) {
			return rel, nil
		}
	}
	return gitForWindowsRelease{}, fmt.Errorf("不支持的 Git 版本 %q；请从可用版本列表中选择", requested)
}

// parseChecksumForFile parses "<sha256>  <filename>" or "<sha256> *<filename>"
// lines (including clearsigned checksum files such as sha256sums.asc).
func parseChecksumForFile(content, filename string) (string, bool) {
	for _, raw := range strings.Split(content, "\n") {
		line := strings.TrimSpace(strings.TrimPrefix(raw, "\ufeff"))
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		sum := strings.ToLower(fields[0])
		if len(sum) != 64 || !isHexString(sum) {
			continue
		}
		name := strings.TrimSpace(strings.TrimPrefix(fields[1], "*"))
		if name == filename {
			return sum, true
		}
	}
	return "", false
}

// parseGitForWindowsChecksum extracts the SHA-256 for filename from a Git for
// Windows release body, which lists release assets and hashes in a table such
// as "MinGit-2.56.1.2-64-bit.zip | e9a9...".
func parseGitForWindowsChecksum(body, filename string) (string, bool) {
	for _, line := range strings.Split(body, "\n") {
		if !lineContainsNameToken(line, filename) {
			continue
		}
		if m := checksumHex64Re.FindString(line); m != "" {
			return strings.ToLower(m), true
		}
	}
	return "", false
}

func lineContainsNameToken(line, token string) bool {
	if token == "" || len(token) > len(line) {
		return false
	}
	for start := 0; start+len(token) <= len(line); {
		idx := strings.Index(line[start:], token)
		if idx < 0 {
			return false
		}
		i := start + idx
		after := i + len(token)
		beforeOK := i == 0 || !isNameTokenByte(line[i-1])
		afterOK := after == len(line) || !isNameTokenByte(line[after])
		if beforeOK && afterOK {
			return true
		}
		start = i + 1
	}
	return false
}

func isNameTokenByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') ||
		b == '.' || b == '_' || b == '-' || b == '+'
}

func (p *Provider) fetchChecksumForFile(ctx context.Context, rt *core.Runtime, url, filename string) (string, error) {
	reqCtx, cancel := withContextTimeout(ctx, checksumTimeout)
	defer cancel()
	data, err := fetch.GetBytes(reqCtx, rt.HTTP, url, maxChecksumBytes)
	if err != nil {
		return "", fmt.Errorf("获取校验文件失败: %w", err)
	}
	sum, ok := parseChecksumForFile(string(data), filename)
	if !ok || len(sum) != 64 || !isHexString(sum) {
		return "", fmt.Errorf("校验文件中未找到 %s 的 SHA-256", filename)
	}
	return sum, nil
}
