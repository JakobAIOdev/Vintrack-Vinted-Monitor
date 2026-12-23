// Below 20 % a difference to the median is ordinary price variation.
export const DEAL_ALERT_PRESETS = [20, 30, 40] as const;
export const DEFAULT_DEAL_ALERT_PERCENT = 20;
export const MIN_DEAL_ALERT_PERCENT = 20;
export const MAX_DEAL_ALERT_PERCENT = 80;

export type DealAlertRule = {
    minDealPercent: number | null;
    alertWithoutEstimate: boolean;
};

/** Reads the deal alert rule of a monitor form; empty means every alert. */
export function normalizeDealAlertRule(formData: FormData): DealAlertRule {
    const raw = String(formData.get("min_deal_percent") ?? "").trim();
    if (!raw) return { minDealPercent: null, alertWithoutEstimate: true };

    const minDealPercent = Number(raw);
    if (
        !Number.isInteger(minDealPercent) ||
        minDealPercent < MIN_DEAL_ALERT_PERCENT ||
        minDealPercent > MAX_DEAL_ALERT_PERCENT
    ) {
        throw new Error(
            `The deal threshold must be a whole number between ${MIN_DEAL_ALERT_PERCENT} and ${MAX_DEAL_ALERT_PERCENT} percent.`,
        );
    }
    return {
        minDealPercent,
        alertWithoutEstimate:
            formData.get("alert_without_estimate") !== "false",
    };
}
