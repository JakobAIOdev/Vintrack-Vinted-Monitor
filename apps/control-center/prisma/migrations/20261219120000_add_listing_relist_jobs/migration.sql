-- A relist removes one of the member's own listings and uploads it again.
-- The snapshot and its photos are stored before anything is deleted, so a
-- failed upload can always be repeated from here.
CREATE TABLE listing_relist_jobs (
    id BIGSERIAL PRIMARY KEY,
    user_id TEXT NOT NULL REFERENCES "User"(id) ON DELETE CASCADE ON UPDATE CASCADE,
    account_id BIGINT NOT NULL CHECK (account_id > 0),
    domain VARCHAR(255) NOT NULL,
    source_item_id BIGINT NOT NULL CHECK (source_item_id > 0),
    new_item_id BIGINT CHECK (new_item_id IS NULL OR new_item_id > 0),
    stage VARCHAR(20) NOT NULL DEFAULT 'snapshotted'
        CHECK (stage IN ('snapshotted', 'deleted', 'completed', 'discarded')),
    error_code VARCHAR(40) NOT NULL DEFAULT '',
    title VARCHAR(200) NOT NULL,
    snapshot JSONB NOT NULL,
    attempts INTEGER NOT NULL DEFAULT 0,
    claimed_until TIMESTAMP(6),
    created_at TIMESTAMP(6) NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMP(6) NOT NULL DEFAULT CURRENT_TIMESTAMP,
    deleted_at TIMESTAMP(6),
    completed_at TIMESTAMP(6)
);
CREATE INDEX listing_relist_jobs_user_id_account_id_domain_created_at_idx
    ON listing_relist_jobs(user_id, account_id, domain, created_at);
-- One open relist per listing.
CREATE UNIQUE INDEX listing_relist_jobs_open_source_item_key
    ON listing_relist_jobs(user_id, account_id, domain, source_item_id)
    WHERE stage IN ('snapshotted', 'deleted');

CREATE TABLE listing_relist_photos (
    job_id BIGINT NOT NULL REFERENCES listing_relist_jobs(id) ON DELETE CASCADE ON UPDATE CASCADE,
    position SMALLINT NOT NULL CHECK (position >= 0 AND position < 20),
    content_type VARCHAR(20) NOT NULL CHECK (content_type IN ('image/jpeg', 'image/png', 'image/webp')),
    data BYTEA NOT NULL CHECK (octet_length(data) BETWEEN 1 AND 10485760),
    PRIMARY KEY (job_id, position)
);

-- Off until an operator enables it: relisting deletes live listings.
INSERT INTO feature_policies (feature, enabled, free_enabled, premium_enabled, admin_enabled, revision, updated_at)
VALUES ('relist_listings', false, true, true, true, 1, CURRENT_TIMESTAMP)
ON CONFLICT (feature) DO NOTHING;
