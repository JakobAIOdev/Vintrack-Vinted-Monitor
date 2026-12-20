import "server-only";

import { db } from "@/lib/db";
import { readWardrobeSnapshot } from "@/lib/finance/finance.server";
import {
    isCountedSale,
    saleGrossProfit,
    type MetricExpense,
    type MetricItem,
    type MetricSale,
} from "@/lib/finance/metrics";
import { dayKey } from "@/lib/finance/periods";

// Every query here filters by the member's own user id.

export type ItemView = {
    id: string;
    sku: string;
    title: string;
    brand: string | null;
    size: string | null;
    category: string | null;
    condition: string | null;
    photoUrl: string | null;
    storageLocation: string | null;
    tags: string[];
    notes: string | null;
    status: string;
    cost: number;
    currency: string;
    estimatedValue: number | null;
    vintedListingId: string | null;
    acquiredKey: string;
    listedKey: string | null;
    purchaseId: string | null;
    purchasePlatform: string | null;
    sourceUrl: string | null;
    itemExpenses: number;
    sale: null | {
        groupId: string;
        soldKey: string;
        platform: string;
        status: string;
        revenue: number;
        profit: number;
    };
};

export type SaleLineView = {
    id: string;
    itemId: string;
    sku: string;
    title: string;
    brand: string | null;
    photoUrl: string | null;
    acquiredKey: string;
    salePrice: number;
    shippingCharged: number;
    platformFee: number;
    shippingCost: number;
    otherCost: number;
    itemCost: number;
    itemExpenses: number;
};

export type SaleView = {
    groupId: string;
    soldKey: string;
    platform: string;
    status: string;
    buyer: string | null;
    currency: string;
    paidOutKey: string | null;
    vintedListingId: string | null;
    lines: SaleLineView[];
    revenue: number;
    costs: number;
    profit: number;
};

export type PurchaseView = {
    id: string;
    purchasedKey: string;
    platform: string;
    seller: string | null;
    sourceUrl: string | null;
    itemCost: number;
    buyerFee: number;
    shippingCost: number;
    otherCost: number;
    total: number;
    currency: string;
    notes: string | null;
    items: Array<{
        id: string;
        sku: string;
        title: string;
        status: string;
        photoUrl: string | null;
        cost: number;
    }>;
};

export type ExpenseView = {
    id: string;
    spentKey: string;
    category: string;
    amount: number;
    currency: string;
    itemId: string | null;
    itemTitle: string | null;
    note: string | null;
};

// A generous bound that keeps one member from loading an unbounded ledger.
const MAX_ROWS = 20_000;

export async function loadItems(userId: string, timeZone: string): Promise<ItemView[]> {
    const rows = await db.finance_items.findMany({
        where: { user_id: userId },
        orderBy: [{ acquired_at: "desc" }, { id: "desc" }],
        take: MAX_ROWS,
        include: {
            purchase: { select: { platform: true, source_url: true } },
            sales: {
                orderBy: { created_at: "desc" },
                select: {
                    sale_group_id: true,
                    sold_at: true,
                    platform: true,
                    status: true,
                    sale_price: true,
                    shipping_charged: true,
                    platform_fee: true,
                    shipping_cost: true,
                    other_cost: true,
                },
            },
            expenses: { select: { amount: true } },
        },
    });
    return rows.map((row) => {
        const sale = row.sales.find((entry) => isCountedSale(entry.status));
        const itemExpenses = row.expenses.reduce((sum, expense) => sum + expense.amount, 0);
        return {
            id: row.id.toString(),
            sku: row.sku,
            title: row.title,
            brand: row.brand,
            size: row.size,
            category: row.category,
            condition: row.condition,
            photoUrl: row.photo_url,
            storageLocation: row.storage_location,
            tags: row.tags,
            notes: row.notes,
            status: row.status,
            cost: row.allocated_cost,
            currency: row.currency,
            estimatedValue: row.estimated_value,
            vintedListingId: row.vinted_listing_id?.toString() ?? null,
            acquiredKey: dayKey(row.acquired_at, timeZone),
            listedKey: row.listed_at ? dayKey(row.listed_at, timeZone) : null,
            purchaseId: row.purchase_id?.toString() ?? null,
            purchasePlatform: row.purchase?.platform ?? null,
            sourceUrl: row.purchase?.source_url ?? null,
            itemExpenses,
            sale: sale
                ? {
                      groupId: sale.sale_group_id,
                      soldKey: dayKey(sale.sold_at, timeZone),
                      platform: sale.platform,
                      status: sale.status,
                      revenue: sale.sale_price + sale.shipping_charged,
                      profit:
                          saleGrossProfit({
                              salePrice: sale.sale_price,
                              shippingCharged: sale.shipping_charged,
                              platformFee: sale.platform_fee,
                              shippingCost: sale.shipping_cost,
                              otherCost: sale.other_cost,
                              itemCost: row.allocated_cost,
                          }) - itemExpenses,
                  }
                : null,
        };
    });
}

export async function loadSales(userId: string, timeZone: string): Promise<SaleView[]> {
    const rows = await db.finance_sales.findMany({
        where: { user_id: userId },
        orderBy: [{ sold_at: "desc" }, { id: "asc" }],
        take: MAX_ROWS,
        include: {
            item: {
                select: {
                    id: true,
                    sku: true,
                    title: true,
                    brand: true,
                    photo_url: true,
                    allocated_cost: true,
                    acquired_at: true,
                    expenses: { select: { amount: true } },
                },
            },
        },
    });
    const groups = new Map<string, SaleView>();
    for (const row of rows) {
        let group = groups.get(row.sale_group_id);
        if (!group) {
            group = {
                groupId: row.sale_group_id,
                soldKey: dayKey(row.sold_at, timeZone),
                platform: row.platform,
                status: row.status,
                buyer: row.buyer,
                currency: row.currency,
                paidOutKey: row.paid_out_at ? dayKey(row.paid_out_at, timeZone) : null,
                vintedListingId: row.vinted_listing_id?.toString() ?? null,
                lines: [],
                revenue: 0,
                costs: 0,
                profit: 0,
            };
            groups.set(row.sale_group_id, group);
        }
        const line: SaleLineView = {
            id: row.id.toString(),
            itemId: row.item.id.toString(),
            sku: row.item.sku,
            title: row.item.title,
            brand: row.item.brand,
            photoUrl: row.item.photo_url,
            acquiredKey: dayKey(row.item.acquired_at, timeZone),
            salePrice: row.sale_price,
            shippingCharged: row.shipping_charged,
            platformFee: row.platform_fee,
            shippingCost: row.shipping_cost,
            otherCost: row.other_cost,
            itemCost: row.item.allocated_cost,
            itemExpenses: row.item.expenses.reduce((sum, expense) => sum + expense.amount, 0),
        };
        group.lines.push(line);
        group.revenue += line.salePrice + line.shippingCharged;
        group.costs += line.platformFee + line.shippingCost + line.otherCost;
        group.profit += saleGrossProfit(line);
    }
    return [...groups.values()];
}

export async function loadPurchases(userId: string, timeZone: string): Promise<PurchaseView[]> {
    const rows = await db.finance_purchases.findMany({
        where: { user_id: userId },
        orderBy: [{ purchased_at: "desc" }, { id: "desc" }],
        take: MAX_ROWS,
        include: {
            items: {
                orderBy: { id: "asc" },
                select: { id: true, sku: true, title: true, status: true, photo_url: true, allocated_cost: true },
            },
        },
    });
    return rows.map((row) => ({
        id: row.id.toString(),
        purchasedKey: dayKey(row.purchased_at, timeZone),
        platform: row.platform,
        seller: row.seller,
        sourceUrl: row.source_url,
        itemCost: row.item_cost,
        buyerFee: row.buyer_fee,
        shippingCost: row.shipping_cost,
        otherCost: row.other_cost,
        total: row.item_cost + row.buyer_fee + row.shipping_cost + row.other_cost,
        currency: row.currency,
        notes: row.notes,
        items: row.items.map((item) => ({
            id: item.id.toString(),
            sku: item.sku,
            title: item.title,
            status: item.status,
            photoUrl: item.photo_url,
            cost: item.allocated_cost,
        })),
    }));
}

export async function loadExpenses(userId: string, timeZone: string): Promise<ExpenseView[]> {
    const rows = await db.finance_expenses.findMany({
        where: { user_id: userId },
        orderBy: [{ spent_at: "desc" }, { id: "desc" }],
        take: MAX_ROWS,
        include: { item: { select: { title: true } } },
    });
    return rows.map((row) => ({
        id: row.id.toString(),
        spentKey: dayKey(row.spent_at, timeZone),
        category: row.category,
        amount: row.amount,
        currency: row.currency,
        itemId: row.item_id?.toString() ?? null,
        itemTitle: row.item?.title ?? null,
        note: row.note,
    }));
}

export async function loadDismissals(userId: string) {
    const rows = await db.finance_sync_dismissals.findMany({
        where: { user_id: userId },
        select: { vinted_item_id: true, kind: true },
    });
    return new Set(rows.map((row) => `${row.vinted_item_id.toString()}:${row.kind}`));
}

/** Currencies the member has data in, the base currency first. */
export function currenciesOf(base: string, ...lists: Array<Array<{ currency: string }>>) {
    const found = new Set<string>();
    for (const list of lists) for (const row of list) found.add(row.currency);
    found.delete(base);
    return [base, ...[...found].sort()];
}

// ------------------------------------------------- metric input shaping --

export function toMetricSales(sales: SaleView[], currency: string): MetricSale[] {
    return sales
        .filter((sale) => sale.currency === currency)
        .flatMap((sale) =>
            sale.lines.map((line) => ({
                id: line.id,
                itemId: line.itemId,
                title: line.title,
                brand: line.brand,
                platform: sale.platform,
                photoUrl: line.photoUrl,
                status: sale.status,
                soldKey: sale.soldKey,
                acquiredKey: line.acquiredKey,
                salePrice: line.salePrice,
                shippingCharged: line.shippingCharged,
                platformFee: line.platformFee,
                shippingCost: line.shippingCost,
                otherCost: line.otherCost,
                itemCost: line.itemCost,
                itemExpenses: line.itemExpenses,
            })),
        );
}

export function toMetricItems(items: ItemView[], currency: string): MetricItem[] {
    return items
        .filter((item) => item.currency === currency)
        .map((item) => ({
            id: item.id,
            sku: item.sku,
            title: item.title,
            brand: item.brand,
            photoUrl: item.photoUrl,
            status: item.status,
            allocatedCost: item.cost,
            estimatedValue: item.estimatedValue,
            acquiredKey: item.acquiredKey,
        }));
}

export function toMetricExpenses(expenses: ExpenseView[], currency: string): MetricExpense[] {
    return expenses
        .filter((expense) => expense.currency === currency)
        .map((expense) => ({
            spentKey: expense.spentKey,
            amount: expense.amount,
            category: expense.category,
        }));
}

export async function loadWardrobeSnapshot(userId: string) {
    const row = await db.finance_settings.findUnique({
        where: { user_id: userId },
        select: { wardrobe_snapshot: true },
    });
    return readWardrobeSnapshot(row?.wardrobe_snapshot);
}
