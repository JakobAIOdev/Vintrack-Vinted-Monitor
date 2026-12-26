package market

import "strings"

// Copies are often sold by many accounts at once. Each of them posts the same
// unusual title again and again, once per size. Private sellers share plain
// titles such as "Asics Kayano 14", but hardly any of them has three of one
// kind, so the share of repeating accounts tells the two apart.
const (
	massOfferRepeats = 3 // offers under one title that make an account repeat
	massOfferSellers = 4 // repeating accounts needed
	massOfferShare   = 3 // at least one in this many accounts must repeat
	massOfferWords   = 2 // unusual words the title needs
)

// wordingUse counts the offers under one wording per account.
type wordingUse struct {
	sellers   map[int64]int
	repeating int
}

// wordingOf returns the words that name a product, or "" when there are too
// few to recognise a title by. Sizes, colors and the kind of item are left out.
func wordingOf(item *features) string {
	if len(item.identity) < massOfferWords {
		return ""
	}
	return strings.Join(item.identity, " ")
}

func (r *regionIndex) countWording(item *entry, change int) {
	seller := item.listing.SellerID
	if item.wording == "" || seller == 0 {
		return
	}
	use := r.wordings[item.wording]
	if use == nil {
		use = &wordingUse{sellers: make(map[int64]int)}
		r.wordings[item.wording] = use
	}
	before := use.sellers[seller]
	after := before + change
	if before < massOfferRepeats && after >= massOfferRepeats {
		use.repeating++
	} else if before >= massOfferRepeats && after < massOfferRepeats {
		use.repeating--
	}
	if after > 0 {
		use.sellers[seller] = after
		return
	}
	delete(use.sellers, seller)
	if len(use.sellers) == 0 {
		delete(r.wordings, item.wording)
	}
}

// massOffered must be called with the region locked.
func (r *regionIndex) massOffered(wording string) bool {
	use := r.wordings[wording]
	return use != nil && use.repeating >= massOfferSellers && use.repeating*massOfferShare >= len(use.sellers)
}

// MassOffer reports whether many accounts keep posting a listing's title.
func (x *Index) MassOffer(regionName string, listing Listing) bool {
	if x == nil {
		return false
	}
	region := x.region(regionName, false)
	if region == nil {
		return false
	}
	item := extractFeatures(listing)
	region.mu.RLock()
	defer region.mu.RUnlock()
	return region.massOffered(wordingOf(&item))
}
