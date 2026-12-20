"use client";

import { useMemo, useState, useTransition } from "react";
import { useRouter } from "next/navigation";
import { ExternalLink, Loader2, Pencil, Receipt, Trash2 } from "lucide-react";
import { toast } from "sonner";
import { deletePurchase, updatePurchase } from "@/actions/finance";
import { SearchField } from "@/components/search-field";
import { Button } from "@/components/ui/button";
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
    FINANCE_CURRENCIES,
    FINANCE_PLATFORMS,
    PLATFORM_LABELS,
    type FinancePlatform,
} from "@/lib/finance/constants";
import { formatMoney, minorToInput, parseMoney } from "@/lib/finance/money";
import type { PurchaseView } from "@/lib/finance/queries.server";
import { Field, ItemThumb, MoneyInput, NativeSelect } from "./fields";
import { useFinance } from "./finance-provider";

export function PurchasesClient({ purchases, todayKey }: { purchases: PurchaseView[]; todayKey: string }) {
    const router = useRouter();
    const { openPurchase } = useFinance();
    const [isPending, startTransition] = useTransition();
    const [search, setSearch] = useState("");
    const [editing, setEditing] = useState<PurchaseView | null>(null);
    const [deleting, setDeleting] = useState<PurchaseView | null>(null);

    const filtered = useMemo(() => {
        const query = search.trim().toLowerCase();
        if (!query) return purchases;
        return purchases.filter((purchase) =>
            [purchase.seller, purchase.notes, ...purchase.items.flatMap((item) => [item.title, item.sku])]
                .filter(Boolean)
                .some((value) => (value as string).toLowerCase().includes(query)),
        );
    }, [purchases, search]);

    if (purchases.length === 0) {
        return (
            <div className="bg-card/80 flex flex-col items-center rounded-xl border border-dashed py-12 text-center">
                <Receipt className="text-muted-foreground/45 mb-3 size-9" aria-hidden="true" />
                <p className="font-medium">No purchases yet</p>
                <Button size="sm" className="mt-4" onClick={() => openPurchase()}>Add purchase</Button>
            </div>
        );
    }

    return (
        <div className="space-y-4">
            <SearchField value={search} onChange={setSearch} placeholder="Search item, SKU or seller" label="Search purchases" clearLabel="Clear search" className="sm:w-72" />
            <ul className="bg-card surface divide-y rounded-xl border">
                {filtered.map((purchase) => (
                    <li key={purchase.id} className="flex flex-wrap items-center gap-3 px-4 py-3 sm:flex-nowrap">
                        <div className="flex -space-x-3">
                            {purchase.items.slice(0, 3).map((item) => <ItemThumb key={item.id} src={item.photoUrl} className="ring-card ring-2" />)}
                        </div>
                        <div className="min-w-0 flex-1">
                            <p className="truncate text-sm font-medium">
                                {purchase.items[0]?.title ?? "Purchase"}
                                {purchase.items.length > 1 ? <span className="text-muted-foreground"> + {purchase.items.length - 1} more</span> : null}
                            </p>
                            <p className="text-muted-foreground text-xs">
                                {purchase.purchasedKey} · {PLATFORM_LABELS[purchase.platform as FinancePlatform] ?? purchase.platform}
                                {purchase.seller ? ` · ${purchase.seller}` : ""}
                                {purchase.items.length ? ` · ${purchase.items.filter((item) => item.status === "sold").length}/${purchase.items.length} sold` : ""}
                            </p>
                        </div>
                        <div className="text-right">
                            <p className="text-sm font-semibold tabular-nums">{formatMoney(purchase.total, purchase.currency)}</p>
                            {purchase.total !== purchase.itemCost ? (
                                <p className="text-muted-foreground text-[11px] tabular-nums">
                                    {formatMoney(purchase.itemCost, purchase.currency)} + fees & shipping
                                </p>
                            ) : null}
                        </div>
                        <div className="flex items-center">
                            {purchase.sourceUrl ? (
                                <Button size="icon-sm" variant="ghost" asChild>
                                    <a href={purchase.sourceUrl} target="_blank" rel="noopener noreferrer" aria-label="Open listing">
                                        <ExternalLink />
                                    </a>
                                </Button>
                            ) : null}
                            <Button size="icon-sm" variant="ghost" aria-label="Edit purchase" onClick={() => setEditing(purchase)}>
                                <Pencil />
                            </Button>
                            <Button size="icon-sm" variant="ghost" aria-label="Delete purchase" className="text-destructive" onClick={() => setDeleting(purchase)}>
                                <Trash2 />
                            </Button>
                        </div>
                    </li>
                ))}
                {filtered.length === 0 ? <li className="text-muted-foreground px-4 py-8 text-center text-sm">No purchases match.</li> : null}
            </ul>

            {editing ? <EditPurchaseDialog key={editing.id} purchase={editing} todayKey={todayKey} onClose={() => setEditing(null)} /> : null}

            <Dialog open={deleting !== null} onOpenChange={(open) => !open && setDeleting(null)}>
                <DialogContent className="sm:max-w-md">
                    <DialogHeader>
                        <DialogTitle>Delete this purchase?</DialogTitle>
                        <DialogDescription>
                            Its {deleting?.items.length === 1 ? "item" : `${deleting?.items.length} items`} and their sales are deleted with it.
                        </DialogDescription>
                    </DialogHeader>
                    <DialogFooter>
                        <Button variant="outline" onClick={() => setDeleting(null)}>Cancel</Button>
                        <Button
                            variant="destructive"
                            disabled={isPending}
                            onClick={() =>
                                deleting &&
                                startTransition(async () => {
                                    const result = await deletePurchase(deleting.id);
                                    if (!result.ok) {
                                        toast.error(result.message);
                                        return;
                                    }
                                    toast.success(result.message ?? "Deleted.");
                                    setDeleting(null);
                                    router.refresh();
                                })
                            }
                        >
                            {isPending ? <Loader2 className="animate-spin" /> : null} Delete
                        </Button>
                    </DialogFooter>
                </DialogContent>
            </Dialog>
        </div>
    );
}

function EditPurchaseDialog({ purchase, todayKey, onClose }: { purchase: PurchaseView; todayKey: string; onClose: () => void }) {
    const router = useRouter();
    const [isPending, startTransition] = useTransition();
    const [form, setForm] = useState({
        purchasedAt: purchase.purchasedKey,
        platform: purchase.platform,
        seller: purchase.seller ?? "",
        sourceUrl: purchase.sourceUrl ?? "",
        itemCost: minorToInput(purchase.itemCost),
        buyerFee: minorToInput(purchase.buyerFee),
        shippingCost: minorToInput(purchase.shippingCost),
        otherCost: minorToInput(purchase.otherCost),
        currency: purchase.currency,
        notes: purchase.notes ?? "",
    });
    const set = (key: keyof typeof form) => (event: React.ChangeEvent<HTMLInputElement | HTMLSelectElement>) =>
        setForm((current) => ({ ...current, [key]: event.target.value }));
    const total = [form.itemCost, form.buyerFee, form.shippingCost, form.otherCost].reduce((sum, value) => sum + (parseMoney(value) ?? 0), 0);

    return (
        <Dialog open onOpenChange={(open) => !open && onClose()}>
            <DialogContent className="sm:max-w-xl">
                <form
                    className="grid gap-4"
                    onSubmit={(event) => {
                        event.preventDefault();
                        startTransition(async () => {
                            const result = await updatePurchase(purchase.id, form);
                            if (!result.ok) {
                                toast.error(result.message);
                                return;
                            }
                            toast.success(result.message ?? "Saved.");
                            onClose();
                            router.refresh();
                        });
                    }}
                >
                    <DialogHeader>
                        <DialogTitle>Edit purchase</DialogTitle>
                        <DialogDescription>
                            {purchase.items.length > 1
                                ? "A new total is split across the items in the same proportions as before."
                                : "The item's cost follows the new total."}
                        </DialogDescription>
                    </DialogHeader>
                    <div className="grid grid-cols-2 gap-3">
                        <Field label="Date"><Input type="date" value={form.purchasedAt} max={todayKey} onChange={set("purchasedAt")} required /></Field>
                        <Field label="Bought on">
                            <NativeSelect value={form.platform} onChange={set("platform")}>
                                {FINANCE_PLATFORMS.map((entry) => <option key={entry} value={entry}>{PLATFORM_LABELS[entry]}</option>)}
                            </NativeSelect>
                        </Field>
                        <Field label="Seller"><Input value={form.seller} onChange={set("seller")} maxLength={200} /></Field>
                        <Field label="Currency">
                            <NativeSelect value={form.currency} onChange={set("currency")}>
                                {FINANCE_CURRENCIES.map((entry) => <option key={entry}>{entry}</option>)}
                            </NativeSelect>
                        </Field>
                        <Field label="Price paid"><MoneyInput currency={form.currency} value={form.itemCost} onChange={set("itemCost")} required /></Field>
                        <Field label="Buyer protection"><MoneyInput currency={form.currency} value={form.buyerFee} onChange={set("buyerFee")} /></Field>
                        <Field label="Shipping"><MoneyInput currency={form.currency} value={form.shippingCost} onChange={set("shippingCost")} /></Field>
                        <Field label="Other"><MoneyInput currency={form.currency} value={form.otherCost} onChange={set("otherCost")} /></Field>
                    </div>
                    <Field label="Listing link"><Input value={form.sourceUrl} onChange={set("sourceUrl")} type="url" /></Field>
                    <Field label="Notes"><Input value={form.notes} onChange={set("notes")} maxLength={2000} /></Field>
                    <DialogFooter className="items-center sm:justify-between">
                        <p className="text-sm">Total <span className="font-semibold tabular-nums">{formatMoney(total, form.currency)}</span></p>
                        <Button type="submit" disabled={isPending}>{isPending ? <Loader2 className="animate-spin" /> : null} Save</Button>
                    </DialogFooter>
                </form>
            </DialogContent>
        </Dialog>
    );
}
