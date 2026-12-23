package database

import (
	"context"
	"database/sql"
	"os"
	"testing"
	"time"

	"vintrack-worker/internal/market"
)

func TestMarketListingsSurviveARestartAndStayBounded(t *testing.T) {
	databaseURL := os.Getenv("MONITOR_ITEM_INTEGRATION_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("MONITOR_ITEM_INTEGRATION_DATABASE_URL is required")
	}
	db, err := sql.Open("postgres", databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	const region = "zz"
	t.Cleanup(func() {
		_, _ = db.Exec(`DELETE FROM market_listings WHERE region = $1`, region)
		_ = db.Close()
	})
	store := &Store{db: db}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	now := time.Now().UTC().Truncate(time.Microsecond)
	listing := func(id int64, price int64, age time.Duration) MarketListing {
		return MarketListing{Region: region, Listing: market.Listing{
			ID: id, SellerID: 5, Title: `Nike "Dunk", {Low}`, Brand: "Nike", Size: "42", Condition: "Sehr gut",
			PriceMinor: price, URL: "https://www.vinted.de/items/1", ImageURL: "https://images/1", Categories: "5,1231", SeenAt: now.Add(-age),
		}}
	}
	// The same listing twice in one batch keeps its last price.
	batch := []MarketListing{listing(1, 5000, time.Hour), listing(2, 6000, 2*time.Hour), listing(3, 7000, 40*24*time.Hour), listing(1, 4500, time.Minute)}
	if err := store.SaveMarketListings(ctx, batch); err != nil {
		t.Fatal(err)
	}
	loaded, err := store.LoadMarketListings(ctx, region, now.Add(-market.ListingMaxAge), 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded) != 2 || loaded[0].ID != 1 || loaded[0].PriceMinor != 4500 || loaded[0].Title != batch[0].Title || loaded[0].Categories != "5,1231" || !loaded[0].SeenAt.Equal(now.Add(-time.Minute)) {
		t.Fatalf("loaded = %+v", loaded)
	}
	if err := store.PruneMarketListings(ctx, now.Add(-market.ListingMaxAge), 1); err != nil {
		t.Fatal(err)
	}
	var remaining, id int64
	if err := db.QueryRowContext(ctx, `SELECT count(*), max(item_id) FROM market_listings WHERE region = $1`, region).Scan(&remaining, &id); err != nil {
		t.Fatal(err)
	}
	if remaining != 1 || id != 1 {
		t.Fatalf("after pruning: %d rows, id %d", remaining, id)
	}
}
