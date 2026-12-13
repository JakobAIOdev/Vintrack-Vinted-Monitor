"use client";

import Link from "next/link";
import { useRouter } from "next/navigation";
import { cn } from "@/lib/utils";

export function GuideNavigation({
    items,
}: {
    items: { label: string; href: string; active: boolean }[];
}) {
    const router = useRouter();
    return (
        <div>
            <div className="md:hidden">
                <label
                    htmlFor="guide-topic"
                    className="text-muted-foreground mb-2 block text-xs font-medium"
                >
                    Guide topic
                </label>
                <select
                    id="guide-topic"
                    value={items.find((item) => item.active)?.href ?? ""}
                    onChange={(event) => router.push(event.target.value)}
                    className="border-input bg-background text-foreground focus-visible:ring-ring min-h-11 w-full rounded-lg border px-3 text-sm focus-visible:ring-2 focus-visible:outline-none"
                >
                    <option value="" disabled>
                        Choose a topic
                    </option>
                    {items.map((item) => (
                        <option key={item.href} value={item.href}>
                            {item.label}
                        </option>
                    ))}
                </select>
            </div>
            <nav
                aria-label="Guide topics"
                className="surface bg-card hidden flex-wrap gap-1 rounded-xl border p-1 md:flex"
            >
                {items.map((item) => (
                    <Link
                        key={item.href}
                        href={item.href}
                        aria-current={item.active ? "page" : undefined}
                        className={cn(
                            "focus-visible:ring-ring inline-flex min-h-10 items-center rounded-lg px-3 text-sm font-medium transition-colors focus-visible:ring-2 focus-visible:outline-none",
                            item.active
                                ? "bg-primary text-primary-foreground"
                                : "text-muted-foreground hover:text-foreground hover:bg-muted",
                        )}
                    >
                        {item.label}
                    </Link>
                ))}
            </nav>
        </div>
    );
}
