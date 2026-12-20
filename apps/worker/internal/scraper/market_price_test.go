package scraper

import (
	"fmt"
	"testing"
	"time"

	"vintrack-worker/internal/model"
)

func marketTestItem(id int64, amount string, brand string, size string, condition string) model.VintedItem {
	return model.VintedItem{
		ID:         id,
		Title:      fmt.Sprintf("Listing %d", id),
		Price:      model.VintedPrice{Amount: amount, Currency: "EUR"},
		BrandTitle: brand,
		SizeTitle:  size,
		Condition:  condition,
	}
}

func marketTestMonitor(id int, query string) model.Monitor {
	return model.Monitor{ID: id, Region: "de", Query: query}
}

func TestMarketEstimatePrefersSimilarListings(t *testing.T) {
	book := newMarketBook()
	window := book.acquire(marketTestMonitor(1, "nike dunk"))
	now := time.Now()
	var items []model.VintedItem
	// Eight similar listings: 40.00 .. 75.00 EUR.
	for index := 0; index < 8; index++ {
		items = append(items, marketTestItem(int64(100+index), fmt.Sprintf("%d.0", 40+index*5), "Nike", "42", "Very good"))
	}
	// Other sizes of the same brand are far more expensive.
	for index := 0; index < 4; index++ {
		items = append(items, marketTestItem(int64(200+index), "300.0", " nike ", "44", "very  good"))
	}
	book.observe(window, items, now)

	estimate := book.estimate(1, marketTestItem(999, "20.0", "NIKE", "42", "Very good"), now)
	if estimate == nil {
		t.Fatal("expected an estimate")
	}
	if estimate.Scope != model.MarketScopeSimilar || estimate.SampleSize != 8 {
		t.Fatalf("scope/sample = %s/%d, want similar/8", estimate.Scope, estimate.SampleSize)
	}
	// Median of 40,45,...,75 is (55+60)/2.
	if estimate.MedianMinor != 5750 || estimate.P25Minor != 4500 || estimate.P75Minor != 6500 {
		t.Fatalf("median/p25/p75 = %d/%d/%d", estimate.MedianMinor, estimate.P25Minor, estimate.P75Minor)
	}
}

func TestMarketEstimateFallsBackToBrandThenSearch(t *testing.T) {
	book := newMarketBook()
	window := book.acquire(marketTestMonitor(1, "jacket"))
	now := time.Now()
	var items []model.VintedItem
	for index := 0; index < 10; index++ {
		items = append(items, marketTestItem(int64(index+1), "50.0", "Carhartt", fmt.Sprintf("S%d", index), "Good"))
	}
	book.observe(window, items, now)
	if estimate := book.estimate(1, marketTestItem(999, "10.0", "Carhartt", "M", "Good"), now); estimate == nil || estimate.Scope != model.MarketScopeBrand {
		t.Fatalf("estimate = %+v, want brand scope", estimate)
	}
	// Unknown brand: ten listings are not enough for the search scope yet.
	if estimate := book.estimate(1, marketTestItem(999, "10.0", "", "M", "Good"), now); estimate != nil {
		t.Fatalf("estimate = %+v, want none below the search minimum", estimate)
	}
	for index := 0; index < 5; index++ {
		items = append(items, marketTestItem(int64(50+index), "20.0", "Zara", "M", "Good"))
	}
	book.observe(window, items, now)
	estimate := book.estimate(1, marketTestItem(999, "10.0", "", "M", "Good"), now)
	if estimate == nil || estimate.Scope != model.MarketScopeSearch || estimate.SampleSize != 15 {
		t.Fatalf("estimate = %+v, want search scope over 15 listings", estimate)
	}
}

func TestMarketEstimateSkipsSearchScopeForMultiQueryMonitors(t *testing.T) {
	book := newMarketBook()
	window := book.acquire(marketTestMonitor(1, "nike dunk, ps5"))
	now := time.Now()
	var items []model.VintedItem
	for index := 0; index < 30; index++ {
		items = append(items, marketTestItem(int64(index+1), "50.0", "", "", ""))
	}
	book.observe(window, items, now)
	if estimate := book.estimate(1, marketTestItem(999, "10.0", "", "", ""), now); estimate != nil {
		t.Fatalf("estimate = %+v, want none for a mixed multi-query window", estimate)
	}
}

func TestMarketEstimateExcludesTheItemAndForeignCurrencies(t *testing.T) {
	book := newMarketBook()
	window := book.acquire(marketTestMonitor(1, "dunk"))
	now := time.Now()
	var items []model.VintedItem
	for index := 0; index < 8; index++ {
		items = append(items, marketTestItem(int64(index+1), "50.0", "Nike", "42", "Good"))
	}
	foreign := marketTestItem(500, "1.0", "Nike", "42", "Good")
	foreign.Price.Currency = "PLN"
	unparsable := marketTestItem(501, "free", "Nike", "42", "Good")
	book.observe(window, append(items, foreign, unparsable), now)

	// The listing itself is one of the eight; the seven others are below
	// every scope's minimum.
	if estimate := book.estimate(1, items[0], now); estimate != nil {
		t.Fatalf("estimate = %+v, want none from seven other listings", estimate)
	}
	if estimate := book.estimate(1, marketTestItem(999, "20.0", "Nike", "42", "Good"), now); estimate == nil || estimate.SampleSize != 8 || estimate.MedianMinor != 5000 {
		t.Fatalf("estimate = %+v, want eight EUR listings at 50.00", estimate)
	}
}

func TestMarketWindowStaysBoundedAndDropsStaleSamples(t *testing.T) {
	book := newMarketBook()
	window := book.acquire(marketTestMonitor(1, "dunk"))
	start := time.Now()
	for index := 0; index < maxMarketSamplesPerMonitor+40; index++ {
		book.observe(window, []model.VintedItem{marketTestItem(int64(index+1), "50.0", "Nike", "42", "Good")}, start.Add(time.Duration(index)*time.Second))
	}
	if got := len(window.samples); got != maxMarketSamplesPerMonitor {
		t.Fatalf("samples = %d, want %d", got, maxMarketSamplesPerMonitor)
	}
	if _, ok := window.samples[1]; ok {
		t.Fatal("oldest sample should have been evicted")
	}
	later := start.Add(marketSampleMaxAge + time.Hour)
	if estimate := book.estimate(1, marketTestItem(999, "20.0", "Nike", "42", "Good"), later.Add(time.Duration(maxMarketSamplesPerMonitor+40)*time.Second)); estimate != nil {
		t.Fatalf("estimate = %+v, want none from expired samples", estimate)
	}
}

func TestMarketBookReleaseKeepsReplacementWindow(t *testing.T) {
	book := newMarketBook()
	old := book.acquire(marketTestMonitor(1, "dunk"))
	replacement := book.acquire(marketTestMonitor(1, "dunk low"))
	book.release(1, old)
	if book.windows[1] != replacement {
		t.Fatal("releasing a replaced window removed its successor")
	}
	book.release(1, replacement)
	if _, ok := book.windows[1]; ok {
		t.Fatal("window was not released")
	}
}

func TestNilMarketBookIsSafe(t *testing.T) {
	var book *marketBook
	window := book.acquire(marketTestMonitor(1, ""))
	book.observe(window, []model.VintedItem{marketTestItem(1, "1.0", "", "", "")}, time.Now())
	book.release(1, window)
	if book.estimate(1, marketTestItem(2, "1.0", "", "", ""), time.Now()) != nil {
		t.Fatal("nil book returned an estimate")
	}
}

func TestApplyMarketPriceParsesPriceWithoutEstimate(t *testing.T) {
	var engine *Engine
	item := model.Item{}
	engine.applyMarketPrice(&item, marketTestMonitor(1, ""), marketTestItem(1, "12.5", "", "", ""))
	if item.PriceMinor != 1250 || item.Currency != "EUR" || item.MarketEstimate != nil {
		t.Fatalf("item = %+v", item)
	}
}

func TestListingInsightsRequireTheMemberOptIn(t *testing.T) {
	engine := &Engine{market: newMarketBook()}
	monitor := marketTestMonitor(1, "dunk")
	window := engine.market.acquire(monitor)
	var items []model.VintedItem
	for index := 0; index < 8; index++ {
		items = append(items, marketTestItem(int64(index+1), "100.0", "Nike", "42", "Good"))
	}
	engine.market.observe(window, items, time.Now())
	listing := marketTestItem(999, "30.0", "Nike", "42", "Good")
	listing.Title = "Nike Dunk rep"

	off := model.Item{Title: listing.Title}
	engine.applyListingInsights(&off, monitor, listing)
	if off.PriceMinor != 0 || off.MarketEstimate != nil || off.RiskSignals != nil {
		t.Fatalf("opted-out item = %+v, want no market data or risk hints", off)
	}

	monitor.MarketSignalsEnabled = true
	on := model.Item{Title: listing.Title}
	engine.applyListingInsights(&on, monitor, listing)
	if on.MarketEstimate == nil || on.MedianMinor != 10000 {
		t.Fatalf("opted-in estimate = %+v", on.MarketEstimate)
	}
	want := []string{model.RiskSignalReplicaKeywords, model.RiskSignalFarBelowMarket}
	if len(on.RiskSignals) != 2 || on.RiskSignals[0] != want[0] || on.RiskSignals[1] != want[1] {
		t.Fatalf("opted-in risk signals = %v, want %v", on.RiskSignals, want)
	}
}
