"use client";

import { useMemo, useState, useTransition } from "react";
import { useRouter } from "next/navigation";
import { Popover } from "radix-ui";
import { CheckCircle2, Clock3, MoreHorizontal, RotateCcw, ShoppingBag, Trash2, XCircle } from "lucide-react";
import { toast } from "sonner";
import { deleteSale, setSaleStatus } from "@/actions/finance";
import { SearchField } from "@/components/search-field";
import { Badge } from "@/components/ui/badge";
import {
    FINANCE_PLATFORMS,
    PLATFORM_LABELS,
    SALE_STATUS_LABELS,
    type FinancePlatform,
    type SaleStatus,
} from "@/lib/finance/constants";
import { formatMoney } from "@/lib/finance/money";
import type { SaleView } from "@/lib/finance/queries.server";
import { cn } from "@/lib/utils";
import { ItemThumb, NativeSelect, SegmentedControl } from "./fields";

const STATUS_STYLE: Record<string, string> = {
    pending: "border-amber-200 bg-amber-50 text-amber-800 dark:border-amber-500/20 dark:bg-amber-500/10 dark:text-amber-300",
    completed: "border-emerald-200 bg-emerald-50 text-emerald-700 dark:border-emerald-500/20 dark:bg-emerald-500/10 dark:text-emerald-300",
    returned: "border-rose-200 bg-rose-50 text-rose-700 dark:border-rose-500/20 dark:bg-rose-500/10 dark:text-rose-300",
    cancelled: "border-slate-200 bg-slate-50 text-slate-600 dark:border-slate-500/30 dark:bg-slate-500/10 dark:text-slate-300",
};

type Filter = "all" | "pending" | "completed" | "reversed";

export function SalesClient({ sales }: { sales: SaleView[] }) {
    const router = useRouter();
    const [isPending, startTransition] = useTransition();
    const [filter, setFilter] = useState<Filter>("all");
    const [platform, setPlatform] = useState("");
    const [search, setSearch] = useState("");
    const [openMenu, setOpenMenu] = useState<string | null>(null);

    const pendingTotals = useMemo(() => {
        const byCurrency = new Map<string, number>();
        for (const sale of sales) {
            if (sale.status === "pending") byCurrency.set(sale.currency, (byCurrency.get(sale.currency) ?? 0) + sale.revenue);
        }
        return [...byCurrency.entries()];
    }, [sales]);

    const filtered = useMemo(() => {
        const query = search.trim().toLowerCase();
        return sales.filter((sale) => {
            if (filter === "pending" && sale.status !== "pending") return false;
            if (filter === "completed" && sale.status !== "completed") return false;
            if (filter === "reversed" && sale.status !== "returned" && sale.status !== "cancelled") return false;
            if (platform && sale.platform !== platform) return false;
            if (!query) return true;
            return [sale.buyer, ...sale.lines.flatMap((line) => [line.title, line.sku, line.brand])]
                .filter(Boolean)
                .some((value) => (value as string).toLowerCase().includes(query));
        });
    }, [sales, filter, platform, search]);

    const run = (action: () => Promise<{ ok: boolean; message?: string }>) =>
        startTransition(async () => {
            const result = await action();
            if (!result.ok) {
                toast.error(result.message ?? "Something went wrong.");
                return;
            }
            if (result.message) toast.success(result.message);
            router.refresh();
        });

    if (sales.length === 0) {
        return (
            <div className="bg-card/80 flex flex-col items-center rounded-xl border border-dashed py-12 text-center">
                <ShoppingBag className="text-muted-foreground/45 mb-3 size-9" aria-hidden="true" />
                <p className="font-medium">No sales yet</p>
                <p className="text-muted-foreground mt-1 max-w-md text-sm">
                    Mark an item as sold in Inventory, or record a sale Vintrack spotted on your Vinted listings.
                </p>
            </div>
        );
    }

    return (
        <div className="space-y-4">
            {pendingTotals.length > 0 ? (
                <div className="flex flex-wrap items-center gap-2 rounded-xl border border-amber-200 bg-amber-50/70 px-4 py-3 text-sm dark:border-amber-500/20 dark:bg-amber-500/5">
                    <Clock3 className="size-4 text-amber-600" aria-hidden="true" />
                    <span>
                        <span className="font-semibold tabular-nums">
                            {pendingTotals.map(([currency, amount]) => formatMoney(amount, currency)).join(" + ")}
                        </span>{" "}
                        in sales still waiting for payout.
                    </span>
                    <button type="button" className="text-amber-800 underline-offset-2 hover:underline dark:text-amber-300" onClick={() => setFilter("pending")}>
                        Show
                    </button>
                </div>
            ) : null}

            <div className="flex flex-col gap-3 lg:flex-row lg:items-center lg:justify-between">
                <SegmentedControl
                    label="Show sales"
                    value={filter}
                    onChange={setFilter}
                    options={[
                        { value: "all", label: "All" },
                        { value: "pending", label: "Awaiting payout" },
                        { value: "completed", label: "Paid out" },
                        { value: "reversed", label: "Returned & cancelled" },
                    ]}
                    className="self-start"
                />
                <div className="flex flex-wrap items-center gap-2">
                    <SearchField value={search} onChange={setSearch} placeholder="Search item or buyer" label="Search sales" clearLabel="Clear search" className="sm:w-56" />
                    <NativeSelect aria-label="Platform" value={platform} onChange={(event) => setPlatform(event.target.value)} className="w-auto">
                        <option value="">All platforms</option>
                        {FINANCE_PLATFORMS.map((entry) => <option key={entry} value={entry}>{PLATFORM_LABELS[entry]}</option>)}
                    </NativeSelect>
                </div>
            </div>

            <ul className="bg-card surface divide-y rounded-xl border">
                {filtered.length === 0 ? <li className="text-muted-foreground px-4 py-8 text-center text-sm">No sales match.</li> : null}
                {filtered.map((sale) => {
                    const reversed = sale.status === "returned" || sale.status === "cancelled";
                    const first = sale.lines[0];
                    const actions: Array<{ label: string; icon: typeof CheckCircle2; status: SaleStatus }> = [];
                    if (sale.status === "pending") actions.push({ label: "Mark as paid out", icon: CheckCircle2, status: "completed" });
                    if (sale.status === "completed") actions.push({ label: "Mark as awaiting payout", icon: Clock3, status: "pending" });
                    if (!reversed) {
                        actions.push({ label: "Buyer returned it", icon: RotateCcw, status: "returned" });
                        actions.push({ label: "Sale cancelled", icon: XCircle, status: "cancelled" });
                    } else {
                        actions.push({ label: "Count it again", icon: CheckCircle2, status: "completed" });
                    }
                    return (
                        <li key={sale.groupId} className={cn("flex flex-wrap items-center gap-3 px-4 py-3 sm:flex-nowrap", reversed && "opacity-70")}>
                            <div className="flex -space-x-3">
                                {sale.lines.slice(0, 3).map((line) => <ItemThumb key={line.id} src={line.photoUrl} className="ring-card ring-2" />)}
                            </div>
                            <div className="min-w-0 flex-1">
                                <p className="truncate text-sm font-medium">
                                    {first.title}
                                    {sale.lines.length > 1 ? <span className="text-muted-foreground"> + {sale.lines.length - 1} more</span> : null}
                                </p>
                                <p className="text-muted-foreground text-xs">
                                    {sale.soldKey} · {PLATFORM_LABELS[sale.platform as FinancePlatform] ?? sale.platform}
                                    {sale.buyer ? ` · ${sale.buyer}` : ""}
                                </p>
                            </div>
                            <Badge variant="outline" className={cn("h-5 px-1.5 text-[10px]", STATUS_STYLE[sale.status])}>
                                {SALE_STATUS_LABELS[sale.status as SaleStatus] ?? sale.status}
                            </Badge>
                            <div className="w-28 text-right">
                                <p className="text-sm tabular-nums">{formatMoney(sale.revenue, sale.currency)}</p>
                                <p className="text-muted-foreground text-[11px] tabular-nums">−{formatMoney(sale.costs, sale.currency)} costs</p>
                            </div>
                            <p
                                className={cn(
                                    "w-24 text-right text-sm font-semibold tabular-nums",
                                    reversed ? "text-muted-foreground line-through" : sale.profit < 0 ? "text-rose-600 dark:text-rose-400" : "text-emerald-700 dark:text-emerald-400",
                                )}
                                title="Profit after item cost, before general expenses"
                            >
                                {formatMoney(sale.profit, sale.currency, { signed: true })}
                            </p>
                            <Popover.Root open={openMenu === sale.groupId} onOpenChange={(open) => setOpenMenu(open ? sale.groupId : null)}>
                                <Popover.Trigger type="button" className="ui-action text-muted-foreground hover:bg-muted grid size-8 place-items-center rounded-lg" aria-label="Sale actions" disabled={isPending}>
                                    <MoreHorizontal className="size-4" />
                                </Popover.Trigger>
                                <Popover.Portal>
                                    <Popover.Content align="end" sideOffset={4} collisionPadding={12} className="dashboard-popover bg-popover z-50 w-56 rounded-xl border p-1 shadow-xl">
                                        {actions.map((action) => (
                                            <button
                                                key={action.label}
                                                type="button"
                                                onClick={() => {
                                                    setOpenMenu(null);
                                                    run(() => setSaleStatus(sale.groupId, action.status));
                                                }}
                                                className="hover:bg-muted flex w-full items-center gap-2 rounded-lg px-3 py-2.5 text-left text-sm"
                                            >
                                                <action.icon className="size-3.5" /> {action.label}
                                            </button>
                                        ))}
                                        <button
                                            type="button"
                                            onClick={() => {
                                                setOpenMenu(null);
                                                run(() => deleteSale(sale.groupId));
                                            }}
                                            className="hover:bg-destructive/10 text-destructive flex w-full items-center gap-2 rounded-lg px-3 py-2.5 text-left text-sm"
                                        >
                                            <Trash2 className="size-3.5" /> Delete sale
                                        </button>
                                    </Popover.Content>
                                </Popover.Portal>
                            </Popover.Root>
                        </li>
                    );
                })}
            </ul>
        </div>
    );
}
