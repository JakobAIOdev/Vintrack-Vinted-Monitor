"use client";

import Link from "next/link";
import { usePathname } from "next/navigation";
import { DropdownMenu } from "radix-ui";
import { Menu } from "lucide-react";

const pages = [
    ["/#product", "Product"],
    ["/vinted-alerts", "Alerts"],
    ["/vinted-price-tracker", "Price tracker"],
    ["/self-hosted-vinted-monitor", "Self-host"],
    ["/guides", "Guides"],
] as const;

export function MarketingNav() {
    const pathname = usePathname();
    const links = pages.map(([href, label]) => (
        <Link
            key={href}
            href={href}
            aria-current={pathname === href ? "page" : undefined}
            className="text-muted-foreground hover:text-foreground aria-current:text-foreground max-lg:hover:bg-muted max-lg:focus:bg-muted transition-colors aria-current:font-semibold max-lg:block max-lg:rounded-md max-lg:px-3 max-lg:py-3"
        >
            {label}
        </Link>
    ));
    return (
        <nav
            aria-label="Marketing navigation"
            className="order-last ml-2 text-sm lg:absolute lg:left-1/2 lg:ml-0 lg:-translate-x-1/2"
        >
            <div className="hidden items-center gap-6 lg:flex">{links}</div>
            <DropdownMenu.Root>
                <DropdownMenu.Trigger
                    aria-label="Browse Vintrack"
                    className="ui-action hover:bg-muted grid size-8 place-items-center rounded-lg lg:hidden"
                >
                    <Menu className="size-5" />
                </DropdownMenu.Trigger>
                <DropdownMenu.Portal>
                    <DropdownMenu.Content
                        align="end"
                        sideOffset={10}
                        className="dashboard-popover bg-popover z-50 w-56 rounded-xl border p-1.5 text-sm shadow-lg lg:hidden"
                    >
                        {links.map((link) => (
                            <DropdownMenu.Item key={link.key} asChild>
                                {link}
                            </DropdownMenu.Item>
                        ))}
                    </DropdownMenu.Content>
                </DropdownMenu.Portal>
            </DropdownMenu.Root>
        </nav>
    );
}
