import { decimalStringToMinor } from "./money.ts";
import { isUnsoldItem } from "./metrics.ts";

// Compares the member's own Vinted listings with their inventory and proposes
// changes. Nothing is booked automatically: every suggestion needs a click.

export type WardrobeListing = {
    id: string;
    title: string;
    brand: string | null;
    size: string | null;
    url: string | null;
    photoUrl: string | null;
    priceMinor: number | null;
    currency: string | null;
    isClosed: boolean;
    isDraft: boolean;
    isHidden: boolean;
    isReserved: boolean;
    closingAction: string | null;
    viewCount: number;
    favouriteCount: number;
};

export type WardrobeInventoryItem = {
    id: string;
    title: string;
    status: string;
    vintedListingId: string | null;
    hasCountedSale: boolean;
};

export type WardrobeSuggestion =
    | {
          kind: "sale";
          /** "sold" when Vinted says so, "closed" when it only closed. */
          confidence: "sold" | "closed";
          listing: WardrobeListing;
          itemId: string;
          itemTitle: string;
      }
    | { kind: "import"; listing: WardrobeListing }
    | {
          kind: "link";
          listing: WardrobeListing;
          itemId: string;
          itemTitle: string;
      };

export type DismissalKey = `${string}:${WardrobeSuggestion["kind"]}`;

export function dismissalKey(listingId: string, kind: WardrobeSuggestion["kind"]): DismissalKey {
    return `${listingId}:${kind}`;
}

/** Shapes one wardrobe item from the vinted-service response. */
export function toWardrobeListing(raw: unknown): WardrobeListing | null {
    if (!raw || typeof raw !== "object") return null;
    const item = raw as Record<string, unknown>;
    const id = typeof item.id === "number" || typeof item.id === "string" ? String(item.id) : "";
    if (!/^\d{1,20}$/.test(id)) return null;
    const price = item.price as { amount?: unknown; currency_code?: unknown } | undefined;
    const photos = Array.isArray(item.photos) ? item.photos : [];
    const firstPhoto = photos[0] as { url?: unknown } | undefined;
    const text = (value: unknown, max: number) =>
        typeof value === "string" && value.trim() ? value.trim().slice(0, max) : null;
    return {
        id,
        title: text(item.title, 300) ?? `Vinted listing ${id}`,
        brand: text(item.brand, 100),
        size: text(item.size, 50),
        url: text(item.url, 1000),
        photoUrl: text(firstPhoto?.url, 1000),
        priceMinor: typeof price?.amount === "string" ? decimalStringToMinor(price.amount) : null,
        currency: text(price?.currency_code, 3),
        isClosed: item.is_closed === true,
        isDraft: item.is_draft === true,
        isHidden: item.is_hidden === true,
        isReserved: item.is_reserved === true,
        closingAction: text(item.item_closing_action, 40),
        viewCount: typeof item.view_count === "number" ? item.view_count : 0,
        favouriteCount: typeof item.favourite_count === "number" ? item.favourite_count : 0,
    };
}

export function normalizeTitle(title: string) {
    return title
        .toLowerCase()
        .normalize("NFKD")
        .replace(/[̀-ͯ]/g, "")
        .replace(/[^a-z0-9]+/g, " ")
        .trim();
}

export function matchWardrobe(input: {
    listings: readonly WardrobeListing[];
    items: readonly WardrobeInventoryItem[];
    dismissed: ReadonlySet<string>;
}): WardrobeSuggestion[] {
    const suggestions: WardrobeSuggestion[] = [];
    const byListing = new Map<string, WardrobeInventoryItem>();
    for (const item of input.items) {
        if (item.vintedListingId) byListing.set(item.vintedListingId, item);
    }
    const unlinkedByTitle = new Map<string, WardrobeInventoryItem[]>();
    for (const item of input.items) {
        if (item.vintedListingId || !isUnsoldItem(item.status)) continue;
        const key = normalizeTitle(item.title);
        if (!key) continue;
        unlinkedByTitle.set(key, [...(unlinkedByTitle.get(key) ?? []), item]);
    }
    const claimed = new Set<string>();
    const isDismissed = (listing: WardrobeListing, kind: WardrobeSuggestion["kind"]) =>
        input.dismissed.has(dismissalKey(listing.id, kind));

    for (const listing of input.listings) {
        if (listing.isDraft) continue;
        const linked = byListing.get(listing.id);
        if (linked) {
            if (listing.isClosed && !linked.hasCountedSale && !isDismissed(listing, "sale")) {
                suggestions.push({
                    kind: "sale",
                    confidence: listing.closingAction === "sold" ? "sold" : "closed",
                    listing,
                    itemId: linked.id,
                    itemTitle: linked.title,
                });
            }
            continue;
        }
        // Closed listings without an inventory item are history; offering to
        // import them would only add noise.
        if (listing.isClosed) continue;
        const candidates = (unlinkedByTitle.get(normalizeTitle(listing.title)) ?? []).filter(
            (item) => !claimed.has(item.id),
        );
        if (candidates.length === 1 && !isDismissed(listing, "link")) {
            claimed.add(candidates[0].id);
            suggestions.push({
                kind: "link",
                listing,
                itemId: candidates[0].id,
                itemTitle: candidates[0].title,
            });
            continue;
        }
        if (!isDismissed(listing, "import")) {
            suggestions.push({ kind: "import", listing });
        }
    }
    const order = { sale: 0, link: 1, import: 2 } as const;
    return suggestions.sort((a, b) => order[a.kind] - order[b.kind]);
}
