// Version parsing and comparison helpers for app self-updates. Supports the
// semver subset used by release tags (MAJOR.MINOR.PATCH with optional
// prerelease and build metadata, optional leading "v").
package update

import (
	"strconv"
	"strings"
)

type semver struct {
	core [3]int
	pre  []string
}

// normalizeVersion trims whitespace and a single leading "v" or "V".
func normalizeVersion(raw string) string {
	v := strings.TrimSpace(raw)
	if strings.HasPrefix(v, "v") || strings.HasPrefix(v, "V") {
		v = v[1:]
	}
	return strings.TrimSpace(v)
}

// displayVersion formats a version for user-facing text with a leading "v".
func displayVersion(raw string) string {
	v := strings.TrimSpace(raw)
	if v == "" {
		return ""
	}
	if strings.HasPrefix(v, "v") || strings.HasPrefix(v, "V") {
		return "v" + v[1:]
	}
	if v[0] >= '0' && v[0] <= '9' {
		return "v" + v
	}
	return v
}

func parseVersion(raw string) (semver, bool) {
	s := normalizeVersion(raw)
	if s == "" {
		return semver{}, false
	}
	// Strip build metadata (ignored for precedence).
	if i := strings.IndexByte(s, '+'); i >= 0 {
		s = s[:i]
	}
	var pre string
	if i := strings.IndexByte(s, '-'); i >= 0 {
		pre = s[i+1:]
		s = s[:i]
	}
	parts := strings.Split(s, ".")
	if len(parts) == 0 || len(parts) > 3 {
		return semver{}, false
	}
	var out semver
	for i, part := range parts {
		if part == "" {
			return semver{}, false
		}
		for _, r := range part {
			if r < '0' || r > '9' {
				return semver{}, false
			}
		}
		n, err := strconv.Atoi(part)
		if err != nil || n < 0 {
			return semver{}, false
		}
		out.core[i] = n
	}
	if pre != "" {
		ids := strings.Split(pre, ".")
		for _, id := range ids {
			if id == "" {
				return semver{}, false
			}
			out.pre = append(out.pre, id)
		}
	}
	return out, true
}

// compareVersions compares two version strings. Invalid versions sort before
// valid ones and equal invalid strings compare equal.
func compareVersions(a, b string) int {
	va, oka := parseVersion(a)
	vb, okb := parseVersion(b)
	switch {
	case oka && !okb:
		return 1
	case !oka && okb:
		return -1
	case !oka && !okb:
		return 0
	}
	for i := 0; i < 3; i++ {
		if va.core[i] < vb.core[i] {
			return -1
		}
		if va.core[i] > vb.core[i] {
			return 1
		}
	}
	if len(va.pre) == 0 && len(vb.pre) == 0 {
		return 0
	}
	if len(va.pre) == 0 {
		return 1
	}
	if len(vb.pre) == 0 {
		return -1
	}
	n := len(va.pre)
	if len(vb.pre) < n {
		n = len(vb.pre)
	}
	for i := 0; i < n; i++ {
		if cmp := comparePrerelease(va.pre[i], vb.pre[i]); cmp != 0 {
			return cmp
		}
	}
	switch {
	case len(va.pre) < len(vb.pre):
		return -1
	case len(va.pre) > len(vb.pre):
		return 1
	default:
		return 0
	}
}

func comparePrerelease(a, b string) int {
	an, aNum := prereleaseNumber(a)
	bn, bNum := prereleaseNumber(b)
	switch {
	case aNum && bNum:
		if an < bn {
			return -1
		}
		if an > bn {
			return 1
		}
		return 0
	case aNum:
		return -1
	case bNum:
		return 1
	case a < b:
		return -1
	case a > b:
		return 1
	default:
		return 0
	}
}

func prereleaseNumber(s string) (int, bool) {
	if s == "" {
		return 0, false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return 0, false
		}
	}
	n, err := strconv.Atoi(s)
	if err != nil {
		return 0, false
	}
	return n, true
}
