import test from 'node:test';
import assert from 'node:assert/strict';

import {
  categoryLabel,
  ecosystemLabel,
  filterConfigTargets,
  filterProviders,
  groupConfigTargets,
  groupProviders,
  providerCategory,
  providerEcosystem,
  relatedProviders,
} from '../dist/js/providerfilter.js';

const PROVIDERS = [
  { id: 'go', name: 'Go', description: 'Go 工具链', category: 'toolchain', ecosystem: 'go' },
  { id: 'rust', name: 'Rust', description: 'Rust 工具链', category: 'toolchain', ecosystem: 'rust' },
  { id: 'node', name: 'Node.js', description: 'Node.js 运行时', category: 'toolchain', ecosystem: 'node' },
  { id: 'java', name: 'Java', description: 'JDK 管理', category: 'toolchain', ecosystem: 'java' },
  { id: 'cpp', name: 'C/C++', description: 'C/C++ 编译器', category: 'toolchain', ecosystem: 'cpp' },
  { id: 'maven', name: 'Apache Maven', description: 'Java 构建工具', category: 'tool', ecosystem: 'java' },
  { id: 'gradle', name: 'Gradle', description: 'Java 构建工具与镜像配置', category: 'tool', ecosystem: 'java' },
  { id: 'cmake', name: 'CMake', description: '跨平台构建工具', category: 'tool', ecosystem: 'cpp' },
  { id: 'vcpkg', name: 'vcpkg', description: 'C/C++ 包管理器', category: 'tool', ecosystem: 'cpp' },
  { id: 'git', name: 'Git', description: 'Git 版本控制工具', category: 'vcs', ecosystem: 'git' },
  { id: 'gh', name: 'GitHub CLI', description: 'GitHub 命令行工具', category: 'vcs', ecosystem: 'git' },
  { id: 'git-lfs', name: 'Git LFS', description: 'Git 大文件存储扩展', category: 'vcs', ecosystem: 'git' },
];

const ids = (list) => list.map((item) => item.id);

test('providerCategory and categoryLabel honor explicit and legacy categories', () => {
  assert.equal(providerCategory({ id: 'maven' }), 'tool');
  assert.equal(providerCategory({ id: 'git' }), 'vcs');
  assert.equal(providerCategory({ id: 'gh' }), 'vcs');
  assert.equal(providerCategory({ id: 'go' }), 'toolchain');
  assert.equal(providerCategory({ id: 'uv' }), 'tool');
  assert.equal(providerCategory({ id: 'go', category: 'tool' }), 'tool');
  assert.equal(providerCategory({ id: 'docker', category: 'container' }), 'container');
  assert.equal(categoryLabel('toolchain'), '语言工具链');
  assert.equal(categoryLabel('tool'), '构建与包管理工具');
  assert.equal(categoryLabel('vcs'), '版本控制与 Git 工具');
  assert.equal(categoryLabel('container'), 'container');
  assert.equal(categoryLabel(''), '其他');
});

test('providerEcosystem and ecosystemLabel fall back for legacy payloads', () => {
  assert.equal(providerEcosystem({ id: 'maven' }), '');
  assert.equal(providerEcosystem({ id: 'maven', ecosystem: 'Java' }), 'java');
  assert.equal(providerEcosystem({ id: 'cpp' }), 'cpp');
  assert.equal(providerEcosystem({ id: 'uv' }), 'python');
  assert.equal(providerEcosystem({ id: 'flutter' }), 'flutter');
  assert.equal(providerEcosystem({ id: 'git' }), 'git');
  assert.equal(providerEcosystem({ id: 'gh' }), 'git');
  assert.equal(providerEcosystem({ id: 'git-lfs' }), 'git');
  assert.equal(ecosystemLabel('java'), 'Java');
  assert.equal(ecosystemLabel('cpp'), 'C/C++');
  assert.equal(ecosystemLabel('flutter'), 'Flutter');
  assert.equal(ecosystemLabel('git'), 'Git');
  assert.equal(ecosystemLabel('zig'), 'zig');
  assert.equal(ecosystemLabel(''), '');
});

test('filterProviders matches names, ids, descriptions, ecosystems and category labels', () => {
  assert.deepEqual(ids(filterProviders(PROVIDERS, '')), ids(PROVIDERS));
  assert.deepEqual(ids(filterProviders(PROVIDERS, '   ')), ids(PROVIDERS));
  assert.deepEqual(ids(filterProviders(PROVIDERS, 'MAVEN')), ['maven']);
  assert.deepEqual(ids(filterProviders(PROVIDERS, '构建')), ['maven', 'gradle', 'cmake', 'vcpkg']);
  assert.deepEqual(ids(filterProviders(PROVIDERS, 'java 构建')), ['maven', 'gradle']);
  assert.deepEqual(ids(filterProviders(PROVIDERS, 'c/c++')), ['cpp', 'cmake', 'vcpkg']);
  assert.deepEqual(ids(filterProviders(PROVIDERS, '包管理')), ['maven', 'gradle', 'cmake', 'vcpkg']);
  assert.deepEqual(ids(filterProviders(PROVIDERS, '版本控制')), ['git', 'gh', 'git-lfs']);
  assert.deepEqual(ids(filterProviders(PROVIDERS, 'git')), ['git', 'gh', 'git-lfs']);
  assert.deepEqual(ids(filterProviders(PROVIDERS, 'github')), ['gh']);
  assert.deepEqual(ids(filterProviders(PROVIDERS, '不存在')), []);
  assert.deepEqual(filterProviders(null, 'x'), []);
  assert.deepEqual(filterProviders([null, { id: 'go', name: 'Go' }], 'go'), [{ id: 'go', name: 'Go' }]);
});

test('groupProviders keeps known groups first and preserves later categories', () => {
  const groups = groupProviders(PROVIDERS, '');
  assert.deepEqual(groups.map((g) => g.id), ['toolchain', 'tool', 'vcs']);
  assert.deepEqual(groups.map((g) => g.label), ['语言工具链', '构建与包管理工具', '版本控制与 Git 工具']);
  assert.deepEqual(ids(groups[0].providers), ['go', 'rust', 'node', 'java', 'cpp']);
  assert.deepEqual(ids(groups[1].providers), ['maven', 'gradle', 'cmake', 'vcpkg']);
  assert.deepEqual(ids(groups[2].providers), ['git', 'gh', 'git-lfs']);

  const mixed = PROVIDERS.map((p) => ({ ...p, category: p.id === 'maven' ? 'container' : p.category }));
  assert.deepEqual(groupProviders(mixed, '').map((g) => g.id), ['toolchain', 'tool', 'vcs', 'container']);
  assert.deepEqual(groupProviders(PROVIDERS, 'java').map((g) => g.id), ['toolchain', 'tool']);
  assert.deepEqual(ids(groupProviders(PROVIDERS, 'java')[0].providers), ['java']);
  assert.deepEqual(ids(groupProviders(PROVIDERS, 'java')[1].providers), ['maven', 'gradle']);
  assert.deepEqual(groupProviders(PROVIDERS, 'git').map((g) => g.id), ['vcs']);
  assert.deepEqual(groupProviders(PROVIDERS, '不存在'), []);
});

test('relatedProviders returns same-ecosystem siblings without the current one', () => {
  assert.deepEqual(ids(relatedProviders(PROVIDERS, 'java')), ['maven', 'gradle']);
  assert.deepEqual(ids(relatedProviders(PROVIDERS, 'maven')), ['java', 'gradle']);
  assert.deepEqual(ids(relatedProviders(PROVIDERS, 'cpp')), ['cmake', 'vcpkg']);
  assert.deepEqual(ids(relatedProviders(PROVIDERS, 'cmake')), ['cpp', 'vcpkg']);
  assert.deepEqual(ids(relatedProviders(PROVIDERS, 'git')), ['gh', 'git-lfs']);
  assert.deepEqual(ids(relatedProviders(PROVIDERS, 'gh')), ['git', 'git-lfs']);
  assert.deepEqual(ids(relatedProviders(PROVIDERS, 'git-lfs')), ['git', 'gh']);
  assert.deepEqual(relatedProviders(PROVIDERS, 'node'), []);
  assert.deepEqual(relatedProviders(PROVIDERS, 'missing'), []);
  assert.deepEqual(relatedProviders(null, 'java'), []);
  // Legacy payloads without category/ecosystem still resolve by id.
  assert.deepEqual(ids(relatedProviders([{ id: 'java' }, { id: 'maven' }], 'java')), []);
  assert.deepEqual(ids(relatedProviders([{ id: 'git' }, { id: 'gh' }], 'git')), ['gh']);
});

const TARGETS = [
  { id: 'node.registry', name: 'npm 镜像', provider: 'node', path: 'C:/Users/u/.npmrc', fields: [{ key: 'registry', label: '镜像地址' }] },
  { id: 'node.yarnrc', name: 'Yarn 镜像', provider: 'node' },
  { id: 'pnpm.registry', name: 'pnpm 镜像', provider: 'node', path: 'C:/Users/u/AppData/Local/pnpm/config/config.yaml', fields: [{ key: 'registry', label: '镜像地址' }] },
  { id: 'gradle.init', name: 'Gradle 镜像', provider: 'gradle', fields: [{ key: 'mirrorUrl', label: 'Maven 镜像地址' }] },
  { id: 'go.env', name: 'Go 环境', provider: 'go', fields: [{ key: 'GOPROXY', label: '模块代理' }] },
  { id: 'custom', name: '自定义', provider: '' },
];

test('filterConfigTargets searches names, providers, paths, fields and presets', () => {
  assert.deepEqual(ids(filterConfigTargets(TARGETS, '')), ids(TARGETS));
  assert.deepEqual(ids(filterConfigTargets(TARGETS, 'pnpm')), ['pnpm.registry']);
  assert.deepEqual(ids(filterConfigTargets(TARGETS, 'NODE')), ['node.registry', 'node.yarnrc', 'pnpm.registry']);
  assert.deepEqual(ids(filterConfigTargets(TARGETS, 'gradle')), ['gradle.init']);
  assert.deepEqual(ids(filterConfigTargets(TARGETS, '代理')), ['go.env']);
  assert.deepEqual(ids(filterConfigTargets(TARGETS, '镜像地址')), ['node.registry', 'pnpm.registry', 'gradle.init']);
  assert.deepEqual(ids(filterConfigTargets(TARGETS, 'appdata pnpm')), ['pnpm.registry']);
  assert.deepEqual(filterConfigTargets(TARGETS, '不存在'), []);
  assert.deepEqual(filterConfigTargets(null, 'x'), []);
});

test('groupConfigTargets groups by provider and falls back for unknown providers', () => {
  const groups = groupConfigTargets(TARGETS, '');
  assert.deepEqual(groups.map((g) => g.id), ['node', 'gradle', 'go', '']);
  assert.deepEqual(groups.map((g) => g.label), ['Node.js', 'Gradle', 'Go', '其他']);
  assert.deepEqual(ids(groups[0].targets), ['node.registry', 'node.yarnrc', 'pnpm.registry']);
  const pnpmGroups = groupConfigTargets(TARGETS, 'pnpm');
  assert.equal(pnpmGroups.length, 1);
  assert.deepEqual(ids(pnpmGroups[0].targets), ['pnpm.registry']);
  assert.deepEqual(groupConfigTargets(TARGETS, '不存在'), []);
});
