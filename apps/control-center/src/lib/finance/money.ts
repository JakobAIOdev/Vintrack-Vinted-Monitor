import { MAX_AMOUNT_MINOR } from "./constants.ts";

/**
 * Parses a typed amount into minor units. Accepts "12", "12.5", "12,50",
 * "1.234,56", "1,234.56" and a leading or trailing currency sign. Returns null
 * for anything else, including negative amounts.
 */
export function parseMoney(input: string | number | null | undefined) {
    if (input === null || input === undefined) return null;
    if (typeof input === "number") {
        if (!Number.isFinite(input) || input < 0) return null;
        const minor = Math.round(input * 100);
        return minor <= MAX_AMOUNT_MINOR ? minor : null;
    }
    let text = input.trim().replace(/[\s '’]/g, "");
    text = text.replace(/^[^\d.,-]+|[^\d.,]+$/g, "");
    if (!text || text.startsWith("-")) return null;
    if (!/^[\d.,]+$/.test(text)) return null;

    const decimalIndex = Math.max(text.lastIndexOf(","), text.lastIndexOf("."));
    let integerPart = text;
    let fractionPart = "";
    if (decimalIndex >= 0) {
        const separator = text[decimalIndex];
        const digitsAfter = text.length - decimalIndex - 1;
        const mixed = text.includes(",") && text.includes(".");
        const occurrences = text.split(separator).length - 1;
        if (mixed) {
            // "1.234,56" / "1,234.56": the last separator is the decimal one.
            if (digitsAfter > 2) return null;
            integerPart = text.slice(0, decimalIndex);
            fractionPart = text.slice(decimalIndex + 1);
            if (integerPart.includes(separator)) return null;
        } else if (occurrences === 1 && digitsAfter <= 2) {
            integerPart = text.slice(0, decimalIndex);
            fractionPart = text.slice(decimalIndex + 1);
        } else if (digitsAfter !== 3) {
            // A lone separator followed by exactly three digits ("1.234")
            // groups thousands; anything else is ambiguous.
            return null;
        }
    }
    if (/[.,]/.test(integerPart)) {
        // Thousands groups must be complete: "1.234.567", not "12.34.5".
        if (!/^\d{1,3}([.,]\d{3})+$/.test(integerPart)) return null;
    }
    integerPart = integerPart.replace(/[.,]/g, "");
    if (!/^\d*$/.test(integerPart) || !/^\d*$/.test(fractionPart)) return null;
    if (!integerPart && !fractionPart) return null;
    const minor =
        Number(integerPart || "0") * 100 +
        Number(fractionPart.padEnd(2, "0").slice(0, 2) || "0");
    if (!Number.isSafeInteger(minor) || minor > MAX_AMOUNT_MINOR) return null;
    return minor;
}

/** Plain "12.50" form for editable inputs. */
export function minorToInput(minor: number | null | undefined) {
    if (minor === null || minor === undefined) return "";
    const sign = minor < 0 ? "-" : "";
    const abs = Math.abs(minor);
    return `${sign}${Math.floor(abs / 100)}.${String(abs % 100).padStart(2, "0")}`;
}

export function formatMoney(
    minor: number,
    currency: string,
    options: { signed?: boolean; compact?: boolean; locale?: string } = {},
) {
    const value = minor / 100;
    try {
        const formatted = new Intl.NumberFormat(options.locale ?? "de-DE", {
            style: "currency",
            currency,
            notation: options.compact ? "compact" : "standard",
            maximumFractionDigits: options.compact ? 1 : 2,
            minimumFractionDigits: options.compact ? 0 : 2,
            signDisplay: options.signed ? "exceptZero" : "auto",
        }).format(value);
        return formatted;
    } catch {
        const sign = options.signed && minor > 0 ? "+" : "";
        return `${sign}${value.toFixed(2)} ${currency}`;
    }
}

export function formatPercent(ratio: number | null, digits = 0) {
    if (ratio === null || !Number.isFinite(ratio)) return "—";
    return `${(ratio * 100).toFixed(digits)} %`;
}

/** Reads a Vinted-style decimal string such as "12.5" into minor units. */
export function decimalStringToMinor(value: string | null | undefined) {
    if (!value) return null;
    const match = /^\s*(\d+)(?:\.(\d{1,2})\d*)?\s*$/.exec(value);
    if (!match) return parseMoney(value);
    return Number(match[1]) * 100 + Number((match[2] ?? "").padEnd(2, "0"));
}
