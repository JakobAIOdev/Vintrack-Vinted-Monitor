package scraper

import (
	"fmt"
	"hash/fnv"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"vintrack-worker/internal/model"
)

const (
	catalogBackfillSize = 96
	// Vinted answers a repeated search from a result it keeps for 120 seconds
	// after computing it. A spelling that rests longer than that is computed
	// again on its next request, so it returns current listings. The margin
	// exceeds the repeat interval, so a spelling that was filled late in its
	// slot moves back to the start of it within a few rounds.
	catalogVariantPeriod = 130 * time.Second
	// Repeats within a slot normally return the same stored result. They stay
	// frequent enough to notice when another client filled it earlier.
	catalogRepeatInterval  = 5 * time.Second
	catalogVariantsDefault = 24
	catalogVariantsMax     = 24
	// After Vinted refuses a request, a monitor uses at most this many
	// spellings for a while and so asks for fewer newly computed results.
	catalogVariantsReduced      = 8
	catalogVariantsReducedPause = 15 * time.Minute
	// An upper price bound that excludes no listing.
	catalogUnlimitedPrice = 1_000_000
	// Vinted keeps price bounds as 32-bit floats. From here on they are too
	// coarse for cents, and several spellings would share one stored result.
	catalogWholePriceSteps = 100_000
)

// catalogVariants is a set of equivalent spellings of one search. Each spelling
// has its own stored result at Vinted, so requesting them in turn shortens the
// wait for new listings without sending more requests.
type catalogVariants struct {
	urls   []string
	period time.Duration
	offset time.Duration
}

func configuredCatalogVariants() int {
	return min(max(getEnvInt("CATALOG_VARIANTS", catalogVariantsDefault), 1), catalogVariantsMax)
}

func newCatalogVariants(catalogURL string, limit int) catalogVariants {
	// The offset depends only on the search. Monitors with the same search use
	// the same spelling at the same time and share its fresh result, while
	// different searches do not all start their slots together.
	hash := fnv.New64a()
	_, _ = hash.Write([]byte(catalogURL))
	return catalogVariants{
		urls:   equivalentCatalogURLs(catalogURL, limit),
		period: catalogVariantPeriod,
		offset: time.Duration(hash.Sum64() % uint64(catalogVariantPeriod)),
	}
}

// at returns the spelling for now, its slot number and when the slot ends.
func (v catalogVariants) at(now time.Time) (string, int64, time.Time) {
	slotLength := v.period / time.Duration(len(v.urls))
	position := now.UnixNano() + int64(v.offset)
	slot := position / int64(slotLength)
	endsAt := now.Add(slotLength - time.Duration(position%int64(slotLength)))
	return v.urls[slot%int64(len(v.urls))], slot, endsAt
}

// catalogCheckInterval returns the time from the start of this check to the start
// of the next one. Once all searches were fetched in their current slot, faster
// repeats would only return the same stored results. It never checks faster than
// configured.
func catalogCheckInterval(configured time.Duration, searches []catalogVariants, fetchedSlots []int64, cycleStart, now time.Time) time.Duration {
	wait := catalogRepeatInterval * 3 / 2
	for index, search := range searches {
		if len(search.urls) < 2 {
			return configured
		}
		_, slot, endsAt := search.at(now)
		if fetchedSlots[index] != slot {
			return configured
		}
		// A repeat shortly before the next spelling is due would be wasted.
		remaining := endsAt.Sub(now)
		if remaining >= catalogRepeatInterval*3/2 {
			remaining = catalogRepeatInterval
		}
		wait = min(wait, remaining)
	}
	// The cycle jitter may wake the monitor early. Waking just before the next
	// spelling would repeat the old one and delay the new one.
	return max(configured, now.Sub(cycleStart)+wait+monitorCycleJitterMS*time.Millisecond)
}

// catalogRefused reports whether Vinted refused any attempt of a check, even if
// a later attempt succeeded.
func catalogRefused(attempts []catalogFetchAttempt) bool {
	return slices.ContainsFunc(attempts, func(attempt catalogFetchAttempt) bool {
		return attempt.status == 403 || attempt.status == 429
	})
}

// equivalentCatalogURLs returns limit spellings of the same search, starting
// with the unchanged one. They differ only in the upper price bound. A search
// without one gets a bound that excludes nothing. An existing bound is raised by
// a few cents, or whole units if it is large, and withinMaximumPrice removes the
// listings between the two.
func equivalentCatalogURLs(catalogURL string, limit int) []string {
	urls := []string{catalogURL}
	parsed, err := url.Parse(catalogURL)
	if err != nil {
		return urls
	}
	params := parsed.Query()
	maximum, err := strconv.Atoi(params.Get("price_to"))
	if err != nil && params.Has("price_to") {
		return urls
	}
	if err != nil {
		maximum = catalogUnlimitedPrice
	}
	for step := 1; step < limit; step++ {
		if maximum >= catalogWholePriceSteps {
			params.Set("price_to", strconv.Itoa(maximum+step))
		} else {
			params.Set("price_to", fmt.Sprintf("%d.%02d", maximum, step))
		}
		parsed.RawQuery = params.Encode()
		urls = append(urls, parsed.String())
	}
	return urls
}

// withinMaximumPrice drops listings above the monitor's maximum price. Vinted
// compares the item price without fees, and so does this.
func withinMaximumPrice(items []model.VintedItem, maximum *int) []model.VintedItem {
	if maximum == nil {
		return items
	}
	return slices.DeleteFunc(items, func(item model.VintedItem) bool {
		price, err := strconv.ParseFloat(strings.TrimSpace(item.Price.Amount), 64)
		return err == nil && price > float64(*maximum)
	})
}

// catalogBackfillURL returns the larger page for a result that is probably cut
// off. New listings arrive in batches, so a page with hardly any known listing
// means that more of them follow. The larger page reads the same stored result.
// Vinted leaves some listings out of a page, so a cut-off page is often a few
// short of its size.
func catalogBackfillURL(catalogURL string, items []model.VintedItem, localSeen map[int64]time.Time) (string, bool) {
	parsed, err := url.Parse(catalogURL)
	if err != nil {
		return "", false
	}
	params := parsed.Query()
	pageSize, err := strconv.Atoi(params.Get("per_page"))
	if err != nil || pageSize >= catalogBackfillSize || len(items) < pageSize/2 {
		return "", false
	}
	known := 0
	for _, item := range items {
		if _, exists := localSeen[item.ID]; exists {
			known++
		}
	}
	if known > len(items)/5 {
		return "", false
	}
	params.Set("per_page", strconv.Itoa(catalogBackfillSize))
	parsed.RawQuery = params.Encode()
	return parsed.String(), true
}

// unseenCatalogItems returns the listings above the baseline that this task has
// not seen yet and marks the whole page as seen.
func unseenCatalogItems(items []model.VintedItem, localSeen map[int64]time.Time, baseline catalogBaseline, now time.Time) []model.VintedItem {
	unseen := make([]model.VintedItem, 0, len(items))
	for _, item := range items {
		if _, exists := localSeen[item.ID]; !exists {
			unseen = append(unseen, item)
		}
		localSeen[item.ID] = now
	}
	unseen, _ = baseline.filter(unseen)
	return unseen
}
