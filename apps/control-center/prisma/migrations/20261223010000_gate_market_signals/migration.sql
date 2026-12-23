-- Market prices and deal alerts start switched off under Admin, Features. Once
-- enabled there, every member still has to switch the feature on.
INSERT INTO feature_policies (feature, enabled, free_enabled, premium_enabled, admin_enabled, revision, updated_at)
VALUES ('market_signals', false, true, true, true, 1, CURRENT_TIMESTAMP)
ON CONFLICT (feature) DO NOTHING;
