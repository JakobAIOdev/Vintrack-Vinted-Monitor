import { redirect } from "next/navigation";
import { auth } from "@/auth";
import { OpenPurchaseFromUrl } from "@/components/finance/finance-provider";
import { InventoryClient, type ListingStats } from "@/components/finance/inventory-client";
import { getFinanceSettings, todayKeyFor } from "@/lib/finance/finance.server";
import { decodePrefill } from "@/lib/finance/prefill";
import { loadItems, loadWardrobeSnapshot } from "@/lib/finance/queries.server";

export const dynamic = "force-dynamic";

export default async function InventoryPage({
    searchParams,
}: {
    searchParams: Promise<{ buy?: string; filter?: string }>;
}) {
    const session = await auth();
    if (!session?.user?.id) redirect("/login");
    const userId = session.user.id;
    const params = await searchParams;
    const settings = await getFinanceSettings(userId);
    const [items, snapshot] = await Promise.all([
        loadItems(userId, settings.timeZone),
        loadWardrobeSnapshot(userId),
    ]);
    const listingStats: Record<string, ListingStats> = {};
    for (const listing of snapshot.listings) {
        listingStats[listing.id] = {
            views: listing.viewCount,
            favourites: listing.favouriteCount,
            url: listing.url,
            closed: listing.isClosed,
        };
    }
    const prefill = decodePrefill(params.buy);

    return (
        <>
            {prefill ? <OpenPurchaseFromUrl prefill={prefill} cleanHref="/finance/inventory" /> : null}
            <InventoryClient
                items={items}
                listingStats={listingStats}
                todayKey={todayKeyFor(settings)}
                staleDays={settings.staleDays}
                initialFilter={params.filter === "stale" ? "stale" : "active"}
            />
        </>
    );
}
