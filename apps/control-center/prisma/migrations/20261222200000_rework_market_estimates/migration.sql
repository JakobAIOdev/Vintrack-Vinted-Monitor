-- Estimates now compare a listing with similar titles instead of a fixed
-- brand/size scope, so the scope gives way to a confidence, the comparables
-- shown as evidence and a stored verdict.
ALTER TABLE items
    DROP COLUMN market_scope,
    ADD COLUMN market_confidence VARCHAR(10),
    ADD COLUMN market_deal BOOLEAN NOT NULL DEFAULT false,
    ADD COLUMN market_comparables JSONB;

-- Alert only about listings this far below the market median. Listings stay in
-- the feed either way.
ALTER TABLE monitors
    ADD COLUMN min_deal_percent INTEGER,
    ADD COLUMN alert_without_estimate BOOLEAN NOT NULL DEFAULT true;

-- Recent public asking prices per region. The worker restores its in-memory
-- comparison index from here after a restart and keeps the table bounded.
CREATE TABLE market_listings (
    region VARCHAR(5) NOT NULL,
    item_id BIGINT NOT NULL,
    seller_id BIGINT NOT NULL DEFAULT 0,
    title TEXT NOT NULL,
    brand TEXT NOT NULL DEFAULT '',
    size TEXT NOT NULL DEFAULT '',
    condition TEXT NOT NULL DEFAULT '',
    price_minor BIGINT NOT NULL,
    url TEXT NOT NULL,
    image_url TEXT NOT NULL DEFAULT '',
    seen_at TIMESTAMP(6) NOT NULL,
    CONSTRAINT market_listings_pkey PRIMARY KEY (region, item_id)
);

CREATE INDEX market_listings_region_seen_at_idx ON market_listings (region, seen_at DESC);
