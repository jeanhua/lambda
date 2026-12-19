package dotnet

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
	"github.com/jeanhua/lambda/internal/fetch"
)

const (
	// ReleaseIndexURL is the official .NET release index metadata endpoint.
	ReleaseIndexURL = "https://dotnetcli.blob.core.windows.net/dotnet/release-metadata/releases-index.json"

	maxMetadataBytes = 8 << 20
)

// ErrAlreadyLatest is returned by PlanUpgrade when the installation already
// runs the newest stable .NET SDK.
var ErrAlreadyLatest = errors.New("已是最新版本")

type releaseIndex struct {
	Releases []channelEntry `json:"releases-index"`
}

type channelEntry struct {
	ChannelVersion    string `json:"channel-version"`
	LatestRelease     string `json:"latest-release"`
	LatestReleaseDate string `json:"latest-release-date"`
	LatestSDK         string `json:"latest-sdk"`
	ReleaseType       string `json:"release-type"`
	SupportPhase      string `json:"support-phase"`
	ReleasesJSON      string `json:"releases.json"`
}

type channelReleases struct {
	ChannelVersion string           `json:"channel-version"`
	LatestSDK      string           `json:"latest-sdk"`
	Releases       []channelRelease `json:"releases"`
}

type channelRelease struct {
	ReleaseVersion string     `json:"release-version"`
	ReleaseDate    string     `json:"release-date"`
	SDK            []sdkEntry `json:"sdk"`
}

// UnmarshalJSON accepts both release metadata shapes published by Microsoft:
// older files store the SDKs in a "sdk" array, while current files store the
// primary SDK as a "sdk" object plus all SDKs in a "sdks" array. Entries are
// merged and deduplicated by normalized version.
func (r *channelRelease) UnmarshalJSON(data []byte) error {
	var raw struct {
		ReleaseVersion string          `json:"release-version"`
		ReleaseDate    string          `json:"release-date"`
		SDK            json.RawMessage `json:"sdk"`
		SDKs           json.RawMessage `json:"sdks"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	r.ReleaseVersion = raw.ReleaseVersion
	r.ReleaseDate = raw.ReleaseDate

	entries := make([]sdkEntry, 0, 2)
	seen := map[string]bool{}
	add := func(list []sdkEntry) {
		for _, item := range list {
			key := strings.ToLower(NormalizeVersion(item.Version))
			if key != "" {
				if seen[key] {
					continue
				}
				seen[key] = true
			}
			entries = append(entries, item)
		}
	}
	sdks, err := decodeSDKEntries(raw.SDKs)
	if err != nil {
		return fmt.Errorf("解析 .NET 发行信息的 sdks 字段失败: %w", err)
	}
	add(sdks)
	sdk, err := decodeSDKEntries(raw.SDK)
	if err != nil {
		return fmt.Errorf("解析 .NET 发行信息的 sdk 字段失败: %w", err)
	}
	add(sdk)
	r.SDK = entries
	return nil
}

// decodeSDKEntries decodes a field that may hold a single SDK object, an
// array of SDK objects, or null/absent.
func decodeSDKEntries(raw json.RawMessage) ([]sdkEntry, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, nil
	}
	switch trimmed[0] {
	case '[':
		var list []sdkEntry
		if err := json.Unmarshal(trimmed, &list); err != nil {
			return nil, err
		}
		return list, nil
	case '{':
		var single sdkEntry
		if err := json.Unmarshal(trimmed, &single); err != nil {
			return nil, err
		}
		if strings.TrimSpace(single.Version) == "" && len(single.Files) == 0 {
			return nil, nil
		}
		return []sdkEntry{single}, nil
	default:
		return nil, fmt.Errorf("不支持的 SDK 字段格式")
	}
}

type sdkEntry struct {
	Version        string    `json:"version"`
	ReleaseVersion string    `json:"release-version"`
	Date           string    `json:"date"`
	Files          []sdkFile `json:"files"`
}

type sdkFile struct {
	Name string `json:"name"`
	RID  string `json:"rid"`
	URL  string `json:"url"`
	Hash string `json:"hash"`
}

// resolvedRelease is one installable .NET SDK artifact.
type resolvedRelease struct {
	Version    string
	RawVersion string
	FileName   string
	URL        string
	SHA512     string
	Size       int64
	Prerelease bool
	Channel    string
}

func (p *Provider) indexEndpoint() string {
	if p != nil && strings.TrimSpace(p.ReleasesIndexURL) != "" {
		return strings.TrimSpace(p.ReleasesIndexURL)
	}
	return ReleaseIndexURL
}

func (p *Provider) fetchIndex(ctx context.Context, rt *core.Runtime) ([]channelEntry, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if rt == nil {
		return nil, errNoRuntime
	}
	var idx releaseIndex
	if err := fetch.GetJSON(ctx, rt.HTTP, p.indexEndpoint(), maxMetadataBytes, &idx); err != nil {
		return nil, fmt.Errorf("获取 .NET 版本信息失败: %w", err)
	}
	return idx.Releases, nil
}

func (p *Provider) fetchChannelReleases(ctx context.Context, rt *core.Runtime, entry channelEntry) (channelReleases, error) {
	url := strings.TrimSpace(entry.ReleasesJSON)
	if url == "" {
		return channelReleases{}, fmt.Errorf(".NET 渠道 %s 缺少 releases.json 地址", entry.ChannelVersion)
	}
	var cr channelReleases
	if err := fetch.GetJSON(ctx, rt.HTTP, url, maxMetadataBytes, &cr); err != nil {
		return channelReleases{}, fmt.Errorf("获取 .NET 渠道 %s 版本信息失败: %w", entry.ChannelVersion, err)
	}
	return cr, nil
}

// NormalizeVersion strips common prefixes such as ".NET SDK", "dotnet" or
// "v" from a .NET version string.
func NormalizeVersion(raw string) string {
	v := strings.TrimSpace(raw)
	v = strings.Trim(v, `"'`)
	for {
		low := strings.ToLower(v)
		matched := false
		for _, prefix := range []string{
			".net sdk ", ".net sdk", ".net ", ".net",
			"dotnet-sdk-", "dotnet-sdk", "dotnet",
			"sdk-", "sdk ",
		} {
			if !strings.HasPrefix(low, prefix) {
				continue
			}
			rest := strings.TrimSpace(v[len(prefix):])
			rest = strings.TrimPrefix(rest, "-")
			rest = strings.TrimSpace(rest)
			if rest != "" && rest[0] >= '0' && rest[0] <= '9' {
				v = rest
				matched = true
				break
			}
		}
		if !matched {
			break
		}
	}
	if len(v) > 1 && (v[0] == 'v' || v[0] == 'V') && v[1] >= '0' && v[1] <= '9' {
		v = v[1:]
	}
	return strings.TrimSpace(v)
}

// ValidateVersion checks that a .NET version only contains safe filename
// characters.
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

var prereleaseVersionRe = regexp.MustCompile(`(?i)(preview|rc|alpha|beta|dev|nightly)[0-9.]*`)

func isPrereleaseVersion(version string) bool {
	return prereleaseVersionRe.MatchString(strings.ToLower(version))
}

func channelIsPrerelease(entry channelEntry, sdk string) bool {
	phase := strings.ToLower(strings.TrimSpace(entry.SupportPhase))
	relType := strings.ToLower(strings.TrimSpace(entry.ReleaseType))
	if strings.Contains(phase, "preview") || strings.Contains(phase, "go-live") || strings.Contains(phase, "prerelease") {
		return true
	}
	if strings.Contains(relType, "preview") || strings.Contains(relType, "prerelease") {
		return true
	}
	return isPrereleaseVersion(sdk)
}

func parseMetadataDate(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if len(raw) >= 10 {
		if t, err := time.Parse("2006-01-02", raw[:10]); err == nil {
			return t.Format("2006-01-02")
		}
	}
	if t, err := time.Parse(time.RFC3339, raw); err == nil {
		return t.Format("2006-01-02")
	}
	return ""
}

func splitVersion(v string) (main []int64, suffix string) {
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
	suffix = strings.TrimSpace(v[len(mainStr):])
	if mainStr == "" {
		return nil, v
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

// CompareVersions compares two .NET version strings numerically; a stable
// release is newer than a pre-release with the same numeric version.
func CompareVersions(a, b string) int {
	am, as := splitVersion(a)
	bm, bs := splitVersion(b)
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
	if as == "" {
		return 1
	}
	if bs == "" {
		return -1
	}
	if ar, br := suffixRank(as), suffixRank(bs); ar != br {
		if ar < br {
			return -1
		}
		return 1
	}
	return strings.Compare(as, bs)
}

func suffixRank(suffix string) int {
	low := strings.ToLower(suffix)
	switch {
	case strings.HasPrefix(low, "rc"):
		return 4
	case strings.HasPrefix(low, "preview"):
		return 3
	case strings.HasPrefix(low, "beta"):
		return 2
	case strings.HasPrefix(low, "alpha"):
		return 1
	default:
		return 0
	}
}

// ListVersions lists the latest SDK of every channel advertised by the
// official releases index.
func (p *Provider) ListVersions(ctx context.Context, rt *core.Runtime) ([]domain.VersionOption, error) {
	entries, err := p.fetchIndex(ctx, rt)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	options := make([]domain.VersionOption, 0, len(entries))
	latestMarked := false
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		sdk := strings.TrimSpace(entry.LatestSDK)
		if sdk == "" {
			continue
		}
		sdk = NormalizeVersion(sdk)
		if ValidateVersion(sdk) != nil {
			continue
		}
		key := strings.ToLower(sdk)
		if seen[key] {
			continue
		}
		seen[key] = true
		prerelease := channelIsPrerelease(entry, sdk)
		lts := strings.EqualFold(strings.TrimSpace(entry.ReleaseType), "lts") && !prerelease
		latest := !latestMarked && !prerelease
		if latest {
			latestMarked = true
		}
		label := ".NET SDK " + sdk
		if prerelease {
			label += "（预览版）"
		}
		if lts {
			label += "（LTS）"
		}
		options = append(options, domain.VersionOption{
			Version:     sdk,
			Label:       label,
			Latest:      latest,
			LTS:         lts,
			Prerelease:  prerelease,
			ReleaseDate: parseMetadataDate(entry.LatestReleaseDate),
		})
	}
	if len(options) == 0 {
		return nil, fmt.Errorf(".NET 发布索引未返回任何可用的 SDK 版本")
	}
	if !latestMarked {
		options[0].Latest = true
	}
	return options, nil
}

// hostRID maps GOOS/GOARCH to a .NET runtime identifier.
func hostRID(goos, goarch string) (string, error) {
	goos = strings.ToLower(strings.TrimSpace(goos))
	goarch = strings.ToLower(strings.TrimSpace(goarch))
	if goos == "macos" || goos == "osx" {
		goos = "darwin"
	}
	switch goos + "/" + goarch {
	case "windows/amd64":
		return "win-x64", nil
	case "windows/arm64":
		return "win-arm64", nil
	case "windows/386":
		return "win-x86", nil
	case "linux/amd64":
		return "linux-x64", nil
	case "linux/arm64":
		return "linux-arm64", nil
	case "linux/386":
		return "linux-x86", nil
	case "darwin/amd64":
		return "osx-x64", nil
	case "darwin/arm64":
		return "osx-arm64", nil
	default:
		return "", fmt.Errorf("不支持的平台：%s/%s（无法匹配 .NET 发行包）", goos, goarch)
	}
}

// NormalizeSHA512 converts a release metadata hash ("sha512-<base64>",
// "sha512-<hex>" or plain hex/base64) into lowercase hex expected by the
// downloader.
func NormalizeSHA512(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	low := strings.ToLower(s)
	for _, prefix := range []string{"sha512-", "sha512:", "sha512/"} {
		if strings.HasPrefix(low, prefix) {
			s = strings.TrimSpace(s[len(prefix):])
			low = strings.ToLower(s)
			break
		}
	}
	if len(s) == 128 && isHexString(s) {
		return strings.ToLower(s)
	}
	decoders := []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding}
	for _, dec := range decoders {
		if b, err := dec.DecodeString(s); err == nil && len(b) == 64 {
			return hex.EncodeToString(b)
		}
	}
	return ""
}

func isHexString(s string) bool {
	for _, r := range s {
		if !((r >= '0' && r <= '9') || (r >= 'a' && r <= 'f') || (r >= 'A' && r <= 'F')) {
			return false
		}
	}
	return len(s) > 0
}

func selectSDKFile(files []sdkFile, rid, goos string) (sdkFile, bool) {
	ext := ".tar.gz"
	if isWindows(goos) {
		ext = ".zip"
	}
	rid = strings.ToLower(strings.TrimSpace(rid))
	passes := []func(sdkFile) bool{
		func(f sdkFile) bool {
			return strings.EqualFold(strings.TrimSpace(f.RID), rid) && strings.HasSuffix(strings.ToLower(strings.TrimSpace(f.Name)), ext)
		},
		func(f sdkFile) bool {
			return strings.EqualFold(strings.TrimSpace(f.RID), rid)
		},
		func(f sdkFile) bool {
			return strings.HasSuffix(strings.ToLower(strings.TrimSpace(f.Name)), "-"+rid+ext)
		},
	}
	for _, ok := range passes {
		for _, f := range files {
			if strings.TrimSpace(f.URL) == "" {
				continue
			}
			if ok(f) {
				return f, true
			}
		}
	}
	return sdkFile{}, false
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

func isStableEntry(entry channelEntry) bool {
	sdk := NormalizeVersion(entry.LatestSDK)
	if sdk == "" {
		return false
	}
	return !channelIsPrerelease(entry, sdk)
}

func findSDKInChannel(channel channelReleases, target string) (sdkEntry, bool) {
	target = NormalizeVersion(target)
	for _, rel := range channel.Releases {
		for _, sdk := range rel.SDK {
			if strings.EqualFold(NormalizeVersion(sdk.Version), target) {
				return sdk, true
			}
		}
	}
	return sdkEntry{}, false
}

// resolveRelease resolves "", "latest", "stable", "lts", a channel selector
// such as "8", "8.0" or an exact SDK version to a downloadable host artifact.
func (p *Provider) resolveRelease(ctx context.Context, rt *core.Runtime, raw string) (resolvedRelease, error) {
	entries, err := p.fetchIndex(ctx, rt)
	if err != nil {
		return resolvedRelease{}, err
	}
	if len(entries) == 0 {
		return resolvedRelease{}, fmt.Errorf(".NET 发布索引为空")
	}
	rid, err := hostRID(effectiveGOOS(rt), effectiveGOARCH(rt))
	if err != nil {
		return resolvedRelease{}, err
	}
	goos := effectiveGOOS(rt)
	req := NormalizeVersion(raw)
	key := strings.ToLower(strings.TrimSpace(req))

	pickEntry := func(entry channelEntry) channelEntry { return entry }
	var chosen *channelEntry
	var targetSDK string

	selectLatest := func(wantLTS bool) bool {
		for _, entry := range entries {
			if strings.TrimSpace(entry.LatestSDK) == "" {
				continue
			}
			if !isStableEntry(entry) {
				continue
			}
			if wantLTS && !strings.EqualFold(strings.TrimSpace(entry.ReleaseType), "lts") {
				continue
			}
			e := pickEntry(entry)
			chosen = &e
			targetSDK = NormalizeVersion(entry.LatestSDK)
			return true
		}
		return false
	}

	switch key {
	case "", "latest", "stable", "current":
		if !selectLatest(false) {
			for _, entry := range entries {
				if strings.TrimSpace(entry.LatestSDK) != "" {
					e := pickEntry(entry)
					chosen = &e
					targetSDK = NormalizeVersion(entry.LatestSDK)
					break
				}
			}
		}
	case "lts":
		if !selectLatest(true) {
			if !selectLatest(false) {
				return resolvedRelease{}, fmt.Errorf("未找到可用的 .NET LTS SDK 渠道")
			}
		}
	default:
		// Exact latest-sdk match across channels first.
		for _, entry := range entries {
			if strings.EqualFold(NormalizeVersion(entry.LatestSDK), req) {
				e := pickEntry(entry)
				chosen = &e
				targetSDK = NormalizeVersion(entry.LatestSDK)
				break
			}
		}
		// Channel selector: "8", "8.0", "9.0." etc.
		if chosen == nil {
			for _, entry := range entries {
				cv := strings.TrimSpace(entry.ChannelVersion)
				if cv == "" {
					continue
				}
				match := cv == req || strings.HasPrefix(cv, key+".") || strings.HasPrefix(cv+".", key)
				if !match {
					continue
				}
				if strings.TrimSpace(entry.LatestSDK) == "" {
					continue
				}
				e := pickEntry(entry)
				chosen = &e
				targetSDK = NormalizeVersion(entry.LatestSDK)
				break
			}
		}
	}

	if chosen != nil {
		channel, err := p.fetchChannelReleases(ctx, rt, *chosen)
		if err != nil {
			return resolvedRelease{}, err
		}
		cv := strings.ToLower(strings.TrimSpace(chosen.ChannelVersion))
		special := key == "" || key == "latest" || key == "stable" || key == "current" || key == "lts"
		selector := special || strings.EqualFold(cv, key) || strings.HasPrefix(cv, key+".")
		var sdk sdkEntry
		var ok bool
		if !selector {
			// An exact or newer SDK version within the matched channel.
			sdk, ok = findSDKInChannel(channel, req)
		} else {
			sdk, ok = findSDKInChannel(channel, targetSDK)
		}
		if !ok {
			return resolvedRelease{}, fmt.Errorf(".NET 渠道 %s 中未找到 SDK %q", chosen.ChannelVersion, req)
		}
		return buildResolvedRelease(*chosen, channel, sdk, rid, goos)
	}

	// Exact SDK version: search every channel's releases metadata.
	if req == "" {
		return resolvedRelease{}, fmt.Errorf("未找到可安装的 .NET SDK")
	}
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return resolvedRelease{}, err
		}
		if strings.TrimSpace(entry.ReleasesJSON) == "" {
			continue
		}
		channel, err := p.fetchChannelReleases(ctx, rt, entry)
		if err != nil {
			continue
		}
		if sdk, ok := findSDKInChannel(channel, req); ok {
			return buildResolvedRelease(entry, channel, sdk, rid, goos)
		}
	}
	return resolvedRelease{}, fmt.Errorf("未找到可安装的 .NET SDK 版本 %q", raw)
}

func buildResolvedRelease(entry channelEntry, channel channelReleases, sdk sdkEntry, rid, goos string) (resolvedRelease, error) {
	version := NormalizeVersion(sdk.Version)
	if version == "" {
		return resolvedRelease{}, fmt.Errorf(".NET SDK 条目缺少版本号")
	}
	if err := ValidateVersion(version); err != nil {
		return resolvedRelease{}, fmt.Errorf("无效的 .NET SDK 版本号 %q: %w", sdk.Version, err)
	}
	file, ok := selectSDKFile(sdk.Files, rid, goos)
	if !ok {
		return resolvedRelease{}, fmt.Errorf("未找到 .NET SDK %s 适用于 %s 的下载文件", version, rid)
	}
	name := strings.TrimSpace(file.Name)
	if name == "" {
		name = "dotnet-sdk-" + version + "-" + rid
		if isWindows(goos) {
			name += ".zip"
		} else {
			name += ".tar.gz"
		}
	}
	if !safeArchiveFilename(name) {
		return resolvedRelease{}, fmt.Errorf(".NET 下载文件名无效: %q", file.Name)
	}
	hashRaw := strings.TrimSpace(file.Hash)
	sha512 := NormalizeSHA512(hashRaw)
	if hashRaw != "" && sha512 == "" {
		return resolvedRelease{}, fmt.Errorf(".NET SDK %s 的 SHA-512 校验值格式无效", version)
	}
	return resolvedRelease{
		Version:    version,
		RawVersion: version,
		FileName:   name,
		URL:        strings.TrimSpace(file.URL),
		SHA512:     sha512,
		Prerelease: channelIsPrerelease(entry, version),
		Channel:    strings.TrimSpace(channel.ChannelVersion),
	}, nil
}
