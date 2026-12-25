import { expect, test, type Page } from "@playwright/test";
import { PrismaClient } from "@prisma/client";
import {
    openDashboardSettings,
    startSelectingMonitors,
} from "./dashboard-actions";

test.describe.configure({ mode: "serial" });

const db = new PrismaClient();
const fixtureIds = [990701, 990702, 990703];

test.beforeAll(async () => {
    for (const monitor of [
        {
            id: 990701,
            name: "Carhartt workwear",
            query: "carhartt detroit",
            status: "active",
            region: "de",
        },
        {
            id: 990702,
            name: "Vintage outerwear",
            query: "wool overshirt",
            status: "paused",
            region: "fr",
        },
        {
            id: 990703,
            name: "Everyday sneakers",
            query: "new balance",
            status: "paused",
            region: "uk",
        },
    ]) {
        const data = {
            ...monitor,
            userId: process.env.E2E_TEST_USER_ID ?? "e2e-user",
            query_delay_ms: 1500,
            price_max: 80,
        };
        await db.monitors.upsert({
            where: { id: monitor.id },
            create: data,
            update: data,
        });
    }
});

test.afterAll(async () => {
    await db.monitors.deleteMany({ where: { id: { in: fixtureIds } } });
    await db.$disconnect();
});

async function openMonitors(page: Page) {
    // No fixture can contact a real linked account or Vinted.
    await page.route("**/api/account", (route) =>
        route.fulfill({ json: { linked: false } }),
    );
    await page.goto("/dashboard");
    await expect(
        page.getByRole("heading", { name: /Your monitors/ }),
    ).toBeVisible();
}

test("opens monitor sections from shortcuts and reveals invalid required fields", async ({
    page,
}) => {
    await page.goto("/monitors/new");
    const create = page.getByRole("button", {
        name: "Create Monitor",
        exact: true,
    });
    await expect(create).toBeEnabled();
    const shortcuts = page.getByRole("navigation", {
        name: "Monitor setup sections",
    });
    await shortcuts.getByRole("link", { name: "Filters", exact: true }).click();
    await expect(page.locator("#monitor-filters")).toHaveCount(1);
    await expect(page.locator("#monitor-filters")).toHaveAttribute("open", "");
    await expect(page.locator("#monitor-filters > summary")).toBeFocused();
    const current = shortcuts.locator('[aria-current="location"]');
    await expect(current).toContainText("Filters");
    await expect(current).not.toHaveCSS("background-color", "rgba(0, 0, 0, 0)");
    await page.evaluate(() => window.scrollTo({ top: 0, behavior: "instant" }));
    await expect(current).toContainText("Basics");
    await shortcuts.getByRole("link", { name: "Preview", exact: true }).click();
    await expect(
        page.getByRole("button", { name: "Copy preview URL" }),
    ).toBeVisible();
    await expect(current).toContainText("Preview");
    await expect(current).toBeInViewport();
    await page.locator("#monitor-basics > summary").click();
    await expect(page.locator("#monitor-basics")).not.toHaveAttribute(
        "open",
        "",
    );
    await create.click();
    await expect(page.locator("#monitor-basics")).toHaveAttribute("open", "");
    await expect(
        page.getByLabel("Monitor Name", { exact: true }),
    ).toBeFocused();
});

test("tracks Proxy Source when the end of a monitor form is too short to scroll to the top", async ({
    page,
    isMobile,
}) => {
    if (!isMobile) await page.setViewportSize({ width: 1440, height: 1100 });
    for (const path of ["/monitors/new", "/monitors/990701/edit"]) {
        await page.goto(path);
        const nav = page.getByRole("navigation", {
            name: "Monitor setup sections",
        });
        const current = nav.locator('[aria-current="location"]');
        await expect(page.locator("#monitor-proxy-source")).toHaveAttribute(
            "open",
            "",
        );
        await expect(current).toContainText("Basics");
        await page.evaluate(() =>
            window.scrollTo({
                top: document.documentElement.scrollHeight,
                behavior: "instant",
            }),
        );
        await expect(current).toContainText("Proxy Source");
        await expect(current).toBeInViewport();
        await nav.getByRole("link", { name: "Preview" }).click();
        await expect(current).toContainText("Preview");
        await page.evaluate(() =>
            window.scrollBy({ top: -140, behavior: "instant" }),
        );
        await expect(current).toContainText("Proxy Source");
        await page.evaluate(() =>
            window.scrollTo({ top: 0, behavior: "instant" }),
        );
        await expect(current).toContainText("Basics");
    }
});

test("recovers proxy settings without losing a new monitor draft", async ({
    page,
}) => {
    await page.route("**/api/proxy-groups", (route) =>
        route.fulfill({ status: 503, json: { error: "Unavailable" } }),
    );
    await page.goto("/monitors/new");
    await page
        .getByLabel("Monitor Name", { exact: true })
        .fill("My saved draft");
    await expect(
        page
            .getByRole("alert")
            .filter({ hasText: "Proxy settings couldn’t be loaded" }),
    ).toBeVisible();
    const create = page.getByRole("button", {
        name: "Create Monitor",
        exact: true,
    });
    await expect(create).toBeDisabled();
    await page.unroute("**/api/proxy-groups");
    await page.getByRole("button", { name: "Retry", exact: true }).click();
    await expect(create).toBeEnabled();
    await expect(page.getByLabel("Monitor Name", { exact: true })).toHaveValue(
        "My saved draft",
    );
});

test("shows monitor creation progress and preserves a draft after a failed submission", async ({
    page,
}) => {
    let submissions = 0;
    let release!: () => void;
    const gate = new Promise<void>((resolve) => {
        release = resolve;
    });
    await page.route("**/monitors/new", async (route) => {
        const request = route.request();
        const contentType = request.headers()["content-type"] ?? "";
        // Server actions that load saved webhooks also POST to this page.
        // Only the monitor's FormData submission belongs behind this gate.
        if (
            request.method() !== "POST" ||
            !contentType.startsWith("multipart/form-data")
        )
            return route.continue();
        submissions++;
        await gate;
        await route.fulfill({
            status: 503,
            contentType: "text/plain",
            body: "Synthetic service unavailable",
        });
    });
    await page.goto("/monitors/new");
    const name = page.getByLabel("Monitor Name", { exact: true });
    await name.fill("Keep this monitor draft");
    await page.locator('input[name="query_delay_ms"]').fill("2000");
    const create = page.getByRole("button", {
        name: "Create Monitor",
        exact: true,
    });
    await expect(create).toBeEnabled();
    await create.click();
    await expect(
        page.getByRole("button", { name: "Creating…", exact: true }),
    ).toBeDisabled();
    await name.press("Enter");
    release();
    await expect(page.locator("form").getByRole("alert")).toBeVisible();
    await expect(create).toBeEnabled();
    await expect(name).toHaveValue("Keep this monitor draft");
    await expect(page.locator('input[name="query_delay_ms"]')).toHaveValue(
        "2000",
    );
    expect(submissions).toBe(1);
});

test("offers admin navigation links and clears member search with focus restored", async ({
    page,
    isMobile,
}) => {
    await page.goto("/admin/members");
    const search = page.getByRole("searchbox", {
        name: "Search members",
        exact: true,
    });
    await search.fill("member-that-does-not-exist");
    await expect(
        page.getByText("0 matching users", { exact: true }),
    ).toBeVisible();
    await page
        .getByRole("button", { name: "Clear member search", exact: true })
        .click();
    await expect(search).toHaveValue("");
    await expect(search).toBeFocused();
    if (isMobile) {
        await page
            .getByRole("combobox", { name: "Admin section" })
            .selectOption("operations");
    } else {
        const navigation = page.getByRole("navigation", {
            name: "Admin sections",
        });
        await expect(
            navigation.getByRole("link", { name: "Members", exact: true }),
        ).toHaveAttribute("aria-current", "page");
        const operations = navigation.getByRole("link", {
            name: "Operations",
            exact: true,
        });
        await expect(operations).toHaveAttribute("href", "/admin/operations");
        await operations.focus();
        await page.keyboard.press("Enter");
    }
    await expect(page).toHaveURL(/\/admin\/operations$/);
    await page
        .getByRole("group", { name: "Admin views" })
        .getByRole("button", { name: "Logs", exact: true })
        .click();
    await expect(
        page
            .getByRole("group", { name: "Admin views" })
            .getByRole("button", { name: "Logs", exact: true }),
    ).toHaveAttribute("aria-pressed", "true");
    await page.goBack();
    await expect(page).toHaveURL(/\/admin\/members$/);
});

test("keeps new monitor and admin overview within a narrow viewport with enlarged text", async ({
    page,
}) => {
    await page.setViewportSize({ width: 320, height: 844 });
    for (const path of [
        "/monitors/new",
        "/admin/overview",
        "/admin/operations",
        "/admin/features",
    ]) {
        await page.goto(path);
        await expect(
            page.getByRole("heading", {
                level: 1,
                name:
                    path === "/monitors/new" ? "Create Monitor" : "Admin Panel",
                exact: true,
            }),
        ).toBeVisible();
        // Measure the final layout, not a frame during button size transitions.
        await page.addStyleTag({
            content: "*, *::before, *::after { transition: none !important; }",
        });
        if (path === "/monitors/new") {
            await expect(
                page.getByRole("button", {
                    name: "Create Monitor",
                    exact: true,
                }),
            ).toBeEnabled();
        } else if (path === "/admin/overview") {
            await expect(
                page.getByText("Loading overview...", { exact: true }),
            ).toBeHidden();
        }
        for (const dark of [false, true]) {
            await page.evaluate((dark) => {
                document.documentElement.style.fontSize = "200%";
                document.documentElement.classList.toggle("dark", dark);
            }, dark);
            await expect
                .poll(
                    () =>
                        page.evaluate(
                            () =>
                                document.documentElement.scrollWidth <=
                                innerWidth,
                        ),
                    { message: `No horizontal overflow on ${path}` },
                )
                .toBe(true);
            if (path === "/admin/features") {
                const dependency = page
                    .getByText("Requires Vinted Account", { exact: true })
                    .first();
                const bounds = await dependency.boundingBox();
                expect(bounds).not.toBeNull();
                expect(bounds!.x + bounds!.width).toBeLessThanOrEqual(320);
            }
        }
    }
});

test("keeps account navigation compact and browser status readable in both themes", async ({
    page,
}) => {
    await page.goto("/account");
    const connections = page.getByRole("navigation", {
        name: "Account connections",
    });
    await expect(connections.getByRole("link")).toHaveCount(2);
    for (const link of await connections.getByRole("link").all()) {
        expect((await link.boundingBox())!.height).toBeLessThanOrEqual(36);
    }
    await page.evaluate(() =>
        window.postMessage(
            {
                type: "VINTRACK_EXTENSION_READY",
                payload: {
                    installed: true,
                    configured: true,
                    version: "0.4.2",
                },
            },
            window.location.origin,
        ),
    );
    await expect(page.getByText("v0.4.2", { exact: true })).toBeVisible();
    const fallback = page
        .locator("summary")
        .filter({ hasText: "Manual token link" });
    await fallback.focus();
    await page.keyboard.press("Enter");
    await expect(
        page.getByLabel("Access Token", { exact: true }),
    ).toBeVisible();
    await expect(
        page.getByRole("button", { name: "Link Account", exact: true }),
    ).toBeDisabled();
    await page.setViewportSize({ width: 320, height: 844 });
    for (const dark of [false, true]) {
        await page.evaluate((dark) => {
            document.documentElement.style.fontSize = "200%";
            document.documentElement.classList.toggle("dark", dark);
        }, dark);
        await expect
            .poll(() =>
                page.evaluate(
                    () => document.documentElement.scrollWidth <= innerWidth,
                ),
            )
            .toBe(true);
    }
});

test("filters monitors with the keyboard and restores focus on mobile", async ({
    page,
}) => {
    await openMonitors(page);
    const search = page.getByRole("searchbox", { name: "Search monitors" });
    const trigger = page.getByRole("button", {
        name: "Search monitors",
        exact: true,
    });
    const compact = page.viewportSize()!.width < 768;
    if (compact) {
        await expect(search).toBeHidden();
        await expect(trigger).toHaveAttribute("aria-expanded", "false");
        await trigger.focus();
        await page.keyboard.press("Enter");
    } else {
        await expect(trigger).toBeHidden();
        await expect(search).toBeVisible();
        await page.keyboard.press("/");
    }
    await expect(search).toBeFocused();
    await search.fill("FR wool");
    await expect(page.getByTestId("monitor-card")).toHaveCount(1);
    await expect(page.getByTestId("monitor-card")).toContainText(
        "Vintage outerwear",
    );
    await page
        .getByRole("group", { name: "Filter monitors by status" })
        .getByRole("button", { name: /Active/ })
        .click();
    await expect(
        page.getByRole("heading", { name: "No matching monitors" }),
    ).toBeVisible();
    await expect(
        page.getByText("No monitors yet", { exact: true }),
    ).toHaveCount(0);
    await page
        .getByRole("button", { name: "Clear search and filters" })
        .click();
    await expect(search).toHaveValue("");
    await expect(page.getByTestId("monitor-card")).toHaveCount(4);
    await expect(page.getByTestId("monitor-result-count")).toHaveText(
        "Showing 4 of 4 monitors",
    );
    await search.fill("carhartt");
    await search.press("Escape");
    await expect(search).toHaveValue("");
    await expect(search).toBeFocused();
    await expect(page.getByTestId("monitor-card")).toHaveCount(4);
    await search.press("Escape");
    if (compact) {
        await expect(search).toBeHidden();
        await expect(trigger).toBeFocused();
        await trigger.click();
        await expect(search).toHaveValue("");
        await page
            .getByRole("button", { name: "Close monitor search" })
            .click();
        await expect(search).toBeHidden();
        await expect(trigger).toBeFocused();
    } else {
        await expect(search).toBeVisible();
        await expect(search).not.toBeFocused();
    }
});

test("lists active monitors before paused ones", async ({ page }) => {
    await openMonitors(page);
    const headings = page.getByTestId("monitor-status-heading");
    await expect(headings).toHaveText([/^Active\s*\d+$/, /^Paused\s*\d+$/]);

    const statuses = await page
        .getByTestId("monitor-card")
        .evaluateAll((cards) =>
            cards.map((card) =>
                [...card.querySelectorAll("button")].some(
                    (button) => button.textContent?.trim() === "Resume",
                )
                    ? "paused"
                    : "active",
            ),
        );
    expect(statuses).toContain("active");
    expect(statuses).toContain("paused");
    expect(statuses).toEqual([...statuses].sort());

    await page
        .getByRole("group", { name: "Filter monitors by status" })
        .getByRole("button", { name: /Active/ })
        .click();
    await expect(headings).toHaveCount(0);
});

test("selects only visible monitors and makes hidden selections explicit", async ({
    page,
}) => {
    await openMonitors(page);
    await startSelectingMonitors(page);
    if (page.viewportSize()!.width < 768) {
        await page
            .getByRole("button", { name: "Search monitors", exact: true })
            .click();
    }
    await page
        .getByRole("searchbox", { name: "Search monitors" })
        .fill("workwear");
    await page
        .getByRole("checkbox", { name: "Select visible monitors" })
        .check();
    await expect(page.getByText("1 selected", { exact: true })).toBeVisible();
    await page.getByRole("button", { name: "Clear monitor search" }).click();
    await page
        .getByRole("group", { name: "Filter monitors by status" })
        .getByRole("button", { name: /Paused/ })
        .click();
    await expect(page.getByTestId("monitor-card")).toHaveCount(2);
    await expect(
        page.getByText("1 selected outside this view", { exact: true }),
    ).toBeVisible();
    await page
        .getByRole("checkbox", { name: "Select visible monitors" })
        .check();
    await expect(page.getByText("3 selected", { exact: true })).toBeVisible();
    await page
        .getByRole("checkbox", { name: "Select visible monitors" })
        .uncheck();
    await expect(page.getByText("1 selected", { exact: true })).toBeVisible();
    await page.getByRole("button", { name: "Clear", exact: true }).click();
    const bulkEdit = page.getByRole("button", {
        name: "Bulk edit",
        exact: true,
    });
    if (page.viewportSize()!.width < 640) {
        await expect(bulkEdit).toBeHidden();
        await expect(
            page.getByRole("checkbox", { name: "Select visible monitors" }),
        ).toBeHidden();
    } else {
        await expect(bulkEdit).toBeDisabled();
    }
});

test("shows monitor status details and restores focus", async ({ page }) => {
    await openMonitors(page);
    const status = page.getByRole("button", {
        name: "Status for Vintage outerwear",
        exact: true,
    });
    await status.focus();
    await page.keyboard.press("Enter");
    const details = page.getByRole("dialog", {
        name: "Status for Vintage outerwear",
    });
    await expect(details).toContainText(
        "This search is paused. Resume it to look for new listings.",
    );
    await page.keyboard.press("Escape");
    await expect(details).toBeHidden();
    await expect(status).toBeFocused();
});

test("prevents repeated monitor starts and restores a failed action", async ({
    page,
}) => {
    let submissions = 0;
    let release!: () => void;
    const gate = new Promise<void>((resolve) => {
        release = resolve;
    });
    await page.route("**/dashboard", async (route) => {
        if (
            route.request().method() !== "POST" ||
            !route.request().postData()?.includes("990702")
        )
            return route.continue();
        submissions++;
        await gate;
        await route.fulfill({
            status: 503,
            contentType: "text/plain",
            body: "Synthetic service unavailable",
        });
    });
    try {
        await openMonitors(page);
        const card = page
            .getByTestId("monitor-card")
            .filter({ hasText: "Vintage outerwear" });
        await card.getByRole("button", { name: "Resume", exact: true }).click();
        const pending = card.getByRole("button", {
            name: "Starting…",
            exact: true,
        });
        await expect(pending).toBeDisabled();
        await expect(pending).toHaveAttribute("aria-busy", "true");
        await pending.click({ force: true });
        release();
        await expect(
            card.getByRole("button", { name: "Resume", exact: true }),
        ).toBeEnabled();
        await expect(card.getByRole("status")).toHaveText("Paused");
        expect(submissions).toBe(1);
    } finally {
        release();
    }
});

test("shows notification saving progress and recovers the previous preference", async ({
    page,
}) => {
    let release!: () => void;
    const gate = new Promise<void>((resolve) => {
        release = resolve;
    });
    await page.route("**/dashboard", async (route) => {
        if (
            route.request().method() !== "POST" ||
            !route.request().postData()?.includes("990001")
        )
            return route.continue();
        await gate;
        await route.fulfill({
            status: 503,
            contentType: "text/plain",
            body: "Synthetic service unavailable",
        });
    });
    try {
        await openMonitors(page);
        const toggle = page.getByRole("switch", {
            name: "Notifications for E2E Mock Feed",
        });
        await expect(toggle).toBeChecked();
        await toggle.click();
        await expect(toggle).toBeDisabled();
        await expect(toggle).toHaveAttribute("aria-busy", "true");
        await expect(toggle).not.toBeChecked();
        release();
        await expect(toggle).toBeEnabled();
        await expect(toggle).toBeChecked();
        await expect(toggle).toHaveAttribute("aria-busy", "false");
    } finally {
        release();
    }
});

test("copies the monitor ID and confirms deletion from the detail menu", async ({
    page,
}) => {
    await page.addInitScript(() => {
        Object.defineProperty(navigator, "clipboard", {
            value: {
                writeText: async (value: string) => {
                    document.body.dataset.copiedId = value;
                },
            },
        });
    });
    await page.goto("/monitors/990702");
    await expect(
        page
            .getByRole("main")
            .locator(".monitor-details")
            .getByText("wool overshirt", { exact: true }),
    ).toBeVisible();
    await expect(
        page.getByRole("link", { name: "Edit", exact: true }),
    ).toHaveAttribute("href", "/monitors/990702/edit");
    await expect(page.getByRole("button", { name: "Resume" })).toBeVisible();
    await expect(page.getByRole("button", { name: /Delete/ })).toHaveCount(0);

    const actions = page.getByRole("button", { name: "More monitor actions" });
    await actions.click();
    await page.getByRole("menuitem", { name: /Copy ID.*990702/ }).click();
    await expect(page.locator("body")).toHaveAttribute(
        "data-copied-id",
        "990702",
    );
    await expect(actions).toBeFocused();

    await actions.press("Enter");
    await page.getByRole("menuitem", { name: "Delete monitor" }).click();
    const dialog = page.getByRole("dialog", { name: "Delete monitor?" });
    await expect(dialog).toContainText("Vintage outerwear");
    await expect(dialog.getByRole("button", { name: "Cancel" })).toBeFocused();
    await page.keyboard.press("Escape");
    await expect(dialog).toBeHidden();
    await expect(actions).toBeFocused();
    await expect(page).toHaveURL(/\/monitors\/990702$/);
});

test("returns dashboard edits to the dashboard and detail edits to the monitor", async ({
    page,
}) => {
    await openMonitors(page);
    const edit = page
        .getByTestId("monitor-card")
        .filter({ hasText: "Carhartt workwear" })
        .getByRole("link", { name: "Edit monitor", exact: true });
    await edit.click();
    const back = page.getByRole("link", {
        name: "Back to dashboard",
        exact: true,
    });
    await expect(back).toHaveAttribute("href", "/dashboard");
    await back.click();
    await expect(page).toHaveURL(/\/dashboard$/);
    await edit.click();
    await expect(
        page.getByRole("link", { name: "Cancel", exact: true }),
    ).toHaveAttribute("href", "/dashboard");
    await page
        .getByRole("button", { name: "Save Changes", exact: true })
        .click();
    await expect(page).toHaveURL(/\/dashboard$/);
    await page.goto("/monitors/990701/edit");
    const nav = page.getByRole("navigation", {
        name: "Monitor setup sections",
    });
    await nav.getByRole("link", { name: "Notifications" }).click();
    await expect(nav.locator('[aria-current="location"]')).toContainText(
        "Notifications",
    );
    await page
        .getByRole("link", { name: "Back to monitor", exact: true })
        .click();
    await expect(page).toHaveURL(/\/monitors\/990701$/);
});

test("keeps mobile navigation out of the tab order until opened and restores focus", async ({
    page,
}) => {
    await page.setViewportSize({ width: 390, height: 844 });
    await openMonitors(page);
    const opener = page.getByRole("button", {
        name: "Open navigation",
        exact: true,
    });
    await expect(
        page.getByRole("navigation", { name: "Main navigation" }),
    ).toHaveCount(0);
    await opener.click();
    const navigation = page.getByRole("dialog", {
        name: "Vintrack navigation",
    });
    await expect(navigation).toBeVisible();
    await expect(
        navigation.getByRole("link", { name: "Dashboard", exact: true }),
    ).toHaveAttribute("aria-current", "page");
    await page.keyboard.press("Escape");
    await expect(navigation).toHaveCount(0);
    await expect(opener).toBeFocused();
    await opener.click();
    await navigation.getByRole("link", { name: "Guide", exact: true }).click();
    await expect(page).toHaveURL(/\/guide$/);
    await expect(navigation).toHaveCount(0);
    await expect(
        page.getByRole("heading", { name: /Guide/ }).first(),
    ).toBeVisible();
});

test("offers a skip link and breadcrumb navigation on monitor detail pages", async ({
    page,
}) => {
    await openMonitors(page);
    await page.keyboard.press("Tab");
    await expect(
        page.getByRole("link", { name: "Skip to content" }),
    ).toBeFocused();
    await page.keyboard.press("Enter");
    await expect(page.locator("#dashboard-content")).toBeFocused();
    await page.goto("/monitors/990701/edit?from=dashboard");
    if ((page.viewportSize()?.width ?? 0) < 640) {
        await page
            .getByRole("button", { name: "Open navigation", exact: true })
            .click();
        await page
            .getByRole("dialog", { name: "Vintrack navigation" })
            .getByRole("link", { name: "Dashboard", exact: true })
            .click();
        await expect(page).toHaveURL(/\/dashboard$/);
        return;
    }
    const crumbs = page.getByRole("navigation", { name: "Breadcrumb" });
    await expect(crumbs).toContainText("Edit Monitor");
    if ((page.viewportSize()?.width ?? 0) >= 640) {
        await expect(
            crumbs.getByRole("link", { name: "Details", exact: true }),
        ).toHaveAttribute("href", "/monitors/990701");
    }
    await crumbs.getByRole("link", { name: "Monitors", exact: true }).click();
    await expect(page).toHaveURL(/\/dashboard$/);
});

test("keeps the notification popover within a narrow viewport and restores focus", async ({
    page,
}) => {
    await page.setViewportSize({ width: 320, height: 740 });
    await page.route("**/api/account", (route) =>
        route.fulfill({ json: { linked: true, domain: "www.vinted.de" } }),
    );
    await page.route("**/api/items/liked", (route) =>
        route.fulfill({ json: { item_ids: [] } }),
    );
    await page.route("**/api/notifications?**", (route) =>
        route.fulfill({
            json: {
                notifications: [
                    {
                        id: "1",
                        body: "A new offer is ready to review.",
                        is_read: false,
                        url: "https://www.vinted.de/inbox",
                    },
                ],
            },
        }),
    );
    await page.goto("/dashboard");
    const bell = page.getByRole("button", {
        name: "Open Vinted notifications",
    });
    await bell.click();
    const popover = page.getByRole("dialog", { name: "Vinted notifications" });
    await expect(popover.getByText("Unread", { exact: true })).toBeVisible();
    const box = await popover.boundingBox();
    expect(box).not.toBeNull();
    expect(box!.x).toBeGreaterThanOrEqual(0);
    expect(box!.x + box!.width).toBeLessThanOrEqual(320);
    await page.keyboard.press("Escape");
    await expect(popover).toHaveCount(0);
    await expect(bell).toBeFocused();
});

for (const theme of ["light", "dark"] as const) {
    test(`keeps monitor controls usable at 320px and 200% text in ${theme}`, async ({
        page,
    }) => {
        await page.setViewportSize({ width: 320, height: 740 });
        await page.emulateMedia({
            colorScheme: theme,
            reducedMotion: "reduce",
            contrast: "more",
        });
        await page.addInitScript(
            (theme) => localStorage.setItem("theme", theme),
            theme,
        );
        await openMonitors(page);
        await page.addStyleTag({ content: "html { font-size: 200%; }" });
        await page
            .getByRole("button", { name: "Search monitors", exact: true })
            .click();
        const search = page.getByRole("searchbox", { name: "Search monitors" });
        await search.fill("carhartt");
        await expect(page.getByTestId("monitor-card")).toHaveCount(1);
        const clear = page.getByRole("button", {
            name: "Clear monitor search",
        });
        await clear.scrollIntoViewIfNeeded();
        await expect(clear).toBeInViewport();
        await search.press("Tab");
        await expect(clear).toBeFocused();
        expect(
            await clear.evaluate((node) => getComputedStyle(node).outlineStyle),
        ).toBe("solid");
        expect(
            await page.evaluate(
                () => document.documentElement.scrollWidth <= window.innerWidth,
            ),
        ).toBe(true);
    });
}

test("reports the actual live stream state and its recovery", async ({
    page,
}) => {
    await page.addInitScript(() => {
        Reflect.set(
            window,
            "EventSource",
            class {
                onopen: (() => void) | null = null;
                onerror: (() => void) | null = null;
                constructor() {
                    Reflect.set(window, "__uxStream", this);
                }
                close() {}
            },
        );
    });
    await openMonitors(page);
    await expect(
        page.getByRole("status", { name: "Connecting", exact: true }),
    ).toBeVisible();
    await expect
        .poll(() =>
            page.evaluate(
                () => typeof Reflect.get(window, "__uxStream")?.onopen,
            ),
        )
        .toBe("function");
    await page.evaluate(() => Reflect.get(window, "__uxStream").onopen());
    await expect(
        page.getByRole("status", { name: "Live updates", exact: true }),
    ).toBeVisible();
    await page.evaluate(() => Reflect.get(window, "__uxStream").onerror());
    await expect(
        page.getByRole("status", { name: "Reconnecting", exact: true }),
    ).toBeVisible();
    await page.evaluate(() => Reflect.get(window, "__uxStream").onopen());
    await expect(
        page.getByRole("status", { name: "Live updates", exact: true }),
    ).toBeVisible();
});

test("opens the live stream without waiting for a new listing", async ({
    page,
}) => {
    await openMonitors(page);
    await expect(
        page.getByRole("status", { name: "Live updates", exact: true }),
    ).toBeVisible();
});

test("restores the compact topbar, original palette and working light mode toggle", async ({
    page,
}) => {
    await page.setViewportSize({ width: 1440, height: 1000 });
    await page.addInitScript(() => {
        if (!localStorage.getItem("theme"))
            localStorage.setItem("theme", "dark");
    });
    await openMonitors(page);
    const theme = page
        .locator("header")
        .getByRole("button", { name: "Toggle color theme" });
    await expect(theme).toBeVisible();
    await expect(page.locator("html")).toHaveClass(/dark/);
    await theme.click();
    await expect(page.locator("html")).not.toHaveClass(/dark/);
    expect(
        await page
            .locator(".dashboard-shell")
            .evaluate((node) =>
                getComputedStyle(node).getPropertyValue("--primary").trim(),
            ),
    ).toBe(
        await page
            .locator("html")
            .evaluate((node) =>
                getComputedStyle(node).getPropertyValue("--primary").trim(),
            ),
    );
    expect((await page.locator("header").boundingBox())?.height).toBe(48);
    expect((await theme.boundingBox())?.height).toBe(32);
    const field = page.locator(".search-field").filter({
        has: page.getByRole("searchbox", { name: "Search monitors" }),
    });
    await expect(field).toHaveCSS("height", "38px");
    const filters = page.getByRole("group", {
        name: "Filter monitors by status",
    });
    for (const button of await filters.getByRole("button").all()) {
        expect((await button.boundingBox())?.height).toBeLessThanOrEqual(32);
    }
    await page.reload();
    await expect(page.locator("html")).not.toHaveClass(/dark/);
    await theme.click();
    await expect(page.locator("html")).toHaveClass(/dark/);
});

test("keeps dashboard settings stable across tabs and defers the seller list", async ({
    page,
}) => {
    let requests = 0;
    await page.route("**/api/seller-bans", (route) => {
        requests++;
        return route.fulfill({ json: [] });
    });
    await openMonitors(page);
    const settings = page.getByRole("dialog", { name: "Dashboard settings" });
    await expect(page.getByTestId("monitor-card").first()).toBeVisible();
    expect(requests).toBe(0);
    await openDashboardSettings(page);
    await expect(settings).toBeVisible();
    const size = () =>
        settings.evaluate((element) => [
            element.clientWidth,
            element.clientHeight,
        ]);
    const initial = await size();
    for (const name of ["Telegram", "App push", "Banned sellers", "Alerts"]) {
        await settings.getByRole("tab", { name, exact: true }).click();
        await expect(settings.getByRole("tabpanel", { name })).toBeVisible();
        expect(await size()).toEqual(initial);
    }
    expect(requests).toBe(1);

    await page.keyboard.press("Escape");
    await expect(settings).toBeHidden();
    await expect(
        page.getByRole("button", {
            name:
                page.viewportSize()!.width < 640
                    ? "Monitor actions"
                    : "Dashboard settings",
        }),
    ).toBeFocused();
});

test("app push settings explain setup and list the member's devices", async ({
    page,
}) => {
    let configured = false;
    let tests = 0;
    await page.route("**/api/push/subscription", (route) =>
        route.fulfill({
            json: configured
                ? {
                      configured: true,
                      publicKey:
                          "BCVxsr7N_eNgVRqvHtD0zTZsEc6-VV-JvLexhqUzORcxaOzi6-AYWXvTBHm4bjyPjs7Vd8pZGH6SRpkNtoIAiw4",
                      devices: [
                          {
                              endpoint: "https://web.push.apple.com/e2e-device",
                              label: "iPhone",
                              createdAt: "2026-12-20T10:00:00.000Z",
                          },
                      ],
                  }
                : { configured: false, publicKey: null, devices: [] },
        }),
    );
    await page.route("**/api/push/test", (route) => {
        tests++;
        return route.fulfill({ json: { success: true, devices: 1 } });
    });

    await openMonitors(page);
    const settings = page.getByRole("dialog", { name: "Dashboard settings" });
    await openDashboardSettings(page);
    await settings.getByRole("tab", { name: "App push", exact: true }).click();
    await expect(
        settings.getByText(
            "Push notifications are not set up on this Vintrack instance.",
        ),
    ).toBeVisible();

    configured = true;
    await page.keyboard.press("Escape");
    await page.reload();
    await openDashboardSettings(page);
    await settings.getByRole("tab", { name: "App push", exact: true }).click();
    const panel = settings.getByTestId("push-notifications-panel");
    await expect(
        panel.getByRole("list", { name: "Devices with push" }),
    ).toContainText("iPhone");
    await panel.getByRole("button", { name: "Test" }).click();
    await expect(page.getByText("Test sent")).toBeVisible();
    expect(tests).toBe(1);
});
