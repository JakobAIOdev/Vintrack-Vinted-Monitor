"use client";

import { useEffect, useRef, useState, useTransition } from "react";
import Link from "next/link";
import { usePathname, useRouter, useSearchParams } from "next/navigation";
import { ArrowRight, Check, Link2, Loader2, PackagePlus, RefreshCw, ShoppingBag, Upload, X } from "lucide-react";
import { toast } from "sonner";
import { dismissSuggestion, linkListing } from "@/actions/finance";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { formatMoney } from "@/lib/finance/money";
import { PERIOD_LABELS, type PeriodPreset } from "@/lib/finance/periods";
import type { WardrobeSuggestion } from "@/lib/finance/wardrobe";
import { cn } from "@/lib/utils";
import { ItemThumb, NativeSelect } from "./fields";
import { useFinance } from "./finance-provider";
import type { SaleItem } from "./sale-dialog";

const PICKER_PRESETS: PeriodPreset[] = ["7d", "30d", "month", "last_month", "ytd", "all"];

export function PeriodPicker({
    preset,
    from,
    to,
    currency,
    currencies,
}: {
    preset: PeriodPreset;
    from: string;
    to: string;
    currency: string;
    currencies: string[];
}) {
    const router = useRouter();
    const pathname = usePathname();
    const searchParams = useSearchParams();
    const [customOpen, setCustomOpen] = useState(preset === "custom");
    const [customFrom, setCustomFrom] = useState(from);
    const [customTo, setCustomTo] = useState(to);

    const go = (patch: Record<string, string | null>) => {
        const params = new URLSearchParams(searchParams.toString());
        for (const [key, value] of Object.entries(patch)) {
            if (value === null) params.delete(key);
            else params.set(key, value);
        }
        router.push(`${pathname}?${params.toString()}`, { scroll: false });
    };

    return (
        <div className="flex flex-wrap items-center gap-2">
            <div role="group" aria-label="Period" className="border-border/70 bg-card flex flex-wrap gap-0.5 rounded-md border p-0.5">
                {[...PICKER_PRESETS, "custom" as const].map((option) => (
                    <button
                        key={option}
                        type="button"
                        aria-pressed={preset === option}
                        onClick={() => {
                            if (option === "custom") setCustomOpen(true);
                            else {
                                setCustomOpen(false);
                                go({ period: option, from: null, to: null });
                            }
                        }}
                        className={cn(
                            "focus-visible:ring-ring min-h-8 rounded px-2.5 py-1 text-[13px] font-medium transition-colors focus-visible:ring-2 focus-visible:outline-none",
                            preset === option
                                ? "bg-primary text-primary-foreground"
                                : "text-muted-foreground hover:bg-accent hover:text-foreground",
                        )}
                    >
                        {PERIOD_LABELS[option]}
                    </button>
                ))}
            </div>
            {customOpen ? (
                <form
                    className="flex flex-wrap items-center gap-2"
                    onSubmit={(event) => {
                        event.preventDefault();
                        go({ period: "custom", from: customFrom, to: customTo });
                    }}
                >
                    <Input type="date" aria-label="From" value={customFrom} onChange={(event) => setCustomFrom(event.target.value)} className="h-9 w-auto" />
                    <span className="text-muted-foreground text-sm">to</span>
                    <Input type="date" aria-label="To" value={customTo} onChange={(event) => setCustomTo(event.target.value)} className="h-9 w-auto" />
                    <Button type="submit" size="sm" variant="outline">Apply</Button>
                </form>
            ) : null}
            {currencies.length > 1 ? (
                <NativeSelect
                    aria-label="Currency"
                    value={currency}
                    onChange={(event) => go({ currency: event.target.value })}
                    className="h-9 w-auto"
                >
                    {currencies.map((entry) => (
                        <option key={entry}>{entry}</option>
                    ))}
                </NativeSelect>
            ) : null}
        </div>
    );
}

export function SellButton({ item, label = "Sell" }: { item: SaleItem; label?: string }) {
    const { openSale } = useFinance();
    return (
        <Button size="xs" variant="outline" onClick={() => openSale([item])}>
            {label}
        </Button>
    );
}

export function FinanceEmptyState({ wardrobeAvailable }: { wardrobeAvailable: boolean }) {
    const { openPurchase } = useFinance();
    const steps = [
        {
            icon: PackagePlus,
            title: "Add what you bought",
            body: "Paste a Vinted link or use “Add to finance” on any feed card. Bundles split their cost across items.",
            action: <Button size="sm" onClick={() => openPurchase()}>Add purchase</Button>,
        },
        {
            icon: Upload,
            title: "Bring your spreadsheet",
            body: "Import a CSV from Excel or Google Sheets. Vintrack recognises common German and English column names.",
            action: (
                <Button size="sm" variant="outline" asChild>
                    <Link href="/finance/reports#import">Import CSV</Link>
                </Button>
            ),
        },
        {
            icon: ShoppingBag,
            title: wardrobeAvailable ? "Let sales find you" : "Record sales",
            body: wardrobeAvailable
                ? "Link items to your Vinted listings. When a listing sells, Vintrack suggests the sale here."
                : "Mark items as sold and Vintrack works out profit, margin and return on cost.",
            action: (
                <Button size="sm" variant="outline" asChild>
                    <Link href="/finance/inventory">Open inventory</Link>
                </Button>
            ),
        },
    ];
    return (
        <div className="bg-card surface grid gap-6 rounded-xl border p-6 md:grid-cols-3">
            {steps.map((step, index) => (
                <div key={step.title} className="flex flex-col gap-2">
                    <span className="text-muted-foreground text-xs font-medium tabular-nums">Step {index + 1}</span>
                    <step.icon className="text-primary size-5" aria-hidden="true" />
                    <h2 className="font-semibold">{step.title}</h2>
                    <p className="text-muted-foreground flex-1 text-sm">{step.body}</p>
                    <div>{step.action}</div>
                </div>
            ))}
        </div>
    );
}

export type InboxItemView = {
    id: string;
    sku: string;
    title: string;
    photoUrl: string | null;
    cost: number;
    currency: string;
    itemExpenses: number;
};

export function WardrobeInbox({
    suggestions,
    items,
    fetchedAt,
    syncEnabled,
}: {
    suggestions: WardrobeSuggestion[];
    items: Record<string, InboxItemView>;
    fetchedAt: string | null;
    syncEnabled: boolean;
}) {
    const router = useRouter();
    const { openSale, openPurchase } = useFinance();
    const [syncing, setSyncing] = useState(false);
    const [isPending, startTransition] = useTransition();
    const [showAll, setShowAll] = useState(false);

    const sync = async () => {
        setSyncing(true);
        try {
            const response = await fetch("/api/finance/wardrobe-sync", {
                method: "POST",
                headers: { "Content-Type": "application/json" },
                body: JSON.stringify({ force: true }),
            });
            const data = await response.json().catch(() => null);
            if (!response.ok || !data?.ok) {
                toast.error(data?.error ?? "Could not read your Vinted listings.");
                return;
            }
            toast.success(data.skipped ? "Listings were checked a moment ago." : `Checked ${data.count} listings.`);
            router.refresh();
        } finally {
            setSyncing(false);
        }
    };

    const run = (action: () => Promise<{ ok: boolean; message?: string }>) =>
        startTransition(async () => {
            const result = await action();
            if (!result.ok) toast.error(result.message ?? "Something went wrong.");
            else router.refresh();
        });

    const visible = showAll ? suggestions : suggestions.slice(0, 4);
    const sales = suggestions.filter((entry) => entry.kind === "sale").length;

    return (
        <section className="bg-card surface rounded-xl border" aria-labelledby="wardrobe-inbox">
            <div className="flex flex-wrap items-center justify-between gap-2 border-b px-4 py-3">
                <div>
                    <h2 id="wardrobe-inbox" className="font-semibold">
                        {sales > 0 ? `${sales} sale${sales === 1 ? "" : "s"} spotted on Vinted` : "From your Vinted listings"}
                    </h2>
                    <p className="text-muted-foreground text-xs">
                        {fetchedAt
                            ? `Checked ${new Date(fetchedAt).toLocaleString("en-GB", { dateStyle: "medium", timeStyle: "short" })}`
                            : "Not checked yet"}
                        {syncEnabled ? " · checks again when you open Finance" : ""}
                    </p>
                </div>
                <Button size="sm" variant="outline" onClick={sync} disabled={syncing}>
                    {syncing ? <Loader2 className="animate-spin" /> : <RefreshCw />} Check now
                </Button>
            </div>
            {suggestions.length === 0 ? (
                <p className="text-muted-foreground px-4 py-6 text-sm">
                    Nothing to do. Linked listings that sell will show up here.
                </p>
            ) : (
                <ul className="divide-y">
                    {visible.map((suggestion) => {
                        const { listing } = suggestion;
                        const item = "itemId" in suggestion ? items[suggestion.itemId] : null;
                        const price = listing.priceMinor !== null && listing.currency
                            ? formatMoney(listing.priceMinor, listing.currency)
                            : null;
                        return (
                            <li key={`${suggestion.kind}-${listing.id}`} className="flex flex-wrap items-center gap-3 px-4 py-3 sm:flex-nowrap">
                                <ItemThumb src={listing.photoUrl} />
                                <div className="min-w-0 flex-1">
                                    <p className="truncate text-sm font-medium">{listing.title}</p>
                                    <p className="text-muted-foreground text-xs">
                                        {suggestion.kind === "sale"
                                            ? suggestion.confidence === "sold"
                                                ? `Sold on Vinted${price ? ` for ${price}` : ""}`
                                                : `Closed on Vinted${price ? ` at ${price}` : ""}. Sold, or taken down?`
                                            : suggestion.kind === "link"
                                              ? `Looks like ${item?.sku ?? "an item"} in your inventory`
                                              : `Listed${price ? ` for ${price}` : ""}, not in your inventory yet`}
                                    </p>
                                </div>
                                <div className="flex items-center gap-1.5">
                                    {suggestion.kind === "sale" && item ? (
                                        <Button
                                            size="sm"
                                            onClick={() =>
                                                openSale([item], {
                                                    salePrice: listing.priceMinor ?? undefined,
                                                    platform: "vinted",
                                                    vintedListingId: listing.id,
                                                })
                                            }
                                        >
                                            <Check /> Record sale
                                        </Button>
                                    ) : null}
                                    {suggestion.kind === "link" ? (
                                        <Button size="sm" variant="outline" disabled={isPending} onClick={() => run(() => linkListing(suggestion.itemId, listing.id))}>
                                            <Link2 /> Link
                                        </Button>
                                    ) : null}
                                    {suggestion.kind === "import" ? (
                                        <Button
                                            size="sm"
                                            variant="outline"
                                            onClick={() =>
                                                openPurchase({
                                                    title: listing.title,
                                                    brand: listing.brand ?? undefined,
                                                    size: listing.size ?? undefined,
                                                    photoUrl: listing.photoUrl ?? undefined,
                                                    vintedListingId: listing.id,
                                                    estimatedValue: listing.priceMinor ?? undefined,
                                                })
                                            }
                                        >
                                            <PackagePlus /> Add
                                        </Button>
                                    ) : null}
                                    <Button
                                        size="icon-sm"
                                        variant="ghost"
                                        aria-label="Hide this suggestion"
                                        title="Hide"
                                        disabled={isPending}
                                        onClick={() => run(() => dismissSuggestion(listing.id, suggestion.kind))}
                                    >
                                        <X />
                                    </Button>
                                </div>
                            </li>
                        );
                    })}
                </ul>
            )}
            {suggestions.length > 4 ? (
                <button
                    type="button"
                    onClick={() => setShowAll((value) => !value)}
                    className="text-muted-foreground hover:text-foreground flex w-full items-center justify-center gap-1 border-t py-2.5 text-xs font-medium"
                >
                    {showAll ? "Show fewer" : `Show all ${suggestions.length}`} <ArrowRight className="size-3" />
                </button>
            ) : null}
        </section>
    );
}

/** Refreshes the wardrobe snapshot in the background when it is stale. */
export function WardrobeAutoSync({ stale }: { stale: boolean }) {
    const router = useRouter();
    const started = useRef(false);
    useEffect(() => {
        if (!stale || started.current) return;
        started.current = true;
        fetch("/api/finance/wardrobe-sync", {
            method: "POST",
            headers: { "Content-Type": "application/json" },
            body: JSON.stringify({ force: false }),
        })
            .then((response) => response.json())
            .then((data) => {
                if (data?.ok && !data.skipped) router.refresh();
            })
            .catch(() => {});
    }, [stale, router]);
    return null;
}
