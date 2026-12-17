package scraper

import (
	"testing"
	"time"

	"vintrack-worker/internal/proxy"
)

func TestClientPoolRequireProxyDropsDirectClient(t *testing.T) {
	pm := proxy.FromString("")
	pool := NewClientPoolWithTimeout(pm, "www.vinted.de", 4, nil, time.Second)
	if pool.Size() != 1 {
		t.Fatalf("empty-manager pool size = %d, want one direct client", pool.Size())
	}
	direct := pool.Acquire(nil)
	if direct == nil || direct.ProxyURL != "" {
		t.Fatal("expected the historical direct client before RequireProxy")
	}
	pool.Report(direct, 200, time.Millisecond, nil)

	pool.RequireProxy()
	if pool.Size() != 0 {
		t.Fatalf("pool size after RequireProxy = %d, want 0", pool.Size())
	}
	if client := pool.AcquireExcluding(nil); client != nil {
		t.Fatal("fail-closed pool handed out a client")
	}

	pm.ReplaceFromString("http://8.8.8.8:8080\nhttp://8.8.4.4:8080")
	pool.Reconcile(2)
	if pool.Size() != 2 {
		t.Fatalf("pool size after Reconcile = %d, want 2", pool.Size())
	}
	pool.mu.Lock()
	defer pool.mu.Unlock()
	for _, state := range pool.states {
		if state.client.ProxyURL == "" {
			t.Fatal("pool still holds a direct client")
		}
	}
}

func TestClientPoolRequireProxyRetiresInFlightDirectClient(t *testing.T) {
	pool := NewClientPoolWithTimeout(proxy.FromString(""), "www.vinted.de", 1, nil, time.Second)
	direct := pool.Acquire(nil)
	if direct == nil {
		t.Fatal("expected a direct client")
	}
	pool.RequireProxy()
	if pool.Size() != 0 {
		t.Fatalf("available size = %d, want 0", pool.Size())
	}
	pool.mu.Lock()
	kept := len(pool.states)
	pool.mu.Unlock()
	if kept != 1 {
		t.Fatalf("in-flight direct state count = %d, want 1 retiring", kept)
	}
	pool.Report(direct, 200, time.Millisecond, nil)
	pool.mu.Lock()
	kept = len(pool.states)
	pool.mu.Unlock()
	if kept != 0 {
		t.Fatalf("retiring direct state not removed after Report: %d", kept)
	}
}

func TestEngineFreePoolCreatedFromEmptyManagerFailsClosed(t *testing.T) {
	e := &Engine{pools: make(map[string]*ClientPool)}
	pool := e.GetOrCreatePoolSizedWithTimeout(proxy.FromString(""), "www.vinted.de", "free:de", nil, "free", 4, time.Second)
	if pool.Size() != 0 {
		t.Fatalf("free pool size = %d, want 0 (no direct client)", pool.Size())
	}

	private := e.GetOrCreatePoolSizedWithTimeout(proxy.FromString(""), "www.vinted.de", "server", nil, "server", 4, time.Second)
	if private.Size() != 1 {
		t.Fatalf("non-free pool size = %d, want unchanged direct client", private.Size())
	}
}

func TestEngineFreeEnricherCreatedFromEmptyManagerFailsClosed(t *testing.T) {
	e := &Engine{enrichers: make(map[string]*SellerEnricher)}
	enricher := e.GetOrCreateEnricher(proxy.FromString(""), "www.vinted.de", "free:de", nil, "free")
	if enricher.pool.Size() != 0 {
		t.Fatalf("free enricher pool size = %d, want 0", enricher.pool.Size())
	}
}
