#!/usr/bin/env sh
# Check release metadata for omissions before tagging.
# Usage: scripts/check-release.sh [tag-or-version] [repo-root]
# If tag-or-version is omitted (or "dev"), use the latest version in CHANGELOG.md.
set -eu

if [ "$#" -gt 2 ]; then
  echo "用法: $0 [tag-or-version] [repo-root]" >&2
  exit 2
fi

script_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
root="${2:-$script_dir/..}"
if [ ! -d "$root" ]; then
  echo "错误: 仓库目录不存在: $root" >&2
  exit 2
fi
root=$(CDPATH= cd -- "$root" && pwd)
cd "$root"

raw_version="${1:-}"
version=""
case "$raw_version" in
  ""|dev) ;;
  v*) version="${raw_version#v}" ;;
  *) version="$raw_version" ;;
esac
if [ -n "$version" ] && ! printf '%s\n' "$version" | grep -Eq '^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$'; then
  echo "错误: 版本号格式无效: $raw_version（应形如 v0.6.0 或 0.6.0）" >&2
  exit 2
fi

for required in CHANGELOG.md wails.yaml build/windows/info.json scripts/release-notes.sh; do
  if [ ! -f "$required" ]; then
    echo "错误: 缺少必需文件: $required" >&2
    exit 2
  fi
done

if [ -z "$version" ]; then
  version=$(awk '
    { line=$0; sub(/\r$/, "", line) }
    line ~ /^## \[[0-9][0-9]*\.[0-9][0-9]*\.[0-9][0-9]*/ {
      sub(/^## \[/, "", line)
      sub(/\].*$/, "", line)
      print line
      exit
    }
  ' CHANGELOG.md)
  if [ -z "$version" ] || ! printf '%s\n' "$version" | grep -Eq '^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$'; then
    echo "错误: 无法从 CHANGELOG.md 推断有效版本号，请传入 VERSION=vX.Y.Z" >&2
    exit 2
  fi
  echo "未指定版本，使用 CHANGELOG.md 最新版本: $version"
else
  echo "检查发布版本: $version"
fi

errors=0
fail() {
  errors=$((errors + 1))
  printf '  [失败] %s\n' "$1" >&2
}
pass() {
  printf '  [通过] %s\n' "$1"
}

# CHANGELOG.md: heading format, section body, [Unreleased] state and ordering.
meta=$(awk -v ver="$version" '
  {
    line=$0
    sub(/\r$/, "", line)
    if (line == "## [Unreleased]") {
      unrel_count++
      if (unrel_line == 0) unrel_line=NR
      in_unrel=1
      in_ver=0
      next
    }
    if (line ~ /^## \[/) {
      in_unrel=0
      if (in_ver) in_ver=0
      if (first_ver == "") {
        v=line
        sub(/^## \[/, "", v)
        if (sub(/\].*$/, "", v)) first_ver=v
      }
      if (index(line, "## [" ver "]") == 1) {
        ver_count++
        if (ver_line == 0) ver_line=NR
        if (line ~ /^## \[[^]]+\] - [0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]$/) ver_valid=1
        in_ver=1
      }
      next
    }
    if (in_unrel && line ~ /[^ \t]/) unrel_content=1
  }
  END {
    printf "%d|%d|%d|%d|%d|%d|%s\n", unrel_count+0, unrel_line+0, unrel_content+0, ver_count+0, ver_line+0, ver_valid+0, first_ver
  }
' CHANGELOG.md)
IFS='|' read -r unrel_count unrel_line unrel_content ver_count ver_line ver_valid first_ver <<EOF
$meta
EOF

if [ "$unrel_count" -eq 0 ]; then
  fail "CHANGELOG.md 缺少 \`## [Unreleased]\` 小节"
elif [ "$unrel_count" -gt 1 ]; then
  fail "CHANGELOG.md 存在 $unrel_count 个 \`## [Unreleased]\` 小节"
else
  pass "CHANGELOG.md 包含 \`## [Unreleased]\` 小节"
fi
if [ "$unrel_content" -ne 0 ]; then
  fail "CHANGELOG.md 的 [Unreleased] 仍有未归档内容，请移至新的 ## [x.y.z] 小节"
fi

if [ "$ver_count" -eq 0 ]; then
  fail "CHANGELOG.md 缺少 ## [$version] - YYYY-MM-DD 小节"
elif [ "$ver_count" -gt 1 ]; then
  fail "CHANGELOG.md 存在 $ver_count 个 ## [$version] 小节"
elif [ "$ver_valid" -ne 0 ]; then
  pass "CHANGELOG.md 版本标题格式正确（## [$version] - YYYY-MM-DD）"
else
  fail "CHANGELOG.md 的 ## [$version] 标题应形如 ## [$version] - YYYY-MM-DD"
fi
if [ -n "$first_ver" ] && [ "$first_ver" != "$version" ]; then
  fail "CHANGELOG.md 最新版本为 $first_ver，与检查版本 $version 不一致"
fi
if [ "$unrel_count" -gt 0 ] && [ "$ver_count" -gt 0 ] && [ "$unrel_line" -gt "$ver_line" ]; then
  fail "CHANGELOG.md 的 [Unreleased] 应位于版本小节之前"
fi
if [ "$ver_count" -eq 1 ]; then
  if notes=$(sh scripts/release-notes.sh "$version" 2>&1); then
    if [ -z "$(printf '%s' "$notes" | tr -d '[:space:]')" ]; then
      fail "CHANGELOG.md 中 $version 小节内容为空"
    else
      pass "CHANGELOG.md 中 $version 发布说明可提取且内容非空"
    fi
  else
    normalized_notes=$(printf '%s' "$notes" | tr '\n' ' ')
    fail "无法提取 $version 发布说明: $normalized_notes"
  fi
fi

# wails.yaml
yaml_version=$(awk '
  { line=$0; sub(/\r$/, "", line) }
  line == "project:" { in_project=1; next }
  in_project && line ~ /^[^[:space:]#]/ { in_project=0 }
  in_project && line ~ /^[[:space:]]+version:/ {
    v=line
    sub(/^[[:space:]]+version:[[:space:]]*/, "", v)
    sub(/[[:space:]]+#.*$/, "", v)
    gsub(/^[[:space:]]+|[[:space:]]+$/, "", v)
    print v
    exit
  }
' wails.yaml | tr -d "\"'")
if [ -z "$yaml_version" ]; then
  fail "wails.yaml 缺少 project.version"
elif [ "$yaml_version" != "$version" ]; then
  fail "wails.yaml project.version 为 $yaml_version，应为 $version"
else
  pass "wails.yaml project.version = $version"
fi

# build/windows/info.json
info_field() {
  awk -v key="$1" '
    {
      line=$0
      sub(/\r$/, "", line)
      prefix="\"" key "\""
      pos=index(line, prefix)
      if (pos > 0) {
        rest=substr(line, pos + length(prefix))
        if (rest ~ /^[ \t]*:[ \t]*"/) {
          sub(/^[ \t]*:[ \t]*"/, "", rest)
          if (match(rest, /"/)) {
            print substr(rest, 1, RSTART - 1)
            exit
          }
        }
      }
    }
  ' build/windows/info.json
}
for key in file_version product_version ProductVersion; do
  info_version=$(info_field "$key")
  if [ -z "$info_version" ]; then
    fail "build/windows/info.json 缺少 $key"
  elif [ "$info_version" != "$version" ]; then
    fail "build/windows/info.json $key 为 $info_version，应为 $version"
  else
    pass "build/windows/info.json $key = $version"
  fi
done

# Windows syso resources embed ProductVersion as UTF-16LE; catch forgotten `make syso`.
binary_has_utf16le() {
  bin="$1"
  text="$2"
  bytes=$(od -An -tx1 -v "$bin" | awk '{ for (i = 1; i <= NF; i++) printf "%s", $i }')
  wanted=$(printf '%s' "$text" | od -An -tx1 -v | awk '{ for (i = 1; i <= NF; i++) printf "%s00", $i }')
  case "$bytes" in
    *"$wanted"*) return 0 ;;
  esac
  return 1
}
for arch in amd64 arm64; do
  syso="cmd/lambda-gui/wails_windows_${arch}.syso"
  if [ ! -f "$syso" ]; then
    fail "缺少 $syso（请运行 make syso）"
  elif binary_has_utf16le "$syso" "$version"; then
    pass "$syso 内嵌版本 = $version"
  else
    fail "$syso 内嵌版本不是 $version（请运行 make syso 重新生成）"
  fi
done

if [ "$errors" -gt 0 ]; then
  echo "发布检查未通过：版本 $version 共 $errors 项需要修复。" >&2
  exit 1
fi
echo "发布检查通过：版本 $version 的 CHANGELOG、wails.yaml、build/windows/info.json 与 syso 版本一致。"
