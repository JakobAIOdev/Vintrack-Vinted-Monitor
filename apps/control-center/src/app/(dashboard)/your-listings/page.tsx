import { Metadata } from "next";
import { auth } from "@/auth";
import { getFeatureAccessForUser } from "@/lib/features.server";
import { YourListingsClient } from "./client";

export const metadata: Metadata = {
    title: "Your Listings | Vintrack",
    description: "Manage your own Vinted listings and their performance.",
};

export default async function YourListingsPage() {
    const session = await auth();
    const relist = session?.user?.id
        ? await getFeatureAccessForUser("relist_listings", session.user.id)
        : null;
    return <YourListingsClient relistEnabled={relist?.allowed === true} />;
}
