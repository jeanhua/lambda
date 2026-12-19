#!/usr/bin/env sh
# Extract release notes for a version from CHANGELOG.md.
# Usage: scripts/release-notes.sh <tag-or-version> [path/to/CHANGELOG.md]
set -eu

if [ "$#" -lt 1 ] || [ "$#" -gt 2 ]; then
  echo "用法: $0 <tag-or-version> [CHANGELOG.md]" >&2
  exit 2
fi

tag="$1"
version="${tag#v}"
changelog="${2:-CHANGELOG.md}"

if [ ! -f "$changelog" ]; then
  echo "错误: 找不到变更日志文件: $changelog" >&2
  exit 1
fi

if ! printf '%s\n' "$version" | grep -Eq '^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$'; then
  echo "错误: 版本号格式无效: $tag（应形如 v0.1.0 或 v0.2.0-beta.1）" >&2
  exit 1
fi

notes=$(
  awk -v ver="$version" '
    BEGIN { found = 0; inside = 0 }
    {
      line = $0
      sub(/\r$/, "", line)
      if (index(line, "## [" ver "]") == 1) {
        inside = 1
        found = 1
        header = 1
        next
      }
      if (inside && index(line, "## [") == 1) {
        inside = 0
        exit
      }
      if (inside && line ~ /^\[[^]]+\]: /) {
        inside = 0
        exit
      }
      if (inside) {
        print line
      }
    }
    END {
      if (!found) {
        exit 3
      }
    }
  ' "$changelog"
) || {
  echo "错误: 在 $changelog 中找不到版本 $version 的条目（需要标题 '## [$version] - YYYY-MM-DD'）" >&2
  exit 1
}

# Trim leading and trailing blank lines while keeping internal formatting.
notes=$(
  printf '%s\n' "$notes" | awk '
    { lines[NR] = $0; if ($0 ~ /[^ \t\r]/) { if (!first) { first = NR } ; last = NR } }
    END { for (i = first; i <= last; i++) print lines[i] }
  '
)

if [ -z "$(printf '%s' "$notes" | tr -d '[:space:]')" ]; then
  echo "错误: $changelog 中版本 $version 的条目为空" >&2
  exit 1
fi

printf '%s\n' "$notes"
