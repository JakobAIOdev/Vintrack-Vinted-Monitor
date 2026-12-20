"use client";

import { useMemo, useState, useTransition } from "react";
import { useRouter } from "next/navigation";
import { Popover } from "radix-ui";
import {
    Eye,
    Heart,
    Link2,
    Loader2,
    MoreHorizontal,
    Package,
    Pencil,
    ShoppingBag,
    Tag,
    Trash2,
    Unlink,
} from "lucide-react";
import { toast } from "sonner";
import {
    addItemsTag,
    deleteItems,
    setItemsStatus,
    unlinkListing,
    updateItem,
} from "@/actions/finance";
import { SearchField } from "@/components/search-field";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import {
    Dialog,
    DialogContent,
    DialogDescription,
    DialogFooter,
    DialogHeader,
    DialogTitle,
} from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import {
    ITEM_STATUS_LABELS,
    MANUAL_ITEM_STATUSES,
    UNSOLD_STATUSES,
    type ItemStatus,
} from "@/lib/finance/constants";
import { formatMoney, minorToInput } from "@/lib/finance/money";
import { daysBetween } from "@/lib/finance/periods";
import type { ItemView } from "@/lib/finance/queries.server";
import { cn } from "@/lib/utils";
import { Field, ItemThumb, MoneyInput, NativeSelect, SegmentedControl } from "./fields";
import { useFinance } from "./finance-provider";
import type { SaleItem } from "./sale-dialog";

export type ListingStats = {
    views: number;
    favourites: number;
    url: string | null;
    closed: boolean;
};

type Filter = "active" | "in_stock" | "listed" | "stale" | "sold" | "archive" | "all";
type Sort = "newest" | "oldest" | "cost_desc" | "title";

const FILTERS: ReadonlyArray<{ value: Filter; label: string }> = [
    { value: "active", label: "On hand" },
    { value: "in_stock", label: "Not listed" },
    { value: "listed", label: "Listed" },
    { value: "stale", label: "Slow movers" },
    { value: "sold", label: "Sold" },
    { value: "archive", label: "Kept & written off" },
    { value: "all", label: "All" },
];

export const STATUS_BADGE: Record<string, string> = {
    in_stock: "border-slate-200 bg-slate-50 text-slate-700 dark:border-slate-500/30 dark:bg-slate-500/10 dark:text-slate-300",
    listed: "border-sky-200 bg-sky-50 text-sky-700 dark:border-sky-500/20 dark:bg-sky-500/10 dark:text-sky-300",
    reserved: "border-amber-200 bg-amber-50 text-amber-800 dark:border-amber-500/20 dark:bg-amber-500/10 dark:text-amber-300",
    sold: "border-emerald-200 bg-emerald-50 text-emerald-700 dark:border-emerald-500/20 dark:bg-emerald-500/10 dark:text-emerald-300",
    kept: "border-violet-200 bg-violet-50 text-violet-700 dark:border-violet-500/20 dark:bg-violet-500/10 dark:text-violet-300",
    written_off: "border-rose-200 bg-rose-50 text-rose-700 dark:border-rose-500/20 dark:bg-rose-500/10 dark:text-rose-300",
};

function itemAge(item: ItemView, todayKey: string) {
    return Math.max(0, daysBetween(item.acquiredKey, item.sale?.soldKey ?? todayKey));
}

export function toSaleItem(item: ItemView): SaleItem {
    return {
        id: item.id,
        sku: item.sku,
        title: item.title,
        photoUrl: item.photoUrl,
        cost: item.cost,
        currency: item.currency,
        itemExpenses: item.itemExpenses,
    };
}

export function InventoryClient({
    items,
    listingStats,
    todayKey,
    staleDays,
    initialFilter,
}: {
    items: ItemView[];
    listingStats: Record<string, ListingStats>;
    todayKey: string;
    staleDays: number;
    initialFilter: Filter;
}) {
    const router = useRouter();
    const { openSale, openPurchase } = useFinance();
    const [isPending, startTransition] = useTransition();
    const [filter, setFilter] = useState<Filter>(initialFilter);
    const [search, setSearch] = useState("");
    const [brand, setBrand] = useState("");
    const [tag, setTag] = useState("");
    const [sort, setSort] = useState<Sort>("newest");
    const [view, setView] = useState<"table" | "grid">("table");
    const [selected, setSelected] = useState<Set<string>>(new Set());
    const [editing, setEditing] = useState<ItemView | null>(null);
    const [deleting, setDeleting] = useState<string[] | null>(null);
    const [tagInput, setTagInput] = useState("");
    const [openMenu, setOpenMenu] = useState<string | null>(null);

    const ageOf = (item: ItemView) => itemAge(item, todayKey);
    const brands = useMemo(
        () => [...new Set(items.map((item) => item.brand).filter((value): value is string => Boolean(value)))].sort((a, b) => a.localeCompare(b)),
        [items],
    );
    const tags = useMemo(() => [...new Set(items.flatMap((item) => item.tags))].sort(), [items]);

    const filtered = useMemo(() => {
        const query = search.trim().toLowerCase();
        const unsold = (status: string) => UNSOLD_STATUSES.includes(status as ItemStatus);
        const rows = items.filter((item) => {
            if (filter === "active" && !unsold(item.status)) return false;
            if (filter === "in_stock" && item.status !== "in_stock") return false;
            if (filter === "listed" && item.status !== "listed" && item.status !== "reserved") return false;
            if (filter === "stale" && !(unsold(item.status) && itemAge(item, todayKey) >= staleDays)) return false;
            if (filter === "sold" && item.status !== "sold") return false;
            if (filter === "archive" && item.status !== "kept" && item.status !== "written_off") return false;
            if (brand && item.brand !== brand) return false;
            if (tag && !item.tags.includes(tag)) return false;
            if (!query) return true;
            return [item.title, item.sku, item.brand, item.size, item.storageLocation, item.notes, ...item.tags]
                .filter(Boolean)
                .some((value) => (value as string).toLowerCase().includes(query));
        });
        const sorted = [...rows];
        if (sort === "oldest") sorted.sort((a, b) => a.acquiredKey.localeCompare(b.acquiredKey));
        else if (sort === "cost_desc") sorted.sort((a, b) => b.cost - a.cost);
        else if (sort === "title") sorted.sort((a, b) => a.title.localeCompare(b.title));
        return sorted;
    }, [items, filter, search, brand, tag, sort, staleDays, todayKey]);

    const totals = useMemo(() => {
        const byCurrency = new Map<string, number>();
        for (const item of filtered) byCurrency.set(item.currency, (byCurrency.get(item.currency) ?? 0) + item.cost);
        return [...byCurrency.entries()].map(([currency, cost]) => formatMoney(cost, currency)).join(" + ");
    }, [filtered]);

    const selectedItems = filtered.filter((item) => selected.has(item.id));
    const sellable = selectedItems.filter((item) => item.status !== "sold");
    const allSelected = filtered.length > 0 && filtered.every((item) => selected.has(item.id));

    const toggle = (id: string) =>
        setSelected((current) => {
            const next = new Set(current);
            if (next.has(id)) next.delete(id);
            else next.add(id);
            return next;
        });

    const run = (action: () => Promise<{ ok: boolean; message?: string }>, after?: () => void) =>
        startTransition(async () => {
            const result = await action();
            if (!result.ok) {
                toast.error(result.message ?? "Something went wrong.");
                return;
            }
            if (result.message) toast.success(result.message);
            after?.();
            router.refresh();
        });

    const sellSelected = () => {
        const currencies = new Set(sellable.map((item) => item.currency));
        if (currencies.size > 1) {
            toast.error("Select items bought in the same currency to sell them together.");
            return;
        }
        openSale(sellable.map(toSaleItem));
    };

    if (items.length === 0) {
        return (
            <div className="bg-card/80 flex flex-col items-center rounded-xl border border-dashed py-12 text-center">
                <Package className="text-muted-foreground/45 mb-3 size-9" aria-hidden="true" />
                <p className="font-medium">Your inventory is empty</p>
                <p className="text-muted-foreground mt-1 max-w-md text-sm">
                    Add what you bought, or use “Add to finance” on a feed card right after you buy.
                </p>
                <Button size="sm" className="mt-4" onClick={() => openPurchase()}>
                    Add purchase
                </Button>
            </div>
        );
    }

    const menuActions = (item: ItemView) => [
        ...(item.status !== "sold"
            ? [{ label: "Mark as sold", icon: ShoppingBag, run: () => openSale([toSaleItem(item)]) }]
            : []),
        { label: "Edit", icon: Pencil, run: () => setEditing(item) },
        ...(item.vintedListingId
            ? [{ label: "Unlink listing", icon: Unlink, run: () => run(() => unlinkListing(item.id)) }]
            : []),
    ];

    // The phone list and the table both render a menu; the key keeps them apart.
    const renderMenu = (item: ItemView, placement: "list" | "table" | "grid") => (
        <Popover.Root
            open={openMenu === `${placement}:${item.id}`}
            onOpenChange={(open) => setOpenMenu(open ? `${placement}:${item.id}` : null)}
        >
            <Popover.Trigger
                type="button"
                className="ui-action text-muted-foreground hover:bg-muted grid size-8 place-items-center rounded-lg"
                aria-label={`Actions for ${item.title}`}
            >
                <MoreHorizontal className="size-4" />
            </Popover.Trigger>
            <Popover.Portal>
                <Popover.Content
                    align="end"
                    sideOffset={4}
                    collisionPadding={12}
                    className="dashboard-popover bg-popover z-50 w-48 rounded-xl border p-1 shadow-xl"
                >
                    {menuActions(item).map((action) => (
                        <button
                            key={action.label}
                            type="button"
                            onClick={() => {
                                setOpenMenu(null);
                                action.run();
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
                            setDeleting([item.id]);
                        }}
                        className="hover:bg-destructive/10 text-destructive flex w-full items-center gap-2 rounded-lg px-3 py-2.5 text-left text-sm"
                    >
                        <Trash2 className="size-3.5" /> Delete
                    </button>
                </Popover.Content>
            </Popover.Portal>
        </Popover.Root>
    );

    const statusBadge = (item: ItemView) => (
        <Badge variant="outline" className={cn("h-5 px-1.5 text-[10px]", STATUS_BADGE[item.status])}>
            {ITEM_STATUS_LABELS[item.status as ItemStatus] ?? item.status}
        </Badge>
    );

    const listingInfo = (item: ItemView) => {
        const stats = item.vintedListingId ? listingStats[item.vintedListingId] : undefined;
        if (!item.vintedListingId) return null;
        return (
            <span className="text-muted-foreground inline-flex items-center gap-2 text-[11px] tabular-nums">
                {stats?.url ? (
                    <a href={stats.url} target="_blank" rel="noopener noreferrer" className="hover:text-foreground inline-flex items-center gap-0.5" title="Open listing">
                        <Link2 className="size-3" />
                    </a>
                ) : (
                    <Link2 className="size-3" aria-label="Linked to a Vinted listing" />
                )}
                {stats ? (
                    <>
                        <span className="inline-flex items-center gap-0.5" title="Views"><Eye className="size-3" />{stats.views}</span>
                        <span className="inline-flex items-center gap-0.5" title="Favourites"><Heart className="size-3" />{stats.favourites}</span>
                    </>
                ) : null}
            </span>
        );
    };

    const value = (item: ItemView) =>
        item.sale ? (
            <span className={cn("font-medium", item.sale.profit < 0 ? "text-rose-600 dark:text-rose-400" : "text-emerald-700 dark:text-emerald-400")}>
                {formatMoney(item.sale.profit, item.currency, { signed: true })}
            </span>
        ) : item.estimatedValue ? (
            <span className="text-muted-foreground">≈ {formatMoney(item.estimatedValue, item.currency)}</span>
        ) : (
            <span className="text-muted-foreground">—</span>
        );

    return (
        <div className="space-y-4">
            <div className="flex flex-col gap-3 xl:flex-row xl:items-center xl:justify-between">
                <SegmentedControl label="Show items" value={filter} onChange={(next) => { setFilter(next); setSelected(new Set()); }} options={FILTERS} className="self-start" />
                <div className="flex flex-wrap items-center gap-2">
                    <SearchField value={search} onChange={setSearch} placeholder="Search title, SKU, tag" label="Search inventory" clearLabel="Clear search" className="sm:w-56" />
                    {brands.length > 0 ? (
                        <NativeSelect aria-label="Brand" value={brand} onChange={(event) => setBrand(event.target.value)} className="w-auto">
                            <option value="">All brands</option>
                            {brands.map((entry) => <option key={entry}>{entry}</option>)}
                        </NativeSelect>
                    ) : null}
                    {tags.length > 0 ? (
                        <NativeSelect aria-label="Tag" value={tag} onChange={(event) => setTag(event.target.value)} className="w-auto">
                            <option value="">All tags</option>
                            {tags.map((entry) => <option key={entry} value={entry}>#{entry}</option>)}
                        </NativeSelect>
                    ) : null}
                    <NativeSelect aria-label="Sort" value={sort} onChange={(event) => setSort(event.target.value as Sort)} className="w-auto">
                        <option value="newest">Newest first</option>
                        <option value="oldest">Oldest first</option>
                        <option value="cost_desc">Highest cost</option>
                        <option value="title">Title A–Z</option>
                    </NativeSelect>
                    <SegmentedControl
                        label="Layout"
                        value={view}
                        onChange={setView}
                        options={[
                            { value: "table", label: "List" },
                            { value: "grid", label: "Grid" },
                        ]}
                    />
                </div>
            </div>

            <div className="flex min-h-9 flex-wrap items-center gap-2 text-sm">
                {selectedItems.length > 0 ? (
                    <>
                        <span className="font-medium">{selectedItems.length} selected</span>
                        {sellable.length > 0 ? (
                            <Button size="sm" onClick={sellSelected}>
                                <ShoppingBag /> {sellable.length > 1 ? "Sell together" : "Mark as sold"}
                            </Button>
                        ) : null}
                        <NativeSelect
                            aria-label="Set status"
                            value=""
                            disabled={isPending}
                            onChange={(event) => {
                                const status = event.target.value;
                                if (status) run(() => setItemsStatus(selectedItems.map((item) => item.id), status), () => setSelected(new Set()));
                            }}
                            className="h-8 w-auto"
                        >
                            <option value="">Set status…</option>
                            {MANUAL_ITEM_STATUSES.map((status) => (
                                <option key={status} value={status}>{ITEM_STATUS_LABELS[status]}</option>
                            ))}
                        </NativeSelect>
                        <form
                            className="flex items-center gap-1"
                            onSubmit={(event) => {
                                event.preventDefault();
                                if (!tagInput.trim()) return;
                                run(() => addItemsTag(selectedItems.map((item) => item.id), tagInput), () => setTagInput(""));
                            }}
                        >
                            <Input value={tagInput} onChange={(event) => setTagInput(event.target.value)} placeholder="Add tag" aria-label="Tag to add" className="h-8 w-28" />
                            <Button size="icon-sm" variant="outline" type="submit" aria-label="Add tag" disabled={isPending}>
                                <Tag />
                            </Button>
                        </form>
                        <Button size="sm" variant="ghost" className="text-destructive" onClick={() => setDeleting(selectedItems.map((item) => item.id))}>
                            <Trash2 /> Delete
                        </Button>
                        <Button size="sm" variant="ghost" onClick={() => setSelected(new Set())}>Clear</Button>
                    </>
                ) : (
                    <p className="text-muted-foreground" role="status">
                        {filtered.length} item{filtered.length === 1 ? "" : "s"}
                        {filtered.length ? ` · ${totals} cost` : ""}
                    </p>
                )}
            </div>

            {filtered.length === 0 ? (
                <div className="bg-card/80 rounded-xl border border-dashed py-10 text-center text-sm">
                    <p className="font-medium">No items match.</p>
                    <Button variant="outline" size="sm" className="mt-3" onClick={() => { setFilter("all"); setSearch(""); setBrand(""); setTag(""); }}>
                        Show everything
                    </Button>
                </div>
            ) : view === "table" ? (
                <>
                <ul className="bg-card surface divide-y rounded-xl border sm:hidden" aria-label="Inventory">
                    {filtered.map((item) => {
                        const age = ageOf(item);
                        const stale = UNSOLD_STATUSES.includes(item.status as ItemStatus) && age >= staleDays;
                        return (
                            <li key={item.id} className={cn("flex items-start gap-3 p-3", selected.has(item.id) && "bg-primary/5")}>
                                <Checkbox className="mt-3" aria-label={`Select ${item.title}`} checked={selected.has(item.id)} onCheckedChange={() => toggle(item.id)} />
                                <button type="button" className="flex min-w-0 flex-1 items-start gap-3 text-left" onClick={() => setEditing(item)}>
                                    <ItemThumb src={item.photoUrl} />
                                    <span className="grid min-w-0 flex-1 gap-1">
                                        <span className="truncate text-sm font-medium">{item.title}</span>
                                        <span className="text-muted-foreground flex flex-wrap items-center gap-x-2 text-xs">
                                            <span className="tabular-nums">{item.sku}</span>
                                            <span className={cn("tabular-nums", stale && "font-medium text-amber-700 dark:text-amber-400")}>{age} d</span>
                                            {item.brand ? <span>{item.brand}</span> : null}
                                        </span>
                                        <span className="flex flex-wrap items-center gap-x-3 gap-y-1 text-xs tabular-nums">
                                            {statusBadge(item)}
                                            <span>{formatMoney(item.cost, item.currency)}</span>
                                            {value(item)}
                                        </span>
                                    </span>
                                </button>
                                {renderMenu(item, "list")}
                            </li>
                        );
                    })}
                </ul>
                <div className="bg-card surface hidden overflow-x-auto rounded-xl border sm:block">
                    <table className="w-full min-w-[720px] text-sm">
                        <thead className="text-muted-foreground border-b text-left text-xs">
                            <tr>
                                <th className="w-10 px-3 py-2.5">
                                    <Checkbox
                                        aria-label="Select all"
                                        checked={allSelected}
                                        onCheckedChange={(checked) => setSelected(checked ? new Set(filtered.map((item) => item.id)) : new Set())}
                                    />
                                </th>
                                <th className="px-2 py-2.5 font-medium">Item</th>
                                <th className="px-2 py-2.5 font-medium">Status</th>
                                <th className="px-2 py-2.5 text-right font-medium">Age</th>
                                <th className="px-2 py-2.5 text-right font-medium">Cost</th>
                                <th className="px-2 py-2.5 text-right font-medium">Expected / profit</th>
                                <th className="w-12 px-2 py-2.5"><span className="sr-only">Actions</span></th>
                            </tr>
                        </thead>
                        <tbody className="divide-y">
                            {filtered.map((item) => {
                                const age = ageOf(item);
                                const stale = item.status !== "sold" && UNSOLD_STATUSES.includes(item.status as ItemStatus) && age >= staleDays;
                                return (
                                    <tr key={item.id} className={cn("hover:bg-muted/40", selected.has(item.id) && "bg-primary/5")}>
                                        <td className="px-3 py-2">
                                            <Checkbox aria-label={`Select ${item.title}`} checked={selected.has(item.id)} onCheckedChange={() => toggle(item.id)} />
                                        </td>
                                        <td className="px-2 py-2">
                                            <button type="button" className="flex min-w-0 items-center gap-3 text-left" onClick={() => setEditing(item)}>
                                                <ItemThumb src={item.photoUrl} />
                                                <span className="min-w-0">
                                                    <span className="block max-w-[22rem] truncate font-medium">{item.title}</span>
                                                    <span className="text-muted-foreground flex flex-wrap items-center gap-x-2 text-xs">
                                                        <span className="tabular-nums">{item.sku}</span>
                                                        {[item.brand, item.size, item.storageLocation].filter(Boolean).map((part) => (
                                                            <span key={part}>{part}</span>
                                                        ))}
                                                        {item.tags.map((entry) => <span key={entry} className="text-primary">#{entry}</span>)}
                                                    </span>
                                                </span>
                                            </button>
                                        </td>
                                        <td className="px-2 py-2">
                                            <div className="flex flex-col items-start gap-1">
                                                {statusBadge(item)}
                                                {listingInfo(item)}
                                            </div>
                                        </td>
                                        <td className={cn("px-2 py-2 text-right tabular-nums", stale ? "font-medium text-amber-700 dark:text-amber-400" : "text-muted-foreground")}>
                                            {age} d
                                        </td>
                                        <td className="px-2 py-2 text-right tabular-nums">{formatMoney(item.cost, item.currency)}</td>
                                        <td className="px-2 py-2 text-right tabular-nums">{value(item)}</td>
                                        <td className="px-2 py-2">{renderMenu(item, "table")}</td>
                                    </tr>
                                );
                            })}
                        </tbody>
                    </table>
                </div>
                </>
            ) : (
                <ul className="grid grid-cols-2 gap-3 sm:grid-cols-3 lg:grid-cols-4 2xl:grid-cols-6">
                    {filtered.map((item) => (
                        <li key={item.id} className={cn("bg-card surface relative overflow-hidden rounded-xl border", selected.has(item.id) && "ring-primary ring-2")}>
                            <button type="button" className="block w-full text-left" onClick={() => setEditing(item)}>
                                <span className="bg-muted block aspect-[4/5] w-full overflow-hidden">
                                    {item.photoUrl ? <img src={item.photoUrl} alt="" loading="lazy" className="h-full w-full object-cover" /> : (
                                        <span className="grid h-full place-items-center"><Package className="text-muted-foreground/40 size-8" /></span>
                                    )}
                                </span>
                            </button>
                            <span className="absolute top-2 left-2 rounded bg-white/90 p-1 dark:bg-black/60">
                                <Checkbox aria-label={`Select ${item.title}`} checked={selected.has(item.id)} onCheckedChange={() => toggle(item.id)} />
                            </span>
                            <div className="space-y-1 p-2.5">
                                <div className="flex items-start justify-between gap-1">
                                    <p className="line-clamp-2 text-sm leading-5 font-medium">{item.title}</p>
                                    {renderMenu(item, "grid")}
                                </div>
                                <div className="flex flex-wrap items-center gap-1.5">
                                    {statusBadge(item)}
                                    <span className="text-muted-foreground text-[11px] tabular-nums">{ageOf(item)} d</span>
                                </div>
                                <p className="flex items-center justify-between gap-2 text-xs tabular-nums">
                                    <span>{formatMoney(item.cost, item.currency)}</span>
                                    {value(item)}
                                </p>
                                {listingInfo(item)}
                            </div>
                        </li>
                    ))}
                </ul>
            )}

            {editing ? (
                <EditItemDialog key={editing.id} item={editing} todayKey={todayKey} onClose={() => setEditing(null)} />
            ) : null}

            <Dialog open={deleting !== null} onOpenChange={(open) => !open && setDeleting(null)}>
                <DialogContent className="sm:max-w-md">
                    <DialogHeader>
                        <DialogTitle>Delete {deleting?.length === 1 ? "this item" : `${deleting?.length} items`}?</DialogTitle>
                        <DialogDescription>
                            Their sales are deleted too, and profit figures change. To keep the history, set the status to “Kept” or “Written off” instead.
                        </DialogDescription>
                    </DialogHeader>
                    <DialogFooter>
                        <Button variant="outline" onClick={() => setDeleting(null)}>Cancel</Button>
                        <Button
                            variant="destructive"
                            disabled={isPending}
                            onClick={() => deleting && run(() => deleteItems(deleting), () => { setDeleting(null); setSelected(new Set()); })}
                        >
                            {isPending ? <Loader2 className="animate-spin" /> : null} Delete
                        </Button>
                    </DialogFooter>
                </DialogContent>
            </Dialog>
        </div>
    );
}

function EditItemDialog({ item, todayKey, onClose }: { item: ItemView; todayKey: string; onClose: () => void }) {
    const router = useRouter();
    const [isPending, startTransition] = useTransition();
    const [form, setForm] = useState({
        title: item.title,
        brand: item.brand ?? "",
        size: item.size ?? "",
        category: item.category ?? "",
        condition: item.condition ?? "",
        photoUrl: item.photoUrl ?? "",
        storageLocation: item.storageLocation ?? "",
        tags: item.tags.join(", "),
        notes: item.notes ?? "",
        estimatedValue: minorToInput(item.estimatedValue),
        allocatedCost: minorToInput(item.cost),
        acquiredAt: item.acquiredKey,
        vintedListingId: item.vintedListingId ?? "",
    });
    const set = (key: keyof typeof form) => (event: React.ChangeEvent<HTMLInputElement | HTMLTextAreaElement>) =>
        setForm((current) => ({ ...current, [key]: event.target.value }));

    const submit = (event: React.FormEvent) => {
        event.preventDefault();
        startTransition(async () => {
            const result = await updateItem(item.id, { ...form, vintedListingId: form.vintedListingId.trim() || null });
            if (!result.ok) {
                toast.error(result.message);
                return;
            }
            toast.success(result.message ?? "Saved.");
            onClose();
            router.refresh();
        });
    };

    return (
        <Dialog open onOpenChange={(open) => !open && onClose()}>
            <DialogContent className="max-h-[92dvh] overflow-y-auto sm:max-w-xl">
                <form onSubmit={submit} className="grid gap-4">
                    <DialogHeader>
                        <DialogTitle className="flex items-center gap-2">
                            {item.sku}
                            <Badge variant="outline" className={cn("h-5 px-1.5 text-[10px]", STATUS_BADGE[item.status])}>
                                {ITEM_STATUS_LABELS[item.status as ItemStatus] ?? item.status}
                            </Badge>
                        </DialogTitle>
                        <DialogDescription>
                            {item.sale
                                ? `Sold ${item.sale.soldKey} · ${formatMoney(item.sale.profit, item.currency, { signed: true })} profit`
                                : `Bought ${item.acquiredKey}`}
                        </DialogDescription>
                    </DialogHeader>
                    <Field label="Title">
                        <Input value={form.title} onChange={set("title")} required maxLength={300} />
                    </Field>
                    <div className="grid grid-cols-2 gap-3 sm:grid-cols-3">
                        <Field label="Brand"><Input value={form.brand} onChange={set("brand")} maxLength={100} /></Field>
                        <Field label="Size"><Input value={form.size} onChange={set("size")} maxLength={50} /></Field>
                        <Field label="Category"><Input value={form.category} onChange={set("category")} maxLength={100} /></Field>
                        <Field label="Condition"><Input value={form.condition} onChange={set("condition")} maxLength={100} /></Field>
                        <Field label="Storage"><Input value={form.storageLocation} onChange={set("storageLocation")} maxLength={100} /></Field>
                        <Field label="Bought on (date)"><Input type="date" value={form.acquiredAt} max={todayKey} onChange={set("acquiredAt")} /></Field>
                        <Field label="Cost"><MoneyInput currency={item.currency} value={form.allocatedCost} onChange={set("allocatedCost")} /></Field>
                        <Field label="Expected price"><MoneyInput currency={item.currency} value={form.estimatedValue} onChange={set("estimatedValue")} /></Field>
                        <Field label="Vinted listing ID" hint="Links sales from Your Listings">
                            <Input value={form.vintedListingId} onChange={set("vintedListingId")} inputMode="numeric" pattern="\d*" maxLength={19} />
                        </Field>
                    </div>
                    <Field label="Tags" hint="Separate with commas">
                        <Input value={form.tags} onChange={set("tags")} />
                    </Field>
                    <Field label="Photo URL">
                        <Input value={form.photoUrl} onChange={set("photoUrl")} type="url" />
                    </Field>
                    <Field label="Notes">
                        <textarea
                            value={form.notes}
                            onChange={set("notes")}
                            maxLength={2000}
                            rows={3}
                            className="border-input dark:bg-input/30 focus-visible:border-ring focus-visible:ring-ring/50 w-full rounded-md border bg-transparent px-3 py-2 text-sm shadow-xs outline-none focus-visible:ring-[3px]"
                        />
                    </Field>
                    {item.sourceUrl ? (
                        <a href={item.sourceUrl} target="_blank" rel="noopener noreferrer" className="text-primary text-sm hover:underline">
                            Open the listing you bought from
                        </a>
                    ) : null}
                    <DialogFooter>
                        <Button type="button" variant="outline" onClick={onClose}>Cancel</Button>
                        <Button type="submit" disabled={isPending}>
                            {isPending ? <Loader2 className="animate-spin" /> : null} Save
                        </Button>
                    </DialogFooter>
                </form>
            </DialogContent>
        </Dialog>
    );
}
