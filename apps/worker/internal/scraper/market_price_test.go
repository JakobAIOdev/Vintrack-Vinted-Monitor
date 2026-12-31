package scraper

import (
	"context"
	"fmt"
	"net/url"
	"sync/atomic"
	"testing"
	"time"

	"vintrack-worker/internal/market"
	"vintrack-worker/internal/model"
)

func marketTestItem(id int64, amount string, title string) model.VintedItem {
	return model.VintedItem{
		ID: id, Title: title, Url: fmt.Sprintf("/items/%d", id),
		Price:      model.VintedPrice{Amount: amount, Currency: "EUR"},
		BrandTitle: "Nike", SizeTitle: "42", Condition: "Good",
	}
}

func marketTestEngine(regions ...string) *Engine {
	engine := &Engine{market: newMarketData(), jobsCtx: context.Background()}
	for _, region := range regions {
		engine.market.regions[region] = true
	}
	return engine
}

func marketTestPage(count int, amount string) []model.VintedItem {
	items := make([]model.VintedItem, count)
	for index := range items {
		items[index] = marketTestItem(int64(index+1), amount, "Nike Dunk Low")
	}
	return items
}

func TestObserveMarketPageIgnoresPriceLimitedAndUnusedRegions(t *testing.T) {
	engine := marketTestEngine("de")
	limited := model.Monitor{ID: 1, Region: "de", PriceMax: intPointer(40)}
	engine.observeMarketPage(limited, marketTestPage(8, "30.0"), time.Now())
	engine.observeMarketPage(model.Monitor{ID: 2, Region: "fr"}, marketTestPage(8, "30.0"), time.Now())
	if engine.market.index.Len("de")+engine.market.index.Len("fr") != 0 {
		t.Fatal("a page that must not count was indexed")
	}
	foreign := marketTestItem(99, "1.0", "Nike Dunk Low")
	foreign.Price.Currency = "PLN"
	engine.observeMarketPage(model.Monitor{ID: 3, Region: "de"}, append(marketTestPage(8, "30.0"), foreign), time.Now())
	// Members without market prices only fill free space in memory.
	if got := engine.market.index.Len("de"); got != 8 || len(engine.market.pending) != 0 {
		t.Fatalf("indexed %d, pending %d, want 8 and none stored", got, len(engine.market.pending))
	}
	engine.observeMarketPage(model.Monitor{ID: 4, Region: "de", MarketSignalsEnabled: true}, marketTestPage(8, "30.0"), time.Now())
	if got := engine.market.index.Len("de"); got != 8 || len(engine.market.pending) != 8 {
		t.Fatalf("indexed %d, pending %d, want 8 stored once they are relevant", got, len(engine.market.pending))
	}
}

func TestListingInsightsRequireTheMemberOptIn(t *testing.T) {
	engine := marketTestEngine("de")
	monitor := model.Monitor{ID: 1, Region: "de"}
	engine.observeMarketPage(monitor, marketTestPage(8, "100.0"), time.Now())
	listing := marketTestItem(999, "30.0", "Nike Dunk Low")

	off := model.Item{Title: "Nike Dunk Low rep"}
	engine.applyListingInsights(&off, monitor, listing)
	if off.PriceMinor != 0 || off.MarketEstimate != nil || off.RiskSignals != nil {
		t.Fatalf("opted-out item = %+v, want no market data or risk hints", off)
	}

	monitor.MarketSignalsEnabled = true
	on := model.Item{Title: "Nike Dunk Low rep"}
	engine.applyListingInsights(&on, monitor, listing)
	if on.MarketEstimate == nil || on.MedianMinor != 10000 || on.Deal || len(on.Comparables) == 0 ||
		on.Comparables[0].URL == "/items/1" {
		t.Fatalf("opted-in estimate = %+v", on.MarketEstimate)
	}
	want := []string{model.RiskSignalReplicaKeywords, model.RiskSignalFarBelowMarket}
	if len(on.RiskSignals) != 2 || on.RiskSignals[0] != want[0] || on.RiskSignals[1] != want[1] {
		t.Fatalf("opted-in risk signals = %v, want %v", on.RiskSignals, want)
	}
}

func TestADealIsMarkedWithoutRiskHints(t *testing.T) {
	engine := marketTestEngine("de")
	monitor := model.Monitor{ID: 1, Region: "de", MarketSignalsEnabled: true}
	engine.observeMarketPage(monitor, marketTestPage(8, "100.0"), time.Now())
	item := model.Item{Title: "Nike Dunk Low"}
	engine.applyListingInsights(&item, monitor, marketTestItem(998, "70.0", "Nike Dunk Low"))
	if item.MarketEstimate == nil || !item.Deal || len(item.RiskSignals) != 0 {
		t.Fatalf("item = %+v, estimate = %+v", item, item.MarketEstimate)
	}
}

func TestDealAlertAllowed(t *testing.T) {
	estimated := func(price int64) model.Item {
		return model.Item{PriceMinor: price, MarketEstimate: &model.MarketEstimate{MedianMinor: 10000, Confidence: "high", Deal: price <= 8000}}
	}
	rule := model.Monitor{MarketSignalsEnabled: true, MinDealPercent: intPointer(25)}
	if !dealAlertAllowed(rule, estimated(7500)) || dealAlertAllowed(rule, estimated(7600)) {
		t.Fatal("the threshold must be inclusive")
	}
	suspicious := estimated(3000)
	suspicious.Deal, suspicious.RiskSignals = false, []string{model.RiskSignalFarBelowMarket}
	if !dealAlertAllowed(rule, suspicious) {
		t.Fatal("a suspiciously cheap listing must alert with its warning")
	}
	inside := estimated(7000)
	inside.Deal = false
	if dealAlertAllowed(rule, inside) {
		t.Fatal("alert without the deal badge")
	}
	rough := estimated(3000)
	rough.Confidence = "medium"
	if dealAlertAllowed(rule, rough) {
		t.Fatal("a rough comparison counted as a known market price")
	}
	if dealAlertAllowed(rule, model.Item{PriceMinor: 100}) {
		t.Fatal("unestimated listing alerted although the member opted out of those")
	}
	rule.AlertWithoutEstimate = true
	if !dealAlertAllowed(rule, model.Item{PriceMinor: 100}) {
		t.Fatal("unestimated listing was silently dropped")
	}
	// Switching the feature off must never leave a monitor muted.
	rule.MarketSignalsEnabled, rule.AlertWithoutEstimate = false, false
	if !dealAlertAllowed(rule, estimated(20000)) {
		t.Fatal("rule applied while market prices are off")
	}
}

func TestMarketReferenceURLDropsLimits(t *testing.T) {
	text := func(value string) *string { return &value }
	monitor := model.Monitor{
		Region: "de", PriceMin: intPointer(50), PriceMax: intPointer(40), SizeID: text("207"),
		StatusIDs: text("6"), ColorIDs: text("1"), BrandIDs: text("53"), CatalogIDs: text("5"),
	}
	parsed, err := url.Parse(marketReferenceURL(monitor, "tech fleece", 1))
	if err != nil {
		t.Fatal(err)
	}
	query := parsed.Query()
	for _, name := range []string{"price_to", "attribute_ids[size]", "attribute_ids[status]", "attribute_ids[color]"} {
		if query.Has(name) {
			t.Errorf("%s must not limit the reference page", name)
		}
	}
	if query.Get("search_text") != "tech fleece" || query.Get("attribute_ids[brand]") != "53" || query.Get("attribute_ids[catalog]") != "5" || query.Get("per_page") != "96" {
		t.Fatalf("reference query = %v", query)
	}
	if query.Get("price_from") != "20" {
		t.Fatalf("price_from = %q, want a floor far below the member's minimum", query.Get("price_from"))
	}
	if monitor.PriceMax == nil || *monitor.PriceMin != 50 {
		t.Fatal("the monitor itself was changed")
	}
	if got := marketReferenceURL(model.Monitor{Region: "de", PriceMax: intPointer(5)}, " ", 1); got != "" {
		t.Fatalf("unbounded search got a reference page: %s", got)
	}
}

func TestMarketReferencesAreSharedSpacedAndRescheduled(t *testing.T) {
	references, now := newMarketReferences(), time.Now()
	if !references.claim("a", now) || references.claim("a", now.Add(time.Minute)) {
		t.Fatal("a search must be claimed exactly once")
	}
	if references.claim("b", now.Add(time.Second)) || !references.claim("b", now.Add(marketReferenceSpacing)) {
		t.Fatal("different searches must be spaced out")
	}
	references.schedule("a", now.Add(marketReferenceInterval))
	if references.claim("a", now.Add(marketReferenceInterval-time.Second)) || !references.claim("a", now.Add(marketReferenceInterval)) {
		t.Fatal("schedule must decide the next fetch")
	}
}

func TestMarketReferenceWarmupReadsThreePagesThenTheNewest(t *testing.T) {
	references, now := newMarketReferences(), time.Now()
	for _, want := range []int{1, 2, 3, 1, 1} {
		if !references.claim("a", now) {
			t.Fatalf("page %d was not due", want)
		}
		if got := references.page("a"); got != want {
			t.Fatalf("page = %d, want %d", got, want)
		}
		references.succeeded("a", now, marketReferenceInterval)
		if want == 3 && references.claim("a", now.Add(marketReferenceWarmupInterval)) {
			t.Fatal("warm-up did not end")
		}
		now = now.Add(marketReferenceInterval)
	}
}

type referenceFetcher struct {
	calls  atomic.Int32
	status int
}

func (*referenceFetcher) Name() string          { return "reference-test" }
func (*referenceFetcher) RequiresNetwork() bool { return false }
func (f *referenceFetcher) FetchCatalog(context.Context, *Client, string, string) ([]model.VintedItem, int, error) {
	f.calls.Add(1)
	if f.status != 200 {
		return nil, f.status, nil
	}
	return marketTestPage(12, "100.0"), 200, nil
}

func TestReferencePageEnablesEstimatesForPriceLimitedMonitors(t *testing.T) {
	engine := marketTestEngine("de")
	fetcher := &referenceFetcher{status: 200}
	engine.fetcher = fetcher
	monitor := model.Monitor{ID: 1, Region: "de", PriceMax: intPointer(40), MarketSignalsEnabled: true}
	for range 5 {
		engine.maybeFetchMarketReference(monitor, "dunk", nil, "www.vinted.de", nil)
	}
	deadline := time.Now().Add(2 * time.Second)
	for engine.market.index.Len("de") == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if fetcher.calls.Load() != 1 {
		t.Fatalf("reference requests = %d, want 1", fetcher.calls.Load())
	}
	item := model.Item{}
	engine.applyMarketPrice(&item, monitor, marketTestItem(999, "35.0", "Nike Dunk Low"))
	if item.MarketEstimate == nil || item.MedianMinor != 10000 {
		t.Fatalf("estimate = %+v, want the unlimited price level", item.MarketEstimate)
	}
}

func TestReferencePageFailureBacksOff(t *testing.T) {
	engine := marketTestEngine("de")
	fetcher := &referenceFetcher{status: 429}
	engine.fetcher = fetcher
	monitor := model.Monitor{ID: 1, Region: "de", MarketSignalsEnabled: true}
	key := catalogBaselineKey(marketReferenceURL(monitor, "dunk", 1))
	engine.maybeFetchMarketReference(monitor, "dunk", nil, "www.vinted.de", nil)
	deadline := time.Now().Add(2 * time.Second)
	for fetcher.calls.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	time.Sleep(20 * time.Millisecond)
	if engine.market.references.claim(key, time.Now().Add(marketReferenceRetry-time.Minute)) {
		t.Fatal("a rate-limited search was offered again too early")
	}
	if fetcher.calls.Load() != 1 || engine.market.index.Len("de") != 0 {
		t.Fatalf("calls = %d", fetcher.calls.Load())
	}
}

func TestReferencePageWaitsForAFreeProxySlot(t *testing.T) {
	engine := marketTestEngine("de")
	engine.fetcher = &referenceFetcher{status: 200}
	state := &clientState{client: &Client{ProxyURL: "http://198.18.3.10:8080"}, nextAdmission: time.Now().Add(150 * time.Millisecond)}
	pool := &ClientPool{states: []*clientState{state}, maxRequestsPerSecond: 0.5, sharedAdmission: &sharedProxyAdmission{}}
	pacer := newFreeProxyRegionPacer("de", freeProxyPacingPolicy{MaxRequestsPerProxySecond: 0.5, MaxAdmissionDelayMS: 20})
	pacer.nextAdmission = time.Now().Add(100 * time.Millisecond) // the region's budget is taken as well
	if _, status, err, sent := engine.fetchMarketReference(context.Background(), 1, "", pool, "www.vinted.de", pacer); !sent || status != 200 || err != nil {
		t.Fatalf("sent = %v, status = %d, err = %v", sent, status, err)
	}
	if pacer.admitted != 1 {
		t.Fatalf("admissions = %d, want one slot for one request", pacer.admitted)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Millisecond)
	defer cancel()
	if client := acquireReferenceClient(ctx, 1, pool, nil); client != nil {
		t.Fatal("a session was used before its rate limit allowed it")
	}
}

func TestUnsentReferenceIsRetriedSoon(t *testing.T) {
	references, now := newMarketReferences(), time.Now()
	for want := 1; want <= 2; want++ {
		if !references.claim("a", now) {
			t.Fatal("not due")
		}
		if missed := references.postpone("a", now); missed != want {
			t.Fatalf("missed = %d, want %d", missed, want)
		}
		if references.claim("a", now.Add(marketReferenceBusyRetry-time.Second)) {
			t.Fatal("retried without a pause")
		}
		now = now.Add(marketReferenceBusyRetry)
	}
	references.sent("a")
	if missed := references.postpone("a", now); missed != 1 {
		t.Fatalf("missed = %d after a request left", missed)
	}
	if got := references.page("a"); got != 1 {
		t.Fatalf("page = %d, an unsent request must not skip one", got)
	}
}

func TestNormalizeCatalogItemsReadsConditionWithoutSize(t *testing.T) {
	items := []model.VintedItem{
		{ItemBox: model.VintedItemBox{FirstLine: "Apple iPhone 14", SecondLine: "Sehr gut"}},
		{ItemBox: model.VintedItemBox{FirstLine: "Nike", SecondLine: "M · Très bon état"}},
		{ItemBox: model.VintedItemBox{FirstLine: "Nike", SecondLine: "XL"}},
	}
	normalizeCatalogItems(items)
	if items[0].Condition != "Sehr gut" || items[0].SizeTitle != "" {
		t.Fatalf("sizeless item = %+v", items[0])
	}
	if items[1].Condition != "Très bon état" || items[1].SizeTitle != "M" {
		t.Fatalf("regular item = %+v", items[1])
	}
	if items[2].Condition != "" || items[2].SizeTitle != "XL" {
		t.Fatalf("size-only item = %+v", items[2])
	}
	if market.ParseCondition(items[0].Condition) != market.ConditionVeryGood {
		t.Fatal("condition was not recognised")
	}
}

func TestProductLookupIsRareAndSpecific(t *testing.T) {
	engine := marketTestEngine("de")
	fetcher := &referenceFetcher{status: 503}
	engine.fetcher = fetcher
	monitor := model.Monitor{ID: 1, Region: "de", MarketSignalsEnabled: true, CatalogIDs: stringPointerForTest("5"), PriceMax: intPointer(500)}
	engine.maybeLookupProduct(monitor, marketTestItem(1, "10.0", "Nike Dunk Low Panda"), "server", nil, "www.vinted.de", nil)
	engine.maybeLookupProduct(monitor, marketTestItem(2, "60.0", "Nike Schuhe schwarz"), "server", nil, "www.vinted.de", nil)
	if len(engine.market.references.nextFetch) != 0 {
		t.Fatal("a cheap or unidentifiable item was looked up")
	}
	for id := int64(3); id < 8; id++ {
		engine.maybeLookupProduct(monitor, marketTestItem(id, "60.0", fmt.Sprintf("Nike Dunk Low Panda%d", id)), "server", nil, "www.vinted.de", nil)
	}
	if len(engine.market.references.nextFetch) != 1 {
		t.Fatalf("lookups = %d, want one per region and spacing", len(engine.market.references.nextFetch))
	}
	parsed, err := url.Parse(marketLookupURL(monitor, "nike dunk low panda", 6000))
	if err != nil {
		t.Fatal(err)
	}
	query := parsed.Query()
	if query.Get("search_text") != "nike dunk low panda" || query.Has("price_to") || query.Get("price_from") != "12" || query.Get("attribute_ids[catalog]") != "5" {
		t.Fatalf("lookup query = %v", query)
	}
}

func stringPointerForTest(value string) *string { return &value }

func TestLateEstimateUsesWhatTheLookupFound(t *testing.T) {
	engine := marketTestEngine("de")
	monitor := model.Monitor{ID: 1, Region: "de", MarketSignalsEnabled: true, PriceMax: intPointer(80)}
	listing := marketTestItem(999, "70.0", "Nike Dunk Low")
	if _, found := engine.lateEstimate(monitor, listing); found {
		t.Fatal("estimate without any listing")
	}
	engine.addMarketListings(monitor, marketTestPage(8, "100.0"), time.Now())
	if item, found := engine.lateEstimate(monitor, listing); !found || !item.Deal {
		t.Fatalf("late estimate = %+v, %v", item.MarketEstimate, found)
	}
}

func TestRepostedOfferIsNoSecondDeal(t *testing.T) {
	engine := marketTestEngine("de")
	engine.observeMarketPage(model.Monitor{ID: 1, Region: "de"}, marketTestPage(12, "100.0"), time.Now())
	// The price limit keeps the monitor's own finds out of the known offers.
	monitor := model.Monitor{ID: 2, Region: "de", PriceMax: intPointer(80), MarketSignalsEnabled: true}
	for _, tc := range []struct {
		id     int64
		seller int64
		want   bool
	}{{1000, 7, true}, {1001, 7, false}, {1002, 8, true}, {1000, 7, true}} {
		offer := marketTestItem(tc.id, "70.0", "Nike Dunk Low")
		offer.User.ID = tc.seller
		item := model.Item{}
		engine.applyMarketPrice(&item, monitor, offer)
		if item.MarketEstimate == nil || item.Deal != tc.want {
			t.Errorf("listing %d of account %d: %+v, want deal = %v", tc.id, tc.seller, item.MarketEstimate, tc.want)
		}
	}
}
