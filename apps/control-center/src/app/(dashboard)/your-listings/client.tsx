"use client";

import { LinkAccountPrompt } from "@/components/account/link-account-prompt";
import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import Image from "next/image";
import { toast } from "sonner";
import {
    ArrowUpRight,
    ChevronLeft,
    ChevronRight,
    Eye,
    Heart,
    Layers3,
    LoaderCircle,
    RefreshCw,
    Repeat2,
    Store,
} from "lucide-react";
import { useVintedAccount } from "@/components/account-provider";
import { Button } from "@/components/ui/button";
import {
    Card,
    CardContent,
    CardDescription,
    CardHeader,
    CardTitle,
} from "@/components/ui/card";
import { Badge } from "@/components/ui/badge";
import {
    Table,
    TableBody,
    TableCell,
    TableHead,
    TableHeader,
    TableRow,
} from "@/components/ui/table";
import { cn } from "@/lib/utils";
import {
    isOpenRelist,
    OpenRelists,
    RelistDialog,
    useRelists,
} from "@/components/listings/relist";

type WardrobeItem = {
    id: number;
    title: string;
    is_draft: boolean;
    is_closed: boolean;
    is_reserved: boolean;
    is_hidden: boolean;
    promoted: boolean;
    can_push_up: boolean;
    can_edit: boolean;
    stats_visible: boolean;
    view_count: number;
    favourite_count: number;
    status: string;
    size: string;
    url: string;
    path: string;
    item_closing_action: string | null;
    price: { amount: string; currency_code: string };
    brand?: string;
    photos?: Array<{ url?: string; high_resolution?: { timestamp?: number } }>;
};

type WardrobePagination = {
    current_page: number;
    total_pages: number;
    total_entries: number;
    per_page: number;
};

type WardrobeResponse = {
    items?: WardrobeItem[];
    pagination?: WardrobePagination;
};

function formatMoney(price?: { amount: string; currency_code: string }) {
    if (!price?.amount) return "—";

    const parsed = Number(price.amount);
    if (!Number.isFinite(parsed)) {
        return `${price.amount} ${price.currency_code}`;
    }

    return new Intl.NumberFormat("de-DE", {
        style: "currency",
        currency: price.currency_code || "EUR",
    }).format(parsed);
}

function getListingState(item: WardrobeItem) {
    if (item.is_draft) return { label: "Draft", variant: "outline" as const };
    if (item.is_closed) {
        const closedLabel =
            item.item_closing_action === "sold" ? "Sold" : "Closed";
        return { label: closedLabel, variant: "secondary" as const };
    }
    if (item.is_reserved) {
        return { label: "Reserved", variant: "secondary" as const };
    }
    if (item.is_hidden) {
        return { label: "Hidden", variant: "outline" as const };
    }
    return { label: "Live", variant: "default" as const };
}

function formatTimeSinceUpload(item: WardrobeItem) {
    const timestamp = item.photos?.[0]?.high_resolution?.timestamp;
    if (!timestamp) return "—";

    const uploadedAt = new Date(timestamp * 1000);
    if (Number.isNaN(uploadedAt.getTime())) return "—";

    const diffMs = Date.now() - uploadedAt.getTime();
    const diffHours = Math.max(0, Math.floor(diffMs / (1000 * 60 * 60)));

    if (diffHours < 1) {
        return "< 1h";
    }
    if (diffHours < 24) {
        return `${diffHours}h`;
    }

    const diffDays = Math.floor(diffHours / 24);
    if (diffDays < 7) {
        return `${diffDays}d`;
    }

    const diffWeeks = Math.floor(diffDays / 7);
    return `${diffWeeks}w`;
}

function openListing(url: string) {
    window.open(url, "_blank", "noopener,noreferrer");
}

function canRelist(item: WardrobeItem) {
    return (
        !item.is_draft &&
        !item.is_closed &&
        !item.is_reserved &&
        !item.is_hidden
    );
}

export function YourListingsClient({
    relistEnabled,
}: {
    relistEnabled: boolean;
}) {
    const { linked, loading: accountLoading } = useVintedAccount();
    const [items, setItems] = useState<WardrobeItem[]>([]);
    const [pagination, setPagination] = useState<WardrobePagination | null>(
        null,
    );
    const [loading, setLoading] = useState(true);
    const [page, setPage] = useState(1);

    // Relisted listings shown before Vinted's wardrobe lists them: a new
    // listing can take a few seconds to appear there.
    const pendingRelists = useRef(
        new Map<
            number,
            { item: WardrobeItem; sourceId: number; until: number }
        >(),
    );

    const mergePending = useCallback(
        (fetched: WardrobeItem[], pageNum: number) => {
            const now = Date.now();
            const ids = new Set(fetched.map((item) => item.id));
            for (const [id, entry] of pendingRelists.current) {
                if (ids.has(id) || entry.until < now)
                    pendingRelists.current.delete(id);
            }
            const pending = [...pendingRelists.current.values()];
            const sources = new Set(pending.map((entry) => entry.sourceId));
            const rest = fetched.filter((item) => !sources.has(item.id));
            return pageNum === 1
                ? [...pending.map((entry) => entry.item), ...rest]
                : rest;
        },
        [],
    );

    const fetchListings = useCallback(
        async (pageNum: number, silent = false) => {
            if (!silent) setLoading(true);
            try {
                const res = await fetch(
                    `/api/items/wardrobe?page=${pageNum}&per_page=20`,
                );
                const data = (await res.json()) as WardrobeResponse & {
                    error?: string;
                };

                if (!res.ok) {
                    throw new Error(
                        data.error || `Failed to load listings (${res.status})`,
                    );
                }

                setItems(mergePending(data.items || [], pageNum));
                setPagination(data.pagination || null);
            } catch (error) {
                console.error(error);
                // A background refresh keeps what is shown.
                if (silent) return;
                toast.error(
                    error instanceof Error
                        ? error.message
                        : "Failed to load listings",
                );
                setItems([]);
                setPagination(null);
            } finally {
                if (!silent) setLoading(false);
            }
        },
        [mergePending],
    );

    useEffect(() => {
        if (linked) {
            fetchListings(page);
        }
    }, [fetchListings, linked, page]);

    const refreshTimers = useRef<number[]>([]);
    useEffect(
        () => () => {
            for (const timer of refreshTimers.current)
                window.clearTimeout(timer);
        },
        [],
    );

    const refreshListings = useCallback(
        (relisted?: { sourceId: number; newId: number; price?: string }) => {
            if (relisted) {
                setItems((current) => {
                    const source = current.find(
                        (item) => item.id === relisted.sourceId,
                    );
                    if (source) {
                        const now = Math.floor(Date.now() / 1000);
                        const swapId = (value: string) =>
                            value.replace(
                                `/items/${relisted.sourceId}`,
                                `/items/${relisted.newId}`,
                            );
                        pendingRelists.current.set(relisted.newId, {
                            sourceId: relisted.sourceId,
                            until: Date.now() + 2 * 60_000,
                            item: {
                                ...source,
                                id: relisted.newId,
                                url: swapId(source.url),
                                path: swapId(source.path),
                                view_count: 0,
                                favourite_count: 0,
                                price: relisted.price
                                    ? {
                                          ...source.price,
                                          amount: relisted.price,
                                      }
                                    : source.price,
                                photos: source.photos?.map((photo, index) =>
                                    index === 0
                                        ? {
                                              ...photo,
                                              high_resolution: {
                                                  ...photo.high_resolution,
                                                  timestamp: now,
                                              },
                                          }
                                        : photo,
                                ),
                            },
                        });
                    }
                    return mergePending(current, page);
                });
            }
            void fetchListings(page, true);
            // Vinted lists a new listing after a short delay.
            for (const delay of [3000, 8000, 20000])
                refreshTimers.current.push(
                    window.setTimeout(
                        () => void fetchListings(page, true),
                        delay,
                    ),
                );
        },
        [fetchListings, mergePending, page],
    );
    const relists = useRelists(relistEnabled && linked, refreshListings);
    const [relistTarget, setRelistTarget] = useState<WardrobeItem | null>(null);
    const openRelistItems = useMemo(
        () =>
            new Set(
                relists.jobs
                    .filter(isOpenRelist)
                    .map((job) => job.source_item_id),
            ),
        [relists.jobs],
    );

    const totals = useMemo(() => {
        return items.reduce(
            (acc, item) => {
                acc.views += item.view_count || 0;
                acc.favorites += item.favourite_count || 0;
                if (!item.is_closed && !item.is_hidden && !item.is_draft) {
                    acc.live += 1;
                }
                return acc;
            },
            { views: 0, favorites: 0, live: 0 },
        );
    }, [items]);

    if (accountLoading) {
        return (
            <div className="space-y-6">
                <div className="ui-skeleton h-10 w-48 rounded-lg" />
                <div className="grid gap-4 md:grid-cols-2 xl:grid-cols-4">
                    {Array.from({ length: 4 }).map((_, index) => (
                        <div
                            key={index}
                            className="ui-skeleton h-32 rounded-xl border"
                        />
                    ))}
                </div>
                <div className="ui-skeleton h-96 rounded-xl border" />
            </div>
        );
    }

    if (!linked) {
        return (
            <LinkAccountPrompt
                title="Your Listings"
                icon={Store}
                description="See your listings, views and favorites in one place."
            />
        );
    }

    return (
        <div className="space-y-6">
            <div className="flex flex-col gap-4 sm:flex-row sm:items-center sm:justify-between">
                <div>
                    <h1 className="text-2xl font-semibold tracking-tight">
                        Your Listings
                    </h1>
                    <p className="text-muted-foreground mt-0.5 text-sm">
                        Review views and favorites for your Vinted listings.
                    </p>
                </div>
                <Button
                    variant="outline"
                    size="sm"
                    onClick={() => fetchListings(page)}
                    disabled={loading}
                    className="h-9 gap-1.5"
                >
                    <RefreshCw
                        className={cn("h-3.5 w-3.5", loading && "animate-spin")}
                    />
                    Refresh Data
                </Button>
            </div>

            <div className="surface bg-border grid gap-px overflow-hidden rounded-xl border min-[360px]:grid-cols-2 xl:grid-cols-4">
                {[
                    {
                        icon: Layers3,
                        label: "All listings",
                        value: pagination?.total_entries ?? items.length,
                    },
                    {
                        icon: Store,
                        label: "Live on this page",
                        value: totals.live,
                    },
                    {
                        icon: Eye,
                        label: "Views on this page",
                        value: totals.views,
                    },
                    {
                        icon: Heart,
                        label: "Likes on this page",
                        value: totals.favorites,
                    },
                ].map(({ icon: Icon, label, value }) => (
                    <div key={label} className="bg-card p-4">
                        <div className="text-muted-foreground flex items-center gap-2 text-xs font-medium">
                            <Icon className="size-4 shrink-0" />
                            {label}
                        </div>
                        <p
                            key={value}
                            className="number-pop mt-2 text-2xl font-semibold tracking-tight tabular-nums"
                        >
                            {value}
                        </p>
                    </div>
                ))}
            </div>

            {relistEnabled ? (
                <OpenRelists
                    jobs={relists.jobs}
                    pending={relists.pending}
                    onRetry={relists.retry}
                    onDiscard={relists.discard}
                />
            ) : null}

            <Card className="overflow-hidden py-0">
                <CardHeader className="border-b py-5">
                    <CardTitle>Inventory Overview</CardTitle>
                    <CardDescription>
                        {items.length
                            ? `${Math.round(totals.views / items.length)} views per listing on this page`
                            : "Your Vinted listings and their latest activity."}
                    </CardDescription>
                </CardHeader>
                <CardContent className="p-0">
                    {loading && items.length === 0 ? (
                        <div className="space-y-3 p-6">
                            {Array.from({ length: 6 }).map((_, index) => (
                                <div
                                    key={index}
                                    className="ui-skeleton h-16 rounded-lg"
                                />
                            ))}
                        </div>
                    ) : items.length > 0 ? (
                        <Table className="max-lg:block">
                            <TableHeader className="max-lg:sr-only">
                                <TableRow>
                                    <TableHead>Listing</TableHead>
                                    <TableHead>Status</TableHead>
                                    <TableHead>Uploaded</TableHead>
                                    <TableHead>Price</TableHead>
                                    <TableHead>Views</TableHead>
                                    <TableHead>Favorites</TableHead>
                                    <TableHead className="text-right">
                                        Action
                                    </TableHead>
                                </TableRow>
                            </TableHeader>
                            <TableBody className="max-lg:block">
                                {items.map((item) => {
                                    const state = getListingState(item);
                                    const image = item.photos?.[0]?.url;

                                    return (
                                        <TableRow
                                            key={item.id}
                                            className="max-lg:flex max-lg:flex-wrap max-lg:items-center max-lg:gap-x-3 max-lg:gap-y-2 max-lg:p-4 max-lg:[&>td]:p-0"
                                        >
                                            <TableCell className="min-w-0 max-lg:w-full lg:max-w-72">
                                                <div className="flex items-center gap-3">
                                                    <div className="bg-muted size-14 shrink-0 overflow-hidden rounded-lg">
                                                        {image ? (
                                                            <Image
                                                                src={image}
                                                                alt={item.title}
                                                                width={56}
                                                                height={56}
                                                                className="h-full w-full object-cover"
                                                            />
                                                        ) : null}
                                                    </div>
                                                    <div className="min-w-0">
                                                        <p className="truncate font-medium">
                                                            {item.title}
                                                        </p>
                                                        <p className="text-muted-foreground truncate text-xs">
                                                            {item.brand ||
                                                                "Unknown brand"}{" "}
                                                            •{" "}
                                                            {item.size ||
                                                                "No size"}{" "}
                                                            •{" "}
                                                            {item.status ||
                                                                "No condition"}
                                                        </p>
                                                    </div>
                                                </div>
                                            </TableCell>
                                            <TableCell>
                                                <div className="flex items-center gap-2">
                                                    <Badge
                                                        variant={state.variant}
                                                    >
                                                        {state.label}
                                                    </Badge>
                                                    {item.promoted && (
                                                        <Badge variant="outline">
                                                            Promoted
                                                        </Badge>
                                                    )}
                                                </div>
                                            </TableCell>
                                            <TableCell className="text-muted-foreground text-xs">
                                                <span className="lg:hidden">
                                                    Uploaded{" "}
                                                </span>
                                                {formatTimeSinceUpload(item)}
                                            </TableCell>
                                            <TableCell className="font-semibold max-lg:ml-auto">
                                                {formatMoney(item.price)}
                                            </TableCell>
                                            <TableCell className="max-lg:inline-flex max-lg:items-center max-lg:gap-1">
                                                <Eye
                                                    aria-hidden="true"
                                                    className="text-muted-foreground size-4 lg:hidden"
                                                />
                                                <span className="sr-only lg:hidden">
                                                    Views{" "}
                                                </span>
                                                {item.view_count ?? 0}
                                            </TableCell>
                                            <TableCell className="max-lg:inline-flex max-lg:items-center max-lg:gap-1">
                                                <Heart
                                                    aria-hidden="true"
                                                    className="text-muted-foreground size-4 lg:hidden"
                                                />
                                                <span className="sr-only lg:hidden">
                                                    Favorites{" "}
                                                </span>
                                                {item.favourite_count ?? 0}
                                            </TableCell>
                                            <TableCell className="text-right max-lg:ml-auto">
                                                <div className="flex justify-end gap-2">
                                                    {relistEnabled &&
                                                    canRelist(item) ? (
                                                        <Button
                                                            variant="outline"
                                                            size="sm"
                                                            disabled={
                                                                relists.pending !==
                                                                    null ||
                                                                openRelistItems.has(
                                                                    item.id,
                                                                )
                                                            }
                                                            onClick={() =>
                                                                setRelistTarget(
                                                                    item,
                                                                )
                                                            }
                                                        >
                                                            {relists.pending ===
                                                            item.id ? (
                                                                <LoaderCircle className="h-3.5 w-3.5 animate-spin" />
                                                            ) : (
                                                                <Repeat2 className="h-3.5 w-3.5" />
                                                            )}
                                                            Relist
                                                        </Button>
                                                    ) : null}
                                                    <Button
                                                        variant="outline"
                                                        size="sm"
                                                        disabled={!item.url}
                                                        onClick={() =>
                                                            openListing(
                                                                item.url,
                                                            )
                                                        }
                                                    >
                                                        <ArrowUpRight className="h-3.5 w-3.5" />
                                                        Open
                                                    </Button>
                                                </div>
                                            </TableCell>
                                        </TableRow>
                                    );
                                })}
                            </TableBody>
                        </Table>
                    ) : (
                        <div className="flex h-64 flex-col items-center justify-center text-center">
                            <Store className="text-muted-foreground/30 mb-2 h-8 w-8" />
                            <p className="text-muted-foreground font-medium">
                                No listings found
                            </p>
                            <p className="text-muted-foreground/70 text-xs">
                                Your linked Vinted listings will appear here
                                once they are available via the wardrobe API.
                            </p>
                        </div>
                    )}
                </CardContent>
            </Card>

            {pagination && pagination.total_pages > 1 ? (
                <div className="flex items-center justify-center gap-4">
                    <Button
                        aria-label="Previous page"
                        variant="outline"
                        size="icon"
                        onClick={() =>
                            setPage((current) => Math.max(1, current - 1))
                        }
                        disabled={page === 1 || loading}
                    >
                        <ChevronLeft className="h-4 w-4" />
                    </Button>
                    <span className="text-sm font-medium">
                        Page {page} of {pagination.total_pages}
                    </span>
                    <Button
                        aria-label="Next page"
                        variant="outline"
                        size="icon"
                        onClick={() =>
                            setPage((current) =>
                                Math.min(pagination.total_pages, current + 1),
                            )
                        }
                        disabled={page === pagination.total_pages || loading}
                    >
                        <ChevronRight className="h-4 w-4" />
                    </Button>
                </div>
            ) : null}

            <RelistDialog
                // A new key starts each listing with its own price.
                key={relistTarget?.id ?? "none"}
                target={relistTarget}
                onCancel={() => setRelistTarget(null)}
                onConfirm={(price) => {
                    const target = relistTarget;
                    setRelistTarget(null);
                    if (target) void relists.start(target.id, price);
                }}
            />
        </div>
    );
}
