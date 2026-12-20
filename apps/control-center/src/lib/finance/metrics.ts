import {
    COUNTED_SALE_STATUSES,
    UNSOLD_STATUSES,
    type ItemStatus,
    type SaleStatus,
} from "./constants.ts";
import {
    bucketKey,
    bucketKeys,
    daysBetween,
    inPeriod,
    type ResolvedPeriod,
} from "./periods.ts";

// Every input here is already limited to one currency; amounts are minor units.

export type MetricSale = {
    id: string;
    itemId: string;
    title: string;
    brand: string | null;
    platform: string;
    photoUrl: string | null;
    status: SaleStatus | string;
    soldKey: string;
    acquiredKey: string;
    salePrice: number;
    shippingCharged: number;
    platformFee: number;
    shippingCost: number;
    otherCost: number;
    itemCost: number;
    /** Expenses booked against this item, e.g. cleaning or repairs. */
    itemExpenses: number;
};

export type MetricExpense = {
    spentKey: string;
    amount: number;
    category: string;
};

export type MetricItem = {
    id: string;
    sku: string;
    title: string;
    brand: string | null;
    photoUrl: string | null;
    status: ItemStatus | string;
    allocatedCost: number;
    estimatedValue: number | null;
    acquiredKey: string;
};

export function isCountedSale(status: string) {
    return COUNTED_SALE_STATUSES.includes(status as SaleStatus);
}

export function isUnsoldItem(status: string) {
    return UNSOLD_STATUSES.includes(status as ItemStatus);
}

export function saleRevenue(sale: Pick<MetricSale, "salePrice" | "shippingCharged">) {
    return sale.salePrice + sale.shippingCharged;
}

/** Profit of a sale before general expenses. */
export function saleGrossProfit(
    sale: Pick<
        MetricSale,
        | "salePrice"
        | "shippingCharged"
        | "platformFee"
        | "shippingCost"
        | "otherCost"
        | "itemCost"
    >,
) {
    return (
        saleRevenue(sale) -
        sale.platformFee -
        sale.shippingCost -
        sale.otherCost -
        sale.itemCost
    );
}

/** What one flip earned, including expenses booked against the item. */
export function flipProfit(sale: MetricSale) {
    return saleGrossProfit(sale) - sale.itemExpenses;
}

export type Breakdown = {
    key: string;
    revenue: number;
    profit: number;
    count: number;
};

export type Flip = {
    saleId: string;
    itemId: string;
    title: string;
    brand: string | null;
    photoUrl: string | null;
    platform: string;
    soldKey: string;
    profit: number;
    roi: number | null;
    daysToSell: number;
};

export type StaleItem = MetricItem & { ageDays: number };

export type FinanceSummary = {
    revenue: number;
    costOfGoods: number;
    saleCosts: number;
    grossProfit: number;
    expenses: number;
    netProfit: number;
    margin: number | null;
    roi: number | null;
    itemsSold: number;
    averageSalePrice: number | null;
    averageProfit: number | null;
    averageDaysToSell: number | null;
    sellThrough: number | null;
    inventoryCount: number;
    inventoryCost: number;
    inventoryEstimatedValue: number;
    series: Array<{ key: string; revenue: number; profit: number }>;
    brands: Breakdown[];
    platforms: Breakdown[];
    bestFlips: Flip[];
    worstFlips: Flip[];
    staleItems: StaleItem[];
    staleCount: number;
};

function breakdown(
    sales: MetricSale[],
    keyOf: (sale: MetricSale) => string,
): Breakdown[] {
    const groups = new Map<string, Breakdown>();
    for (const sale of sales) {
        const key = keyOf(sale);
        const group = groups.get(key) ?? { key, revenue: 0, profit: 0, count: 0 };
        group.revenue += saleRevenue(sale);
        group.profit += saleGrossProfit(sale);
        group.count += 1;
        groups.set(key, group);
    }
    return [...groups.values()].sort(
        (a, b) => b.profit - a.profit || b.count - a.count || a.key.localeCompare(b.key),
    );
}

function toFlip(sale: MetricSale): Flip {
    const profit = flipProfit(sale);
    const invested = sale.itemCost + sale.itemExpenses;
    return {
        saleId: sale.id,
        itemId: sale.itemId,
        title: sale.title,
        brand: sale.brand,
        photoUrl: sale.photoUrl,
        platform: sale.platform,
        soldKey: sale.soldKey,
        profit,
        roi: invested > 0 ? profit / invested : null,
        daysToSell: Math.max(0, daysBetween(sale.acquiredKey, sale.soldKey)),
    };
}

export function summarize(input: {
    period: ResolvedPeriod;
    todayKey: string;
    sales: MetricSale[];
    expenses: MetricExpense[];
    items: MetricItem[];
    staleDays: number;
}): FinanceSummary {
    const { period } = input;
    const sales = input.sales.filter(
        (sale) => isCountedSale(sale.status) && inPeriod(sale.soldKey, period),
    );
    const expenses = input.expenses.filter((expense) =>
        inPeriod(expense.spentKey, period),
    );

    let revenue = 0;
    let costOfGoods = 0;
    let saleCosts = 0;
    let daysTotal = 0;
    for (const sale of sales) {
        revenue += saleRevenue(sale);
        costOfGoods += sale.itemCost;
        saleCosts += sale.platformFee + sale.shippingCost + sale.otherCost;
        daysTotal += Math.max(0, daysBetween(sale.acquiredKey, sale.soldKey));
    }
    const grossProfit = revenue - costOfGoods - saleCosts;
    const expenseTotal = expenses.reduce((sum, expense) => sum + expense.amount, 0);
    const netProfit = grossProfit - expenseTotal;

    const unsold = input.items.filter((item) => isUnsoldItem(item.status));
    const inventoryCost = unsold.reduce((sum, item) => sum + item.allocatedCost, 0);
    const inventoryEstimatedValue = unsold.reduce(
        (sum, item) => sum + (item.estimatedValue ?? 0),
        0,
    );

    const seriesMap = new Map(
        bucketKeys(period).map((key) => [key, { key, revenue: 0, profit: 0 }]),
    );
    for (const sale of sales) {
        const bucket = seriesMap.get(bucketKey(sale.soldKey, period.bucket));
        if (!bucket) continue;
        bucket.revenue += saleRevenue(sale);
        bucket.profit += saleGrossProfit(sale);
    }
    for (const expense of expenses) {
        const bucket = seriesMap.get(bucketKey(expense.spentKey, period.bucket));
        if (bucket) bucket.profit -= expense.amount;
    }

    const flips = sales.map(toFlip).sort((a, b) => b.profit - a.profit);
    const stale = unsold
        .map((item) => ({
            ...item,
            ageDays: Math.max(0, daysBetween(item.acquiredKey, input.todayKey)),
        }))
        .filter((item) => item.ageDays >= input.staleDays)
        .sort((a, b) => b.ageDays - a.ageDays || b.allocatedCost - a.allocatedCost);

    const count = sales.length;
    return {
        revenue,
        costOfGoods,
        saleCosts,
        grossProfit,
        expenses: expenseTotal,
        netProfit,
        margin: revenue > 0 ? netProfit / revenue : null,
        roi: costOfGoods > 0 ? grossProfit / costOfGoods : null,
        itemsSold: count,
        averageSalePrice: count ? Math.round(revenue / count) : null,
        averageProfit: count ? Math.round(grossProfit / count) : null,
        averageDaysToSell: count ? daysTotal / count : null,
        sellThrough: count + unsold.length > 0 ? count / (count + unsold.length) : null,
        inventoryCount: unsold.length,
        inventoryCost,
        inventoryEstimatedValue,
        series: [...seriesMap.values()],
        brands: breakdown(sales, (sale) => sale.brand?.trim() || "No brand"),
        platforms: breakdown(sales, (sale) => sale.platform),
        bestFlips: flips.slice(0, 5),
        worstFlips: flips
            .filter((flip, index) => index >= 5 || flip.profit < 0)
            .slice(-3)
            .reverse(),
        staleItems: stale.slice(0, 8),
        staleCount: stale.length,
    };
}

/** Relative change from `previous` to `current`, or null when undefined. */
export function trend(current: number, previous: number) {
    if (previous === 0) return current === 0 ? 0 : null;
    return (current - previous) / Math.abs(previous);
}
