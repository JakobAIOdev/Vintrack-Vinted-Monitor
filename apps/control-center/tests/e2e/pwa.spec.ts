import { expect, test } from "@playwright/test";

test("the dashboard is installable as an app", async ({ page, request }) => {
    const manifestResponse = await request.get("/manifest.webmanifest");
    expect(manifestResponse.ok()).toBe(true);
    const manifest = await manifestResponse.json();
    expect(manifest).toMatchObject({
        name: "Vintrack",
        start_url: "/dashboard",
        display: "standalone",
    });

    for (const icon of manifest.icons as { src: string; sizes: string }[]) {
        const response = await request.get(icon.src);
        expect(response.ok(), icon.src).toBe(true);
        expect(response.headers()["content-type"]).toBe("image/png");
    }
    expect(
        manifest.icons.some(
            (icon: { purpose?: string }) => icon.purpose === "maskable",
        ),
    ).toBe(true);

    const worker = await request.get("/sw.js");
    expect(worker.ok()).toBe(true);
    expect(worker.headers()["cache-control"]).toContain("no-cache");

    await page.goto("/login");
    await expect(page.locator('link[rel="manifest"]')).toHaveAttribute(
        "href",
        "/manifest.webmanifest",
    );
    await expect(page.locator('link[rel="apple-touch-icon"]')).toHaveCount(1);
    const scope = await page.evaluate(async () => {
        const registration = await navigator.serviceWorker.ready;
        return registration.scope;
    });
    expect(new URL(scope).pathname).toBe("/");
});
