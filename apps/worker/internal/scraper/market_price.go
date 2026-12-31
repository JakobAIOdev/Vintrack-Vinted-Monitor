package scraper

import (
	"context"
	"log"
	"strings"
	"sync"
	"time"

	"vintrack-worker/internal/database"
	"vintrack-worker/internal/market"
	"vintrack-worker/internal/model"
)

const (
	marketFlushInterval = 30 * time.Second
	marketPruneInterval = time.Hour
	marketFlushBatch    = 500
	// maxPendingMarketListings bounds memory while the database is down. The
	// in-memory index keeps working; only restart recovery loses rows.
	maxPendingMarketListings = 20000
)

// marketData owns the comparable listings of every region in which a member
// uses market prices. Listings come from pages the monitors fetch anyway, as
// long as those have no price limit, and from rare reference pages.
type marketData struct {
	index      *market.Index
	references *marketReferences

	mu      sync.Mutex
	regions map[string]bool
	pending []database.MarketListing
}

func newMarketData() *marketData {
	return &marketData{
		index: market.NewIndex(), references: newMarketReferences(), regions: make(map[string]bool),
	}
}

func (d *marketData) enabled(region string) bool {
	if d == nil {
		return false
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.regions[strings.ToLower(region)]
}

// syncMarketRegions restores stored listings for regions that need them. It
// runs before the monitor tasks start, so a restart does not lose estimates.
func (e *Engine) syncMarketRegions(ctx context.Context, monitors []model.Monitor) {
	if e == nil || e.market == nil {
		return
	}
	wanted := make(map[string]bool)
	for _, monitor := range monitors {
		if monitor.MarketSignalsEnabled {
			wanted[strings.ToLower(monitor.Region)] = true
		}
	}
	// Make room before loading a region, not after.
	e.market.index.Keep(wanted)
	for region := range wanted {
		if e.market.enabled(region) {
			continue
		}
		loadCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		stored, err := e.db.LoadMarketListings(loadCtx, region, time.Now().Add(-market.ListingMaxAge), market.Limit(len(wanted)))
		cancel()
		if err != nil {
			log.Printf("[market:%s] load comparable listings: %v", region, err)
		}
		listings := make([]market.Listing, len(stored))
		for index, row := range stored {
			listings[index] = row.Listing
			listings[index].Currency = model.RegionCurrency(region)
			listings[index].Relevant = true // nothing else is stored
		}
		e.market.index.Add(region, listings)
		log.Printf("[market:%s] enabled with %d stored comparable listings", region, len(listings))
	}
	e.market.mu.Lock()
	e.market.regions = wanted
	e.market.mu.Unlock()
}

// observeMarketPage feeds a catalog page into the index. Pages of a search
// with a price limit are cut off at that limit and would shift every median.
func (e *Engine) observeMarketPage(monitor model.Monitor, items []model.VintedItem, now time.Time) {
	if monitor.PriceMin != nil || monitor.PriceMax != nil {
		return
	}
	e.addMarketListings(monitor, items, now)
}

// marketCategories are the categories every result of a search belongs to.
func marketCategories(monitor model.Monitor) string {
	if nonEmptyString(monitor.VideoGamePlatformIDs) != "" {
		return videoGamePlatformCatalogID
	}
	return nonEmptyString(monitor.CatalogIDs)
}

func (e *Engine) addMarketListings(monitor model.Monitor, items []model.VintedItem, now time.Time) {
	region := monitor.Region
	if len(items) == 0 || !e.market.enabled(region) {
		return
	}
	domain := model.RegionDomain(region)
	categories := marketCategories(monitor)
	currency := model.RegionCurrency(region)
	listings := make([]market.Listing, 0, len(items))
	for _, item := range items {
		if listing, ok := marketListing(item, domain, currency, categories, now); ok {
			listing.Relevant = monitor.MarketSignalsEnabled
			listings = append(listings, listing)
		}
	}
	changed := e.market.index.Add(region, listings)
	if len(changed) == 0 {
		return
	}
	e.market.mu.Lock()
	defer e.market.mu.Unlock()
	for _, listing := range changed {
		if !listing.Relevant {
			continue
		}
		if len(e.market.pending) >= maxPendingMarketListings {
			return
		}
		e.market.pending = append(e.market.pending, database.MarketListing{Region: strings.ToLower(region), Listing: listing})
	}
}

func marketListing(item model.VintedItem, domain, currency, categories string, now time.Time) (market.Listing, bool) {
	priceMinor, ok := vintedPriceMinor(item.Price, currency)
	if !ok {
		return market.Listing{}, false
	}
	itemURL := item.Url
	if !strings.HasPrefix(itemURL, "http") {
		itemURL = "https://" + domain + itemURL
	}
	return market.Listing{
		ID: item.ID, SellerID: item.User.ID, Title: item.Title, Brand: item.BrandTitle,
		Size: vintedItemSize(item), Condition: item.Condition, PriceMinor: priceMinor,
		Currency: currency, Categories: categories,
		URL: itemURL, ImageURL: item.Photo.Url, SeenAt: now,
	}, true
}

// marketPersistenceWorker writes new comparable listings in batches and keeps
// the table bounded.
func (e *Engine) marketPersistenceWorker() {
	defer e.jobsWG.Done()
	flush := time.NewTicker(marketFlushInterval)
	defer flush.Stop()
	prune := time.NewTicker(marketPruneInterval)
	defer prune.Stop()
	for {
		select {
		case <-e.jobsCtx.Done():
			return
		case <-flush.C:
			e.flushMarketListings(e.jobsCtx)
		case <-prune.C:
			ctx, cancel := context.WithTimeout(e.jobsCtx, time.Minute)
			if err := e.db.PruneMarketListings(ctx, time.Now().Add(-market.ListingMaxAge), market.MaxListingsPerRegion); err != nil {
				log.Printf("[market] prune comparable listings: %v", err)
			}
			cancel()
		}
	}
}

func (e *Engine) flushMarketListings(ctx context.Context) {
	for {
		e.market.mu.Lock()
		count := min(marketFlushBatch, len(e.market.pending))
		batch := append([]database.MarketListing(nil), e.market.pending[:count]...)
		e.market.mu.Unlock()
		if count == 0 {
			return
		}
		writeCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		err := e.db.SaveMarketListings(writeCtx, batch)
		cancel()
		if err != nil {
			log.Printf("[market] store %d comparable listings: %v", count, err)
			return
		}
		// Only this worker removes entries, so the batch is still the prefix.
		e.market.mu.Lock()
		e.market.pending = append([]database.MarketListing(nil), e.market.pending[count:]...)
		e.market.mu.Unlock()
	}
}

// vintedPriceMinor parses a catalog price. An empty currency is accepted;
// another region's currency is not, so mixed price levels cannot form.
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

// applyListingInsights adds the market estimate and risk hints when the
// member has opted in. Without the opt-in the item carries neither.
func (e *Engine) applyListingInsights(item *model.Item, monitor model.Monitor, vintedItem model.VintedItem) {
	if !monitor.MarketSignalsEnabled {
		return
	}
	e.applyMarketPrice(item, monitor, vintedItem)
	applyRiskSignals(item)
}

// applyMarketPrice sets the parsed price and, when available, the estimate.
func (e *Engine) applyMarketPrice(item *model.Item, monitor model.Monitor, vintedItem model.VintedItem) {
	currency := model.RegionCurrency(monitor.Region)
	now := time.Now()
	listing, ok := marketListing(vintedItem, model.RegionDomain(monitor.Region), currency, marketCategories(monitor), now)
	if !ok {
		return
	}
	item.PriceMinor = listing.PriceMinor
	item.Currency = currency
	if e == nil || e.market == nil {
		return
	}
	if e.market.index.MassOffer(monitor.Region, listing) {
		item.RiskSignals = append(item.RiskSignals, model.RiskSignalMassOffer)
	}
	estimate := e.market.index.Estimate(monitor.Region, listing, now)
	if estimate == nil {
		return
	}
	item.MarketEstimate = &model.MarketEstimate{
		MedianMinor: estimate.MedianMinor, P25Minor: estimate.P25Minor, P75Minor: estimate.P75Minor,
		SampleSize: estimate.SampleSize, Confidence: estimate.Confidence,
		Deal:        market.IsDeal(listing.PriceMinor, currency, estimate) && e.market.index.NewDeal(monitor.Region, listing),
		Comparables: estimate.Examples,
	}
}

// dealAlertAllowed applies the monitor's "only alert me about deals" rule. The
// listing is always kept in the feed; the rule only decides about alerts. It
// uses the same verdict as the deal badge. A suspiciously low price still
// alerts, because the member should decide, and says so in the message.
func dealAlertAllowed(monitor model.Monitor, item model.Item) bool {
	if !monitor.MarketSignalsEnabled || monitor.MinDealPercent == nil || *monitor.MinDealPercent <= 0 {
		return true
	}
	if !model.MarketReliable(item) {
		return monitor.AlertWithoutEstimate
	}
	delta, ok := model.MarketDeltaPercent(item)
	return ok && delta <= -*monitor.MinDealPercent && (item.Deal || len(item.RiskSignals) > 0)
}
