import { redirect } from "next/navigation";
import { auth } from "@/auth";
import { SalesClient } from "@/components/finance/sales-client";
import { getFinanceSettings } from "@/lib/finance/finance.server";
import { loadSales } from "@/lib/finance/queries.server";

export const dynamic = "force-dynamic";

export default async function SalesPage() {
    const session = await auth();
    if (!session?.user?.id) redirect("/login");
    const settings = await getFinanceSettings(session.user.id);
    const sales = await loadSales(session.user.id, settings.timeZone);
    return <SalesClient sales={sales} />;
}
