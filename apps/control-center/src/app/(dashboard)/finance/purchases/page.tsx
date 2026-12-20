import { redirect } from "next/navigation";
import { auth } from "@/auth";
import { PurchasesClient } from "@/components/finance/purchases-client";
import { getFinanceSettings, todayKeyFor } from "@/lib/finance/finance.server";
import { loadPurchases } from "@/lib/finance/queries.server";

export const dynamic = "force-dynamic";

export default async function PurchasesPage() {
    const session = await auth();
    if (!session?.user?.id) redirect("/login");
    const settings = await getFinanceSettings(session.user.id);
    const purchases = await loadPurchases(session.user.id, settings.timeZone);
    return <PurchasesClient purchases={purchases} todayKey={todayKeyFor(settings)} />;
}
