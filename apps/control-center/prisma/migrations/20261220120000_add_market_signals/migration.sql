-- Parsed price, comparable-listing estimate and heuristic risk hints for a
-- detected item. The estimate describes current asking prices of listings the
-- monitor saw, not sold prices. All columns are optional for existing rows.
ALTER TABLE items
    ADD COLUMN price_minor BIGINT,
    ADD COLUMN currency VARCHAR(3),
    ADD COLUMN market_median_minor BIGINT,
    ADD COLUMN market_p25_minor BIGINT,
    ADD COLUMN market_p75_minor BIGINT,
    ADD COLUMN market_sample_size INTEGER,
    ADD COLUMN market_scope VARCHAR(10),
    ADD COLUMN risk_signals TEXT[] NOT NULL DEFAULT ARRAY[]::TEXT[];

-- Market price and risk hints are opt-in per member while the feature is new.
ALTER TABLE "User"
    ADD COLUMN market_signals_enabled BOOLEAN NOT NULL DEFAULT false;
