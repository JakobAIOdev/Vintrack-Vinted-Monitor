package database

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"vintrack-worker/internal/market"
	"vintrack-worker/internal/model"

	"github.com/lib/pq"
)

func TestSaveItemPersistsMarketEstimateAndRiskSignals(t *testing.T) {
	databaseURL := os.Getenv("MONITOR_ITEM_INTEGRATION_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("MONITOR_ITEM_INTEGRATION_DATABASE_URL is required")
	}
	db, err := sql.Open("postgres", databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	store := &Store{db: db}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	suffix := time.Now().UnixNano()
	userID := fmt.Sprintf("item-market-test-%d", suffix)
	if _, err := db.ExecContext(ctx, `INSERT INTO "User" (id, email, role) VALUES ($1, $2, 'free')`, userID, userID+"@example.test"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = db.Exec(`DELETE FROM "User" WHERE id = $1`, userID) })
	var monitorID int
	if err := db.QueryRowContext(ctx, `INSERT INTO monitors ("userId", name, query, status, region)
		VALUES ($1, 'Market test', 'dunk', 'paused', 'de') RETURNING id`, userID).Scan(&monitorID); err != nil {
		t.Fatal(err)
	}

	monitor, err := store.GetMonitorByID(monitorID)
	if err != nil {
		t.Fatal(err)
	}
	if monitor.MinDealPercent != nil || !monitor.AlertWithoutEstimate {
		t.Fatal("the deal rule must default to every alert")
	}
	if monitor.MarketSignalsEnabled {
		t.Fatal("market signals must default to off")
	}
	if _, err := db.ExecContext(ctx, `UPDATE "User" SET market_signals_enabled = true WHERE id = $1`, userID); err != nil {
		t.Fatal(err)
	}
	setPolicy := func(enabled, free bool) {
		t.Helper()
		if _, err := db.ExecContext(ctx, `UPDATE feature_policies SET enabled = $1, free_enabled = $2 WHERE feature = 'market_signals'`, enabled, free); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		_, _ = db.Exec(`UPDATE feature_policies SET enabled = false, free_enabled = false WHERE feature = 'market_signals'`)
	})
	for _, test := range []struct{ enabled, free, want bool }{
		{false, true, false},
		{true, false, false},
		{true, true, true},
	} {
		setPolicy(test.enabled, test.free)
		if monitor, err = store.GetMonitorByID(monitorID); err != nil || monitor.MarketSignalsEnabled != test.want {
			t.Fatalf("policy %+v: enabled=%v err=%v", test, monitor.MarketSignalsEnabled, err)
		}
	}

	item := model.Item{
		ID: suffix, MonitorID: monitorID, Title: "Nike Dunk", Price: "34.0 EUR", URL: "https://www.vinted.de/items/1",
		FoundAt: time.Now().UTC(), PriceMinor: 3400, Currency: "EUR",
		MarketEstimate: &model.MarketEstimate{MedianMinor: 5000, P25Minor: 4200, P75Minor: 6000, SampleSize: 24, Confidence: "high", Deal: true, Comparables: []market.Example{{ID: 7, Title: "Nike Dunk", PriceMinor: 5000, URL: "https://www.vinted.de/items/7"}}},
		RiskSignals:    []string{model.RiskSignalFarBelowMarket},
	}
	if err := store.SaveItem(item); err != nil {
		t.Fatal(err)
	}

	// The enrichment save knows the seller and adds a hint. Hints add up and
	// withdraw the deal, whichever save comes last.
	item.RiskSignals = []string{model.RiskSignalNewSellerLowPrice}
	if err := store.BatchSaveItems([]model.Item{item}); err != nil {
		t.Fatal(err)
	}
	// A save without an estimate keeps the stored one.
	withoutEstimate := item
	withoutEstimate.MarketEstimate = nil
	if err := store.SaveItem(withoutEstimate); err != nil {
		t.Fatal(err)
	}

	var priceMinor, median, p25, p75 int64
	var sampleSize int
	var currency, confidence, comparables string
	var deal bool
	var risks []string
	if err := db.QueryRowContext(ctx, `SELECT price_minor, currency, market_median_minor, market_p25_minor, market_p75_minor,
		market_sample_size, market_confidence, market_deal, market_comparables, risk_signals FROM items WHERE id = $1 AND monitor_id = $2`, item.ID, monitorID).
		Scan(&priceMinor, &currency, &median, &p25, &p75, &sampleSize, &confidence, &deal, &comparables, pq.Array(&risks)); err != nil {
		t.Fatal(err)
	}
	if priceMinor != 3400 || currency != "EUR" || median != 5000 || p25 != 4200 || p75 != 6000 || sampleSize != 24 || confidence != "high" || deal || !strings.Contains(comparables, "\"price_minor\": 5000") {
		t.Fatalf("stored market = %d %s %d %d %d %d %s %v %s", priceMinor, currency, median, p25, p75, sampleSize, confidence, deal, comparables)
	}
	if len(risks) != 2 || risks[1] != model.RiskSignalNewSellerLowPrice {
		t.Fatalf("stored risk signals = %v", risks)
	}

	// An item without any of the new data stores NULLs and an empty array.
	plain := model.Item{ID: suffix + 1, MonitorID: monitorID, Title: "Plain", Price: "?", FoundAt: time.Now().UTC()}
	if err := store.SaveItem(plain); err != nil {
		t.Fatal(err)
	}
	var plainPrice sql.NullInt64
	var plainRisks []string
	if err := db.QueryRowContext(ctx, `SELECT price_minor, risk_signals FROM items WHERE id = $1 AND monitor_id = $2`, plain.ID, monitorID).
		Scan(&plainPrice, pq.Array(&plainRisks)); err != nil {
		t.Fatal(err)
	}
	if plainPrice.Valid || len(plainRisks) != 0 {
		t.Fatalf("plain item stored price %v and risks %v", plainPrice, plainRisks)
	}
}
