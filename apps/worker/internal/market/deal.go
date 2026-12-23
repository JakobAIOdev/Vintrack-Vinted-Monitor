package market

import "math"

// dealPercent is the discount from which a listing counts as a deal.
const dealPercent = 20

// suspiciousPercent is the share of the median below which a price raises
// more questions than it answers: a scam, a placeholder price, a counterfeit
// or a comparison that missed something.
const suspiciousPercent = 45

// minimumSavingEuros keeps cheap items from becoming "deals" over small change.
const minimumSavingEuros = 5

// DeltaPercent is a price relative to the median: -30 means 30 % below.
func DeltaPercent(priceMinor, medianMinor int64) int {
	if priceMinor <= 0 || medianMinor <= 0 {
		return 0
	}
	return int(math.Round(float64(priceMinor-medianMinor) / float64(medianMinor) * 100))
}

// Suspicious reports a price far below a reliable market price.
func Suspicious(priceMinor, medianMinor int64) bool {
	return priceMinor > 0 && priceMinor*100 <= medianMinor*suspiciousPercent
}

// IsDeal reports whether a price is clearly but believably below listings of
// the same product: a noticeable discount that is also cheaper than three
// quarters of them. A percentage alone means little where prices vary a lot,
// and nothing when the comparison is only a rough one.
func IsDeal(priceMinor int64, currency string, estimate *Estimate) bool {
	return estimate != nil && estimate.Confidence == ConfidenceHigh && priceMinor > 0 &&
		priceMinor < estimate.P25Minor && !Suspicious(priceMinor, estimate.MedianMinor) &&
		estimate.MedianMinor-priceMinor >= FromEuros(minimumSavingEuros, currency) &&
		DeltaPercent(priceMinor, estimate.MedianMinor) <= -dealPercent
}
