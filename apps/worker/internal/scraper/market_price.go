package scraper

import (
	"sort"
	"strings"
	"sync"
	"time"

	"vintrack-worker/internal/model"
)

// Market estimates are built only from catalog pages the monitor already
// fetches: no extra Vinted request is made. Each monitor keeps a bounded window
// of recent asking prices and a new listing is compared with the narrowest
// scope that has enough samples.
const (
	maxMarketSamplesPerMonitor = 250
	marketSampleMaxAge         = 7 * 24 * time.Hour
	minSimilarMarketSamples    = 8
	minBrandMarketSamples      = 10
	minSearchMarketSamples     = 15
)

type marketSample struct {
	priceMinor int64
	brand      string
	size       string
	condition  string
	seenAt     time.Time
}

type marketWindow struct {
	currency string
	// searchScope is false for monitors with several queries: their pages mix
	// unrelated searches, so only brand-scoped comparisons are meaningful.
	searchScope bool
	samples     map[int64]marketSample
}

type marketBook struct {
	mu      sync.Mutex
	windows map[int]*marketWindow
}

func newMarketBook() *marketBook {
	return &marketBook{windows: make(map[int]*marketWindow)}
}

// acquire starts a fresh window for a monitor task. A restarted task replaces
// the previous window, because its query or filters may have changed.
func (b *marketBook) acquire(monitor model.Monitor) *marketWindow {
	if b == nil {
		return nil
	}
	window := &marketWindow{
		currency:    model.DomainCurrency(model.RegionDomain(monitor.Region)),
		searchScope: len(parseMonitorQueries(monitor.Query)) <= 1,
		samples:     make(map[int64]marketSample, 64),
	}
	b.mu.Lock()
	b.windows[monitor.ID] = window
	b.mu.Unlock()
	return window
}

// release drops the window unless a newer task has already replaced it.
func (b *marketBook) release(monitorID int, window *marketWindow) {
	if b == nil || window == nil {
		return
	}
	b.mu.Lock()
	if b.windows[monitorID] == window {
		delete(b.windows, monitorID)
	}
	b.mu.Unlock()
}

func (b *marketBook) observe(window *marketWindow, items []model.VintedItem, now time.Time) {
	if b == nil || window == nil || len(items) == 0 {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, item := range items {
		priceMinor, ok := vintedPriceMinor(item.Price, window.currency)
		if !ok {
			continue
		}
		if _, exists := window.samples[item.ID]; !exists && len(window.samples) >= maxMarketSamplesPerMonitor {
			window.evictOldest(now)
		}
		window.samples[item.ID] = marketSample{
			priceMinor: priceMinor,
			brand:      normalizeMarketKey(item.BrandTitle),
			size:       normalizeMarketKey(vintedItemSize(item)),
			condition:  normalizeMarketKey(item.Condition),
			seenAt:     now,
		}
	}
}

// evictOldest removes expired samples, or the least recently seen one when
// none has expired. The window is small, so a linear scan is fine.
func (w *marketWindow) evictOldest(now time.Time) {
	var oldestID int64
	var oldestAt time.Time
	expired := false
	for id, sample := range w.samples {
		if now.Sub(sample.seenAt) > marketSampleMaxAge {
			delete(w.samples, id)
			expired = true
			continue
		}
		if oldestAt.IsZero() || sample.seenAt.Before(oldestAt) {
			oldestID, oldestAt = id, sample.seenAt
		}
	}
	if !expired && !oldestAt.IsZero() {
		delete(w.samples, oldestID)
	}
}

// estimate compares an item with the monitor's window. It returns nil when no
// scope has enough comparable listings.
func (b *marketBook) estimate(monitorID int, item model.VintedItem, now time.Time) *model.MarketEstimate {
	if b == nil {
		return nil
	}
	b.mu.Lock()
	window := b.windows[monitorID]
	if window == nil {
		b.mu.Unlock()
		return nil
	}
	brand := normalizeMarketKey(item.BrandTitle)
	size := normalizeMarketKey(vintedItemSize(item))
	condition := normalizeMarketKey(item.Condition)
	var similar, sameBrand, search []int64
	for id, sample := range window.samples {
		if id == item.ID || now.Sub(sample.seenAt) > marketSampleMaxAge {
			continue
		}
		if window.searchScope {
			search = append(search, sample.priceMinor)
		}
		if brand == "" || sample.brand != brand || sample.condition != condition {
			continue
		}
		sameBrand = append(sameBrand, sample.priceMinor)
		if size != "" && sample.size == size {
			similar = append(similar, sample.priceMinor)
		}
	}
	b.mu.Unlock()

	switch {
	case len(similar) >= minSimilarMarketSamples:
		return summarizeMarketPrices(similar, model.MarketScopeSimilar)
	case len(sameBrand) >= minBrandMarketSamples:
		return summarizeMarketPrices(sameBrand, model.MarketScopeBrand)
	case len(search) >= minSearchMarketSamples:
		return summarizeMarketPrices(search, model.MarketScopeSearch)
	default:
		return nil
	}
}

func summarizeMarketPrices(prices []int64, scope string) *model.MarketEstimate {
	if len(prices) == 0 {
		return nil
	}
	sort.Slice(prices, func(i, j int) bool { return prices[i] < prices[j] })
	return &model.MarketEstimate{
		MedianMinor: medianMinor(prices),
		P25Minor:    nearestRank(prices, 25),
		P75Minor:    nearestRank(prices, 75),
		SampleSize:  len(prices),
		Scope:       scope,
	}
}

func medianMinor(sorted []int64) int64 {
	middle := len(sorted) / 2
	if len(sorted)%2 == 1 {
		return sorted[middle]
	}
	return (sorted[middle-1] + sorted[middle]) / 2
}

// nearestRank returns the nearest-rank percentile of an ascending slice.
func nearestRank(sorted []int64, percentile int) int64 {
	rank := (percentile*len(sorted) + 99) / 100
	if rank < 1 {
		rank = 1
	}
	return sorted[rank-1]
}

// vintedPriceMinor parses a catalog price. An empty currency is accepted;
// another region's currency is not, so mixed windows cannot form.
func vintedPriceMinor(price model.VintedPrice, expectedCurrency string) (int64, bool) {
	currency := strings.ToUpper(strings.TrimSpace(price.Currency))
	if expectedCurrency != "" && currency != "" && currency != expectedCurrency {
		return 0, false
	}
	minor, ok := decimalStringToMinor(price.Amount)
	if !ok || minor <= 0 {
		return 0, false
	}
	return minor, true
}

func vintedItemSize(item model.VintedItem) string {
	if item.SizeTitle != "" {
		return item.SizeTitle
	}
	return item.Size
}

func normalizeMarketKey(value string) string {
	return strings.ToLower(strings.Join(strings.Fields(value), " "))
}

// applyListingInsights adds the market estimate and risk hints when the
// member has opted in. Without the opt-in the item carries neither.
func (e *Engine) applyListingInsights(item *model.Item, monitor model.Monitor, vintedItem model.VintedItem) {
	if !monitor.MarketSignalsEnabled {
		return
	}
	e.applyMarketPrice(item, monitor, vintedItem)
	item.RiskSignals = evaluateRiskSignals(*item, vintedItem.Description)
}

// applyMarketPrice sets the parsed price and, when available, the estimate.
func (e *Engine) applyMarketPrice(item *model.Item, monitor model.Monitor, vintedItem model.VintedItem) {
	currency := model.DomainCurrency(model.RegionDomain(monitor.Region))
	if minor, ok := vintedPriceMinor(vintedItem.Price, currency); ok {
		item.PriceMinor = minor
		item.Currency = strings.ToUpper(strings.TrimSpace(vintedItem.Price.Currency))
		if item.Currency == "" {
			item.Currency = currency
		}
	}
	if e == nil || item.PriceMinor == 0 {
		return
	}
	item.MarketEstimate = e.market.estimate(monitor.ID, vintedItem, time.Now())
}
