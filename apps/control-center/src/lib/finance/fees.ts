import {
    FINANCE_PLATFORMS,
    MAX_AMOUNT_MINOR,
    type FinancePlatform,
} from "./constants.ts";

export type FeePreset = {
    /** Percentage of what the buyer pays for the item, e.g. 6.5 for 6.5 %. */
    percent: number;
    /** Fixed amount per sale in minor units. */
    fixed: number;
};

export type FeePresets = Record<FinancePlatform, FeePreset>;

// Starting points only. Fees differ by country, seller type and promotion,
// so members are told to check them against their own payouts.
export const DEFAULT_FEE_PRESETS: FeePresets = {
    vinted: { percent: 0, fixed: 0 },
    ebay: { percent: 0, fixed: 0 },
    kleinanzeigen: { percent: 0, fixed: 0 },
    depop: { percent: 3.3, fixed: 20 },
    shop: { percent: 0, fixed: 0 },
    other: { percent: 0, fixed: 0 },
};

export function normalizeFeePresets(value: unknown): FeePresets {
    const result = { ...DEFAULT_FEE_PRESETS };
    if (!value || typeof value !== "object") return result;
    for (const platform of FINANCE_PLATFORMS) {
        const raw = (value as Record<string, unknown>)[platform];
        const preset = normalizeFeePreset(raw);
        if (preset) result[platform] = preset;
    }
    return result;
}

export function normalizeFeePreset(raw: unknown): FeePreset | null {
    if (!raw || typeof raw !== "object") return null;
    const { percent, fixed } = raw as Record<string, unknown>;
    if (typeof percent !== "number" || typeof fixed !== "number") return null;
    if (!Number.isFinite(percent) || percent < 0 || percent > 50) return null;
    if (!Number.isSafeInteger(fixed) || fixed < 0 || fixed > MAX_AMOUNT_MINOR) {
        return null;
    }
    return { percent: Math.round(percent * 100) / 100, fixed };
}

/** Fee for one sale whose buyer-paid item amount is `grossMinor`. */
export function computeFee(preset: FeePreset, grossMinor: number) {
    if (grossMinor <= 0) return 0;
    return Math.round((grossMinor * preset.percent) / 100) + preset.fixed;
}
