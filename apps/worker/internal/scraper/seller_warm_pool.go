package scraper

import (
	"context"
	"sync"
	"time"
)

const (
	// sellerColdStartPenaltyMS ranks a client without a session behind warmed
	// ones. Its first request also pays for the session warmup, so treating it
	// like an average client sent most lookups through the slowest path.
	sellerColdStartPenaltyMS = 2000
	defaultClientLatencyMS   = 750

	sellerWarmTarget   = 4
	sellerWarmInterval = 10 * time.Second

	// Shared exits hedge later than private ones and within a budget, so a
	// slow pool cannot double its own traffic.
	freeSellerHedgeDelay  = 1500 * time.Millisecond
	freeSellerHedgeRatio  = 0.2
	freeSellerHedgeBurst  = 5
	sellerCacheWriteSlots = 16
)

// hedgeBudget allows a bounded share of secondary requests.
type hedgeBudget struct {
	mu     sync.Mutex
	tokens float64
	ratio  float64
	burst  float64
}

func newHedgeBudget(ratio float64, burst float64) *hedgeBudget {
	return &hedgeBudget{tokens: burst, ratio: ratio, burst: burst}
}

// deposit credits one primary request. A nil budget is unlimited.
func (b *hedgeBudget) deposit() {
	if b == nil {
		return
	}
	b.mu.Lock()
	b.tokens = min(b.burst, b.tokens+b.ratio)
	b.mu.Unlock()
}

func (b *hedgeBudget) take() bool {
	if b == nil {
		return true
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}

// PreferWarmClients makes selection account for the session warmup and learn
// from requests that were abandoned because they were slow.
func (p *ClientPool) PreferWarmClients() {
	p.mu.Lock()
	p.preferWarm = true
	p.mu.Unlock()
}

// noteAbandonedLocked keeps a stalled exit from holding on to an old, fast
// latency score: an abandoned request took at least this long.
func (p *ClientPool) noteAbandonedLocked(state *clientState, latency time.Duration) {
	if elapsed := float64(latency.Milliseconds()); p.preferWarm && elapsed > state.ewmaLatencyMS {
		state.ewmaLatencyMS = elapsed
	}
}

// acquireColdBelow leases an unwarmed client while fewer than target healthy,
// reasonably fast sessions are ready.
func (p *ClientPool) acquireColdBelow(target int) *Client {
	p.mu.Lock()
	now := p.currentTime()
	ready := 0
	excluded := make(map[*Client]bool, len(p.states))
	for _, state := range p.states {
		if !state.client.IsWarm(p.domain) {
			continue
		}
		excluded[state.client] = true
		if !state.retiring && !state.replacing && !state.cooldownUntil.After(now) &&
			state.ewmaLatencyMS < defaultClientLatencyMS+sellerColdStartPenaltyMS {
			ready++
		}
	}
	p.mu.Unlock()
	if ready >= target {
		return nil
	}
	return p.AcquireExcluding(excluded)
}

// Prewarm prepares a few seller sessions in the background so a new item does
// not wait for one. It runs one request at a time, respects the pool's
// admission limits, and never warms more than the missing sessions per interval.
func (s *SellerEnricher) Prewarm() {
	if s == nil || s.pool == nil || s.remoteFetch != nil {
		return
	}
	s.prewarmMu.Lock()
	if s.prewarming || time.Since(s.prewarmedAt) < sellerWarmInterval {
		s.prewarmMu.Unlock()
		return
	}
	s.prewarming = true
	s.prewarmMu.Unlock()

	go func() {
		defer func() {
			s.prewarmMu.Lock()
			s.prewarming = false
			s.prewarmedAt = time.Now()
			s.prewarmMu.Unlock()
		}()
		for range sellerWarmTarget {
			client := s.pool.acquireColdBelow(sellerWarmTarget)
			if client == nil {
				return
			}
			ctx, cancel := context.WithTimeout(context.Background(), sellerEnrichmentTimeout())
			started := time.Now()
			err := client.EnsureWarmContext(ctx, s.domain)
			cancel()
			status := 200
			if err != nil {
				status = 0
			}
			s.pool.Report(client, status, time.Since(started), err)
		}
	}()
}
