import type { FeatureAccessResult, FeatureKey } from "./features";

export const DISCORD_INVITE_URL = "https://discord.gg/WbEpEjaWjP";
// Opens only for members who already joined the server.
export const DISCORD_BUG_CHANNEL_URL =
    "https://discord.com/channels/1488669810589171904/1488670595771011223";
export const CHANGELOG_SEEN_STORAGE_KEY = "vintrack:changelog-seen";

export type ChangeKind = "new" | "improved" | "fixed";

export type ChangelogItem = {
    kind: ChangeKind;
    title: string;
    description: string;
    /** Hidden from members who cannot use this feature. */
    feature?: FeatureKey;
    link?: { href: string; label: string };
};

export type ChangelogRelease = {
    /** Stable id; a new first entry marks the changelog as unseen. */
    id: string;
    versions: string;
    date: string;
    title: string;
    items: ChangelogItem[];
};

// Newest first. Write for members: what they can do now or what stopped
// going wrong, never internal refactors, CI or infrastructure work.
export const CHANGELOG: readonly ChangelogRelease[] = [
    {
        id: "2.15.0",
        versions: "v2.15.0",
        date: "2026-12-27",
        title: "Relist right on Vinted",
        items: [
            {
                kind: "new",
                title: "A Relist button on your own listings",
                description:
                    "The browser extension adds a Relist button to your wardrobe and to the pages of your own listings on Vinted. Confirm, lower the price if you like, and the tab deletes the listing and uploads it again. If a relist stops halfway, you can retry it right there. Needs browser extension 0.4.7.",
                feature: "relist_listings",
                link: { href: "/account", label: "Update the extension" },
            },
            {
                kind: "fixed",
                title: "Extension popup opens at full size again",
                description:
                    "In some browsers the extension's toolbar popup shrank to a tiny dot. It opens at its normal size again with extension 0.4.7.",
            },
        ],
    },
    {
        id: "2.14.2",
        versions: "v2.14.2",
        date: "2026-12-23",
        title: "Faster finds and clearer alert problems",
        items: [
            {
                kind: "fixed",
                title: "Faster finds without a maximum price",
                description:
                    "Monitors without a maximum price still waited longer than others for new listings. They now get fresh results just as often.",
            },
            {
                kind: "improved",
                title: "A notice when your webhook or chat is gone",
                description:
                    "If your Discord webhook was deleted or your Telegram chat can't be reached, Vintrack turns that channel off and tells you on the monitor or Price Watch. Everything else keeps running.",
            },
        ],
    },
    {
        id: "2.13.1",
        versions: "v2.13.1",
        date: "2026-12-23",
        title: "Faster alerts",
        items: [
            {
                kind: "fixed",
                title: "New listings arrive within seconds again",
                description:
                    "Vinted started to refresh search results only every two minutes, so alerts came in waves. Your monitors now pick up new listings every few seconds again.",
            },
            {
                kind: "improved",
                title: "Quicker seller details in alerts",
                description:
                    "Seller country and rating load faster, so alerts wait less for them and arrive without them less often.",
            },
        ],
    },
    {
        id: "2.13.0",
        versions: "v2.13.0",
        date: "2026-12-20",
        title: "Finance for resellers and push notifications",
        items: [
            {
                kind: "new",
                title: "Track what you buy, sell and earn",
                description:
                    "Finance keeps your inventory, purchases, sales and expenses in one place. See profit, margin and slow movers at a glance, split bundles, set a monthly goal, and export everything as CSV.",
                feature: "finance",
                link: { href: "/finance", label: "Open Finance" },
            },
            {
                kind: "new",
                title: "Add to Finance from any listing",
                description:
                    "Bought something from your feed, Liked Items or Checkout Links? One click fills in the purchase. With a linked account, sold listings show up as sales to confirm.",
                feature: "finance",
                link: { href: "/guide/finance", label: "Read the guide" },
            },
            {
                kind: "new",
                title: "App push notifications",
                description:
                    "Get new listings and price drops as notifications on your phone or computer, no Discord or Telegram needed. Turn it on under Dashboard settings, App push. On iPhone, add Vintrack to your Home Screen first.",
                link: {
                    href: "/guide/notifications#app-push",
                    label: "Set up app push",
                },
            },
        ],
    },
    {
        id: "2.12.0",
        versions: "v2.12.0",
        date: "2026-12-20",
        title: "Vintrack on your phone",
        items: [
            {
                kind: "new",
                title: "Install Vintrack as an app",
                description:
                    "Add Vintrack to your home screen on iPhone or Android. It opens full screen like an app, straight into your dashboard.",
                link: {
                    href: "/guide/quick-start#install-app",
                    label: "How to install",
                },
            },
        ],
    },
    {
        id: "2.11.0",
        versions: "v2.11.0",
        date: "2026-12-19",
        title: "Relist your listings",
        items: [
            {
                kind: "new",
                title: "Relist from Your Listings",
                description:
                    "Move one of your live listings back among the newest items. Vintrack deletes it and uploads it again from your Vinted tab, and you can lower the price in the same step. If a relist stops halfway, you can finish it under Unfinished relists. Needs browser extension 0.4.6.",
                feature: "relist_listings",
                link: { href: "/your-listings", label: "Open Your Listings" },
            },
        ],
    },
    {
        id: "2.10.3",
        versions: "v2.10.0 – v2.10.3",
        date: "2026-12-19",
        title: "Back on Vinted's new APIs",
        items: [
            {
                kind: "fixed",
                title: "Chats and offers work again",
                description:
                    "Vinted moved messaging to a new API. Chats, offers and starting a purchase now use it.",
                feature: "chats",
            },
            {
                kind: "fixed",
                title: "Checkout works again",
                description:
                    "Vinted changed how purchases start. When Vinted refuses a checkout, you now see which step failed and why. Update the browser extension to 0.4.5 or newer.",
                feature: "checkout_links",
            },
            {
                kind: "fixed",
                title: "Notifications show up again",
                description:
                    "The notification bell was empty since Vinted moved the endpoint. It reads from the new one now.",
                feature: "vinted_account",
            },
            {
                kind: "improved",
                title: "Clearer state for broken account links",
                description:
                    "A linked account that has not worked for a day now asks you to sync it again, instead of retrying in the background forever.",
                feature: "vinted_account",
            },
            {
                kind: "improved",
                title: "Steadier monitors on the free proxy pool",
                description:
                    "Monitors shut down cleanly and recover faster when shared proxies are under pressure.",
            },
        ],
    },
    {
        id: "2.9.12",
        versions: "v2.9.12",
        date: "2026-12-13",
        title: "Refreshed dashboard",
        items: [
            {
                kind: "improved",
                title: "New navigation and listing cards",
                description:
                    "Grouped navigation, larger listing cards, and monitor stats right in the dashboard header.",
            },
            {
                kind: "new",
                title: "Search the Live Feed",
                description:
                    "One search field that matches title, brand, size and seller.",
                feature: "live_feed",
                link: { href: "/feed", label: "Open Live Feed" },
            },
            {
                kind: "improved",
                title: "Open listings from the title",
                description:
                    "Click a card title to open the listing on Vinted.",
            },
            {
                kind: "improved",
                title: "Delete from the actions menu",
                description:
                    "Delete a monitor from its actions menu, with a confirmation first.",
            },
        ],
    },
    {
        id: "2.9.11",
        versions: "v2.9.4 – v2.9.11",
        date: "2026-12-01",
        title: "Fewer missed and duplicate alerts",
        items: [
            {
                kind: "fixed",
                title: "Monitors keep running through outages",
                description:
                    "A short Vinted or proxy outage no longer stops your monitors.",
            },
            {
                kind: "fixed",
                title: "No old listings after restarts",
                description:
                    "Vintrack remembers where each search started, so a restart no longer sends alerts for listings that were already there.",
            },
            {
                kind: "fixed",
                title: "Waiting for capacity, only when it is true",
                description:
                    "A monitor shows Waiting for capacity only when the free proxy pool is actually full.",
            },
            {
                kind: "fixed",
                title: "No duplicate Telegram alerts",
                description:
                    "A slow Telegram answer no longer sends the same alert twice.",
            },
            {
                kind: "improved",
                title: "Fairer free proxy sharing",
                description:
                    "Free proxies are shared fairly across regions, so busy regions like the UK check more steadily.",
                feature: "free_proxy_pool",
            },
        ],
    },
    {
        id: "2.9.3",
        versions: "v2.9.0 – v2.9.3",
        date: "2026-11-15",
        title: "United States and faster buying",
        items: [
            {
                kind: "new",
                title: "United States",
                description: "Monitor vinted.com and link a US Vinted account.",
            },
            {
                kind: "new",
                title: "Buy now in Discord alerts",
                description:
                    "Item alerts in Discord get a Buy now button that starts checkout on Vinted.",
                feature: "checkout_links",
            },
            {
                kind: "new",
                title: "Saved Discord webhooks",
                description:
                    "Webhooks you have used are remembered, so you can pick them for the next monitor or Price Watch.",
            },
            {
                kind: "new",
                title: "Guides with screenshots",
                description:
                    "Step-by-step guides for monitors, alerts, Price Watches and linked accounts.",
                link: { href: "/guide", label: "Open the guides" },
            },
            {
                kind: "improved",
                title: "Monitors from category pages",
                description:
                    "The browser extension offers a monitor on Vinted category pages too, not only on search results.",
            },
            {
                kind: "improved",
                title: "Price Watches end on their own",
                description:
                    "A Price Watch stops when the listing is sold or removed.",
                feature: "price_watch",
            },
        ],
    },
];

export function visibleChangelog(
    releases: readonly ChangelogRelease[],
    features: Record<FeatureKey, FeatureAccessResult>,
): ChangelogRelease[] {
    return releases
        .map((release) => ({
            ...release,
            items: release.items.filter(
                (item) => !item.feature || features[item.feature]?.allowed,
            ),
        }))
        .filter((release) => release.items.length > 0);
}

export function latestChangelogId(
    releases: readonly ChangelogRelease[],
): string | null {
    return releases[0]?.id ?? null;
}

export function hasUnseenChangelog(
    seenId: string | null | undefined,
    latestId: string | null,
): boolean {
    return latestId !== null && seenId !== latestId;
}

export function bugReportTemplate(version: string | undefined): string {
    return [
        "**Bug report**",
        `Vintrack version: ${version || "unknown"}`,
        "Region / monitor: ",
        "What I did: ",
        "What I expected: ",
        "What happened instead: ",
        "Screenshot: (attach one if you can, hide personal details)",
    ].join("\n");
}

export function featureRequestTemplate(): string {
    return [
        "**Feature request**",
        "What I want to do: ",
        "Why it helps me: ",
        "How I do it today: ",
    ].join("\n");
}
