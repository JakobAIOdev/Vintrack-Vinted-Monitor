import assert from "node:assert/strict";
import test from "node:test";
import {
    marketComparison,
    marketSignalsForResponse,
    mergeMarketSignals,
} from "../../src/lib/market-signals.ts";
import { normalizeDealAlertRule } from "../../src/lib/deal-alert.ts";

const estimate = {
    price_minor: 3000,
    currency: "EUR",
    market_median_minor: 5000,
    market_p25_minor: 4200,
    market_p75_minor: 6000,
    market_sample_size: 14,
    market_confidence: "high",
    market_deal: true,
    market_comparables: [
        { id: 1, title: "Nike Dunk", price_minor: 5000, url: "https://x/1" },
    ],
};

test("describes an estimate and trusts the stored verdict", () => {
    const comparison = marketComparison(estimate);
    assert.equal(comparison?.label, "40% below market");
    assert.equal(comparison?.isDeal, true);
    assert.match(comparison?.detail ?? "", /Based on 14 listings/);
    assert.equal(
        marketComparison({ ...estimate, market_deal: false })?.isDeal,
        false,
    );
    assert.equal(marketComparison({ price_minor: 3000 }), null);
    const risky = marketComparison({ ...estimate, risk_signals: ["x"] });
    assert.equal(risky?.isDeal, false);
});

test("shows only a range when the exact product is unknown", () => {
    const rough = marketComparison({
        ...estimate,
        market_confidence: "medium",
    });
    assert.match(rough?.label ?? "", /^Similar: .*42.*60/);
    assert.equal(rough?.isDeal, false);
    assert.doesNotMatch(rough?.label ?? "", /%/);
});

test("never mixes two estimates when a live update arrives", () => {
    const update = {
        market_median_minor: 8000,
        market_sample_size: 9,
        market_deal: false,
    };
    const merged = mergeMarketSignals(estimate, update);
    assert.equal(merged.market_median_minor, 8000);
    assert.equal(merged.market_deal, false);
    assert.equal(merged.market_comparables, undefined);
    assert.equal(merged.price_minor, 3000);
    const kept = mergeMarketSignals(estimate, { risk_signals: ["x"] });
    assert.equal(kept.market_median_minor, 5000);
    assert.deepEqual(kept.risk_signals, ["x"]);
    assert.deepEqual(
        mergeMarketSignals(
            { risk_signals: ["a", "b"] },
            { risk_signals: ["b", "c"] },
        ).risk_signals,
        ["a", "b", "c"],
    );
});

test("hides every market field while the setting is off", () => {
    const row = {
        price_minor: 3000n,
        market_median_minor: 5000n,
        market_p25_minor: 4200n,
        market_p75_minor: 6000n,
        market_deal: true,
        market_comparables: estimate.market_comparables,
    };
    const hidden = { ...row, ...marketSignalsForResponse(row, false) };
    assert.equal(hidden.market_deal, false);
    assert.equal(hidden.market_comparables, null);
    assert.equal(marketComparison(hidden as never), null);
});

test("validates the deal alert rule", () => {
    const form = (values: Record<string, string>) => {
        const data = new FormData();
        for (const [key, value] of Object.entries(values)) data.set(key, value);
        return data;
    };
    assert.deepEqual(normalizeDealAlertRule(form({})), {
        minDealPercent: null,
        alertWithoutEstimate: true,
    });
    // Without a threshold nothing may stay muted.
    assert.deepEqual(
        normalizeDealAlertRule(
            form({ min_deal_percent: "", alert_without_estimate: "false" }),
        ),
        { minDealPercent: null, alertWithoutEstimate: true },
    );
    assert.deepEqual(
        normalizeDealAlertRule(
            form({ min_deal_percent: "30", alert_without_estimate: "false" }),
        ),
        { minDealPercent: 30, alertWithoutEstimate: false },
    );
    for (const value of ["19", "81", "12.5", "abc", "-20"])
        assert.throws(() =>
            normalizeDealAlertRule(form({ min_deal_percent: value })),
        );
});
