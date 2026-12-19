package engine

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jeanhua/lambda/internal/core"
	"github.com/jeanhua/lambda/internal/domain"
)

func TestDepsCacheTtlRefreshInvalidationAndListeners(t *testing.T) {
	ctx := context.Background()
	var scans atomic.Int32
	cacheDir := t.TempDir()
	cachePath := filepath.Join(cacheDir, "data.bin")
	if err := os.WriteFile(cachePath, []byte(strings.Repeat("a", 512)), 0o644); err != nil {
		t.Fatal(err)
	}
	provider := &fakeProvider{id: "fake", name: "Fake"}
	provider.storageFn = func(ctx context.Context, rt *core.Runtime) ([]domain.StorageLocation, error) {
		scans.Add(1)
		return []domain.StorageLocation{{
			Provider: "fake", Kind: "cache", Name: "Fake 缓存",
			Path: cachePath, Cleanable: true, Exists: true, Risk: "low",
		}}, nil
	}
	eng, _, _, _ := newTestEngine(t, provider)
	eng.depsTTL = time.Minute
	now := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	eng.depsNow = func() time.Time { return now }

	var events atomic.Int32
	eng.OnDepsUpdated(func(rep domain.StorageReport) {
		if len(rep.Locations) != 1 {
			t.Errorf("listener report locations = %d, want 1", len(rep.Locations))
		}
		events.Add(1)
	})

	cached, err := eng.DepsScanCached(ctx)
	if err != nil {
		t.Fatalf("DepsScanCached: %v", err)
	}
	if scans.Load() != 1 || len(cached.Locations) != 1 || cached.Locations[0].SizeBytes != 512 {
		t.Fatalf("first scan: scans=%d report=%+v", scans.Load(), cached)
	}

	// A fresh cache is reused even if the underlying files change.
	if err := os.WriteFile(cachePath, []byte(strings.Repeat("b", 1024)), 0o644); err != nil {
		t.Fatal(err)
	}
	again, err := eng.DepsScanCached(ctx)
	if err != nil {
		t.Fatalf("cached DepsScanCached: %v", err)
	}
	if scans.Load() != 1 {
		t.Fatalf("expected cache hit, scans=%d", scans.Load())
	}
	if again.Locations[0].SizeBytes != 512 {
		t.Fatalf("cached size = %d, want 512", again.Locations[0].SizeBytes)
	}

	// Expired cache rescans and sees the new size.
	now = now.Add(2 * time.Minute)
	expired, err := eng.DepsScanCached(ctx)
	if err != nil {
		t.Fatalf("expired DepsScanCached: %v", err)
	}
	if scans.Load() != 2 || expired.Locations[0].SizeBytes != 1024 {
		t.Fatalf("expired scan: scans=%d size=%d", scans.Load(), expired.Locations[0].SizeBytes)
	}

	// Explicit refresh bypasses a still-fresh cache.
	if _, err := eng.RefreshDepsCache(ctx); err != nil {
		t.Fatalf("RefreshDepsCache: %v", err)
	}
	if scans.Load() != 3 {
		t.Fatalf("RefreshDepsCache scans=%d, want 3", scans.Load())
	}

	// Invalidation forces the next cached read to scan.
	eng.InvalidateDepsCache()
	if _, err := eng.DepsScanCached(ctx); err != nil {
		t.Fatalf("DepsScanCached after invalidate: %v", err)
	}
	if scans.Load() != 4 {
		t.Fatalf("after invalidate scans=%d, want 4", scans.Load())
	}

	// Workspace root changes also invalidate artifacts.
	if err := eng.SetWorkspaceRoots(ctx, []string{t.TempDir()}); err != nil {
		t.Fatalf("SetWorkspaceRoots: %v", err)
	}
	if _, err := eng.DepsScanCached(ctx); err != nil {
		t.Fatalf("DepsScanCached after workspace change: %v", err)
	}
	if scans.Load() != 5 {
		t.Fatalf("after workspace change scans=%d, want 5", scans.Load())
	}

	// DepsScan is the unconditional fresh-scan API (CLI) and refreshes the cache.
	if _, err := eng.DepsScan(ctx); err != nil {
		t.Fatalf("DepsScan: %v", err)
	}
	if scans.Load() != 6 {
		t.Fatalf("DepsScan scans=%d, want 6", scans.Load())
	}
	if _, err := eng.DepsScanCached(ctx); err != nil {
		t.Fatalf("DepsScanCached after DepsScan: %v", err)
	}
	if scans.Load() != 6 {
		t.Fatalf("expected cache hit after DepsScan, scans=%d", scans.Load())
	}
	if events.Load() != 6 {
		t.Fatalf("listener events=%d, want 6", events.Load())
	}
}

func TestStartDepsAutoRefresh(t *testing.T) {
	cacheDir := t.TempDir()
	provider := &fakeProvider{id: "auto", name: "Auto"}
	var scans atomic.Int32
	provider.storageFn = func(ctx context.Context, rt *core.Runtime) ([]domain.StorageLocation, error) {
		scans.Add(1)
		return []domain.StorageLocation{{
			Provider: "auto", Kind: "cache", Name: "Auto 缓存",
			Path: cacheDir, Cleanable: true, Exists: true, Risk: "low",
		}}, nil
	}
	eng, _, _, _ := newTestEngine(t, provider)
	eng.depsRefreshInterval = 15 * time.Millisecond
	events := make(chan domain.StorageReport, 16)
	eng.OnDepsUpdated(func(rep domain.StorageReport) {
		select {
		case events <- rep:
		default:
		}
	})

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		eng.StartDepsAutoRefresh(ctx)
		close(done)
	}()

	// Immediate scan plus at least one periodic tick.
	for i := 0; i < 2; i++ {
		select {
		case <-events:
		case <-time.After(3 * time.Second):
			cancel()
			t.Fatalf("timed out waiting for background scan event %d (scans=%d)", i+1, scans.Load())
		}
	}
	cancel()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("StartDepsAutoRefresh did not stop after cancellation")
	}
}
