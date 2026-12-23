package scraper

import (
	"net/url"
	"strconv"
	"testing"
	"time"

	"vintrack-worker/internal/model"
)

func variantMonitor(query, brands string, priceMin, priceMax int) model.Monitor {
	m := model.Monitor{Region: "de", Query: query}
	if brands != "" {
		m.BrandIDs = &brands
	}
	if priceMin > 0 {
		m.PriceMin = &priceMin
	}
	if priceMax > 0 {
		m.PriceMax = &priceMax
	}
	return m
}

func TestEquivalentCatalogURLsKeepTheSearch(t *testing.T) {
	for _, test := range []struct {
		name    string
		monitor model.Monitor
		limit   int
		lowest  float64
		highest float64
	}{
		{"no filters", variantMonitor("", "", 0, 0), 24, 1_000_000, 1_000_023},
		{"text and minimum price", variantMonitor("ralph lauren", "", 10, 0), 24, 1_000_000, 1_000_023},
		{"only a maximum price", variantMonitor("", "", 0, 150), 24, 150, 150.25},
		{"both prices", variantMonitor("", "88", 10, 150), 24, 150, 150.25},
		{"largest maximum in cents", variantMonitor("", "", 0, 99_999), 24, 99_999, 99_999.25},
		{"large maximum price", variantMonitor("", "", 0, 250_000), 24, 250_000, 250_023},
		{"switched off", variantMonitor("nike", "", 10, 150), 1, 0, 0},
	} {
		t.Run(test.name, func(t *testing.T) {
			base := BuildVintedURLForQuery(test.monitor, test.monitor.Query)
			urls := equivalentCatalogURLs(base, test.limit)
			if len(urls) != test.limit || urls[0] != base {
				t.Fatalf("got %d spellings, want %d starting with the original", len(urls), test.limit)
			}
			seen := map[string]bool{base: true}
			bounds := map[float32]bool{}
			for _, raw := range urls[1:] {
				if seen[raw] {
					t.Fatalf("duplicate spelling %s", raw)
				}
				seen[raw] = true
				parsed, err := url.Parse(raw)
				if err != nil {
					t.Fatal(err)
				}
				maximum, err := strconv.ParseFloat(parsed.Query().Get("price_to"), 64)
				if err != nil || maximum <= test.lowest || maximum > test.highest {
					t.Fatalf("upper price bound %v (%v) in %s", maximum, err, raw)
				}
				// Vinted rounds the bound to a 32-bit float before it looks for a
				// stored result, so different text alone is not enough.
				if bounds[float32(maximum)] || float32(maximum) == float32(test.lowest) {
					t.Fatalf("Vinted reads %s like an earlier spelling", raw)
				}
				bounds[float32(maximum)] = true
				if withoutMaximumPrice(t, raw) != withoutMaximumPrice(t, base) {
					t.Fatalf("%s is a different search than %s", raw, base)
				}
			}
		})
	}
}

func withoutMaximumPrice(t *testing.T, raw string) string {
	t.Helper()
	parsed, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	params := parsed.Query()
	params.Del("price_to")
	parsed.RawQuery = params.Encode()
	return parsed.String()
}

func TestWithinMaximumPrice(t *testing.T) {
	items := func() []model.VintedItem {
		return []model.VintedItem{
			{ID: 1, Price: model.VintedPrice{Amount: "149.99"}},
			{ID: 2, Price: model.VintedPrice{Amount: "150.0"}, TotalItemPrice: &model.VintedPrice{Amount: "158.2"}},
			{ID: 3, Price: model.VintedPrice{Amount: "150.01"}},
			{ID: 4, Price: model.VintedPrice{Amount: ""}},
		}
	}
	maximum := 150
	got := withinMaximumPrice(items(), &maximum)
	if len(got) != 3 || got[0].ID != 1 || got[1].ID != 2 || got[2].ID != 4 {
		t.Fatalf("got %v, want listings 1, 2 and 4", got)
	}
	if len(withinMaximumPrice(items(), nil)) != 4 {
		t.Fatal("without a maximum price every listing stays")
	}
}

func TestCatalogVariantsRestLongerThanTheStoredResult(t *testing.T) {
	t.Run("4 spellings", func(t *testing.T) { checkLongestWait(t, 4, 35*time.Second) })
	t.Run("8 spellings", func(t *testing.T) { checkLongestWait(t, 8, 19*time.Second) })
	t.Run("24 spellings", func(t *testing.T) { checkLongestWait(t, 24, 8*time.Second) })
}

func checkLongestWait(t *testing.T, count int, limit time.Duration) {
	t.Helper()
	const storedFor = 120 * time.Second
	variants := newCatalogVariants(BuildVintedURLForQuery(variantMonitor("nike", "", 0, 0), "nike"), count)
	start := time.Date(2026, 12, 22, 21, 0, 0, 0, time.UTC)
	filledAt := map[string]time.Time{}
	lastFresh, worst := start, time.Duration(0)
	for now := start; now.Before(start.Add(20 * time.Minute)); now = now.Add(1500 * time.Millisecond) {
		current, _, _ := variants.at(now)
		if filled, ok := filledAt[current]; ok && now.Sub(filled) < storedFor {
			continue
		}
		filledAt[current] = now
		// The first round starts in the middle of a slot and settles afterwards.
		if gap := now.Sub(lastFresh); now.Sub(start) > 5*time.Minute && gap > worst {
			worst = gap
		}
		lastFresh = now
	}
	if len(filledAt) != count {
		t.Fatalf("used %d spellings, want %d", len(filledAt), count)
	}
	if worst > limit {
		t.Fatalf("longest wait for a fresh result was %s, want at most %s", worst, limit)
	}
}

func TestSameSearchUsesTheSameSpellingAtTheSameTime(t *testing.T) {
	base := BuildVintedURLForQuery(variantMonitor("nike", "", 0, 0), "nike")
	now := time.Now()
	first, firstSlot, _ := newCatalogVariants(base, 4).at(now)
	second, secondSlot, _ := newCatalogVariants(base, 4).at(now)
	if first != second || firstSlot != secondSlot {
		t.Fatal("identical searches must share one fresh result")
	}
}

func TestCatalogCheckInterval(t *testing.T) {
	now := time.Now()
	search := newCatalogVariants(BuildVintedURLForQuery(variantMonitor("nike", "", 0, 0), "nike"), 4)
	_, slot, endsAt := search.at(now)
	single := newCatalogVariants(search.urls[0], 1)
	fast := 1500 * time.Millisecond
	early := endsAt.Add(-20 * time.Second)
	const took = 200 * time.Millisecond
	const margin = took + monitorCycleJitterMS*time.Millisecond
	for _, test := range []struct {
		name       string
		configured time.Duration
		searches   []catalogVariants
		fetched    []int64
		now        time.Time
		want       time.Duration
	}{
		{"slot not fetched yet", fast, []catalogVariants{search}, []int64{slot - 1}, early, fast},
		{"slot fetched", fast, []catalogVariants{search}, []int64{slot}, early, catalogRepeatInterval + margin},
		{"next slot starts soon", fast, []catalogVariants{search}, []int64{slot}, endsAt.Add(-3 * time.Second), 3*time.Second + margin},
		{"no repeat right before the next slot", fast, []catalogVariants{search}, []int64{slot}, endsAt.Add(-5400 * time.Millisecond), 5400*time.Millisecond + margin},
		{"never faster than configured", time.Minute, []catalogVariants{search}, []int64{slot}, early, time.Minute},
		{"another search is still due", fast, []catalogVariants{search, search}, []int64{slot, slot - 1}, early, fast},
		{"single spelling", fast, []catalogVariants{single}, []int64{0}, early, fast},
	} {
		if got := catalogCheckInterval(test.configured, test.searches, test.fetched, test.now.Add(-took), test.now); got != test.want {
			t.Errorf("%s: got %s, want %s", test.name, got, test.want)
		}
	}
}

func TestCatalogBackfillURL(t *testing.T) {
	base := BuildVintedURLForQuery(variantMonitor("nike", "", 0, 0), "nike")
	page := make([]model.VintedItem, 20)
	for index := range page {
		page[index].ID = int64(100 + index)
	}
	seen := func(count int) map[int64]time.Time {
		known := map[int64]time.Time{}
		for _, item := range page[:count] {
			known[item.ID] = time.Now()
		}
		return known
	}
	larger, needed := catalogBackfillURL(base, page, seen(2))
	if !needed {
		t.Fatal("a page of new listings must be backfilled")
	}
	parsed, _ := url.Parse(larger)
	if parsed.Query().Get("per_page") != "96" || catalogBaselineKey(larger) != catalogBaselineKey(base) {
		t.Fatalf("backfill must be the same search with a larger page: %s", larger)
	}
	if _, needed := catalogBackfillURL(base, page[:16], nil); !needed {
		t.Fatal("Vinted returns cut-off pages a few listings short")
	}
	if _, needed := catalogBackfillURL(base, page, seen(8)); needed {
		t.Fatal("a page that reaches known listings needs no backfill")
	}
	if _, needed := catalogBackfillURL(base, page[:7], nil); needed {
		t.Fatal("a short page is complete")
	}
	if _, needed := catalogBackfillURL(larger, page, nil); needed {
		t.Fatal("a large page is not enlarged again")
	}
}

func TestUnseenCatalogItemsRespectsBaselineAndSeen(t *testing.T) {
	now := time.Now()
	seen := map[int64]time.Time{30: now}
	items := []model.VintedItem{{ID: 40}, {ID: 30}, {ID: 5}}
	got := unseenCatalogItems(items, seen, catalogBaseline{itemID: 10}, now)
	if len(got) != 1 || got[0].ID != 40 {
		t.Fatalf("got %v, want only listing 40", got)
	}
	if len(unseenCatalogItems(items, seen, catalogBaseline{itemID: 10}, now)) != 0 {
		t.Fatal("a listing must be returned once")
	}
}

func TestCatalogRefusedChecksEveryAttempt(t *testing.T) {
	for _, status := range []int{403, 429} {
		if !catalogRefused([]catalogFetchAttempt{{status: status}, {status: 200}}) {
			t.Fatalf("a %d must count even if a later attempt succeeded", status)
		}
	}
	if catalogRefused([]catalogFetchAttempt{{status: 0}, {status: 401}, {status: 502}, {status: 200}}) {
		t.Fatal("network, session and server errors are not refusals")
	}
}
