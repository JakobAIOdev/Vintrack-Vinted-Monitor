import { expect, test, type Page } from "@playwright/test";
import { PrismaClient } from "@prisma/client";

async function installBrowserAlertMocks(page: Page) {
    await page.addInitScript(() => {
        type AlertTestWindow = typeof window & {
            __vintrackOscillatorStarts: number;
            __emitVintrackItem: (item: Record<string, unknown>) => void;
        };

        const testWindow = window as AlertTestWindow;
        testWindow.__vintrackOscillatorStarts = 0;

        const audioParam = {
            setValueAtTime: () => undefined,
            exponentialRampToValueAtTime: () => undefined,
        };

        class MockAudioContext {
            state = "running";
            currentTime = 0;
            destination = {};

            createGain() {
                return {
                    gain: audioParam,
                    connect: () => undefined,
                    disconnect: () => undefined,
                };
            }

            createOscillator() {
                return {
                    type: "sine",
                    frequency: audioParam,
                    connect: () => undefined,
                    start: () => {
                        testWindow.__vintrackOscillatorStarts += 1;
                    },
                    stop: () => undefined,
                };
            }

            resume() {
                this.state = "running";
                return Promise.resolve();
            }

            close() {
                this.state = "closed";
                return Promise.resolve();
            }
        }

        Object.defineProperty(window, "AudioContext", {
            configurable: true,
            value: MockAudioContext,
        });

        const eventSources: MockEventSource[] = [];

        class MockEventSource {
            onmessage: ((event: MessageEvent<string>) => void) | null = null;
            closed = false;

            constructor(public readonly url: string) {
                eventSources.push(this);
            }

            close() {
                this.closed = true;
            }
        }

        Object.defineProperty(window, "EventSource", {
            configurable: true,
            value: MockEventSource,
        });

        testWindow.__emitVintrackItem = (item) => {
            const event = {
                data: JSON.stringify(item),
            } as MessageEvent<string>;
            for (const source of eventSources) {
                if (!source.closed) source.onmessage?.(event);
            }
        };
    });
}

test.describe("dashboard feed", () => {
    test.skip(
        process.env.E2E_TEST_MODE !== "true",
        "dashboard feed e2e requires E2E_TEST_MODE and seeded database",
    );

    test("renders seeded mock Vinted items with listing metadata", async ({
        page,
    }) => {
        await page.goto("/feed");

        await expect(page).toHaveTitle(/Vintrack/i);
        await expect(
            page.getByRole("heading", { name: "Live Feed" }),
        ).toBeVisible();
        await expect(page.getByText("Live · 1 monitor")).toBeVisible();

        const nikeCard = page
            .getByTestId("item-card")
            .filter({ hasText: "E2E Nike Dunk Low Retro" })
            .first();

        await expect(nikeCard).toBeVisible();
        const listing = nikeCard.getByRole("link", {
            name: "Open listing",
        });
        const titleLink = nikeCard
            .getByRole("heading")
            .getByRole("link", { name: "E2E Nike Dunk Low Retro" });
        for (const link of [listing, titleLink]) {
            await expect(link).toHaveAttribute(
                "href",
                "https://www.vinted.de/items/990001-nike-dunk-low-retro",
            );
            await expect(link).toHaveAttribute("target", "_blank");
            await link.click({ trial: true });
        }
        await expect(nikeCard.getByText("Nike", { exact: true })).toBeVisible();
        await expect(nikeCard.getByText("42", { exact: true })).toBeVisible();
        await expect(nikeCard.getByText("🇩🇪 DE")).toBeVisible();
        await expect(nikeCard.getByText("⭐ 4.9 (58)")).toBeVisible();
        await expect(nikeCard.getByText("@e2e_seller_one")).toBeVisible();
        await expect(
            nikeCard.locator(
                'a[href="https://www.vinted.de/member/880001-e2e_seller_one"]',
            ),
        ).toBeVisible();
        await expect(nikeCard.getByText("19.00 EUR")).toBeVisible();
        await expect(nikeCard.getByText("24.49 EUR total")).toBeVisible();
        await expect(nikeCard.getByText("E2E Mock Feed")).toBeVisible();
        const marketBadge = nikeCard.getByRole("button", {
            name: "58% below market · check first",
        });
        await expect(marketBadge).toHaveAttribute("aria-expanded", "false");
        const cardHeight = (await nikeCard.boundingBox())?.height;
        await marketBadge.click();
        const evidence = page.getByTestId("market-evidence");
        await expect(evidence).toContainText(
            /same product mostly asks .*38.*52.*median .*45.*18 listings.*not sold prices/,
        );
        await expect(evidence).toContainText(
            /Price far below comparable listings.*not a verdict on authenticity/,
        );
        await expect(
            evidence.getByRole("link", { name: /Nike Dunk Low Panda/ }),
        ).toHaveAttribute("href", /990101/);
        // The details float above the feed and never stretch the grid row.
        expect((await nikeCard.boundingBox())?.height).toBe(cardHeight);
        await page.keyboard.press("Escape");
        await expect(evidence).toHaveCount(0);
        const carharttCard = page
            .getByTestId("item-card")
            .filter({ hasText: "E2E Carhartt Detroit Jacket" })
            .first();
        await expect(carharttCard).toBeVisible();
        await expect(carharttCard.getByText(/market/)).toHaveCount(0);

        const dealsOnly = page.getByRole("button", { name: "Deals only" });
        await dealsOnly.click();
        await expect(carharttCard).toHaveCount(0);
        // A suspiciously cheap listing is no deal.
        await expect(nikeCard).toHaveCount(0);
        await dealsOnly.click();
        await expect(carharttCard).toBeVisible();

        await expect(
            nikeCard.locator('img[src="/mock-images/vinted-1.svg"]').first(),
        ).toBeVisible();
    });

    test("shows market price and risk hints only while the setting is on", async ({
        page,
    }, testInfo) => {
        test.skip(
            testInfo.project.name !== "chromium",
            "Global member preference mutation is covered once.",
        );
        const nikeCard = page
            .getByTestId("item-card")
            .filter({ hasText: "E2E Nike Dunk Low Retro" })
            .first();
        const setMarketSignals = async (enabled: boolean) => {
            await page.goto("/monitors");
            await page
                .getByRole("button", { name: "Dashboard settings" })
                .click();
            const alerts = page
                .getByRole("dialog", { name: "Dashboard settings" })
                .getByRole("tabpanel", { name: "Alerts" });
            const toggle = alerts.getByRole("switch", {
                name: "Toggle market price and risk hints",
            });
            await expect(toggle).toHaveAttribute(
                "aria-checked",
                String(!enabled),
            );
            await toggle.click();
            await expect(toggle).toHaveAttribute(
                "aria-checked",
                String(enabled),
            );
            await expect(toggle).toBeEnabled();
        };

        await setMarketSignals(false);
        await page.goto("/feed");
        await expect(nikeCard).toBeVisible();
        await expect(nikeCard.getByText("58% below market")).toHaveCount(0);
        await expect(nikeCard.getByText(/check first/)).toHaveCount(0);

        await setMarketSignals(true);
        await page.goto("/feed");
        await expect(nikeCard.getByText("58% below market")).toBeVisible();
        await expect(nikeCard.getByText(/check first/)).toBeVisible();
    });

    test("saves the deal alert rule and restores it in the form", async ({
        page,
    }, testInfo) => {
        test.skip(
            testInfo.project.name !== "chromium",
            "Shared monitor mutation is covered once.",
        );
        const field = page.getByTestId("deal-alert-field");
        const ruleSwitch = field.getByRole("switch", {
            name: "Only alert me about good prices",
        });
        const withoutEstimate = field.getByRole("checkbox", {
            name: /no market price is known/,
        });
        const openNotifications = async () => {
            await page.goto("/monitors/990001/edit");
            await page
                .locator("#monitor-notifications")
                .getByText("Notifications", { exact: true })
                .first()
                .click();
            await expect(ruleSwitch).toBeVisible();
        };
        const save = async () => {
            await page.getByRole("button", { name: /^Save/ }).first().click();
            await page.waitForURL((url) => !url.pathname.endsWith("/edit"));
        };

        await openNotifications();
        await expect(ruleSwitch).toHaveAttribute("aria-checked", "false");
        await ruleSwitch.click();
        await field.getByRole("button", { name: "30%" }).click();
        await withoutEstimate.click();
        await save();

        await openNotifications();
        await expect(ruleSwitch).toHaveAttribute("aria-checked", "true");
        await expect(
            field.getByRole("button", { name: "30%" }),
        ).toHaveAttribute("aria-pressed", "true");
        await expect(withoutEstimate).not.toBeChecked();

        await ruleSwitch.click();
        await save();
        await openNotifications();
        await expect(ruleSwitch).toHaveAttribute("aria-checked", "false");
    });

    test("hides market prices and keeps the saved rule without access", async ({
        page,
    }, testInfo) => {
        test.skip(
            testInfo.project.name !== "chromium",
            "Global feature policy mutation is covered once.",
        );
        const db = new PrismaClient();
        const setPolicy = (allowed: boolean) =>
            db.feature_policies.update({
                where: { feature: "market_signals" },
                data: { admin_enabled: allowed },
            });
        const rule = () =>
            db.monitors.findUniqueOrThrow({
                where: { id: 990001 },
                select: { min_deal_percent: true },
            });
        try {
            await db.monitors.update({
                where: { id: 990001 },
                data: { min_deal_percent: 25 },
            });
            await setPolicy(false);

            await page.goto("/feed");
            const nikeCard = page
                .getByTestId("item-card")
                .filter({ hasText: "E2E Nike Dunk Low Retro" })
                .first();
            await expect(nikeCard).toBeVisible();
            await expect(nikeCard.getByText(/below market/)).toHaveCount(0);

            await page.goto("/monitors");
            await page
                .getByRole("button", { name: "Dashboard settings" })
                .click();
            const alerts = page
                .getByRole("dialog", { name: "Dashboard settings" })
                .getByRole("tabpanel", { name: "Alerts" });
            await expect(
                alerts.getByLabel("Toggle duplicate monitor alerts"),
            ).toBeVisible();
            await expect(
                alerts.getByLabel("Toggle market price and risk hints"),
            ).toHaveCount(0);

            await page.goto("/guide/monitors");
            await expect(page.locator("article#price-watches")).toBeVisible();
            await expect(
                page.locator("article#market-price-and-risk-hints"),
            ).toHaveCount(0);

            await page.goto("/monitors/990001/edit");
            await expect(page.locator("#monitor-notifications")).toBeVisible();
            await expect(page.getByTestId("deal-alert-field")).toHaveCount(0);
            await page.getByRole("button", { name: /^Save/ }).first().click();
            await page.waitForURL((url) => !url.pathname.endsWith("/edit"));
            expect((await rule()).min_deal_percent).toBe(25);
        } finally {
            await setPolicy(true);
            await db.monitors.update({
                where: { id: 990001 },
                data: { min_deal_percent: null },
            });
            await db.$disconnect();
        }
    });

    test("filters locally by search and monitor, then clears an empty result", async ({
        page,
    }) => {
        await page.route("**/api/feed?*", async (route) => {
            const response = await route.fetch();
            const items = await response.json();
            await route.fulfill({
                response,
                json: items.map((item: { id: string }) =>
                    String(item.id) === "990002"
                        ? {
                              ...item,
                              monitor_id: 990799,
                              monitor_name: "Workwear finds",
                          }
                        : item,
                ),
            });
        });
        await page.goto("/feed");
        const cards = page.getByTestId("item-card");
        const search = page.getByRole("searchbox", {
            name: "Search feed items",
        });
        await expect(cards).toHaveCount(2);
        if (page.viewportSize()!.width < 768) {
            await expect(search).toBeHidden();
            await page
                .getByRole("button", { name: "Search feed items", exact: true })
                .click();
        } else {
            await expect(search).toBeVisible();
            const monitor = page.getByLabel("Filter feed by monitor");
            const before = await monitor.boundingBox();
            await page.keyboard.press("/");
            await expect(search).toBeFocused();
            expect(await monitor.boundingBox()).toEqual(before);
        }
        await expect(search).toBeFocused();
        await search.fill("42  DUNK nike");
        await expect(cards).toHaveCount(1);
        await expect(cards).toContainText("Nike Dunk");
        await search.press("/");
        await expect(search).toHaveValue("42  DUNK nike/");
        await search.press("Escape");
        await expect(search).toHaveValue("");
        await expect(search).toBeFocused();
        await search.fill("e2e_seller_one");
        await expect(cards).toHaveCount(1);
        await expect(cards).toContainText("Nike Dunk");
        await page.getByRole("button", { name: "Clear feed search" }).click();
        await expect(search).toBeFocused();
        await page.getByLabel("Filter feed by monitor").selectOption("990799");
        await expect(cards).toHaveCount(1);
        await expect(cards).toContainText("Carhartt");
        await search.fill("Nike");
        await expect(
            page.getByRole("heading", { name: "No matching items" }),
        ).toBeVisible();
        await page
            .getByRole("button", { name: "Clear search and filters" })
            .click();
        await expect(cards).toHaveCount(2);
        await expect(search).toHaveValue("");
        await expect(page.getByLabel("Filter feed by monitor")).toHaveValue(
            "all",
        );
    });

    test("recovers from a failed feed request", async ({ page }) => {
        await page.route("**/api/feed?*", (route) =>
            route.fulfill({ status: 503, json: { error: "Unavailable" } }),
        );
        await page.goto("/feed");
        await expect(
            page
                .getByRole("alert")
                .filter({ hasText: "Couldn’t load feed items" }),
        ).toContainText("Couldn’t load feed items");
        await expect(page.getByText("Waiting for items...")).toBeHidden();
        await page.unroute("**/api/feed?*");
        await page.getByRole("button", { name: "Retry", exact: true }).click();
        await expect(page.getByTestId("item-card")).toHaveCount(2);
        await expect(
            page
                .getByRole("alert")
                .filter({ hasText: "Couldn’t load feed items" }),
        ).toBeHidden();
    });

    test("keeps loaded items visible when changing the limit fails", async ({
        page,
    }) => {
        await page.goto("/feed");
        await expect(page.getByTestId("item-card")).toHaveCount(2);
        await page.route("**/api/feed?limit=200", (route) => route.abort());
        await page.getByLabel("Live feed item limit").selectOption("200");
        await expect(
            page
                .getByRole("alert")
                .filter({ hasText: "Couldn’t load feed items" }),
        ).toContainText("Couldn’t load feed items");
        await expect(page.getByTestId("item-card")).toHaveCount(2);
    });

    test("explains how to fill an empty feed without active monitors", async ({
        page,
    }) => {
        await page.route("**/api/feed?*", (route) =>
            route.fulfill({ json: [] }),
        );
        await page.route("**/api/monitors/summary", (route) =>
            route.fulfill({ json: { activeMonitors: 0, totalMonitors: 1 } }),
        );
        await page.goto("/feed");
        await expect(
            page.getByRole("heading", {
                name: "Start a monitor to fill your feed",
            }),
        ).toBeVisible();
        await expect(
            page.getByRole("link", { name: "Manage monitors" }),
        ).toHaveAttribute("href", "/dashboard");
    });

    test("requests the selected item limit", async ({ page }) => {
        await page.goto("/feed");

        const feedResponse = page.waitForResponse((response) => {
            const url = new URL(response.url());
            return (
                url.pathname === "/api/feed" &&
                url.searchParams.get("limit") === "200"
            );
        });

        await page
            .getByRole("combobox", { name: "Live feed item limit" })
            .selectOption("200");

        expect((await feedResponse).ok()).toBe(true);
    });

    test("resets the feed persistently and keeps new live items", async ({
        page,
    }) => {
        await installBrowserAlertMocks(page);
        await page.goto("/feed");

        await expect(page.getByText("E2E Nike Dunk Low Retro")).toBeVisible();
        await page.getByRole("button", { name: "Reset feed" }).click();

        await expect(page.getByText("Waiting for items...")).toBeVisible();
        await expect(
            page.getByText("E2E Nike Dunk Low Retro"),
        ).not.toBeVisible();

        expect(
            await page.evaluate(() =>
                localStorage.getItem("vintrack.liveFeed.resetAt"),
            ),
        ).toMatch(/^\d+$/);

        await page.reload();
        await expect(page.getByText("Waiting for items...")).toBeVisible();

        await page.evaluate(() => {
            const emit = (
                window as typeof window & {
                    __emitVintrackItem: (item: Record<string, unknown>) => void;
                }
            ).__emitVintrackItem;

            emit({
                id: "9999100",
                monitor_id: 910001,
                title: "Item after feed reset",
                brand: "Test Brand",
                price: "20.00 EUR",
                total_price: "23.70 EUR",
                size: "M",
                condition: "Very good",
                url: "https://www.vinted.de/items/9999100",
                image_url: "/mock-images/vinted-1.svg",
                extra_images: null,
                found_at: new Date().toISOString(),
                monitor_name: "E2E Mock Feed",
                location: "DE",
                rating: "5.0",
                seller_id: "990100",
                seller_login: "feed_reset_test",
                seller_profile_url: null,
            });
        });

        await expect(page.getByText("Item after feed reset")).toBeVisible();
    });

    test("opens and closes the item image preview", async ({ page }) => {
        await page.goto("/feed");

        const nikeCard = page
            .getByTestId("item-card")
            .filter({ hasText: "E2E Nike Dunk Low Retro" })
            .first();

        await nikeCard.locator('img[src="/mock-images/vinted-1.svg"]').click();

        const preview = page.locator('img[alt="Preview"]');
        await expect(preview).toBeVisible();
        await expect(preview).toHaveAttribute(
            "src",
            "/mock-images/vinted-1.svg",
        );

        await preview.click();
        await expect(preview).toBeVisible();
        const photo = await preview.boundingBox();
        await page.mouse.click(photo!.x - 5, photo!.y + 6);
        await expect(preview).toBeHidden();
        await nikeCard.getByRole("button", { name: /Open photos/ }).click();
        await expect(preview).toBeVisible();
        await page
            .getByRole("dialog", { name: /Nike/ })
            .click({ position: { x: 2, y: 2 } });
        await expect(preview).toBeHidden();
        await nikeCard.getByRole("button", { name: /Open photos/ }).click();
        await page.keyboard.press("Escape");
        await expect(preview).toBeHidden();
    });

    test("hides items from banned sellers", async ({ page, request }) => {
        const banRes = await request.post("/api/seller-bans", {
            data: {
                seller_id: "880002",
                seller_login: "e2e_seller_two",
                seller_profile_url:
                    "https://www.vinted.de/member/880002-e2e_seller_two",
            },
        });
        expect(banRes.ok()).toBeTruthy();

        await page.goto("/feed");

        await expect(page.getByText("E2E Nike Dunk Low Retro")).toBeVisible();
        await expect(
            page.getByText("E2E Carhartt Detroit Jacket"),
        ).not.toBeVisible();

        const unbanRes = await request.delete("/api/seller-bans/880002");
        expect(unbanRes.ok()).toBeTruthy();
    });

    test("plays and persists one browser sound for an item burst", async ({
        page,
    }) => {
        await installBrowserAlertMocks(page);
        await page.goto("/feed");

        await expect(page.getByText("E2E Nike Dunk Low Retro")).toBeVisible();
        expect(
            await page.evaluate(
                () =>
                    (
                        window as typeof window & {
                            __vintrackOscillatorStarts: number;
                        }
                    ).__vintrackOscillatorStarts,
            ),
        ).toBe(0);

        await page
            .getByRole("button", { name: "Enable item alert sound" })
            .click();
        await expect(
            page.getByRole("button", { name: "Disable item alert sound" }),
        ).toHaveAttribute("aria-pressed", "true");

        const previewStarts = await page.evaluate(
            () =>
                (
                    window as typeof window & {
                        __vintrackOscillatorStarts: number;
                    }
                ).__vintrackOscillatorStarts,
        );
        expect(previewStarts).toBe(4);
        expect(
            await page.evaluate(() =>
                localStorage.getItem("vintrack.browserAlerts.enabled"),
            ),
        ).toBe("true");

        await page.evaluate(() => {
            const emit = (
                window as typeof window & {
                    __emitVintrackItem: (item: Record<string, unknown>) => void;
                }
            ).__emitVintrackItem;
            const baseItem = {
                monitor_id: 910001,
                brand: "Test Brand",
                price: "20.00 EUR",
                total_price: "23.70 EUR",
                size: "M",
                condition: "Very good",
                url: "https://www.vinted.de/items/9999001",
                image_url: "/mock-images/vinted-1.svg",
                extra_images: null,
                found_at: new Date().toISOString(),
                monitor_name: "E2E Mock Feed",
                location: "DE",
                rating: "5.0",
                seller_id: "990001",
                seller_login: "sound_test",
                seller_profile_url: null,
            };

            emit({
                ...baseItem,
                id: "9999001",
                title: "Sound Test Item One",
            });
            emit({
                ...baseItem,
                id: "9999002",
                title: "Sound Test Item Two",
                url: "https://www.vinted.de/items/9999002",
            });
        });

        await expect(page.getByText("Sound Test Item One")).toBeVisible();
        await expect(page.getByText("Sound Test Item Two")).toBeVisible();
        await expect
            .poll(() =>
                page.evaluate(
                    () =>
                        (
                            window as typeof window & {
                                __vintrackOscillatorStarts: number;
                            }
                        ).__vintrackOscillatorStarts,
                ),
            )
            .toBe(previewStarts + 4);

        await page.reload();
        await expect(
            page.getByRole("button", { name: "Disable item alert sound" }),
        ).toHaveAttribute("aria-pressed", "true");

        await page
            .getByRole("button", { name: "Disable item alert sound" })
            .click();
        expect(
            await page.evaluate(() =>
                localStorage.getItem("vintrack.browserAlerts.enabled"),
            ),
        ).toBe("false");
    });

    test("shows item actions only for an active Vinted session", async ({
        page,
    }) => {
        let account = { linked: true, status: "needs_browser_sync" };
        let likesRequests = 0;
        await page.route("**/api/account", (route) =>
            route.fulfill({ json: account }),
        );
        await page.route("**/api/notifications**", (route) =>
            route.fulfill({ json: [] }),
        );
        await page.route("**/api/items/liked", (route) => {
            likesRequests++;
            return route.fulfill({ json: { item_ids: [] } });
        });
        await page.route("**/api/items/like", (route) =>
            route.fulfill({
                status: 401,
                json: { code: "vinted_session_refresh_required" },
            }),
        );

        await page.goto("/feed");
        const card = page.getByTestId("item-card").first();
        const actions = card.getByRole("button", {
            name: /^(Like item|Buy now|Make an offer|Send message to seller)$/,
        });
        await expect(
            card.getByRole("link", { name: "Open listing" }),
        ).toBeVisible();
        await expect(
            card.getByRole("button", { name: /Open photos/ }),
        ).toBeVisible();
        await expect(actions).toHaveCount(0);
        expect(likesRequests).toBe(0);

        async function refreshStatus(status: string) {
            account = { linked: true, status };
            await page.evaluate(() =>
                document.dispatchEvent(new Event("visibilitychange")),
            );
        }

        await refreshStatus("active");
        await expect(actions).toHaveCount(4);
        await card.getByRole("button", { name: "Make an offer" }).click();
        await expect(
            page.getByRole("dialog", { name: "Make an Offer" }),
        ).toBeVisible();
        await refreshStatus("degraded");
        await expect(actions).toHaveCount(0);
        await expect(
            page.getByRole("dialog", { name: "Make an Offer" }),
        ).toHaveCount(0);

        await refreshStatus("active");
        await expect(actions).toHaveCount(4);
        await card
            .getByRole("button", { name: "Like item", exact: true })
            .click();
        await expect(actions).toHaveCount(0);
        await expect(
            card.getByRole("link", { name: "Open listing" }),
        ).toBeVisible();
    });

    test("switches feed layout without losing filters, likes or photo controls", async ({
        page,
    }) => {
        await page.route("**/api/account", (route) =>
            route.fulfill({ json: { linked: true, status: "active" } }),
        );
        await page.route("**/api/items/liked", (route) =>
            route.fulfill({ json: { item_ids: [] } }),
        );
        await page.route("**/api/items/like", (route) =>
            route.fulfill({ json: { success: true } }),
        );
        await page.route("**/api/notifications**", (route) =>
            route.fulfill({ json: [] }),
        );
        await page.goto("/feed");
        await expect(page.getByTestId("item-card").first()).toBeVisible();
        await page.keyboard.press("/");
        await page
            .getByRole("searchbox", { name: "Search feed items" })
            .fill("Nike");
        await page.getByRole("button", { name: "List view" }).click();
        const card = page.getByTestId("item-card");
        await expect(card).toHaveCount(1);
        await expect(card).toHaveCSS("display", "grid");
        await card
            .getByRole("link", { name: "Open listing" })
            .click({ trial: true });
        await card
            .getByRole("button", { name: "Like item", exact: true })
            .click();
        await expect(
            card.getByRole("button", { name: "Unlike item" }),
        ).toHaveAttribute("aria-pressed", "true");
        await card.getByRole("button", { name: /Open photos/ }).click();
        const gallery = page.getByRole("dialog", { name: /Nike/ });
        await gallery.getByRole("button", { name: "Next photo" }).click();
        await expect(gallery.getByText("2 / 3")).toBeVisible();
        await page.keyboard.press("ArrowLeft");
        await expect(gallery.getByText("1 / 3")).toBeVisible();
        await gallery.getByRole("button", { name: "Close photos" }).click();
        await page.getByRole("button", { name: "Grid view" }).click();
        await expect(card).toHaveCount(1);
        await expect(
            card.getByRole("button", { name: "Unlike item" }),
        ).toBeVisible();
    });
});
