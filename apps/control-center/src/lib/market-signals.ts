// Display helpers for the worker's comparable-listing estimate and heuristic
// risk hints. The estimate describes current asking prices of listings the
// monitor saw, not sold prices; risk hints are never a verdict on authenticity.

export type MarketSignalFields = {
    price_minor?: number | null;
    currency?: string | null;
    market_median_minor?: number | null;
    market_p25_minor?: number | null;
    market_p75_minor?: number | null;
    market_sample_size?: number | null;
    market_scope?: string | null;
    risk_signals?: string[] | null;
};

const RISK_SIGNAL_LABELS: Record<string, string> = {
    replica_keywords: "Title or description mentions replica terms",
    far_below_market: "Price far below comparable listings",
    new_seller_low_price: "New seller with a price well below market",
};

const MARKET_SCOPE_LABELS: Record<string, string> = {
    similar: "similar listings",
    brand: "listings of this brand",
    search: "listings in this search",
};

export const RISK_DISCLAIMER =
    "Heuristic hints, not a verdict on authenticity.";

export function riskSignalLabel(code: string) {
    return RISK_SIGNAL_LABELS[code] ?? code;
}

export function formatMinor(
    value: number,
    currency: string | null | undefined,
) {
    const amount = Math.max(0, value) / 100;
    const code = (currency || "").trim().toUpperCase();
    if (code) {
        try {
            return new Intl.NumberFormat(undefined, {
                style: "currency",
                currency: code,
            }).format(amount);
        } catch {
            // Unknown currency code: fall through to the plain format.
        }
    }
    return `${amount.toFixed(2)}${code ? ` ${code}` : ""}`;
}

export type MarketComparison = {
    deltaPercent: number;
    label: string;
    detail: string;
};

/** Returns the price-vs-median comparison, or null without an estimate. */
export function marketComparison(
    item: MarketSignalFields,
): MarketComparison | null {
    const price = Number(item.price_minor ?? 0);
    const median = Number(item.market_median_minor ?? 0);
    const samples = Number(item.market_sample_size ?? 0);
    if (!(price > 0) || !(median > 0) || !(samples > 0)) return null;

    const deltaPercent = Math.round(((price - median) / median) * 100);
    const label =
        deltaPercent <= -1
            ? `${-deltaPercent}% below market`
            : deltaPercent >= 1
              ? `${deltaPercent}% above market`
              : "At market price";
    const scope =
        MARKET_SCOPE_LABELS[item.market_scope ?? ""] ??
        MARKET_SCOPE_LABELS.search;
    const range =
        item.market_p25_minor && item.market_p75_minor
            ? `, typical ${formatMinor(item.market_p25_minor, item.currency)}–${formatMinor(item.market_p75_minor, item.currency)}`
            : "";
    const detail = `Median ${formatMinor(median, item.currency)}${range} across ${samples} ${scope} currently for sale. Asking prices, not sold prices.`;
    return { deltaPercent, label, detail };
}

/** Converts Prisma BigInt market columns to numbers for JSON responses. */
export function serializeMarketSignals(item: {
    price_minor: bigint | null;
    market_median_minor: bigint | null;
    market_p25_minor: bigint | null;
    market_p75_minor: bigint | null;
}) {
    const toNumber = (value: bigint | null) =>
        value === null ? null : Number(value);
    return {
        price_minor: toNumber(item.price_minor),
        market_median_minor: toNumber(item.market_median_minor),
        market_p25_minor: toNumber(item.market_p25_minor),
        market_p75_minor: toNumber(item.market_p75_minor),
    };
}

/** Prisma select for every market and risk column of `items`. */
export const marketSignalSelect = {
    price_minor: true,
    currency: true,
    market_median_minor: true,
    market_p25_minor: true,
    market_p75_minor: true,
    market_sample_size: true,
    market_scope: true,
    risk_signals: true,
} as const;

/**
 * Serializes the market columns for a response, or blanks them when the member
 * has the feature switched off, so items saved while it was on stay hidden.
 */
export function marketSignalsForResponse(
    item: {
        price_minor: bigint | null;
        market_median_minor: bigint | null;
        market_p25_minor: bigint | null;
        market_p75_minor: bigint | null;
    },
    enabled: boolean,
) {
    if (!enabled) {
        return {
            price_minor: null,
            currency: null,
            market_median_minor: null,
            market_p25_minor: null,
            market_p75_minor: null,
            market_sample_size: null,
            market_scope: null,
            risk_signals: [] as string[],
        };
    }
    return serializeMarketSignals(item);
}
