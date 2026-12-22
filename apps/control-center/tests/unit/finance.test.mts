import test from "node:test";
import assert from "node:assert/strict";
import { allocate } from "../../src/lib/finance/allocation.ts";
import {
    buildImportRows,
    csvCell,
    guessMapping,
    parseCsv,
    parseDateKey,
    parsePlatform,
    toCsv,
} from "../../src/lib/finance/csv.ts";
import { dac7ForYear } from "../../src/lib/finance/dac7.ts";
import { computeFee, normalizeFeePresets } from "../../src/lib/finance/fees.ts";
import {
    flipProfit,
    summarize,
    trend,
    type MetricSale,
} from "../../src/lib/finance/metrics.ts";
import {
    decimalStringToMinor,
    minorToInput,
    parseMoney,
} from "../../src/lib/finance/money.ts";
import {
    bucketKeys,
    dayKey,
    previousPeriod,
    resolvePeriod,
} from "../../src/lib/finance/periods.ts";
import {
    dismissalKey,
    matchWardrobe,
    toWardrobeListing,
    type WardrobeListing,
} from "../../src/lib/finance/wardrobe.ts";

test("parseMoney reads common European and English formats", () => {
    const cases: Array<[string, number | null]> = [
        ["12", 1200],
        ["12,5", 1250],
        ["12,50", 1250],
        ["12.50", 1250],
        ["€ 12,50", 1250],
        ["12,50 €", 1250],
        ["1.234,56", 123456],
        ["1,234.56", 123456],
        ["1.234", 123400],
        ["1.000.000", 100000000],
        ["1.234.567", null],
        ["0,99", 99],
        [".5", 50],
        ["", null],
        ["-5", null],
        ["abc", null],
        ["12.34.5", null],
        ["1,2345", null],
        ["99999999999", null],
    ];
    for (const [input, expected] of cases) {
        assert.equal(parseMoney(input), expected, input);
    }
    assert.equal(parseMoney(19.99), 1999);
    assert.equal(minorToInput(1999), "19.99");
    assert.equal(minorToInput(5), "0.05");
    assert.equal(decimalStringToMinor("12.5"), 1250);
    assert.equal(decimalStringToMinor("7.0"), 700);
});

test("allocate keeps the total exact", () => {
    assert.deepEqual(allocate(1000, [1, 1, 1]), [334, 333, 333]);
    assert.deepEqual(allocate(1000, [0, 0]), [500, 500]);
    assert.deepEqual(allocate(999, [3000, 1000]), [749, 250]);
    assert.deepEqual(allocate(0, [1, 2]), [0, 0]);
    assert.deepEqual(allocate(5, []), []);
    for (let total = 0; total < 200; total += 7) {
        const parts = allocate(total, [1, 2, 3, 5, 0.5]);
        assert.equal(
            parts.reduce((sum, part) => sum + part, 0),
            total,
        );
    }
    assert.throws(() => allocate(-1, [1]));
});

test("fee presets are validated and applied", () => {
    const presets = normalizeFeePresets({
        ebay: { percent: 11, fixed: 35 },
        vinted: { percent: -1, fixed: 0 },
        depop: "nope",
    });
    assert.deepEqual(presets.ebay, { percent: 11, fixed: 35 });
    assert.deepEqual(presets.vinted, { percent: 0, fixed: 0 });
    assert.deepEqual(presets.depop, { percent: 3.3, fixed: 20 });
    assert.equal(computeFee(presets.ebay, 2000), 255);
    assert.equal(computeFee(presets.ebay, 0), 0);
});

test("periods resolve in the member's calendar", () => {
    const vienna = dayKey(new Date("2026-03-31T22:30:00Z"), "Europe/Vienna");
    assert.equal(vienna, "2026-04-01");
    assert.equal(dayKey(new Date("2026-03-31T22:30:00Z"), "UTC"), "2026-03-31");

    const month = resolvePeriod("month", "2026-04-15");
    assert.deepEqual(
        [month.fromKey, month.toKey, month.bucket],
        ["2026-04-01", "2026-04-15", "day"],
    );
    const lastMonth = resolvePeriod("last_month", "2026-03-10");
    assert.deepEqual([lastMonth.fromKey, lastMonth.toKey], ["2026-02-01", "2026-02-28"]);
    assert.deepEqual(
        [previousPeriod(month).fromKey, previousPeriod(month).toKey],
        ["2026-03-01", "2026-03-31"],
    );
    const week = resolvePeriod("7d", "2026-04-15");
    assert.deepEqual(
        [previousPeriod(week).fromKey, previousPeriod(week).toKey],
        ["2026-04-02", "2026-04-08"],
    );
    const ytd = resolvePeriod("ytd", "2026-12-20");
    assert.equal(ytd.bucket, "week");
    assert.equal(bucketKeys(ytd)[0], "2025-12-29");
    const custom = resolvePeriod("custom", "2026-12-20", {
        from: "2026-05-01",
        to: "2026-02-01",
    });
    assert.deepEqual([custom.fromKey, custom.toKey], ["2026-02-01", "2026-05-01"]);
    assert.equal(resolvePeriod("custom", "2026-12-20", { from: "bad" }).preset, "30d");
    const all = resolvePeriod("all", "2026-12-20", { earliestKey: "2023-01-05" });
    assert.equal(all.bucket, "month");
    assert.equal(bucketKeys(all).at(-1), "2026-12-01");
});

function sale(overrides: Partial<MetricSale> = {}): MetricSale {
    return {
        id: "s1",
        itemId: "i1",
        title: "Synthetic jacket",
        brand: "Acme",
        platform: "vinted",
        photoUrl: null,
        status: "completed",
        soldKey: "2026-04-10",
        acquiredKey: "2026-04-01",
        salePrice: 4000,
        shippingCharged: 0,
        platformFee: 0,
        shippingCost: 300,
        otherCost: 100,
        itemCost: 1500,
        itemExpenses: 0,
        ...overrides,
    };
}

test("summary counts profit, excludes returns and tracks inventory", () => {
    const period = resolvePeriod("month", "2026-04-30");
    const summary = summarize({
        period,
        todayKey: "2026-04-30",
        staleDays: 20,
        sales: [
            sale(),
            sale({ id: "s2", itemId: "i2", brand: "Other", salePrice: 1000, itemCost: 1500, itemExpenses: 200 }),
            sale({ id: "s3", itemId: "i3", status: "returned", salePrice: 9000 }),
            sale({ id: "s4", itemId: "i4", soldKey: "2026-03-31", salePrice: 9000 }),
        ],
        expenses: [
            { spentKey: "2026-04-02", amount: 500, category: "packaging" },
            { spentKey: "2026-03-02", amount: 9999, category: "packaging" },
        ],
        items: [
            { id: "i5", sku: "VT-0005", title: "Old", brand: null, photoUrl: null, status: "in_stock", allocatedCost: 800, estimatedValue: 2000, acquiredKey: "2026-03-01" },
            { id: "i6", sku: "VT-0006", title: "New", brand: null, photoUrl: null, status: "listed", allocatedCost: 1200, estimatedValue: null, acquiredKey: "2026-04-25" },
            { id: "i7", sku: "VT-0007", title: "Kept", brand: null, photoUrl: null, status: "kept", allocatedCost: 5000, estimatedValue: null, acquiredKey: "2026-01-01" },
        ],
    });
    assert.equal(summary.itemsSold, 2);
    assert.equal(summary.revenue, 5000);
    assert.equal(summary.costOfGoods, 3000);
    assert.equal(summary.saleCosts, 800);
    assert.equal(summary.grossProfit, 1200);
    assert.equal(summary.expenses, 500);
    assert.equal(summary.netProfit, 700);
    assert.equal(summary.margin, 700 / 5000);
    assert.equal(summary.roi, 1200 / 3000);
    assert.equal(summary.inventoryCount, 2);
    assert.equal(summary.inventoryCost, 2000);
    assert.equal(summary.inventoryEstimatedValue, 2000);
    assert.equal(summary.sellThrough, 0.5);
    assert.equal(summary.averageDaysToSell, 9);
    assert.equal(summary.staleCount, 1);
    assert.equal(summary.staleItems[0].id, "i5");
    assert.equal(summary.staleItems[0].ageDays, 60);
    assert.equal(summary.brands[0].key, "Acme");
    assert.equal(summary.bestFlips[0].profit, 2100);
    assert.equal(summary.worstFlips[0].profit, -1100);
    const seriesProfit = summary.series.reduce((sum, bucket) => sum + bucket.profit, 0);
    assert.equal(seriesProfit, summary.netProfit);
    assert.equal(summary.series.length, 30);
    assert.equal(flipProfit(sale({ itemExpenses: 100 })), 2000);
    assert.equal(trend(150, 100), 0.5);
    assert.equal(trend(5, 0), null);
    assert.equal(trend(-50, -100), 0.5);
});

test("DAC7 counts recorded sales per platform and year", () => {
    const rows = Array.from({ length: 30 }, (_, index) => ({
        platform: "vinted",
        soldKey: `2026-02-${String((index % 28) + 1).padStart(2, "0")}`,
        status: "completed",
        currency: "EUR",
        salePrice: 1000,
    }));
    rows.push({ platform: "vinted", soldKey: "2025-12-31", status: "completed", currency: "EUR", salePrice: 1000 });
    rows.push({ platform: "ebay", soldKey: "2026-03-01", status: "returned", currency: "EUR", salePrice: 500000 });
    rows.push({ platform: "ebay", soldKey: "2026-03-02", status: "pending", currency: "EUR", salePrice: 150000 });
    rows.push({ platform: "depop", soldKey: "2026-03-02", status: "completed", currency: "GBP", salePrice: 300000 });
    const status = dac7ForYear(rows, 2026);
    const vinted = status.find((entry) => entry.platform === "vinted");
    const ebay = status.find((entry) => entry.platform === "ebay");
    const depop = status.find((entry) => entry.platform === "depop");
    assert.equal(vinted?.sales, 30);
    assert.equal(vinted?.reached, true);
    assert.equal(ebay?.sales, 1);
    assert.equal(ebay?.amountRatio, 0.75);
    assert.equal(ebay?.reached, false);
    assert.equal(depop?.amountEur, null);
});

test("CSV export defuses formulas and quotes separators", () => {
    assert.equal(csvCell("=HYPERLINK(\"x\")"), "\"'=HYPERLINK(\"\"x\"\")\"");
    assert.equal(csvCell("+1"), "'+1");
    assert.equal(csvCell("@sum"), "'@sum");
    assert.equal(csvCell("a,b"), '"a,b"');
    assert.equal(csvCell("line\nbreak"), '"line\nbreak"');
    assert.equal(csvCell(-12.5), "-12.5");
    assert.equal(csvCell(null), "");
    assert.equal(
        toCsv([{ a: "x", b: 1 }], [
            { header: "A", value: (row) => row.a },
            { header: "B", value: (row) => row.b },
        ]),
        "A,B\r\nx,1\r\n",
    );
});

test("CSV parsing handles quotes, semicolons and row limits", () => {
    const parsed = parseCsv('﻿Titel;Einkaufspreis;Notiz\r\n"Jacke; rot";12,50;"sagt ""hi"""\n\n;;\nHose;5;\n');
    assert.deepEqual(parsed.rows, [
        ["Titel", "Einkaufspreis", "Notiz"],
        ["Jacke; rot", "12,50", 'sagt "hi"'],
        ["Hose", "5", ""],
    ]);
    assert.equal(parsed.truncated, false);
    const many = parseCsv("a\n1\n2\n3\n", 2);
    assert.equal(many.rows.length, 2);
    assert.equal(many.truncated, true);
});

test("CSV import guesses German and English headers", () => {
    const mapping = guessMapping(["Artikel", "Marke", "EK", "Kaufdatum", "VK", "Verkaufsdatum", "Plattform", "Gebühr", "Versand"]);
    assert.deepEqual(mapping, {
        title: 0,
        brand: 1,
        purchase_price: 2,
        purchase_date: 3,
        sale_price: 4,
        sale_date: 5,
        sale_platform: 6,
        sale_fee: 7,
        sale_shipping_cost: 8,
    });
    assert.equal(parsePlatform("eBay Kleinanzeigen", "other"), "kleinanzeigen");
    assert.equal(parsePlatform("Flohmarkt", "other"), "shop");
    assert.equal(parsePlatform("", "vinted"), "vinted");
    assert.equal(parseDateKey("01.03.26"), "2026-03-01");
    assert.equal(parseDateKey("2026-02-30"), null);
    assert.equal(parseDateKey("31/12/2025"), "2025-12-31");

    const { rows, errors } = buildImportRows(
        [
            ["Jacke", "Acme", "12,50", "01.03.2026", "30", "05.03.2026", "Vinted", "", "3,99"],
            ["Hose", "", "5", "", "", "", "", "", ""],
            ["", "", "", "", "", "", "", "", ""],
            ["Shirt", "", "zwölf", "", "", "", "", "", ""],
            ["Cap", "", "1", "", "", "06.03.2026", "", "", ""],
        ],
        mapping,
        { currency: "EUR", platform: "vinted", todayKey: "2026-04-01" },
    );
    assert.equal(rows.length, 2);
    assert.deepEqual(rows[0].sale, {
        price: 3000,
        key: "2026-03-05",
        platform: "vinted",
        fee: 0,
        shippingCost: 399,
    });
    assert.equal(rows[0].purchasePrice, 1250);
    assert.equal(rows[1].purchaseKey, "2026-04-01");
    assert.equal(rows[1].sale, null);
    assert.deepEqual(errors.map((error) => error.line), [4, 5, 6]);
    assert.equal(buildImportRows([["x"]], {}, { currency: "EUR", platform: "vinted", todayKey: "2026-04-01" }).errors.length, 1);
});

function listing(overrides: Partial<WardrobeListing> = {}): WardrobeListing {
    return {
        id: "100",
        title: "Synthetic Jacket",
        brand: null,
        size: null,
        url: null,
        photoUrl: null,
        priceMinor: 2500,
        currency: "EUR",
        isClosed: false,
        isDraft: false,
        isHidden: false,
        isReserved: false,
        closingAction: null,
        viewCount: 0,
        favouriteCount: 0,
        ...overrides,
    };
}

test("wardrobe matching proposes sales, links and imports", () => {
    assert.deepEqual(
        toWardrobeListing({
            id: 42,
            title: " Jacket ",
            is_closed: true,
            item_closing_action: "sold",
            price: { amount: "19.5", currency_code: "EUR" },
            photos: [{ url: "https://example.test/p.webp" }],
        }),
        {
            id: "42",
            title: "Jacket",
            brand: null,
            size: null,
            url: null,
            photoUrl: "https://example.test/p.webp",
            priceMinor: 1950,
            currency: "EUR",
            isClosed: true,
            isDraft: false,
            isHidden: false,
            isReserved: false,
            closingAction: "sold",
            viewCount: 0,
            favouriteCount: 0,
        },
    );
    assert.equal(toWardrobeListing({ id: "x" }), null);

    const suggestions = matchWardrobe({
        listings: [
            listing({ id: "1", isClosed: true, closingAction: "sold" }),
            listing({ id: "2", isClosed: true }),
            listing({ id: "3", title: "Blue  Jeans!" }),
            listing({ id: "4", title: "Brand new cap" }),
            listing({ id: "5", isDraft: true }),
            listing({ id: "6", isClosed: true, title: "Old closed one" }),
            listing({ id: "7", title: "Dismissed import" }),
            listing({ id: "8", isClosed: true, closingAction: "sold" }),
        ],
        items: [
            { id: "a", title: "x", status: "listed", vintedListingId: "1", hasCountedSale: false },
            { id: "b", title: "y", status: "listed", vintedListingId: "2", hasCountedSale: false },
            { id: "c", title: "blue jeans", status: "in_stock", vintedListingId: null, hasCountedSale: false },
            { id: "d", title: "z", status: "sold", vintedListingId: "8", hasCountedSale: true },
        ],
        dismissed: new Set([dismissalKey("7", "import")]),
    });
    assert.deepEqual(
        suggestions.map((entry) => [entry.kind, entry.listing.id, "confidence" in entry ? entry.confidence : null]),
        [
            ["sale", "1", "sold"],
            ["sale", "2", "closed"],
            ["link", "3", null],
            ["import", "4", null],
        ],
    );
});

test("listing prefills survive the URL round trip and drop unsafe values", async () => {
    const { decodePrefill, encodePrefill, parseListingPrice, prefillFromListing, purchaseHref } = await import(
        "../../src/lib/finance/prefill.ts"
    );
    assert.deepEqual(parseListingPrice("12.5 EUR"), { minor: 1250, currency: "EUR" });
    assert.deepEqual(parseListingPrice("7 GBP"), { minor: 700, currency: "GBP" });
    assert.deepEqual(parseListingPrice(null), { minor: null, currency: null });

    const prefill = prefillFromListing({
        id: "123",
        title: "Jäcke „Ünïcode“",
        brand: "Acme",
        url: "https://www.vinted.de/items/123-jacke",
        imageUrl: "javascript:alert(1)",
        price: "12.5 EUR",
        totalPrice: "13.83 EUR",
    });
    assert.equal(prefill.itemCost, 1250);
    assert.equal(prefill.buyerFee, 133);
    assert.equal(prefill.currency, "EUR");
    assert.equal(prefill.photoUrl, undefined);
    assert.equal(prefill.vintedItemId, "123");
    assert.deepEqual(decodePrefill(encodePrefill(prefill)), prefill);
    assert.ok(purchaseHref(prefill).startsWith("/finance/inventory?buy="));
    assert.equal(decodePrefill("%%%"), null);
    assert.deepEqual(
        decodePrefill(encodePrefill({ itemCost: -5, vintedItemId: "abc", currency: "XXX" } as never)),
        {},
    );
});

test("Finance is on for every role by default", async () => {
    const { defaultFeaturePolicy, FEATURE_DEFINITION_BY_KEY } = await import("../../src/lib/features.ts");
    const policy = defaultFeaturePolicy("finance");
    assert.equal(policy.enabled, true);
    assert.deepEqual(policy.roles, { free: true, premium: true, admin: true });
    assert.deepEqual(FEATURE_DEFINITION_BY_KEY.finance.dependencies, []);
});
