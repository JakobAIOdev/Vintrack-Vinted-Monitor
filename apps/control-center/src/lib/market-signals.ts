// Display helpers for the worker's comparable-listing estimate and heuristic
// risk hints. The estimate describes current asking prices of listings the
// worker saw, not sold prices; risk hints are never a verdict on authenticity.

export type MarketComparable = {
    id: number;
    title: string;
    price_minor: number;
    condition?: string;
    url: string;
    image_url?: string;
};

export type MarketSignalFields = {
    price_minor?: number | null;
    currency?: string | null;
    market_median_minor?: number | null;
    market_p25_minor?: number | null;
    market_p75_minor?: number | null;
    market_sample_size?: number | null;
    market_confidence?: string | null;
    market_deal?: boolean | null;
    market_comparables?: MarketComparable[] | null;
    risk_signals?: string[] | null;
};

const RISK_SIGNAL_LABELS: Record<string, string> = {
    replica_keywords: "Title mentions replica terms",
    far_below_market: "Price far below comparable listings",
    new_seller_low_price: "New seller with a price well below market",
    implausible_price: "Price is too low for a genuine item of this brand",
    fraud_prone_low_price:
        "Low price for a product that is often faked or used for scams",
    disguised_brand:
        "Title breaks up the brand name, which is common for copies",
    mass_offer:
        "Many accounts keep posting this title, which is common for copies",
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
    const digits = Number.isInteger(amount) ? 0 : 2;
    const code = (currency || "").trim().toUpperCase();
    if (code) {
        try {
            return new Intl.NumberFormat(undefined, {
                style: "currency",
                currency: code,
                minimumFractionDigits: digits,
                maximumFractionDigits: digits,
            }).format(amount);
        } catch {
            // Unknown currency code: fall through to the plain format.
        }
    }
    return `${amount.toFixed(digits)}${code ? ` ${code}` : ""}`;
}

export type MarketComparison = {
    deltaPercent: number;
    isDeal: boolean;
    /** False when only similar items were found; then only a range is shown. */
    isReliable: boolean;
    label: string;
    detail: string;
    comparables: MarketComparable[];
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
    const isReliable = item.market_confidence === "high";
    const range =
        item.market_p25_minor && item.market_p75_minor
            ? `${formatMinor(item.market_p25_minor, item.currency)}–${formatMinor(item.market_p75_minor, item.currency)}`
            : formatMinor(median, item.currency);
    const note =
        "Prices are adjusted for condition and are asking prices, not sold prices.";
    const comparables = item.market_comparables ?? [];
    if (!isReliable) {
        return {
            deltaPercent,
            isDeal: false,
            isReliable,
            label: `Similar: ${range}`,
            detail: `Not enough listings of exactly this product. ${samples} similar items mostly ask ${range}. ${note}`,
            comparables,
        };
    }
    const label =
        deltaPercent <= -1
            ? `${-deltaPercent}% below market`
            : deltaPercent >= 1
              ? `${deltaPercent}% above market`
              : "At market price";
    return {
        deltaPercent,
        isDeal: item.market_deal === true && !item.risk_signals?.length,
        isReliable,
        label,
        detail: `The same product mostly asks ${range}, median ${formatMinor(median, item.currency)}. Based on ${samples} listings. ${note}`,
        comparables,
    };
}

/**
 * Applies a live update to an item already in the feed. An enrichment update
 * re-sends the estimate and may add a seller-based risk hint.
 */
export function mergeMarketSignals(
    existing: MarketSignalFields,
    update: MarketSignalFields,
): MarketSignalFields {
    // The estimate is one unit: never mix a new median with old comparables.
    const estimate = update.market_median_minor != null ? update : existing;
    return {
        price_minor: update.price_minor ?? existing.price_minor,
        currency: update.currency ?? existing.currency,
        market_median_minor: estimate.market_median_minor,
        market_p25_minor: estimate.market_p25_minor,
        market_p75_minor: estimate.market_p75_minor,
        market_sample_size: estimate.market_sample_size,
        market_confidence: estimate.market_confidence,
        market_deal: estimate.market_deal,
        market_comparables: estimate.market_comparables,
        // Hints add up: an update never proves that an earlier one was wrong.
        risk_signals:
            update.risk_signals && existing.risk_signals
                ? [
                      ...new Set([
                          ...existing.risk_signals,
                          ...update.risk_signals,
                      ]),
                  ]
                : (update.risk_signals ?? existing.risk_signals),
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
    market_confidence: true,
    market_deal: true,
    market_comparables: true,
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
            market_confidence: null,
            market_deal: false,
            market_comparables: null,
            risk_signals: [] as string[],
        };
    }
    const toNumber = (value: bigint | null) =>
        value === null ? null : Number(value);
    return {
        price_minor: toNumber(item.price_minor),
        market_median_minor: toNumber(item.market_median_minor),
        market_p25_minor: toNumber(item.market_p25_minor),
        market_p75_minor: toNumber(item.market_p75_minor),
    };
}
