package scraper

import (
	"fmt"
	"testing"
	"time"
)

func TestPruneFreeProxySuccessSeenKeepsFreshEntries(t *testing.T) {
	now := time.Date(2026, time.December, 17, 12, 0, 0, 0, time.UTC)
	seen := make(map[string]time.Time, 5010)
	stale := now.Add(-2*freeProxyRuntimeSuccessInterval - time.Second)
	for i := 0; i < 5000; i++ {
		seen[fmt.Sprintf("de\x00http://stale-%d.example.com:80", i)] = stale
	}
	for i := 0; i < 10; i++ {
		seen[fmt.Sprintf("de\x00http://fresh-%d.example.com:80", i)] = now.Add(-freeProxyRuntimeSuccessInterval / 2)
	}

	pruneFreeProxySuccessSeen(seen, now)

	if len(seen) != 10 {
		t.Fatalf("entries after prune = %d, want 10", len(seen))
	}
	for key, lastSeen := range seen {
		if lastSeen.Equal(stale) {
			t.Fatalf("stale entry %q survived", key)
		}
	}
}

func TestPruneFreeProxySuccessSeenKeepsEntriesInsideTwoIntervals(t *testing.T) {
	now := time.Date(2026, time.December, 17, 12, 0, 0, 0, time.UTC)
	seen := map[string]time.Time{
		"de\x00http://a.example.com:80": now,
		"de\x00http://b.example.com:80": now.Add(-freeProxyRuntimeSuccessInterval),
		"de\x00http://c.example.com:80": now.Add(-2 * freeProxyRuntimeSuccessInterval),
	}
	pruneFreeProxySuccessSeen(seen, now)
	if len(seen) != 3 {
		t.Fatalf("entries after prune = %d, want all 3 kept", len(seen))
	}
}
