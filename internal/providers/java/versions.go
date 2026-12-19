package java

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"

	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
	"github.com/jeanhua/lambda/internal/fetch"
)

const (
	releaseNamesMaxBytes = 2 << 20 // 2 MiB
	assetsMaxBytes       = 6 << 20 // 6 MiB
)

// Adoptium API document shapes (only the fields Lambda needs).

type adoptiumReleaseNamesResponse struct {
	// The live Adoptium v3 endpoint returns {"releases": [...]}; older
	// documentation and mock servers use {"release_names": [...]}. Accept both.
	ReleaseNames []string `json:"release_names"`
	Releases     []string `json:"releases"`
}

type adoptiumVersion struct {
	Semver string `json:"semver"`
}

type adoptiumPackage struct {
	Name     string `json:"name"`
	Link     string `json:"link"`
	Size     int64  `json:"size"`
	Checksum string `json:"checksum"`
}

type adoptiumBinary struct {
	OS           string          `json:"os"`
	Architecture string          `json:"architecture"`
	ImageType    string          `json:"image_type"`
	Package      adoptiumPackage `json:"package"`
	Version      adoptiumVersion `json:"version"`
}

type adoptiumRelease struct {
	ReleaseName string           `json:"release_name"`
	VersionData adoptiumVersion  `json:"version_data"`
	Binaries    []adoptiumBinary `json:"binaries"`
}

func adoptiumArch(goarch string) string {
	switch strings.ToLower(strings.TrimSpace(goarch)) {
	case "amd64", "x86_64", "x64":
		return "x64"
	case "arm64", "aarch64":
		return "aarch64"
	case "386", "x86", "i386":
		return "x86"
	case "arm":
		return "arm"
	case "ppc64le":
		return "ppc64le"
	case "s390x":
		return "s390x"
	case "riscv64":
		return "riscv64"
	default:
		return strings.ToLower(strings.TrimSpace(goarch))
	}
}

func adoptiumOS(goos string) string {
	switch strings.ToLower(strings.TrimSpace(goos)) {
	case "windows":
		return "windows"
	case "linux":
		return "linux"
	case "darwin", "mac", "macos":
		return "mac"
	default:
		return strings.ToLower(strings.TrimSpace(goos))
	}
}

func (p *Provider) targetPlatform(rt *core.Runtime) (osName, arch string, err error) {
	osName = adoptiumOS(goosOf(rt))
	arch = adoptiumArch(goarchOf(rt))
	if osName == "" || arch == "" {
		return "", "", fmt.Errorf("无法确定 Adoptium 目标平台（os=%q, arch=%q）", goosOf(rt), goarchOf(rt))
	}
	return osName, arch, nil
}

func (p *Provider) releaseNamesURL(rt *core.Runtime) (string, error) {
	osName, arch, err := p.targetPlatform(rt)
	if err != nil {
		return "", err
	}
	q := url.Values{}
	q.Set("architecture", arch)
	q.Set("heap_size", "normal")
	q.Set("image_type", "jdk")
	q.Set("jvm_impl", "hotspot")
	q.Set("os", osName)
	q.Set("page", "0")
	q.Set("page_size", "60")
	q.Set("project", "jdk")
	q.Set("release_type", "ga")
	q.Set("semver", "true")
	q.Set("sort_order", "DESC")
	q.Set("vendor", "eclipse")
	return p.apiBase() + "/v3/info/release_names?" + q.Encode(), nil
}

func (p *Provider) assetsURL(rt *core.Runtime, major int) (string, error) {
	osName, arch, err := p.targetPlatform(rt)
	if err != nil {
		return "", err
	}
	q := url.Values{}
	q.Set("architecture", arch)
	q.Set("heap_size", "normal")
	q.Set("image_type", "jdk")
	q.Set("jvm_impl", "hotspot")
	q.Set("os", osName)
	q.Set("page", "0")
	q.Set("page_size", "20")
	q.Set("project", "jdk")
	q.Set("sort_order", "DESC")
	q.Set("vendor", "eclipse")
	return fmt.Sprintf("%s/v3/assets/feature_releases/%d/ga?%s", p.apiBase(), major, q.Encode()), nil
}

// fetchReleaseNames returns normalized release names in API order.
func (p *Provider) fetchReleaseNames(ctx context.Context, rt *core.Runtime) ([]string, error) {
	endpoint, err := p.releaseNamesURL(rt)
	if err != nil {
		return nil, err
	}
	data, err := fetch.GetBytes(ctx, rt.HTTP, endpoint, releaseNamesMaxBytes)
	if err != nil {
		return nil, fmt.Errorf("获取 Adoptium 版本列表失败: %w", err)
	}
	var resp adoptiumReleaseNamesResponse
	if err := json.Unmarshal(data, &resp); err != nil {
		return nil, fmt.Errorf("解析 Adoptium 版本列表失败: %w", err)
	}
	rawNames := make([]string, 0, len(resp.Releases)+len(resp.ReleaseNames))
	if len(resp.Releases) > 0 {
		// Newer API shape: keep its API order (newest first) ahead of any
		// legacy list.
		rawNames = append(rawNames, resp.Releases...)
	}
	rawNames = append(rawNames, resp.ReleaseNames...)
	names := make([]string, 0, len(rawNames))
	seen := make(map[string]bool, len(rawNames))
	for _, raw := range rawNames {
		v := normalizeVersion(raw)
		if v == "" || seen[v] {
			continue
		}
		seen[v] = true
		names = append(names, v)
	}
	return names, nil
}

// ListVersions lists GA Temurin JDK releases from Adoptium in API order.
func (p *Provider) ListVersions(ctx context.Context, rt *core.Runtime) ([]domain.VersionOption, error) {
	names, err := p.fetchReleaseNames(ctx, rt)
	if err != nil {
		return nil, err
	}
	options := make([]domain.VersionOption, 0, len(names))
	for i, v := range names {
		lts := isLTSVersion(v)
		label := "Temurin JDK " + v
		if lts {
			label += " (LTS)"
		}
		options = append(options, domain.VersionOption{
			Version: v,
			Label:   label,
			Latest:  i == 0,
			LTS:     lts,
		})
	}
	return options, nil
}

// fetchAssets returns the Adoptium feature releases for a major version.
func (p *Provider) fetchAssets(ctx context.Context, rt *core.Runtime, major int) ([]adoptiumRelease, error) {
	endpoint, err := p.assetsURL(rt, major)
	if err != nil {
		return nil, err
	}
	data, err := fetch.GetBytes(ctx, rt.HTTP, endpoint, assetsMaxBytes)
	if err != nil {
		return nil, fmt.Errorf("获取 Adoptium 构建信息失败: %w", err)
	}
	var releases []adoptiumRelease
	if err := json.Unmarshal(data, &releases); err != nil {
		return nil, fmt.Errorf("解析 Adoptium 构建信息失败: %w", err)
	}
	return releases, nil
}
