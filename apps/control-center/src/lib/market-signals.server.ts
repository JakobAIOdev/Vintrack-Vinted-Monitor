import { db } from "@/lib/db";
import { getFeatureAccessForUser } from "@/lib/features.server";

/** Whether the member may use market price and risk hints at all. */
export async function isMarketSignalsAvailable(userId: string) {
    return (await getFeatureAccessForUser("market_signals", userId)).allowed;
}

/** Whether the member may use the hints and has opted in to them. */
export async function isMarketSignalsEnabled(userId: string) {
    const [available, user] = await Promise.all([
        isMarketSignalsAvailable(userId),
        db.user.findUnique({
            where: { id: userId },
            select: { market_signals_enabled: true },
        }),
    ]);
    return available && (user?.market_signals_enabled ?? false);
}
