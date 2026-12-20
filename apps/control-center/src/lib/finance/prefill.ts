import { isFinanceCurrency, type FinanceCurrency } from "./constants.ts";
import { parseMoney } from "./money.ts";

// Data a "Bought it" button hands to the purchase dialog. It travels in the
// URL, so it is re-validated on arrival and once more by the server action.

export type PurchasePrefill = {
    title?: string;
    brand?: string;
    size?: string;
    condition?: string;
    photoUrl?: string;
    sourceUrl?: string;
    vintedItemId?: string;
    vintedListingId?: string;
    /** What the item itself cost, in minor units. */
    itemCost?: number;
    /** Buyer protection and similar fees on top. */
    buyerFee?: number;
    estimatedValue?: number;
    currency?: FinanceCurrency;
    platform?: "vinted";
};

/** Reads "12.5 EUR", "12,50 €" or "12.5" into minor units and a currency. */
export function parseListingPrice(value: string | null | undefined) {
    if (!value) return { minor: null, currency: null };
    const code = /\b([A-Z]{3})\b/.exec(value)?.[1] ?? (value.includes("€") ? "EUR" : value.includes("£") ? "GBP" : null);
    const number = value.replace(/[A-Z]{3}|[€£$]/g, "").trim();
    const minor = /^\d+(\.\d{1,2})?$/.test(number)
        ? Math.round(Number(number) * 100)
        : parseMoney(number);
    return {
        minor,
        currency: code && isFinanceCurrency(code) ? code : null,
    };
}

function cleanText(value: unknown, max: number) {
    return typeof value === "string" && value.trim() ? value.trim().slice(0, max) : undefined;
}

function cleanUrl(value: unknown) {
    const text = cleanText(value, 1000);
    if (!text) return undefined;
    try {
        const url = new URL(text);
        return url.protocol === "https:" ? url.toString() : undefined;
    } catch {
        return undefined;
    }
}

function cleanAmount(value: unknown) {
    return typeof value === "number" && Number.isSafeInteger(value) && value >= 0 && value <= 100_000_000
        ? value
        : undefined;
}

function cleanId(value: unknown) {
    const text = typeof value === "number" ? String(value) : value;
    return typeof text === "string" && /^\d{1,19}$/.test(text) ? text : undefined;
}

export function sanitizePrefill(raw: unknown): PurchasePrefill {
    if (!raw || typeof raw !== "object") return {};
    const value = raw as Record<string, unknown>;
    const prefill: PurchasePrefill = {
        title: cleanText(value.title, 300),
        brand: cleanText(value.brand, 100),
        size: cleanText(value.size, 50),
        condition: cleanText(value.condition, 100),
        photoUrl: cleanUrl(value.photoUrl),
        sourceUrl: cleanUrl(value.sourceUrl),
        vintedItemId: cleanId(value.vintedItemId),
        vintedListingId: cleanId(value.vintedListingId),
        itemCost: cleanAmount(value.itemCost),
        buyerFee: cleanAmount(value.buyerFee),
        estimatedValue: cleanAmount(value.estimatedValue),
        currency: isFinanceCurrency(value.currency) ? value.currency : undefined,
        platform: value.platform === "vinted" ? "vinted" : undefined,
    };
    return Object.fromEntries(
        Object.entries(prefill).filter(([, entry]) => entry !== undefined),
    ) as PurchasePrefill;
}

function toBase64Url(text: string) {
    const bytes = new TextEncoder().encode(text);
    let binary = "";
    for (const byte of bytes) binary += String.fromCharCode(byte);
    return btoa(binary).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "");
}

function fromBase64Url(value: string) {
    const binary = atob(value.replace(/-/g, "+").replace(/_/g, "/"));
    return new TextDecoder().decode(Uint8Array.from(binary, (char) => char.charCodeAt(0)));
}

export function encodePrefill(prefill: PurchasePrefill) {
    return toBase64Url(JSON.stringify(sanitizePrefill(prefill)));
}

export function decodePrefill(value: string | null | undefined): PurchasePrefill | null {
    if (!value || value.length > 6000) return null;
    try {
        return sanitizePrefill(JSON.parse(fromBase64Url(value)));
    } catch {
        return null;
    }
}

export function purchaseHref(prefill: PurchasePrefill) {
    return `/finance/inventory?buy=${encodePrefill(prefill)}`;
}

/** Prefill from a monitor match or a liked item. */
export function prefillFromListing(listing: {
    id: string | number;
    title?: string | null;
    brand?: string | null;
    size?: string | null;
    condition?: string | null;
    url?: string | null;
    imageUrl?: string | null;
    price?: string | null;
    totalPrice?: string | null;
}): PurchasePrefill {
    const price = parseListingPrice(listing.price);
    const total = parseListingPrice(listing.totalPrice);
    const fee =
        price.minor !== null && total.minor !== null && total.minor > price.minor
            ? total.minor - price.minor
            : undefined;
    return sanitizePrefill({
        title: listing.title,
        brand: listing.brand,
        size: listing.size,
        condition: listing.condition,
        photoUrl: listing.imageUrl,
        sourceUrl: listing.url,
        vintedItemId: String(listing.id),
        itemCost: price.minor ?? undefined,
        buyerFee: fee,
        currency: price.currency ?? total.currency ?? undefined,
        platform: "vinted",
    });
}
