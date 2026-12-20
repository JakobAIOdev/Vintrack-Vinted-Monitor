package scraper

import (
	"strings"
	"unicode"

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
	farBelowMarketPercent        = 45   // price at most 45 % of the median
	newSellerLowPricePercent     = 70   // price at most 70 % of the median
	newSellerMaxRatings          = 3    // fewer reviews than this counts as new
	riskMarketMinimumMedianMinor = 2000 // ignore cheap items, e.g. below 20 EUR
)

func evaluateRiskSignals(item model.Item, description string) []string {
	var signals []string
	if mentionsReplicaTerms(item.Title) || mentionsReplicaTerms(description) {
		signals = append(signals, model.RiskSignalReplicaKeywords)
	}
	if market := item.MarketEstimate; market != nil && item.PriceMinor > 0 &&
		market.Scope != model.MarketScopeSearch && market.MedianMinor >= riskMarketMinimumMedianMinor {
		if item.PriceMinor*100 <= market.MedianMinor*farBelowMarketPercent {
			signals = append(signals, model.RiskSignalFarBelowMarket)
		}
		if item.SellerRatingAvailable && item.SellerRatingCount < newSellerMaxRatings &&
			item.PriceMinor*100 <= market.MedianMinor*newSellerLowPricePercent {
			signals = append(signals, model.RiskSignalNewSellerLowPrice)
		}
	}
	return signals
}

func mentionsReplicaTerms(text string) bool {
	if text == "" {
		return false
	}
	words := strings.FieldsFunc(strings.ToLower(text), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != ':'
	})
	for index, word := range words {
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
