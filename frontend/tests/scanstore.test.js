import test from 'node:test';
import assert from 'node:assert/strict';

import {
  isScanFresh,
  latestScanResult,
  markScanStale,
  rememberScan,
  updateScanDetection,
} from '../dist/js/scanstore.js';

test('scanstore keeps a shared scan snapshot and supports partial updates', () => {
  assert.equal(latestScanResult(), null);
  assert.equal(isScanFresh(), false);

  rememberScan(null);
  rememberScan({ providers: 'bad' });
  assert.equal(latestScanResult(), null);

  const scan = {
    generatedAt: '2026-01-01T00:00:00Z',
    providers: [
      { provider: 'go', found: true },
      { provider: 'rust', found: false },
    ],
  };
  rememberScan(scan);
  assert.equal(latestScanResult(), scan);
  assert.equal(isScanFresh(), true);

  updateScanDetection({ provider: 'rust', found: true });
  assert.deepEqual(latestScanResult().providers.map((d) => [d.provider, d.found]), [['go', true], ['rust', true]]);
  assert.equal(scan.providers[1].found, false, 'original snapshot is not mutated');

  updateScanDetection({ provider: 'node', found: true });
  assert.equal(latestScanResult().providers.length, 3);

  updateScanDetection(null);
  assert.equal(latestScanResult().providers.length, 3);

  markScanStale();
  assert.equal(isScanFresh(), false);
  assert.equal(latestScanResult().providers.length, 3, 'stale snapshot is still readable');
});
