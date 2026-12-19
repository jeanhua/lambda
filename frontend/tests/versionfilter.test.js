import test from 'node:test';
import assert from 'node:assert/strict';

import { filterVersions } from '../dist/js/versionfilter.js';

const VERSIONS = [
  { version: '24.16.0', label: 'Node.js 24.16.0 Current', latest: true, releaseDate: '2026-11-25' },
  { version: '22.11.0', label: 'Node.js 22.11.0 LTS', lts: true, releaseDate: '2024-10-29' },
  { version: '20.18.1', label: 'Node.js 20.18.1 LTS', lts: true, releaseDate: '2024-11-20' },
  { version: '18.20.4', label: 'Node.js 18.20.4 LTS', lts: true, releaseDate: '2024-07-08' },
  { version: '19.0.0-nightly', label: 'Node.js nightly', prerelease: true, releaseDate: '2024-01-01' },
];

const versions = (query) => filterVersions(VERSIONS, query).map((v) => v.version);

test('filterVersions returns all versions for an empty query', () => {
  assert.deepEqual(versions(''), VERSIONS.map((v) => v.version));
  assert.deepEqual(versions('   '), VERSIONS.map((v) => v.version));
});

test('filterVersions tolerates non-array input and missing fields', () => {
  assert.deepEqual(filterVersions(null, 'lts'), []);
  assert.deepEqual(filterVersions(undefined, ''), []);
  assert.deepEqual(filterVersions([{}, null, { version: '1.2.3' }], '1.2'), [{ version: '1.2.3' }]);
});

test('filterVersions matches version, label and release date case-insensitively', () => {
  assert.deepEqual(versions('22.11'), ['22.11.0']);
  assert.deepEqual(versions('NIGHTLY'), ['19.0.0-nightly']);
  assert.deepEqual(versions('node.js'), VERSIONS.map((v) => v.version));
  assert.deepEqual(versions('2024-10'), ['22.11.0']);
  assert.deepEqual(versions('2026'), ['24.16.0']);
  assert.deepEqual(versions('current'), ['24.16.0']);
});

test('filterVersions treats numeric queries as version prefixes', () => {
  assert.deepEqual(versions('20'), ['20.18.1']);
  assert.deepEqual(versions('20.18'), ['20.18.1']);
  assert.deepEqual(versions('v20'), ['20.18.1']);
  assert.deepEqual(versions('V24'), ['24.16.0']);
  // Suffix occurrences and release-date years do not match short numeric queries.
  assert.deepEqual(versions('11'), []);
  assert.deepEqual(versions('26'), []);
  // A bare "v" without a digit stays a literal substring match.
  assert.deepEqual(versions('v'), []);
});

test('filterVersions matches tag tokens and combines tokens with AND', () => {
  assert.deepEqual(versions('lts'), ['22.11.0', '20.18.1', '18.20.4']);
  assert.deepEqual(versions('最新'), ['24.16.0']);
  assert.deepEqual(versions('LATEST'), ['24.16.0']);
  assert.deepEqual(versions('预发布'), ['19.0.0-nightly']);
  assert.deepEqual(versions('prerelease'), ['19.0.0-nightly']);
  assert.deepEqual(versions('lts 20'), ['20.18.1']);
  assert.deepEqual(versions('  lts   18  '), ['18.20.4']);
  assert.deepEqual(versions('lts latest'), []);
});

test('filterVersions preserves input order and returns no matches cleanly', () => {
  assert.deepEqual(versions('lts 20'), ['20.18.1']);
  assert.deepEqual(versions('not-a-version'), []);
});
