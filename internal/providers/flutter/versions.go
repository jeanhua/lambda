package flutter

import (
	"context"
	"errors"
	"fmt"
	"path"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
	"github.com/jeanhua/lambda/internal/fetch"
)

const maxReleasesBytes = 16 << 20

// ErrAlreadyLatest is returned by PlanUpgrade when the installation already
// runs the newest stable Flutter release.
var ErrAlreadyLatest = errors.New("已是最新版本")

type flutterReleasesDoc struct {
	BaseURL        string            `json:"base_url"`
	CurrentRelease map[string]string `json:"current_release"`
	Releases       []flutterRelease  `json:"releases"`
}

type flutterRelease struct {
	Hash           string `json:"hash"`
	Channel        string `json:"channel"`
	Version        string `json:"version"`
	ReleaseDate    string `json:"release_date"`
	Archive        string `json:"archive"`
	SHA256         string `json:"sha256"`
	DartSDKVersion string `json:"dart_sdk_version"`
	DartSDKArch    string `json:"dart_sdk_arch"`
}

// releaseAsset is one installable Flutter archive for the current platform.
type releaseAsset struct {
	Version     string
	RawVersion  string
	Filename    string
	URL         string
	SHA256      string
	DartVersion string
	Prerelease  bool
	ReleaseDate string
	Channel     string
}

func (p *Provider) releasesBase() string {
	if p != nil && strings.TrimSpace(p.ReleasesBaseURL) != "" {
		return strings.TrimRight(strings.TrimSpace(p.ReleasesBaseURL), "/")
	}
	return DefaultReleasesBase
}

func releasesPlatformName(goos string) (string, error) {
	switch normalizeGOOS(goos) {
	case "windows":
		return "windows", nil
	case "linux":
		return "linux", nil
	case "darwin":
		return "macos", nil
	default:
		return "", fmt.Errorf("不支持的操作系统: %s", goos)
	}
}

func (p *Provider) releasesEndpoint(goos string) (string, error) {
	platform, err := releasesPlatformName(goos)
	if err != nil {
		return "", err
	}
	return p.releasesBase() + "/releases_" + platform + ".json", nil
}

// NormalizeVersion strips common prefixes and whitespace from a Flutter
// version string (for example "Flutter 3.32.0" -> "3.32.0").
func NormalizeVersion(raw string) string {
	v := strings.TrimSpace(raw)
	v = strings.Trim(v, `"'`)
	for {
		low := strings.ToLower(v)
		changed := false
		for _, prefix := range []string{"flutter ", "flutter-", "flutter_"} {
			if strings.HasPrefix(low, prefix) {
				rest := strings.TrimSpace(v[len(prefix):])
				if rest != "" && rest[0] >= '0' && rest[0] <= '9' {
					v = rest
					changed = true
				}
				break
			}
		}
		if !changed {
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

func isHexSHA256(s string) bool {
	if len(s) != 64 {
		return false
	}
	for _, r := range s {
		switch {
		case r >= '0' && r <= '9':
		case r >= 'a' && r <= 'f':
		case r >= 'A' && r <= 'F':
		default:
			return false
		}
	}
	return true
}

func parseSHA256(raw string) string {
	s := strings.TrimSpace(raw)
	for _, prefix := range []string{"sha256:", "sha256-", "sha256/"} {
		if len(s) > len(prefix) && strings.EqualFold(s[:len(prefix)], prefix) {
			s = strings.TrimSpace(s[len(prefix):])
			break
		}
	}
	s = strings.ToLower(s)
	if !isHexSHA256(s) {
		return ""
	}
	return s
}

// CompareVersions orders Flutter version strings; a final release is newer
// than a pre-release of the same numeric version.
func CompareVersions(a, b string) int {
	an, ap := flutterVersionParts(a)
	bn, bp := flutterVersionParts(b)
	n := len(an)
	if len(bn) > n {
		n = len(bn)
	}
	for i := 0; i < n; i++ {
		var av, bv int64
		if i < len(an) {
			av = an[i]
		}
		if i < len(bn) {
			bv = bn[i]
		}
		if av != bv {
			if av < bv {
				return -1
			}
			return 1
		}
	}
	if ap == bp {
		return 0
	}
	if ap == "" {
		return 1
	}
	if bp == "" {
		return -1
	}
	return comparePrerelease(ap, bp)
}

func flutterVersionParts(v string) ([]int64, string) {
	v = NormalizeVersion(v)
	main, pre := v, ""
	if i := strings.IndexAny(v, "-+"); i >= 0 {
		main = v[:i]
		if v[i] == '-' {
			pre = strings.ToLower(v[i+1:])
		}
	}
	var nums []int64
	for _, part := range strings.Split(main, ".") {
		if part == "" {
			nums = append(nums, 0)
			continue
		}
		n, err := strconv.ParseInt(part, 10, 64)
		if err != nil {
			n = 0
		}
		nums = append(nums, n)
	}
	return nums, pre
}

func comparePrerelease(a, b string) int {
	as := strings.Split(a, ".")
	bs := strings.Split(b, ".")
	for i := 0; i < len(as) && i < len(bs); i++ {
		ai, aerr := strconv.Atoi(as[i])
		bi, berr := strconv.Atoi(bs[i])
		switch {
		case aerr == nil && berr == nil:
			if ai != bi {
				if ai < bi {
					return -1
				}
				return 1
			}
		case aerr == nil:
			return -1
		case berr == nil:
			return 1
		default:
			if c := strings.Compare(as[i], bs[i]); c != 0 {
				return c
			}
		}
	}
	switch {
	case len(as) < len(bs):
		return -1
	case len(as) > len(bs):
		return 1
	default:
		return 0
	}
}

func formatReleaseDate(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if len(raw) >= 10 && raw[4] == '-' && raw[7] == '-' {
		if _, err := time.Parse("2006-01-02", raw[:10]); err == nil {
			return raw[:10]
		}
	}
	if ts, err := time.Parse(time.RFC3339, raw); err == nil {
		return ts.Format("2006-01-02")
	}
	return ""
}

func safeArchiveRelativePath(archive string) (string, bool) {
	archive = strings.TrimSpace(strings.ReplaceAll(archive, "\\", "/"))
	if archive == "" || strings.HasPrefix(archive, "/") {
		return "", false
	}
	if strings.Contains(archive, "://") {
		return "", false
	}
	for _, r := range archive {
		if r <= 0x20 || r == 0x7f || r == '?' || r == '#' || r == ':' {
			return "", false
		}
	}
	parts := strings.Split(archive, "/")
	for _, part := range parts {
		if part == "" || part == "." || part == ".." {
			return "", false
		}
		for _, r := range part {
			allowed := (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') ||
				(r >= '0' && r <= '9') || r == '.' || r == '_' || r == '-' || r == '+'
			if !allowed {
				return "", false
			}
		}
	}
	return path.Clean(archive), true
}

func archiveAllowedForOS(archive, goos string) bool {
	lower := strings.ToLower(archive)
	switch normalizeGOOS(goos) {
	case "windows", "darwin":
		return strings.HasSuffix(lower, ".zip")
	case "linux":
		return strings.HasSuffix(lower, ".tar.xz") || strings.HasSuffix(lower, ".txz")
	default:
		return false
	}
}

func expectedArch(goarch string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(goarch)) {
	case "amd64", "x64", "x86_64":
		return "x64", nil
	case "arm64", "aarch64":
		return "arm64", nil
	default:
		return "", fmt.Errorf("不支持的处理器架构: %s（Flutter 仅支持 amd64 与 arm64）", goarch)
	}
}

func normalizeDartArch(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "x64", "amd64", "x86_64":
		return "x64"
	case "arm64", "aarch64":
		return "arm64"
	case "":
		return ""
	default:
		return "other"
	}
}

func releaseMatchesArch(rel flutterRelease, archive, wantArch string) bool {
	if arch := normalizeDartArch(rel.DartSDKArch); arch != "" {
		if arch == "other" {
			return false
		}
		return arch == wantArch
	}
	base := strings.ToLower(path.Base(archive))
	hasArm := strings.Contains(base, "arm64") || strings.Contains(base, "aarch64")
	if wantArch == "arm64" {
		return hasArm
	}
	return !hasArm
}

func joinReleaseURL(base, rel string) string {
	return strings.TrimRight(base, "/") + "/" + strings.TrimLeft(rel, "/")
}

func validHTTPURL(s string) bool {
	s = strings.TrimSpace(s)
	return strings.HasPrefix(s, "https://") || strings.HasPrefix(s, "http://")
}

func (p *Provider) listReleaseAssets(ctx context.Context, rt *core.Runtime) ([]releaseAsset, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if rt == nil {
		return nil, fmt.Errorf("缺少运行时")
	}
	goos := effectiveGOOS(rt)
	if _, err := releasesPlatformName(goos); err != nil {
		return nil, err
	}
	wantArch, err := expectedArch(effectiveGOARCH(rt))
	if err != nil {
		return nil, err
	}
	endpoint, err := p.releasesEndpoint(goos)
	if err != nil {
		return nil, err
	}
	var doc flutterReleasesDoc
	if err := fetch.GetJSON(ctx, rt.HTTP, endpoint, maxReleasesBytes, &doc); err != nil {
		return nil, fmt.Errorf("获取 Flutter 版本列表失败: %w", err)
	}
	base := strings.TrimSpace(p.releasesBase())
	if docBase := strings.TrimSpace(doc.BaseURL); validHTTPURL(docBase) {
		base = strings.TrimRight(docBase, "/")
	}
	seen := map[string]bool{}
	out := make([]releaseAsset, 0, len(doc.Releases))
	for _, rel := range doc.Releases {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if !strings.EqualFold(strings.TrimSpace(rel.Channel), "stable") {
			continue
		}
		rawVersion := strings.TrimSpace(rel.Version)
		version := NormalizeVersion(rawVersion)
		if !hasVersionShape(version) {
			continue
		}
		if seen[version] {
			continue
		}
		archive, ok := safeArchiveRelativePath(rel.Archive)
		if !ok || !archiveAllowedForOS(archive, goos) {
			continue
		}
		if !releaseMatchesArch(rel, archive, wantArch) {
			continue
		}
		checksum := parseSHA256(rel.SHA256)
		if checksum == "" {
			continue
		}
		url := joinReleaseURL(base, archive)
		if !validHTTPURL(url) {
			continue
		}
		seen[version] = true
		dartVersion := NormalizeVersion(rel.DartSDKVersion)
		if !hasVersionShape(dartVersion) {
			dartVersion = ""
		}
		out = append(out, releaseAsset{
			Version:     version,
			RawVersion:  rawVersion,
			Filename:    path.Base(archive),
			URL:         url,
			SHA256:      checksum,
			DartVersion: dartVersion,
			Prerelease:  false,
			ReleaseDate: formatReleaseDate(rel.ReleaseDate),
			Channel:     "stable",
		})
	}
	sort.SliceStable(out, func(i, j int) bool {
		if c := CompareVersions(out[i].Version, out[j].Version); c != 0 {
			return c > 0
		}
		return out[i].Filename < out[j].Filename
	})
	return out, nil
}

// ListVersions lists installable stable Flutter releases for the host.
func (p *Provider) ListVersions(ctx context.Context, rt *core.Runtime) ([]domain.VersionOption, error) {
	assets, err := p.listReleaseAssets(ctx, rt)
	if err != nil {
		return nil, err
	}
	if len(assets) == 0 {
		return nil, fmt.Errorf("没有找到适用于当前平台的 Flutter 发行包")
	}
	options := make([]domain.VersionOption, 0, len(assets))
	for i, a := range assets {
		label := "Flutter " + a.Version
		if a.DartVersion != "" {
			label += "（Dart " + a.DartVersion + "）"
		}
		options = append(options, domain.VersionOption{
			Version:     a.Version,
			Label:       label,
			Latest:      i == 0,
			LTS:         false,
			Prerelease:  a.Prerelease,
			ReleaseDate: a.ReleaseDate,
		})
	}
	return options, nil
}

func (p *Provider) resolveInstallRelease(ctx context.Context, rt *core.Runtime, raw string) (releaseAsset, error) {
	assets, err := p.listReleaseAssets(ctx, rt)
	if err != nil {
		return releaseAsset{}, err
	}
	if len(assets) == 0 {
		return releaseAsset{}, fmt.Errorf("没有找到适用于当前平台的 Flutter 发行包")
	}
	key := strings.ToLower(strings.TrimSpace(raw))
	if strings.HasPrefix(key, "flutter ") {
		key = strings.TrimSpace(strings.TrimPrefix(key, "flutter "))
	}
	switch key {
	case "", "latest", "stable", "current":
		return assets[0], nil
	case "beta", "dev", "master", "main":
		return releaseAsset{}, fmt.Errorf("仅支持安装 Flutter stable 渠道版本，暂不支持 %s 渠道", key)
	}
	req := NormalizeVersion(raw)
	for _, a := range assets {
		if strings.EqualFold(a.Version, req) {
			return a, nil
		}
	}
	prefix := strings.TrimSuffix(strings.ToLower(req), ".") + "."
	for _, a := range assets {
		if strings.HasPrefix(strings.ToLower(a.Version), prefix) {
			return a, nil
		}
	}
	return releaseAsset{}, fmt.Errorf("未找到可安装的 Flutter 版本 %q", raw)
}

func safeArchiveFilename(name string) bool {
	name = strings.TrimSpace(name)
	if name == "" || name != path.Base(name) || name == "." || name == ".." {
		return false
	}
	if strings.ContainsAny(name, `/\`) {
		return false
	}
	return true
}
