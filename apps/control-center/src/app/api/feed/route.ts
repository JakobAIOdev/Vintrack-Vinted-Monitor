import { guardApiFeature } from "@/lib/features.server";
import {
    marketSignalSelect,
    marketSignalsForResponse,
} from "@/lib/market-signals";
import { isMarketSignalsEnabled } from "@/lib/market-signals.server";
import { NextResponse } from "next/server";
import { db } from "@/lib/db";
import { auth } from "@/auth";
import { buildSellerProfileUrl } from "@/lib/seller-bans";
import { normalizeLiveFeedItemCap } from "@/lib/live-feed";
import {
    getRecentVisibleItemKeys,
    loadItemsInKeyOrder,
} from "@/lib/recent-items.server";

export const dynamic = "force-dynamic";

export async function GET(request: Request) {
    const session = await auth();
    if (!session?.user?.id) {
        return NextResponse.json({ error: "Unauthorized" }, { status: 401 });
    }

    const featureDenied = await guardApiFeature(session.user.id, "live_feed");
    if (featureDenied) return featureDenied;

    try {
        const itemCap = normalizeLiveFeedItemCap(
            new URL(request.url).searchParams.get("limit"),
        );
        const [keys, marketSignalsEnabled] = await Promise.all([
            getRecentVisibleItemKeys(session.user.id, itemCap),
            isMarketSignalsEnabled(session.user.id),
        ]);
        const items = await loadItemsInKeyOrder(keys, (where) =>
            db.items.findMany({
                where,
                select: {
                    id: true,
                    monitor_id: true,
                    title: true,
                    brand: true,
                    price: true,
                    total_price: true,
                    size: true,
                    condition: true,
                    url: true,
                    image_url: true,
                    extra_images: true,
                    found_at: true,
                    location: true,
                    rating: true,
                    seller_id: true,
                    seller_login: true,
                    seller_profile_url: true,
                    ...marketSignalSelect,
                    monitors: {
                        select: { name: true },
                    },
                },
            }),
        );

        const safeItems = items.map(({ monitors, ...item }) => ({
            ...item,
            id: item.id.toString(),
            seller_id: item.seller_id?.toString() || null,
            ...marketSignalsForResponse(item, marketSignalsEnabled),
            seller_profile_url:
                item.seller_profile_url ||
                buildSellerProfileUrl(
                    item.seller_id,
                    item.seller_login,
                    item.url,
                ),
            monitor_name: monitors?.name || "Unknown",
        }));

        return NextResponse.json(safeItems);
    } catch (error) {
        console.error(error);
        return NextResponse.json(
            { error: "Internal Server Error" },
            { status: 500 },
        );
    }
}
