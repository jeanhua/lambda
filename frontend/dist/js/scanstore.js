// Shared cache of the latest full scan result. The overview page populates it
// with api.scan() and the toolchains page seeds its per-provider sidebar
// statuses from it, so statuses are known without visiting each provider.

const SCAN_TTL_MS = 5 * 60 * 1000;

let latest = null;
let storedAt = 0;

/** Store a complete ScanResult (from Engine.Scan) as the latest snapshot. */
export function rememberScan(scan) {
  if (!scan || !Array.isArray(scan.providers)) return;
  latest = scan;
  storedAt = Date.now();
}

/** Return the latest full ScanResult, or null when none has been stored. */
export function latestScanResult() {
  return latest;
}

/** True when the stored scan is recent enough to show without refreshing. */
export function isScanFresh() {
  return Boolean(latest) && storedAt > 0 && (Date.now() - storedAt) < SCAN_TTL_MS;
}

/** Mark the stored scan as stale without discarding it for instant display. */
export function markScanStale() {
  storedAt = 0;
}

/** Replace one provider's detection inside the cached full scan. */
export function updateScanDetection(det) {
  if (!latest || !det || !det.provider) return;
  const providers = latest.providers.slice();
  const index = providers.findIndex((item) => item && item.provider === det.provider);
  if (index >= 0) providers[index] = det;
  else providers.push(det);
  latest = { ...latest, providers };
}
