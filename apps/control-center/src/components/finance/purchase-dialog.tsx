"use client";

import { useEffect, useMemo, useRef, useState, useTransition } from "react";
import { useRouter } from "next/navigation";
import { Link2, Loader2, Plus, Trash2 } from "lucide-react";
import { toast } from "sonner";
import { createPurchase, lookupListing, type ItemDraftInput } from "@/actions/finance";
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
import { allocate } from "@/lib/finance/allocation";
import {
    FINANCE_CURRENCIES,
    FINANCE_PLATFORMS,
    PLATFORM_LABELS,
    type FinancePlatform,
} from "@/lib/finance/constants";
import { formatMoney, minorToInput, parseMoney } from "@/lib/finance/money";
import type { PurchasePrefill } from "@/lib/finance/prefill";
import { Field, ItemThumb, MoneyInput, NativeSelect, SegmentedControl } from "./fields";

type Draft = Required<Pick<ItemDraftInput, "title">> & {
    key: number;
    brand: string;
    size: string;
    condition: string;
    photoUrl: string;
    storageLocation: string;
    tags: string;
    estimatedValue: string;
    vintedListingId: string;
};

let draftKey = 0;
function emptyDraft(prefill?: PurchasePrefill): Draft {
    draftKey += 1;
    return {
        key: draftKey,
        title: prefill?.title ?? "",
        brand: prefill?.brand ?? "",
        size: prefill?.size ?? "",
        condition: prefill?.condition ?? "",
        photoUrl: prefill?.photoUrl ?? "",
        storageLocation: "",
        tags: "",
        estimatedValue: minorToInput(prefill?.estimatedValue),
        vintedListingId: prefill?.vintedListingId ?? "",
    };
}

export function PurchaseDialog({
    open,
    onOpenChange,
    prefill,
    baseCurrency,
    todayKey,
}: {
    open: boolean;
    onOpenChange: (open: boolean) => void;
    prefill: PurchasePrefill | null;
    baseCurrency: string;
    todayKey: string;
}) {
    const router = useRouter();
    const [isPending, startTransition] = useTransition();
    const [lookupPending, startLookup] = useTransition();
    // The parent remounts this dialog for every opening, so state starts
    // from the prefill each time.
    const [link, setLink] = useState(prefill?.sourceUrl ?? "");
    const [purchasedAt, setPurchasedAt] = useState(todayKey);
    const [platform, setPlatform] = useState<FinancePlatform>(prefill?.platform ?? "vinted");
    const [seller, setSeller] = useState("");
    const [currency, setCurrency] = useState<string>(prefill?.currency ?? baseCurrency);
    const [itemCost, setItemCost] = useState(minorToInput(prefill?.itemCost));
    const [buyerFee, setBuyerFee] = useState(minorToInput(prefill?.buyerFee));
    const [shippingCost, setShippingCost] = useState("");
    const [otherCost, setOtherCost] = useState("");
    const [notes, setNotes] = useState("");
    const [vintedItemId, setVintedItemId] = useState<string | null>(prefill?.vintedItemId ?? null);
    const [split, setSplit] = useState<"even" | "value">("even");
    const [drafts, setDrafts] = useState<Draft[]>(() => [emptyDraft(prefill ?? undefined)]);

    const applyPrefill = (value: PurchasePrefill) => {
        if (value.sourceUrl) setLink(value.sourceUrl);
        if (value.platform) setPlatform(value.platform);
        if (value.currency) setCurrency(value.currency);
        if (value.itemCost !== undefined) setItemCost(minorToInput(value.itemCost));
        if (value.buyerFee !== undefined) setBuyerFee(minorToInput(value.buyerFee));
        setVintedItemId(value.vintedItemId ?? null);
        setDrafts((current) => [
            { ...emptyDraft(value), key: current[0]?.key ?? emptyDraft().key },
            ...current.slice(1),
        ]);
    };

    const total = useMemo(
        () =>
            [itemCost, buyerFee, shippingCost, otherCost].reduce(
                (sum, value) => sum + (parseMoney(value) ?? 0),
                0,
            ),
        [itemCost, buyerFee, shippingCost, otherCost],
    );
    const shares = useMemo(
        () =>
            allocate(
                total,
                split === "value"
                    ? drafts.map((draft) => parseMoney(draft.estimatedValue) ?? 0)
                    : drafts.map(() => 1),
            ),
        [total, split, drafts],
    );

    const updateDraft = (key: number, patch: Partial<Draft>) =>
        setDrafts((current) => current.map((draft) => (draft.key === key ? { ...draft, ...patch } : draft)));

    const runLookup = () => {
        if (!link.trim()) return;
        startLookup(async () => {
            const result = await lookupListing(link);
            if (!result.ok) {
                toast.error(result.message);
                return;
            }
            if (result.data) applyPrefill(result.data);
            if (result.message) toast.success(result.message);
        });
    };

    // A link without details (e.g. from Checkout Links) is looked up once.
    const autoLookup = useRef(Boolean(prefill?.sourceUrl && !prefill.title));
    useEffect(() => {
        if (!autoLookup.current) return;
        autoLookup.current = false;
        runLookup();
        // Runs once on open; runLookup reads the initial link.
        // eslint-disable-next-line react-hooks/exhaustive-deps
    }, []);

    const submit = (event: React.FormEvent) => {
        event.preventDefault();
        startTransition(async () => {
            const result = await createPurchase({
                purchasedAt,
                platform,
                seller,
                sourceUrl: link,
                vintedItemId,
                itemCost,
                buyerFee,
                shippingCost,
                otherCost,
                currency,
                notes,
                split,
                items: drafts.map((draft) => ({
                    title: draft.title,
                    brand: draft.brand,
                    size: draft.size,
                    condition: draft.condition,
                    photoUrl: draft.photoUrl,
                    storageLocation: draft.storageLocation,
                    tags: draft.tags,
                    estimatedValue: draft.estimatedValue,
                    vintedListingId: draft.vintedListingId || null,
                })),
            });
            if (!result.ok) {
                toast.error(result.message);
                return;
            }
            toast.success(result.message ?? "Saved.");
            onOpenChange(false);
            router.refresh();
        });
    };

    const isBundle = drafts.length > 1;

    return (
        <Dialog open={open} onOpenChange={onOpenChange}>
            <DialogContent className="max-h-[92dvh] overflow-y-auto sm:max-w-2xl">
                <form onSubmit={submit} className="grid gap-5">
                    <DialogHeader>
                        <DialogTitle>{isBundle ? `Add bundle · ${drafts.length} items` : "Add purchase"}</DialogTitle>
                        <DialogDescription>
                            What you paid becomes the item&apos;s cost. A bundle splits it across its items.
                        </DialogDescription>
                    </DialogHeader>

                    <div className="flex gap-2">
                        <div className="relative min-w-0 flex-1">
                            <Link2 className="text-muted-foreground pointer-events-none absolute top-1/2 left-3 size-4 -translate-y-1/2" />
                            <Input
                                value={link}
                                onChange={(event) => setLink(event.target.value)}
                                onBlur={() => {
                                    if (link.includes("/items/") && !drafts[0].title) runLookup();
                                }}
                                placeholder="Paste a Vinted link to fill in the details (optional)"
                                aria-label="Listing link"
                                className="pl-9"
                            />
                        </div>
                        <Button type="button" variant="outline" onClick={runLookup} disabled={!link.trim() || lookupPending}>
                            {lookupPending ? <Loader2 className="animate-spin" /> : null}
                            Fill in
                        </Button>
                    </div>

                    <div className="grid gap-4">
                        {drafts.map((draft, index) => (
                            <div key={draft.key} className={isBundle ? "bg-muted/30 grid gap-3 rounded-lg border p-3" : "grid gap-3"}>
                                <div className="flex items-start gap-3">
                                    {draft.photoUrl ? <ItemThumb src={draft.photoUrl} className="size-14" /> : null}
                                    <Field label={isBundle ? `Item ${index + 1}` : "Item"} htmlFor={`title-${draft.key}`} className="flex-1">
                                        <Input
                                            id={`title-${draft.key}`}
                                            value={draft.title}
                                            onChange={(event) => updateDraft(draft.key, { title: event.target.value })}
                                            placeholder="e.g. Carhartt Detroit jacket"
                                            required
                                            maxLength={300}
                                            autoFocus={index === 0 && !draft.title}
                                        />
                                    </Field>
                                    {isBundle ? (
                                        <Button
                                            type="button"
                                            variant="ghost"
                                            size="icon-sm"
                                            className="mt-5"
                                            aria-label={`Remove item ${index + 1}`}
                                            onClick={() => setDrafts((current) => current.filter((entry) => entry.key !== draft.key))}
                                        >
                                            <Trash2 />
                                        </Button>
                                    ) : null}
                                </div>
                                <div className="grid grid-cols-2 gap-3 sm:grid-cols-4">
                                    <Field label="Brand">
                                        <Input value={draft.brand} maxLength={100} onChange={(event) => updateDraft(draft.key, { brand: event.target.value })} />
                                    </Field>
                                    <Field label="Size">
                                        <Input value={draft.size} maxLength={50} onChange={(event) => updateDraft(draft.key, { size: event.target.value })} />
                                    </Field>
                                    <Field label="Storage">
                                        <Input value={draft.storageLocation} maxLength={100} placeholder="Box A" onChange={(event) => updateDraft(draft.key, { storageLocation: event.target.value })} />
                                    </Field>
                                    <Field label="Expected price">
                                        <MoneyInput currency={currency} value={draft.estimatedValue} onChange={(event) => updateDraft(draft.key, { estimatedValue: event.target.value })} />
                                    </Field>
                                </div>
                                {isBundle ? (
                                    <p className="text-muted-foreground text-xs">
                                        Cost share <span className="text-foreground font-medium tabular-nums">{formatMoney(shares[index] ?? 0, currency)}</span>
                                    </p>
                                ) : (
                                    <Field label="Tags" hint="Separate with commas, e.g. winter, y2k">
                                        <Input value={draft.tags} onChange={(event) => updateDraft(draft.key, { tags: event.target.value })} />
                                    </Field>
                                )}
                            </div>
                        ))}
                        <div className="flex flex-wrap items-center justify-between gap-2">
                            <Button
                                type="button"
                                variant="outline"
                                size="sm"
                                disabled={drafts.length >= 50}
                                onClick={() => setDrafts((current) => [...current, emptyDraft()])}
                            >
                                <Plus /> {isBundle ? "Add item" : "Bought several items together"}
                            </Button>
                            {isBundle ? (
                                <SegmentedControl
                                    label="Split the cost"
                                    value={split}
                                    onChange={setSplit}
                                    options={[
                                        { value: "even", label: "Split evenly" },
                                        { value: "value", label: "By expected price" },
                                    ]}
                                />
                            ) : null}
                        </div>
                    </div>

                    <div className="grid gap-3 border-t pt-4">
                        <div className="grid grid-cols-2 gap-3 sm:grid-cols-4">
                            <Field label="Date" htmlFor="purchase-date">
                                <Input id="purchase-date" type="date" value={purchasedAt} max={todayKey} onChange={(event) => setPurchasedAt(event.target.value)} required />
                            </Field>
                            <Field label="Bought on">
                                <NativeSelect value={platform} onChange={(event) => setPlatform(event.target.value as FinancePlatform)}>
                                    {FINANCE_PLATFORMS.map((entry) => (
                                        <option key={entry} value={entry}>
                                            {PLATFORM_LABELS[entry]}
                                        </option>
                                    ))}
                                </NativeSelect>
                            </Field>
                            <Field label="Seller">
                                <Input value={seller} maxLength={200} onChange={(event) => setSeller(event.target.value)} />
                            </Field>
                            <Field label="Currency">
                                <NativeSelect value={currency} onChange={(event) => setCurrency(event.target.value)}>
                                    {FINANCE_CURRENCIES.map((entry) => (
                                        <option key={entry}>{entry}</option>
                                    ))}
                                </NativeSelect>
                            </Field>
                        </div>
                        <div className="grid grid-cols-2 gap-3 sm:grid-cols-4">
                            <Field label="Price paid">
                                <MoneyInput currency={currency} value={itemCost} onChange={(event) => setItemCost(event.target.value)} required />
                            </Field>
                            <Field label="Buyer protection">
                                <MoneyInput currency={currency} value={buyerFee} onChange={(event) => setBuyerFee(event.target.value)} />
                            </Field>
                            <Field label="Shipping">
                                <MoneyInput currency={currency} value={shippingCost} onChange={(event) => setShippingCost(event.target.value)} />
                            </Field>
                            <Field label="Other">
                                <MoneyInput currency={currency} value={otherCost} onChange={(event) => setOtherCost(event.target.value)} />
                            </Field>
                        </div>
                        <Field label="Notes">
                            <Input value={notes} maxLength={2000} onChange={(event) => setNotes(event.target.value)} />
                        </Field>
                    </div>

                    <DialogFooter className="items-center sm:justify-between">
                        <p className="text-sm">
                            Total cost <span className="font-semibold tabular-nums">{formatMoney(total, currency)}</span>
                        </p>
                        <Button type="submit" disabled={isPending}>
                            {isPending ? <Loader2 className="animate-spin" /> : null}
                            {isBundle ? `Add ${drafts.length} items` : "Add to inventory"}
                        </Button>
                    </DialogFooter>
                </form>
            </DialogContent>
        </Dialog>
    );
}
