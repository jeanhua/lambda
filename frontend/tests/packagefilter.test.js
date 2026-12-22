import test from 'node:test';
import assert from 'node:assert/strict';

import { filterPackages } from '../dist/js/packagefilter.js';

const PACKAGES = [
  { id: 'a', name: 'typescript', manager: 'npm', version: '5.4.0', runtime: 'Node.js 22', path: '/usr/local/lib/node_modules/typescript' },
  { id: 'b', name: 'ripgrep', manager: 'cargo', version: '14.1.0', latestVersion: '15.0.0', outdated: true, provider: 'rust', path: '/home/me/.cargo/bin/rg' },
  { id: 'c', name: 'gopls', manager: 'go', version: '0.16.0', provider: 'go', path: '/home/me/go/bin/gopls' },
  { id: 'd', name: 'black', manager: 'pip', version: '24.4.2', installationId: 'pip3-user', runtime: 'Python 3.12', path: '/home/me/.local/bin/black' },
];

test('filterPackages returns all packages for an empty query', () => {
  assert.deepEqual(filterPackages(PACKAGES, '').map((p) => p.id), ['a', 'b', 'c', 'd']);
  assert.deepEqual(filterPackages(PACKAGES, '   ').map((p) => p.id), ['a', 'b', 'c', 'd']);
  assert.deepEqual(filterPackages(null, 'npm'), []);
  assert.deepEqual(filterPackages(undefined, ''), []);
});

test('filterPackages matches name, manager, version, runtime, path and provider', () => {
  assert.deepEqual(filterPackages(PACKAGES, 'TYPE').map((p) => p.id), ['a']);
  assert.deepEqual(filterPackages(PACKAGES, 'cargo').map((p) => p.id), ['b']);
  assert.deepEqual(filterPackages(PACKAGES, '0.16').map((p) => p.id), ['c']);
  assert.deepEqual(filterPackages(PACKAGES, 'python 3.12').map((p) => p.id), ['d']);
  assert.deepEqual(filterPackages(PACKAGES, '.cargo/bin').map((p) => p.id), ['b']);
  assert.deepEqual(filterPackages(PACKAGES, 'pip3-user').map((p) => p.id), ['d']);
  assert.deepEqual(filterPackages(PACKAGES, 'rust').map((p) => p.id), ['b']);
  assert.deepEqual(filterPackages(PACKAGES, '15.0.0').map((p) => p.id), ['b']);
});

test('filterPackages requires every token to match and does not mutate input', () => {
  assert.deepEqual(filterPackages(PACKAGES, 'npm 5.4').map((p) => p.id), ['a']);
  assert.deepEqual(filterPackages(PACKAGES, 'npm cargo'), []);
  assert.deepEqual(filterPackages(PACKAGES, 'nomatch'), []);
  const result = filterPackages(PACKAGES, '');
  assert.notEqual(result, PACKAGES);
  assert.equal(PACKAGES.length, 4);
});
