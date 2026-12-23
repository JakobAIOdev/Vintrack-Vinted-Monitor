-- Categories of the search that found a listing. Vinted does not return a
-- listing's own category, and titles alone confuse a console with its games.
ALTER TABLE market_listings
    ADD COLUMN categories TEXT NOT NULL DEFAULT '';
