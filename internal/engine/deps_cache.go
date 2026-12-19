package engine

import (
	"context"
	"time"

	"github.com/jeanhua/lambda/internal/domain"
)

const (
	// defaultDepsCacheTTL controls how long a storage/dependency report may be
	// reused before the page-triggered call rescans. The background refresher
	// keeps the cached report newer than this under normal operation.
	defaultDepsCacheTTL = 10 * time.Minute
	// defaultDepsRefreshInterval is the period of the background storage scan
	// started by the GUI. It is intentionally shorter than the cache TTL so a
	// cached report is normally refreshed before it expires.
	defaultDepsRefreshInterval = 5 * time.Minute
	// depsRefreshTimeout bounds a single background scan.
	depsRefreshTimeout = 5 * time.Minute
)

func cloneStorageReport(r domain.StorageReport) domain.StorageReport {
	out := r
	out.Locations = append([]domain.StorageLocation(nil), r.Locations...)
	out.Packages = append([]domain.GlobalPackage(nil), r.Packages...)
	out.Warnings = append([]string(nil), r.Warnings...)
	return out
}

func (e *Engine) depsNowTime() time.Time {
	if e.depsNow != nil {
		return e.depsNow()
	}
	return time.Now()
}

func (e *Engine) depsCacheDuration() time.Duration {
	if e.depsTTL > 0 {
		return e.depsTTL
	}
	return defaultDepsCacheTTL
}

func (e *Engine) cachedDepsReport() (domain.StorageReport, bool) {
	e.depsMu.RLock()
	defer e.depsMu.RUnlock()
	if e.depsCache == nil {
		return domain.StorageReport{}, false
	}
	if e.depsNowTime().Sub(e.depsCachedAt) >= e.depsCacheDuration() {
		return domain.StorageReport{}, false
	}
	return cloneStorageReport(*e.depsCache), true
}

// OnDepsUpdated registers a listener invoked after a storage report finishes
// scanning. The GUI binds it to a Wails event so an open dependency page can
// refresh itself after background scans.
func (e *Engine) OnDepsUpdated(fn func(domain.StorageReport)) {
	if fn == nil {
		return
	}
	e.depsMu.Lock()
	e.depsListeners = append(e.depsListeners, fn)
	e.depsMu.Unlock()
}

// InvalidateDepsCache discards the cached dependency report so the next
// cached read performs a fresh scan.
func (e *Engine) InvalidateDepsCache() {
	e.depsMu.Lock()
	e.depsCache = nil
	e.depsCachedAt = time.Time{}
	e.depsMu.Unlock()
}

func (e *Engine) runDepsScan(ctx context.Context, useCache bool) (domain.StorageReport, error) {
	if useCache {
		if report, ok := e.cachedDepsReport(); ok {
			return report, nil
		}
	}
	e.depsScanMu.Lock()
	if useCache {
		// Another caller (for example the background refresher) may have
		// filled the cache while we waited for the scan lock.
		if report, ok := e.cachedDepsReport(); ok {
			e.depsScanMu.Unlock()
			return report, nil
		}
	}
	report, err := e.scanDeps(ctx)
	if err != nil {
		e.depsScanMu.Unlock()
		return report, err
	}
	cached := cloneStorageReport(report)
	now := e.depsNowTime()
	e.depsMu.Lock()
	e.depsCache = &cached
	e.depsCachedAt = now
	listeners := append([]func(domain.StorageReport){}, e.depsListeners...)
	e.depsMu.Unlock()
	e.depsScanMu.Unlock()
	for _, fn := range listeners {
		fn(cloneStorageReport(report))
	}
	return report, nil
}

// DepsScan always measures storage locations and global packages and refreshes
// the cached report. It is used by the CLI and callers that need an
// unconditional fresh scan.
func (e *Engine) DepsScan(ctx context.Context) (domain.StorageReport, error) {
	return e.runDepsScan(ctx, false)
}

// DepsScanCached returns the cached dependency report when it is still fresh;
// otherwise it scans and caches a new report. This is the GUI page-entry path.
func (e *Engine) DepsScanCached(ctx context.Context) (domain.StorageReport, error) {
	return e.runDepsScan(ctx, true)
}

// RefreshDepsCache forces a fresh dependency scan even when the cached report
// is still valid. It backs the manual "重新扫描" action.
func (e *Engine) RefreshDepsCache(ctx context.Context) (domain.StorageReport, error) {
	return e.runDepsScan(ctx, false)
}

// StartDepsAutoRefresh runs a background storage scan immediately and then at
// the configured interval until ctx is cancelled. It is intended for the
// desktop app so the dependency page usually opens from cache and stays fresh.
func (e *Engine) StartDepsAutoRefresh(ctx context.Context) {
	if ctx == nil {
		ctx = context.Background()
	}
	interval := e.depsRefreshInterval
	if interval <= 0 {
		interval = defaultDepsRefreshInterval
	}
	refresh := func() {
		if ctx.Err() != nil {
			return
		}
		rctx, cancel := context.WithTimeout(ctx, depsRefreshTimeout)
		_, _ = e.RefreshDepsCache(rctx)
		cancel()
	}
	refresh()
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			refresh()
		}
	}
}
