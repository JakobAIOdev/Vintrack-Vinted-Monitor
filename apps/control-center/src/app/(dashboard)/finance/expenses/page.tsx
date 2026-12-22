import { redirect } from "next/navigation";
import { auth } from "@/auth";
import { ExpensesClient } from "@/components/finance/expenses-client";
import { getFinanceSettings, todayKeyFor } from "@/lib/finance/finance.server";
import { loadExpenses, loadItems } from "@/lib/finance/queries.server";

export const dynamic = "force-dynamic";

export default async function ExpensesPage() {
    const session = await auth();
    if (!session?.user?.id) redirect("/login");
    const settings = await getFinanceSettings(session.user.id);
    const [expenses, items] = await Promise.all([
        loadExpenses(session.user.id, settings.timeZone),
        loadItems(session.user.id, settings.timeZone),
    ]);
    return (
        <ExpensesClient
            expenses={expenses}
            items={items.map((item) => ({ id: item.id, label: `${item.sku} · ${item.title}` }))}
            baseCurrency={settings.baseCurrency}
            todayKey={todayKeyFor(settings)}
        />
    );
}
