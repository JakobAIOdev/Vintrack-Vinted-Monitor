package scraper

import (
	"slices"
	"strings"
	"unicode"

	"vintrack-worker/internal/market"
	"vintrack-worker/internal/model"
)

// Heuristic risk hints for a listing. They point at listings worth a closer
// look; none of them proves that an item is counterfeit, and the UI must say
// so. Keep the rules cheap: they run for every claimed item.

// replicaTerms are whole words that sellers use for replicas. Ambiguous words
// such as "fake" (fake fur), "copy" (game copies) or "inspired" are left out
// because they mostly describe genuine listings.
var replicaTerms = map[string]struct{}{
	"replica": {}, "replicas": {}, "replika": {}, "replik": {}, "réplica": {}, "réplique": {},
	"rep": {}, "reps": {}, "1:1": {}, "dupe": {}, "dupes": {},
	"imitation": {}, "imitazione": {}, "imitación": {}, "imitacja": {},
	"nachbau": {}, "nachgemacht": {}, "namaak": {}, "podróbka": {}, "podrobka": {},
	"tarocco": {}, "tarocca": {}, "contrefaçon": {}, "contrefacon": {},
}

// negationTerms cancel a replica term within the two preceding words, as in
// "no replica" or "100% original, not a rep".
var negationTerms = map[string]struct{}{
	"no": {}, "not": {}, "kein": {}, "keine": {}, "keinen": {}, "nicht": {},
	"pas": {}, "non": {}, "ni": {}, "nie": {}, "never": {}, "sin": {}, "senza": {}, "geen": {},
}

const (
	fraudProneDiscountPercent    = 20
	newSellerLowPricePercent     = 80 // the same 20 % that would make it a deal
	newSellerMaxRatings          = 3  // fewer reviews than this counts as new
	riskMarketMinimumMedianEuros = 20 // ignore cheap items
)

// Licensed fan shirts and Maison Margiela's Replica line use the word for
// genuine products.
var genuineReplicaWords = map[string]struct{}{
	"margiela": {}, "mm6": {}, "jersey": {}, "shirt": {}, "tshirt": {}, "trikot": {}, "kit": {}, "maillot": {},
	"maglia": {}, "camiseta": {}, "koszulka": {}, "helmet": {}, "ball": {},
}

// evaluateRiskSignals reads the title, the price and, once known, the seller.
// Vinted's catalog carries no description. Price hints need a comparison with
// the same product: far below merely similar items is nothing unusual.
func evaluateRiskSignals(item model.Item) []string {
	var signals []string
	if mentionsReplicaTerms(item.Title, item.Brand) {
		signals = append(signals, model.RiskSignalReplicaKeywords)
	}
	if market.DisguisedBrand(item.Title, item.Brand) {
		signals = append(signals, model.RiskSignalDisguisedBrand)
	}
	// Set once from the known listings. Later runs, with the seller at hand,
	// only see the item and keep it.
	if slices.Contains(item.RiskSignals, model.RiskSignalMassOffer) {
		signals = append(signals, model.RiskSignalMassOffer)
	}
	listing := market.Listing{Title: item.Title, Brand: item.Brand, Size: item.Size, PriceMinor: item.PriceMinor, Currency: item.Currency}
	if item.PriceMinor > 0 && market.ImplausiblyCheap(listing) {
		signals = append(signals, model.RiskSignalImplausiblePrice)
	}
	if !model.MarketReliable(item) || item.PriceMinor <= 0 || item.MedianMinor < market.FromEuros(riskMarketMinimumMedianEuros, item.Currency) {
		return signals
	}
	delta, _ := model.MarketDeltaPercent(item)
	switch {
	case market.Suspicious(item.PriceMinor, item.MedianMinor):
		signals = append(signals, model.RiskSignalFarBelowMarket)
	case delta <= -fraudProneDiscountPercent && market.FraudProne(item.Title, item.Brand):
		signals = append(signals, model.RiskSignalFraudProne)
	}
	if item.SellerRatingAvailable && item.SellerRatingCount < newSellerMaxRatings &&
		item.PriceMinor*100 <= item.MedianMinor*newSellerLowPricePercent {
		signals = append(signals, model.RiskSignalNewSellerLowPrice)
	}
	return signals
}

// applyRiskSignals sets the hints and withdraws the deal label from a listing
// that has any: "good price" and "check this first" must not appear together.
func applyRiskSignals(item *model.Item) {
	item.RiskSignals = evaluateRiskSignals(*item)
	if len(item.RiskSignals) > 0 && item.MarketEstimate != nil && item.Deal {
		// Copy: the estimate may already be shared with a published item.
		estimate := *item.MarketEstimate
		estimate.Deal = false
		item.MarketEstimate = &estimate
	}
}

func mentionsReplicaTerms(title, brand string) bool {
	if title == "" {
		return false
	}
	words := strings.FieldsFunc(strings.ToLower(title+" | "+brand), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != ':'
	})
	genuine := slices.ContainsFunc(words, func(word string) bool { _, ok := genuineReplicaWords[word]; return ok })
	for index, word := range words {
		if genuine && strings.HasPrefix(word, "replica") {
			continue
		}
		if _, ok := replicaTerms[strings.Trim(word, ":")]; !ok {
			continue
		}
		if negatedAt(words, index) {
			continue
		}
		return true
	}
	return false
}

func negatedAt(words []string, index int) bool {
	for back := 1; back <= 2 && index-back >= 0; back++ {
		if _, ok := negationTerms[strings.Trim(words[index-back], ":")]; ok {
			return true
		}
	}
	return false
}
