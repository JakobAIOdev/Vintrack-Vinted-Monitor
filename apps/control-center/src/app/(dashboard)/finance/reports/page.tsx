import Link from "next/link";
import { redirect } from "next/navigation";
import { Download, ShieldAlert } from "lucide-react";
import { auth } from "@/auth";
import { ImportCard } from "@/components/finance/import-card";
import { Button } from "@/components/ui/button";
import {
    EXPENSE_CATEGORY_LABELS,
    PLATFORM_LABELS,
    type ExpenseCategory,
    type FinancePlatform,
} from "@/lib/finance/constants";
import { DAC7_AMOUNT_THRESHOLD_EUR_MINOR, DAC7_SALES_THRESHOLD, dac7ForYear } from "@/lib/finance/dac7";
import { getFinanceSettings, todayKeyFor } from "@/lib/finance/finance.server";
import { summarize } from "@/lib/finance/metrics";
import { formatMoney, formatPercent } from "@/lib/finance/money";
import type { ResolvedPeriod } from "@/lib/finance/periods";
import {
    currenciesOf,
    loadExpenses,
    loadItems,
    loadSales,
    toMetricExpenses,
    toMetricItems,
    toMetricSales,
} from "@/lib/finance/queries.server";
import { cn } from "@/lib/utils";

export const dynamic = "force-dynamic";

const MONTHS = ["Jan", "Feb", "Mar", "Apr", "May", "Jun", "Jul", "Aug", "Sep", "Oct", "Nov", "Dec"];

export default async function ReportsPage({
    searchParams,
}: {
    searchParams: Promise<{ year?: string; currency?: string }>;
}) {
    const session = await auth();
    if (!session?.user?.id) redirect("/login");
    const userId = session.user.id;
    const params = await searchParams;
    const settings = await getFinanceSettings(userId);
    const todayKey = todayKeyFor(settings);
    const [items, sales, expenses] = await Promise.all([
        loadItems(userId, settings.timeZone),
        loadSales(userId, settings.timeZone),
        loadExpenses(userId, settings.timeZone),
    ]);

    const currentYear = Number(todayKey.slice(0, 4));
    const years = [
        ...new Set([
            currentYear,
            ...sales.map((sale) => Number(sale.soldKey.slice(0, 4))),
            ...items.map((item) => Number(item.acquiredKey.slice(0, 4))),
            ...expenses.map((expense) => Number(expense.spentKey.slice(0, 4))),
        ]),
    ].sort((a, b) => b - a);
    const year = params.year && years.includes(Number(params.year)) ? Number(params.year) : currentYear;
    const currencies = currenciesOf(settings.baseCurrency, items, expenses);
    const currency = params.currency && currencies.includes(params.currency) ? params.currency : settings.baseCurrency;

    const input = {
        todayKey,
        sales: toMetricSales(sales, currency),
        expenses: toMetricExpenses(expenses, currency),
        items: toMetricItems(items, currency),
        staleDays: settings.staleDays,
    };
    const yearPeriod: ResolvedPeriod = { preset: "custom", fromKey: `${year}-01-01`, toKey: `${year}-12-31`, bucket: "month" };
    const yearSummary = summarize({ ...input, period: yearPeriod });
    const months = MONTHS.map((label, index) => {
        const month = String(index + 1).padStart(2, "0");
        const lastDay = new Date(Date.UTC(year, index + 1, 0)).getUTCDate();
        const summary = summarize({
            ...input,
            period: { preset: "custom", fromKey: `${year}-${month}-01`, toKey: `${year}-${month}-${lastDay}`, bucket: "day" },
        });
        return { label, summary };
    });
    const expenseByCategory = new Map<string, number>();
    for (const expense of input.expenses) {
        if (!expense.spentKey.startsWith(`${year}-`)) continue;
        expenseByCategory.set(expense.category, (expenseByCategory.get(expense.category) ?? 0) + expense.amount);
    }
    const dac7 = dac7ForYear(
        sales.flatMap((sale) => sale.lines.map((line) => ({
            platform: sale.platform,
            soldKey: sale.soldKey,
            status: sale.status,
            currency: sale.currency,
            salePrice: line.salePrice,
        }))),
        year,
    );
    const money = (value: number, signed = false) => formatMoney(value, currency, { signed });
    const href = (patch: Record<string, string>) => `/finance/reports?${new URLSearchParams({ year: String(year), currency, ...patch })}`;

    return (
        <div className="space-y-5">
            <div className="flex flex-wrap items-center gap-2">
                <div role="group" aria-label="Year" className="border-border/70 bg-card flex flex-wrap gap-0.5 rounded-md border p-0.5">
                    {years.map((entry) => (
                        <Link
                            key={entry}
                            href={href({ year: String(entry) })}
                            aria-current={entry === year ? "true" : undefined}
                            className={cn(
                                "min-h-8 rounded px-3 py-1 text-[13px] font-medium tabular-nums",
                                entry === year ? "bg-primary text-primary-foreground" : "text-muted-foreground hover:bg-accent hover:text-foreground",
                            )}
                        >
                            {entry}
                        </Link>
                    ))}
                </div>
                {currencies.length > 1
                    ? currencies.map((entry) => (
                          <Link
                              key={entry}
                              href={href({ currency: entry })}
                              className={cn("rounded-md border px-2.5 py-1 text-xs font-medium", entry === currency ? "border-primary text-foreground" : "text-muted-foreground")}
                          >
                              {entry}
                          </Link>
                      ))
                    : null}
            </div>

            <section className="bg-card surface overflow-x-auto rounded-xl border" aria-labelledby="monthly">
                <h2 id="monthly" className="border-b px-4 py-3 font-semibold">{year} month by month</h2>
                <table className="w-full min-w-[720px] text-sm tabular-nums">
                    <thead className="text-muted-foreground text-right text-xs">
                        <tr className="border-b">
                            <th className="px-4 py-2 text-left font-medium">Month</th>
                            <th className="px-3 py-2 font-medium">Sold</th>
                            <th className="px-3 py-2 font-medium">Revenue</th>
                            <th className="px-3 py-2 font-medium">Cost of goods</th>
                            <th className="px-3 py-2 font-medium">Fees & shipping</th>
                            <th className="px-3 py-2 font-medium">Expenses</th>
                            <th className="px-4 py-2 font-medium">Net profit</th>
                        </tr>
                    </thead>
                    <tbody className="divide-y text-right">
                        {months.map(({ label, summary }) => (
                            <tr key={label} className={summary.itemsSold === 0 && summary.expenses === 0 ? "text-muted-foreground" : undefined}>
                                <td className="px-4 py-2 text-left">{label}</td>
                                <td className="px-3 py-2">{summary.itemsSold}</td>
                                <td className="px-3 py-2">{money(summary.revenue)}</td>
                                <td className="px-3 py-2">{money(summary.costOfGoods)}</td>
                                <td className="px-3 py-2">{money(summary.saleCosts)}</td>
                                <td className="px-3 py-2">{money(summary.expenses)}</td>
                                <td className={cn("px-4 py-2 font-medium", summary.netProfit < 0 && "text-rose-600 dark:text-rose-400")}>{money(summary.netProfit, true)}</td>
                            </tr>
                        ))}
                    </tbody>
                    <tfoot className="border-t-2 text-right font-semibold">
                        <tr>
                            <td className="px-4 py-2.5 text-left">Total</td>
                            <td className="px-3 py-2.5">{yearSummary.itemsSold}</td>
                            <td className="px-3 py-2.5">{money(yearSummary.revenue)}</td>
                            <td className="px-3 py-2.5">{money(yearSummary.costOfGoods)}</td>
                            <td className="px-3 py-2.5">{money(yearSummary.saleCosts)}</td>
                            <td className="px-3 py-2.5">{money(yearSummary.expenses)}</td>
                            <td className={cn("px-4 py-2.5", yearSummary.netProfit < 0 ? "text-rose-600 dark:text-rose-400" : "text-emerald-700 dark:text-emerald-400")}>
                                {money(yearSummary.netProfit, true)}
                            </td>
                        </tr>
                    </tfoot>
                </table>
                <p className="text-muted-foreground border-t px-4 py-2.5 text-xs">
                    Margin {formatPercent(yearSummary.margin)} · return on cost {formatPercent(yearSummary.roi)} · in {currency}, returned and cancelled sales excluded.
                </p>
            </section>

            <div className="grid gap-5 lg:grid-cols-2">
                <section className="bg-card surface rounded-xl border">
                    <h2 className="border-b px-4 py-3 font-semibold">By platform</h2>
                    {yearSummary.platforms.length === 0 ? (
                        <p className="text-muted-foreground px-4 py-6 text-sm">No sales in {year}.</p>
                    ) : (
                        <table className="w-full text-sm tabular-nums">
                            <tbody className="divide-y">
                                {yearSummary.platforms.map((row) => (
                                    <tr key={row.key}>
                                        <td className="px-4 py-2">{PLATFORM_LABELS[row.key as FinancePlatform] ?? row.key}</td>
                                        <td className="text-muted-foreground px-3 py-2 text-right">{row.count} sold</td>
                                        <td className="px-3 py-2 text-right">{money(row.revenue)}</td>
                                        <td className="px-4 py-2 text-right font-medium">{money(row.profit, true)}</td>
                                    </tr>
                                ))}
                            </tbody>
                        </table>
                    )}
                </section>
                <section className="bg-card surface rounded-xl border">
                    <h2 className="border-b px-4 py-3 font-semibold">Expenses by category</h2>
                    {expenseByCategory.size === 0 ? (
                        <p className="text-muted-foreground px-4 py-6 text-sm">No expenses in {year}.</p>
                    ) : (
                        <table className="w-full text-sm tabular-nums">
                            <tbody className="divide-y">
                                {[...expenseByCategory.entries()].sort((a, b) => b[1] - a[1]).map(([key, amount]) => (
                                    <tr key={key}>
                                        <td className="px-4 py-2">{EXPENSE_CATEGORY_LABELS[key as ExpenseCategory] ?? key}</td>
                                        <td className="px-4 py-2 text-right font-medium">{money(amount)}</td>
                                    </tr>
                                ))}
                            </tbody>
                        </table>
                    )}
                </section>
            </div>

            <section className="bg-card surface rounded-xl border" aria-labelledby="dac7">
                <div className="flex items-start gap-3 border-b px-4 py-3">
                    <ShieldAlert className="mt-0.5 size-4 text-amber-500" aria-hidden="true" />
                    <div>
                        <h2 id="dac7" className="font-semibold">Platform reporting (DAC7) in {year}</h2>
                        <p className="text-muted-foreground text-xs">
                            EU platforms report sellers to the tax office from {DAC7_SALES_THRESHOLD} sales or {formatMoney(DAC7_AMOUNT_THRESHOLD_EUR_MINOR, "EUR")} per platform and year. Counted from what you recorded here. A hint, not tax advice.
                        </p>
                    </div>
                </div>
                {dac7.length === 0 ? (
                    <p className="text-muted-foreground px-4 py-6 text-sm">No sales recorded in {year}.</p>
                ) : (
                    <ul className="divide-y">
                        {dac7.map((row) => {
                            const ratio = Math.min(1, Math.max(row.salesRatio, row.amountRatio ?? 0));
                            return (
                                <li key={row.platform} className="grid gap-2 px-4 py-3">
                                    <div className="flex flex-wrap items-baseline justify-between gap-2 text-sm">
                                        <span className="font-medium">{PLATFORM_LABELS[row.platform as FinancePlatform] ?? row.platform}</span>
                                        <span className="text-muted-foreground text-xs tabular-nums">
                                            {row.sales}/{DAC7_SALES_THRESHOLD} sales
                                            {row.amountEur !== null
                                                ? ` · ${formatMoney(row.amountEur, "EUR")} of ${formatMoney(DAC7_AMOUNT_THRESHOLD_EUR_MINOR, "EUR")}`
                                                : " · amount not counted (other currency)"}
                                        </span>
                                    </div>
                                    <div className="bg-muted h-2 overflow-hidden rounded-full">
                                        <div className={cn("h-full rounded-full", row.reached ? "bg-amber-500" : "bg-primary")} style={{ width: `${ratio * 100}%` }} />
                                    </div>
                                    {row.reached ? (
                                        <p className="text-xs text-amber-800 dark:text-amber-400">
                                            Threshold reached: expect {PLATFORM_LABELS[row.platform as FinancePlatform] ?? "this platform"} to ask for your tax details and report your {year} sales.
                                        </p>
                                    ) : null}
                                </li>
                            );
                        })}
                    </ul>
                )}
            </section>

            <section className="bg-card surface rounded-xl border p-4" aria-labelledby="export">
                <h2 id="export" className="font-semibold">Export</h2>
                <p className="text-muted-foreground mt-1 text-sm">CSV files for Excel, Google Sheets or your accountant. Filtered to {year}.</p>
                <div className="mt-3 flex flex-wrap gap-2">
                    {(["sales", "items", "purchases", "expenses"] as const).map((type) => (
                        <Button key={type} variant="outline" size="sm" asChild>
                            <a href={`/api/finance/export?type=${type}&year=${year}`} download>
                                <Download /> {type[0].toUpperCase() + type.slice(1)}
                            </a>
                        </Button>
                    ))}
                    <Button variant="ghost" size="sm" asChild>
                        <a href="/api/finance/export?type=items" download>All items, every year</a>
                    </Button>
                </div>
            </section>

            <ImportCard baseCurrency={settings.baseCurrency} todayKey={todayKey} />
        </div>
    );
}
