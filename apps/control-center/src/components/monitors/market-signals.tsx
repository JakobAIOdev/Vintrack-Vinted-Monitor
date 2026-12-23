"use client";

import {
    ChevronDown,
    Minus,
    TrendingDown,
    TrendingUp,
    TriangleAlert,
} from "lucide-react";
import { Popover } from "radix-ui";
import { cn } from "@/lib/utils";
import {
    formatMinor,
    marketComparison,
    riskSignalLabel,
    RISK_DISCLAIMER,
    type MarketSignalFields,
} from "@/lib/market-signals";

/**
 * One single-line badge per card. Everything else opens in a popover above the
 * feed, because growing the card would stretch its whole grid row.
 */
export function MarketSignals({ item }: { item: MarketSignalFields }) {
    const comparison = marketComparison(item);
    const risks = item.risk_signals ?? [];
    if (!comparison && risks.length === 0) return null;

    const hasRisk = risks.length > 0;
    const Icon = hasRisk
        ? TriangleAlert
        : !comparison?.isReliable || comparison.deltaPercent === 0
          ? Minus
          : comparison.deltaPercent < 0
            ? TrendingDown
            : TrendingUp;
    const label = comparison
        ? `${comparison.label}${hasRisk ? " · check first" : ""}`
        : risks.length === 1
          ? riskSignalLabel(risks[0])
          : `${risks.length} risk hints`;

    return (
        <Popover.Root>
            <Popover.Trigger asChild>
                <button
                    type="button"
                    className={cn(
                        "group mb-1 flex h-5.5 max-w-full items-center gap-1 self-start rounded-md border px-1.5 text-[11px] font-medium tabular-nums transition-colors",
                        hasRisk
                            ? "border-amber-200 bg-amber-50 text-amber-800 hover:border-amber-400 dark:border-amber-500/20 dark:bg-amber-500/10 dark:text-amber-300"
                            : comparison?.isDeal
                              ? "border-emerald-200 bg-emerald-50 text-emerald-700 hover:border-emerald-400 dark:border-emerald-500/20 dark:bg-emerald-500/10 dark:text-emerald-300"
                              : "border-border/60 bg-muted/40 text-muted-foreground hover:text-foreground",
                    )}
                >
                    <Icon className="h-3 w-3 shrink-0" />
                    <span className="truncate">{label}</span>
                    <ChevronDown className="h-3 w-3 shrink-0 transition-transform group-data-[state=open]:rotate-180" />
                </button>
            </Popover.Trigger>
            <Popover.Portal>
                <Popover.Content
                    data-testid="market-evidence"
                    aria-label="Market price details"
                    align="start"
                    sideOffset={6}
                    collisionPadding={12}
                    className="bg-card text-foreground data-[state=open]:animate-in data-[state=open]:fade-in-0 z-50 max-h-(--radix-popover-content-available-height) w-80 max-w-[calc(100vw-1.5rem)] overflow-y-auto rounded-xl border p-3 text-xs shadow-xl outline-none"
                >
                    {hasRisk && (
                        <div className="mb-3 rounded-lg bg-amber-50 p-2 text-amber-800 dark:bg-amber-500/10 dark:text-amber-300">
                            <ul className="space-y-0.5 font-medium">
                                {risks.map((risk) => (
                                    <li key={risk}>{riskSignalLabel(risk)}</li>
                                ))}
                            </ul>
                            <p className="mt-1 opacity-80">{RISK_DISCLAIMER}</p>
                        </div>
                    )}
                    {comparison && (
                        <p className="text-muted-foreground leading-relaxed">
                            {comparison.detail}
                        </p>
                    )}
                    {comparison && comparison.comparables.length > 0 && (
                        <ul className="mt-2 -mb-1">
                            {comparison.comparables.map((comparable) => (
                                <li key={comparable.id}>
                                    <a
                                        href={comparable.url}
                                        target="_blank"
                                        rel="noopener noreferrer"
                                        className="hover:bg-muted -mx-1 flex items-center gap-2 rounded-lg p-1"
                                    >
                                        {comparable.image_url ? (
                                            <img
                                                src={comparable.image_url}
                                                alt=""
                                                loading="lazy"
                                                decoding="async"
                                                className="bg-muted size-9 shrink-0 rounded-md object-cover"
                                            />
                                        ) : (
                                            <span className="bg-muted size-9 shrink-0 rounded-md" />
                                        )}
                                        <span className="min-w-0 flex-1">
                                            <span className="block truncate font-medium">
                                                {comparable.title}
                                            </span>
                                            {comparable.condition && (
                                                <span className="text-muted-foreground block truncate text-[11px]">
                                                    {comparable.condition}
                                                </span>
                                            )}
                                        </span>
                                        <span className="shrink-0 font-semibold tabular-nums">
                                            {formatMinor(
                                                comparable.price_minor,
                                                item.currency,
                                            )}
                                        </span>
                                    </a>
                                </li>
                            ))}
                        </ul>
                    )}
                </Popover.Content>
            </Popover.Portal>
        </Popover.Root>
    );
}
