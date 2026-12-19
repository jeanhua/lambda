package node

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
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
	maxIndexBytes = 6 << 20
	indexTimeout  = 60 * time.Second
)

var (
	strictVersionRe = regexp.MustCompile(`^\d+\.\d+\.\d+(?:-[0-9A-Za-z.-]+)?(?:\+[0-9A-Za-z.-]+)?$`)
	versionPartsRe  = regexp.MustCompile(`^v?(\d+)\.(\d+)\.(\d+)(?:-([0-9A-Za-z.-]+))?(?:\+[0-9A-Za-z.-]+)?$`)
	versionInTextRe = regexp.MustCompile(`v?(\d+\.\d+\.\d+(?:-[0-9A-Za-z.-]+)?(?:\+[0-9A-Za-z.-]+)?)`)
	versionInputRe  = regexp.MustCompile(`^[vV]?[0-9][0-9A-Za-z.+-]*$`)
	toolVersionRe   = regexp.MustCompile(`v?(\d+\.\d+\.\d+(?:-[0-9A-Za-z.+-]+)?)`)
)

type nodeRelease struct {
	Version string          `json:"version"`
	Date    string          `json:"date"`
	LTS     json.RawMessage `json:"lts"`
}

func normalizeNodeVersion(v string) string {
	v = strings.TrimSpace(v)
	v = strings.TrimPrefix(v, "v")
	v = strings.TrimPrefix(v, "V")
	return strings.TrimSpace(v)
}

// parseNodeVersionOutput extracts a normalized version from `node --version`
// output. Valid output looks like "v24.16.0".
func parseNodeVersionOutput(out string) (string, bool) {
	for _, raw := range strings.Split(out, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		candidate := normalizeNodeVersion(line)
		if strictVersionRe.MatchString(candidate) {
			return candidate, true
		}
	}
	for _, match := range versionInTextRe.FindAllStringSubmatch(out, -1) {
		if len(match) < 2 {
			continue
		}
		candidate := normalizeNodeVersion(match[1])
		if strictVersionRe.MatchString(candidate) {
			return candidate, true
		}
	}
	return "", false
}

// versionFromDirName derives a normalized version from a directory name such
// as "v24.16.0" or "24.16.0".
func versionFromDirName(name string) (string, bool) {
	candidate := normalizeNodeVersion(name)
	if strictVersionRe.MatchString(candidate) {
		return candidate, true
	}
	return "", false
}

// parseToolVersion picks the first semantic-looking version from tool output.
func parseToolVersion(out string) string {
	if m := toolVersionRe.FindStringSubmatch(out); len(m) >= 2 {
		return normalizeNodeVersion(m[1])
	}
	return ""
}

type versionParts struct {
	nums [3]int
	pre  string
	ok   bool
}

func parseVersionParts(v string) versionParts {
	m := versionPartsRe.FindStringSubmatch(strings.TrimSpace(v))
	if m == nil {
		return versionParts{}
	}
	var p versionParts
	p.nums[0], _ = strconv.Atoi(m[1])
	p.nums[1], _ = strconv.Atoi(m[2])
	p.nums[2], _ = strconv.Atoi(m[3])
	p.pre = m[4]
	p.ok = true
	return p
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

// compareNodeVersions orders normalized versions; positive means a > b.
func compareNodeVersions(a, b string) int {
	pa, pb := parseVersionParts(a), parseVersionParts(b)
	if !pa.ok || !pb.ok {
		if pa.ok {
			return 1
		}
		if pb.ok {
			return -1
		}
		return strings.Compare(a, b)
	}
	for i := 0; i < 3; i++ {
		if pa.nums[i] != pb.nums[i] {
			if pa.nums[i] < pb.nums[i] {
				return -1
			}
			return 1
		}
	}
	switch {
	case pa.pre == "" && pb.pre == "":
		return 0
	case pa.pre == "":
		return 1
	case pb.pre == "":
		return -1
	default:
		return comparePrerelease(pa.pre, pb.pre)
	}
}

func sortNamesByVersionDesc(names []string) {
	sort.SliceStable(names, func(i, j int) bool {
		vi, oki := versionFromDirName(names[i])
		vj, okj := versionFromDirName(names[j])
		if oki && okj {
			if c := compareNodeVersions(vi, vj); c != 0 {
				return c > 0
			}
		} else if oki != okj {
			return oki
		}
		return names[i] > names[j]
	})
}

// readSubdirNames lists non-hidden subdirectories of dir, newest version first.
func readSubdirNames(dir string) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		name := entry.Name()
		if strings.HasPrefix(name, ".") {
			continue
		}
		names = append(names, name)
	}
	sortNamesByVersionDesc(names)
	return names
}

func decodeLTS(raw json.RawMessage) (bool, string) {
	text := strings.TrimSpace(string(raw))
	switch text {
	case "", "false", "null", "0":
		return false, ""
	case "true", "1":
		return true, ""
	}
	if strings.HasPrefix(text, `"`) {
		var name string
		if err := json.Unmarshal(raw, &name); err == nil {
			name = strings.TrimSpace(name)
			return name != "", name
		}
		return false, ""
	}
	return true, ""
}

// parseVersionIndex converts the official index.json payload into options
// sorted newest-first, with Latest set on the first entry.
func parseVersionIndex(data []byte) ([]domain.VersionOption, error) {
	var releases []nodeRelease
	if err := json.Unmarshal(data, &releases); err != nil {
		return nil, fmt.Errorf("解析 Node.js 版本列表失败: %w", err)
	}
	options := make([]domain.VersionOption, 0, len(releases))
	for _, rel := range releases {
		version := normalizeNodeVersion(rel.Version)
		if version == "" {
			continue
		}
		isLTS, _ := decodeLTS(rel.LTS)
		options = append(options, domain.VersionOption{
			Version:     version,
			LTS:         isLTS,
			ReleaseDate: strings.TrimSpace(rel.Date),
		})
	}
	sort.SliceStable(options, func(i, j int) bool {
		return compareNodeVersions(options[i].Version, options[j].Version) > 0
	})
	if len(options) > 0 {
		options[0].Latest = true
	}
	return options, nil
}

// ListVersions fetches https://nodejs.org/dist/index.json.
func (p *Provider) ListVersions(ctx context.Context, rt *core.Runtime) ([]domain.VersionOption, error) {
	if rt == nil {
		return nil, fmt.Errorf("缺少运行时")
	}
	url := p.dist() + "index.json"
	reqCtx, cancel := context.WithTimeout(ctx, indexTimeout)
	defer cancel()
	data, err := fetch.GetBytes(reqCtx, rt.HTTP, url, maxIndexBytes)
	if err != nil {
		return nil, fmt.Errorf("获取 Node.js 版本列表失败: %w", err)
	}
	return parseVersionIndex(data)
}

// resolveVersion maps user input ("", "lts", "latest", "22", "v24.16.0") to
// an entry of the version list.
func resolveVersion(input string, options []domain.VersionOption) (domain.VersionOption, error) {
	raw := strings.TrimSpace(input)
	if raw == "" || strings.EqualFold(raw, "lts") {
		for _, opt := range options {
			if opt.LTS {
				return opt, nil
			}
		}
		return domain.VersionOption{}, fmt.Errorf("未找到可用的 Node.js LTS 版本")
	}
	if strings.EqualFold(raw, "latest") {
		if len(options) == 0 {
			return domain.VersionOption{}, fmt.Errorf("没有可用的 Node.js 版本")
		}
		return options[0], nil
	}
	if !versionInputRe.MatchString(raw) {
		return domain.VersionOption{}, fmt.Errorf("无效的 Node.js 版本号 %q", input)
	}
	target := normalizeNodeVersion(raw)
	if target == "" {
		return domain.VersionOption{}, fmt.Errorf("无效的 Node.js 版本号 %q", input)
	}
	for _, opt := range options {
		if opt.Version == target {
			return opt, nil
		}
	}
	for _, opt := range options {
		if !strings.HasPrefix(opt.Version, target) {
			continue
		}
		rest := opt.Version[len(target):]
		if rest == "" || strings.HasPrefix(rest, ".") || strings.Contains(target, "-") || strings.Contains(target, "+") {
			return opt, nil
		}
	}
	return domain.VersionOption{}, fmt.Errorf("未找到匹配的 Node.js 版本 %q", input)
}
