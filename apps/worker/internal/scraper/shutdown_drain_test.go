package scraper

import (
	"context"
	"testing"
	"time"

	"vintrack-worker/internal/model"
	"vintrack-worker/internal/proxy"
)

func TestSellerSchedulerDrainPendingAfterRun(t *testing.T) {
	scheduler := NewSellerEnrichmentScheduler(16, 1)
	future := time.Now().Add(time.Hour)
	ctx := context.Background()
	for i := 0; i < 3; i++ {
		scheduler.Submit(ctx, enrichmentJob{item: model.Item{ID: int64(i + 1)}, monitor: model.Monitor{ID: 1}, readyAt: future})
	}
	for i := 0; i < 2; i++ {
		scheduler.Submit(ctx, enrichmentJob{item: model.Item{ID: int64(i + 10)}, monitor: model.Monitor{ID: 1}, readyAt: future, backgroundOnly: true})
	}

	runCtx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		scheduler.Run(runCtx)
	}()
	// Let Run ingest some jobs into its lanes before stopping it.
	time.Sleep(120 * time.Millisecond)
	cancel()
	<-done

	pending := scheduler.DrainPending()
	if len(pending) != 5 {
		t.Fatalf("DrainPending returned %d jobs, want 5", len(pending))
	}
	seen := make(map[int64]bool)
	for _, job := range pending {
		seen[job.item.ID] = true
	}
	for _, id := range []int64{1, 2, 3, 10, 11} {
		if !seen[id] {
			t.Fatalf("job %d missing from drained jobs", id)
		}
	}
	if again := scheduler.DrainPending(); len(again) != 0 {
		t.Fatalf("second drain returned %d jobs", len(again))
	}
}

func TestSellerSchedulerDrainPendingWithCancelledContext(t *testing.T) {
	scheduler := NewSellerEnrichmentScheduler(16, 1)
	future := time.Now().Add(time.Hour)
	for i := 0; i < 3; i++ {
		scheduler.Submit(context.Background(), enrichmentJob{item: model.Item{ID: int64(i + 1)}, readyAt: future})
	}
	for i := 0; i < 2; i++ {
		scheduler.Submit(context.Background(), enrichmentJob{item: model.Item{ID: int64(i + 10)}, readyAt: future, backgroundOnly: true})
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	scheduler.Run(ctx)
	if pending := scheduler.DrainPending(); len(pending) != 5 {
		t.Fatalf("DrainPending returned %d jobs, want 5", len(pending))
	}
}

func TestManagerStopAllAndWait(t *testing.T) {
	stoppable, cancelStoppable := context.WithCancel(context.Background())
	stoppableDone := make(chan struct{})
	go func() {
		<-stoppable.Done()
		close(stoppableDone)
	}()
	stuckDone := make(chan struct{})
	stuckCancelled := make(chan struct{})

	m := &Manager{
		running: map[int]*managedTask{
			1: {cancel: cancelStoppable, done: stoppableDone},
			2: {cancel: func() { close(stuckCancelled) }, done: stuckDone},
		},
		monitorCfg:       map[int]string{1: "a", 2: "b"},
		discoveryRunning: map[string]*managedTask{},
		discoveryCfg:     map[string]string{},
	}

	started := time.Now()
	if m.StopAllAndWait(50 * time.Millisecond) {
		t.Fatal("StopAllAndWait reported success while a task was still running")
	}
	if elapsed := time.Since(started); elapsed > time.Second {
		t.Fatalf("StopAllAndWait ignored its timeout: %s", elapsed)
	}
	select {
	case <-stuckCancelled:
	default:
		t.Fatal("running task was not cancelled")
	}

	close(stuckDone)
	if !m.StopAllAndWait(time.Second) {
		t.Fatal("StopAllAndWait reported failure after all tasks finished")
	}
	if len(m.running) != 0 {
		t.Fatalf("finished tasks were not reaped: %d left", len(m.running))
	}
}

func TestEngineCloseDrainsQueuedClaimedItems(t *testing.T) {
	db, store, monitor := newCatalogBaselineTestMonitor(t, "camera", false)
	jobsCtx, jobsCancel := context.WithCancel(context.Background())
	engine := &Engine{
		db: store, serverProxy: &proxy.Manager{}, fetcher: networkFetcherMustNotRun{t: t},
		jobsCtx: jobsCtx, jobsCancel: jobsCancel,
		enrichmentCacheJobs: make(chan enrichmentJob, 8),
		enrichmentFastJobs:  make(chan enrichmentJob, 8),
		enrichmentScheduler: NewSellerEnrichmentScheduler(8, 1),
	}
	base := time.Now().UnixNano() % 1_000_000_000
	job := func(id int64, strict bool) enrichmentJob {
		return enrichmentJob{
			item: model.Item{
				ID: id, MonitorID: monitor.ID, Title: "Camera", Price: "10 PLN", FoundAt: time.Now(),
			},
			monitor: monitor, proxySource: "server", requireSellerMatch: strict,
		}
	}
	ids := []int64{base + 1, base + 2, base + 3}
	for _, id := range ids {
		engine.enrichmentCacheJobs <- job(id, false)
	}
	strictID := base + 4
	engine.enrichmentCacheJobs <- job(strictID, true)

	engine.Close()
	engine.Close() // idempotent

	for _, id := range ids {
		if !itemRowExists(t, db, id, monitor.ID) {
			t.Fatalf("queued item %d was not persisted on shutdown", id)
		}
	}
	if itemRowExists(t, db, strictID, monitor.ID) {
		t.Fatal("strict queued item must not be persisted on shutdown")
	}
}
