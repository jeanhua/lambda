// Version list filtering shared by the toolchains page and tests.

const TAG_MATCHERS = {
  lts: (v) => v.lts === true,
  latest: (v) => v.latest === true,
  最新: (v) => v.latest === true,
  pre: (v) => v.prerelease === true,
  prerelease: (v) => v.prerelease === true,
  预发布: (v) => v.prerelease === true,
};

// "20", "20.18", "v20" or "1.100.1": match the start of the version string.
const VERSION_QUERY_RE = /^v?\d+(?:\.\d+)*$/;
// "2026", "2026-11", "2026-11-27": may also match the release date.
const DATE_QUERY_RE = /^\d{4}(?:-\d{1,2}(?:-\d{1,2})?)?$/;

function matchesToken(version, token) {
  const tag = TAG_MATCHERS[token];
  if (tag) return tag(version);

  const versionText = version.version != null ? String(version.version).toLowerCase() : '';
  const labelText = version.label != null ? String(version.label).toLowerCase() : '';
  const releaseDate = version.releaseDate != null ? String(version.releaseDate).toLowerCase() : '';

  if (VERSION_QUERY_RE.test(token)) {
    const term = token.startsWith('v') ? token.slice(1) : token;
    const bareVersion = versionText.startsWith('v') ? versionText.slice(1) : versionText;
    if (bareVersion.startsWith(term)) return true;
    return DATE_QUERY_RE.test(term) && releaseDate.includes(term);
  }

  if (DATE_QUERY_RE.test(token)) {
    return releaseDate.includes(token) || versionText.includes(token) || labelText.includes(token);
  }

  return versionText.includes(token) || labelText.includes(token);
}

/**
 * Filter version options by a whitespace-separated query. All tokens must
 * match; matching is case-insensitive. Numeric tokens such as `20`, `v20` or
 * `1.100.1` match version prefixes (major searches stay focused), date tokens
 * also search release dates, and other tokens match version, label or tags
 * (`lts`, `latest`/`最新`, `pre`/`prerelease`/`预发布`).
 */
export function filterVersions(versions, query) {
  const list = Array.isArray(versions) ? versions : [];
  const q = String(query ?? '').trim().toLowerCase();
  if (!q) return list.slice();

  const tokens = q.split(/\s+/).filter(Boolean);
  return list.filter((version) => {
    if (!version || typeof version !== 'object') return false;
    return tokens.every((token) => matchesToken(version, token));
  });
}
