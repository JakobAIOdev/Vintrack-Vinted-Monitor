package scraper

import (
	"reflect"
	"testing"

	"vintrack-worker/internal/model"
)

func TestMentionsReplicaTerms(t *testing.T) {
	cases := []struct {
		text string
		want bool
	}{
		{"Nike Dunk Low Panda REP", true},
		{"Yeezy 350 1:1 quality", true},
		{"Louis Vuitton Tasche Nachbau", true},
		{"Borsa tarocca come nuova", true},
		{"Réplica camiseta", true},
		{"100% original, no replica", false},
		{"Original, keine Kopie, kein Nachbau", false},
		{"Not a rep, receipt included", false},
		{"Repair kit for bikes", false},
		{"Fake fur coat", false},
		{"PS5 game physical copy", false},
		{"Vintage inspired dress", false},
		{"Maison Margiela Replica Sneakers", false},
		{"Kevin Durant OKC Replica Shirt", false},
		{"Margiela Tabi rep 1:1", true},
		{"", false},
	}
	for _, tc := range cases {
		if got := mentionsReplicaTerms(tc.text, ""); got != tc.want {
			t.Errorf("mentionsReplicaTerms(%q) = %v, want %v", tc.text, got, tc.want)
		}
	}
}

func riskTestItem(priceMinor int64, market *model.MarketEstimate) model.Item {
	return model.Item{Title: "Nike Dunk Low", PriceMinor: priceMinor, Currency: "EUR", MarketEstimate: market}
}

func TestEvaluateRiskSignalsPriceRules(t *testing.T) {
	similar := &model.MarketEstimate{MedianMinor: 10000, P25Minor: 9000, P75Minor: 11000, SampleSize: 12, Confidence: "high"}

	if got := evaluateRiskSignals(riskTestItem(4500, similar)); !reflect.DeepEqual(got, []string{model.RiskSignalFarBelowMarket}) {
		t.Fatalf("45%% of median: %v", got)
	}
	if got := evaluateRiskSignals(riskTestItem(4600, similar)); got != nil {
		t.Fatalf("46%% of median: %v, want none", got)
	}

	newSeller := riskTestItem(8000, similar)
	newSeller.SellerRatingAvailable = true
	newSeller.SellerRatingCount = 2
	if got := evaluateRiskSignals(newSeller); !reflect.DeepEqual(got, []string{model.RiskSignalNewSellerLowPrice}) {
		t.Fatalf("new seller at 80%%: %v", got)
	}
	newSeller.PriceMinor = 8100
	if got := evaluateRiskSignals(newSeller); got != nil {
		t.Fatalf("new seller at 81%%: %v, want none", got)
	}
	newSeller.PriceMinor = 8000
	newSeller.SellerRatingCount = 3
	if got := evaluateRiskSignals(newSeller); got != nil {
		t.Fatalf("seller with three reviews: %v, want none", got)
	}
	// Unknown seller history is not "new".
	newSeller.SellerRatingAvailable = false
	newSeller.SellerRatingCount = 0
	if got := evaluateRiskSignals(newSeller); got != nil {
		t.Fatalf("seller history unavailable: %v, want none", got)
	}
}

func TestEvaluateRiskSignalsIgnoresWeakMarketData(t *testing.T) {
	cheap := &model.MarketEstimate{MedianMinor: 1500, SampleSize: 12, Confidence: "high"}
	if got := evaluateRiskSignals(riskTestItem(100, cheap)); got != nil {
		t.Fatalf("cheap category: %v, want none", got)
	}
	if got := evaluateRiskSignals(riskTestItem(100, nil)); got != nil {
		t.Fatalf("no estimate: %v, want none", got)
	}
}

func TestRiskHintsNeedTheSameProduct(t *testing.T) {
	rough := &model.MarketEstimate{MedianMinor: 10000, SampleSize: 12, Confidence: "medium"}
	if got := evaluateRiskSignals(riskTestItem(1000, rough)); got != nil {
		t.Fatalf("far below merely similar items: %v, want none", got)
	}
}

func TestDisguisedBrandIsAHintWithoutAnyPrice(t *testing.T) {
	item := model.Item{Title: "asi-cs - Kayonol 14 argent blanc", Brand: "Asics", PriceMinor: 4500, Currency: "EUR"}
	if got := evaluateRiskSignals(item); !reflect.DeepEqual(got, []string{model.RiskSignalDisguisedBrand}) {
		t.Fatalf("signals = %v", got)
	}
}

func TestMassOfferHintSurvivesTheSellerCheck(t *testing.T) {
	item := model.Item{Title: "New Balance 530 lowmel sand kokoa 38", Brand: "New Balance", PriceMinor: 3500, Currency: "EUR", RiskSignals: []string{model.RiskSignalMassOffer}}
	for range 2 {
		applyRiskSignals(&item)
		if !reflect.DeepEqual(item.RiskSignals, []string{model.RiskSignalMassOffer}) {
			t.Fatalf("signals = %v", item.RiskSignals)
		}
	}
}

func TestFraudProneBrandsAreNeverPlainDeals(t *testing.T) {
	estimate := &model.MarketEstimate{MedianMinor: 40000, P25Minor: 36000, P75Minor: 45000, SampleSize: 12, Confidence: "high", Deal: true}
	item := model.Item{Title: "Marmont Tasche", Brand: "Gucci", PriceMinor: 28000, Currency: "EUR", MarketEstimate: estimate}
	applyRiskSignals(&item)
	if item.Deal || !reflect.DeepEqual(item.RiskSignals, []string{model.RiskSignalFraudProne}) {
		t.Fatalf("deal = %v, signals = %v", item.Deal, item.RiskSignals)
	}
	if !estimate.Deal {
		t.Fatal("the shared estimate was changed")
	}
	item.PriceMinor, item.MarketEstimate = 4000, nil
	applyRiskSignals(&item)
	if !reflect.DeepEqual(item.RiskSignals, []string{model.RiskSignalImplausiblePrice}) {
		t.Fatalf("a 40 EUR Gucci bag: %v", item.RiskSignals)
	}
}
