import "server-only";

import type { Prisma } from "@prisma/client";
import { db } from "@/lib/db";
import {
    isFinanceCurrency,
    type FinanceCurrency,
} from "@/lib/finance/constants";
import { normalizeFeePresets, type FeePresets } from "@/lib/finance/fees";
import { dayKey } from "@/lib/finance/periods";
import {
    toWardrobeListing,
    type WardrobeListing,
} from "@/lib/finance/wardrobe";

export type FinanceSettingsView = {
    baseCurrency: FinanceCurrency;
    timeZone: string;
    feePresets: FeePresets;
    monthlyGoal: number | null;
    staleDays: number;
    wardrobeSyncEnabled: boolean;
    lastWardrobeSyncAt: string | null;
};

export const DEFAULT_TIME_ZONE = "Europe/Berlin";

export function isValidTimeZone(value: string) {
    if (!value || value.length > 64) return false;
    try {
        new Intl.DateTimeFormat("en", { timeZone: value });
        return true;
    } catch {
        return false;
    }
}

export async function getFinanceSettings(
    userId: string,
): Promise<FinanceSettingsView> {
    const row = await db.finance_settings.findUnique({
        where: { user_id: userId },
        select: {
            base_currency: true,
            time_zone: true,
            fee_presets: true,
            monthly_goal: true,
            stale_days: true,
            wardrobe_sync_enabled: true,
            last_wardrobe_sync_at: true,
        },
    });
    return {
        baseCurrency:
            row && isFinanceCurrency(row.base_currency)
                ? row.base_currency
                : "EUR",
        timeZone:
            row && isValidTimeZone(row.time_zone)
                ? row.time_zone
                : DEFAULT_TIME_ZONE,
        feePresets: normalizeFeePresets(row?.fee_presets),
        monthlyGoal: row?.monthly_goal ?? null,
        staleDays: row?.stale_days ?? 60,
        wardrobeSyncEnabled: row?.wardrobe_sync_enabled ?? true,
        lastWardrobeSyncAt: row?.last_wardrobe_sync_at?.toISOString() ?? null,
    };
}

/** The background check reads the wardrobe at most every 15 minutes. */
export const WARDROBE_AUTO_INTERVAL_MS = 15 * 60_000;

export function isWardrobeStale(lastSyncAt: string | null) {
    return !lastSyncAt || Date.now() - Date.parse(lastSyncAt) > WARDROBE_AUTO_INTERVAL_MS;
}

export function todayKeyFor(settings: Pick<FinanceSettingsView, "timeZone">) {
    return dayKey(new Date(), settings.timeZone);
}

/**
 * Reserves `count` consecutive SKU numbers for the member. Runs inside the
 * caller's transaction so a failed insert does not burn numbers for good.
 */
export async function reserveSkus(
    tx: Prisma.TransactionClient,
    userId: string,
    count: number,
) {
    const settings = await tx.finance_settings.upsert({
        where: { user_id: userId },
        create: { user_id: userId, next_sku: 1 + count },
        update: { next_sku: { increment: count } },
        select: { next_sku: true },
    });
    const first = settings.next_sku - count;
    return Array.from({ length: count }, (_, index) => formatSku(first + index));
}

export function formatSku(value: number) {
    return `VT-${String(value).padStart(4, "0")}`;
}

/** Converts a member-local day key into the stored timestamp (local noon). */
export function dayKeyToTimestamp(key: string) {
    // Noon UTC lands on the same calendar day in every European time zone,
    // so a stored date never drifts to the neighbouring day on display.
    return new Date(`${key}T12:00:00Z`);
}

export function readWardrobeSnapshot(value: Prisma.JsonValue | null | undefined) {
    if (!value || typeof value !== "object" || Array.isArray(value)) {
        return { listings: [] as WardrobeListing[], fetchedAt: null };
    }
    const snapshot = value as { listings?: unknown; fetchedAt?: unknown };
    const listings = Array.isArray(snapshot.listings)
        ? snapshot.listings
              .map((listing) => toSnapshotListing(listing))
              .filter((listing): listing is WardrobeListing => listing !== null)
        : [];
    return {
        listings,
        fetchedAt:
            typeof snapshot.fetchedAt === "string" ? snapshot.fetchedAt : null,
    };
}

// The snapshot stores already-shaped listings; re-check them on the way out.
function toSnapshotListing(raw: unknown): WardrobeListing | null {
    if (!raw || typeof raw !== "object") return null;
    const listing = raw as Record<string, unknown>;
    return toWardrobeListing({
        id: listing.id,
        title: listing.title,
        brand: listing.brand,
        size: listing.size,
        url: listing.url,
        photos: listing.photoUrl ? [{ url: listing.photoUrl }] : [],
        price:
            typeof listing.priceMinor === "number"
                ? {
                      amount: (listing.priceMinor / 100).toFixed(2),
                      currency_code: listing.currency,
                  }
                : undefined,
        is_closed: listing.isClosed,
        is_draft: listing.isDraft,
        is_hidden: listing.isHidden,
        is_reserved: listing.isReserved,
        item_closing_action: listing.closingAction,
        view_count: listing.viewCount,
        favourite_count: listing.favouriteCount,
    });
}
