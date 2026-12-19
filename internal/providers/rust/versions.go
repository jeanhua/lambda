package rust

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/pelletier/go-toml/v2"

	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
	"github.com/jeanhua/lambda/internal/fetch"
)

const (
	defaultRustStableManifestURL = "https://static.rust-lang.org/dist/channel-rust-stable.toml"
	rustVersionAttemptTimeout    = 8 * time.Second
	rustReleasesMaxBytes         = 4 << 20 // RELEASES.md is ~950 KiB
)

var rustStableManifestURL = defaultRustStableManifestURL

// rustReleasesURLs are tried in order to discover concrete stable releases.
// They are variables so tests can stub the network.
var rustReleasesURLs = []string{
	"https://cdn.jsdelivr.net/gh/rust-lang/rust@master/RELEASES.md",
	"https://raw.githubusercontent.com/rust-lang/rust/master/RELEASES.md",
}

var rustReleaseHeadingRe = regexp.MustCompile(`^Version (\d+\.\d+\.\d+) \((\d{4}-\d{2}-\d{2})\)$`)

type rustChannelManifest struct {
	Date string `toml:"date"`
	Pkg  struct {
		Rust struct {
			Version string `toml:"version"`
		} `toml:"rust"`
	} `toml:"pkg"`
}

type rustReleaseInfo struct {
	Version string
	Date    string
}

// ListVersions implements core.VersionLister. It fetches the current stable
// channel manifest and the historical stable release list concurrently.
// Network failures degrade to channel-only options without an error so offline
// listing still works.
func (p *provider) ListVersions(ctx context.Context, rt *core.Runtime) ([]domain.VersionOption, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	type manifestResult struct {
		version string
		date    string
	}
	type releasesResult struct {
		releases []rustReleaseInfo
	}
	manifestCh := make(chan manifestResult, 1)
	releasesCh := make(chan releasesResult, 1)
	go func() {
		v, d := fetchStableManifest(ctx, rt)
		manifestCh <- manifestResult{version: v, date: d}
	}()
	go func() {
		releasesCh <- releasesResult{releases: fetchReleases(ctx, rt)}
	}()
	m := <-manifestCh
	r := <-releasesCh
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(r.releases) > 0 {
		return rustVersionOptions(m.version, m.date, r.releases), nil
	}
	return versionOptionsFor(m.version, m.date), nil
}

// rustStableManifestURLs resolves the manifest candidates. An explicit
// test override is used verbatim; otherwise RUSTUP_DIST_SERVER (the standard
// rustup mirror setting) is preferred with the official server as fallback.
func rustStableManifestURLs(rt *core.Runtime) []string {
	if rustStableManifestURL != defaultRustStableManifestURL {
		return []string{rustStableManifestURL}
	}
	urls := make([]string, 0, 2)
	if rt != nil {
		if server := strings.TrimSpace(rt.Getenv("RUSTUP_DIST_SERVER")); server != "" {
			candidate := strings.TrimRight(server, "/") + "/dist/channel-rust-stable.toml"
			if candidate != defaultRustStableManifestURL {
				urls = append(urls, candidate)
			}
		}
	}
	urls = append(urls, defaultRustStableManifestURL)
	return urls
}

func fetchStableManifest(ctx context.Context, rt *core.Runtime) (stableVersion, releaseDate string) {
	for _, endpoint := range rustStableManifestURLs(rt) {
		if ctx.Err() != nil {
			return "", ""
		}
		attemptCtx, cancel := context.WithTimeout(ctx, rustVersionAttemptTimeout)
		data, err := fetch.GetBytes(attemptCtx, rt.HTTP, endpoint, maxManifestBytes)
		cancel()
		if err != nil {
			continue
		}
		var manifest rustChannelManifest
		if err := toml.Unmarshal(data, &manifest); err != nil {
			continue
		}
		version := manifestVersionNumber(manifest.Pkg.Rust.Version)
		if version == "" {
			continue
		}
		return version, strings.TrimSpace(manifest.Date)
	}
	return "", ""
}

func fetchReleases(ctx context.Context, rt *core.Runtime) []rustReleaseInfo {
	for _, endpoint := range rustReleasesURLs {
		if ctx.Err() != nil {
			return nil
		}
		attemptCtx, cancel := context.WithTimeout(ctx, rustVersionAttemptTimeout)
		data, err := fetch.GetBytes(attemptCtx, rt.HTTP, endpoint, rustReleasesMaxBytes)
		cancel()
		if err != nil {
			continue
		}
		releases := parseRustReleases(string(data))
		if len(releases) > 0 {
			return releases
		}
	}
	return nil
}

// parseRustReleases extracts concrete stable releases from rust-lang/rust
// RELEASES.md headings such as "Version 1.100.1 (2026-11-27)".
func parseRustReleases(text string) []rustReleaseInfo {
	seen := map[string]bool{}
	var out []rustReleaseInfo
	for _, rawLine := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		line := strings.TrimSpace(rawLine)
		m := rustReleaseHeadingRe.FindStringSubmatch(line)
		if len(m) != 3 || seen[m[1]] {
			continue
		}
		seen[m[1]] = true
		out = append(out, rustReleaseInfo{Version: m[1], Date: m[2]})
	}
	return out
}

func manifestVersionNumber(version string) string {
	fields := strings.Fields(strings.TrimSpace(version))
	if len(fields) == 0 {
		return ""
	}
	return fields[0]
}

// rustVersionOptions lists the stable/beta/nightly channels followed by every
// concrete stable release, newest first.
func rustVersionOptions(stableVersion, releaseDate string, releases []rustReleaseInfo) []domain.VersionOption {
	options := make([]domain.VersionOption, 0, 3+len(releases))
	stable := domain.VersionOption{
		Version:     "stable",
		Label:       "stable",
		Latest:      true,
		ReleaseDate: releaseDate,
	}
	if stableVersion != "" {
		stable.Label = "stable（Rust " + stableVersion + "）"
	}
	options = append(options,
		stable,
		domain.VersionOption{Version: "beta", Label: "beta（测试通道）", Prerelease: true},
		domain.VersionOption{Version: "nightly", Label: "nightly（每日构建）", Prerelease: true},
	)

	seen := make(map[string]bool, len(releases)+1)
	sawStableVersion := false
	for _, rel := range releases {
		v := strings.TrimSpace(rel.Version)
		if v == "" || seen[v] {
			continue
		}
		if stableVersion != "" && v == stableVersion {
			sawStableVersion = true
		}
		seen[v] = true
		options = append(options, concreteReleaseOption(v, rel.Date, stableVersion))
	}
	if stableVersion != "" && !sawStableVersion {
		// The manifest may be newer than the release list (or the list may be
		// truncated); make sure the exact current stable version is offered.
		insertAt := 3
		option := concreteReleaseOption(stableVersion, releaseDate, stableVersion)
		options = append(options, domain.VersionOption{})
		copy(options[insertAt+1:], options[insertAt:])
		options[insertAt] = option
	}
	return options
}

func concreteReleaseOption(version, releaseDate, stableVersion string) domain.VersionOption {
	label := "Rust " + version + "（固定版本）"
	if stableVersion != "" && version == stableVersion {
		label = "Rust " + version + "（当前稳定版）"
	}
	return domain.VersionOption{
		Version:     version,
		Label:       label,
		ReleaseDate: releaseDate,
	}
}

// versionOptionsFor is the offline/fallback option list when the historical
// release list cannot be fetched.
func versionOptionsFor(stableVersion, releaseDate string) []domain.VersionOption {
	if stableVersion == "" {
		releaseDate = ""
	}
	options := make([]domain.VersionOption, 0, 4)
	stable := domain.VersionOption{
		Version:     "stable",
		Label:       "stable",
		Latest:      true,
		ReleaseDate: releaseDate,
	}
	if stableVersion != "" {
		stable.Label = "stable（Rust " + stableVersion + "）"
	}
	options = append(options, stable)
	if stableVersion != "" {
		options = append(options, domain.VersionOption{
			Version:     stableVersion,
			Label:       fmt.Sprintf("Rust %s（固定版本）", stableVersion),
			ReleaseDate: releaseDate,
		})
	}
	options = append(options,
		domain.VersionOption{Version: "beta", Label: "beta（测试通道）", Prerelease: true},
		domain.VersionOption{Version: "nightly", Label: "nightly（每日构建）", Prerelease: true},
	)
	return options
}
