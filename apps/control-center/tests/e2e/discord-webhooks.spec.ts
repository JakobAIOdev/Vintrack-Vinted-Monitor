import { expect, test } from "@playwright/test";
import { PrismaClient } from "@prisma/client";
import { createHash } from "node:crypto";

const db = new PrismaClient();
const userId = process.env.E2E_TEST_USER_ID ?? "e2e-user";

test.afterAll(async () => {
    await db.$disconnect();
});

test("remembers a webhook after its monitor is deleted and keeps destinations private", async ({
    page,
}, testInfo) => {
    const suffix = `${testInfo.project.name}_${Date.now()}`;
    const name = `Saved webhook ${suffix}`;
    const url = `https://discord.com/api/webhooks/123456789012345678/synthetic_${suffix}`;
    const otherUrl = `https://discord.com/api/webhooks/987654321098765432/other_${suffix}`;
    const otherUserId = `webhook-other-${suffix}`;
    const otherName = `Other member ${suffix}`;
    const hash = (value: string) =>
        createHash("sha256").update(value).digest("hex");

    await db.user.create({ data: { id: otherUserId } });
    await db.discord_webhooks.create({
        data: {
            userId: otherUserId,
            name: otherName,
            url: otherUrl,
            url_hash: hash(otherUrl),
        },
    });

    const openNotifications = async () => {
        await page
            .locator("summary")
            .filter({
                has: page.getByText("Notifications", { exact: true }),
            })
            .click();
    };

    try {
        await page.goto("/monitors/new");
        await page.getByLabel("Monitor Name").fill(name);
        await openNotifications();
        // Loading saved destinations must never choose one implicitly.
        await expect(page.locator("#discord_webhook")).toHaveValue("");
        await page.locator("#discord_webhook").fill(url);
        await page.getByRole("button", { name: "Create Monitor" }).click();
        await expect(page).toHaveURL(/\/monitors\/\d+$/);

        const firstId = Number(page.url().match(/\/monitors\/(\d+)$/)?.[1]);
        const destination = await db.discord_webhooks.findUniqueOrThrow({
            where: { userId_url_hash: { userId, url_hash: hash(url) } },
        });
        expect(destination.name).toBe(name);
        await db.monitors.delete({ where: { id: firstId, userId } });

        await page.goto("/monitors/new");
        await openNotifications();
        const saved = page.getByLabel("Saved Discord webhooks", {
            exact: true,
        });
        await expect(saved).toBeEnabled();
        await expect(
            saved.locator("option", { hasText: otherName }),
        ).toHaveCount(0);
        await expect(saved.locator("option", { hasText: name })).toContainText(
            "123456789012345678",
        );
        await expect(saved).not.toContainText(`synthetic_${suffix}`);
        await saved.selectOption(String(destination.id));
        await expect(page.locator("#discord_webhook")).toHaveValue(url);
        await saved.selectOption("");
        await expect(page.locator("#discord_webhook")).toHaveValue("");
        await saved.selectOption(String(destination.id));
        await page.getByLabel("Monitor Name").fill(`${name} reused`);
        await page.getByRole("button", { name: "Create Monitor" }).click();
        await expect(page).toHaveURL(/\/monitors\/\d+$/);
        const secondId = Number(page.url().match(/\/monitors\/(\d+)$/)?.[1]);
        await expect(
            db.monitors.findUniqueOrThrow({
                where: { id: secondId },
                select: { discord_webhook: true },
            }),
        ).resolves.toEqual({ discord_webhook: url });
        expect(
            await db.discord_webhooks.count({
                where: { userId, url_hash: hash(url) },
            }),
        ).toBe(1);

        await page.goto(`/monitors/${secondId}/edit`);
        await openNotifications();
        await expect(
            page.getByLabel("Saved Discord webhooks", { exact: true }),
        ).toHaveValue(String(destination.id));
        await expect(page.locator("#discord_webhook")).toHaveValue(url);
    } finally {
        await db.monitors.deleteMany({
            where: { userId, name: { startsWith: name } },
        });
        await db.discord_webhooks.deleteMany({
            where: { userId, url_hash: hash(url) },
        });
        await db.user.delete({ where: { id: otherUserId } });
    }
});

test("explains a channel Vintrack turned off and re-enables it with a new webhook", async ({
    page,
}, testInfo) => {
    const suffix = `${testInfo.project.name}_${Date.now()}`;
    const deadUrl = `https://discord.com/api/webhooks/123456789012345678/dead_${suffix}`;
    const newUrl = `https://discord.com/api/webhooks/123456789012345679/new_${suffix}`;
    const monitor = await db.monitors.create({
        data: {
            userId,
            name: `Dead webhook ${suffix}`,
            query: "synthetic",
            status: "paused",
            discord_webhook: deadUrl,
            webhook_active: false,
            webhook_disabled_at: new Date(),
        },
    });
    const state = () =>
        db.monitors.findUniqueOrThrow({
            where: { id: monitor.id },
            select: {
                discord_webhook: true,
                webhook_active: true,
                webhook_disabled_at: true,
            },
        });

    try {
        // Saving unrelated fields must not switch the dead webhook back on.
        await page.goto(`/monitors/${monitor.id}/edit`);
        await page.getByRole("button", { name: /^Save/ }).first().click();
        await page.waitForURL((url) => !url.pathname.endsWith("/edit"));
        expect(await state()).toMatchObject({
            webhook_active: false,
            webhook_disabled_at: expect.any(Date),
        });

        await page.goto("/monitors");
        const notice = page
            .locator('#dashboard-content [data-slot="card"]')
            .filter({ hasText: monitor.name })
            .getByTestId("dead-destination-notice");
        await expect(notice).toContainText("this webhook no longer exists");
        await expect(notice).not.toContainText("Telegram");
        expect(
            await page.evaluate(
                () => document.documentElement.scrollWidth <= window.innerWidth,
            ),
        ).toBe(true);
        // The card can still be replaced while the page streams in.
        await expect(() =>
            notice.scrollIntoViewIfNeeded({ timeout: 1_000 }),
        ).toPass();
        await page.screenshot({ path: testInfo.outputPath("notice.png") });

        await notice.getByRole("button", { name: "Fix notifications" }).click();
        const dialog = page.getByRole("dialog", { name: "Notifications" });
        await expect(dialog.getByLabel("Enable Discord")).not.toBeChecked();
        await dialog.getByLabel("Discord Webhook URL").fill(newUrl);
        await expect(dialog.getByLabel("Enable Discord")).toBeChecked();
        await dialog
            .getByRole("button", { name: "Save", exact: false })
            .last()
            .click();
        await expect(notice).toHaveCount(0);
        await expect.poll(state).toEqual({
            discord_webhook: newUrl,
            webhook_active: true,
            webhook_disabled_at: null,
        });
    } finally {
        await db.monitors.deleteMany({ where: { id: monitor.id } });
        await db.discord_webhooks.deleteMany({
            where: { userId, url: { in: [deadUrl, newUrl] } },
        });
    }
});
