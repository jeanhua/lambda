package rust

import (
	"strings"
	"testing"
)

func TestHostTriple(t *testing.T) {
	cases := []struct {
		goos, goarch string
		want         string
	}{
		{"windows", "amd64", "x86_64-pc-windows-msvc"},
		{"windows", "arm64", "aarch64-pc-windows-msvc"},
		{"linux", "amd64", "x86_64-unknown-linux-gnu"},
		{"linux", "arm64", "aarch64-unknown-linux-gnu"},
		{"darwin", "amd64", "x86_64-apple-darwin"},
		{"darwin", "arm64", "aarch64-apple-darwin"},
	}
	for _, tc := range cases {
		got, err := hostTriple(tc.goos, tc.goarch)
		if err != nil {
			t.Fatalf("hostTriple(%s,%s) error: %v", tc.goos, tc.goarch, err)
		}
		if got != tc.want {
			t.Errorf("hostTriple(%s,%s) = %q, want %q", tc.goos, tc.goarch, got, tc.want)
		}
	}
	for _, pair := range [][2]string{{"freebsd", "amd64"}, {"windows", "386"}, {"linux", "riscv64"}} {
		if got, err := hostTriple(pair[0], pair[1]); err == nil {
			t.Errorf("hostTriple(%s,%s) = %q, expected unsupported error", pair[0], pair[1], got)
		}
	}
}

func TestNormalizeToolchainArg(t *testing.T) {
	valid := map[string]string{
		"":                   "stable",
		"latest":             "stable",
		"LTS":                "stable",
		"  Stable ":          "stable",
		"beta":               "beta",
		"nightly":            "nightly",
		"nightly-2025-02-20": "nightly-2025-02-20",
		"1.85":               "1.85",
		"1.85.0":             "1.85.0",
		"1.85.12":            "1.85.12",
		"nightly-2024-02-29": "nightly-2024-02-29",
		"NIGHTLY-2025-01-01": "nightly-2025-01-01",
	}
	for raw, want := range valid {
		got, err := normalizeToolchainArg(raw)
		if err != nil {
			t.Errorf("normalizeToolchainArg(%q) error: %v", raw, err)
			continue
		}
		if got != want {
			t.Errorf("normalizeToolchainArg(%q) = %q, want %q", raw, got, want)
		}
	}
	invalid := []string{
		"nightly-2025-13-01",
		"nightly-2025-02-30",
		"nightly-2025-2-1",
		"nightly-2025-01-01-extra",
		"1",
		"1.85.0.1",
		"stable-x86_64-unknown-linux-gnu",
		"beta-2025-01-01",
		"foo",
		"-1.85",
		"1.85;rm -rf /",
		"1.85.0 beta",
	}
	for _, raw := range invalid {
		if got, err := normalizeToolchainArg(raw); err == nil {
			t.Errorf("normalizeToolchainArg(%q) = %q, expected error", raw, got)
		}
	}
}

func TestToolchainDirName(t *testing.T) {
	triple := "x86_64-unknown-linux-gnu"
	cases := map[string]string{
		"stable":             "stable-" + triple,
		"1.85":               "1.85.0-" + triple,
		"1.85.0":             "1.85.0-" + triple,
		"nightly-2025-02-20": "nightly-2025-02-20-" + triple,
	}
	for arg, want := range cases {
		if got := toolchainDirName(arg, triple); got != want {
			t.Errorf("toolchainDirName(%q) = %q, want %q", arg, got, want)
		}
	}
	if got := canonicalToolchainVersion("1.85"); got != "1.85.0" {
		t.Errorf("canonicalToolchainVersion(1.85) = %q", got)
	}
}

func TestParseDefaultToolchain(t *testing.T) {
	content := "version = \"12\"\n" +
		"# default_toolchain = \"ignored\"\n" +
		"default_toolchain = \"stable-x86_64-pc-windows-msvc\"\r\n" +
		"profile = \"default\"\r\n" +
		"[overrides]\r\n"
	if got := parseDefaultToolchain(content); got != "stable-x86_64-pc-windows-msvc" {
		t.Errorf("parseDefaultToolchain = %q", got)
	}
	if got := parseDefaultToolchain("default_toolchain = '1.85.0-x86_64-unknown-linux-gnu'\n"); got != "1.85.0-x86_64-unknown-linux-gnu" {
		t.Errorf("single quoted default = %q", got)
	}
	if got := parseDefaultToolchain("version = \"12\"\n[overrides]\n"); got != "" {
		t.Errorf("missing default = %q", got)
	}
	if got := parseDefaultToolchain("# default_toolchain = \"x\"\n"); got != "" {
		t.Errorf("commented default = %q", got)
	}
}

func TestParseRustcVersion(t *testing.T) {
	raw := "rustc 1.85.0 (4d91de4e4 2025-02-17)\nwarning: something\n"
	version, first := parseRustcVersion(firstLine(raw)), firstLine(raw)
	if version != "1.85.0" {
		t.Errorf("parseRustcVersion = %q", version)
	}
	if first != "rustc 1.85.0 (4d91de4e4 2025-02-17)" {
		t.Errorf("firstLine = %q", first)
	}
	if got := parseRustcVersion("rustc 1.86.0-nightly (abc123 2025-01-01)"); got != "1.86.0-nightly" {
		t.Errorf("nightly version = %q", got)
	}
	if got := parseRustcVersion("cargo 1.85.0 (abc)"); got != "" {
		t.Errorf("cargo output should not parse as rustc: %q", got)
	}
	if got := parseRustcVersion(""); got != "" {
		t.Errorf("empty should not parse: %q", got)
	}
}

func TestParseVersionOutput(t *testing.T) {
	cases := map[string]string{
		"cargo 1.85.0 (4d91de4e4 2025-02-17)\n":   "1.85.0",
		"rustup 1.27.1 (54dd3d00f 2024-04-24)\n":  "1.27.1",
		"rustfmt 1.8.0-stable (abc 2025-02-17)\n": "1.8.0-stable",
		"clippy 0.1.85 (4d91de4e4 2025-02-17)\n":  "0.1.85",
		"  svc 2.0.1\r\nsecond line":              "2.0.1",
		"no-version-here":                         "",
		"":                                        "",
	}
	for raw, want := range cases {
		if got := parseVersionOutput(raw); got != want {
			t.Errorf("parseVersionOutput(%q) = %q, want %q", raw, got, want)
		}
	}
}

func TestParseSHA256Checksum(t *testing.T) {
	hex := strings.Repeat("ab", 32)
	cases := []string{
		hex,
		hex + "  rustup-init.exe\n",
		strings.ToUpper(hex) + " *rustup-init\n",
		"SHA256 (rustup-init.exe) = " + hex + "\n",
	}
	for _, raw := range cases {
		got, err := parseSHA256Checksum([]byte(raw))
		if err != nil {
			t.Errorf("parseSHA256Checksum(%q) error: %v", raw, err)
			continue
		}
		if got != hex {
			t.Errorf("parseSHA256Checksum(%q) = %q, want %q", raw, got, hex)
		}
	}
	for _, raw := range []string{"", "not-a-hash", strings.Repeat("zz", 32)} {
		if got, err := parseSHA256Checksum([]byte(raw)); err == nil {
			t.Errorf("parseSHA256Checksum(%q) = %q, expected error", raw, got)
		}
	}
}

func TestValidateCrateName(t *testing.T) {
	for _, valid := range []string{"ripgrep", "cargo-edit", "foo_bar", "a.b", "Tool-2"} {
		if err := validateCrateName(valid); err != nil {
			t.Errorf("validateCrateName(%q) unexpected error: %v", valid, err)
		}
	}
	for _, invalid := range []string{"", "-evil", "--force", "foo bar", "a/b", "..", ".", "a;b"} {
		if err := validateCrateName(invalid); err == nil {
			t.Errorf("validateCrateName(%q) expected error", invalid)
		}
	}
}

func TestChannelParsing(t *testing.T) {
	triple := "x86_64-pc-windows-msvc"
	cases := map[string]string{
		"stable-" + triple:                "stable",
		"beta-" + triple:                  "beta",
		"nightly-" + triple:               "nightly",
		"nightly-2025-01-02-" + triple:    "nightly-2025-01-02",
		"1.85.0-" + triple:                "1.85.0",
		"stable-custom":                   "",
		"stable-x86_64-unknown-linux-gnu": "stable",
	}
	for dir, want := range cases {
		if got := channelFromDirName(dir, triple); got != want {
			t.Errorf("channelFromDirName(%q) = %q, want %q", dir, got, want)
		}
	}
	for _, ch := range []string{"stable", "beta", "nightly", "nightly-2025-01-02", "beta-2024-01-02"} {
		if !isUpgradableChannel(ch) {
			t.Errorf("isUpgradableChannel(%q) = false", ch)
		}
	}
	for _, ch := range []string{"", "1.85.0", "1.85", "stable-2025-99-99", "custom"} {
		if isUpgradableChannel(ch) {
			t.Errorf("isUpgradableChannel(%q) = true", ch)
		}
	}
}
