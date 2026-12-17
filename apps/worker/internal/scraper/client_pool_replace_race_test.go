package scraper

import (
	"sync"
	"testing"
	"time"

	"vintrack-worker/internal/proxy"
)

const (
	replaceRaceProxyA = "http://8.8.8.8:8080"
	replaceRaceProxyB = "http://8.8.4.4:8080"
	replaceRaceProxyC = "http://1.1.1.1:8080"
)

func waitForReplacementDone(t *testing.T, pool *ClientPool, target *clientState) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		pool.mu.Lock()
		replacing := target.replacing
		reserved := len(pool.reserved)
		pool.mu.Unlock()
		if !replacing && reserved == 0 {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("replacement goroutine did not finish")
}

// newReplaceRacePool returns a one-client pool on proxy A with the client in
// flight, plus a hook that runs once under p.mu inside the replacement
// goroutine (reserveReplacementProxy reads the clock under the lock). The hook
// lets a test apply what a concurrent Reconcile does at exactly that point.
func newReplaceRacePool(t *testing.T, onReserve func(p *ClientPool, target *clientState)) (*ClientPool, *proxy.Manager, *Client, *clientState) {
	t.Helper()
	pm := proxy.FromString(replaceRaceProxyA + "\n" + replaceRaceProxyB)
	pool := NewClientPoolWithTimeout(pm, "www.vinted.de", 1, nil, time.Second)
	if pool.Size() != 1 {
		t.Fatalf("pool size = %d, want 1", pool.Size())
	}
	old := pool.Acquire(nil)
	if old == nil || old.ProxyURL == "" {
		t.Fatal("expected a proxied client")
	}
	pool.mu.Lock()
	target := pool.findState(old)
	pool.mu.Unlock()

	var once sync.Once
	pool.now = func() time.Time {
		// Called with pool.mu held.
		if target.replacing {
			once.Do(func() { onReserve(pool, target) })
		}
		return time.Now()
	}
	return pool, pm, old, target
}

func TestClientPoolReplaceDoesNotSwapIntoRetiringState(t *testing.T) {
	pool, pm, old, target := newReplaceRacePool(t, func(p *ClientPool, target *clientState) {
		// Reconcile with the client in flight: retire, keep the state.
		target.retiring = true
		target.replacing = false
	})
	pool.Replace(old)
	waitForReplacementDone(t, pool, target)

	pool.mu.Lock()
	if !pool.hasStateLocked(target) || target.client != old {
		pool.mu.Unlock()
		t.Fatal("retiring state must keep its old client so its Report can remove it")
	}
	pool.mu.Unlock()

	pool.Report(old, 200, 10*time.Millisecond, nil)
	pool.mu.Lock()
	remaining := len(pool.states)
	pool.mu.Unlock()
	if remaining != 0 {
		t.Fatalf("retiring state was not removed after its final Report: %d states", remaining)
	}

	// The retired proxy must not stay excluded from refills.
	pm.ReplaceFromString(old.ProxyURL)
	pool.EnsureSize(1)
	if pool.Size() != 1 {
		t.Fatalf("pool size after EnsureSize = %d, want 1", pool.Size())
	}
	if client := pool.Acquire(nil); client == nil || client.ProxyURL != old.ProxyURL {
		t.Fatal("refill did not reuse the allowed proxy")
	}
}

func TestClientPoolReplaceDoesNotOrphanIntoRemovedState(t *testing.T) {
	pool, _, old, target := newReplaceRacePool(t, func(p *ClientPool, target *clientState) {
		target.retiring = true
		target.replacing = false
		p.removeStateLocked(target)
	})
	pool.Replace(old)
	waitForReplacementDone(t, pool, target)

	pool.mu.Lock()
	defer pool.mu.Unlock()
	if pool.hasStateLocked(target) || len(pool.states) != 0 {
		t.Fatalf("removed state was resurrected: %d states", len(pool.states))
	}
	if target.client != old {
		t.Fatal("removed state received the replacement client")
	}
}

// TestClientPoolReplaceRacesReconcile exercises the real interleaving; run
// with -race -count=50 to vary the ordering.
func TestClientPoolReplaceRacesReconcile(t *testing.T) {
	pm := proxy.FromString(replaceRaceProxyA + "\n" + replaceRaceProxyB)
	pool := NewClientPoolWithTimeout(pm, "www.vinted.de", 1, nil, time.Second)
	old := pool.Acquire(nil)
	if old == nil {
		t.Fatal("expected a client")
	}
	pool.mu.Lock()
	target := pool.findState(old)
	pool.mu.Unlock()

	pool.Replace(old)
	pm.ReplaceFromString(replaceRaceProxyC)
	pool.Reconcile(1)
	waitForReplacementDone(t, pool, target)
	pool.Report(old, 200, 10*time.Millisecond, nil)

	pool.mu.Lock()
	for _, state := range pool.states {
		if state.retiring {
			pool.mu.Unlock()
			t.Fatal("a retiring state was stranded")
		}
		if state.client.ProxyURL != replaceRaceProxyC {
			pool.mu.Unlock()
			t.Fatalf("disallowed proxy %s survived Reconcile", state.client.ProxyURL)
		}
	}
	pool.mu.Unlock()

	pool.EnsureSize(1)
	if pool.Size() != 1 {
		t.Fatalf("pool size = %d, want 1", pool.Size())
	}
}
