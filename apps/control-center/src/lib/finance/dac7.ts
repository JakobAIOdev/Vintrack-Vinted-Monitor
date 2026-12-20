import { isCountedSale } from "./metrics.ts";

// DAC7 (EU Directive 2021/514): platforms report a seller for a calendar year
// once they reach 30 sales or 2,000 EUR of consideration on that platform.
// Vintrack only counts what the member recorded; it is a hint, not advice.
export const DAC7_SALES_THRESHOLD = 30;
export const DAC7_AMOUNT_THRESHOLD_EUR_MINOR = 200_000;

export type Dac7Sale = {
    platform: string;
    soldKey: string;
    status: string;
    currency: string;
    /** Item price the seller received; shipping is not consideration. */
    salePrice: number;
};

export type Dac7Status = {
    platform: string;
    sales: number;
    /** Consideration in EUR; null when some sales were in another currency. */
    amountEur: number | null;
    otherCurrencySales: number;
    salesRatio: number;
    amountRatio: number | null;
    reached: boolean;
};

export function dac7ForYear(sales: Dac7Sale[], year: number): Dac7Status[] {
    const prefix = `${year}-`;
    const groups = new Map<
        string,
        { sales: number; amountEur: number; otherCurrencySales: number }
    >();
    for (const sale of sales) {
        if (!sale.soldKey.startsWith(prefix) || !isCountedSale(sale.status)) {
            continue;
        }
        const group = groups.get(sale.platform) ?? {
            sales: 0,
            amountEur: 0,
            otherCurrencySales: 0,
        };
        group.sales += 1;
        if (sale.currency === "EUR") {
            group.amountEur += sale.salePrice;
        } else {
            group.otherCurrencySales += 1;
        }
        groups.set(sale.platform, group);
    }
    return [...groups.entries()]
        .map(([platform, group]) => {
            const amountEur = group.otherCurrencySales > 0 ? null : group.amountEur;
            const amountRatio =
                amountEur === null ? null : amountEur / DAC7_AMOUNT_THRESHOLD_EUR_MINOR;
            const salesRatio = group.sales / DAC7_SALES_THRESHOLD;
            return {
                platform,
                sales: group.sales,
                amountEur,
                otherCurrencySales: group.otherCurrencySales,
                salesRatio,
                amountRatio,
                reached:
                    group.sales >= DAC7_SALES_THRESHOLD ||
                    group.amountEur >= DAC7_AMOUNT_THRESHOLD_EUR_MINOR,
            };
        })
        .sort((a, b) => b.sales - a.sales);
}
