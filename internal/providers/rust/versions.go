package rust

import (
	"context"
	"fmt"
	"strings"

	"github.com/pelletier/go-toml/v2"

	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
	"github.com/jeanhua/lambda/internal/fetch"
)

var rustStableManifestURL = "https://static.rust-lang.org/dist/channel-rust-stable.toml"

type rustChannelManifest struct {
	Date string `toml:"date"`
	Pkg  struct {
		Rust struct {
			Version string `toml:"version"`
		} `toml:"rust"`
	} `toml:"pkg"`
}

// ListVersions implements core.VersionLister. Network failures degrade to the
// stable/beta/nightly channels without an error so offline listing still works.
func (p *provider) ListVersions(ctx context.Context, rt *core.Runtime) ([]domain.VersionOption, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	stableVersion := ""
	releaseDate := ""
	data, err := fetch.GetBytes(ctx, rt.HTTP, rustStableManifestURL, maxManifestBytes)
	if err == nil {
		var manifest rustChannelManifest
		if parseErr := toml.Unmarshal(data, &manifest); parseErr == nil {
			stableVersion = manifestVersionNumber(manifest.Pkg.Rust.Version)
			releaseDate = strings.TrimSpace(manifest.Date)
		}
	} else if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	return versionOptionsFor(stableVersion, releaseDate), nil
}

func manifestVersionNumber(version string) string {
	fields := strings.Fields(strings.TrimSpace(version))
	if len(fields) == 0 {
		return ""
	}
	return fields[0]
}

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
