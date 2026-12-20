"use client";

import { createContext, useCallback, useContext, useEffect, useMemo, useRef, useState } from "react";
import { useRouter } from "next/navigation";
import type { FeePresets } from "@/lib/finance/fees";
import type { PurchasePrefill } from "@/lib/finance/prefill";
import { PurchaseDialog } from "./purchase-dialog";
import { SaleDialog, type SaleItem, type SalePrefill } from "./sale-dialog";

export type FinanceClientSettings = {
    baseCurrency: string;
    feePresets: FeePresets;
    todayKey: string;
};

type FinanceContextValue = FinanceClientSettings & {
    openPurchase: (prefill?: PurchasePrefill | null) => void;
    openSale: (items: SaleItem[], prefill?: SalePrefill | null) => void;
};

const FinanceContext = createContext<FinanceContextValue | null>(null);

export function useFinance() {
    const context = useContext(FinanceContext);
    if (!context) throw new Error("useFinance must be used inside FinanceProvider");
    return context;
}

function isTyping(target: EventTarget | null) {
    if (!(target instanceof HTMLElement)) return false;
    return target.isContentEditable || ["INPUT", "TEXTAREA", "SELECT"].includes(target.tagName);
}

export function FinanceProvider({
    settings,
    children,
}: {
    settings: FinanceClientSettings;
    children: React.ReactNode;
}) {
    // Each opening gets a new key so the dialog starts from its prefill.
    const [purchase, setPurchase] = useState<{ key: number; prefill: PurchasePrefill | null } | null>(null);
    const [sale, setSale] = useState<{ key: number; items: SaleItem[]; prefill: SalePrefill | null } | null>(null);
    const counter = useRef(0);

    const openPurchase = useCallback((prefill?: PurchasePrefill | null) => {
        counter.current += 1;
        setPurchase({ key: counter.current, prefill: prefill ?? null });
    }, []);
    const openSale = useCallback((items: SaleItem[], prefill?: SalePrefill | null) => {
        if (items.length === 0) return;
        counter.current += 1;
        setSale({ key: counter.current, items, prefill: prefill ?? null });
    }, []);

    // "N" adds a purchase from anywhere in Finance.
    useEffect(() => {
        const onKeyDown = (event: KeyboardEvent) => {
            if (event.key.toLowerCase() !== "n" || event.metaKey || event.ctrlKey || event.altKey) return;
            if (isTyping(event.target) || document.querySelector("[role=dialog]")) return;
            event.preventDefault();
            openPurchase();
        };
        window.addEventListener("keydown", onKeyDown);
        return () => window.removeEventListener("keydown", onKeyDown);
    }, [openPurchase]);

    const value = useMemo(
        () => ({ ...settings, openPurchase, openSale }),
        [settings, openPurchase, openSale],
    );

    return (
        <FinanceContext.Provider value={value}>
            {children}
            {purchase ? (
                <PurchaseDialog
                    key={purchase.key}
                    open
                    onOpenChange={(open) => !open && setPurchase(null)}
                    prefill={purchase.prefill}
                    baseCurrency={settings.baseCurrency}
                    todayKey={settings.todayKey}
                />
            ) : null}
            {sale ? (
                <SaleDialog
                    key={sale.key}
                    open
                    onOpenChange={(open) => !open && setSale(null)}
                    items={sale.items}
                    prefill={sale.prefill}
                    feePresets={settings.feePresets}
                    todayKey={settings.todayKey}
                />
            ) : null}
        </FinanceContext.Provider>
    );
}

/** Opens the purchase dialog once with a prefill from the URL, then tidies the URL. */
export function OpenPurchaseFromUrl({ prefill, cleanHref }: { prefill: PurchasePrefill; cleanHref: string }) {
    const { openPurchase } = useFinance();
    const router = useRouter();
    const done = useRef(false);
    useEffect(() => {
        if (done.current) return;
        done.current = true;
        openPurchase(prefill);
        router.replace(cleanHref, { scroll: false });
    }, [openPurchase, prefill, cleanHref, router]);
    return null;
}
