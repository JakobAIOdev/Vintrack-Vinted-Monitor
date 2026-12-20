import Link from "next/link";
import { redirect } from "next/navigation";
import { ArrowDownRight, ArrowUpRight, Hourglass, Target } from "lucide-react";
import { auth } from "@/auth";
import { ItemThumb } from "@/components/finance/fields";
import {
    FinanceEmptyState,
    PeriodPicker,
    SellButton,
    WardrobeAutoSync,
    WardrobeInbox,
    type InboxItemView,
} from "@/components/finance/overview-widgets";
import { ProfitChart } from "@/components/finance/profit-chart";
import { getFeatureAccessForUser } from "@/lib/features.server";
import { PLATFORM_LABELS, type FinancePlatform } from "@/lib/finance/constants";
import { getFinanceSettings, isWardrobeStale, todayKeyFor } from "@/lib/finance/finance.server";
import { summarize, trend, type FinanceSummary } from "@/lib/finance/metrics";
import { formatMoney, formatPercent } from "@/lib/finance/money";
import { isPeriodPreset, previousPeriod, resolvePeriod } from "@/lib/finance/periods";
import {
    currenciesOf,
    loadDismissals,
    loadExpenses,
    loadItems,
    loadSales,
    loadWardrobeSnapshot,
    toMetricExpenses,
    toMetricItems,
    toMetricSales,
} from "@/lib/finance/queries.server";
import { matchWardrobe } from "@/lib/finance/wardrobe";
import { cn } from "@/lib/utils";

export const dynamic = "force-dynamic";

export default async function FinanceOverviewPage({
    searchParams,
}: {
    searchParams: Promise<Record<string, string | undefined>>;
}) {
    const session = await auth();
    if (!session?.user?.id) redirect("/login");
    const userId = session.user.id;
    const params = await searchParams;
    const settings = await getFinanceSettings(userId);
    const todayKey = todayKeyFor(settings);

    const [items, sales, expenses, listingsAccess] = await Promise.all([
        loadItems(userId, settings.timeZone),
        loadSales(userId, settings.timeZone),
        loadExpenses(userId, settings.timeZone),
        getFeatureAccessForUser("your_listings", userId),
    ]);
    const wardrobeAvailable = listingsAccess.allowed;
    const hasData = items.length > 0 || expenses.length > 0;

    const currencies = currenciesOf(settings.baseCurrency, items, expenses);
    const currency = params.currency && currencies.includes(params.currency) ? params.currency : settings.baseCurrency;
    const metricSales = toMetricSales(sales, currency);
    const metricItems = toMetricItems(items, currency);
    const metricExpenses = toMetricExpenses(expenses, currency);
    const earliestKey = [...metricItems.map((item) => item.acquiredKey), ...metricExpenses.map((expense) => expense.spentKey)].sort()[0] ?? null;

    const preset = isPeriodPreset(params.period) ? params.period : "30d";
    const period = resolvePeriod(preset, todayKey, { earliestKey, from: params.from, to: params.to });
    const input = { todayKey, sales: metricSales, expenses: metricExpenses, items: metricItems, staleDays: settings.staleDays };
    const summary = summarize({ ...input, period });
    const previous = preset === "all" ? null : summarize({ ...input, period: previousPeriod(period) });
    const thisMonth = summarize({ ...input, period: resolvePeriod("month", todayKey) });

    let inbox: React.ReactNode = null;
    if (wardrobeAvailable) {
        const [snapshot, dismissed] = await Promise.all([loadWardrobeSnapshot(userId), loadDismissals(userId)]);
        const suggestions = matchWardrobe({
            listings: snapshot.listings,
            items: items.map((item) => ({
                id: item.id,
                title: item.title,
                status: item.status,
                vintedListingId: item.vintedListingId,
                hasCountedSale: item.sale !== null,
            })),
            dismissed,
        });
        const inboxItems: Record<string, InboxItemView> = {};
        for (const suggestion of suggestions) {
            if (!("itemId" in suggestion)) continue;
            const item = items.find((entry) => entry.id === suggestion.itemId);
            if (item) {
                inboxItems[item.id] = {
                    id: item.id,
                    sku: item.sku,
                    title: item.title,
                    photoUrl: item.photoUrl,
                    cost: item.cost,
                    currency: item.currency,
                    itemExpenses: item.itemExpenses,
                };
            }
        }
        inbox = (
            <>
                {settings.wardrobeSyncEnabled ? <WardrobeAutoSync stale={isWardrobeStale(settings.lastWardrobeSyncAt)} /> : null}
                <WardrobeInbox
                    suggestions={suggestions}
                    items={inboxItems}
                    fetchedAt={snapshot.fetchedAt}
                    syncEnabled={settings.wardrobeSyncEnabled}
                />
            </>
        );
    }

    if (!hasData) {
        return (
            <div className="space-y-5">
                <FinanceEmptyState wardrobeAvailable={wardrobeAvailable} />
                {inbox}
            </div>
        );
    }

    const money = (value: number, signed = false) => formatMoney(value, currency, { signed });
    const itemById = new Map(items.map((item) => [item.id, item]));

    return (
        <div className="space-y-5">
            <PeriodPicker preset={preset} from={period.fromKey} to={period.toKey} currency={currency} currencies={currencies} />
            {currencies.length > 1 ? (
                <p className="text-muted-foreground -mt-2 text-xs">
                    Figures are in {currency} only. Vintrack never converts between currencies.
                </p>
            ) : null}

            <div className="grid grid-cols-2 gap-3 lg:grid-cols-4">
                <Kpi
                    label="Net profit"
                    value={money(summary.netProfit, true)}
                    tone={summary.netProfit < 0 ? "bad" : summary.netProfit > 0 ? "good" : undefined}
                    change={previous ? trend(summary.netProfit, previous.netProfit) : null}
                    hint={`${money(summary.grossProfit)} from sales − ${money(summary.expenses)} expenses`}
                    emphasis
                />
                <Kpi
                    label="Revenue"
                    value={money(summary.revenue)}
                    change={previous ? trend(summary.revenue, previous.revenue) : null}
                    hint={`${summary.itemsSold} sold${summary.averageSalePrice !== null ? ` · ⌀ ${money(summary.averageSalePrice)}` : ""}`}
                />
                <Kpi
                    label="Margin"
                    value={formatPercent(summary.margin)}
                    hint={summary.roi !== null ? `${formatPercent(summary.roi)} return on cost` : "Return on cost appears with your first sale"}
                />
                <Kpi
                    label="Capital in stock"
                    value={money(summary.inventoryCost)}
                    hint={`${summary.inventoryCount} item${summary.inventoryCount === 1 ? "" : "s"}${summary.inventoryEstimatedValue ? ` · expected ${money(summary.inventoryEstimatedValue)}` : ""}`}
                />
            </div>

            <div className="grid gap-5 xl:grid-cols-[minmax(0,2fr)_minmax(0,1fr)]">
                <section className="bg-card surface rounded-xl border p-4" aria-labelledby="chart-title">
                    <div className="mb-3 flex items-baseline justify-between gap-2">
                        <h2 id="chart-title" className="font-semibold">Revenue and profit</h2>
                        <p className="text-muted-foreground text-xs">
                            per {period.bucket}
                        </p>
                    </div>
                    <ProfitChart points={summary.series} bucket={period.bucket} currency={currency} />
                </section>
                <div className="grid content-start gap-5">
                    <GoalCard summary={thisMonth} goal={currency === settings.baseCurrency ? settings.monthlyGoal : null} currency={currency} />
                    <section className="bg-card surface grid grid-cols-2 gap-4 rounded-xl border p-4">
                        <Stat
                            label="Days to sell"
                            value={summary.averageDaysToSell === null ? "—" : `${Math.round(summary.averageDaysToSell)} d`}
                            hint="on average"
                        />
                        <Stat label="Sell-through" value={formatPercent(summary.sellThrough)} hint="of items on hand" />
                        <Stat label="Profit per sale" value={summary.averageProfit === null ? "—" : money(summary.averageProfit)} hint="before expenses" />
                        <Stat label="Sale costs" value={money(summary.saleCosts)} hint="fees, shipping, packaging" />
                    </section>
                </div>
            </div>

            {inbox}

            <div className="grid gap-5 lg:grid-cols-2">
                <ListCard title="Best flips" empty="Your most profitable sales will show here.">
                    {summary.bestFlips.map((flip) => (
                        <li key={flip.saleId} className="flex items-center gap-3 px-4 py-2.5">
                            <ItemThumb src={flip.photoUrl} />
                            <div className="min-w-0 flex-1">
                                <p className="truncate text-sm font-medium">{flip.title}</p>
                                <p className="text-muted-foreground text-xs">
                                    {PLATFORM_LABELS[flip.platform as FinancePlatform] ?? flip.platform} · {flip.daysToSell} d to sell
                                </p>
                            </div>
                            <div className="text-right">
                                <p className={cn("text-sm font-semibold tabular-nums", flip.profit < 0 ? "text-rose-600 dark:text-rose-400" : "text-emerald-700 dark:text-emerald-400")}>
                                    {money(flip.profit, true)}
                                </p>
                                <p className="text-muted-foreground text-xs tabular-nums">{formatPercent(flip.roi)} ROI</p>
                            </div>
                        </li>
                    ))}
                </ListCard>
                <ListCard
                    title="Slow movers"
                    subtitle={`On hand ${settings.staleDays}+ days${summary.staleCount > summary.staleItems.length ? ` · ${summary.staleCount} total` : ""}`}
                    empty={`Nothing has been waiting longer than ${settings.staleDays} days.`}
                    icon={<Hourglass className="size-4 text-amber-500" aria-hidden="true" />}
                    footer={summary.staleCount > 0 ? <Link href="/finance/inventory?filter=stale" className="hover:text-foreground">Open in inventory</Link> : null}
                >
                    {summary.staleItems.map((item) => {
                        const full = itemById.get(item.id);
                        return (
                            <li key={item.id} className="flex items-center gap-3 px-4 py-2.5">
                                <ItemThumb src={item.photoUrl} />
                                <div className="min-w-0 flex-1">
                                    <p className="truncate text-sm font-medium">{item.title}</p>
                                    <p className="text-muted-foreground text-xs tabular-nums">
                                        {item.sku} · {money(item.allocatedCost)} tied up
                                    </p>
                                </div>
                                <span className="rounded bg-amber-500/10 px-1.5 py-0.5 text-xs font-medium text-amber-800 tabular-nums dark:text-amber-400">
                                    {item.ageDays} d
                                </span>
                                {full ? (
                                    <SellButton
                                        item={{
                                            id: full.id,
                                            sku: full.sku,
                                            title: full.title,
                                            photoUrl: full.photoUrl,
                                            cost: full.cost,
                                            currency: full.currency,
                                            itemExpenses: full.itemExpenses,
                                        }}
                                    />
                                ) : null}
                            </li>
                        );
                    })}
                </ListCard>
            </div>

            <div className="grid gap-5 lg:grid-cols-2">
                <BreakdownCard title="Profit by brand" rows={summary.brands} currency={currency} />
                <BreakdownCard
                    title="Profit by platform"
                    rows={summary.platforms.map((row) => ({ ...row, key: PLATFORM_LABELS[row.key as FinancePlatform] ?? row.key }))}
                    currency={currency}
                />
            </div>
        </div>
    );
}

function Kpi({
    label,
    value,
    hint,
    change,
    tone,
    emphasis,
}: {
    label: string;
    value: string;
    hint?: string;
    change?: number | null;
    tone?: "good" | "bad";
    emphasis?: boolean;
}) {
    return (
        <div className={cn("bg-card surface min-w-0 rounded-xl border p-4", emphasis && "border-primary/30")}>
            <div className="flex items-center justify-between gap-2">
                <p className="text-muted-foreground text-xs font-medium">{label}</p>
                {change !== undefined && change !== null && Number.isFinite(change) && change !== 0 ? (
                    <span
                        className={cn(
                            "inline-flex items-center gap-0.5 text-[11px] font-medium tabular-nums",
                            change > 0 ? "text-emerald-700 dark:text-emerald-400" : "text-rose-600 dark:text-rose-400",
                        )}
                        title="Compared with the previous period"
                    >
                        {change > 0 ? <ArrowUpRight className="size-3" /> : <ArrowDownRight className="size-3" />}
                        {Math.abs(Math.round(change * 100))} %
                    </span>
                ) : null}
            </div>
            <p
                className={cn(
                    "mt-1 truncate text-xl font-semibold tabular-nums sm:text-2xl",
                    tone === "good" && "text-emerald-700 dark:text-emerald-400",
                    tone === "bad" && "text-rose-600 dark:text-rose-400",
                )}
            >
                {value}
            </p>
            {hint ? <p className="text-muted-foreground mt-1 truncate text-xs" title={hint}>{hint}</p> : null}
        </div>
    );
}

function Stat({ label, value, hint }: { label: string; value: string; hint: string }) {
    return (
        <div className="min-w-0">
            <p className="text-muted-foreground text-xs">{label}</p>
            <p className="truncate text-lg font-semibold tabular-nums">{value}</p>
            <p className="text-muted-foreground text-[11px]">{hint}</p>
        </div>
    );
}

function GoalCard({ summary, goal, currency }: { summary: FinanceSummary; goal: number | null; currency: string }) {
    if (!goal) {
        return (
            <section className="bg-card surface flex items-center gap-3 rounded-xl border p-4">
                <Target className="text-muted-foreground size-5 shrink-0" aria-hidden="true" />
                <p className="text-muted-foreground flex-1 text-sm">
                    This month: <span className="text-foreground font-medium tabular-nums">{formatMoney(summary.netProfit, currency, { signed: true })}</span>
                </p>
                <Link href="/finance/settings" className="text-primary text-sm font-medium hover:underline">
                    Set a goal
                </Link>
            </section>
        );
    }
    const ratio = Math.max(0, summary.netProfit / goal);
    return (
        <section className="bg-card surface rounded-xl border p-4" aria-label="Monthly goal">
            <div className="flex items-baseline justify-between gap-2">
                <p className="text-sm font-medium">Monthly goal</p>
                <p className="text-muted-foreground text-xs tabular-nums">
                    {formatMoney(summary.netProfit, currency)} of {formatMoney(goal, currency)}
                </p>
            </div>
            <div
                className="bg-muted mt-3 h-2.5 overflow-hidden rounded-full"
                role="progressbar"
                aria-valuemin={0}
                aria-valuemax={100}
                aria-valuenow={Math.min(100, Math.round(ratio * 100))}
            >
                <div
                    className={cn("h-full rounded-full", ratio >= 1 ? "bg-emerald-500" : "bg-primary")}
                    style={{ width: `${Math.min(100, ratio * 100)}%` }}
                />
            </div>
            <p className="text-muted-foreground mt-2 text-xs">
                {ratio >= 1
                    ? "Goal reached. Nice month."
                    : `${formatMoney(goal - summary.netProfit, currency)} to go`}
            </p>
        </section>
    );
}

function ListCard({
    title,
    subtitle,
    empty,
    icon,
    footer,
    children,
}: {
    title: string;
    subtitle?: string;
    empty: string;
    icon?: React.ReactNode;
    footer?: React.ReactNode;
    children: React.ReactNode[];
}) {
    return (
        <section className="bg-card surface flex flex-col rounded-xl border">
            <div className="flex items-center gap-2 border-b px-4 py-3">
                {icon}
                <h2 className="font-semibold">{title}</h2>
                {subtitle ? <p className="text-muted-foreground ml-auto text-xs">{subtitle}</p> : null}
            </div>
            {children.length ? <ul className="divide-y">{children}</ul> : <p className="text-muted-foreground px-4 py-6 text-sm">{empty}</p>}
            {footer ? <div className="text-muted-foreground mt-auto border-t px-4 py-2.5 text-xs font-medium">{footer}</div> : null}
        </section>
    );
}

function BreakdownCard({
    title,
    rows,
    currency,
}: {
    title: string;
    rows: Array<{ key: string; revenue: number; profit: number; count: number }>;
    currency: string;
}) {
    const top = rows.slice(0, 6);
    const max = Math.max(1, ...top.map((row) => Math.abs(row.profit)));
    return (
        <section className="bg-card surface rounded-xl border p-4">
            <h2 className="mb-3 font-semibold">{title}</h2>
            {top.length === 0 ? (
                <p className="text-muted-foreground text-sm">No sales in this period.</p>
            ) : (
                <ul className="grid gap-2.5">
                    {top.map((row) => (
                        <li key={row.key} className="grid gap-1">
                            <div className="flex items-baseline justify-between gap-2 text-sm">
                                <span className="truncate font-medium">{row.key}</span>
                                <span className="text-muted-foreground shrink-0 text-xs tabular-nums">
                                    {row.count} sold ·{" "}
                                    <span className={row.profit < 0 ? "text-rose-600 dark:text-rose-400" : "text-foreground font-medium"}>
                                        {formatMoney(row.profit, currency, { signed: true })}
                                    </span>
                                </span>
                            </div>
                            <div className="bg-muted h-1.5 overflow-hidden rounded-full">
                                <div
                                    className={cn("h-full rounded-full", row.profit < 0 ? "bg-rose-500" : "bg-emerald-500")}
                                    style={{ width: `${(Math.abs(row.profit) / max) * 100}%` }}
                                />
                            </div>
                        </li>
                    ))}
                </ul>
            )}
        </section>
    );
}
