import type { Metadata } from "next";
import { redirect } from "next/navigation";
import { auth } from "@/auth";
import { FeaturePageGate } from "@/components/feature-page-gate";
import { FinanceHeader } from "@/components/finance/finance-header";
import { FinanceProvider } from "@/components/finance/finance-provider";
import { getFinanceSettings, todayKeyFor } from "@/lib/finance/finance.server";

export const metadata: Metadata = {
    title: "Finance | Vintrack",
    description: "Track purchases, inventory, sales and profit.",
};

export default async function FinanceLayout({ children }: { children: React.ReactNode }) {
    return (
        <FeaturePageGate feature="finance">
            <FinanceShell>{children}</FinanceShell>
        </FeaturePageGate>
    );
}

async function FinanceShell({ children }: { children: React.ReactNode }) {
    const session = await auth();
    if (!session?.user?.id) redirect("/login");
    const settings = await getFinanceSettings(session.user.id);
    return (
        <FinanceProvider
            settings={{
                baseCurrency: settings.baseCurrency,
                feePresets: settings.feePresets,
                todayKey: todayKeyFor(settings),
            }}
        >
            <div className="space-y-5">
                <FinanceHeader />
                {children}
            </div>
        </FinanceProvider>
    );
}
