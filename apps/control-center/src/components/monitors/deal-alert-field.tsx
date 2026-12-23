"use client";

import { useState } from "react";
import { useVintedAccount } from "@/components/account-provider";
import { Checkbox } from "@/components/ui/checkbox";
import { Label } from "@/components/ui/label";
import { Switch } from "@/components/ui/switch";
import { cn } from "@/lib/utils";
import {
    DEAL_ALERT_PRESETS,
    DEFAULT_DEAL_ALERT_PERCENT,
} from "@/lib/deal-alert";

export function DealAlertField({
    defaultPercent = null,
    defaultAlertWithoutEstimate = true,
}: {
    defaultPercent?: number | null;
    defaultAlertWithoutEstimate?: boolean;
}) {
    const { marketSignalsAvailable } = useVintedAccount();
    const [enabled, setEnabled] = useState(defaultPercent !== null);
    const [percent, setPercent] = useState(
        defaultPercent ?? DEFAULT_DEAL_ALERT_PERCENT,
    );
    const [withoutEstimate, setWithoutEstimate] = useState(
        defaultAlertWithoutEstimate,
    );
    // Keep a saved value that is not one of the presets selectable.
    const options = [...new Set([...DEAL_ALERT_PRESETS, percent])].sort(
        (a, b) => a - b,
    );
    if (!marketSignalsAvailable) return null;

    return (
        <div
            data-testid="deal-alert-field"
            className="border-border/80 bg-muted/30 rounded-lg border p-3"
        >
            <input
                type="hidden"
                name="min_deal_percent"
                value={enabled ? String(percent) : ""}
            />
            <input
                type="hidden"
                name="alert_without_estimate"
                value={withoutEstimate ? "true" : "false"}
            />
            <div className="flex items-center justify-between gap-4">
                <div className="space-y-0.5">
                    <Label htmlFor="deal-alerts" className="text-[13px]">
                        Only alert me about good prices
                    </Label>
                    <p className="text-muted-foreground text-[12px]">
                        Skip alerts for listings that are not clearly cheaper
                        than the same product elsewhere. They still appear in
                        your feed.
                    </p>
                </div>
                <Switch
                    id="deal-alerts"
                    checked={enabled}
                    onCheckedChange={setEnabled}
                />
            </div>
            {enabled && (
                <div className="mt-3 space-y-3">
                    <div
                        role="group"
                        aria-label="Minimum discount"
                        className="flex flex-wrap items-center gap-1.5"
                    >
                        {options.map((option) => (
                            <button
                                key={option}
                                type="button"
                                aria-pressed={percent === option}
                                onClick={() => setPercent(option)}
                                className={cn(
                                    "h-8 rounded-md border px-2.5 text-xs font-medium tabular-nums transition-colors",
                                    percent === option
                                        ? "border-foreground bg-foreground text-background"
                                        : "border-border bg-background text-muted-foreground hover:text-foreground",
                                )}
                            >
                                {option}%
                            </button>
                        ))}
                        <span className="text-muted-foreground text-[12px]">
                            or more below market
                        </span>
                    </div>
                    <div className="flex items-start gap-2">
                        <Checkbox
                            id="alert-without-estimate"
                            className="mt-0.5"
                            checked={withoutEstimate}
                            onCheckedChange={(checked) =>
                                setWithoutEstimate(checked === true)
                            }
                        />
                        <Label
                            htmlFor="alert-without-estimate"
                            className="block text-[12px] leading-relaxed font-normal"
                        >
                            Also alert me when no market price is known. Most
                            listings have none, so without this you will miss
                            many good ones.
                        </Label>
                    </div>
                    <p className="text-muted-foreground text-[12px]">
                        Saving this also turns on Market price and risk hints
                        for your account.
                    </p>
                </div>
            )}
        </div>
    );
}
