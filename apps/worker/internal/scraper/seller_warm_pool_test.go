package scraper

import (
	"context"
	"sync/atomic"
	"testing"
	"time"
)

const warmTestDomain = "www.vinted.de"

func warmTestPool(clients ...*clientState) *ClientPool {
	pool := &ClientPool{states: clients, domain: warmTestDomain, maxInFlight: 1, now: time.Now}
	pool.PreferWarmClients()
	return pool
}

func warmClient() *Client {
	return &Client{warmed: map[string]bool{warmTestDomain: true}}
}

func TestSellerPoolPrefersWarmClientOverColdOne(t *testing.T) {
	warm, cold := warmClient(), &Client{}
	pool := warmTestPool(&clientState{client: cold}, &clientState{client: warm, ewmaLatencyMS: 1200})
	if got := pool.Acquire(nil); got != warm {
		t.Fatal("cold client was chosen although a warm session was ready")
	}
	if got := pool.Acquire(nil); got != cold {
		t.Fatal("cold client must remain available when warm ones are busy")
	}
}

func TestSellerPoolLeavesVerySlowWarmClientForColdOne(t *testing.T) {
	cold := &Client{}
	pool := warmTestPool(&clientState{client: warmClient(), ewmaLatencyMS: 4000}, &clientState{client: cold})
	if got := pool.Acquire(nil); got != cold {
		t.Fatal("pool stayed pinned to a very slow warm client")
	}
}

func TestAbandonedRequestRaisesLatencyScore(t *testing.T) {
	stalled, steady := warmClient(), warmClient()
	pool := warmTestPool(
		&clientState{client: stalled, ewmaLatencyMS: 600},
		&clientState{client: steady, ewmaLatencyMS: 900},
	)
	if pool.Acquire(nil) != stalled {
		t.Fatal("expected the historically faster client first")
	}
	pool.Report(stalled, 0, 1500*time.Millisecond, context.Canceled)
	if pool.Acquire(nil) != steady {
		t.Fatal("stalled client kept its old latency score")
	}
}

func TestPrewarmFillsTargetOneAtATimeAndStops(t *testing.T) {
	var warmups, active, overlap atomic.Int32
	states := make([]*clientState, 10)
	for i := range states {
		states[i] = &clientState{client: &Client{warmUp: func(context.Context, string) error {
			if active.Add(1) > 1 {
				overlap.Add(1)
			}
			time.Sleep(2 * time.Millisecond)
			active.Add(-1)
			warmups.Add(1)
			return nil
		}}}
	}
	enricher := &SellerEnricher{pool: warmTestPool(states...), domain: warmTestDomain}
	for range 20 {
		enricher.Prewarm()
	}
	deadline := time.Now().Add(2 * time.Second)
	for warmups.Load() < sellerWarmTarget && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	time.Sleep(20 * time.Millisecond)
	enricher.Prewarm()
	time.Sleep(20 * time.Millisecond)
	if warmups.Load() != sellerWarmTarget || overlap.Load() != 0 {
		t.Fatalf("warmups=%d overlapping=%d, want %d and 0", warmups.Load(), overlap.Load(), sellerWarmTarget)
	}
	if enricher.pool.acquireColdBelow(sellerWarmTarget) != nil {
		t.Fatal("pool with enough warm sessions leased another cold client")
	}
}

func TestHedgeBudgetBoundsSecondaryRequests(t *testing.T) {
	budget := newHedgeBudget(0.2, 5)
	hedges := 0
	for range 1000 {
		budget.deposit()
		if budget.take() {
			hedges++
		}
	}
	if hedges < 200 || hedges > 206 {
		t.Fatalf("hedges = %d, want the burst plus 20%%", hedges)
	}
	var unlimited *hedgeBudget
	unlimited.deposit()
	if !unlimited.take() {
		t.Fatal("private pools must keep their unrestricted hedge")
	}
}
