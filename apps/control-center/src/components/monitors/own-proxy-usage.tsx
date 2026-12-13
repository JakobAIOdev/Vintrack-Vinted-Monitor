import { InfinityIcon } from "lucide-react";

export type OwnProxyUsage = { activeCount: number; activeLimit: number | null };

export function ProxyUsageCount({ activeCount, activeLimit }: OwnProxyUsage) {
    return (
        <span className="whitespace-nowrap">
            {activeCount} /{" "}
            {activeLimit ?? (
                <span title="Unlimited">
                    <span className="max-sm:sr-only">Unlimited</span>
                    <InfinityIcon
                        aria-hidden="true"
                        className="inline size-3.5 sm:hidden"
                    />
                </span>
            )}
            <span className="sr-only"> active</span>
        </span>
    );
}

export function OwnProxyUsageSummary({
    usage,
    appearance = "card",
}: {
    usage: OwnProxyUsage;
    appearance?: "card" | "inline";
}) {
    const limitReached =
        usage.activeLimit !== null && usage.activeCount >= usage.activeLimit;

    if (appearance === "inline") {
        return (
            <div
                className={`flex min-w-0 flex-wrap items-center gap-1 text-xs ${
                    limitReached
                        ? "text-amber-700 dark:text-amber-300"
                        : "text-muted-foreground"
                }`}
            >
                <span>Own proxies:</span>
                <ProxyUsageCount {...usage} />
                {limitReached ? (
                    <span className="text-xs">
                        · Limit reached. New own proxy monitors are saved
                        paused.
                    </span>
                ) : null}
            </div>
        );
    }

    return (
        <div className="border-border/60 bg-card rounded-lg border px-4 py-3 text-sm">
            <span className="font-medium">Own proxies: </span>
            {usage.activeCount} / {usage.activeLimit ?? "Unlimited"} active
            {limitReached ? (
                <p className="text-muted-foreground mt-1 text-xs">
                    Limit reached. New own proxy monitors are saved paused.
                    Pause another own proxy monitor to free a slot.
                </p>
            ) : null}
        </div>
    );
}
