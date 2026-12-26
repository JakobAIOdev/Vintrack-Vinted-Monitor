package scraper

import (
	"context"
	"log"
	"strings"
	"sync"
	"time"

	"vintrack-worker/internal/market"
	"vintrack-worker/internal/model"
)

// Reference pages are what makes estimates possible for monitors with a price
// limit: the same search once without that limit. They are deliberately rare,
// shared by every monitor with the same search, and never retried on another
// proxy, so they stay a tiny fraction of the monitors' own requests.
const (
	marketReferencePerPage = "96"
	// A search with words finds the same kind of item all day. A whole
	// category moves faster and needs more pages to cover its products.
	marketReferenceInterval      = 3 * time.Hour
	marketReferenceBroadInterval = 30 * time.Minute
	marketReferenceRetry         = 30 * time.Minute
	// The first pages of a new search follow each other quickly, so it has
	// enough comparables within minutes instead of a day.
	marketReferenceWarmupPages    = 3
	marketReferenceWarmupInterval = time.Minute
	// A crowded proxy pool rarely has a slot free at the first look, so a
	// page queues for one like any monitor does, and soon tries again.
	marketReferenceSlotWait  = 10 * time.Second
	marketReferenceSlotPoll  = 50 * time.Millisecond
	marketReferenceBusyRetry = 15 * time.Second
	marketReferenceMissedLog = 5
	marketReferenceSpacing   = 2 * time.Second
	marketReferenceTimeout   = 8 * time.Second

	// Product lookups search for one detected product the index knows too
	// little about. At most one per region and spacing, whatever the number of
	// monitors, and only for items worth comparing.
	marketLookupSpacing      = 30 * time.Second
	marketLookupInterval     = 12 * time.Hour
	marketLookupMinimumEuros = 15
)

type marketReferences struct {
	mu        sync.Mutex
	nextFetch map[string]time.Time
	fetched   map[string]int
	// missed counts the attempts in a row that got no proxy slot.
	missed    map[string]int
	nextStart time.Time
	// nextLookup spaces product lookups per region.
	nextLookup map[string]time.Time
}

func newMarketReferences() *marketReferences {
	return &marketReferences{nextFetch: make(map[string]time.Time), fetched: make(map[string]int), missed: make(map[string]int), nextLookup: make(map[string]time.Time)}
}

// claim reserves a due search for one caller. The reservation doubles as the
// in-flight marker: schedule replaces it when the fetch has finished.
func (r *marketReferences) claim(key string, now time.Time) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if now.Before(r.nextStart) || now.Before(r.nextFetch[key]) {
		return false
	}
	r.nextStart = now.Add(marketReferenceSpacing)
	r.nextFetch[key] = now.Add(marketReferenceRetry)
	if len(r.nextFetch) > 4096 {
		for other, at := range r.nextFetch {
			if at.Before(now) {
				delete(r.nextFetch, other)
				delete(r.fetched, other)
				delete(r.missed, other)
			}
		}
	}
	return true
}

func (r *marketReferences) schedule(key string, at time.Time) {
	r.mu.Lock()
	r.nextFetch[key] = at
	r.mu.Unlock()
}

// postpone plans a prompt retry after an attempt without a proxy slot and
// reports how many attempts in a row have missed one.
func (r *marketReferences) postpone(key string, now time.Time) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.nextFetch[key] = now.Add(marketReferenceBusyRetry)
	r.missed[key]++
	return r.missed[key]
}

func (r *marketReferences) sent(key string) {
	r.mu.Lock()
	delete(r.missed, key)
	r.mu.Unlock()
}

// page returns the result page the next fetch should read: 1, 2, 3 while a
// search warms up, then always the newest one.
func (r *marketReferences) page(key string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.fetched[key] < marketReferenceWarmupPages {
		return r.fetched[key] + 1
	}
	return 1
}

// succeeded plans the next page after a completed fetch.
func (r *marketReferences) succeeded(key string, now time.Time, interval time.Duration) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.fetched[key]++
	if r.fetched[key] < marketReferenceWarmupPages {
		interval = marketReferenceWarmupInterval
	}
	r.nextFetch[key] = now.Add(interval)
}

// claimLookup is claim for a product lookup, which also has a regional budget.
func (r *marketReferences) claimLookup(key, region string, now time.Time) bool {
	r.mu.Lock()
	blocked := now.Before(r.nextLookup[region])
	r.mu.Unlock()
	if blocked || !r.claim(key, now) {
		return false
	}
	r.mu.Lock()
	r.nextLookup[region] = now.Add(marketLookupSpacing)
	r.mu.Unlock()
	return true
}

// marketReferenceURL is the monitor's search without the limits that would
// distort or needlessly narrow a price comparison. It returns "" for monitors
// that match all of Vinted, where one page says nothing.
func marketReferenceURL(monitor model.Monitor, query string, page int) string {
	query = strings.TrimSpace(query)
	if query == "" && nonEmptyString(monitor.CatalogIDs) == "" && nonEmptyString(monitor.BrandIDs) == "" &&
		nonEmptyString(monitor.VideoGamePlatformIDs) == "" {
		return ""
	}
	monitor.Query = query
	// A member looking for phones from 50 EUR is not interested in cases. A
	// floor well below that keeps accessories off the page without cutting
	// into the price range of the product itself.
	floor := 0
	if monitor.PriceMin != nil {
		floor = *monitor.PriceMin * 2 / 5
	}
	monitor.PriceMin, monitor.PriceMax = nil, nil
	if floor > 0 {
		monitor.PriceMin = &floor
	}
	monitor.SizeID, monitor.StatusIDs, monitor.ColorIDs = nil, nil, nil
	return buildVintedURL(monitor, marketReferencePerPage, true, page)
}

func nonEmptyString(value *string) string {
	if value == nil {
		return ""
	}
	return strings.TrimSpace(*value)
}

// maybeFetchMarketReference starts a reference fetch when one is due. It runs
// beside the monitor loop, uses the monitor's own proxy source and never
// counts towards its health or error state.
func (e *Engine) maybeFetchMarketReference(monitor model.Monitor, query string, pool *ClientPool, domain string, pacer *freeProxyRegionPacer) {
	if !monitor.MarketSignalsEnabled || !e.market.enabled(monitor.Region) {
		return
	}
	url := marketReferenceURL(monitor, query, 1)
	if url == "" {
		return
	}
	key := catalogBaselineKey(url)
	if !e.market.references.claim(key, time.Now()) {
		return
	}
	if page := e.market.references.page(key); page > 1 {
		url = marketReferenceURL(monitor, query, page)
	}
	interval := marketReferenceInterval
	if strings.TrimSpace(query) == "" {
		interval = marketReferenceBroadInterval
	}
	go func() {
		items, status, err, sent := e.fetchMarketReference(e.jobsCtx, monitor.ID, url, pool, domain, pacer)
		if !sent {
			e.postponeMarketReference(monitor.Region, key)
			return
		}
		e.market.references.sent(key)
		switch {
		case err != nil || status != 200:
			// Transport errors can carry the proxy address, so only the class is logged.
			log.Printf("[market:%s] reference page failed (status=%d, transport_error=%t)", monitor.Region, status, err != nil)
			e.market.references.schedule(key, time.Now().Add(marketReferenceRetry))
		default:
			e.addMarketListings(monitor, items, time.Now())
			e.market.references.succeeded(key, time.Now(), interval)
		}
	}()
}

// postponeMarketReference retries a request that never left. Without the log a
// saturated pool would look like a search that has no comparable listings.
func (e *Engine) postponeMarketReference(region, key string) {
	if missed := e.market.references.postpone(key, time.Now()); missed%marketReferenceMissedLog == 0 {
		log.Printf("[market:%s] a price comparison found no free proxy slot %d times in a row", region, missed)
	}
}

func (e *Engine) fetchMarketReference(ctx context.Context, monitorID int, url string, pool *ClientPool, domain string, pacer *freeProxyRegionPacer) (items []model.VintedItem, status int, err error, sent bool) {
	if pool == nil {
		fetchCtx, cancel := context.WithTimeout(ctx, marketReferenceTimeout)
		defer cancel()
		items, status, err = e.fetcher.FetchCatalog(fetchCtx, nil, url, domain)
		return items, status, err, true
	}
	waitCtx, cancelWait := context.WithTimeout(ctx, marketReferenceSlotWait)
	client := acquireReferenceClient(waitCtx, monitorID, pool, pacer)
	cancelWait()
	if client == nil {
		return nil, 0, nil, false
	}
	fetchCtx, cancelFetch := context.WithTimeout(ctx, marketReferenceTimeout)
	defer cancelFetch()
	started := time.Now()
	items, status, err = e.fetcher.FetchCatalog(fetchCtx, client, url, domain)
	pool.Report(client, status, time.Since(started), err)
	if pacer != nil {
		pacer.recordResult(status, err == nil && status == 200, pool.Size())
	}
	return items, status, err, true
}

// acquireReferenceClient waits for a slot in the region's shared budget and
// then for a session, within the same limits as every monitor. It returns nil
// when the context ends first.
func acquireReferenceClient(ctx context.Context, monitorID int, pool *ClientPool, pacer *freeProxyRegionPacer) *Client {
	if pacer != nil {
		for {
			// The negative ID keeps this request out of the monitor's own
			// schedule while it still uses up the region's shared budget.
			if _, admitted := pacer.admit(ctx, -monitorID, 0, pool.Size()); admitted {
				break
			}
			if !waitForReferenceSlot(ctx) {
				return nil
			}
		}
	}
	for {
		if client := pool.AcquireRoundRobin(); client != nil {
			return client
		}
		if !waitForReferenceSlot(ctx) {
			return nil
		}
	}
}

func waitForReferenceSlot(ctx context.Context) bool {
	timer := time.NewTimer(marketReferenceSlotPoll)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

// maybeLookupProduct searches once for the product of a detected item when the
// known listings do not tell its price. This is what gives rare and limited
// items a market price at all. The item itself is never held back for it: a
// late estimate updates the feed, and sends the alert only if the member's
// deal rule had suppressed it for want of an estimate.
func (e *Engine) maybeLookupProduct(monitor model.Monitor, vintedItem model.VintedItem, proxySource string, pool *ClientPool, domain string, pacer *freeProxyRegionPacer) {
	if !monitor.MarketSignalsEnabled || !e.market.enabled(monitor.Region) {
		return
	}
	currency := model.RegionCurrency(monitor.Region)
	listing, ok := marketListing(vintedItem, domain, currency, marketCategories(monitor), time.Now())
	if !ok || listing.PriceMinor < market.FromEuros(marketLookupMinimumEuros, currency) {
		return
	}
	if estimate := e.market.index.Estimate(monitor.Region, listing, time.Now()); estimate != nil && estimate.Confidence == market.ConfidenceHigh {
		return
	}
	query := market.ProductQuery(listing)
	// Copies get no estimate, whatever a search would find.
	if query == "" || market.DisguisedBrand(listing.Title, listing.Brand) || e.market.index.MassOffer(monitor.Region, listing) {
		return
	}
	url := marketLookupURL(monitor, query, listing.PriceMinor)
	key := "lookup:" + strings.ToLower(monitor.Region) + ":" + query
	if !e.market.references.claimLookup(key, strings.ToLower(monitor.Region), time.Now()) {
		return
	}
	go func() {
		items, status, err, sent := e.fetchMarketReference(e.jobsCtx, monitor.ID, url, pool, domain, pacer)
		if !sent {
			e.postponeMarketReference(monitor.Region, key)
			return
		}
		e.market.references.sent(key)
		if err != nil || status != 200 {
			log.Printf("[market:%s] product lookup failed (status=%d, transport_error=%t)", monitor.Region, status, err != nil)
			return // claim already set the retry time
		}
		e.addMarketListings(monitor, items, time.Now())
		e.market.references.schedule(key, time.Now().Add(marketLookupInterval))
		if item, found := e.lateEstimate(monitor, vintedItem); found {
			e.publishLateEstimate(monitor, item, proxySource)
		}
	}()
}

// marketLookupURL searches the product in the monitor's categories without its
// other filters. The floor only keeps accessories off the page.
func marketLookupURL(monitor model.Monitor, query string, priceMinor int64) string {
	floor := int(priceMinor / 100 / 5)
	return buildVintedURL(model.Monitor{
		Region: monitor.Region, Query: query, CatalogIDs: monitor.CatalogIDs,
		VideoGamePlatformIDs: monitor.VideoGamePlatformIDs, PriceMin: &floor,
	}, marketReferencePerPage, true, 1)
}

// lateEstimate rebuilds a detected item with the estimate a lookup enabled.
func (e *Engine) lateEstimate(monitor model.Monitor, vintedItem model.VintedItem) (model.Item, bool) {
	item := e.buildItems(monitor, []model.VintedItem{vintedItem})[0]
	e.applyListingInsights(&item, monitor, vintedItem)
	return item, item.MarketEstimate != nil
}

func (e *Engine) publishLateEstimate(monitor model.Monitor, item model.Item, proxySource string) {
	if requiresSellerEnrichment(monitor) {
		return // the seller may still disqualify it; the comparables stay useful
	}
	if err := e.db.SaveItem(item); err != nil {
		log.Printf("[%d] save market price of item %d: %v", monitor.ID, item.ID, err)
		return
	}
	if err := e.db.PublishItem(monitor.UserID, item); err != nil {
		log.Printf("[%d] publish market price of item %d: %v", monitor.ID, item.ID, err)
	}
	withoutEstimate := item
	withoutEstimate.MarketEstimate = nil
	if !dealAlertAllowed(monitor, withoutEstimate) && dealAlertAllowed(monitor, item) &&
		e.monitorNotificationsEnabled(monitor) && configuredExternalAlerts(monitor).any() {
		e.enqueueAlert(alertJob{ctx: e.jobsCtx, item: item, monitor: monitor, proxySource: proxySource, deliverExternal: true})
	}
}
