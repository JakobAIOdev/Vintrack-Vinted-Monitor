import { expect, test } from "@playwright/test";
import { MARKETING_PAGES } from "../../src/lib/seo";

const marketingPages = [
    {
        route: "/",
        title: "Vintrack – Open-Source Vinted Monitor & Fast Alerts",
        h1: "The open-source Vinted monitor for faster finds.",
        structuredType: "WebSite",
        internalHref: "/vinted-alerts",
    },
    {
        route: "/vinted-alerts",
        title: "Vinted Alerts for New Listings | Vintrack",
        h1: "Get Vinted alerts when matching listings appear.",
        structuredType: "BreadcrumbList",
        internalHref: "/vinted-price-tracker",
    },
    {
        route: "/vinted-price-tracker",
        title: "Vinted Price Tracker & Price Drop Alerts | Vintrack",
        h1: "Track Vinted price drops without checking manually.",
        structuredType: "BreadcrumbList",
        internalHref: "/vinted-alerts",
    },
    {
        route: "/self-hosted-vinted-monitor",
        title: "Self-Hosted Open-Source Vinted Monitor | Vintrack",
        h1: "Run your own open-source Vinted monitor.",
        structuredType: "BreadcrumbList",
        internalHref: "/vinted-alerts",
    },
] as const;

test.describe("public pages", () => {
    for (const marketingPage of marketingPages) {
        test(`${marketingPage.route} exposes unique crawlable metadata`, async ({
            page,
        }) => {
            await page.goto(marketingPage.route);

            await expect(page).toHaveTitle(marketingPage.title);
            await expect(page.locator("h1")).toHaveCount(1);
            await expect(page.locator("h1")).toHaveText(marketingPage.h1);

            const expectedCanonical =
                marketingPage.route === "/"
                    ? new URL(page.url()).origin
                    : new URL(marketingPage.route, page.url()).toString();
            await expect(page.locator('link[rel="canonical"]')).toHaveAttribute(
                "href",
                expectedCanonical,
            );
            await expect(
                page.locator('meta[name="description"]'),
            ).toHaveAttribute("content", /.{40,}/);
            await expect(page.locator('meta[name="robots"]')).toHaveAttribute(
                "content",
                /index, follow/,
            );
            await expect(
                page.locator('meta[property="og:title"]'),
            ).toHaveAttribute("content", marketingPage.title);
            await expect(
                page.locator('meta[property="og:url"]'),
            ).toHaveAttribute("content", expectedCanonical);
            await expect(
                page.locator('meta[name="twitter:card"]'),
            ).toHaveAttribute("content", "summary_large_image");

            const structuredData = await page
                .locator('script[type="application/ld+json"]')
                .allTextContents();
            const parsed = structuredData.map((value) => JSON.parse(value));
            expect(
                parsed.some(
                    (value) => value["@type"] === marketingPage.structuredType,
                ),
            ).toBe(true);

            await expect(
                page
                    .locator(`footer a[href="${marketingPage.internalHref}"]`)
                    .first(),
            ).toBeVisible();
        });
    }

    test("publishes robots and all public pages in the sitemap when indexing is enabled", async ({
        request,
    }) => {
        const robotsResponse = await request.get("/robots.txt");
        expect(robotsResponse.status()).toBe(200);
        const robots = await robotsResponse.text();
        expect(robots).toContain("Allow: /");
        expect(robots).toContain("Disallow: /api/");
        expect(robots).toContain("Sitemap:");

        const sitemapResponse = await request.get("/sitemap.xml");
        expect(sitemapResponse.status()).toBe(200);
        const sitemap = await sitemapResponse.text();
        for (const { route } of marketingPages) {
            expect(sitemap).toContain(
                route === "/" ? "/</loc>" : `${route}</loc>`,
            );
        }
        for (const route of MARKETING_PAGES) {
            expect(sitemap).toContain(
                route === "/" ? "/</loc>" : `${route}</loc>`,
            );
        }
        expect(sitemap.match(/<url>/g)).toHaveLength(MARKETING_PAGES.length);
    });

    test("login stays public but explicitly noindex", async ({ page }) => {
        await page.goto("/login");

        await expect(page).toHaveTitle(/Login/i);
        await expect(
            page.getByRole("heading", {
                name: /Sign in to your Vinted monitors/i,
            }),
        ).toBeVisible();
        await expect(
            page.getByRole("button", { name: /Continue with/i }),
        ).toBeVisible();
        await expect(page.locator('meta[name="robots"]')).toHaveAttribute(
            "content",
            /noindex, nofollow/,
        );
    });
});

test("cycles through sample listings and opens product pages from the mobile menu", async ({
    page,
    isMobile,
}) => {
    await page.emulateMedia({ reducedMotion: "reduce" });
    await page.goto("/");
    const examples = page.getByRole("group", {
        name: "Example listing alerts",
    });
    await examples.getByRole("button", { name: "Next example" }).click();
    await expect(
        examples.getByRole("button", { name: "Preview Canvas work jacket" }),
    ).toHaveAttribute("aria-pressed", "true");
    await examples.getByRole("button", { name: "Next example" }).click();
    await expect(
        examples.getByRole("button", { name: "Preview Grey low tops" }),
    ).toHaveAttribute("aria-pressed", "true");
    if (isMobile) {
        const menu = page.getByRole("button", { name: "Browse Vintrack" });
        await menu.click();
        await page.getByRole("menuitem", { name: "Price tracker" }).click();
        await expect(page).toHaveURL(/\/vinted-price-tracker$/);
        await expect(page.getByRole("menu")).toBeHidden();
    }
});

test("previews the dashboard locally and keeps both sets of home actions styled", async ({
    page,
}) => {
    await page.goto("/");
    const demo = page.getByRole("group", { name: "Dashboard preview" });
    await demo.getByRole("button", { name: "Pause Vintage sneakers" }).click();
    await expect(
        demo.getByRole("button", { name: "Start Vintage sneakers" }),
    ).toBeVisible();
    await demo.getByRole("button", { name: "Live Feed" }).click();
    const sneakers = demo.getByRole("button", { name: /Grey low tops/ });
    await expect(sneakers).toHaveAttribute("aria-pressed", "true");
    const shell = demo.getByRole("button", { name: /Technical shell/ });
    await shell.click();
    await expect(shell).toHaveAttribute("aria-pressed", "true");
    await expect(
        demo.getByText("Hiking shells", { exact: true }),
    ).toBeVisible();
    await demo.getByRole("button", { name: "Dashboard" }).click();
    await expect(
        demo.getByRole("button", { name: "Start Vintage sneakers" }),
    ).toBeVisible();
    for (const name of ["Start monitoring", "Self-host Vintrack"]) {
        const links = page.getByRole("link", { name, exact: true });
        await expect(links).toHaveCount(2);
        for (const link of await links.all()) {
            await expect(link).toHaveAttribute("data-slot", "button");
            await expect(link).toHaveCSS("height", "40px");
        }
    }
});
