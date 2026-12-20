package model

import (
	"fmt"
	"math"
	"strings"
)

// Comparable-listing scopes, narrowest first.
const (
	MarketScopeSimilar = "similar" // same brand, size and condition
	MarketScopeBrand   = "brand"   // same brand and condition
	MarketScopeSearch  = "search"  // every listing of the monitor's search
)

// Risk signal codes. They mark listings worth a closer look and must be shown
// as hints with their reason, never as "fake".
const (
	RiskSignalReplicaKeywords   = "replica_keywords"
	RiskSignalFarBelowMarket    = "far_below_market"
	RiskSignalNewSellerLowPrice = "new_seller_low_price"
)

var riskSignalLabels = map[string]string{
	RiskSignalReplicaKeywords:   "Title or description mentions replica terms",
	RiskSignalFarBelowMarket:    "Price far below comparable listings",
	RiskSignalNewSellerLowPrice: "New seller with a price well below market",
}

// RiskSignalLabel returns the member-facing explanation of a signal code.
func RiskSignalLabel(code string) string {
	if label, ok := riskSignalLabels[code]; ok {
		return label
	}
	return code
}

// MarketDeltaPercent is the item price relative to the median, rounded:
// -30 means 30 % below the median. ok is false without a usable estimate.
func MarketDeltaPercent(item Item) (int, bool) {
	if item.MarketEstimate == nil || item.MedianMinor <= 0 || item.PriceMinor <= 0 {
		return 0, false
	}
	delta := float64(item.PriceMinor-item.MedianMinor) / float64(item.MedianMinor) * 100
	return int(math.Round(delta)), true
}

// FormatMinor renders a minor-unit amount as "12.50 EUR".
func FormatMinor(value int64, currency string) string {
	if value < 0 {
		value = 0
	}
	return fmt.Sprintf("%d.%02d %s", value/100, value%100, strings.ToUpper(strings.TrimSpace(currency)))
}

// MarketDeltaLabel is the short headline, e.g. "32% below market".
func MarketDeltaLabel(item Item) string {
	delta, ok := MarketDeltaPercent(item)
	if !ok {
		return ""
	}
	switch {
	case delta <= -1:
		return fmt.Sprintf("%d%% below market", -delta)
	case delta >= 1:
		return fmt.Sprintf("%d%% above market", delta)
	default:
		return "At market price"
	}
}

func marketScopeLabel(scope string) string {
	switch scope {
	case MarketScopeSimilar:
		return "similar listings"
	case MarketScopeBrand:
		return "listings of this brand"
	default:
		return "listings in this search"
	}
}

// MarketSummary is the full one-line explanation for notifications, or "".
func MarketSummary(item Item) string {
	headline := MarketDeltaLabel(item)
	if headline == "" {
		return ""
	}
	return fmt.Sprintf(
		"%s · median %s (typical %s–%s, %d %s)",
		headline,
		FormatMinor(item.MedianMinor, item.Currency),
		FormatMinor(item.P25Minor, item.Currency),
		FormatMinor(item.P75Minor, item.Currency),
		item.SampleSize,
		marketScopeLabel(item.Scope),
	)
}

// RiskSummary joins the labels of an item's risk signals, or "".
func RiskSummary(item Item) string {
	if len(item.RiskSignals) == 0 {
		return ""
	}
	labels := make([]string, 0, len(item.RiskSignals))
	for _, code := range item.RiskSignals {
		labels = append(labels, RiskSignalLabel(code))
	}
	return strings.Join(labels, "; ")
}
