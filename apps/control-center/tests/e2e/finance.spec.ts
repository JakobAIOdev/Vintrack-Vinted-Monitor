import { expect, test, type Page } from "@playwright/test";
import { PrismaClient } from "@prisma/client";

const db = new PrismaClient();
const userId = process.env.E2E_TEST_USER_ID ?? "e2e-user";

test.afterAll(async () => {
    await db.feature_policies.deleteMany({ where: { feature: "finance" } });
    await db.$disconnect();
});

async function resetLedger() {
    await db.finance_sales.deleteMany({ where: { user_id: userId } });
    await db.finance_expenses.deleteMany({ where: { user_id: userId } });
    await db.finance_items.deleteMany({ where: { user_id: userId } });
    await db.finance_purchases.deleteMany({ where: { user_id: userId } });
    await db.finance_settings.deleteMany({ where: { user_id: userId } });
}

async function itemActions(page: Page, title: string) {
    // Phones get a card list, wider screens a table; only one is visible.
    await page.getByRole("button", { name: `Actions for ${title}` }).filter({ visible: true }).click();
}

test.describe("finance", () => {
    test.describe.configure({ mode: "serial" });

    test.beforeEach(async () => {
        test.skip(process.env.E2E_TEST_MODE !== "true", "Requires synthetic authentication");
        await db.feature_policies.deleteMany({ where: { feature: "finance" } });
        await resetLedger();
    });

    test("a purchase, a sale and a return move the profit", async ({ page }) => {
        await page.goto("/finance");
        await expect(page.getByRole("heading", { level: 1, name: "Finance" })).toBeVisible();
        await expect(page.getByRole("heading", { name: "Add what you bought" })).toBeVisible();

        await page.getByRole("button", { name: /Add purchase/ }).first().click();
        const purchase = page.getByRole("dialog");
        await purchase.getByLabel("Item", { exact: true }).fill("E2E Finance Jacket");
        await purchase.getByLabel("Price paid").fill("10,00");
        await purchase.getByLabel("Shipping", { exact: true }).fill("2");
        await expect(purchase.getByText("12,00 €")).toBeVisible();
        await purchase.getByRole("button", { name: "Add to inventory" }).click();
        await expect(page.getByText("Item added to your inventory.")).toBeVisible();

        await page.goto("/finance/inventory");
        await expect(page.getByText("E2E Finance Jacket").filter({ visible: true }).first()).toBeVisible();
        await expect(page.getByText("VT-0001").filter({ visible: true }).first()).toBeVisible();

        await itemActions(page, "E2E Finance Jacket");
        await page.getByRole("button", { name: "Mark as sold" }).click();
        const sale = page.getByRole("dialog");
        await sale.getByLabel("Sale price").fill("30");
        await expect(sale.getByText("+18,00 €")).toBeVisible();
        await sale.getByRole("button", { name: "Record sale" }).click();
        await expect(page.getByText(/Sold! \+18,00\s€ profit/)).toBeVisible();

        await page.goto("/finance?period=30d");
        const netProfit = page.locator("p", { hasText: /^Net profit$/ }).locator("xpath=../..");
        await expect(netProfit).toContainText("+18,00 €");

        await page.goto("/finance/sales");
        await page.getByRole("button", { name: "Sale actions" }).click();
        await page.getByRole("button", { name: "Buyer returned it" }).click();
        await expect(page.getByText(/^Sale reversed\./)).toBeVisible();

        await page.goto("/finance?period=30d");
        await expect(page.locator("p", { hasText: /^Net profit$/ }).locator("xpath=../..")).toContainText("0,00 €");
        const item = await db.finance_items.findFirstOrThrow({ where: { user_id: userId } });
        expect(item.status).toBe("in_stock");
    });

    test("a bundle purchase splits its cost across items", async ({ page }) => {
        await page.goto("/finance/inventory");
        await page.getByRole("button", { name: /Add purchase/ }).first().click();
        const dialog = page.getByRole("dialog");
        await dialog.getByLabel("Item", { exact: true }).fill("E2E Bundle shirt");
        await dialog.getByRole("button", { name: "Bought several items together" }).click();
        await dialog.getByRole("textbox", { name: "Item 2" }).fill("E2E Bundle trousers");
        await dialog.getByLabel("Price paid").fill("10");
        await expect(dialog.getByText("5,00 €")).toHaveCount(2);
        await dialog.getByRole("button", { name: "Add 2 items" }).click();
        await expect(page.getByText("2 items added to your inventory.")).toBeVisible();
        const items = await db.finance_items.findMany({ where: { user_id: userId }, orderBy: { id: "asc" } });
        expect(items.map((entry) => entry.allocated_cost)).toEqual([500, 500]);
        expect(new Set(items.map((entry) => entry.purchase_id?.toString())).size).toBe(1);
    });

    test("Add to Finance on a monitor match fills in the purchase", async ({ page }) => {
        await page.goto("/monitors/990001");
        await page.getByRole("link", { name: "Add to Finance" }).first().click();
        const dialog = page.getByRole("dialog");
        await expect(dialog.getByLabel("Item", { exact: true })).toHaveValue(/^E2E /);
        await expect(dialog.getByLabel("Price paid")).not.toHaveValue("");
        await expect(page).toHaveURL(/\/finance\/inventory$/);
        await dialog.getByRole("button", { name: "Add to inventory" }).click();
        await expect(page.getByText("Item added to your inventory.")).toBeVisible();
        const purchase = await db.finance_purchases.findFirstOrThrow({ where: { user_id: userId } });
        expect(purchase.platform).toBe("vinted");
        expect(purchase.vinted_item_id).not.toBeNull();
    });

    test("exports CSV and stays closed when the feature is off", async ({ page }) => {
        await page.goto("/finance/reports");
        await expect(page.getByRole("heading", { name: /month by month/ })).toBeVisible();
        const csv = await page.request.get("/api/finance/export?type=items");
        expect(csv.status()).toBe(200);
        expect(csv.headers()["content-type"]).toContain("text/csv");
        expect((await csv.text()).replace(/^﻿/, "").split("\r\n")[0]).toMatch(/^SKU,Title,/);

        await db.feature_policies.upsert({
            where: { feature: "finance" },
            create: { feature: "finance", enabled: false },
            update: { enabled: false },
        });
        const denied = await page.request.get("/api/finance/export?type=items");
        expect(denied.status()).toBe(403);
        await page.goto("/finance");
        await expect(page.getByRole("heading", { level: 1, name: "Finance is unavailable" })).toBeVisible();
        await expect(page.getByRole("button", { name: /Add purchase/ })).toHaveCount(0);
    });
});
