package model

import (
	"fmt"
	"strings"

	"vintrack-worker/internal/market"
)

// Risk signal codes. They mark listings worth a closer look and must be shown
// as hints with their reason, never as "fake".
const (
	RiskSignalReplicaKeywords   = "replica_keywords"
	RiskSignalFarBelowMarket    = "far_below_market"
	RiskSignalNewSellerLowPrice = "new_seller_low_price"
	RiskSignalImplausiblePrice  = "implausible_price"
	RiskSignalFraudProne        = "fraud_prone_low_price"
	RiskSignalDisguisedBrand    = "disguised_brand"
	RiskSignalMassOffer         = "mass_offer"
)

var riskSignalLabels = map[string]string{
	RiskSignalReplicaKeywords:   "Title mentions replica terms",
	RiskSignalFarBelowMarket:    "Price far below comparable listings",
	RiskSignalNewSellerLowPrice: "New seller with a price well below market",
	RiskSignalImplausiblePrice:  "Price is too low for a genuine item of this brand",
	RiskSignalFraudProne:        "Low price for a product that is often faked or used for scams",
	RiskSignalDisguisedBrand:    "Title breaks up the brand name, which is common for copies",
	RiskSignalMassOffer:         "Many accounts keep posting this title, which is common for copies",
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
	return market.DeltaPercent(item.PriceMinor, item.MedianMinor), true
}

// FormatMinor renders a minor-unit amount as "12.50 EUR", or "45 EUR" when it
// has no cents.
func FormatMinor(value int64, currency string) string {
	if value < 0 {
		value = 0
	}
	if value%100 == 0 {
		return fmt.Sprintf("%d %s", value/100, strings.ToUpper(strings.TrimSpace(currency)))
	}
	return fmt.Sprintf("%d.%02d %s", value/100, value%100, strings.ToUpper(strings.TrimSpace(currency)))
}

// MarketReliable reports whether the estimate compares the same product, or
// many plain items of one brand and kind. Only
// then does a percentage mean anything.
func MarketReliable(item Item) bool {
	return item.MarketEstimate != nil && item.MarketEstimate.Confidence == market.ConfidenceHigh
}

// MarketHeadline is the short verdict, e.g. "Deal: 32% below market", or
// "Similar items: 20 EUR–40 EUR" when the comparison is only a rough one.
func MarketHeadline(item Item) string {
	delta, ok := MarketDeltaPercent(item)
	if !ok {
		return ""
	}
	if !MarketReliable(item) {
		return fmt.Sprintf("Similar items: %s–%s", FormatMinor(item.P25Minor, item.Currency), FormatMinor(item.P75Minor, item.Currency))
	}
	label := "At market price"
	switch {
	case delta <= -1:
		label = fmt.Sprintf("%d%% below market", -delta)
	case delta >= 1:
		label = fmt.Sprintf("%d%% above market", delta)
	}
	switch {
	case item.Deal:
		return "Deal: " + label
	case delta <= -20 && len(item.RiskSignals) > 0:
		return "Check first: " + label
	}
	return label
}

// MarketSummary is the full one-line explanation for notifications, or "".
func MarketSummary(item Item) string {
	headline := MarketHeadline(item)
	if headline == "" {
		return ""
	}
	if !MarketReliable(item) {
		return fmt.Sprintf("%s (%d compared, not the exact product)", headline, item.SampleSize)
	}
	return fmt.Sprintf(
		"%s · comparable listings usually ask %s–%s, median %s (%d compared)",
		headline,
		FormatMinor(item.P25Minor, item.Currency),
		FormatMinor(item.P75Minor, item.Currency),
		FormatMinor(item.MedianMinor, item.Currency),
		item.SampleSize,
	)
}

// MarketCompact is the version for compact messages, or "".
func MarketCompact(item Item) string {
	headline := MarketHeadline(item)
	if headline == "" || !MarketReliable(item) {
		return headline
	}
	return fmt.Sprintf("%s (median %s)", headline, FormatMinor(item.MedianMinor, item.Currency))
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
