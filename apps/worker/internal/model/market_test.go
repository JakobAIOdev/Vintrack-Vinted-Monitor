package model

import "testing"

func TestMarketSummaryAndDelta(t *testing.T) {
	item := Item{
		PriceMinor: 3400,
		Currency:   "EUR",
		MarketEstimate: &MarketEstimate{
			MedianMinor: 5000, P25Minor: 4200, P75Minor: 6000, SampleSize: 24, Scope: MarketScopeSimilar,
		},
	}
	if delta, ok := MarketDeltaPercent(item); !ok || delta != -32 {
		t.Fatalf("delta = %d, %v", delta, ok)
	}
	want := "32% below market · median 50.00 EUR (typical 42.00 EUR–60.00 EUR, 24 similar listings)"
	if got := MarketSummary(item); got != want {
		t.Fatalf("summary = %q, want %q", got, want)
	}

	item.PriceMinor = 5020
	if got := MarketDeltaLabel(item); got != "At market price" {
		t.Fatalf("label = %q", got)
	}
	item.PriceMinor = 6000
	if got := MarketDeltaLabel(item); got != "20% above market" {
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
	want := "Title or description mentions replica terms; future_code"
	if got := RiskSummary(item); got != want {
		t.Fatalf("risk summary = %q, want %q", got, want)
	}
}
