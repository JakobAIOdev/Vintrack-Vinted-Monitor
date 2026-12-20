import {
    isFinanceCurrency,
    type FinanceCurrency,
    type FinancePlatform,
} from "./constants.ts";
import { parseMoney } from "./money.ts";
import { isDayKey } from "./periods.ts";

// ---------------------------------------------------------------- export --

export type CsvColumn<T> = {
    header: string;
    value: (row: T) => string | number | null | undefined;
};

/**
 * Quotes a cell and defuses spreadsheet formulas: text starting with
 * = + - @ or a control character is prefixed with an apostrophe, so opening
 * the export in Excel or Sheets never runs it. Numbers are written as is.
 */
export function csvCell(value: string | number | null | undefined) {
    if (value === null || value === undefined) return "";
    if (typeof value === "number") {
        return Number.isFinite(value) ? String(value) : "";
    }
    let text = value;
    if (/^[=+\-@\t\r]/.test(text)) text = `'${text}`;
    if (/[",\r\n;]/.test(text) || text !== text.trim()) {
        text = `"${text.replace(/"/g, '""')}"`;
    }
    return text;
}

export function toCsv<T>(rows: readonly T[], columns: readonly CsvColumn<T>[]) {
    const lines = [columns.map((column) => csvCell(column.header)).join(",")];
    for (const row of rows) {
        lines.push(columns.map((column) => csvCell(column.value(row))).join(","));
    }
    return `${lines.join("\r\n")}\r\n`;
}

/** Minor units as a plain "12.50" so spreadsheets read them as numbers. */
export function csvAmount(minor: number | null | undefined) {
    if (minor === null || minor === undefined) return null;
    return Math.round(minor) / 100;
}

// ---------------------------------------------------------------- parsing --

export const MAX_IMPORT_ROWS = 2000;
// Stays below the 1 MB default body limit for server actions.
export const MAX_IMPORT_BYTES = 900_000;

function detectDelimiter(firstLine: string) {
    const candidates = [",", ";", "\t"] as const;
    let best: string = ",";
    let bestCount = 0;
    for (const candidate of candidates) {
        const count = firstLine.split(candidate).length - 1;
        if (count > bestCount) {
            best = candidate;
            bestCount = count;
        }
    }
    return best;
}

/** RFC 4180 parser with quoted fields, CRLF and ; or tab delimiters. */
export function parseCsv(text: string, maxRows = MAX_IMPORT_ROWS + 1) {
    const source = text.replace(/^﻿/, "");
    const firstLineEnd = source.search(/\r?\n/);
    const delimiter = detectDelimiter(
        firstLineEnd === -1 ? source : source.slice(0, firstLineEnd),
    );
    const rows: string[][] = [];
    let row: string[] = [];
    let cell = "";
    let quoted = false;
    let truncated = false;

    const endRow = () => {
        row.push(cell);
        cell = "";
        if (row.some((value) => value.trim() !== "")) {
            if (rows.length >= maxRows) truncated = true;
            else rows.push(row);
        }
        row = [];
    };

    for (let i = 0; i < source.length && !truncated; i++) {
        const char = source[i];
        if (quoted) {
            if (char === '"') {
                if (source[i + 1] === '"') {
                    cell += '"';
                    i++;
                } else quoted = false;
            } else cell += char;
        } else if (char === '"' && cell === "") {
            quoted = true;
        } else if (char === delimiter) {
            row.push(cell);
            cell = "";
        } else if (char === "\n" || char === "\r") {
            if (char === "\r" && source[i + 1] === "\n") i++;
            endRow();
        } else cell += char;
    }
    if (!truncated && (cell !== "" || row.length > 0)) endRow();
    return { rows, truncated };
}

// -------------------------------------------------------------- importing --

export const IMPORT_FIELDS = [
    "title",
    "brand",
    "size",
    "category",
    "condition",
    "storage_location",
    "notes",
    "tags",
    "currency",
    "purchase_price",
    "purchase_date",
    "purchase_platform",
    "sale_price",
    "sale_date",
    "sale_platform",
    "sale_fee",
    "sale_shipping_cost",
] as const;
export type ImportField = (typeof IMPORT_FIELDS)[number];

export const IMPORT_FIELD_LABELS: Record<ImportField, string> = {
    title: "Title",
    brand: "Brand",
    size: "Size",
    category: "Category",
    condition: "Condition",
    storage_location: "Storage location",
    notes: "Notes",
    tags: "Tags",
    currency: "Currency",
    purchase_price: "Purchase price",
    purchase_date: "Purchase date",
    purchase_platform: "Bought on",
    sale_price: "Sale price",
    sale_date: "Sale date",
    sale_platform: "Sold on",
    sale_fee: "Sale fee",
    sale_shipping_cost: "Shipping cost (sale)",
};

const SYNONYMS: Record<ImportField, string[]> = {
    title: ["title", "titel", "name", "artikel", "item", "bezeichnung", "produkt", "product", "artikelname"],
    brand: ["brand", "marke", "hersteller"],
    size: ["size", "groesse", "grosse"],
    category: ["category", "kategorie", "type", "typ"],
    condition: ["condition", "zustand"],
    storage_location: ["location", "lagerort", "storage", "storagelocation", "ort", "lager"],
    notes: ["notes", "note", "notiz", "notizen", "comment", "kommentar", "bemerkung", "bemerkungen"],
    tags: ["tags", "tag", "labels"],
    currency: ["currency", "waehrung"],
    purchase_price: ["purchaseprice", "einkaufspreis", "ek", "cost", "kosten", "einkauf", "buyprice", "boughtfor", "purchase", "ekpreis", "kaufpreis"],
    purchase_date: ["purchasedate", "einkaufsdatum", "kaufdatum", "boughton", "buydate", "gekauftam", "datumeinkauf"],
    purchase_platform: ["purchaseplatform", "source", "quelle", "gekauftauf", "einkaufsplattform", "boughtfrom", "boughtat"],
    sale_price: ["saleprice", "verkaufspreis", "vk", "soldprice", "soldfor", "verkauf", "vkpreis", "sellprice"],
    sale_date: ["saledate", "verkaufsdatum", "solddate", "verkauftam", "datumverkauf", "selldate"],
    sale_platform: ["saleplatform", "verkaufsplattform", "platform", "plattform", "verkauftauf", "soldvia", "marketplace"],
    sale_fee: ["fee", "fees", "gebuehr", "gebuehren", "platformfee", "verkaufsgebuehr", "provision"],
    sale_shipping_cost: ["shipping", "versand", "versandkosten", "shippingcost", "porto"],
};

export function normalizeHeader(header: string) {
    return header
        .toLowerCase()
        .replace(/ä/g, "ae")
        .replace(/ö/g, "oe")
        .replace(/ü/g, "ue")
        .replace(/ß/g, "ss")
        .replace(/[^a-z0-9]/g, "");
}

export type ImportMapping = Partial<Record<ImportField, number>>;

export function guessMapping(headers: readonly string[]): ImportMapping {
    const mapping: ImportMapping = {};
    const used = new Set<number>();
    const normalized = headers.map(normalizeHeader);
    for (const field of IMPORT_FIELDS) {
        const index = normalized.findIndex(
            (header, i) => !used.has(i) && SYNONYMS[field].includes(header),
        );
        if (index >= 0) {
            mapping[field] = index;
            used.add(index);
        }
    }
    return mapping;
}

export function parsePlatform(value: string, fallback: FinancePlatform): FinancePlatform {
    const text = normalizeHeader(value);
    if (!text) return fallback;
    if (text.includes("kleinanzeigen") || text === "ebayka") return "kleinanzeigen";
    if (text.includes("ebay")) return "ebay";
    if (text.includes("vinted")) return "vinted";
    if (text.includes("depop")) return "depop";
    if (["shop", "laden", "flohmarkt", "fleamarket", "store", "markt", "local", "lokal"].some((word) => text.includes(word))) {
        return "shop";
    }
    return "other";
}

/** Reads 2026-03-01, 01.03.2026, 1.3.26 or 01/03/2026 (day first). */
export function parseDateKey(value: string): string | null {
    const text = value.trim();
    if (!text) return null;
    const iso = /^(\d{4})-(\d{1,2})-(\d{1,2})(?:[T\s].*)?$/.exec(text);
    let year: number;
    let month: number;
    let day: number;
    if (iso) {
        [year, month, day] = [Number(iso[1]), Number(iso[2]), Number(iso[3])];
    } else {
        const european = /^(\d{1,2})[./](\d{1,2})[./](\d{2}|\d{4})$/.exec(text);
        if (!european) return null;
        day = Number(european[1]);
        month = Number(european[2]);
        year = Number(european[3]);
        if (year < 100) year += 2000;
    }
    const key = `${year}-${String(month).padStart(2, "0")}-${String(day).padStart(2, "0")}`;
    return isDayKey(key) ? key : null;
}

export function parseTags(value: string) {
    return [
        ...new Set(
            value
                .split(/[,;|#]/)
                .map((tag) => tag.trim().toLowerCase().slice(0, 30))
                .filter(Boolean),
        ),
    ].slice(0, 10);
}

export type ImportRow = {
    line: number;
    title: string;
    brand: string | null;
    size: string | null;
    category: string | null;
    condition: string | null;
    storageLocation: string | null;
    notes: string | null;
    tags: string[];
    currency: FinanceCurrency;
    purchasePrice: number;
    purchaseKey: string;
    purchasePlatform: FinancePlatform;
    sale: null | {
        price: number;
        key: string;
        platform: FinancePlatform;
        fee: number;
        shippingCost: number;
    };
};

export type ImportError = { line: number; message: string };

export function buildImportRows(
    rows: readonly string[][],
    mapping: ImportMapping,
    defaults: {
        currency: FinanceCurrency;
        platform: FinancePlatform;
        todayKey: string;
    },
) {
    const valid: ImportRow[] = [];
    const errors: ImportError[] = [];
    if (mapping.title === undefined) {
        return {
            rows: valid,
            errors: [{ line: 1, message: "Choose which column holds the title." }],
        };
    }
    rows.forEach((cells, index) => {
        const line = index + 2; // header is line 1
        const read = (field: ImportField, max = 300) => {
            const column = mapping[field];
            if (column === undefined) return "";
            return (cells[column] ?? "").trim().slice(0, max);
        };
        const optional = (field: ImportField, max?: number) => read(field, max) || null;
        const amount = (field: ImportField, label: string) => {
            const raw = read(field);
            if (!raw) return { value: null, error: null };
            const value = parseMoney(raw);
            return value === null
                ? { value: null, error: `${label} "${raw}" is not an amount.` }
                : { value, error: null };
        };

        const title = read("title");
        if (!title) {
            errors.push({ line, message: "Title is empty." });
            return;
        }
        const currencyText = read("currency").toUpperCase();
        const currency = isFinanceCurrency(currencyText) ? currencyText : defaults.currency;

        const purchase = amount("purchase_price", "Purchase price");
        const salePrice = amount("sale_price", "Sale price");
        const fee = amount("sale_fee", "Sale fee");
        const shipping = amount("sale_shipping_cost", "Shipping cost");
        const amountError = [purchase, salePrice, fee, shipping].find((entry) => entry.error)?.error;
        if (amountError) {
            errors.push({ line, message: amountError });
            return;
        }

        const purchaseDateText = read("purchase_date");
        const purchaseKey = purchaseDateText ? parseDateKey(purchaseDateText) : defaults.todayKey;
        if (!purchaseKey) {
            errors.push({ line, message: `Purchase date "${purchaseDateText}" is not a date.` });
            return;
        }
        const saleDateText = read("sale_date");
        const saleKey = saleDateText ? parseDateKey(saleDateText) : null;
        if (saleDateText && !saleKey) {
            errors.push({ line, message: `Sale date "${saleDateText}" is not a date.` });
            return;
        }
        if (saleKey && salePrice.value === null) {
            errors.push({ line, message: "Sale date is set but the sale price is empty." });
            return;
        }

        const purchasePlatform = parsePlatform(read("purchase_platform"), defaults.platform);
        valid.push({
            line,
            title,
            brand: optional("brand", 100),
            size: optional("size", 50),
            category: optional("category", 100),
            condition: optional("condition", 100),
            storageLocation: optional("storage_location", 100),
            notes: optional("notes", 2000),
            tags: parseTags(read("tags")),
            currency,
            purchasePrice: purchase.value ?? 0,
            purchaseKey,
            purchasePlatform,
            sale:
                salePrice.value === null
                    ? null
                    : {
                          price: salePrice.value,
                          key: saleKey ?? (purchaseKey > defaults.todayKey ? purchaseKey : defaults.todayKey),
                          platform: parsePlatform(read("sale_platform"), purchasePlatform),
                          fee: fee.value ?? 0,
                          shippingCost: shipping.value ?? 0,
                      },
        });
    });
    return { rows: valid, errors };
}
