package buildtools

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
	"github.com/jeanhua/lambda/internal/fetch"
)

const (
	maxMavenMetadataBytes  = 4 << 20
	maxGradleVersionsBytes = 8 << 20
	maxGitHubTagsBytes     = 4 << 20
)

var (
	mavenOutputRe   = regexp.MustCompile(`(?i)Apache Maven\s+([0-9][^\s]*)`)
	gradleOutputRe  = regexp.MustCompile(`(?m)^Gradle\s+([0-9][^\s]*)`)
	cmakeOutputRe   = regexp.MustCompile(`(?i)cmake version\s+([0-9][^\s]*)`)
	vcpkgOutputRe   = regexp.MustCompile(`(?i)vcpkg package management program version\s+([0-9][^\s]*)`)
	vcpkgFallbackRe = regexp.MustCompile(`(?i)\bversion\s+([0-9][^\s]*)`)

	prereleaseRe         = regexp.MustCompile(`(?i)(?:^|[._-])(alpha|beta|rc|milestone|snapshot|preview|m[0-9]+)(?:[._-]?[0-9]+)?(?:$|[._-])`)
	vcpkgTagRe           = regexp.MustCompile(`^[0-9]{4}\.[0-9]{2}\.[0-9]{2}$`)
	vcpkgDashedVersionRe = regexp.MustCompile(`^([0-9]{4})-([0-9]{2})-([0-9]{2})(?:-[0-9A-Za-z]+)?$`)
	hexStringRe          = regexp.MustCompile(`^[0-9a-fA-F]+$`)
)

func (p *Provider) primaryBase() string {
	base := strings.TrimSpace(p.BaseURL)
	if base != "" {
		return strings.TrimRight(base, "/")
	}
	switch p.spec.id {
	case domain.ProviderMaven:
		return defaultMavenMetadataURL
	case domain.ProviderGradle:
		return defaultGradleBaseURL
	case domain.ProviderCMake, domain.ProviderVcpkg:
		return defaultGitHubAPIBaseURL
	default:
		return ""
	}
}

func (p *Provider) mavenDistBase() string {
	if base := strings.TrimSpace(p.DistBaseURL); base != "" {
		return strings.TrimRight(base, "/")
	}
	return defaultMavenDistBaseURL
}

func (p *Provider) mavenArchiveBase() string {
	if base := strings.TrimSpace(p.ArchiveBaseURL); base != "" {
		return strings.TrimRight(base, "/")
	}
	return defaultMavenArchiveURL
}

func (p *Provider) cmakeDownloadBase() string {
	if base := strings.TrimSpace(p.DownloadBaseURL); base != "" {
		return strings.TrimRight(base, "/")
	}
	return defaultCMakeDownloadBase
}

func (p *Provider) vcpkgGitURL() string {
	if v := strings.TrimSpace(p.GitURL); v != "" {
		return v
	}
	return defaultVcpkgGitURL
}

// lineMatching returns the first trimmed non-empty line matched by re.
func lineMatching(output string, re *regexp.Regexp) string {
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimSpace(line)
		if line != "" && re.MatchString(line) {
			return line
		}
	}
	return ""
}

// parseToolVersionOutput extracts a version from a provider's version command.
func parseToolVersionOutput(id, output string) (version, raw string, ok bool) {
	raw = firstNonEmptyLine(output)
	var re *regexp.Regexp
	switch id {
	case domain.ProviderMaven:
		re = mavenOutputRe
	case domain.ProviderGradle:
		re = gradleOutputRe
	case domain.ProviderCMake:
		re = cmakeOutputRe
	case domain.ProviderVcpkg:
		if m := vcpkgOutputRe.FindStringSubmatch(output); len(m) == 2 {
			if v := strings.TrimSpace(m[1]); v != "" {
				if line := lineMatching(output, vcpkgOutputRe); line != "" {
					raw = line
				}
				return v, raw, true
			}
		}
		re = vcpkgFallbackRe
	default:
		return "", raw, false
	}
	if m := re.FindStringSubmatch(output); len(m) == 2 {
		if v := strings.TrimSpace(m[1]); v != "" {
			if line := lineMatching(output, re); line != "" {
				raw = line
			}
			return v, raw, true
		}
	}
	return "", raw, false
}

func isPrereleaseVersion(v string) bool {
	return prereleaseRe.MatchString(v)
}

func isHexString(s string) bool {
	return s != "" && hexStringRe.MatchString(s)
}

// versionTokens splits a version into alternating numeric and alphabetic
// tokens, ignoring separators. It is sufficient for ordering the upstream
// version lists exposed by these providers.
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
				// b is longer: numeric suffix makes it newer, text suffix older.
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
	case domain.ProviderMaven:
		return p.listMavenVersions(ctx, rt)
	case domain.ProviderGradle:
		return p.listGradleVersions(ctx, rt)
	case domain.ProviderCMake:
		return p.listCMakeVersions(ctx, rt)
	case domain.ProviderVcpkg:
		tags, err := p.fetchVcpkgTags(ctx, rt)
		if err != nil {
			return nil, err
		}
		return vcpkgVersionOptions(tags), nil
	default:
		return nil, fmt.Errorf("未知的工具提供方 %q", p.spec.id)
	}
}

type mavenMetadataDocument struct {
	Versions []string `xml:"versioning>versions>version"`
}

func (p *Provider) listMavenVersions(ctx context.Context, rt *core.Runtime) ([]domain.VersionOption, error) {
	reqCtx, cancel := context.WithTimeout(ctx, versionFetchWindow)
	defer cancel()
	data, err := fetch.GetBytes(reqCtx, rt.HTTP, p.primaryBase(), maxMavenMetadataBytes)
	if err != nil {
		return nil, fmt.Errorf("获取 Apache Maven 版本列表失败: %w", err)
	}
	var doc mavenMetadataDocument
	if err := xml.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("解析 Apache Maven 版本列表失败: %w", err)
	}
	seen := map[string]bool{}
	options := make([]domain.VersionOption, 0, len(doc.Versions))
	for _, raw := range doc.Versions {
		v := strings.TrimSpace(raw)
		if v == "" || seen[v] || validateVersion(v) != nil {
			continue
		}
		seen[v] = true
		pre := isPrereleaseVersion(v)
		opt := domain.VersionOption{Version: v, Prerelease: pre}
		if pre {
			opt.Label = "预发布"
		}
		options = append(options, opt)
	}
	sortVersionsDesc(options)
	markLatest(options, "")
	return options, nil
}

type gradleVersionEntry struct {
	Version        string `json:"version"`
	BuildTime      string `json:"buildTime"`
	Current        bool   `json:"current"`
	Snapshot       bool   `json:"snapshot"`
	Nightly        bool   `json:"nightly"`
	ReleaseNightly bool   `json:"releaseNightly"`
	ActiveRc       bool   `json:"activeRc"`
	RcFor          string `json:"rcFor"`
	MilestoneFor   string `json:"milestoneFor"`
	Broken         bool   `json:"broken"`
	Released       bool   `json:"released"`
	Final          bool   `json:"final"`
}

func gradleReleaseDate(buildTime string) string {
	buildTime = strings.TrimSpace(buildTime)
	if len(buildTime) < 8 {
		return ""
	}
	datePart := buildTime[:8]
	for i := 0; i < len(datePart); i++ {
		if datePart[i] < '0' || datePart[i] > '9' {
			return ""
		}
	}
	t, err := time.Parse("20060102", datePart)
	if err != nil {
		return ""
	}
	return t.Format("2006-01-02")
}

func (p *Provider) listGradleVersions(ctx context.Context, rt *core.Runtime) ([]domain.VersionOption, error) {
	apiURL := p.primaryBase() + "/versions/all"
	reqCtx, cancel := context.WithTimeout(ctx, versionFetchWindow)
	defer cancel()
	data, err := fetch.GetBytes(reqCtx, rt.HTTP, apiURL, maxGradleVersionsBytes)
	if err != nil {
		return nil, fmt.Errorf("获取 Gradle 版本列表失败: %w", err)
	}
	var entries []gradleVersionEntry
	if err := json.Unmarshal(data, &entries); err != nil {
		return nil, fmt.Errorf("解析 Gradle 版本列表失败: %w", err)
	}
	byVersion := map[string]domain.VersionOption{}
	current := ""
	for _, entry := range entries {
		v := strings.TrimSpace(entry.Version)
		if v == "" || entry.Snapshot || entry.Nightly || entry.ReleaseNightly || entry.Broken {
			continue
		}
		if validateVersion(v) != nil {
			continue
		}
		stable := !strings.Contains(v, "-") && entry.RcFor == "" && entry.MilestoneFor == "" && !entry.ActiveRc
		if !stable && !(entry.ActiveRc && entry.Released) {
			continue
		}
		opt := domain.VersionOption{
			Version:     v,
			Prerelease:  !stable,
			ReleaseDate: gradleReleaseDate(entry.BuildTime),
		}
		if !stable {
			opt.Label = "候选 / 预发布"
		}
		if entry.Current && stable {
			current = v
		}
		if existing, ok := byVersion[v]; ok {
			if existing.ReleaseDate == "" && opt.ReleaseDate != "" {
				byVersion[v] = opt
			}
			continue
		}
		byVersion[v] = opt
	}
	options := make([]domain.VersionOption, 0, len(byVersion))
	for _, opt := range byVersion {
		options = append(options, opt)
	}
	sortVersionsDesc(options)
	markLatest(options, current)
	return options, nil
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
	reqCtx, cancel := context.WithTimeout(ctx, versionFetchWindow)
	defer cancel()
	baseURL := fmt.Sprintf("%s/repos/%s/tags", p.primaryBase(), repo)
	all := make([]githubTag, 0, githubTagsPerPage)
	seen := map[string]bool{}
	for page := 1; page <= maxGitHubTagPages; page++ {
		apiURL := fmt.Sprintf("%s?per_page=%d&page=%d", baseURL, githubTagsPerPage, page)
		data, err := fetch.GetBytes(reqCtx, rt.HTTP, apiURL, maxGitHubTagsBytes)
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

func (p *Provider) listCMakeVersions(ctx context.Context, rt *core.Runtime) ([]domain.VersionOption, error) {
	tags, err := p.fetchGitHubTags(ctx, rt, "Kitware/CMake")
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
		if name == "" || seen[name] || validateVersion(name) != nil {
			continue
		}
		// CMake tags can include distro-style suffixes; keep only versions
		// beginning with a digit so random branches are ignored.
		if name[0] < '0' || name[0] > '9' {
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
	sortVersionsDesc(options)
	markLatest(options, "")
	return options, nil
}

type vcpkgTag struct {
	Name   string
	Commit string
}

func (p *Provider) fetchVcpkgTags(ctx context.Context, rt *core.Runtime) ([]vcpkgTag, error) {
	tags, err := p.fetchGitHubTags(ctx, rt, "microsoft/vcpkg")
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	out := make([]vcpkgTag, 0, len(tags))
	for _, tag := range tags {
		name := strings.TrimSpace(tag.Name)
		if !vcpkgTagRe.MatchString(name) || seen[name] {
			continue
		}
		sha := strings.ToLower(strings.TrimSpace(tag.Commit.SHA))
		if sha == "" || !isHexString(sha) {
			continue
		}
		seen[name] = true
		out = append(out, vcpkgTag{Name: name, Commit: sha})
	}
	sort.SliceStable(out, func(i, j int) bool {
		return compareVersions(out[i].Name, out[j].Name) > 0
	})
	return out, nil
}

func vcpkgVersionOptions(tags []vcpkgTag) []domain.VersionOption {
	options := make([]domain.VersionOption, 0, len(tags))
	for i, tag := range tags {
		opt := domain.VersionOption{Version: tag.Name, Latest: i == 0}
		if len(tag.Name) == 10 {
			opt.ReleaseDate = strings.ReplaceAll(tag.Name, ".", "-")
		}
		options = append(options, opt)
	}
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

func resolveVcpkgTag(tags []vcpkgTag, requested string) (vcpkgTag, error) {
	if len(tags) == 0 {
		return vcpkgTag{}, fmt.Errorf("没有可用的 vcpkg 版本")
	}
	wanted := normalizeRequestedVersion(requested)
	if wanted == "" || strings.EqualFold(wanted, "latest") {
		return tags[0], nil
	}
	for _, tag := range tags {
		if tag.Name == wanted {
			return tag, nil
		}
	}
	return vcpkgTag{}, fmt.Errorf("不支持的 vcpkg 版本 %q；请从可用版本列表中选择", requested)
}
