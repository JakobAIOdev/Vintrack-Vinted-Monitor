-- Set when Vintrack switched a channel off because its Discord webhook or
-- Telegram chat no longer exists. Cleared by the member's next change.
ALTER TABLE monitors
    ADD COLUMN webhook_disabled_at TIMESTAMP(6),
    ADD COLUMN telegram_disabled_at TIMESTAMP(6);

ALTER TABLE price_watches
    ADD COLUMN webhook_disabled_at TIMESTAMP(6),
    ADD COLUMN telegram_disabled_at TIMESTAMP(6);
