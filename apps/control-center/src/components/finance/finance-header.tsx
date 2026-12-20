"use client";

import Link from "next/link";
import { usePathname } from "next/navigation";
import { Plus } from "lucide-react";
import { GuideHelpLink } from "@/components/guides/guide-help-link";
import { Button } from "@/components/ui/button";
import { cn } from "@/lib/utils";
import { useFinance } from "./finance-provider";

const TABS = [
    { href: "/finance", label: "Overview" },
    { href: "/finance/inventory", label: "Inventory" },
    { href: "/finance/sales", label: "Sales" },
    { href: "/finance/purchases", label: "Purchases" },
    { href: "/finance/expenses", label: "Expenses" },
    { href: "/finance/reports", label: "Reports" },
    { href: "/finance/settings", label: "Settings" },
] as const;

export function FinanceHeader() {
    const pathname = usePathname();
    const { openPurchase } = useFinance();
    return (
        <div className="space-y-4">
            <div className="flex flex-col justify-between gap-4 sm:flex-row sm:items-end">
                <div>
                    <h1 className="text-2xl font-semibold tracking-tight">Finance</h1>
                    <p className="text-muted-foreground mt-1 text-sm">
                        What you bought, what it sold for and what you kept.
                    </p>
                    <GuideHelpLink href="/guide/finance">Finance guide</GuideHelpLink>
                </div>
                <Button size="sm" onClick={() => openPurchase()} className="self-start sm:self-auto">
                    <Plus /> Add purchase
                    <kbd className="bg-primary-foreground/15 ml-1 hidden rounded px-1 text-[10px] font-medium sm:inline">N</kbd>
                </Button>
            </div>
            <nav aria-label="Finance sections" className="-mx-1 overflow-x-auto border-b">
                <ul className="flex min-w-max gap-1 px-1">
                    {TABS.map((tab) => {
                        const active = tab.href === "/finance" ? pathname === "/finance" : pathname.startsWith(tab.href);
                        return (
                            <li key={tab.href}>
                                <Link
                                    href={tab.href}
                                    aria-current={active ? "page" : undefined}
                                    className={cn(
                                        "focus-visible:ring-ring -mb-px inline-flex min-h-10 items-center border-b-2 px-3 text-sm font-medium transition-colors focus-visible:ring-2 focus-visible:outline-none",
                                        active
                                            ? "border-primary text-foreground"
                                            : "text-muted-foreground hover:text-foreground border-transparent",
                                    )}
                                >
                                    {tab.label}
                                </Link>
                            </li>
                        );
                    })}
                </ul>
            </nav>
        </div>
    );
}
