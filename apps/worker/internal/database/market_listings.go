package database

import (
	"context"
	"fmt"
	"time"

	"vintrack-worker/internal/market"

	"github.com/lib/pq"
)

// MarketListing is a comparable listing together with its region.
type MarketListing struct {
	Region string
	market.Listing
}

// LoadMarketListings returns the newest stored listings of a region.
func (s *Store) LoadMarketListings(ctx context.Context, region string, since time.Time, limit int) ([]MarketListing, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT item_id, seller_id, title, brand, size, condition, price_minor, url, image_url, seen_at, categories
		FROM market_listings
		WHERE region = $1 AND seen_at >= $2
		ORDER BY seen_at DESC
		LIMIT $3`, region, since.UTC(), limit)
	if err != nil {
		return nil, fmt.Errorf("load market listings: %w", err)
	}
	defer rows.Close()
	var listings []MarketListing
	for rows.Next() {
		listing := MarketListing{Region: region}
		if err := rows.Scan(&listing.ID, &listing.SellerID, &listing.Title, &listing.Brand, &listing.Size,
			&listing.Condition, &listing.PriceMinor, &listing.URL, &listing.ImageURL, &listing.SeenAt, &listing.Categories); err != nil {
			return nil, fmt.Errorf("scan market listing: %w", err)
		}
		listings = append(listings, listing)
	}
	return listings, rows.Err()
}

// SaveMarketListings upserts a batch in one statement.
func (s *Store) SaveMarketListings(ctx context.Context, listings []MarketListing) error {
	if len(listings) == 0 {
		return nil
	}
	// One statement cannot update a row twice, so keep the last price only.
	latest := make(map[string]int, len(listings))
	for index, listing := range listings {
		latest[fmt.Sprintf("%s:%d", listing.Region, listing.ID)] = index
	}
	count := len(latest)
	regions, titles, brands := make([]string, 0, count), make([]string, 0, count), make([]string, 0, count)
	sizes, conditions := make([]string, 0, count), make([]string, 0, count)
	categories := make([]string, 0, count)
	urls, images, seen := make([]string, 0, count), make([]string, 0, count), make([]string, 0, count)
	ids, sellers, prices := make([]int64, 0, count), make([]int64, 0, count), make([]int64, 0, count)
	for index, listing := range listings {
		if latest[fmt.Sprintf("%s:%d", listing.Region, listing.ID)] != index {
			continue
		}
		regions = append(regions, listing.Region)
		ids = append(ids, listing.ID)
		sellers = append(sellers, listing.SellerID)
		titles = append(titles, listing.Title)
		brands = append(brands, listing.Brand)
		sizes = append(sizes, listing.Size)
		conditions = append(conditions, listing.Condition)
		prices = append(prices, listing.PriceMinor)
		categories = append(categories, listing.Categories)
		urls = append(urls, listing.URL)
		images = append(images, listing.ImageURL)
		seen = append(seen, listing.SeenAt.UTC().Format("2006-01-02 15:04:05.999999"))
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO market_listings (region, item_id, seller_id, title, brand, size, condition, price_minor, url, image_url, seen_at, categories)
		SELECT * FROM unnest($1::text[], $2::bigint[], $3::bigint[], $4::text[], $5::text[], $6::text[], $7::text[],
			$8::bigint[], $9::text[], $10::text[], $11::timestamp[], $12::text[])
		ON CONFLICT (region, item_id) DO UPDATE SET
			title = EXCLUDED.title, condition = EXCLUDED.condition, price_minor = EXCLUDED.price_minor,
			url = EXCLUDED.url, image_url = EXCLUDED.image_url, seen_at = EXCLUDED.seen_at, categories = EXCLUDED.categories`,
		pq.Array(regions), pq.Array(ids), pq.Array(sellers), pq.Array(titles), pq.Array(brands), pq.Array(sizes),
		pq.Array(conditions), pq.Array(prices), pq.Array(urls), pq.Array(images), pq.Array(seen), pq.Array(categories))
	if err != nil {
		return fmt.Errorf("save market listings: %w", err)
	}
	return nil
}

// PruneMarketListings deletes listings older than before and, per region, all
// but the newest limit.
func (s *Store) PruneMarketListings(ctx context.Context, before time.Time, limit int) error {
	if _, err := s.db.ExecContext(ctx, `DELETE FROM market_listings WHERE seen_at < $1`, before.UTC()); err != nil {
		return fmt.Errorf("prune old market listings: %w", err)
	}
	if _, err := s.db.ExecContext(ctx, `
		DELETE FROM market_listings listing
		USING (
			SELECT region, item_id, row_number() OVER (PARTITION BY region ORDER BY seen_at DESC, item_id DESC) AS position
			FROM market_listings
		) ranked
		WHERE ranked.position > $1 AND listing.region = ranked.region AND listing.item_id = ranked.item_id`, limit); err != nil {
		return fmt.Errorf("prune surplus market listings: %w", err)
	}
	return nil
}
