import { spawnSync } from "node:child_process";

const testFiles = [
    "dashboard.spec.ts",
    "discord-webhooks.spec.ts",
    "first-alert-star.spec.ts",
    "guides.spec.ts",
    "changelog.spec.ts",
    "proxy-validation.spec.ts",
    "account-updates.spec.ts",
    "account-automations.spec.ts",
    "extension-companion.spec.ts",
    "extension-inline.spec.ts",
    "control-center-ux.spec.ts",
    "feed.spec.ts",
    "finance.spec.ts",
    "admin.spec.ts",
    "member-bans.spec.ts",
    "announcement.spec.ts",
    "maintenance.spec.ts",
    "inactive-member-policy.spec.ts",
    "github-rewards.spec.ts",
].map((file) => `tests/e2e/${file}`);

const env = {
    ...process.env,
    NODE_NO_WARNINGS: "1",
    E2E_TEST_MODE: "true",
    E2E_SEED_DB: "true",
    PLAYWRIGHT_PORT: process.env.PLAYWRIGHT_PORT ?? "3101",
};
delete env.FORCE_COLOR;

// Both projects mutate the same monitor fixtures. Reseed before each browser.
// CI runs each project in its own job (and database) via DASHBOARD_E2E_PROJECTS.
const projects = (process.env.DASHBOARD_E2E_PROJECTS || "chromium,mobile-chrome")
    .split(",")
    .map((project) => project.trim())
    .filter(Boolean);

for (const project of projects) {
    const result = spawnSync(
        process.execPath,
        [
            "node_modules/@playwright/test/cli.js",
            "test",
            ...testFiles,
            `--project=${project}`,
            "--workers=1",
            ...process.argv.slice(2),
        ],
        { stdio: "inherit", env },
    );
    if (result.error) throw result.error;
    if (result.status !== 0) process.exit(result.status ?? 1);
}
