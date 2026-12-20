-- Browser push notifications to installed Vintrack apps.

CREATE TABLE "push_subscriptions" (
    "id" SERIAL NOT NULL,
    "userId" TEXT NOT NULL,
    "endpoint" TEXT NOT NULL,
    "p256dh" VARCHAR(128) NOT NULL,
    "auth" VARCHAR(64) NOT NULL,
    "device_label" VARCHAR(100),
    "last_sent_at" TIMESTAMP(6),
    "created_at" TIMESTAMP(6) NOT NULL DEFAULT CURRENT_TIMESTAMP,
    "updated_at" TIMESTAMP(6) NOT NULL,

    CONSTRAINT "push_subscriptions_pkey" PRIMARY KEY ("id")
);

CREATE UNIQUE INDEX "push_subscriptions_endpoint_key" ON "push_subscriptions"("endpoint");
CREATE INDEX "push_subscriptions_userId_idx" ON "push_subscriptions"("userId");

ALTER TABLE "push_subscriptions"
    ADD CONSTRAINT "push_subscriptions_userId_fkey"
    FOREIGN KEY ("userId") REFERENCES "User"("id") ON DELETE CASCADE ON UPDATE CASCADE;

-- Push follows the member's devices: once a device is subscribed, every
-- monitor and Price Watch sends to it unless the member mutes it there.
ALTER TABLE "monitors" ADD COLUMN "push_active" BOOLEAN NOT NULL DEFAULT true;
ALTER TABLE "price_watches" ADD COLUMN "push_active" BOOLEAN NOT NULL DEFAULT true;

ALTER TABLE "alert_deliveries" DROP CONSTRAINT "alert_deliveries_channel_check";
ALTER TABLE "alert_deliveries"
    ADD CONSTRAINT "alert_deliveries_channel_check"
    CHECK ("channel" IN ('discord', 'telegram', 'push'));
