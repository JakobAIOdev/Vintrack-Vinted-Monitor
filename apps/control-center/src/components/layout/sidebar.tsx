"use client";

import Link from "next/link";
import { usePathname, useRouter } from "next/navigation";
import { useEffect, useSyncExternalStore } from "react";
import { Dialog } from "radix-ui";
import {
    LayoutDashboard,
    PlusCircle,
    Radio,
    LogOut,
    Globe,
    Shield,
    User,
    Star,
    BookOpen,
    X,
    Heart,
    MessageCircle,
    Store,
    Link2,
    FlaskConical,
    TrendingDown,
    Megaphone,
    ThumbsUp,
    Wallet,
} from "lucide-react";
import { cn } from "@/lib/utils";
import { LogoMark } from "@/components/logo-mark";
import { CreateMonitorLink } from "@/components/maintenance/create-monitor-link";
import type { FeatureAccessResult, FeatureKey } from "@/lib/features";
import {
    ACCOUNT_UPDATES_VERSION,
    checkoutFeatureDiscoverable,
} from "@/lib/account-updates";
import { markAccountUpdatesSeen } from "@/actions/account-updates";
import {
    CHANGELOG,
    CHANGELOG_SEEN_STORAGE_KEY,
    DISCORD_INVITE_URL,
    hasUnseenChangelog,
    latestChangelogId,
} from "@/lib/changelog";

const GITHUB_SPONSORS_URL = "https://github.com/sponsors/JakobAIOdev";
const SNEAKERDEV_REVIEW_URL =
    "https://www.sneakerdev.com/services/e9c9ec35-71a2-43b0-b93b-2c1e8bf2f84d-vintrack";

const CHANGELOG_SEEN_EVENT = "vintrack:changelog-seen";

function subscribeChangelogSeen(onChange: () => void) {
    window.addEventListener("storage", onChange);
    window.addEventListener(CHANGELOG_SEEN_EVENT, onChange);
    return () => {
        window.removeEventListener("storage", onChange);
        window.removeEventListener(CHANGELOG_SEEN_EVENT, onChange);
    };
}

function readChangelogUnseen() {
    try {
        return hasUnseenChangelog(
            localStorage.getItem(CHANGELOG_SEEN_STORAGE_KEY),
            latestChangelogId(CHANGELOG),
        );
    } catch {
        return false;
    }
}

function markChangelogSeen() {
    const latest = latestChangelogId(CHANGELOG);
    if (!latest) return;
    try {
        localStorage.setItem(CHANGELOG_SEEN_STORAGE_KEY, latest);
        window.dispatchEvent(new Event(CHANGELOG_SEEN_EVENT));
    } catch {
        // Storage can be unavailable (private mode); the badge just stays.
    }
}

type NavItem = {
    href: string;
    label: string;
    icon: typeof LayoutDashboard;
    feature?: FeatureKey;
    experimental?: boolean;
};

const primaryNavItems: NavItem[] = [
    { href: "/dashboard", label: "Dashboard", icon: LayoutDashboard },
    {
        href: "/price-watches",
        label: "Price Watch",
        icon: TrendingDown,
        feature: "price_watch",
    },
    { href: "/feed", label: "Live Feed", icon: Radio, feature: "live_feed" },
    { href: "/finance", label: "Finance", icon: Wallet, feature: "finance" },
];

const accountNavItems: NavItem[] = [
    { href: "/account", label: "Account", icon: User },
    {
        href: "/your-listings",
        label: "Your Listings",
        icon: Store,
        feature: "your_listings",
    },
    {
        href: "/liked",
        label: "Liked Items",
        icon: Heart,
        feature: "liked_items",
    },
    { href: "/chats", label: "Chats", icon: MessageCircle, feature: "chats" },
];

const moreNavItems: NavItem[] = [
    {
        href: "/proxies",
        label: "Proxy Groups",
        icon: Globe,
        feature: "proxy_groups",
    },
    { href: "/guide", label: "Guide", icon: BookOpen },
    { href: "/changelog", label: "What's new", icon: Megaphone },
    {
        href: "/checkout-links",
        label: "Checkout Links",
        icon: Link2,
        experimental: true,
        feature: "checkout_links",
    },
];

const adminNavItems: NavItem[] = [
    { href: "/admin", label: "Admin Panel", icon: Shield },
];

interface SidebarProps {
    user?: {
        id?: string;
        accountUpdatesSeenVersion?: number;
        name?: string | null;
        image?: string | null;
        email?: string | null;
        role?: string;
    };
    isOpen?: boolean;
    onClose?: () => void;
    features: Record<FeatureKey, FeatureAccessResult>;
}

export function Sidebar({ user, isOpen, onClose, features }: SidebarProps) {
    const pathname = usePathname();
    const router = useRouter();
    const onAccount =
        pathname === "/account" || pathname.startsWith("/account/");
    const unseenAccountUpdates =
        Boolean(user?.id) &&
        (user?.accountUpdatesSeenVersion ?? 0) < ACCOUNT_UPDATES_VERSION;
    const showAccountBadge =
        unseenAccountUpdates &&
        !onAccount &&
        checkoutFeatureDiscoverable(features.checkout_links);
    useEffect(() => {
        if (!onAccount || !unseenAccountUpdates) return;
        // Visiting the page acknowledges the announcement only. Checkout and
        // payment consent are separate explicit actions.
        void markAccountUpdatesSeen()
            .then((result) => {
                if (result.success) router.refresh();
            })
            .catch(() => {});
    }, [onAccount, unseenAccountUpdates, router]);

    const changelogUnseen = useSyncExternalStore(
        subscribeChangelogSeen,
        readChangelogUnseen,
        () => false,
    );
    useEffect(() => {
        if (pathname === "/changelog") markChangelogSeen();
    }, [pathname]);

    useEffect(() => {
        const media = window.matchMedia("(min-width: 1024px)");
        const closeOnDesktop = () => {
            if (media.matches) onClose?.();
        };
        media.addEventListener("change", closeOnDesktop);
        return () => media.removeEventListener("change", closeOnDesktop);
    }, [onClose]);

    const isNavActive = (href: string) =>
        href === "/dashboard"
            ? pathname === "/dashboard" ||
              pathname === "/monitors" ||
              pathname.startsWith("/monitors/")
            : pathname === href || pathname.startsWith(href + "/");

    const initials = user?.name
        ? user.name
              .split(" ")
              .map((n) => n[0])
              .join("")
              .toUpperCase()
              .slice(0, 2)
        : "?";

    const groups = [
        { label: "Tracking", items: primaryNavItems, createMonitor: true },
        { label: "My Vinted", items: accountNavItems },
        {
            label: "Tools",
            items:
                user?.role === "admin"
                    ? [...moreNavItems, ...adminNavItems]
                    : moreNavItems,
        },
    ];
    const navigation = (
        <>
            <div className="border-sidebar-border/80 flex h-12 shrink-0 items-center justify-between border-b px-5">
                <Link href="/dashboard" className="flex items-center gap-2">
                    <LogoMark className="bg-sidebar-primary text-sidebar-primary-foreground size-7 rounded-lg font-bold" />
                    <span className="text-[15px] font-semibold tracking-tight">
                        Vintrack
                    </span>
                </Link>
                <button
                    onClick={onClose}
                    type="button"
                    aria-label="Close navigation"
                    className="ui-action text-muted-foreground hover:text-sidebar-foreground flex size-7 items-center justify-center rounded-md transition-colors lg:hidden"
                >
                    <X className="h-5 w-5" />
                </button>
            </div>

            <nav
                aria-label="Main navigation"
                className="min-h-0 flex-1 overflow-y-auto px-3 py-4"
            >
                {groups.map(({ label, items, createMonitor }) => (
                    <div
                        className="space-y-0.5 not-first:mt-3 [@media(min-height:820px)]:not-first:mt-5"
                        key={label}
                    >
                        <p className="text-muted-foreground mb-1.5 px-3 text-[10px] font-semibold tracking-[0.12em] uppercase">
                            {label}
                        </p>
                        {items
                            .filter(
                                (item) =>
                                    !item.feature ||
                                    features[item.feature].allowed,
                            )
                            .map((item) => {
                                const active = isNavActive(item.href);
                                return (
                                    <Link
                                        key={item.href}
                                        href={item.href}
                                        onClick={onClose}
                                        aria-current={
                                            active ? "page" : undefined
                                        }
                                        className={cn(
                                            "flex items-center gap-3 rounded-lg px-3 py-2 text-[13px] transition-colors [@media(min-height:820px)]:py-2.5",
                                            active
                                                ? "bg-sidebar-accent text-sidebar-accent-foreground font-semibold"
                                                : "text-muted-foreground hover:bg-sidebar-accent/65 hover:text-sidebar-foreground font-medium",
                                        )}
                                    >
                                        <item.icon
                                            className={cn(
                                                "size-4 shrink-0",
                                                active &&
                                                    "text-emerald-700 dark:text-emerald-400",
                                            )}
                                        />
                                        {item.label}
                                        {item.href === "/account" &&
                                            showAccountBadge && (
                                                <span className="ml-auto rounded-full bg-blue-500/10 px-2 py-0.5 text-[10px] font-semibold text-blue-700 dark:text-blue-300">
                                                    New
                                                </span>
                                            )}
                                        {item.href === "/changelog" &&
                                            changelogUnseen && (
                                                <span className="ml-auto rounded-full bg-blue-500/10 px-2 py-0.5 text-[10px] font-semibold text-blue-700 dark:text-blue-300">
                                                    New
                                                </span>
                                            )}
                                        {item.experimental && (
                                            <span className="ml-auto inline-flex items-center gap-1 rounded-full bg-amber-500/10 px-2 py-0.5 text-[10px] font-medium text-amber-700 dark:text-amber-400">
                                                <FlaskConical className="size-3" />
                                                Exp
                                            </span>
                                        )}
                                    </Link>
                                );
                            })}
                        {createMonitor && (
                            <CreateMonitorLink
                                onClick={onClose}
                                className="border-sidebar-border text-muted-foreground hover:border-sidebar-foreground/20 hover:bg-sidebar-accent hover:text-sidebar-accent-foreground mt-2 flex items-center gap-2.5 rounded-lg border border-dashed px-3 py-2 text-[13px] font-medium transition-colors"
                            >
                                <PlusCircle className="size-4" />
                                New Monitor
                            </CreateMonitorLink>
                        )}
                    </div>
                ))}
            </nav>

            <div className="dashboard-navigation-footer border-sidebar-border/80 border-t p-3">
                <div className="text-muted-foreground mb-2 flex items-center justify-around gap-1">
                    {[
                        {
                            label: "Join Discord",
                            title: "Discord",
                            icon: MessageCircle,
                            href: DISCORD_INVITE_URL,
                        },
                        {
                            label: "Star on GitHub",
                            title: "GitHub",
                            icon: Star,
                            href: "https://github.com/JakobAIOdev/Vintrack-Vinted-Monitor",
                        },
                        {
                            label: "Sponsor Vintrack",
                            title: "Sponsor",
                            icon: Heart,
                            href: GITHUB_SPONSORS_URL,
                        },
                        {
                            label: "Rate us on SneakerDev",
                            title: "Rate us",
                            icon: ThumbsUp,
                            href: SNEAKERDEV_REVIEW_URL,
                        },
                    ].map(({ label, title, icon: Icon, href }) => (
                        <a
                            key={href}
                            href={href}
                            target="_blank"
                            rel="noopener noreferrer"
                            aria-label={label}
                            title={label}
                            className={cn(
                                "ui-action flex min-h-10 min-w-0 flex-1 flex-col items-center justify-center gap-1 rounded-lg text-[10px] font-medium whitespace-nowrap",
                                Icon === Star
                                    ? "github-star-action bg-amber-500/10 text-amber-800 hover:bg-amber-500/20 dark:text-amber-400"
                                    : "hover:bg-sidebar-accent hover:text-foreground",
                            )}
                        >
                            <Icon
                                className={cn(
                                    "size-3.5",
                                    Icon === Star && "github-star-icon",
                                )}
                            />
                            {title}
                        </a>
                    ))}
                </div>
                <div className="flex items-center gap-2.5 px-2 py-1.5">
                    {user?.image ? (
                        <img
                            src={user.image}
                            alt=""
                            className="h-7 w-7 rounded-full"
                        />
                    ) : (
                        <div className="bg-sidebar-accent text-sidebar-accent-foreground flex h-7 w-7 items-center justify-center rounded-full text-[10px] font-bold">
                            {initials}
                        </div>
                    )}
                    <div className="min-w-0 flex-1">
                        <div className="flex items-center gap-1.5">
                            <p className="text-sidebar-foreground truncate text-[13px] font-medium">
                                {user?.name || "User"}
                            </p>
                            {user?.role === "premium" && (
                                <span className="rounded-full bg-amber-50 px-1.5 py-0.5 text-[9px] font-bold tracking-wide text-amber-700 uppercase dark:bg-amber-500/15 dark:text-amber-400">
                                    Pro
                                </span>
                            )}
                            {user?.role === "admin" && (
                                <span className="rounded-full bg-red-50 px-1.5 py-0.5 text-[9px] font-bold tracking-wide text-red-700 uppercase dark:bg-red-500/15 dark:text-red-400">
                                    Admin
                                </span>
                            )}
                        </div>
                    </div>
                    <Link
                        href="/logout"
                        className="ui-action text-muted-foreground hover:bg-sidebar-accent hover:text-sidebar-foreground flex size-9 items-center justify-center rounded-lg transition-colors"
                        aria-label="Sign out"
                        title="Sign out"
                    >
                        <LogOut className="h-3.5 w-3.5" />
                    </Link>
                </div>
                <div className="mt-2 flex justify-center px-2">
                    <p className="text-muted-foreground text-[10px] font-medium">
                        Vintrack v{process.env.NEXT_PUBLIC_APP_VERSION}
                    </p>
                </div>
            </div>
        </>
    );

    return (
        <>
            <aside
                aria-label="Vintrack navigation"
                className="dashboard-navigation border-sidebar-border/80 bg-sidebar/95 text-sidebar-foreground fixed inset-y-0 left-0 z-40 hidden w-60 flex-col border-r backdrop-blur-xl lg:flex"
            >
                {navigation}
            </aside>
            <Dialog.Root
                open={Boolean(isOpen)}
                onOpenChange={(open) => {
                    if (!open) onClose?.();
                }}
            >
                <Dialog.Portal>
                    <Dialog.Overlay className="fixed inset-0 z-50 bg-slate-950/45 lg:hidden" />
                    <Dialog.Content
                        id="mobile-navigation"
                        onCloseAutoFocus={(event) => {
                            event.preventDefault();
                            document
                                .querySelector<HTMLButtonElement>(
                                    '[aria-controls="mobile-navigation"]',
                                )
                                ?.focus();
                        }}
                        className="dashboard-navigation border-sidebar-border/80 bg-sidebar/95 text-sidebar-foreground fixed inset-y-0 left-0 z-50 flex w-[min(20rem,calc(100vw-2rem))] flex-col border-r shadow-xl backdrop-blur-xl outline-none lg:hidden"
                    >
                        <Dialog.Title className="sr-only">
                            Vintrack navigation
                        </Dialog.Title>
                        <Dialog.Description className="sr-only">
                            Navigate your monitors, finds and account.
                        </Dialog.Description>
                        {navigation}
                    </Dialog.Content>
                </Dialog.Portal>
            </Dialog.Root>
        </>
    );
}
