"use client";

import { useState } from "react";
import { formatMoney } from "@/lib/finance/money";
import type { BucketSize } from "@/lib/finance/periods";
import { cn } from "@/lib/utils";

type Point = { key: string; revenue: number; profit: number };

function bucketLabel(key: string, bucket: BucketSize, long = false) {
    const date = new Date(`${key}T12:00:00Z`);
    if (bucket === "month") {
        return date.toLocaleDateString("en-GB", { month: long ? "long" : "short", year: long ? "numeric" : "2-digit", timeZone: "UTC" });
    }
    const label = date.toLocaleDateString("en-GB", { day: "numeric", month: "short", timeZone: "UTC" });
    return bucket === "week" && long ? `Week of ${label}` : label;
}

/**
 * Revenue as a pale bar with profit drawn over it; a loss hangs below the
 * baseline in red. Hover or focus a column for its numbers.
 */
export function ProfitChart({
    points,
    bucket,
    currency,
}: {
    points: Point[];
    bucket: BucketSize;
    currency: string;
}) {
    const [active, setActive] = useState<number | null>(null);
    const max = Math.max(1, ...points.map((point) => Math.max(point.revenue, point.profit)));
    const min = Math.min(0, ...points.map((point) => point.profit));
    const range = max - min;
    const zero = (max / range) * 100;
    const labelEvery = Math.max(1, Math.ceil(points.length / 8));
    const shown = active === null ? null : points[active];
    const empty = points.every((point) => point.revenue === 0 && point.profit === 0);

    return (
        <div className="grid gap-2">
            <div className="flex h-5 items-center justify-between text-xs">
                {shown ? (
                    <p className="tabular-nums">
                        <span className="font-medium">{bucketLabel(shown.key, bucket, true)}</span>
                        <span className="text-muted-foreground"> · revenue </span>
                        {formatMoney(shown.revenue, currency)}
                        <span className="text-muted-foreground"> · profit </span>
                        <span className={shown.profit < 0 ? "text-rose-600 dark:text-rose-400" : "text-emerald-700 dark:text-emerald-400"}>
                            {formatMoney(shown.profit, currency, { signed: true })}
                        </span>
                    </p>
                ) : (
                    <p className="text-muted-foreground flex items-center gap-3">
                        <span className="flex items-center gap-1.5"><span className="bg-primary/15 size-2.5 rounded-sm" /> Revenue</span>
                        <span className="flex items-center gap-1.5"><span className="size-2.5 rounded-sm bg-emerald-500" /> Profit</span>
                    </p>
                )}
                <p className="text-muted-foreground tabular-nums">{formatMoney(max, currency, { compact: true })}</p>
            </div>
            <div
                className="relative h-44 w-full"
                role="img"
                aria-label={`Revenue and profit per ${bucket}`}
                onMouseLeave={() => setActive(null)}
            >
                <div className="border-border absolute inset-x-0 border-t" style={{ top: `${zero}%` }} />
                <div className="absolute inset-0 flex items-stretch gap-[2px]">
                    {points.map((point, index) => {
                        const revenueHeight = (point.revenue / range) * 100;
                        const profitHeight = (Math.abs(point.profit) / range) * 100;
                        return (
                            <button
                                key={point.key}
                                type="button"
                                tabIndex={empty ? -1 : 0}
                                aria-label={`${bucketLabel(point.key, bucket, true)}: revenue ${formatMoney(point.revenue, currency)}, profit ${formatMoney(point.profit, currency)}`}
                                onMouseEnter={() => setActive(index)}
                                onFocus={() => setActive(index)}
                                onBlur={() => setActive(null)}
                                className={cn(
                                    "relative min-w-0 flex-1 rounded-sm outline-none focus-visible:ring-2 focus-visible:ring-ring",
                                    active === index && "bg-muted/70",
                                )}
                            >
                                <span
                                    className="bg-primary/15 absolute inset-x-[12%] rounded-t-sm"
                                    style={{ bottom: `${100 - zero}%`, height: `${revenueHeight}%` }}
                                />
                                {point.profit >= 0 ? (
                                    <span
                                        className="absolute inset-x-[28%] rounded-t-sm bg-emerald-500"
                                        style={{ bottom: `${100 - zero}%`, height: `${profitHeight}%` }}
                                    />
                                ) : (
                                    <span
                                        className="absolute inset-x-[28%] rounded-b-sm bg-rose-500"
                                        style={{ top: `${zero}%`, height: `${profitHeight}%` }}
                                    />
                                )}
                            </button>
                        );
                    })}
                </div>
                {empty ? (
                    <p className="text-muted-foreground absolute inset-0 grid place-items-center text-sm">
                        No sales in this period yet.
                    </p>
                ) : null}
            </div>
            <div className="text-muted-foreground flex gap-[2px] text-[10px] tabular-nums" aria-hidden="true">
                {points.map((point, index) => (
                    <span key={point.key} className="min-w-0 flex-1 overflow-visible text-center whitespace-nowrap">
                        {index % labelEvery === 0 ? bucketLabel(point.key, bucket) : ""}
                    </span>
                ))}
            </div>
        </div>
    );
}
