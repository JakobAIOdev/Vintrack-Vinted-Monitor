"use server";

import { randomUUID } from "node:crypto";
import { Prisma } from "@prisma/client";
import { revalidatePath } from "next/cache";
import { auth } from "@/auth";
import { db } from "@/lib/db";
import { getFeatureAccessForUser } from "@/lib/features.server";
import { allocate } from "@/lib/finance/allocation";
import {
    FINANCE_PLATFORMS,
    MANUAL_ITEM_STATUSES,
    MAX_AMOUNT_MINOR,
    isExpenseCategory,
    isFinanceCurrency,
    isFinancePlatform,
    type FinancePlatform,
    type ItemStatus,
} from "@/lib/finance/constants";
import { normalizeFeePreset, type FeePresets } from "@/lib/finance/fees";
import {
    dayKeyToTimestamp,
    getFinanceSettings,
    isValidTimeZone,
    reserveSkus,
    todayKeyFor,
} from "@/lib/finance/finance.server";
import { parseMoney } from "@/lib/finance/money";
import { addDays, isDayKey } from "@/lib/finance/periods";
import {
    IMPORT_FIELDS,
    MAX_IMPORT_BYTES,
    MAX_IMPORT_ROWS,
    buildImportRows,
    parseCsv,
    parseTags,
    type ImportError,
    type ImportMapping,
} from "@/lib/finance/csv";
import type { WardrobeSuggestion } from "@/lib/finance/wardrobe";
import {
    prefillFromListing,
    sanitizePrefill,
    type PurchasePrefill,
} from "@/lib/finance/prefill";
import { parsePriceWatchUrl } from "@/lib/price-watch";
import { REGIONS } from "@/lib/regions";

export type FinanceActionResult<T = undefined> =
    | { ok: true; message?: string; data?: T }
    | { ok: false; message: string };

const TX_OPTIONS = { maxWait: 5_000, timeout: 15_000 } as const;
const MAX_ITEMS_PER_PURCHASE = 50;
const MAX_ITEMS_PER_SALE = 50;
const MAX_BULK = 500;

class InputError extends Error {}

async function requireFinanceUser() {
    const session = await auth();
    const userId = session?.user?.id;
    if (!userId) throw new InputError("Sign in again to continue.");
    const access = await getFeatureAccessForUser("finance", userId);
    if (!access.allowed) throw new InputError("Finance is not available for your account.");
    return userId;
}

function fail(error: unknown): { ok: false; message: string } {
    if (error instanceof InputError) return { ok: false, message: error.message };
    if (
        error instanceof Prisma.PrismaClientKnownRequestError &&
        error.code === "P2002"
    ) {
        return { ok: false, message: "That Vinted listing is already linked to another item." };
    }
    console.error("[finance] action failed", error);
    return { ok: false, message: "Something went wrong. Please try again." };
}

function refresh() {
    revalidatePath("/finance", "layout");
}

// ------------------------------------------------------------ validation --

function parseId(value: unknown, label = "item") {
    if (typeof value !== "string" || !/^\d{1,19}$/.test(value)) {
        throw new InputError(`Unknown ${label}.`);
    }
    return BigInt(value);
}

function parseIds(values: unknown, label = "item") {
    if (!Array.isArray(values) || values.length === 0) {
        throw new InputError(`Select at least one ${label}.`);
    }
    if (values.length > MAX_BULK) throw new InputError(`Select at most ${MAX_BULK} items.`);
    return [...new Set(values.map((value) => parseId(value, label)))];
}

function amount(value: unknown, label: string, required = false) {
    if (value === "" || value === null || value === undefined) {
        if (required) throw new InputError(`Enter ${label}.`);
        return 0;
    }
    const minor = parseMoney(value as string | number);
    if (minor === null) throw new InputError(`${label[0].toUpperCase()}${label.slice(1)} is not a valid amount.`);
    return minor;
}

function optionalAmount(value: unknown, label: string) {
    if (value === "" || value === null || value === undefined) return null;
    return amount(value, label);
}

function text(value: unknown, max: number) {
    if (typeof value !== "string") return null;
    const trimmed = value.trim().replace(/\s+/g, " ");
    return trimmed ? trimmed.slice(0, max) : null;
}

function longText(value: unknown, max: number) {
    if (typeof value !== "string") return null;
    const trimmed = value.trim();
    return trimmed ? trimmed.slice(0, max) : null;
}

function httpUrl(value: unknown) {
    const raw = text(value, 1000);
    if (!raw) return null;
    try {
        const url = new URL(raw);
        return url.protocol === "https:" || url.protocol === "http:" ? url.toString() : null;
    } catch {
        return null;
    }
}

function platform(value: unknown): FinancePlatform {
    if (!isFinancePlatform(value)) throw new InputError("Choose a platform.");
    return value;
}

function currency(value: unknown) {
    if (!isFinanceCurrency(value)) throw new InputError("Choose a currency.");
    return value;
}

function date(value: unknown, todayKey: string, label: string) {
    if (!isDayKey(value)) throw new InputError(`Enter a valid ${label}.`);
    if (value > addDays(todayKey, 1)) throw new InputError(`The ${label} is in the future.`);
    if (value < "2000-01-01") throw new InputError(`The ${label} is too far in the past.`);
    return dayKeyToTimestamp(value);
}

function tags(value: unknown) {
    if (Array.isArray(value)) return parseTags(value.filter((tag) => typeof tag === "string").join(","));
    if (typeof value === "string") return parseTags(value);
    return [];
}

function vintedId(value: unknown) {
    if (value === null || value === undefined || value === "") return null;
    const raw = String(value);
    if (!/^\d{1,19}$/.test(raw)) return null;
    return BigInt(raw);
}

// ------------------------------------------------------------- purchases --

export type ItemDraftInput = {
    title: string;
    brand?: string;
    size?: string;
    category?: string;
    condition?: string;
    photoUrl?: string;
    storageLocation?: string;
    tags?: string[] | string;
    notes?: string;
    estimatedValue?: string;
    vintedListingId?: string | null;
};

export type PurchaseInput = {
    purchasedAt: string;
    platform: string;
    seller?: string;
    sourceUrl?: string;
    vintedItemId?: string | null;
    itemCost: string;
    buyerFee?: string;
    shippingCost?: string;
    otherCost?: string;
    currency: string;
    notes?: string;
    split?: "even" | "value";
    items: ItemDraftInput[];
};

function readItemDraft(draft: ItemDraftInput) {
    const title = text(draft?.title, 300);
    if (!title) throw new InputError("Every item needs a title.");
    return {
        title,
        brand: text(draft.brand, 100),
        size: text(draft.size, 50),
        category: text(draft.category, 100),
        condition: text(draft.condition, 100),
        photo_url: httpUrl(draft.photoUrl),
        storage_location: text(draft.storageLocation, 100),
        tags: tags(draft.tags),
        notes: longText(draft.notes, 2000),
        estimated_value: optionalAmount(draft.estimatedValue, "the estimated value"),
        vinted_listing_id: vintedId(draft.vintedListingId),
    };
}

function readPurchase(input: PurchaseInput, todayKey: string) {
    const costs = {
        item_cost: amount(input.itemCost, "the price paid", true),
        buyer_fee: amount(input.buyerFee, "the buyer fee"),
        shipping_cost: amount(input.shippingCost, "the shipping cost"),
        other_cost: amount(input.otherCost, "other costs"),
    };
    const total = costs.item_cost + costs.buyer_fee + costs.shipping_cost + costs.other_cost;
    if (total > MAX_AMOUNT_MINOR) throw new InputError("The purchase total is too large.");
    return {
        purchased_at: date(input.purchasedAt, todayKey, "purchase date"),
        platform: platform(input.platform),
        seller: text(input.seller, 200),
        source_url: httpUrl(input.sourceUrl),
        vinted_item_id: vintedId(input.vintedItemId),
        currency: currency(input.currency),
        notes: longText(input.notes, 2000),
        ...costs,
        total,
    };
}

export async function createPurchase(
    input: PurchaseInput,
): Promise<FinanceActionResult<{ itemIds: string[] }>> {
    try {
        const userId = await requireFinanceUser();
        const settings = await getFinanceSettings(userId);
        const purchase = readPurchase(input, todayKeyFor(settings));
        if (!Array.isArray(input.items) || input.items.length === 0) {
            throw new InputError("Add at least one item.");
        }
        if (input.items.length > MAX_ITEMS_PER_PURCHASE) {
            throw new InputError(`A purchase can hold at most ${MAX_ITEMS_PER_PURCHASE} items.`);
        }
        const drafts = input.items.map(readItemDraft);
        const weights =
            input.split === "value"
                ? drafts.map((draft) => draft.estimated_value ?? 0)
                : drafts.map(() => 1);
        const { total, ...purchaseRow } = purchase;
        const costs = allocate(total, weights);

        const itemIds = await db.$transaction(async (tx) => {
            const created = await tx.finance_purchases.create({
                data: { user_id: userId, ...purchaseRow },
                select: { id: true },
            });
            const skus = await reserveSkus(tx, userId, drafts.length);
            const ids: string[] = [];
            for (const [index, draft] of drafts.entries()) {
                const item = await tx.finance_items.create({
                    data: {
                        user_id: userId,
                        purchase_id: created.id,
                        sku: skus[index],
                        ...draft,
                        status: draft.vinted_listing_id ? "listed" : "in_stock",
                        listed_at: draft.vinted_listing_id ? new Date() : null,
                        allocated_cost: costs[index],
                        currency: purchase.currency,
                        acquired_at: purchase.purchased_at,
                    },
                    select: { id: true },
                });
                ids.push(item.id.toString());
            }
            return ids;
        }, TX_OPTIONS);
        refresh();
        return {
            ok: true,
            data: { itemIds },
            message: itemIds.length === 1 ? "Item added to your inventory." : `${itemIds.length} items added to your inventory.`,
        };
    } catch (error) {
        return fail(error);
    }
}

export async function updatePurchase(
    id: string,
    input: Omit<PurchaseInput, "items" | "split">,
): Promise<FinanceActionResult> {
    try {
        const userId = await requireFinanceUser();
        const purchaseId = parseId(id, "purchase");
        const settings = await getFinanceSettings(userId);
        const purchase = readPurchase({ ...input, items: [] }, todayKeyFor(settings));
        const { total, ...purchaseRow } = purchase;
        await db.$transaction(async (tx) => {
            const existing = await tx.finance_purchases.findFirst({
                where: { id: purchaseId, user_id: userId },
                select: { id: true, items: { select: { id: true, allocated_cost: true }, orderBy: { id: "asc" } } },
            });
            if (!existing) throw new InputError("Purchase not found.");
            await tx.finance_purchases.update({ where: { id: purchaseId }, data: purchaseRow });
            // Keep each item's share of the purchase when the total changes.
            const shares = allocate(total, existing.items.map((item) => item.allocated_cost));
            for (const [index, item] of existing.items.entries()) {
                await tx.finance_items.update({
                    where: { id: item.id },
                    data: {
                        allocated_cost: shares[index],
                        currency: purchase.currency,
                        acquired_at: purchase.purchased_at,
                    },
                });
            }
        }, TX_OPTIONS);
        refresh();
        return { ok: true, message: "Purchase updated." };
    } catch (error) {
        return fail(error);
    }
}

export async function deletePurchase(id: string): Promise<FinanceActionResult> {
    try {
        const userId = await requireFinanceUser();
        const purchaseId = parseId(id, "purchase");
        await db.$transaction(async (tx) => {
            const existing = await tx.finance_purchases.findFirst({
                where: { id: purchaseId, user_id: userId },
                select: { id: true },
            });
            if (!existing) throw new InputError("Purchase not found.");
            await tx.finance_items.deleteMany({ where: { purchase_id: purchaseId, user_id: userId } });
            await tx.finance_purchases.delete({ where: { id: purchaseId } });
        }, TX_OPTIONS);
        refresh();
        return { ok: true, message: "Purchase and its items deleted." };
    } catch (error) {
        return fail(error);
    }
}

// ----------------------------------------------------------------- items --

export type ItemUpdateInput = ItemDraftInput & {
    allocatedCost?: string;
    acquiredAt?: string;
};

export async function updateItem(id: string, input: ItemUpdateInput): Promise<FinanceActionResult> {
    try {
        const userId = await requireFinanceUser();
        const itemId = parseId(id);
        const settings = await getFinanceSettings(userId);
        const draft = readItemDraft(input);
        const existing = await db.finance_items.findFirst({
            where: { id: itemId, user_id: userId },
            select: { id: true, status: true, vinted_listing_id: true },
        });
        if (!existing) throw new InputError("Item not found.");
        const linkingNow = draft.vinted_listing_id !== null && existing.vinted_listing_id === null;
        await db.finance_items.update({
            where: { id: itemId },
            data: {
                ...draft,
                ...(input.allocatedCost !== undefined
                    ? { allocated_cost: amount(input.allocatedCost, "the item cost") }
                    : {}),
                ...(input.acquiredAt
                    ? { acquired_at: date(input.acquiredAt, todayKeyFor(settings), "purchase date") }
                    : {}),
                ...(linkingNow && existing.status === "in_stock"
                    ? { status: "listed", listed_at: new Date() }
                    : {}),
            },
        });
        refresh();
        return { ok: true, message: "Item saved." };
    } catch (error) {
        return fail(error);
    }
}

export async function setItemsStatus(ids: string[], status: string): Promise<FinanceActionResult> {
    try {
        const userId = await requireFinanceUser();
        const itemIds = parseIds(ids);
        if (!MANUAL_ITEM_STATUSES.includes(status as ItemStatus)) {
            throw new InputError("Record a sale to mark an item as sold.");
        }
        const result = await db.finance_items.updateMany({
            where: { id: { in: itemIds }, user_id: userId, status: { not: "sold" } },
            data: {
                status,
                ...(status === "listed" ? { listed_at: new Date() } : {}),
            },
        });
        refresh();
        const skipped = itemIds.length - result.count;
        return {
            ok: true,
            message:
                skipped > 0
                    ? `${result.count} updated. ${skipped} sold item${skipped === 1 ? " was" : "s were"} skipped; mark the sale as returned instead.`
                    : `${result.count} item${result.count === 1 ? "" : "s"} updated.`,
        };
    } catch (error) {
        return fail(error);
    }
}

export async function addItemsTag(ids: string[], tag: string): Promise<FinanceActionResult> {
    try {
        const userId = await requireFinanceUser();
        const itemIds = parseIds(ids);
        const [clean] = parseTags(tag);
        if (!clean) throw new InputError("Enter a tag.");
        const items = await db.finance_items.findMany({
            where: { id: { in: itemIds }, user_id: userId },
            select: { id: true, tags: true },
        });
        await db.$transaction(
            items
                .filter((item) => !item.tags.includes(clean) && item.tags.length < 10)
                .map((item) =>
                    db.finance_items.update({
                        where: { id: item.id },
                        data: { tags: [...item.tags, clean] },
                    }),
                ),
        );
        refresh();
        return { ok: true, message: `Tagged ${items.length} item${items.length === 1 ? "" : "s"} with #${clean}.` };
    } catch (error) {
        return fail(error);
    }
}

export async function deleteItems(ids: string[]): Promise<FinanceActionResult> {
    try {
        const userId = await requireFinanceUser();
        const itemIds = parseIds(ids);
        const result = await db.$transaction(async (tx) => {
            const deleted = await tx.finance_items.deleteMany({
                where: { id: { in: itemIds }, user_id: userId },
            });
            // A purchase without items has nothing left to describe.
            await tx.finance_purchases.deleteMany({
                where: { user_id: userId, items: { none: {} } },
            });
            return deleted;
        }, TX_OPTIONS);
        refresh();
        return { ok: true, message: `${result.count} item${result.count === 1 ? "" : "s"} deleted.` };
    } catch (error) {
        return fail(error);
    }
}

// ----------------------------------------------------------------- sales --

export type SaleInput = {
    itemIds: string[];
    soldAt: string;
    platform: string;
    salePrice: string;
    shippingCharged?: string;
    platformFee?: string;
    shippingCost?: string;
    otherCost?: string;
    buyer?: string;
    status?: "pending" | "completed";
    vintedListingId?: string | null;
};

export async function recordSale(input: SaleInput): Promise<FinanceActionResult<{ saleGroupId: string }>> {
    try {
        const userId = await requireFinanceUser();
        const settings = await getFinanceSettings(userId);
        const itemIds = parseIds(input.itemIds);
        if (itemIds.length > MAX_ITEMS_PER_SALE) {
            throw new InputError(`A sale can hold at most ${MAX_ITEMS_PER_SALE} items.`);
        }
        const soldAt = date(input.soldAt, todayKeyFor(settings), "sale date");
        const salePlatform = platform(input.platform);
        const amounts = {
            sale_price: amount(input.salePrice, "the sale price", true),
            shipping_charged: amount(input.shippingCharged, "the shipping charged"),
            platform_fee: amount(input.platformFee, "the platform fee"),
            shipping_cost: amount(input.shippingCost, "your shipping cost"),
            other_cost: amount(input.otherCost, "other costs"),
        };
        const status = input.status === "pending" ? "pending" : "completed";
        const saleGroupId = randomUUID();

        await db.$transaction(async (tx) => {
            const items = await tx.finance_items.findMany({
                where: { id: { in: itemIds }, user_id: userId },
                select: {
                    id: true,
                    status: true,
                    currency: true,
                    allocated_cost: true,
                    estimated_value: true,
                    vinted_listing_id: true,
                },
                orderBy: { id: "asc" },
            });
            if (items.length !== itemIds.length) throw new InputError("Some items no longer exist.");
            if (items.some((item) => item.status === "sold")) {
                throw new InputError("One of these items is already sold.");
            }
            const currencies = new Set(items.map((item) => item.currency));
            if (currencies.size > 1) {
                throw new InputError("Items bought in different currencies cannot share one sale.");
            }
            // Split the sale by what each item was expected to fetch, falling
            // back to what it cost, so each flip keeps a sensible profit.
            const weights = items.every((item) => item.estimated_value)
                ? items.map((item) => item.estimated_value ?? 0)
                : items.map((item) => item.allocated_cost);
            const shares = Object.fromEntries(
                Object.entries(amounts).map(([key, total]) => [key, allocate(total, weights)]),
            ) as Record<keyof typeof amounts, number[]>;
            const listingId = vintedId(input.vintedListingId);
            for (const [index, item] of items.entries()) {
                await tx.finance_sales.create({
                    data: {
                        user_id: userId,
                        sale_group_id: saleGroupId,
                        item_id: item.id,
                        platform: salePlatform,
                        sold_at: soldAt,
                        sale_price: shares.sale_price[index],
                        shipping_charged: shares.shipping_charged[index],
                        platform_fee: shares.platform_fee[index],
                        shipping_cost: shares.shipping_cost[index],
                        other_cost: shares.other_cost[index],
                        currency: item.currency,
                        buyer: text(input.buyer, 200),
                        status,
                        paid_out_at: status === "completed" ? new Date() : null,
                        vinted_listing_id: items.length === 1 ? listingId ?? item.vinted_listing_id : item.vinted_listing_id,
                    },
                });
            }
            await tx.finance_items.updateMany({
                where: { id: { in: itemIds }, user_id: userId },
                data: { status: "sold" },
            });
        }, TX_OPTIONS);
        refresh();
        return { ok: true, data: { saleGroupId }, message: "Sale recorded." };
    } catch (error) {
        if (
            error instanceof Prisma.PrismaClientKnownRequestError &&
            error.code === "P2002"
        ) {
            return { ok: false, message: "One of these items is already sold." };
        }
        return fail(error);
    }
}

export async function setSaleStatus(
    saleGroupId: string,
    status: "pending" | "completed" | "returned" | "cancelled",
): Promise<FinanceActionResult> {
    try {
        const userId = await requireFinanceUser();
        if (!/^[0-9a-f-]{36}$/.test(saleGroupId)) throw new InputError("Unknown sale.");
        if (!["pending", "completed", "returned", "cancelled"].includes(status)) {
            throw new InputError("Unknown sale status.");
        }
        await db.$transaction(async (tx) => {
            const sales = await tx.finance_sales.findMany({
                where: { sale_group_id: saleGroupId, user_id: userId },
                select: { id: true, item_id: true, status: true },
            });
            if (sales.length === 0) throw new InputError("Sale not found.");
            const reopening = status === "pending" || status === "completed";
            if (reopening && sales.some((sale) => sale.status === "returned" || sale.status === "cancelled")) {
                // The item may have been sold again since; check before counting it twice.
                const otherActive = await tx.finance_sales.count({
                    where: {
                        item_id: { in: sales.map((sale) => sale.item_id) },
                        status: { in: ["pending", "completed"] },
                        sale_group_id: { not: saleGroupId },
                    },
                });
                if (otherActive > 0) throw new InputError("An item in this sale was sold again since.");
            }
            await tx.finance_sales.updateMany({
                where: { sale_group_id: saleGroupId, user_id: userId },
                data: {
                    status,
                    ...(status === "completed" ? { paid_out_at: new Date() } : {}),
                    ...(status === "pending" ? { paid_out_at: null } : {}),
                },
            });
            const itemIds = sales.map((sale) => sale.item_id);
            if (reopening) {
                await tx.finance_items.updateMany({
                    where: { id: { in: itemIds }, user_id: userId },
                    data: { status: "sold" },
                });
            } else {
                await restockItems(tx, userId, itemIds);
            }
        }, TX_OPTIONS);
        refresh();
        return {
            ok: true,
            message:
                status === "returned" || status === "cancelled"
                    ? "Sale reversed. The items are back in your inventory."
                    : status === "completed"
                      ? "Marked as paid out."
                      : "Marked as awaiting payout.",
        };
    } catch (error) {
        return fail(error);
    }
}

async function restockItems(tx: Prisma.TransactionClient, userId: string, itemIds: bigint[]) {
    const items = await tx.finance_items.findMany({
        where: { id: { in: itemIds }, user_id: userId },
        select: { id: true, vinted_listing_id: true },
    });
    for (const item of items) {
        await tx.finance_items.update({
            where: { id: item.id },
            data: { status: item.vinted_listing_id ? "listed" : "in_stock" },
        });
    }
}

export async function deleteSale(saleGroupId: string): Promise<FinanceActionResult> {
    try {
        const userId = await requireFinanceUser();
        if (!/^[0-9a-f-]{36}$/.test(saleGroupId)) throw new InputError("Unknown sale.");
        await db.$transaction(async (tx) => {
            const sales = await tx.finance_sales.findMany({
                where: { sale_group_id: saleGroupId, user_id: userId },
                select: { item_id: true, status: true },
            });
            if (sales.length === 0) throw new InputError("Sale not found.");
            await tx.finance_sales.deleteMany({ where: { sale_group_id: saleGroupId, user_id: userId } });
            const counted = sales
                .filter((sale) => sale.status === "pending" || sale.status === "completed")
                .map((sale) => sale.item_id);
            if (counted.length) await restockItems(tx, userId, counted);
        }, TX_OPTIONS);
        refresh();
        return { ok: true, message: "Sale deleted. The items are back in your inventory." };
    } catch (error) {
        return fail(error);
    }
}

// -------------------------------------------------------------- expenses --

export type ExpenseInput = {
    spentAt: string;
    category: string;
    amount: string;
    currency: string;
    itemId?: string | null;
    note?: string;
};

export async function saveExpense(id: string | null, input: ExpenseInput): Promise<FinanceActionResult> {
    try {
        const userId = await requireFinanceUser();
        const settings = await getFinanceSettings(userId);
        if (!isExpenseCategory(input.category)) throw new InputError("Choose a category.");
        let itemId: bigint | null = null;
        if (input.itemId) {
            itemId = parseId(input.itemId);
            const item = await db.finance_items.findFirst({
                where: { id: itemId, user_id: userId },
                select: { id: true },
            });
            if (!item) throw new InputError("Item not found.");
        }
        const data = {
            spent_at: date(input.spentAt, todayKeyFor(settings), "date"),
            category: input.category,
            amount: amount(input.amount, "the amount", true),
            currency: currency(input.currency),
            item_id: itemId,
            note: text(input.note, 500),
        };
        if (id) {
            const result = await db.finance_expenses.updateMany({
                where: { id: parseId(id, "expense"), user_id: userId },
                data,
            });
            if (result.count === 0) throw new InputError("Expense not found.");
        } else {
            await db.finance_expenses.create({ data: { user_id: userId, ...data } });
        }
        refresh();
        return { ok: true, message: id ? "Expense saved." : "Expense added." };
    } catch (error) {
        return fail(error);
    }
}

export async function deleteExpense(id: string): Promise<FinanceActionResult> {
    try {
        const userId = await requireFinanceUser();
        const result = await db.finance_expenses.deleteMany({
            where: { id: parseId(id, "expense"), user_id: userId },
        });
        if (result.count === 0) throw new InputError("Expense not found.");
        refresh();
        return { ok: true, message: "Expense deleted." };
    } catch (error) {
        return fail(error);
    }
}

// -------------------------------------------------------------- settings --

export type SettingsInput = {
    baseCurrency: string;
    timeZone: string;
    monthlyGoal: string;
    staleDays: number;
    wardrobeSyncEnabled: boolean;
    feePresets: Record<string, { percent: number; fixed: string }>;
};

export async function saveFinanceSettings(input: SettingsInput): Promise<FinanceActionResult> {
    try {
        const userId = await requireFinanceUser();
        if (!isValidTimeZone(input.timeZone)) throw new InputError("Choose a valid time zone.");
        if (!Number.isInteger(input.staleDays) || input.staleDays < 7 || input.staleDays > 730) {
            throw new InputError("Slow movers must be between 7 and 730 days.");
        }
        const presets = {} as FeePresets;
        for (const key of FINANCE_PLATFORMS) {
            const raw = input.feePresets?.[key];
            const preset = normalizeFeePreset({
                percent: Number(raw?.percent ?? 0),
                fixed: amount(raw?.fixed ?? "", "the fixed fee"),
            });
            if (!preset) throw new InputError("Fees must be between 0 and 50 %.");
            presets[key] = preset;
        }
        const data = {
            base_currency: currency(input.baseCurrency),
            time_zone: input.timeZone,
            monthly_goal: optionalAmount(input.monthlyGoal, "the monthly goal"),
            stale_days: input.staleDays,
            wardrobe_sync_enabled: Boolean(input.wardrobeSyncEnabled),
            fee_presets: presets,
        };
        await db.finance_settings.upsert({
            where: { user_id: userId },
            create: { user_id: userId, ...data },
            update: data,
        });
        refresh();
        return { ok: true, message: "Settings saved." };
    } catch (error) {
        return fail(error);
    }
}

// ----------------------------------------------------- wardrobe actions --

export async function dismissSuggestion(
    listingId: string,
    kind: WardrobeSuggestion["kind"],
): Promise<FinanceActionResult> {
    try {
        const userId = await requireFinanceUser();
        const id = vintedId(listingId);
        if (!id || !["sale", "import", "link"].includes(kind)) throw new InputError("Unknown suggestion.");
        await db.finance_sync_dismissals.upsert({
            where: { user_id_vinted_item_id_kind: { user_id: userId, vinted_item_id: id, kind } },
            create: { user_id: userId, vinted_item_id: id, kind },
            update: {},
        });
        refresh();
        return { ok: true, message: "Suggestion hidden." };
    } catch (error) {
        return fail(error);
    }
}

export async function linkListing(itemId: string, listingId: string): Promise<FinanceActionResult> {
    try {
        const userId = await requireFinanceUser();
        const id = parseId(itemId);
        const listing = vintedId(listingId);
        if (!listing) throw new InputError("Unknown listing.");
        const item = await db.finance_items.findFirst({
            where: { id, user_id: userId },
            select: { status: true },
        });
        if (!item) throw new InputError("Item not found.");
        await db.finance_items.update({
            where: { id },
            data: {
                vinted_listing_id: listing,
                ...(item.status === "in_stock" ? { status: "listed", listed_at: new Date() } : {}),
            },
        });
        refresh();
        return { ok: true, message: "Listing linked." };
    } catch (error) {
        return fail(error);
    }
}

export async function unlinkListing(itemId: string): Promise<FinanceActionResult> {
    try {
        const userId = await requireFinanceUser();
        const result = await db.finance_items.updateMany({
            where: { id: parseId(itemId), user_id: userId },
            data: { vinted_listing_id: null },
        });
        if (result.count === 0) throw new InputError("Item not found.");
        refresh();
        return { ok: true, message: "Listing unlinked." };
    } catch (error) {
        return fail(error);
    }
}

// ---------------------------------------------------------------- lookup --

/**
 * Prefills the purchase form from a pasted Vinted link. Uses only listings
 * the member's own monitors already found; no request goes to Vinted.
 */
export async function lookupListing(url: string): Promise<FinanceActionResult<PurchasePrefill>> {
    try {
        const userId = await requireFinanceUser();
        const parsed = parsePriceWatchUrl(typeof url === "string" ? url : "");
        if (!parsed.ok) throw new InputError(parsed.error);
        const { itemId, region, canonicalUrl } = parsed.value;
        const found = await db.items.findFirst({
            where: { id: itemId, monitors: { userId } },
            orderBy: { found_at: "desc" },
            select: {
                id: true,
                title: true,
                brand: true,
                size: true,
                condition: true,
                url: true,
                image_url: true,
                price: true,
                total_price: true,
            },
        });
        const regionCurrency = REGIONS.find((entry) => entry.code === region)?.currencyCode;
        if (!found) {
            return {
                ok: true,
                data: sanitizePrefill({
                    sourceUrl: canonicalUrl,
                    vintedItemId: itemId.toString(),
                    currency: regionCurrency,
                    platform: "vinted",
                }),
                message: "Link saved. This item was not in your feed, so fill in the details.",
            };
        }
        const prefill = prefillFromListing({
            id: found.id.toString(),
            title: found.title,
            brand: found.brand,
            size: found.size,
            condition: found.condition,
            url: found.url ?? canonicalUrl,
            imageUrl: found.image_url,
            price: found.price,
            totalPrice: found.total_price,
        });
        return {
            ok: true,
            data: { ...prefill, currency: prefill.currency ?? sanitizePrefill({ currency: regionCurrency }).currency },
            message: "Details filled in from your feed.",
        };
    } catch (error) {
        return fail(error);
    }
}

// ---------------------------------------------------------------- import --

export type ImportInput = {
    text: string;
    mapping: ImportMapping;
    currency: string;
    platform: string;
};

export async function importCsv(
    input: ImportInput,
): Promise<FinanceActionResult<{ imported: number; sold: number; errors: ImportError[] }>> {
    try {
        const userId = await requireFinanceUser();
        if (typeof input?.text !== "string" || new TextEncoder().encode(input.text).length > MAX_IMPORT_BYTES) {
            throw new InputError("The file is larger than 900 KB.");
        }
        const settings = await getFinanceSettings(userId);
        const todayKey = todayKeyFor(settings);
        const { rows: cells, truncated } = parseCsv(input.text);
        if (truncated) throw new InputError(`Import at most ${MAX_IMPORT_ROWS} rows at once.`);
        const mapping: ImportMapping = {};
        for (const field of IMPORT_FIELDS) {
            const column = input.mapping?.[field];
            if (Number.isInteger(column) && (column as number) >= 0 && (column as number) < 200) mapping[field] = column;
        }
        const { rows, errors } = buildImportRows(cells.slice(1), mapping, {
            currency: currency(input.currency),
            platform: platform(input.platform),
            todayKey,
        });
        if (rows.length === 0) throw new InputError(errors[0]?.message ?? "No rows to import.");

        let sold = 0;
        await db.$transaction(
            async (tx) => {
                const skus = await reserveSkus(tx, userId, rows.length);
                for (const [index, row] of rows.entries()) {
                    const acquiredAt = dayKeyToTimestamp(row.purchaseKey);
                    const purchase = await tx.finance_purchases.create({
                        data: {
                            user_id: userId,
                            purchased_at: acquiredAt,
                            platform: row.purchasePlatform,
                            item_cost: row.purchasePrice,
                            currency: row.currency,
                            notes: "Imported from CSV",
                        },
                        select: { id: true },
                    });
                    const item = await tx.finance_items.create({
                        data: {
                            user_id: userId,
                            purchase_id: purchase.id,
                            sku: skus[index],
                            title: row.title,
                            brand: row.brand,
                            size: row.size,
                            category: row.category,
                            condition: row.condition,
                            storage_location: row.storageLocation,
                            notes: row.notes,
                            tags: row.tags,
                            status: row.sale ? "sold" : "in_stock",
                            allocated_cost: row.purchasePrice,
                            currency: row.currency,
                            acquired_at: acquiredAt,
                        },
                        select: { id: true },
                    });
                    if (row.sale) {
                        sold += 1;
                        await tx.finance_sales.create({
                            data: {
                                user_id: userId,
                                sale_group_id: randomUUID(),
                                item_id: item.id,
                                platform: row.sale.platform,
                                sold_at: dayKeyToTimestamp(row.sale.key),
                                sale_price: row.sale.price,
                                platform_fee: row.sale.fee,
                                shipping_cost: row.sale.shippingCost,
                                currency: row.currency,
                                status: "completed",
                                paid_out_at: dayKeyToTimestamp(row.sale.key),
                            },
                        });
                    }
                }
            },
            { maxWait: 5_000, timeout: 60_000 },
        );
        refresh();
        return {
            ok: true,
            data: { imported: rows.length, sold, errors },
            message: `Imported ${rows.length} item${rows.length === 1 ? "" : "s"}${sold ? `, ${sold} already sold` : ""}.${errors.length ? ` ${errors.length} row${errors.length === 1 ? "" : "s"} skipped.` : ""}`,
        };
    } catch (error) {
        return fail(error);
    }
}
