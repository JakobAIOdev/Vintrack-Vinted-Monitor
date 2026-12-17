package scraper

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"vintrack-worker/internal/model"
	"vintrack-worker/internal/proxy"
)

func TestWaitWhileProxyUnavailableRefreshesUntilCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	var refreshes atomic.Int32
	done := make(chan struct{})
	go func() {
		defer close(done)
		waitWhileProxyUnavailable(ctx, 5*time.Millisecond, func() { refreshes.Add(1) })
	}()

	deadline := time.Now().Add(time.Second)
	for refreshes.Load() < 2 {
		if time.Now().After(deadline) {
			t.Fatalf("refresh called %d times, want at least 2", refreshes.Load())
		}
		time.Sleep(time.Millisecond)
	}
	select {
	case <-done:
		t.Fatal("wait returned before cancellation")
	default:
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("wait did not return after cancellation")
	}
}

func TestWaitWhileProxyUnavailableReturnsForCancelledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		waitWhileProxyUnavailable(ctx, time.Hour, func() { t.Error("refresh must not run") })
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("wait did not return for an already-cancelled context")
	}
}

type networkFetcherMustNotRun struct {
	t *testing.T
}

func (networkFetcherMustNotRun) Name() string          { return "must-not-run" }
func (networkFetcherMustNotRun) RequiresNetwork() bool { return true }
func (f networkFetcherMustNotRun) FetchCatalog(context.Context, *Client, string, string) ([]model.VintedItem, int, error) {
	f.t.Error("catalog fetch must not run without proxies")
	return nil, 0, nil
}

func TestMonitorTaskWithoutProxiesWaitsAndRecordsOnce(t *testing.T) {
	db, store, monitor := newCatalogBaselineTestMonitor(t, "camera", false)
	engine := &Engine{
		db: store, serverProxy: &proxy.Manager{}, fetcher: networkFetcherMustNotRun{t: t},
		jobsCtx: context.Background(),
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		engine.MonitorTask(ctx, monitor)
	}()

	select {
	case <-done:
		t.Fatal("monitor task returned instead of waiting for proxies")
	case <-time.After(300 * time.Millisecond):
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("monitor task did not stop after cancellation")
	}

	var events int
	if err := db.QueryRow(`SELECT count(*) FROM monitor_events WHERE monitor_id = $1 AND event_type = 'proxy_unavailable'`, monitor.ID).Scan(&events); err != nil {
		t.Fatal(err)
	}
	if events != 1 {
		t.Fatalf("proxy_unavailable events=%d, want exactly 1", events)
	}
}
