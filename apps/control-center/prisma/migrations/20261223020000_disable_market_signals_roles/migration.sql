-- Every role starts switched off as well, so enabling the feature does not open
-- it to all members at once. A policy an admin already changed is left alone.
UPDATE feature_policies
SET free_enabled = false, premium_enabled = false, admin_enabled = false, updated_at = CURRENT_TIMESTAMP
WHERE feature = 'market_signals' AND enabled = false AND revision = 1;
