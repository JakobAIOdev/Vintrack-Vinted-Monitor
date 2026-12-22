// Calendar maths on "YYYY-MM-DD" day keys in the member's time zone, so a
// sale at 23:30 in Vienna lands on the day the member sees on the clock.

export const PERIOD_PRESETS = [
    "7d",
    "30d",
    "month",
    "last_month",
    "ytd",
    "all",
    "custom",
] as const;
export type PeriodPreset = (typeof PERIOD_PRESETS)[number];

export const PERIOD_LABELS: Record<PeriodPreset, string> = {
    "7d": "7 days",
    "30d": "30 days",
    month: "This month",
    last_month: "Last month",
    ytd: "This year",
    all: "All time",
    custom: "Custom",
};

export type BucketSize = "day" | "week" | "month";

export type ResolvedPeriod = {
    preset: PeriodPreset;
    fromKey: string;
    toKey: string;
    bucket: BucketSize;
};

const DAY_KEY = /^\d{4}-\d{2}-\d{2}$/;
const DAY_MS = 86_400_000;

export function isPeriodPreset(value: unknown): value is PeriodPreset {
    return PERIOD_PRESETS.includes(value as PeriodPreset);
}

export function isDayKey(value: unknown): value is string {
    if (typeof value !== "string" || !DAY_KEY.test(value)) return false;
    const date = new Date(`${value}T00:00:00Z`);
    return !Number.isNaN(date.getTime()) && date.toISOString().startsWith(value);
}

export function dayKey(date: Date, timeZone = "UTC") {
    try {
        return new Intl.DateTimeFormat("en-CA", {
            timeZone,
            year: "numeric",
            month: "2-digit",
            day: "2-digit",
        }).format(date);
    } catch {
        return date.toISOString().slice(0, 10);
    }
}

function keyToUtc(key: string) {
    return Date.parse(`${key}T00:00:00Z`);
}

function utcToKey(ms: number) {
    return new Date(ms).toISOString().slice(0, 10);
}

export function addDays(key: string, days: number) {
    return utcToKey(keyToUtc(key) + days * DAY_MS);
}

export function daysBetween(fromKey: string, toKey: string) {
    return Math.round((keyToUtc(toKey) - keyToUtc(fromKey)) / DAY_MS);
}

export function monthStart(key: string) {
    return `${key.slice(0, 7)}-01`;
}

export function weekStart(key: string) {
    const weekday = (new Date(keyToUtc(key)).getUTCDay() + 6) % 7; // Monday = 0
    return addDays(key, -weekday);
}

export function bucketKey(key: string, bucket: BucketSize) {
    if (bucket === "month") return monthStart(key);
    if (bucket === "week") return weekStart(key);
    return key;
}

function bucketFor(fromKey: string, toKey: string): BucketSize {
    const span = daysBetween(fromKey, toKey);
    if (span <= 45) return "day";
    if (span <= 370) return "week";
    return "month";
}

export function resolvePeriod(
    preset: PeriodPreset,
    todayKey: string,
    options: { earliestKey?: string | null; from?: string; to?: string } = {},
): ResolvedPeriod {
    let fromKey: string;
    let toKey = todayKey;
    switch (preset) {
        case "7d":
            fromKey = addDays(todayKey, -6);
            break;
        case "30d":
            fromKey = addDays(todayKey, -29);
            break;
        case "month":
            fromKey = monthStart(todayKey);
            break;
        case "last_month": {
            toKey = addDays(monthStart(todayKey), -1);
            fromKey = monthStart(toKey);
            break;
        }
        case "ytd":
            fromKey = `${todayKey.slice(0, 4)}-01-01`;
            break;
        case "all":
            fromKey =
                options.earliestKey && options.earliestKey < todayKey
                    ? options.earliestKey
                    : addDays(todayKey, -29);
            break;
        case "custom": {
            const from = isDayKey(options.from) ? options.from : null;
            const to = isDayKey(options.to) ? options.to : null;
            if (!from || !to) return resolvePeriod("30d", todayKey);
            [fromKey, toKey] = from <= to ? [from, to] : [to, from];
            // Keep a custom range to ten years so bucket lists stay small.
            if (daysBetween(fromKey, toKey) > 3660) {
                fromKey = addDays(toKey, -3660);
            }
            break;
        }
    }
    return { preset, fromKey, toKey, bucket: bucketFor(fromKey, toKey) };
}

/** The same-length window right before `period`, for trend comparisons. */
export function previousPeriod(period: ResolvedPeriod): ResolvedPeriod {
    if (period.preset === "month" || period.preset === "last_month") {
        const toKey = addDays(period.fromKey, -1);
        return { ...period, fromKey: monthStart(toKey), toKey };
    }
    const length = daysBetween(period.fromKey, period.toKey) + 1;
    const toKey = addDays(period.fromKey, -1);
    return { ...period, fromKey: addDays(toKey, -(length - 1)), toKey };
}

export function bucketKeys(period: ResolvedPeriod) {
    const keys: string[] = [];
    let key = bucketKey(period.fromKey, period.bucket);
    while (key <= period.toKey) {
        keys.push(key);
        if (period.bucket === "day") key = addDays(key, 1);
        else if (period.bucket === "week") key = addDays(key, 7);
        else {
            const [year, month] = key.split("-").map(Number);
            key =
                month === 12
                    ? `${year + 1}-01-01`
                    : `${year}-${String(month + 1).padStart(2, "0")}-01`;
        }
    }
    return keys;
}

export function inPeriod(key: string, period: Pick<ResolvedPeriod, "fromKey" | "toKey">) {
    return key >= period.fromKey && key <= period.toKey;
}

/**
 * A UTC window that is sure to contain every instant whose local day key lies
 * in the period, for the database query; rows are then filtered by key.
 */
export function queryWindow(period: Pick<ResolvedPeriod, "fromKey" | "toKey">) {
    return {
        gte: new Date(keyToUtc(addDays(period.fromKey, -1))),
        lt: new Date(keyToUtc(addDays(period.toKey, 2))),
    };
}
