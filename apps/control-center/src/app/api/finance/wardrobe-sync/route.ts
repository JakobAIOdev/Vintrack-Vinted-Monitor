import { NextRequest, NextResponse } from "next/server";
import { auth } from "@/auth";
import { db } from "@/lib/db";
import { getFeatureAccessForUser, guardApiFeature } from "@/lib/features.server";
import { WARDROBE_AUTO_INTERVAL_MS } from "@/lib/finance/finance.server";
import { toWardrobeListing, type WardrobeListing } from "@/lib/finance/wardrobe";
import { rejectForeignOrigin } from "@/lib/request-origin.server";

const API_URL = process.env.VINTED_SERVICE_URL || "http://localhost:4000";
// A button press may read again after a minute.
const MANUAL_INTERVAL_MS = 60_000;
const PER_PAGE = 50;
const MAX_PAGES = 6;
const REQUEST_TIMEOUT_MS = 15_000;

type WardrobePage = { items?: unknown[]; pagination?: { total_pages?: number } };

/**
 * Reads the member's own Vinted listings through vinted-service and stores
 * them as the snapshot the Finance pages match against. Read-only on Vinted.
 */
export async function POST(req: NextRequest) {
    const foreignOrigin = await rejectForeignOrigin();
    if (foreignOrigin) return foreignOrigin;
    const session = await auth();
    const userId = session?.user?.id;
    if (!userId) return NextResponse.json({ error: "Unauthorized" }, { status: 401 });
    const denied = await guardApiFeature(userId, "finance");
    if (denied) return denied;
    const listings = await getFeatureAccessForUser("your_listings", userId);
    if (!listings.allowed) {
        return NextResponse.json({ ok: false, error: "Your Listings is not available for your account." }, { status: 403 });
    }

    const body = (await req.json().catch(() => null)) as { force?: unknown } | null;
    const force = body?.force === true;
    const now = new Date();
    const threshold = new Date(now.getTime() - (force ? MANUAL_INTERVAL_MS : WARDROBE_AUTO_INTERVAL_MS));

    // Claim the run first, so two tabs never read the wardrobe at once.
    await db.finance_settings.upsert({
        where: { user_id: userId },
        create: { user_id: userId },
        update: {},
    });
    const claimed = await db.finance_settings.updateMany({
        where: {
            user_id: userId,
            ...(force ? {} : { wardrobe_sync_enabled: true }),
            OR: [{ last_wardrobe_sync_at: null }, { last_wardrobe_sync_at: { lt: threshold } }],
        },
        data: { last_wardrobe_sync_at: now },
    });
    if (claimed.count === 0) return NextResponse.json({ ok: true, skipped: true });

    const collected: WardrobeListing[] = [];
    try {
        for (let page = 1; page <= MAX_PAGES; page++) {
            const response = await fetch(
                `${API_URL}/api/items/wardrobe?page=${page}&per_page=${PER_PAGE}`,
                {
                    headers: { "X-User-ID": userId },
                    cache: "no-store",
                    signal: AbortSignal.timeout(REQUEST_TIMEOUT_MS),
                },
            );
            if (!response.ok) {
                await response.body?.cancel();
                const notLinked = response.status === 401 || response.status === 404 || response.status === 409;
                return NextResponse.json(
                    {
                        ok: false,
                        error: notLinked
                            ? "Link your Vinted account in Account to compare your listings."
                            : "Vinted did not answer. Try again in a few minutes.",
                    },
                    { status: notLinked ? 409 : 502 },
                );
            }
            const data = (await response.json().catch(() => null)) as WardrobePage | null;
            const items = Array.isArray(data?.items) ? data.items : [];
            for (const raw of items) {
                const listing = toWardrobeListing(raw);
                if (listing) collected.push(listing);
            }
            const totalPages = data?.pagination?.total_pages ?? page;
            if (items.length < PER_PAGE || page >= totalPages) break;
        }
    } catch {
        return NextResponse.json({ ok: false, error: "Vinted service unreachable." }, { status: 502 });
    }

    await db.finance_settings.update({
        where: { user_id: userId },
        data: { wardrobe_snapshot: { fetchedAt: now.toISOString(), listings: collected } },
    });
    return NextResponse.json({ ok: true, count: collected.length });
}
