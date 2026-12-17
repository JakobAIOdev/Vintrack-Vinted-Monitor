package scraper

import (
	"context"
	"runtime"
	"strings"
	"testing"
	"time"

	"vintrack-worker/internal/model"
)

type blockingCatalogFetcher struct {
	started chan struct{}
	release chan struct{}
	done    chan struct{}
}

func (*blockingCatalogFetcher) Name() string          { return "blocking-test" }
func (*blockingCatalogFetcher) RequiresNetwork() bool { return false }
func (f *blockingCatalogFetcher) FetchCatalog(context.Context, *Client, string, string) ([]model.VintedItem, int, error) {
	close(f.started)
	<-f.release
	defer close(f.done)
	return nil, 200, nil
}

func hedgedAttemptGoroutines() int {
	buf := make([]byte, 1<<20)
	n := runtime.Stack(buf, true)
	return strings.Count(string(buf[:n]), "fetchCatalogHedgedWithPrimary.func")
}

func TestFetchCatalogHedgedAdmittedPrimaryOnDrainedPoolDoesNotLeak(t *testing.T) {
	fetcher := &blockingCatalogFetcher{
		started: make(chan struct{}),
		release: make(chan struct{}),
		done:    make(chan struct{}),
	}
	e := &Engine{fetcher: fetcher}
	// A pool drained by Reconcile after the primary was admitted reports size 0.
	pool := &ClientPool{quarantineAfter: 3, sharedAdmission: &sharedProxyAdmission{}}
	if pool.Size() != 0 {
		t.Fatalf("expected drained pool, size=%d", pool.Size())
	}
	primary := &Client{ProxyURL: "http://198.18.3.20:8080"}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	result := e.fetchCatalogHedgedWithPrimary(ctx, pool, "https://example.invalid/catalog", "example.invalid", time.Millisecond, true, primary)
	if result.err == nil {
		t.Fatalf("expected context error, got %+v", result)
	}
	<-fetcher.started
	close(fetcher.release)
	select {
	case <-fetcher.done:
	case <-time.After(time.Second):
		t.Fatal("fetcher did not finish")
	}

	deadline := time.Now().Add(time.Second)
	for hedgedAttemptGoroutines() > 0 {
		if time.Now().After(deadline) {
			t.Fatal("attempt goroutine is still blocked sending its result")
		}
		time.Sleep(5 * time.Millisecond)
	}
}
