"use client";

import { usePathname } from "next/navigation";
import {
    createContext,
    useCallback,
    useContext,
    useEffect,
    useRef,
    useState,
} from "react";

type AccountContextType = {
    linked: boolean;
    sessionActive: boolean;
    invalidateSession: () => void;
    checkoutEnabled: boolean;
    financeEnabled: boolean;
    marketSignalsAvailable: boolean;
    loading: boolean;
    domain: string | null;
    likedIds: Set<number>;
    addLike: (id: number) => void;
    removeLike: (id: number) => void;
    syncLikes: (ids: number[]) => void;
};

const AccountContext = createContext<AccountContextType>({
    linked: false,
    sessionActive: false,
    invalidateSession: () => {},
    checkoutEnabled: false,
    financeEnabled: false,
    marketSignalsAvailable: false,
    loading: true,
    domain: null,
    likedIds: new Set(),
    addLike: () => {},
    removeLike: () => {},
    syncLikes: () => {},
});

export function AccountProvider({
    children,
    checkoutEnabled = false,
    financeEnabled = false,
    marketSignalsAvailable = false,
}: {
    children: React.ReactNode;
    checkoutEnabled?: boolean;
    financeEnabled?: boolean;
    marketSignalsAvailable?: boolean;
}) {
    const onAccountPage = usePathname() === "/account";
    const [sessionActive, setSessionActive] = useState(false);
    const [linked, setLinked] = useState(false);
    const [loading, setLoading] = useState(true);
    const [domain, setDomain] = useState<string | null>(null);
    const [likedIds, setLikedIds] = useState<Set<number>>(new Set());

    const pendingCheck = useRef<AbortController | null>(null);
    const invalidateSession = useCallback(() => {
        pendingCheck.current?.abort();
        setSessionActive(false);
    }, []);

    // The dashboard layout persists across navigation, including account changes.
    useEffect(() => {
        let shouldPoll = false;

        async function checkSession() {
            pendingCheck.current?.abort();
            const request = new AbortController();
            pendingCheck.current = request;
            const { signal } = request;
            try {
                const res = await fetch("/api/account", {
                    cache: "no-store",
                    signal,
                });
                const data = res.ok ? await res.json() : null;
                if (signal.aborted) return;
                const isLinked = data?.linked === true;
                shouldPoll = isLinked || !res.ok;
                setLinked(isLinked);
                setSessionActive(
                    isLinked &&
                        data.status === "active" &&
                        !data.requires_browser_reauth &&
                        !data.requires_browser_sync,
                );
                setDomain(
                    isLinked && typeof data.domain === "string"
                        ? data.domain
                        : null,
                );
            } catch {
                if (signal.aborted) return;
                shouldPoll = true;
                setLinked(false);
                setSessionActive(false);
                setDomain(null);
            } finally {
                if (!signal.aborted) setLoading(false);
            }
        }

        function checkWhenVisible() {
            if (!document.hidden) void checkSession();
        }

        void checkSession();
        const timer = window.setInterval(() => {
            if (shouldPoll) checkWhenVisible();
        }, 60_000);
        document.addEventListener("visibilitychange", checkWhenVisible);
        return () => {
            pendingCheck.current?.abort();
            window.clearInterval(timer);
            document.removeEventListener("visibilitychange", checkWhenVisible);
        };
    }, [onAccountPage]);

    useEffect(() => {
        if (!sessionActive) return;
        const controller = new AbortController();
        const { signal } = controller;
        fetch("/api/items/liked", { signal })
            .then((res) => (res.ok ? res.json() : null))
            .then((data) => {
                if (!signal.aborted && Array.isArray(data?.item_ids)) {
                    setLikedIds(new Set(data.item_ids));
                }
            })
            .catch(() => {});
        return () => controller.abort();
    }, [sessionActive, domain]);

    const addLike = useCallback((id: number) => {
        setLikedIds((prev) => new Set(prev).add(id));
    }, []);

    const removeLike = useCallback((id: number) => {
        setLikedIds((prev) => {
            const next = new Set(prev);
            next.delete(id);
            return next;
        });
    }, []);

    const syncLikes = useCallback((ids: number[]) => {
        setLikedIds((prev) => {
            const next = new Set(prev);
            let changed = false;
            ids.forEach((id) => {
                if (!next.has(id)) {
                    next.add(id);
                    changed = true;
                }
            });
            return changed ? next : prev;
        });
    }, []);

    return (
        <AccountContext.Provider
            value={{
                linked,
                sessionActive,
                invalidateSession,
                checkoutEnabled,
                financeEnabled,
                marketSignalsAvailable,
                loading,
                domain,
                likedIds,
                addLike,
                removeLike,
                syncLikes,
            }}
        >
            {children}
        </AccountContext.Provider>
    );
}

export function useVintedAccount() {
    return useContext(AccountContext);
}
