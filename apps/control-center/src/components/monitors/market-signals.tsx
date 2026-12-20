import { TrendingDown, TrendingUp, Minus, TriangleAlert } from "lucide-react";
import { cn } from "@/lib/utils";
import {
    marketComparison,
    riskSignalLabel,
    RISK_DISCLAIMER,
    type MarketSignalFields,
} from "@/lib/market-signals";

// A listing counts as a deal from 10 % below the median of comparable offers.
const DEAL_THRESHOLD_PERCENT = -10;

export function MarketSignals({ item }: { item: MarketSignalFields }) {
    const comparison = marketComparison(item);
    const risks = item.risk_signals ?? [];
    if (!comparison && risks.length === 0) return null;

    const riskText = `${risks.map(riskSignalLabel).join(". ")}. ${RISK_DISCLAIMER}`;
    const isDeal =
        comparison !== null &&
        comparison.deltaPercent <= DEAL_THRESHOLD_PERCENT;
    const TrendIcon =
        comparison === null || comparison.deltaPercent === 0
            ? Minus
            : comparison.deltaPercent < 0
              ? TrendingDown
              : TrendingUp;

    return (
        <div className="mb-1 flex flex-wrap items-center gap-1.5">
            {comparison && (
                <span
                    className={cn(
                        "flex h-5.5 items-center gap-1 rounded-md border px-1.5 text-[11px] font-medium tabular-nums",
                        isDeal
                            ? "border-emerald-200 bg-emerald-50 text-emerald-700 dark:border-emerald-500/20 dark:bg-emerald-500/10 dark:text-emerald-300"
                            : "border-border/60 bg-muted/40 text-muted-foreground",
                    )}
                    title={comparison.detail}
                    aria-label={`${comparison.label}. ${comparison.detail}`}
                >
                    <TrendIcon className="h-3 w-3 shrink-0" />
                    {comparison.label}
                </span>
            )}
            {risks.length > 0 && (
                <span
                    className="flex h-5.5 items-center gap-1 rounded-md border border-amber-200 bg-amber-50 px-1.5 text-[11px] font-medium text-amber-800 dark:border-amber-500/20 dark:bg-amber-500/10 dark:text-amber-300"
                    title={riskText}
                    aria-label={`Risk hints: ${riskText}`}
                >
                    <TriangleAlert className="h-3 w-3 shrink-0" />
                    {risks.length === 1
                        ? riskSignalLabel(risks[0])
                        : `${risks.length} risk hints`}
                </span>
            )}
        </div>
    );
}
