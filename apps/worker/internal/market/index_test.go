package market

import (
	"fmt"
	"testing"
	"time"
)

func offer(id int64, title string, price int64) Listing {
	return Listing{
		ID: id, Title: title, Brand: "Nike", Size: "M", Condition: "Very good",
		PriceMinor: price, URL: fmt.Sprintf("https://www.vinted.de/items/%d", id), SeenAt: time.Now(),
	}
}

func offers(first int64, title string, prices ...int64) []Listing {
	listings := make([]Listing, len(prices))
	for index, price := range prices {
		listings[index] = offer(first+int64(index), title, price)
	}
	return listings
}

func TestEstimateUsesOnlyTheSameKindOfProduct(t *testing.T) {
	index, now := NewIndex(), time.Now()
	index.Add("de", offers(100, "Nike Tech Fleece Hoodie", 5000, 5200, 5400, 5600, 5800, 6000, 6200, 6400))
	index.Add("de", offers(200, "Pantalon Nike Tech Fleece", 2000, 2100, 2200, 2300, 2400, 2500, 2600, 2700))
	index.Add("de", offers(300, "Nike Tech Fleece Trainingsanzug", 11000, 11500, 12000, 12500, 13000, 13500, 14000, 14500))

	for _, tc := range []struct {
		title    string
		low, top int64
	}{
		{"Felpa Nike Tech Fleece nera", 5000, 6400}, // another language, same product
		{"Nike Tech Fleece Jogginghose", 2000, 2700},
		{"Tuta Nike Tech Fleece", 11000, 14500},
	} {
		estimate := index.Estimate("de", offer(1, tc.title, 3000), now)
		if estimate == nil || estimate.SampleSize != 8 || estimate.MedianMinor < tc.low || estimate.MedianMinor > tc.top {
			t.Errorf("%q: estimate = %+v, want a median within %d-%d from 8 listings", tc.title, estimate, tc.low, tc.top)
		}
	}
	if estimate := index.Estimate("fr", offer(1, "Nike Tech Fleece Hoodie", 3000), now); estimate != nil {
		t.Fatalf("another region answered: %+v", estimate)
	}
}

func TestEstimateSeparatesPhonesFromCasesAndModels(t *testing.T) {
	index, now := NewIndex(), time.Now()
	phone := func(id int64, title, brand string, price int64) Listing {
		listing := offer(id, title, price)
		listing.Brand, listing.Size = brand, ""
		return listing
	}
	for step := int64(0); step < 10; step++ {
		index.Add("de", []Listing{
			phone(100+step, "iPhone 14 128GB", "Apple iPhone 14", 23000+step*200),
			phone(200+step, "iPhone 14 Pro", "Apple iPhone 14 Pro", 35000+step*200),
			phone(300+step, "Coque iPhone 14", "Apple", 200+step*10),
			phone(400+step, "iPhone 15", "Apple iPhone 15", 42000+step*200),
			phone(500+step, "iPhone 14 defekt", "Apple iPhone 14", 8000+step*100),
		})
	}
	estimate := index.Estimate("de", phone(1, "Apple iPhone 14 128 GB", "Apple", 15000), now)
	if estimate == nil || estimate.SampleSize != 10 || estimate.MedianMinor < 23000 || estimate.MedianMinor > 25000 {
		t.Fatalf("iPhone 14 estimate = %+v", estimate)
	}
	// The title contradicts the model the seller picked; the title is right.
	if estimate := index.Estimate("de", phone(1, "iPhone 11 128gb", "Apple iPhone 14", 14000), now); estimate != nil {
		t.Fatalf("iPhone 11 compared with other models: %+v", estimate)
	}
	if estimate := index.Estimate("de", phone(1, "Display iPhone 14", "Apple iPhone 14", 7000), now); estimate != nil && estimate.MedianMinor > 1000 {
		t.Fatalf("spare part compared with phones: %+v", estimate)
	}
	estimate = index.Estimate("de", phone(1, "Handyhülle iPhone 14", "Apple", 150), now)
	if estimate == nil || estimate.MedianMinor > 400 {
		t.Fatalf("case estimate = %+v", estimate)
	}
}

func TestEstimateConvertsConditions(t *testing.T) {
	index, now := NewIndex(), time.Now()
	index.Add("de", offers(100, "Nike Dunk Low", 5000, 5000, 5000, 5000, 5000, 5000, 5000, 5000))
	worn, unworn := offer(1, "Nike Dunk Low", 4000), offer(2, "Nike Dunk Low", 4000)
	worn.Condition, unworn.Condition = "Gut", "Neuf avec étiquette"
	low, high := index.Estimate("de", worn, now), index.Estimate("de", unworn, now)
	if low == nil || high == nil || low.MedianMinor != 3700 || high.MedianMinor != 7700 {
		t.Fatalf("good = %+v, new with tags = %+v", low, high)
	}
}

func TestConditionMattersLessForElectronics(t *testing.T) {
	index, now := NewIndex(), time.Now()
	var consoles []Listing
	for id := int64(100); id < 114; id++ {
		consoles = append(consoles, offer(id, "PS5 Slim Konsole", 60000))
	}
	index.Add("de", consoles)
	// 650 EUR for a new console is close to the usual price, not a deal.
	unworn, good := offer(1, "PS5 Slim", 65000), offer(2, "PS5 Slim", 50000)
	unworn.Condition, good.Condition = "Neu, mit Etikett", "Gut"
	fresh, used := index.Estimate("de", unworn, now), index.Estimate("de", good, now)
	if fresh == nil || used == nil || fresh.MedianMinor != 69000 || used.MedianMinor != 50500 {
		t.Fatalf("new = %+v, good = %+v", fresh, used)
	}
	if IsDeal(unworn.PriceMinor, "EUR", fresh) {
		t.Fatal("a new console near the usual price was called a deal")
	}
}

func TestEstimateStaysSilentWithoutAgreement(t *testing.T) {
	index, now := NewIndex(), time.Now()
	index.Add("de", offers(100, "Nike Jacke", 500, 1000, 2000, 4000, 8000, 16000, 32000, 64000))
	if estimate := index.Estimate("de", offer(1, "Nike Jacke", 3000), now); estimate != nil {
		t.Fatalf("estimate from scattered prices = %+v", estimate)
	}
	index = NewIndex()
	index.Add("de", offers(100, "Nike Dunk Low", 5000, 5000, 5000, 5000, 5000))
	if estimate := index.Estimate("de", offer(1, "Nike Dunk Low", 3000), now); estimate != nil {
		t.Fatalf("estimate from five listings = %+v", estimate)
	}
	// The listing itself is never evidence for its own price.
	index.Add("de", []Listing{offer(1, "Nike Dunk Low", 3000)})
	if estimate := index.Estimate("de", offer(1, "Nike Dunk Low", 3000), now); estimate != nil {
		t.Fatalf("listing compared with itself: %+v", estimate)
	}
	index.Add("de", offers(200, "Nike Dunk Low", 5000))
	if index.Estimate("de", offer(1, "Nike Dunk Low", 3000), now) == nil {
		t.Fatal("six listings of the same product should be enough")
	}
	if estimate := index.Estimate("de", offer(1, "Nike Dunk Low", 3000), now.Add(ListingMaxAge+time.Hour)); estimate != nil {
		t.Fatalf("estimate from expired listings = %+v", estimate)
	}
}

func TestEstimateCountsOneSellerAtMostTwice(t *testing.T) {
	index, now := NewIndex(), time.Now()
	spam := offers(100, "Nike Dunk Low", 5000, 5000, 5000, 5000, 5000, 5000, 5000, 5000, 5000, 5000)
	for position := range spam {
		spam[position].SellerID = 77
	}
	index.Add("de", spam)
	if estimate := index.Estimate("de", offer(1, "Nike Dunk Low", 3000), now); estimate != nil {
		t.Fatalf("one seller set the market price: %+v", estimate)
	}
}

func TestAddReportsChangesAndStaysBounded(t *testing.T) {
	index := NewIndex()
	if changed := index.Add("de", offers(1, "Nike Dunk", 5000, 0)); len(changed) != 1 {
		t.Fatalf("changed = %v, want only the priced listing", changed)
	}
	if changed := index.Add("de", offers(1, "Nike Dunk", 5000)); len(changed) != 0 {
		t.Fatalf("unchanged listing reported: %v", changed)
	}
	if changed := index.Add("de", offers(1, "Nike Dunk", 4000)); len(changed) != 1 {
		t.Fatalf("price change not reported: %v", changed)
	}
	start := time.Now()
	batch := make([]Listing, 0, MaxListingsPerRegion*11/10)
	for id := int64(1); id <= int64(cap(batch)); id++ {
		listing := offer(id, "Nike Dunk", 5000)
		listing.SeenAt = start.Add(time.Duration(id) * time.Second)
		batch = append(batch, listing)
	}
	index.Add("de", batch)
	if got := index.Len("de"); got != MaxListingsPerRegion {
		t.Fatalf("listings = %d, want %d", got, MaxListingsPerRegion)
	}
	region := index.region("de", false)
	if region.entries[1] != nil || region.entries[int64(len(batch))] == nil {
		t.Fatal("the oldest listings must be evicted first")
	}
	if got := region.documents["nike"]; got != MaxListingsPerRegion {
		t.Fatalf("word count = %d after eviction", got)
	}
}

func TestEstimateIgnoresFewBaitOffers(t *testing.T) {
	now := time.Now()
	prices := func(bait int) []int64 {
		var all []int64
		for number := range 40 {
			if number < bait {
				all = append(all, 30000)
			} else {
				all = append(all, 120000+int64(number)*500)
			}
		}
		return all
	}
	index := NewIndex()
	index.Add("de", offers(100, "Sony PS5 Pro", prices(12)...))
	estimate := index.Estimate("de", offer(1, "PS5 Pro", 100000), now)
	if estimate == nil || estimate.Confidence != ConfidenceHigh || estimate.SampleSize != 28 || estimate.MedianMinor < 120000 {
		t.Fatalf("bait offers hid the price: %+v", estimate)
	}
	// Two prices for one title are no price level.
	index = NewIndex()
	index.Add("de", offers(100, "Sony PS5 Pro", prices(18)...))
	if estimate := index.Estimate("de", offer(1, "PS5 Pro", 100000), now); estimate != nil {
		t.Fatalf("estimate from two price levels = %+v", estimate)
	}
}

// clothing builds an index with several brands, so the region can tell words
// that describe from words that name a product.
func clothing(detroit, plainPrice int64) *Index {
	var all []Listing
	id := int64(100)
	add := func(title, brand string, price int64) {
		id++
		all = append(all, Listing{ID: id, SellerID: id, Title: title, Brand: brand, Condition: "Sehr gut", PriceMinor: price, Currency: "EUR", SeenAt: time.Now()})
	}
	for _, brand := range []string{"Zara", "Puma", "Nike", "Lacoste", "Levis", "Wrangler", "Hollister"} {
		for range 5 {
			add(brand+" chemise carreaux", brand, 1000)
		}
	}
	for number := range int64(40) {
		add([]string{"Veste Carhartt", "Carhartt Jacke carreaux"}[number%2], "Carhartt", plainPrice+number*20)
		add("Carhartt Detroit Jacket", "Carhartt", detroit+number*20)
	}
	for range 100 {
		add("Mug", "Ikea", 300)
	}
	index := NewIndex()
	index.Add("de", all)
	return index
}

func TestPlainClothingHasAUsualPrice(t *testing.T) {
	index, now := clothing(10000, 4000), time.Now()
	jacket := func(title string, price int64) Listing {
		return Listing{ID: 1, SellerID: 1, Title: title, Brand: "Carhartt", Condition: "Sehr gut", PriceMinor: price, Currency: "EUR", SeenAt: now}
	}
	for _, tc := range []struct {
		title    string
		low      int64
		high     int64
		reliable bool
	}{
		{"Carhartt jacket", 4000, 5000, true},
		{"Carhartt jacket carreaux", 4000, 5000, true},           // many brands use the word
		{"Carhartt Detroit jacket carreaux", 10000, 11000, true}, // one brand uses the name
		{"Carhartt Detroit jacket #C56", 10000, 11000, true},     // a stock number
	} {
		item := jacket(tc.title, tc.low*7/10)
		estimate := index.Estimate("de", item, now)
		if estimate == nil || estimate.MedianMinor < tc.low || estimate.MedianMinor > tc.high || (estimate.Confidence == ConfidenceHigh) != tc.reliable {
			t.Fatalf("%q: %+v, want a median of %d to %d", tc.title, estimate, tc.low, tc.high)
		}
		if !IsDeal(item.PriceMinor, "EUR", estimate) {
			t.Errorf("%q at %d is a deal", tc.title, item.PriceMinor)
		}
	}
	// A name nobody else uses may be anything, so it gets no verdict.
	if estimate := index.Estimate("de", jacket("Carhartt Santa Fe jacket", 2800), now); estimate != nil && estimate.Confidence == ConfidenceHigh {
		t.Fatalf("an unknown product got a reliable price: %+v", estimate)
	}
}

func TestRelevantListingsOutliveOthers(t *testing.T) {
	index := NewIndex()
	relevant := offer(1, "Carhartt Detroit", 9000)
	relevant.Relevant, relevant.SeenAt = true, time.Now().Add(-48*time.Hour)
	seenByAnother := offer(2, "Carhartt Detroit", 9000)
	seenByAnother.SeenAt = relevant.SeenAt
	index.Add("de", []Listing{relevant, seenByAnother})
	seenByAnother.Relevant = true
	if changed := index.Add("de", []Listing{seenByAnother}); len(changed) != 1 || !changed[0].Relevant {
		t.Fatalf("a listing that became relevant must be reported once: %+v", changed)
	}
	seenByAnother.Relevant = false
	if changed := index.Add("de", []Listing{seenByAnother}); len(changed) != 0 {
		t.Fatalf("a relevant listing stays relevant: %+v", changed)
	}
	batch := make([]Listing, 0, MaxListingsPerRegion*11/10)
	for id := int64(10); len(batch) < cap(batch); id++ {
		batch = append(batch, offer(id, "Nike Dunk", 5000))
	}
	index.Add("de", batch)
	region := index.region("de", false)
	if index.Len("de") != MaxListingsPerRegion || region.entries[1] == nil || region.entries[2] == nil {
		t.Fatal("listings of other searches pushed out the relevant ones")
	}
}

func TestRegionsShareTheMemory(t *testing.T) {
	if Limit(0) != MaxListingsPerRegion || Limit(1) != MaxListingsPerRegion || Limit(16)*16 > MaxListings {
		t.Fatalf("limits = %d, %d, %d", Limit(0), Limit(1), Limit(16))
	}
	index := NewIndex()
	index.Add("de", offers(1, "Nike Dunk", 5000))
	index.Add("fr", offers(1, "Nike Dunk", 5000))
	wanted := map[string]bool{"de": true}
	for number := range 99 {
		wanted[string(rune('A'+number))] = true
	}
	index.Keep(wanted)
	if index.Len("de") != 1 || index.Len("fr") != 0 {
		t.Fatalf("de = %d, fr = %d, want only the wanted region", index.Len("de"), index.Len("fr"))
	}
	batch := make([]Listing, 0, 3000)
	for id := int64(1); id <= 3000; id++ {
		batch = append(batch, offer(id, "Nike Dunk", 5000))
	}
	index.Add("de", batch)
	if got := index.Len("de"); got != Limit(100) {
		t.Fatalf("listings = %d, want the share of one region in a hundred, %d", got, Limit(100))
	}
}

func TestIsDeal(t *testing.T) {
	estimate := &Estimate{MedianMinor: 5000, P25Minor: 4200, P75Minor: 6000, Confidence: ConfidenceHigh}
	for _, tc := range []struct {
		price    int64
		currency string
		want     bool
	}{
		{3900, "EUR", true},
		{4100, "EUR", false}, // cheap, but only 18 % below the median
		{0, "EUR", false},
		{2200, "EUR", false}, // 56 % below: check it first
		{3900, "CZK", false}, // 11 CZK saved is small change
	} {
		if got := IsDeal(tc.price, tc.currency, estimate); got != tc.want {
			t.Errorf("IsDeal(%d %s) = %v, want %v", tc.price, tc.currency, got, tc.want)
		}
	}
	// 40 % below the median is normal where a quarter of the offers is cheaper.
	if IsDeal(3000, "EUR", &Estimate{MedianMinor: 5000, P25Minor: 2800, P75Minor: 6100, Confidence: ConfidenceHigh}) {
		t.Error("a price inside the usual range is not a deal")
	}
	if IsDeal(200, "EUR", &Estimate{MedianMinor: 400, P25Minor: 300, P75Minor: 500, Confidence: ConfidenceHigh}) {
		t.Error("saving 2 EUR is not a deal")
	}
	if IsDeal(3900, "EUR", &Estimate{MedianMinor: 5000, P25Minor: 4200, P75Minor: 6000, Confidence: ConfidenceMedium}) {
		t.Error("a rough comparison cannot prove a deal")
	}
}

func TestParseConditionIgnoresLanguage(t *testing.T) {
	for label, want := range map[string]Condition{
		"Sehr gut": ConditionVeryGood, "Très bon état": ConditionVeryGood, "Nowy z metką": ConditionNewWithTags,
		"Nový bez visačky": ConditionNewWithoutTags, "good": ConditionGood, "XL": ConditionUnknown, "": ConditionUnknown,
	} {
		if got := ParseCondition(label); got != want {
			t.Errorf("ParseCondition(%q) = %d, want %d", label, got, want)
		}
	}
}
