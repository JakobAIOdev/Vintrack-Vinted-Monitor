package market

import (
	"math"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	// MaxListingsPerRegion bounds memory, roughly 1.5 KB each, and the cost of
	// one estimate. A busy region fills half of it in a day and a half, and
	// rare products need offers from more than one day.
	MaxListingsPerRegion = 40000
	// MaxListings bounds all regions together. They share it equally, so
	// turning the feature on everywhere cannot exhaust the worker's memory.
	MaxListings = 160000
	// ListingMaxAge is how long an asking price counts as current.
	ListingMaxAge = 30 * 24 * time.Hour

	minSimilarity        = 0.25
	minSimilarityUntyped = 0.40 // nothing in the title names the kind of product
	minSimilarityNoBrand = 0.55 // listings without any brand to anchor them
	rareWordDocuments    = 2
	maxComparables       = 30
	// maxSameProduct is far higher for offers that name the same product. The
	// most similar titles alone are no fair sample: a bare "PlayStation 5" is
	// typical of bait, while honest sellers describe what they sell.
	maxSameProduct = 400
	minComparables = 8
	minSameColor   = 15
	minSameProduct = 6 // fewer are enough when they name the same product
	maxPerSeller   = 2
	exampleCount   = 4

	// otherThingShare: below a tenth of the usual price an offer is a case, a
	// part or a placeholder price, whatever language its title is in.
	otherThingShare = 10

	// maxLogSpread is the widest interquartile range, in log price, that still
	// describes a price level: P75 at most ~2.2 times P25. Beyond that the
	// comparables disagree too much and no estimate is given.
	maxLogSpread = 0.80
	// highConfidenceRange is the same limit for calling something a deal:
	// P75 at most ~1.7 times P25. Popular sneakers in one condition already
	// spread by ~1.6.
	highConfidenceRange = 0.55
	// manySameProduct comparables pin the usual price down even when single
	// sellers disagree more, so the limit is wider for them: P75 at most ~2
	// times P25. Without it one odd price decides whether a bargain counts.
	manySameProduct         = 30
	highConfidenceRangeMany = 0.70

	// Shares of the product words two titles must have in common to name the
	// same product, seen from the item and from the comparable.
	sameProductShare      = 0.6
	sameProductShareOther = 0.5
)

const (
	ConfidenceHigh   = "high"
	ConfidenceMedium = "medium"
)

// Listing is one public offer with its asking price.
type Listing struct {
	ID         int64
	SellerID   int64
	Title      string
	Brand      string
	Size       string
	Condition  string
	PriceMinor int64
	Currency   string
	URL        string
	ImageURL   string
	SeenAt     time.Time
	// Categories are the comma-separated category IDs of the search that found
	// the listing, or empty for a search in all categories.
	Categories string
	// Relevant marks a listing found by a search of a member who uses market
	// prices. Other searches of the region only fill the space that is left.
	Relevant bool
}

// Example is a comparable listing shown to the member as evidence.
type Example struct {
	ID         int64  `json:"id"`
	Title      string `json:"title"`
	PriceMinor int64  `json:"price_minor"`
	Condition  string `json:"condition,omitempty"`
	URL        string `json:"url"`
	ImageURL   string `json:"image_url,omitempty"`
}

// Estimate describes what comparable listings cost, converted to the
// condition of the item they are compared with.
type Estimate struct {
	MedianMinor int64
	P25Minor    int64
	P75Minor    int64
	SampleSize  int
	Confidence  string
	Examples    []Example
}

type entry struct {
	listing    Listing
	features   features
	categories []int
	condition  Condition
	logPrice   float64
	// implausible marks a price no genuine item of the brand has, or a title
	// that hides the brand. Neither is evidence for a market price.
	implausible bool
	wording     string // see wordingOf
}

// Index keeps recent listings per region. It is safe for concurrent use.
type Index struct {
	mu      sync.Mutex
	regions map[string]*regionIndex
	limit   atomic.Int64 // listings per region
}

type regionIndex struct {
	mu      sync.RWMutex
	entries map[int64]*entry
	// documents counts the listings each word occurs in, so rare words such as
	// a model name weigh more than "black" or "size".
	documents map[string]int
	// wordings finds one title that many accounts offer over and over.
	wordings map[string]*wordingUse
	// common holds the words that name no product, see countCommonWords.
	common    map[string]struct{}
	uncounted int           // listings added since
	deals     []postedOffer // see NewDeal
}

func NewIndex() *Index {
	index := &Index{regions: make(map[string]*regionIndex)}
	index.limit.Store(MaxListingsPerRegion)
	return index
}

// Limit returns how many listings each of so many regions may keep.
func Limit(regions int) int {
	return min(MaxListingsPerRegion, MaxListings/max(1, regions))
}

// Keep drops every region that is not wanted and divides the memory among the
// others. A region above its new share shrinks with its next page.
func (x *Index) Keep(wanted map[string]bool) {
	x.limit.Store(int64(Limit(len(wanted))))
	x.mu.Lock()
	defer x.mu.Unlock()
	for name := range x.regions {
		if !wanted[name] {
			delete(x.regions, name)
		}
	}
}

func (x *Index) region(name string, create bool) *regionIndex {
	name = strings.ToLower(strings.TrimSpace(name))
	x.mu.Lock()
	defer x.mu.Unlock()
	region := x.regions[name]
	if region == nil && create {
		region = &regionIndex{entries: make(map[int64]*entry), documents: make(map[string]int), wordings: make(map[string]*wordingUse)}
		x.regions[name] = region
	}
	return region
}

// Add stores listings and returns those that are new, changed their price or
// became relevant.
// Callers must only pass pages fetched without a price limit: a page cut off
// at 40 EUR would make every listing look expensive.
func (x *Index) Add(regionName string, listings []Listing) []Listing {
	if x == nil || len(listings) == 0 {
		return nil
	}
	region := x.region(regionName, true)
	region.mu.Lock()
	defer region.mu.Unlock()
	var changed []Listing
	for _, listing := range listings {
		if listing.ID == 0 || listing.PriceMinor <= 0 {
			continue
		}
		if existing := region.entries[listing.ID]; existing != nil {
			if listing.Categories == "" {
				listing.Categories = existing.listing.Categories
			}
			listing.Relevant = listing.Relevant || existing.listing.Relevant
			if existing.listing.PriceMinor == listing.PriceMinor && existing.listing.Categories == listing.Categories &&
				existing.listing.Relevant == listing.Relevant {
				if listing.SeenAt.After(existing.listing.SeenAt) {
					existing.listing.SeenAt = listing.SeenAt
				}
				continue
			}
			region.remove(listing.ID)
		}
		item := newEntry(listing)
		region.entries[listing.ID] = item
		for _, token := range item.features.tokens {
			region.documents[token]++
		}
		region.countWording(item, 1)
		region.uncounted++
		changed = append(changed, listing)
	}
	// Evicting in batches keeps the sort rare.
	if limit := int(x.limit.Load()); len(region.entries) > limit+limit/20 {
		region.evict(limit)
	}
	if region.uncounted >= commonWordRefresh || region.common == nil && region.uncounted >= commonWordFirst {
		region.countCommonWords()
	}
	return changed
}

func newEntry(listing Listing) *entry {
	item := &entry{
		listing:    listing,
		features:   extractFeatures(listing),
		categories: parseCategories(listing.Categories),
		condition:  ParseCondition(listing.Condition),
		logPrice:   math.Log(float64(listing.PriceMinor)),
	}
	item.implausible = belowPriceFloor(listing, &item.features) || DisguisedBrand(listing.Title, listing.Brand)
	item.wording = wordingOf(&item.features)
	return item
}

func (r *regionIndex) remove(id int64) {
	existing := r.entries[id]
	if existing == nil {
		return
	}
	for _, token := range existing.features.tokens {
		if r.documents[token] <= 1 {
			delete(r.documents, token)
		} else {
			r.documents[token]--
		}
	}
	r.countWording(existing, -1)
	delete(r.entries, id)
}

func (r *regionIndex) evict(limit int) {
	all := make([]*entry, 0, len(r.entries))
	for _, item := range r.entries {
		all = append(all, item)
	}
	// Busy searches nobody compares prices for would otherwise push out the
	// offers of a rare product within hours.
	sort.Slice(all, func(i, j int) bool {
		if all[i].listing.Relevant != all[j].listing.Relevant {
			return !all[i].listing.Relevant
		}
		return all[i].listing.SeenAt.Before(all[j].listing.SeenAt)
	})
	for _, item := range all[:max(0, len(all)-limit)] {
		r.remove(item.listing.ID)
	}
}

// Len returns the number of listings known for a region.
func (x *Index) Len(regionName string) int {
	if x == nil {
		return 0
	}
	region := x.region(regionName, false)
	if region == nil {
		return 0
	}
	region.mu.RLock()
	defer region.mu.RUnlock()
	return len(region.entries)
}

type match struct {
	entry      *entry
	similarity float64
	logPrice   float64
	same       bool // names the same product in much the same words
	model      bool // is the same shoe, whatever else the title says
}

// Estimate compares an item with similar listings in its region. It returns
// nil unless enough of them agree on a price level: a missing estimate is
// better than a wrong one.
//
// Listings of the same product give a price that a deal can be measured
// against. When there are too few, merely similar listings still show the
// usual range, but never with high confidence.
func (x *Index) Estimate(regionName string, item Listing, now time.Time) *Estimate {
	estimate := x.estimate(regionName, item, now)
	if estimate != nil && estimate.Confidence == ConfidenceHigh && item.PriceMinor*otherThingShare < estimate.MedianMinor {
		return nil
	}
	return estimate
}

func (x *Index) estimate(regionName string, item Listing, now time.Time) *Estimate {
	if x == nil || item.PriceMinor <= 0 {
		return nil
	}
	region := x.region(regionName, false)
	target := newEntry(item)
	if region == nil || target.features.special&incomparable != 0 {
		return nil
	}
	// Copies have no market price, and next to the genuine product each of
	// them would look like a bargain.
	if DisguisedBrand(item.Title, item.Brand) || x.MassOffer(regionName, item) {
		return nil
	}
	matches, plain := region.similar(target, now)
	if plain {
		same := selectMatches(matches, target, true)
		if len(same) >= manySameProduct {
			if estimate := summarize(same, highConfidenceRange); estimate != nil && estimate.Confidence == ConfidenceHigh {
				return estimate
			}
		}
	} else if target.features.identifiable() {
		same := selectMatches(matches, target, true)
		// Some colors of a shoe cost more than others. With enough offers a
		// color has a price of its own, otherwise the shoe has to do.
		if len(same) < minSameColor && target.features.shoe {
			for index := range matches {
				matches[index].same = matches[index].same || matches[index].model
			}
			same = selectMatches(matches, target, true)
		}
		if len(same) >= minSameProduct {
			limit := highConfidenceRange
			if len(same) >= manySameProduct {
				limit = highConfidenceRangeMany
			}
			if estimate := summarize(same, limit); estimate != nil {
				return estimate
			}
		}
	}
	similar := selectMatches(matches, target, false)
	if len(similar) < minComparables {
		return nil
	}
	return summarize(similar, 0)
}

// similar returns every comparable listing, most similar first, and whether
// the target is a plain item without a product name.
func (r *regionIndex) similar(target *entry, now time.Time) ([]match, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	target = r.withoutStockNumbers(target)
	total := float64(len(r.entries))
	weight := func(token string) float64 {
		documents := r.documents[token]
		if documents < rareWordDocuments {
			// Typos and one-off words cannot match anything. At full weight
			// they would drown the words that do.
			return 1
		}
		value := math.Log(1 + total/float64(1+documents))
		return value * value
	}
	threshold := minSimilarity
	if target.features.types == 0 {
		threshold = minSimilarityUntyped
	}
	if len(target.features.brand) == 0 {
		threshold = minSimilarityNoBrand
	}
	targetWeights := make(map[string]float64, len(target.features.tokens))
	targetNorm := 0.0
	for _, token := range target.features.tokens {
		value := weight(token)
		targetWeights[token] = value
		targetNorm += value
	}
	// Common words say nothing about which product a piece of clothing is.
	identityWeight := weight
	if target.features.types&everydayTypes != 0 {
		identityWeight = func(token string) float64 {
			if has(r.common, token) {
				return 0
			}
			return weight(token)
		}
	}
	plain := target.features.plain(r.common)
	var matches []match
	for id, candidate := range r.entries {
		if id == target.listing.ID || candidate.implausible || now.Sub(candidate.listing.SeenAt) > ListingMaxAge ||
			!target.features.comparable(&candidate.features) || !categoriesMatch(target.categories, candidate.categories) ||
			r.massOffered(candidate.wording) {
			continue
		}
		shared, candidateNorm := 0.0, 0.0
		for _, token := range candidate.features.tokens {
			if value, ok := targetWeights[token]; ok {
				shared += value
				candidateNorm += value
			} else {
				candidateNorm += weight(token)
			}
		}
		if shared == 0 {
			continue
		}
		similarity := shared / math.Sqrt(targetNorm*candidateNorm)
		same, model := target.features.sameProduct(&candidate.features, identityWeight), target.features.sameShoe(&candidate.features)
		if plain {
			same = target.features.types == candidate.features.types && candidate.features.plain(r.common)
		}
		if similarity < threshold {
			// A long title shares few of its words with a short one, even
			// when both name the same shoe.
			if !model {
				continue
			}
			same, similarity = false, threshold
		}
		matches = append(matches, match{
			entry: candidate, similarity: similarity,
			logPrice: candidate.logPrice + conditionAdjustment(target.features.types, target.condition, candidate.condition),
			same:     same,
			model:    model,
		})
	}
	sort.Slice(matches, func(i, j int) bool {
		if matches[i].similarity != matches[j].similarity {
			return matches[i].similarity > matches[j].similarity
		}
		return matches[i].entry.listing.ID > matches[j].entry.listing.ID
	})
	return matches, plain
}

// selectMatches picks the comparables that count. One seller listing the same
// thing ten times is one opinion on its price.
func selectMatches(matches []match, target *entry, sameOnly bool) []match {
	perSeller := make(map[int64]int)
	limit := maxComparables
	if sameOnly {
		limit = maxSameProduct
	}
	var kept []match
	for _, candidate := range matches {
		if sameOnly && !candidate.same {
			continue
		}
		if seller := candidate.entry.listing.SellerID; seller != 0 {
			if seller == target.listing.SellerID || perSeller[seller] >= maxPerSeller {
				continue
			}
			perSeller[seller]++
		}
		kept = append(kept, candidate)
		if len(kept) == limit {
			break
		}
	}
	return kept
}

// summarize turns comparables into an estimate. It is of high confidence when
// their spread stays within reliable, and never when that is zero.
func summarize(matches []match, reliable float64) *Estimate {
	byPrice := slices.Clone(matches)
	sort.Slice(byPrice, func(i, j int) bool { return byPrice[i].logPrice < byPrice[j].logPrice })
	p25, median, p75 := quartiles(byPrice)
	if reliable > 0 && len(matches) >= manySameProduct && p75-p25 > reliable {
		// What is left always agrees better, so it has to agree well.
		if kept := withoutImplausible(byPrice); len(kept) < len(byPrice) {
			if low, middle, high := quartiles(kept); high-low <= highConfidenceRange {
				byPrice, p25, median, p75 = kept, low, middle, high
			}
		}
	}
	spread := p75 - p25
	if spread > maxLogSpread {
		return nil
	}
	confidence := ConfidenceMedium
	if spread <= reliable {
		confidence = ConfidenceHigh
	}
	return &Estimate{
		MedianMinor: roundPrice(math.Exp(median)),
		P25Minor:    roundPrice(math.Exp(p25)),
		P75Minor:    roundPrice(math.Exp(p75)),
		SampleSize:  len(byPrice),
		Confidence:  confidence,
		Examples:    examplesFrom(matches),
	}
}

func quartiles(byPrice []match) (p25, median, p75 float64) {
	return weightedQuantile(byPrice, 0.25), weightedQuantile(byPrice, 0.50), weightedQuantile(byPrice, 0.75)
}

// withoutImplausible drops the prices of one product that would be called
// suspicious themselves, and those as far above the usual price. A few bait
// offers must not hide what everybody else asks. When they are not few, the
// offers disagree and all of them stay.
func withoutImplausible(byPrice []match) []match {
	limit := math.Log(100.0 / suspiciousPercent)
	median := weightedQuantile(byPrice, 0.5)
	kept := make([]match, 0, len(byPrice))
	for _, item := range byPrice {
		if math.Abs(item.logPrice-median) < limit {
			kept = append(kept, item)
		}
	}
	if len(kept) < minSameProduct || len(kept)*3 < len(byPrice)*2 {
		return byPrice
	}
	return kept
}

func examplesFrom(matches []match) []Example {
	examples := make([]Example, 0, exampleCount)
	for _, candidate := range matches[:min(exampleCount, len(matches))] {
		listing := candidate.entry.listing
		examples = append(examples, Example{
			ID: listing.ID, Title: listing.Title, PriceMinor: listing.PriceMinor,
			Condition: listing.Condition, URL: listing.URL, ImageURL: listing.ImageURL,
		})
	}
	return examples
}

// weightedQuantile interpolates between the midpoints of the similarity
// weights. The matches must be sorted by price.
func weightedQuantile(matches []match, quantile float64) float64 {
	total := 0.0
	for _, item := range matches {
		total += item.similarity
	}
	position, previous := 0.0, math.Inf(-1)
	for index, item := range matches {
		middle := (position + item.similarity/2) / total
		if middle >= quantile {
			if index == 0 {
				return item.logPrice
			}
			share := (quantile - previous) / (middle - previous)
			return matches[index-1].logPrice + share*(item.logPrice-matches[index-1].logPrice)
		}
		position += item.similarity
		previous = middle
	}
	return matches[len(matches)-1].logPrice
}

// roundPrice drops digits that would suggest false precision.
func roundPrice(minor float64) int64 {
	step := 50.0
	switch {
	case minor >= 50000:
		step = 500
	case minor >= 1000:
		step = 100
	}
	return max(1, int64(math.Round(minor/step)*step))
}
