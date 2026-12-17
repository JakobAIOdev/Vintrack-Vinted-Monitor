"use client";

import { LinkAccountPrompt } from "@/components/account/link-account-prompt";
import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { toast } from "sonner";
import {
    ArrowLeft,
    HandCoins,
    Inbox,
    Loader2,
    MessageCircle,
    ReceiptText,
    RefreshCw,
    Send,
    XCircle,
} from "lucide-react";
import { Button } from "@/components/ui/button";
import { useVintedAccount } from "@/components/account-provider";
import { cn } from "@/lib/utils";

type InboxConversation = {
    id: string;
    item_count?: number;
    description?: string;
    unread?: boolean;
    updated_at?: string;
    opposite_user?: {
        id?: number;
        login?: string;
        photo?: { url?: string | null } | null;
    } | null;
    item_photos?: Array<{ url?: string | null }> | null;
};

type InboxPagination = {
    has_next: boolean;
    next_cursor: string | null;
};

type ChatOffer = {
    price: string | null;
    status: string;
    statusTitle: string;
};

type ChatReply = {
    id: string;
    kind: "message" | "offer" | "status";
    body: string;
    createdAt: string | null;
    userId: number | null;
    isOwn: boolean;
    isSystem: boolean;
    isHidden: boolean;
    photos: string[];
    offer: ChatOffer | null;
};

type ThreadMeta = {
    kind: "offer" | "declined" | "accepted" | "counter" | "info";
    title: string;
    description: string;
    amount?: string | null;
};

type JsonRecord = Record<string, unknown>;

const INBOX_PAGE_SIZE = 25;

function readInboxPagination(value: unknown): InboxPagination | null {
    const record = asRecord(value);
    if (!record) {
        return null;
    }
    const hasNext = Boolean(record.has_next);
    const cursor = toStringValue(record.next_cursor);
    return {
        has_next: hasNext,
        next_cursor: hasNext && cursor ? cursor : null,
    };
}

function toNumber(value: unknown): number | null {
    if (typeof value === "number" && Number.isFinite(value)) {
        return value;
    }
    if (typeof value === "string" && value.trim()) {
        const parsed = Number(value);
        return Number.isFinite(parsed) ? parsed : null;
    }
    return null;
}

function toStringValue(value: unknown): string {
    return typeof value === "string" ? value : "";
}

function asRecord(value: unknown): JsonRecord | null {
    if (!value || typeof value !== "object" || Array.isArray(value)) {
        return null;
    }
    return value as JsonRecord;
}

// Reads the conversation contract served by vinted-service
// (GET /api/messages/conversations/{id}).
function normalizeReplies(payload: unknown): ChatReply[] {
    const root = asRecord(payload);
    const currentUserId = toNumber(root?.current_user_id);
    const messages = Array.isArray(root?.messages) ? root.messages : [];

    return messages
        .map((raw: unknown, index: number): ChatReply | null => {
            const record = asRecord(raw);
            if (!record) {
                return null;
            }
            const kind =
                record.kind === "offer" || record.kind === "status"
                    ? record.kind
                    : "message";
            const userId = toNumber(record.user_id);
            const offerRecord = asRecord(record.offer);
            const photos = (Array.isArray(record.photos) ? record.photos : [])
                .map((photo: unknown) => toStringValue(asRecord(photo)?.url))
                .filter((url: string) => url.startsWith("https://"));
            const createdAt = toStringValue(record.created_at) || null;

            return {
                id:
                    toStringValue(record.id) ||
                    `${kind}-${createdAt ?? "reply"}-${index}`,
                kind,
                body: toStringValue(record.body),
                createdAt,
                userId,
                isOwn:
                    currentUserId !== null &&
                    userId !== null &&
                    userId === currentUserId,
                isSystem: Boolean(record.is_system),
                isHidden: Boolean(record.is_hidden),
                photos,
                offer: offerRecord
                    ? {
                          price: toStringValue(offerRecord.price) || null,
                          status: toStringValue(offerRecord.status),
                          statusTitle: toStringValue(offerRecord.status_title),
                      }
                    : null,
            };
        })
        .filter((reply): reply is ChatReply => Boolean(reply))
        .sort((a, b) => {
            const aTime = a.createdAt ? Date.parse(a.createdAt) : 0;
            const bTime = b.createdAt ? Date.parse(b.createdAt) : 0;
            return aTime - bTime;
        });
}

function classifyOfferState(text: string): ThreadMeta["kind"] {
    const normalized = text.toLowerCase();
    if (normalized.includes("abgelehnt") || normalized.includes("declined")) {
        return "declined";
    }
    if (normalized.includes("angenommen") || normalized.includes("accepted")) {
        return "accepted";
    }
    if (normalized.includes("gegenangebot") || normalized.includes("counter")) {
        return "counter";
    }
    if (normalized.includes("angebot") || normalized.includes("offer")) {
        return "offer";
    }
    return "info";
}

// The newest offer in the thread decides the summary card.
function extractThreadMeta(replies: ChatReply[]): ThreadMeta | null {
    const latestOffer = [...replies]
        .reverse()
        .find((reply) => reply.kind === "offer" && reply.offer);
    if (!latestOffer?.offer) {
        return null;
    }

    const { price, status, statusTitle } = latestOffer.offer;
    const stateText = statusTitle || status;
    const classified = classifyOfferState(stateText);
    const kind = classified === "info" ? "offer" : classified;

    return {
        kind,
        title:
            kind === "declined"
                ? "Offer Declined"
                : kind === "accepted"
                  ? "Offer Accepted"
                  : kind === "counter"
                    ? "Counter Offer"
                    : "Offer Activity",
        description:
            statusTitle ||
            (price ? `Offer in this thread: ${price}` : "Offer in this thread"),
        amount: price,
    };
}

function replyText(reply: ChatReply): string {
    if (reply.isHidden) {
        return "Vinted hid this message.";
    }
    if (reply.body) {
        return reply.body;
    }
    if (reply.offer) {
        return reply.offer.price ? `Offer: ${reply.offer.price}` : "Offer";
    }
    return "";
}

function formatThreadTime(value?: string | null) {
    if (!value) return "";
    const date = new Date(value);
    if (Number.isNaN(date.getTime())) {
        return value;
    }
    return new Intl.DateTimeFormat("de-DE", {
        day: "2-digit",
        month: "2-digit",
        hour: "2-digit",
        minute: "2-digit",
    }).format(date);
}

function formatConversationTime(value?: string) {
    if (!value) return "";
    const date = new Date(value);
    if (Number.isNaN(date.getTime())) {
        return value;
    }
    return new Intl.DateTimeFormat("de-DE", {
        day: "2-digit",
        month: "2-digit",
        hour: "2-digit",
        minute: "2-digit",
    }).format(date);
}

export function ChatsClient() {
    const { linked, loading: accountLoading } = useVintedAccount();
    const [conversations, setConversations] = useState<InboxConversation[]>([]);
    const [pagination, setPagination] = useState<InboxPagination | null>(null);
    const [selectedConversationId, setSelectedConversationId] = useState<
        string | null
    >(null);
    const [replies, setReplies] = useState<ChatReply[]>([]);
    const [inboxLoading, setInboxLoading] = useState(true);
    const [olderLoading, setOlderLoading] = useState(false);
    const [threadLoading, setThreadLoading] = useState(false);
    const [sending, setSending] = useState(false);
    const [message, setMessage] = useState("");
    const [threadMeta, setThreadMeta] = useState<ThreadMeta | null>(null);
    const [allowReply, setAllowReply] = useState(true);
    const [mobileThreadOpen, setMobileThreadOpen] = useState(false);
    const selectedConversationIdRef = useRef<string | null>(null);

    const selectedConversation = useMemo(
        () =>
            conversations.find(
                (conversation) => conversation.id === selectedConversationId,
            ) ?? null,
        [conversations, selectedConversationId],
    );

    useEffect(() => {
        selectedConversationIdRef.current = selectedConversationId;
    }, [selectedConversationId]);

    const fetchInbox = useCallback(async (keepSelection = true) => {
        setInboxLoading(true);
        try {
            const res = await fetch(
                `/api/messages/inbox?per_page=${INBOX_PAGE_SIZE}`,
                {
                    cache: "no-store",
                },
            );
            const data = await res.json();
            if (!res.ok) {
                throw new Error(
                    data.error || `Failed to load inbox (${res.status})`,
                );
            }

            const nextConversations = Array.isArray(data.conversations)
                ? data.conversations
                : [];
            setConversations(nextConversations);

            setPagination(readInboxPagination(data.pagination));

            if (nextConversations.length === 0) {
                setSelectedConversationId(null);
                setMobileThreadOpen(false);
                setReplies([]);
                return;
            }

            const currentSelection = selectedConversationIdRef.current;
            if (
                keepSelection &&
                currentSelection &&
                nextConversations.some(
                    (item: InboxConversation) => item.id === currentSelection,
                )
            ) {
                return;
            }

            setSelectedConversationId(nextConversations[0].id);
        } catch (error) {
            console.error(error);
            toast.error(
                error instanceof Error ? error.message : "Failed to load chats",
            );
        } finally {
            setInboxLoading(false);
        }
    }, []);

    // Appends the next older page; the selection and loaded chats stay.
    const loadOlderInbox = useCallback(async () => {
        const cursor = pagination?.next_cursor;
        if (!cursor || olderLoading) {
            return;
        }
        setOlderLoading(true);
        try {
            const params = new URLSearchParams({
                per_page: String(INBOX_PAGE_SIZE),
                cursor,
            });
            const res = await fetch(`/api/messages/inbox?${params}`, {
                cache: "no-store",
            });
            const data = await res.json();
            if (!res.ok) {
                throw new Error(
                    data.error || `Failed to load older chats (${res.status})`,
                );
            }
            const older: InboxConversation[] = Array.isArray(data.conversations)
                ? data.conversations
                : [];
            setConversations((current) => {
                const known = new Set(current.map((item) => item.id));
                return [
                    ...current,
                    ...older.filter((item) => !known.has(item.id)),
                ];
            });
            setPagination(readInboxPagination(data.pagination));
        } catch (error) {
            console.error(error);
            toast.error(
                error instanceof Error
                    ? error.message
                    : "Failed to load older chats",
            );
        } finally {
            setOlderLoading(false);
        }
    }, [olderLoading, pagination?.next_cursor]);

    const fetchConversation = useCallback(async (conversationId: string) => {
        setThreadLoading(true);
        try {
            const res = await fetch(
                `/api/messages/conversations/${encodeURIComponent(conversationId)}`,
                {
                    cache: "no-store",
                },
            );
            const data = await res.json();
            if (!res.ok) {
                throw new Error(
                    data.error || `Failed to load chat (${res.status})`,
                );
            }

            const nextReplies = normalizeReplies(data);
            setReplies(nextReplies);
            setThreadMeta(extractThreadMeta(nextReplies));
            setAllowReply(data?.conversation?.allow_reply !== false);
        } catch (error) {
            console.error(error);
            setThreadMeta(null);
            setReplies([]);
            setAllowReply(true);
            toast.error(
                error instanceof Error ? error.message : "Failed to load chat",
            );
        } finally {
            setThreadLoading(false);
        }
    }, []);

    useEffect(() => {
        if (linked) {
            void fetchInbox(false);
        }
    }, [fetchInbox, linked]);

    useEffect(() => {
        if (selectedConversationId) {
            void fetchConversation(selectedConversationId);
        }
    }, [fetchConversation, selectedConversationId]);

    async function handleSendReply() {
        if (!linked) {
            toast.error("Link your Vinted account first (Account tab)");
            return;
        }
        if (!selectedConversationId) {
            toast.error("Choose a chat first");
            return;
        }

        const trimmed = message.trim();
        if (!trimmed) {
            return;
        }

        setSending(true);
        try {
            const res = await fetch("/api/messages/reply", {
                method: "POST",
                headers: {
                    "Content-Type": "application/json",
                },
                body: JSON.stringify({
                    conversation_id: selectedConversationId,
                    message: trimmed,
                }),
            });

            const data = await res.json();
            if (!res.ok) {
                throw new Error(data.error || `Reply failed (${res.status})`);
            }

            setMessage("");
            await Promise.all([
                fetchConversation(selectedConversationId),
                fetchInbox(),
            ]);
            toast.success("Reply sent");
        } catch (error) {
            console.error(error);
            toast.error(
                error instanceof Error ? error.message : "Failed to send reply",
            );
        } finally {
            setSending(false);
        }
    }

    const unreadCount = conversations.filter(
        (conversation) => conversation.unread,
    ).length;
    const selectedLogin =
        selectedConversation?.opposite_user?.login || "Vinted user";
    const conversationCountLabel = `${conversations.length}${pagination?.has_next ? "+" : ""}`;
    const selectedImageUrl =
        selectedConversation?.item_photos?.[0]?.url ||
        selectedConversation?.opposite_user?.photo?.url ||
        null;

    if (accountLoading) {
        return (
            <div className="space-y-5">
                <div className="space-y-2">
                    <div className="ui-skeleton h-8 w-28 rounded-md" />
                    <div className="ui-skeleton h-4 w-72 rounded-md" />
                </div>
                <div className="border-border/80 bg-card grid h-[calc(100dvh-11.5rem)] min-h-144 overflow-hidden rounded-xl border lg:grid-cols-[21rem_minmax(0,1fr)]">
                    <div className="border-border/70 border-r">
                        <div className="border-border/70 h-16 border-b" />
                        <div className="space-y-1 p-2">
                            {Array.from({ length: 6 }).map((_, index) => (
                                <div
                                    key={index}
                                    className="ui-skeleton h-17 rounded-lg"
                                />
                            ))}
                        </div>
                    </div>
                    <div className="hidden lg:block">
                        <div className="border-border/70 h-16 border-b" />
                    </div>
                </div>
            </div>
        );
    }

    if (!linked) {
        return (
            <LinkAccountPrompt
                title="Chats"
                icon={MessageCircle}
                description="Read your inbox and reply to sellers directly from Vintrack."
            />
        );
    }

    return (
        <div className="space-y-5">
            <div className="flex items-start justify-between gap-4">
                <div>
                    <h1 className="text-2xl font-semibold tracking-tight">
                        Chats
                    </h1>
                    <p className="text-muted-foreground mt-0.5 text-sm">
                        {pagination
                            ? `${conversationCountLabel} conversation${conversations.length === 1 && !pagination.has_next ? "" : "s"} in your Vinted inbox${unreadCount > 0 ? ` · ${unreadCount} unread` : ""}.`
                            : "Read and reply to your Vinted conversations."}
                    </p>
                </div>
                <Button
                    variant="outline"
                    size="sm"
                    onClick={() => void fetchInbox()}
                    aria-label="Refresh inbox"
                    disabled={inboxLoading}
                    className="shrink-0 gap-1.5"
                >
                    <RefreshCw
                        className={cn(
                            "h-3.5 w-3.5",
                            inboxLoading && "animate-spin",
                        )}
                    />
                    <span className="hidden sm:inline">Refresh</span>
                </Button>
            </div>

            <div className="surface bg-card grid h-[calc(100dvh-11.5rem)] max-h-192 min-h-96 overflow-hidden rounded-xl border lg:grid-cols-[21rem_minmax(0,1fr)]">
                <aside
                    className={cn(
                        "min-h-0 flex-col lg:flex lg:border-r",
                        mobileThreadOpen ? "hidden" : "flex",
                    )}
                >
                    <div className="border-border/70 flex h-16 shrink-0 items-center justify-between border-b px-4">
                        <div>
                            <p className="text-sm font-semibold">Inbox</p>
                            <p className="text-muted-foreground text-xs">
                                {conversationCountLabel}{" "}
                                {pagination?.has_next ? "loaded" : "total"}
                            </p>
                        </div>
                        {unreadCount > 0 && (
                            <span className="bg-primary text-primary-foreground rounded-full px-2 py-0.5 text-[11px] font-semibold">
                                {unreadCount} new
                            </span>
                        )}
                    </div>

                    <div className="min-h-0 flex-1 overflow-y-auto">
                        {inboxLoading && conversations.length === 0 ? (
                            <div className="space-y-1 p-2">
                                {Array.from({ length: 6 }).map((_, index) => (
                                    <div
                                        key={index}
                                        className="ui-skeleton h-17 rounded-lg"
                                    />
                                ))}
                            </div>
                        ) : conversations.length > 0 ? (
                            <div className="divide-border/60 divide-y">
                                {conversations.map((conversation) => {
                                    const active =
                                        conversation.id ===
                                        selectedConversationId;
                                    const imageUrl =
                                        conversation.item_photos?.[0]?.url ||
                                        conversation.opposite_user?.photo
                                            ?.url ||
                                        null;

                                    return (
                                        <button
                                            key={conversation.id}
                                            aria-current={
                                                active ? "true" : undefined
                                            }
                                            type="button"
                                            onClick={() => {
                                                setSelectedConversationId(
                                                    conversation.id,
                                                );
                                                setMobileThreadOpen(true);
                                            }}
                                            className={cn(
                                                "hover:bg-muted/60 focus-visible:bg-muted flex w-full gap-3 px-4 py-3 text-left transition-colors outline-none",
                                                active &&
                                                    "bg-sidebar-accent shadow-[inset_3px_0_0_#10b981]",
                                            )}
                                        >
                                            <div className="bg-muted relative h-12 w-12 shrink-0 overflow-hidden rounded-lg">
                                                {imageUrl ? (
                                                    <img
                                                        src={imageUrl}
                                                        alt={
                                                            conversation.description ||
                                                            conversation
                                                                .opposite_user
                                                                ?.login ||
                                                            "Conversation"
                                                        }
                                                        className="h-full w-full object-cover"
                                                    />
                                                ) : (
                                                    <div className="text-muted-foreground flex h-full w-full items-center justify-center">
                                                        <Inbox className="h-4 w-4" />
                                                    </div>
                                                )}
                                            </div>
                                            <div className="min-w-0 flex-1">
                                                <div className="flex items-center gap-2">
                                                    <p
                                                        className={cn(
                                                            "min-w-0 flex-1 truncate text-sm",
                                                            conversation.unread
                                                                ? "font-semibold"
                                                                : "font-medium",
                                                        )}
                                                    >
                                                        @
                                                        {conversation
                                                            .opposite_user
                                                            ?.login ||
                                                            "unknown"}
                                                    </p>
                                                    <span className="text-muted-foreground shrink-0 text-[10px]">
                                                        {formatConversationTime(
                                                            conversation.updated_at,
                                                        )}
                                                    </span>
                                                </div>
                                                <div className="mt-1 flex items-center gap-2">
                                                    <p className="text-muted-foreground min-w-0 flex-1 truncate text-xs">
                                                        {conversation.description ||
                                                            "Open conversation"}
                                                    </p>
                                                    {conversation.unread && (
                                                        <span className="bg-primary h-2 w-2 shrink-0 rounded-full" />
                                                    )}
                                                </div>
                                                <p className="text-muted-foreground/70 mt-1 text-[10px]">
                                                    {conversation.item_count ||
                                                        0}{" "}
                                                    {conversation.item_count ===
                                                    1
                                                        ? "item"
                                                        : "items"}
                                                </p>
                                            </div>
                                        </button>
                                    );
                                })}
                            </div>
                        ) : (
                            <div className="flex h-full flex-col items-center justify-center px-6 text-center">
                                <Inbox className="text-muted-foreground/50 mb-3 h-7 w-7" />
                                <p className="text-sm font-medium">
                                    No chats found
                                </p>
                                <p className="text-muted-foreground mt-1 max-w-xs text-xs leading-5">
                                    Your Vinted conversations will appear here.
                                </p>
                            </div>
                        )}
                    </div>

                    {pagination?.has_next && pagination.next_cursor && (
                        <div className="border-border/70 flex h-14 shrink-0 items-center justify-center border-t px-3">
                            <Button
                                variant="ghost"
                                size="sm"
                                onClick={() => void loadOlderInbox()}
                                disabled={olderLoading || inboxLoading}
                                aria-busy={olderLoading}
                                className="gap-1.5 text-xs"
                            >
                                {olderLoading && (
                                    <Loader2 className="h-3.5 w-3.5 animate-spin" />
                                )}
                                {olderLoading
                                    ? "Loading older chats…"
                                    : "Load older chats"}
                            </Button>
                        </div>
                    )}
                </aside>

                <section
                    className={cn(
                        "min-h-0 flex-col lg:flex",
                        mobileThreadOpen ? "flex" : "hidden",
                    )}
                >
                    <div className="border-border/70 flex h-16 shrink-0 items-center gap-3 border-b px-3 sm:px-4">
                        <Button
                            variant="ghost"
                            size="icon-sm"
                            className="lg:hidden"
                            aria-label="Back to inbox"
                            onClick={() => setMobileThreadOpen(false)}
                        >
                            <ArrowLeft className="h-4 w-4" />
                        </Button>
                        <div className="bg-muted h-10 w-10 shrink-0 overflow-hidden rounded-lg">
                            {selectedImageUrl ? (
                                <img
                                    src={selectedImageUrl}
                                    alt={
                                        selectedConversation?.opposite_user
                                            ?.login || "Conversation"
                                    }
                                    className="h-full w-full object-cover"
                                />
                            ) : (
                                <div className="text-muted-foreground flex h-full w-full items-center justify-center">
                                    <MessageCircle className="h-4 w-4" />
                                </div>
                            )}
                        </div>
                        <div className="min-w-0 flex-1">
                            <p className="truncate text-sm font-semibold">
                                {selectedConversation
                                    ? `@${selectedConversation.opposite_user?.login || "unknown"}`
                                    : "Conversation"}
                            </p>
                            <p className="text-muted-foreground truncate text-xs">
                                {selectedConversation?.description ||
                                    "Select a conversation from the inbox."}
                            </p>
                        </div>
                        <Button
                            variant="ghost"
                            size="icon-sm"
                            aria-label="Refresh conversation"
                            onClick={() =>
                                selectedConversationId &&
                                void fetchConversation(selectedConversationId)
                            }
                            disabled={!selectedConversationId || threadLoading}
                        >
                            <RefreshCw
                                className={cn(
                                    "h-4 w-4",
                                    threadLoading && "animate-spin",
                                )}
                            />
                        </Button>
                    </div>

                    {selectedConversation ? (
                        <>
                            <div className="bg-muted/15 min-h-0 flex-1 space-y-3 overflow-y-auto px-3 py-4 sm:px-5">
                                {threadMeta && (
                                    <div className="border-border/70 bg-background mx-auto flex max-w-2xl items-start gap-3 rounded-lg border px-3 py-3">
                                        <div
                                            className={cn(
                                                "mt-0.5 flex h-8 w-8 shrink-0 items-center justify-center rounded-md",
                                                threadMeta.kind === "declined"
                                                    ? "bg-rose-500/10 text-rose-600 dark:text-rose-400"
                                                    : threadMeta.kind ===
                                                        "accepted"
                                                      ? "bg-emerald-500/10 text-emerald-600 dark:text-emerald-400"
                                                      : threadMeta.kind ===
                                                          "counter"
                                                        ? "bg-amber-500/10 text-amber-600 dark:text-amber-400"
                                                        : "bg-sky-500/10 text-sky-600 dark:text-sky-400",
                                            )}
                                        >
                                            {threadMeta.kind === "declined" ? (
                                                <XCircle className="h-4 w-4" />
                                            ) : threadMeta.kind ===
                                              "accepted" ? (
                                                <ReceiptText className="h-4 w-4" />
                                            ) : (
                                                <HandCoins className="h-4 w-4" />
                                            )}
                                        </div>
                                        <div className="min-w-0 flex-1">
                                            <div className="flex flex-wrap items-center gap-2">
                                                <p className="text-sm font-medium">
                                                    {threadMeta.title}
                                                </p>
                                                {threadMeta.amount && (
                                                    <span className="bg-muted rounded-md px-1.5 py-0.5 text-[11px] font-medium">
                                                        {threadMeta.amount}
                                                    </span>
                                                )}
                                            </div>
                                            <p className="text-muted-foreground mt-0.5 text-xs leading-5">
                                                {threadMeta.description}
                                            </p>
                                        </div>
                                    </div>
                                )}

                                {threadLoading && replies.length === 0 ? (
                                    <div className="space-y-3">
                                        {Array.from({ length: 5 }).map(
                                            (_, index) => (
                                                <div
                                                    key={index}
                                                    className={cn(
                                                        "ui-skeleton h-16 max-w-[75%] rounded-2xl",
                                                        index % 2 === 0
                                                            ? "mr-auto"
                                                            : "ml-auto",
                                                    )}
                                                />
                                            ),
                                        )}
                                    </div>
                                ) : replies.length > 0 ? (
                                    replies.map((reply) => (
                                        <div
                                            key={reply.id}
                                            className={cn(
                                                "flex",
                                                reply.isOwn
                                                    ? "justify-end"
                                                    : "justify-start",
                                            )}
                                        >
                                            <div
                                                className={cn(
                                                    "max-w-[88%] sm:max-w-[75%]",
                                                    reply.isSystem &&
                                                        "mx-auto max-w-[90%] text-center",
                                                )}
                                            >
                                                {!reply.isSystem && (
                                                    <div
                                                        className={cn(
                                                            "mb-1 flex items-center gap-2 px-1 text-[10px]",
                                                            reply.isOwn &&
                                                                "justify-end",
                                                        )}
                                                    >
                                                        <span className="text-muted-foreground font-medium">
                                                            {reply.isOwn
                                                                ? "You"
                                                                : selectedLogin}
                                                        </span>
                                                        {reply.createdAt && (
                                                            <span className="text-muted-foreground/70">
                                                                {formatThreadTime(
                                                                    reply.createdAt,
                                                                )}
                                                            </span>
                                                        )}
                                                    </div>
                                                )}
                                                <div
                                                    className={cn(
                                                        "px-3.5 py-2.5 text-sm leading-6",
                                                        reply.isSystem
                                                            ? "bg-muted text-muted-foreground rounded-lg text-xs"
                                                            : reply.isOwn
                                                              ? "bg-primary text-primary-foreground rounded-2xl rounded-br-md"
                                                              : "border-border/70 bg-background rounded-2xl rounded-bl-md border",
                                                    )}
                                                >
                                                    {replyText(reply) && (
                                                        <p
                                                            className={cn(
                                                                "wrap-break-words whitespace-pre-wrap",
                                                                reply.isHidden &&
                                                                    "italic opacity-80",
                                                            )}
                                                        >
                                                            {replyText(reply)}
                                                        </p>
                                                    )}
                                                    {reply.offer &&
                                                        reply.body && (
                                                            <p className="mt-1 text-xs font-medium opacity-80">
                                                                {[
                                                                    reply.offer
                                                                        .price,
                                                                    reply.offer
                                                                        .statusTitle,
                                                                ]
                                                                    .filter(
                                                                        Boolean,
                                                                    )
                                                                    .join(
                                                                        " · ",
                                                                    )}
                                                            </p>
                                                        )}
                                                    {reply.photos.length >
                                                        0 && (
                                                        <div
                                                            className={cn(
                                                                "flex flex-wrap gap-1.5",
                                                                replyText(
                                                                    reply,
                                                                ) && "mt-2",
                                                            )}
                                                        >
                                                            {reply.photos.map(
                                                                (url) => (
                                                                    <img
                                                                        key={
                                                                            url
                                                                        }
                                                                        src={
                                                                            url
                                                                        }
                                                                        alt="Photo in this message"
                                                                        className="h-24 w-24 rounded-md object-cover"
                                                                    />
                                                                ),
                                                            )}
                                                        </div>
                                                    )}
                                                </div>
                                            </div>
                                        </div>
                                    ))
                                ) : (
                                    <div className="flex h-full min-h-64 flex-col items-center justify-center text-center">
                                        <MessageCircle className="text-muted-foreground/40 mb-3 h-7 w-7" />
                                        <p className="text-sm font-medium">
                                            No messages loaded
                                        </p>
                                        <p className="text-muted-foreground mt-1 max-w-sm text-xs leading-5">
                                            This Vinted conversation did not
                                            return any readable messages yet.
                                        </p>
                                    </div>
                                )}
                            </div>

                            <div className="border-border/70 bg-card shrink-0 border-t p-3 sm:p-4">
                                {!allowReply && (
                                    <p className="text-muted-foreground mb-2 text-xs">
                                        Vinted does not accept replies in this
                                        conversation.
                                    </p>
                                )}
                                <textarea
                                    value={message}
                                    onChange={(event) =>
                                        setMessage(event.target.value)
                                    }
                                    aria-label="Write a reply"
                                    placeholder="Write a reply"
                                    rows={2}
                                    disabled={!allowReply}
                                    className="border-input bg-background placeholder:text-muted-foreground focus:border-ring focus:ring-ring/20 min-h-18 w-full resize-none rounded-lg border px-3 py-2.5 text-sm transition outline-none focus:ring-2"
                                    maxLength={2000}
                                />
                                <div className="mt-2 flex items-center justify-between gap-3">
                                    <p className="text-muted-foreground text-[11px]">
                                        {message.trim().length}/2000
                                    </p>
                                    <Button
                                        size="sm"
                                        onClick={() => void handleSendReply()}
                                        disabled={
                                            sending ||
                                            !allowReply ||
                                            !message.trim()
                                        }
                                        className="gap-1.5"
                                        aria-busy={sending}
                                    >
                                        {sending ? (
                                            <Loader2 className="h-3.5 w-3.5 animate-spin" />
                                        ) : (
                                            <Send className="h-3.5 w-3.5" />
                                        )}
                                        {sending ? "Sending…" : "Send"}
                                    </Button>
                                </div>
                            </div>
                        </>
                    ) : (
                        <div className="flex min-h-0 flex-1 items-center justify-center px-6">
                            <div className="max-w-sm text-center">
                                <MessageCircle className="text-muted-foreground/40 mx-auto mb-3 h-8 w-8" />
                                <p className="text-sm font-medium">
                                    Choose a conversation
                                </p>
                                <p className="text-muted-foreground mt-1 text-xs leading-5">
                                    Select a chat from the inbox to view the
                                    thread and send a reply.
                                </p>
                            </div>
                        </div>
                    )}
                </section>
            </div>
        </div>
    );
}
