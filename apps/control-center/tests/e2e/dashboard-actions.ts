import type { Page } from "@playwright/test";

function isPhone(page: Page) {
    return (page.viewportSize()?.width ?? 1280) < 640;
}

/** Below `sm` the dashboard actions live in one menu. */
async function openActionsMenu(page: Page) {
    await page
        .getByRole("button", { name: "Monitor actions", exact: true })
        .click();
}

export async function openDashboardSettings(page: Page) {
    if (isPhone(page)) {
        await openActionsMenu(page);
        await page
            .getByRole("menuitem", { name: "Dashboard settings" })
            .click();
        return;
    }
    await page.getByRole("button", { name: "Dashboard settings" }).click();
}

/** Checkboxes are always visible from `sm` up; phones opt in via the menu. */
export async function startSelectingMonitors(page: Page) {
    if (!isPhone(page)) return;
    await openActionsMenu(page);
    await page.getByRole("menuitem", { name: "Select monitors" }).click();
}
