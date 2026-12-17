package scraper

import (
	"errors"
	"testing"
	"time"

	"vintrack-worker/internal/model"
)

func regionMismatchError(t *testing.T) error {
	t.Helper()
	err := validateCatalogCurrency("www.vinted.de", []model.VintedItem{{Price: model.VintedPrice{Currency: "GBP"}}})
	if err == nil {
		t.Fatal("expected a currency mismatch")
	}
	return err
}

func TestFailurePolicyRegionMismatch(t *testing.T) {
	err := regionMismatchError(t)
	if !errors.Is(err, errCatalogRegionMismatch) {
		t.Fatalf("mismatch error is not wrapped: %v", err)
	}

	policy := failurePolicy(200, err, 1)
	if policy.code != proxyErrorInvalidResponse || policy.quarantine != 2*time.Minute ||
		policy.cooldown != 2*time.Minute || !policy.replaceClient || policy.resetWarmupSession {
		t.Fatalf("unexpected mismatch policy: %+v", policy)
	}

	soft := failurePolicyWithQuarantineThreshold(200, err, 1, 3)
	if soft.cooldown != 5*time.Second || soft.quarantine != 0 || soft.replaceClient || soft.resetWarmupSession {
		t.Fatalf("unexpected softened free-pool policy: %+v", soft)
	}
}

func TestRegionMismatchStillClassifiedForFreeProxies(t *testing.T) {
	if got := ClassifyFreeProxyFailure(regionMismatchError(t), 200); got != "region_mismatch" {
		t.Fatalf("classification=%q, want region_mismatch", got)
	}
	total := validateCatalogCurrency("www.vinted.de", []model.VintedItem{{
		Price:          model.VintedPrice{Currency: "EUR"},
		TotalItemPrice: &model.VintedPrice{Currency: "PLN"},
	}})
	if !errors.Is(total, errCatalogRegionMismatch) {
		t.Fatalf("total mismatch is not wrapped: %v", total)
	}
	if got := ClassifyFreeProxyFailure(total, 200); got != "region_mismatch" {
		t.Fatalf("total classification=%q, want region_mismatch", got)
	}
}
