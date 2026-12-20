-- Reseller finance ledger: purchases, inventory items, sales, expenses and
-- per-member settings. Amounts are minor units (cents) in the row's currency.
-- CreateTable
CREATE TABLE "finance_purchases" (
    "id" BIGSERIAL NOT NULL,
    "user_id" TEXT NOT NULL,
    "purchased_at" TIMESTAMP(6) NOT NULL,
    "platform" VARCHAR(20) NOT NULL,
    "seller" VARCHAR(200),
    "source_url" VARCHAR(1000),
    "vinted_item_id" BIGINT,
    "item_cost" INTEGER NOT NULL DEFAULT 0,
    "buyer_fee" INTEGER NOT NULL DEFAULT 0,
    "shipping_cost" INTEGER NOT NULL DEFAULT 0,
    "other_cost" INTEGER NOT NULL DEFAULT 0,
    "currency" VARCHAR(3) NOT NULL,
    "notes" VARCHAR(2000),
    "created_at" TIMESTAMP(6) NOT NULL DEFAULT CURRENT_TIMESTAMP,

    CONSTRAINT "finance_purchases_pkey" PRIMARY KEY ("id")
);

-- CreateTable
CREATE TABLE "finance_items" (
    "id" BIGSERIAL NOT NULL,
    "user_id" TEXT NOT NULL,
    "purchase_id" BIGINT,
    "sku" VARCHAR(20) NOT NULL,
    "title" VARCHAR(300) NOT NULL,
    "brand" VARCHAR(100),
    "size" VARCHAR(50),
    "category" VARCHAR(100),
    "condition" VARCHAR(100),
    "photo_url" VARCHAR(1000),
    "storage_location" VARCHAR(100),
    "tags" TEXT[] DEFAULT ARRAY[]::TEXT[],
    "notes" VARCHAR(2000),
    "status" VARCHAR(20) NOT NULL DEFAULT 'in_stock',
    "allocated_cost" INTEGER NOT NULL DEFAULT 0,
    "currency" VARCHAR(3) NOT NULL,
    "estimated_value" INTEGER,
    "vinted_listing_id" BIGINT,
    "listed_at" TIMESTAMP(6),
    "acquired_at" TIMESTAMP(6) NOT NULL DEFAULT CURRENT_TIMESTAMP,
    "created_at" TIMESTAMP(6) NOT NULL DEFAULT CURRENT_TIMESTAMP,
    "updated_at" TIMESTAMP(6) NOT NULL DEFAULT CURRENT_TIMESTAMP,

    CONSTRAINT "finance_items_pkey" PRIMARY KEY ("id")
);

-- CreateTable
CREATE TABLE "finance_sales" (
    "id" BIGSERIAL NOT NULL,
    "user_id" TEXT NOT NULL,
    "sale_group_id" VARCHAR(36) NOT NULL,
    "item_id" BIGINT NOT NULL,
    "platform" VARCHAR(20) NOT NULL,
    "sold_at" TIMESTAMP(6) NOT NULL,
    "sale_price" INTEGER NOT NULL,
    "shipping_charged" INTEGER NOT NULL DEFAULT 0,
    "platform_fee" INTEGER NOT NULL DEFAULT 0,
    "shipping_cost" INTEGER NOT NULL DEFAULT 0,
    "other_cost" INTEGER NOT NULL DEFAULT 0,
    "currency" VARCHAR(3) NOT NULL,
    "buyer" VARCHAR(200),
    "status" VARCHAR(20) NOT NULL DEFAULT 'completed',
    "paid_out_at" TIMESTAMP(6),
    "vinted_listing_id" BIGINT,
    "created_at" TIMESTAMP(6) NOT NULL DEFAULT CURRENT_TIMESTAMP,

    CONSTRAINT "finance_sales_pkey" PRIMARY KEY ("id")
);

-- CreateTable
CREATE TABLE "finance_expenses" (
    "id" BIGSERIAL NOT NULL,
    "user_id" TEXT NOT NULL,
    "spent_at" TIMESTAMP(6) NOT NULL,
    "category" VARCHAR(30) NOT NULL,
    "amount" INTEGER NOT NULL,
    "currency" VARCHAR(3) NOT NULL,
    "item_id" BIGINT,
    "note" VARCHAR(500),
    "created_at" TIMESTAMP(6) NOT NULL DEFAULT CURRENT_TIMESTAMP,

    CONSTRAINT "finance_expenses_pkey" PRIMARY KEY ("id")
);

-- CreateTable
CREATE TABLE "finance_settings" (
    "user_id" TEXT NOT NULL,
    "base_currency" VARCHAR(3) NOT NULL DEFAULT 'EUR',
    "time_zone" VARCHAR(64) NOT NULL DEFAULT 'Europe/Berlin',
    "fee_presets" JSONB,
    "monthly_goal" INTEGER,
    "stale_days" INTEGER NOT NULL DEFAULT 60,
    "wardrobe_sync_enabled" BOOLEAN NOT NULL DEFAULT true,
    "last_wardrobe_sync_at" TIMESTAMP(6),
    "wardrobe_snapshot" JSONB,
    "next_sku" INTEGER NOT NULL DEFAULT 1,
    "updated_at" TIMESTAMP(6) NOT NULL DEFAULT CURRENT_TIMESTAMP,

    CONSTRAINT "finance_settings_pkey" PRIMARY KEY ("user_id")
);

-- CreateTable
CREATE TABLE "finance_sync_dismissals" (
    "user_id" TEXT NOT NULL,
    "vinted_item_id" BIGINT NOT NULL,
    "kind" VARCHAR(20) NOT NULL,
    "created_at" TIMESTAMP(6) NOT NULL DEFAULT CURRENT_TIMESTAMP,

    CONSTRAINT "finance_sync_dismissals_pkey" PRIMARY KEY ("user_id","vinted_item_id","kind")
);

-- CreateIndex
CREATE INDEX "finance_purchases_user_id_purchased_at_idx" ON "finance_purchases"("user_id", "purchased_at");

-- CreateIndex
CREATE INDEX "finance_items_user_id_status_idx" ON "finance_items"("user_id", "status");

-- CreateIndex
CREATE INDEX "finance_items_purchase_id_idx" ON "finance_items"("purchase_id");

-- CreateIndex
CREATE UNIQUE INDEX "finance_items_user_id_sku_key" ON "finance_items"("user_id", "sku");

-- CreateIndex
CREATE UNIQUE INDEX "finance_items_user_id_vinted_listing_id_key" ON "finance_items"("user_id", "vinted_listing_id");

-- CreateIndex
CREATE INDEX "finance_sales_user_id_sold_at_idx" ON "finance_sales"("user_id", "sold_at");

-- CreateIndex
CREATE INDEX "finance_sales_item_id_idx" ON "finance_sales"("item_id");

-- CreateIndex
CREATE INDEX "finance_sales_sale_group_id_idx" ON "finance_sales"("sale_group_id");

-- CreateIndex
CREATE INDEX "finance_expenses_user_id_spent_at_idx" ON "finance_expenses"("user_id", "spent_at");

-- AddForeignKey
ALTER TABLE "finance_purchases" ADD CONSTRAINT "finance_purchases_user_id_fkey" FOREIGN KEY ("user_id") REFERENCES "User"("id") ON DELETE CASCADE ON UPDATE CASCADE;

-- AddForeignKey
ALTER TABLE "finance_items" ADD CONSTRAINT "finance_items_user_id_fkey" FOREIGN KEY ("user_id") REFERENCES "User"("id") ON DELETE CASCADE ON UPDATE CASCADE;

-- AddForeignKey
ALTER TABLE "finance_items" ADD CONSTRAINT "finance_items_purchase_id_fkey" FOREIGN KEY ("purchase_id") REFERENCES "finance_purchases"("id") ON DELETE SET NULL ON UPDATE CASCADE;

-- AddForeignKey
ALTER TABLE "finance_sales" ADD CONSTRAINT "finance_sales_user_id_fkey" FOREIGN KEY ("user_id") REFERENCES "User"("id") ON DELETE CASCADE ON UPDATE CASCADE;

-- AddForeignKey
ALTER TABLE "finance_sales" ADD CONSTRAINT "finance_sales_item_id_fkey" FOREIGN KEY ("item_id") REFERENCES "finance_items"("id") ON DELETE CASCADE ON UPDATE CASCADE;

-- AddForeignKey
ALTER TABLE "finance_expenses" ADD CONSTRAINT "finance_expenses_user_id_fkey" FOREIGN KEY ("user_id") REFERENCES "User"("id") ON DELETE CASCADE ON UPDATE CASCADE;

-- AddForeignKey
ALTER TABLE "finance_expenses" ADD CONSTRAINT "finance_expenses_item_id_fkey" FOREIGN KEY ("item_id") REFERENCES "finance_items"("id") ON DELETE SET NULL ON UPDATE CASCADE;

-- AddForeignKey
ALTER TABLE "finance_settings" ADD CONSTRAINT "finance_settings_user_id_fkey" FOREIGN KEY ("user_id") REFERENCES "User"("id") ON DELETE CASCADE ON UPDATE CASCADE;

-- AddForeignKey
ALTER TABLE "finance_sync_dismissals" ADD CONSTRAINT "finance_sync_dismissals_user_id_fkey" FOREIGN KEY ("user_id") REFERENCES "User"("id") ON DELETE CASCADE ON UPDATE CASCADE;


-- Amounts are never negative; statuses stay within the known sets.
ALTER TABLE "finance_purchases" ADD CONSTRAINT "finance_purchases_amounts_check"
    CHECK ("item_cost" >= 0 AND "buyer_fee" >= 0 AND "shipping_cost" >= 0 AND "other_cost" >= 0);
ALTER TABLE "finance_items" ADD CONSTRAINT "finance_items_amounts_check"
    CHECK ("allocated_cost" >= 0 AND ("estimated_value" IS NULL OR "estimated_value" >= 0));
ALTER TABLE "finance_items" ADD CONSTRAINT "finance_items_status_check"
    CHECK ("status" IN ('in_stock', 'listed', 'reserved', 'sold', 'kept', 'written_off'));
ALTER TABLE "finance_sales" ADD CONSTRAINT "finance_sales_amounts_check"
    CHECK ("sale_price" >= 0 AND "shipping_charged" >= 0 AND "platform_fee" >= 0 AND "shipping_cost" >= 0 AND "other_cost" >= 0);
ALTER TABLE "finance_sales" ADD CONSTRAINT "finance_sales_status_check"
    CHECK ("status" IN ('pending', 'completed', 'returned', 'cancelled'));
ALTER TABLE "finance_expenses" ADD CONSTRAINT "finance_expenses_amount_check"
    CHECK ("amount" >= 0);

-- An item can have at most one sale that still counts.
CREATE UNIQUE INDEX "finance_sales_active_item_key"
    ON "finance_sales"("item_id")
    WHERE "status" IN ('pending', 'completed');
