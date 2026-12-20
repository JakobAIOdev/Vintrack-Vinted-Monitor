import { expect, test, type Page } from "@playwright/test";
import {
    DISCORD_BUG_CHANNEL_URL,
    DISCORD_INVITE_URL,
} from "../../src/lib/changelog";

async function navigation(page: Page) {
    const desktop = page.locator("aside.dashboard-navigation");
    if (await desktop.isVisible()) return desktop;
    await page.locator('[aria-controls="mobile-navigation"]').click();
    return page.locator("#mobile-navigation");
}

test("What's new shows releases, Discord feedback and clears its New badge", async ({
    page,
    context,
}) => {
    test.skip(
        process.env.E2E_TEST_MODE !== "true",
        "Requires synthetic authentication",
    );
    await context.grantPermissions(["clipboard-read", "clipboard-write"]);

    await page.goto("/guide");
    const link = (await navigation(page)).locator('a[href="/changelog"]');
    await expect(link.getByText("New", { exact: true })).toBeVisible();
    await link.click();

    await expect(
        page.getByRole("heading", { level: 1, name: "What's new" }),
    ).toBeVisible();
    await expect(
        page.getByRole("heading", { name: "No duplicate Telegram alerts" }),
    ).toBeVisible();
    await expect(
        page
            .getByRole("region", { name: "Found a bug or missing something?" })
            .getByRole("link", { name: "Join Discord" }),
    ).toHaveAttribute("href", DISCORD_INVITE_URL);
    await expect(
        page.getByRole("link", { name: "Open bug channel" }),
    ).toHaveAttribute("href", DISCORD_BUG_CHANNEL_URL);

    await page.getByRole("button", { name: "Copy bug report" }).click();
    await expect(page.getByRole("button", { name: "Copied" })).toBeVisible();
    expect(await page.evaluate(() => navigator.clipboard.readText())).toContain(
        "Vintrack version: ",
    );

    await page.goto("/guide");
    await expect(
        (await navigation(page))
            .locator('a[href="/changelog"]')
            .getByText("New", { exact: true }),
    ).toHaveCount(0);
});
