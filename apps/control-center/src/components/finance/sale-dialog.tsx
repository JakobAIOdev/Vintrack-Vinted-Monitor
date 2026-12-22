"use client";

import { useMemo, useState, useTransition } from "react";
import { useRouter } from "next/navigation";
import { Loader2 } from "lucide-react";
import { toast } from "sonner";
import { recordSale } from "@/actions/finance";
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
    FINANCE_PLATFORMS,
    PLATFORM_LABELS,
    type FinancePlatform,
} from "@/lib/finance/constants";
import { computeFee, type FeePresets } from "@/lib/finance/fees";
import { formatMoney, formatPercent, minorToInput, parseMoney } from "@/lib/finance/money";
import { cn } from "@/lib/utils";
import { Field, ItemThumb, MoneyInput, NativeSelect, SegmentedControl } from "./fields";

export type SaleItem = {
    id: string;
    sku: string;
    title: string;
    photoUrl: string | null;
    cost: number;
    currency: string;
    itemExpenses: number;
};

export type SalePrefill = {
    salePrice?: number;
    platform?: FinancePlatform;
    vintedListingId?: string;
};

export function SaleDialog({
    open,
    onOpenChange,
    items,
    prefill,
    feePresets,
    todayKey,
}: {
    open: boolean;
    onOpenChange: (open: boolean) => void;
    items: SaleItem[];
    prefill: SalePrefill | null;
    feePresets: FeePresets;
    todayKey: string;
}) {
    const router = useRouter();
    const [isPending, startTransition] = useTransition();
    const [soldAt, setSoldAt] = useState(todayKey);
    const [platform, setPlatform] = useState<FinancePlatform>(prefill?.platform ?? "vinted");
    const [salePrice, setSalePrice] = useState(minorToInput(prefill?.salePrice));
    const [shippingCharged, setShippingCharged] = useState("");
    const [feeInput, setFeeInput] = useState<string | null>(null);
    const [shippingCost, setShippingCost] = useState("");
    const [otherCost, setOtherCost] = useState("");
    const [buyer, setBuyer] = useState("");
    const [status, setStatus] = useState<"completed" | "pending">("completed");

    const currency = items[0]?.currency ?? "EUR";
    const cost = items.reduce((sum, item) => sum + item.cost + item.itemExpenses, 0);
    const price = parseMoney(salePrice) ?? 0;
    const charged = parseMoney(shippingCharged) ?? 0;
    const suggestedFee = computeFee(feePresets[platform], price + charged);
    // The fee follows the platform preset until the member types their own.
    const fee = feeInput === null ? suggestedFee : (parseMoney(feeInput) ?? 0);
    const preview = useMemo(() => {
        const revenue = price + charged;
        const profit = revenue - fee - (parseMoney(shippingCost) ?? 0) - (parseMoney(otherCost) ?? 0) - cost;
        return {
            revenue,
            profit,
            margin: revenue > 0 ? profit / revenue : null,
            roi: cost > 0 ? profit / cost : null,
        };
    }, [price, charged, fee, shippingCost, otherCost, cost]);

    const submit = (event: React.FormEvent) => {
        event.preventDefault();
        startTransition(async () => {
            const result = await recordSale({
                itemIds: items.map((item) => item.id),
                soldAt,
                platform,
                salePrice,
                shippingCharged,
                platformFee: minorToInput(fee),
                shippingCost,
                otherCost,
                buyer,
                status,
                vintedListingId: prefill?.vintedListingId ?? null,
            });
            if (!result.ok) {
                toast.error(result.message);
                return;
            }
            toast.success(
                preview.profit >= 0
                    ? `Sold! ${formatMoney(preview.profit, currency, { signed: true })} profit.`
                    : `Sale recorded at ${formatMoney(preview.profit, currency)}.`,
            );
            onOpenChange(false);
            router.refresh();
        });
    };

    const positive = preview.profit >= 0;

    return (
        <Dialog open={open} onOpenChange={onOpenChange}>
            <DialogContent className="max-h-[92dvh] overflow-y-auto sm:max-w-xl">
                <form onSubmit={submit} className="grid gap-5">
                    <DialogHeader>
                        <DialogTitle>{items.length > 1 ? `Sell ${items.length} items together` : "Mark as sold"}</DialogTitle>
                        <DialogDescription>
                            {items.length > 1
                                ? "One sale for several items. The amounts are split across them by expected price or cost."
                                : "Enter what the buyer paid and what the sale cost you."}
                        </DialogDescription>
                    </DialogHeader>

                    <ul className="grid max-h-40 gap-2 overflow-y-auto">
                        {items.map((item) => (
                            <li key={item.id} className="flex items-center gap-3 text-sm">
                                <ItemThumb src={item.photoUrl} />
                                <span className="min-w-0 flex-1">
                                    <span className="block truncate font-medium">{item.title}</span>
                                    <span className="text-muted-foreground text-xs">{item.sku}</span>
                                </span>
                                <span className="text-muted-foreground text-xs tabular-nums">
                                    cost {formatMoney(item.cost + item.itemExpenses, currency)}
                                </span>
                            </li>
                        ))}
                    </ul>

                    <div className="grid grid-cols-2 gap-3">
                        <Field label="Sold on">
                            <NativeSelect
                                value={platform}
                                onChange={(event) => setPlatform(event.target.value as FinancePlatform)}
                            >
                                {FINANCE_PLATFORMS.map((entry) => (
                                    <option key={entry} value={entry}>
                                        {PLATFORM_LABELS[entry]}
                                    </option>
                                ))}
                            </NativeSelect>
                        </Field>
                        <Field label="Date" htmlFor="sale-date">
                            <Input id="sale-date" type="date" value={soldAt} max={todayKey} onChange={(event) => setSoldAt(event.target.value)} required />
                        </Field>
                        <Field label="Sale price" htmlFor="sale-price">
                            <MoneyInput id="sale-price" currency={currency} value={salePrice} onChange={(event) => setSalePrice(event.target.value)} required autoFocus />
                        </Field>
                        <Field label="Shipping paid to you" hint="Leave empty when the buyer pays the carrier, as on Vinted.">
                            <MoneyInput currency={currency} value={shippingCharged} onChange={(event) => setShippingCharged(event.target.value)} />
                        </Field>
                        <Field
                            label="Platform fee"
                            hint={feeInput === null ? `From your ${PLATFORM_LABELS[platform]} fee setting` : (
                                <button type="button" className="underline underline-offset-2" onClick={() => setFeeInput(null)}>
                                    Use fee setting ({formatMoney(suggestedFee, currency)})
                                </button>
                            )}
                        >
                            <MoneyInput
                                currency={currency}
                                value={feeInput ?? minorToInput(suggestedFee)}
                                onChange={(event) => setFeeInput(event.target.value)}
                            />
                        </Field>
                        <Field label="Your shipping cost">
                            <MoneyInput currency={currency} value={shippingCost} onChange={(event) => setShippingCost(event.target.value)} />
                        </Field>
                        <Field label="Packaging & other">
                            <MoneyInput currency={currency} value={otherCost} onChange={(event) => setOtherCost(event.target.value)} />
                        </Field>
                        <Field label="Buyer">
                            <Input value={buyer} maxLength={200} onChange={(event) => setBuyer(event.target.value)} />
                        </Field>
                    </div>

                    <SegmentedControl
                        label="Payout"
                        value={status}
                        onChange={setStatus}
                        options={[
                            { value: "completed", label: "Paid out" },
                            { value: "pending", label: "Awaiting payout" },
                        ]}
                        className="self-start"
                    />

                    <div
                        aria-live="polite"
                        className={cn(
                            "grid grid-cols-3 gap-3 rounded-lg border p-3",
                            positive
                                ? "border-emerald-200 bg-emerald-50/60 dark:border-emerald-500/20 dark:bg-emerald-500/5"
                                : "border-rose-200 bg-rose-50/60 dark:border-rose-500/20 dark:bg-rose-500/5",
                        )}
                    >
                        <div>
                            <p className="text-muted-foreground text-xs">Profit</p>
                            <p
                                className={cn(
                                    "text-xl font-semibold tabular-nums",
                                    positive ? "text-emerald-700 dark:text-emerald-400" : "text-rose-700 dark:text-rose-400",
                                )}
                            >
                                {formatMoney(preview.profit, currency, { signed: true })}
                            </p>
                        </div>
                        <div>
                            <p className="text-muted-foreground text-xs">Margin</p>
                            <p className="text-lg font-medium tabular-nums">{formatPercent(preview.margin)}</p>
                        </div>
                        <div>
                            <p className="text-muted-foreground text-xs">Return on cost</p>
                            <p className="text-lg font-medium tabular-nums">{formatPercent(preview.roi)}</p>
                        </div>
                    </div>

                    <DialogFooter>
                        <Button type="button" variant="outline" onClick={() => onOpenChange(false)}>
                            Cancel
                        </Button>
                        <Button type="submit" disabled={isPending || !salePrice}>
                            {isPending ? <Loader2 className="animate-spin" /> : null}
                            Record sale
                        </Button>
                    </DialogFooter>
                </form>
            </DialogContent>
        </Dialog>
    );
}
