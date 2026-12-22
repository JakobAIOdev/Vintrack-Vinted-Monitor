import { redirect } from "next/navigation";
import { auth } from "@/auth";
import { SettingsForm } from "@/components/finance/settings-form";
import { getFeatureAccessForUser } from "@/lib/features.server";
import { getFinanceSettings } from "@/lib/finance/finance.server";

export const dynamic = "force-dynamic";

export default async function FinanceSettingsPage() {
    const session = await auth();
    if (!session?.user?.id) redirect("/login");
    const [settings, listings] = await Promise.all([
        getFinanceSettings(session.user.id),
        getFeatureAccessForUser("your_listings", session.user.id),
    ]);
    return <SettingsForm settings={settings} wardrobeAvailable={listings.allowed} />;
}
