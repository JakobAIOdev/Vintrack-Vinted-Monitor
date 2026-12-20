import { db } from "@/lib/db";

/** Whether the member has opted in to market price and risk hints. */
export async function isMarketSignalsEnabled(userId: string) {
    const user = await db.user.findUnique({
        where: { id: userId },
        select: { market_signals_enabled: true },
    });
    return user?.market_signals_enabled ?? false;
}
