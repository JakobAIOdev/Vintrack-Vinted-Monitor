export const FINANCE_PLATFORMS = [
    "vinted",
    "ebay",
    "kleinanzeigen",
    "depop",
    "shop",
    "other",
] as const;
export type FinancePlatform = (typeof FINANCE_PLATFORMS)[number];

export const PLATFORM_LABELS: Record<FinancePlatform, string> = {
    vinted: "Vinted",
    ebay: "eBay",
    kleinanzeigen: "Kleinanzeigen",
    depop: "Depop",
    shop: "Shop / flea market",
    other: "Other",
};

export const ITEM_STATUSES = [
    "in_stock",
    "listed",
    "reserved",
    "sold",
    "kept",
    "written_off",
] as const;
export type ItemStatus = (typeof ITEM_STATUSES)[number];

export const ITEM_STATUS_LABELS: Record<ItemStatus, string> = {
    in_stock: "In stock",
    listed: "Listed",
    reserved: "Reserved",
    sold: "Sold",
    kept: "Kept",
    written_off: "Written off",
};

/** Items that still tie up capital and can be sold. */
export const UNSOLD_STATUSES: readonly ItemStatus[] = [
    "in_stock",
    "listed",
    "reserved",
];

/** Statuses a member may set by hand; "sold" only comes from a sale. */
export const MANUAL_ITEM_STATUSES: readonly ItemStatus[] = [
    "in_stock",
    "listed",
    "reserved",
    "kept",
    "written_off",
];

export const SALE_STATUSES = [
    "pending",
    "completed",
    "returned",
    "cancelled",
] as const;
export type SaleStatus = (typeof SALE_STATUSES)[number];

export const SALE_STATUS_LABELS: Record<SaleStatus, string> = {
    pending: "Awaiting payout",
    completed: "Paid out",
    returned: "Returned",
    cancelled: "Cancelled",
};

/** Sales that count towards revenue and profit. */
export const COUNTED_SALE_STATUSES: readonly SaleStatus[] = [
    "pending",
    "completed",
];

export const EXPENSE_CATEGORIES = [
    "packaging",
    "shipping_supplies",
    "boosts",
    "subscriptions",
    "travel",
    "other",
] as const;
export type ExpenseCategory = (typeof EXPENSE_CATEGORIES)[number];

export const EXPENSE_CATEGORY_LABELS: Record<ExpenseCategory, string> = {
    packaging: "Packaging",
    shipping_supplies: "Shipping supplies",
    boosts: "Boosts & bumps",
    subscriptions: "Subscriptions",
    travel: "Travel",
    other: "Other",
};

export const FINANCE_CURRENCIES = [
    "EUR",
    "GBP",
    "PLN",
    "CZK",
    "SEK",
    "DKK",
    "HUF",
    "RON",
    "CHF",
    "USD",
] as const;
export type FinanceCurrency = (typeof FINANCE_CURRENCIES)[number];

export function isFinancePlatform(value: unknown): value is FinancePlatform {
    return FINANCE_PLATFORMS.includes(value as FinancePlatform);
}

export function isItemStatus(value: unknown): value is ItemStatus {
    return ITEM_STATUSES.includes(value as ItemStatus);
}

export function isSaleStatus(value: unknown): value is SaleStatus {
    return SALE_STATUSES.includes(value as SaleStatus);
}

export function isExpenseCategory(value: unknown): value is ExpenseCategory {
    return EXPENSE_CATEGORIES.includes(value as ExpenseCategory);
}

export function isFinanceCurrency(value: unknown): value is FinanceCurrency {
    return FINANCE_CURRENCIES.includes(value as FinanceCurrency);
}

/** Largest amount accepted in any single field: 1,000,000.00. */
export const MAX_AMOUNT_MINOR = 100_000_000;
