package market

import (
	"slices"
	"strings"
	"unicode"
)

const (
	// maxRememberedDeals bounds the deals kept per region, several days' worth.
	maxRememberedDeals = 2000
	// repostPricePercent: an offer that comes back this much cheaper, in
	// percent of its earlier price, is news again.
	repostPricePercent = 90
)

// postedOffer is what stays the same when an account takes a listing down and
// posts it again to be found as new.
type postedOffer struct {
	id, seller, priceMinor int64
	title, size            string
}

func offerOf(listing Listing) postedOffer {
	return postedOffer{
		id: listing.ID, seller: listing.SellerID, priceMinor: listing.PriceMinor,
		title: plainTitle(listing.Title), size: strings.ToLower(strings.TrimSpace(listing.Size)),
	}
}

// repeats reports whether o is a later copy of an earlier offer. Listing IDs
// grow over time, so of two copies on one page only the newer one repeats.
func (o postedOffer) repeats(earlier postedOffer) bool {
	return earlier.seller == o.seller && earlier.id < o.id &&
		o.priceMinor*100 > earlier.priceMinor*repostPricePercent &&
		earlier.title == o.title && earlier.size == o.size
}

// NewDeal reports whether a listing that qualifies as a deal is one for the
// first time. Accounts that post the same offer again and again would
// otherwise produce a new deal every hour.
func (x *Index) NewDeal(regionName string, listing Listing) bool {
	if x == nil || listing.SellerID == 0 {
		return true
	}
	candidate := offerOf(listing)
	if candidate.title == "" {
		return true
	}
	region := x.region(regionName, true)
	region.mu.Lock()
	defer region.mu.Unlock()
	for _, known := range region.entries {
		// Comparing the account first keeps the scan cheap.
		if known.listing.SellerID == candidate.seller && candidate.repeats(offerOf(known.listing)) {
			return false
		}
	}
	// Pages of a search with a price limit never reach the entries, so the
	// deals found there are remembered separately.
	if slices.ContainsFunc(region.deals, candidate.repeats) {
		return false
	}
	if !slices.ContainsFunc(region.deals, func(known postedOffer) bool { return known.id == candidate.id }) {
		if len(region.deals) >= maxRememberedDeals {
			region.deals = slices.Delete(region.deals, 0, len(region.deals)-maxRememberedDeals+1)
		}
		region.deals = append(region.deals, candidate)
	}
	return true
}

// plainTitle drops case, punctuation and emoji, which often change between
// two copies of an offer.
func plainTitle(title string) string {
	return strings.Join(strings.FieldsFunc(strings.ToLower(title), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	}), " ")
}
