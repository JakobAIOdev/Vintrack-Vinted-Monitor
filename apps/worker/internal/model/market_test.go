package model

import "testing"

func TestMarketSummaryAndDelta(t *testing.T) {
	item := Item{
		PriceMinor: 3400,
		Currency:   "EUR",
		MarketEstimate: &MarketEstimate{
			MedianMinor: 5000, P25Minor: 4200, P75Minor: 6000, SampleSize: 24, Confidence: "high",
		},
	}
	if delta, ok := MarketDeltaPercent(item); !ok || delta != -32 {
		t.Fatalf("delta = %d, %v", delta, ok)
	}
	want := "32% below market · comparable listings usually ask 42 EUR–60 EUR, median 50 EUR (24 compared)"
	if got := MarketSummary(item); got != want {
		t.Fatalf("summary = %q, want %q", got, want)
	}

	item.Deal = true
	if got := MarketCompact(item); got != "Deal: 32% below market (median 50 EUR)" {
		t.Fatalf("compact = %q", got)
	}
	item.Deal, item.RiskSignals = false, []string{RiskSignalFraudProne}
	if got := MarketHeadline(item); got != "Check first: 32% below market" {
		t.Fatalf("headline = %q", got)
	}
	item.RiskSignals = nil

	// A rough comparison shows a range and never a percentage.
	item.Confidence = "medium"
	if got := MarketCompact(item); got != "Similar items: 42 EUR–60 EUR" {
		t.Fatalf("rough compact = %q", got)
	}
	if got := MarketSummary(item); got != "Similar items: 42 EUR–60 EUR (24 compared, not the exact product)" {
		t.Fatalf("rough summary = %q", got)
	}
	item.Confidence = "high"

	item.PriceMinor = 5020
	if got := MarketHeadline(item); got != "At market price" {
		t.Fatalf("label = %q", got)
	}
	item.PriceMinor = 6000
	if got := MarketHeadline(item); got != "20% above market" {
		t.Fatalf("label = %q", got)
	}
}

func TestMarketSummaryWithoutEstimate(t *testing.T) {
	if got := MarketSummary(Item{PriceMinor: 100}); got != "" {
		t.Fatalf("summary = %q, want empty", got)
	}
	if got := RiskSummary(Item{}); got != "" {
		t.Fatalf("risk summary = %q, want empty", got)
	}
}

func TestRiskSummaryLabelsKnownAndUnknownCodes(t *testing.T) {
	item := Item{RiskSignals: []string{RiskSignalReplicaKeywords, "future_code"}}
	want := "Title mentions replica terms; future_code"
	if got := RiskSummary(item); got != want {
		t.Fatalf("risk summary = %q, want %q", got, want)
	}
}
