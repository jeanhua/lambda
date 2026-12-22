// Pure filtering helpers for global packages. No DOM access here so the
// module can be unit-tested with `node --test`.

function haystack(pkg) {
  return [
    pkg?.name,
    pkg?.manager,
    pkg?.version,
    pkg?.latestVersion,
    pkg?.runtime,
    pkg?.path,
    pkg?.installationId,
    pkg?.provider,
  ]
    .filter((value) => value != null && value !== '')
    .join(' ')
    .toLowerCase();
}

/**
 * Filter global packages by a case-insensitive query. Whitespace-separated
 * tokens must all match at least one field (name, manager, version, runtime,
 * path, installation id or provider).
 */
export function filterPackages(packages, query) {
  const list = Array.isArray(packages) ? packages : [];
  const tokens = String(query ?? '').trim().toLowerCase().split(/\s+/).filter(Boolean);
  if (tokens.length === 0) return list.slice();
  return list.filter((pkg) => {
    const text = haystack(pkg);
    return tokens.every((token) => text.includes(token));
  });
}
