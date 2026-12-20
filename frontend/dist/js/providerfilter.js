// Pure filtering, grouping and relationship helpers shared by the overview,
// toolchains and config pages. No DOM access, so this module can be tested
// with `node --test`.

import { providerName } from './format.js';
import { t } from './i18n.js';

export const PROVIDER_GROUP_LABELS = {
  toolchain: '语言工具链',
  tool: '构建与包管理工具',
  vcs: '版本控制与 Git 工具',
};

const GROUP_ORDER = ['toolchain', 'tool', 'vcs'];
const TOOL_PROVIDER_IDS = new Set(['maven', 'gradle', 'cmake', 'vcpkg', 'uv']);
const VCS_PROVIDER_IDS = new Set(['git', 'gh', 'git-lfs']);
const ECOSYSTEM_BY_PROVIDER = {
  go: 'go',
  rust: 'rust',
  node: 'node',
  java: 'java',
  python: 'python',
  uv: 'python',
  flutter: 'flutter',
  dotnet: 'dotnet',
  cpp: 'cpp',
  git: 'git',
  gh: 'git',
  'git-lfs': 'git',
};

const ECOSYSTEM_LABELS = {
  go: 'Go',
  rust: 'Rust',
  node: 'Node.js',
  java: 'Java',
  python: 'Python',
  flutter: 'Flutter',
  dotnet: '.NET',
  cpp: 'C/C++',
  git: 'Git',
};

function normalizeQuery(query) {
  return String(query ?? '').trim().toLowerCase();
}

function tokensOf(query) {
  const q = normalizeQuery(query);
  return q ? q.split(/\s+/).filter(Boolean) : [];
}

function matchesTokens(haystack, tokens) {
  if (tokens.length === 0) return true;
  return tokens.every((token) => haystack.includes(token));
}

export function categoryLabel(category) {
  return t(PROVIDER_GROUP_LABELS[category] || String(category || '其他'));
}

/**
 * Resolve the sidebar/overview group for a provider. Providers may declare a
 * category explicitly; known Git tools fall back to "vcs", known build tools
 * to "tool" and everything else to "toolchain" so older payloads keep working.
 */
export function providerCategory(provider) {
  const explicit = provider && typeof provider.category === 'string' ? provider.category.trim() : '';
  if (explicit) return explicit;
  const id = provider && provider.id;
  if (VCS_PROVIDER_IDS.has(id)) return 'vcs';
  return TOOL_PROVIDER_IDS.has(id) ? 'tool' : 'toolchain';
}

export function providerEcosystem(provider) {
  const explicit = provider && typeof provider.ecosystem === 'string' ? provider.ecosystem.trim().toLowerCase() : '';
  if (explicit) return explicit;
  const id = provider && provider.id;
  return ECOSYSTEM_BY_PROVIDER[id] || '';
}

export function ecosystemLabel(ecosystem) {
  const id = String(ecosystem ?? '').trim().toLowerCase();
  return ECOSYSTEM_LABELS[id] || String(ecosystem ?? '');
}

function pushSearchPart(parts, value) {
  if (value == null || value === '') return;
  const raw = String(value);
  parts.push(raw);
  const translated = t(raw);
  if (translated !== raw) parts.push(translated);
}

function providerHaystack(provider) {
  const parts = [];
  pushSearchPart(parts, provider.name);
  pushSearchPart(parts, provider.id);
  pushSearchPart(parts, providerName(provider.id));
  pushSearchPart(parts, provider.description);
  pushSearchPart(parts, provider.category);
  pushSearchPart(parts, categoryLabel(providerCategory(provider)));
  pushSearchPart(parts, provider.ecosystem);
  pushSearchPart(parts, ecosystemLabel(providerEcosystem(provider)));
  return parts.join(' ').toLowerCase();
}

/** Filter providers by a whitespace-separated, case-insensitive query. */
export function filterProviders(providers, query) {
  const list = Array.isArray(providers) ? providers : [];
  const tokens = tokensOf(query);
  if (tokens.length === 0) return list.slice();
  return list.filter((provider) => {
    if (!provider || typeof provider !== 'object') return false;
    return matchesTokens(providerHaystack(provider), tokens);
  });
}

function groupRank(category) {
  const index = GROUP_ORDER.indexOf(category);
  return index === -1 ? GROUP_ORDER.length : index;
}

/**
 * Group providers by category for sidebars and overview cards. Known groups
 * come first in a stable order (toolchains, then tools, then vcs); any
 * additional category added later is preserved after them in input order.
 */
export function groupProviders(providers, query = '') {
  const matched = filterProviders(providers, query);
  const buckets = new Map();
  for (const provider of matched) {
    const category = providerCategory(provider);
    if (!buckets.has(category)) buckets.set(category, []);
    buckets.get(category).push(provider);
  }
  return Array.from(buckets.entries())
    .sort((a, b) => groupRank(a[0]) - groupRank(b[0]))
    .map(([id, items]) => ({ id, label: categoryLabel(id), providers: items }));
}

/** Providers that share the current provider's ecosystem, excluding itself. */
export function relatedProviders(providers, currentId) {
  const list = Array.isArray(providers) ? providers : [];
  const current = list.find((provider) => provider && provider.id === currentId);
  if (!current) return [];
  const ecosystem = providerEcosystem(current);
  if (!ecosystem) return [];
  return list.filter((provider) => provider
    && provider.id !== currentId
    && providerEcosystem(provider) === ecosystem);
}

function targetHaystack(target) {
  const parts = [];
  pushSearchPart(parts, target.name);
  pushSearchPart(parts, target.id);
  pushSearchPart(parts, target.provider);
  pushSearchPart(parts, providerName(target.provider));
  pushSearchPart(parts, target.path);
  pushSearchPart(parts, target.description);
  for (const field of Array.isArray(target.fields) ? target.fields : []) {
    if (!field) continue;
    pushSearchPart(parts, field.label);
    pushSearchPart(parts, field.key);
  }
  for (const preset of Array.isArray(target.presets) ? target.presets : []) {
    if (!preset) continue;
    pushSearchPart(parts, preset.name);
    pushSearchPart(parts, preset.description);
  }
  return parts.join(' ').toLowerCase();
}

/** Filter config targets by name, provider, path, field labels or presets. */
export function filterConfigTargets(targets, query) {
  const list = Array.isArray(targets) ? targets : [];
  const tokens = tokensOf(query);
  if (tokens.length === 0) return list.slice();
  return list.filter((target) => {
    if (!target || typeof target !== 'object') return false;
    return matchesTokens(targetHaystack(target), tokens);
  });
}

/**
 * Group config targets by provider (npm and pnpm both live under Node.js, for
 * example), preserving the order in which providers first appear.
 */
export function groupConfigTargets(targets, query = '') {
  const matched = filterConfigTargets(targets, query);
  const buckets = new Map();
  for (const target of matched) {
    const provider = String(target.provider ?? '').trim();
    const key = provider || '__other__';
    if (!buckets.has(key)) buckets.set(key, []);
    buckets.get(key).push(target);
  }
  return Array.from(buckets.entries()).map(([key, items]) => ({
    id: key === '__other__' ? '' : key,
    label: key === '__other__' ? t('其他') : (providerName(key) || key),
    targets: items,
  }));
}
