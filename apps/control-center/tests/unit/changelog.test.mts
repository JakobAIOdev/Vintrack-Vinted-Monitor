import test from "node:test";
import assert from "node:assert/strict";
import {
    CHANGELOG,
    bugReportTemplate,
    hasUnseenChangelog,
    latestChangelogId,
    visibleChangelog,
    type ChangelogRelease,
} from "../../src/lib/changelog.ts";
import {
    FEATURE_KEYS,
    type FeatureAccessResult,
    type FeatureKey,
} from "../../src/lib/features.ts";

function features(denied: FeatureKey[] = []) {
    return Object.fromEntries(
        FEATURE_KEYS.map((feature) => [
            feature,
            denied.includes(feature)
                ? { allowed: false, feature, reason: "disabled" }
                : { allowed: true, feature },
        ]),
    ) as Record<FeatureKey, FeatureAccessResult>;
}

const releases: ChangelogRelease[] = [
    {
        id: "b",
        versions: "v2",
        date: "2026-12-02",
        title: "Gated only",
        items: [
            {
                kind: "new",
                title: "Relist",
                description: "x",
                feature: "relist_listings",
            },
        ],
    },
    {
        id: "a",
        versions: "v1",
        date: "2026-12-01",
        title: "Mixed",
        items: [
            { kind: "fixed", title: "Everyone", description: "x" },
            { kind: "new", title: "Chats", description: "x", feature: "chats" },
        ],
    },
];

test("hides items for features the member cannot use", () => {
    const visible = visibleChangelog(
        releases,
        features(["relist_listings", "chats"]),
    );
    assert.deepEqual(
        visible.map((release) => [
            release.id,
            release.items.map((item) => item.title),
        ]),
        [["a", ["Everyone"]]],
    );
    assert.equal(visibleChangelog(releases, features()).length, 2);
});

test("marks the changelog unseen until the newest id is stored", () => {
    assert.equal(latestChangelogId(releases), "b");
    assert.equal(latestChangelogId([]), null);
    assert.equal(hasUnseenChangelog(null, "b"), true);
    assert.equal(hasUnseenChangelog("a", "b"), true);
    assert.equal(hasUnseenChangelog("b", "b"), false);
    assert.equal(hasUnseenChangelog(null, null), false);
});

test("changelog entries are newest first with unique ids", () => {
    const ids = CHANGELOG.map((release) => release.id);
    assert.equal(new Set(ids).size, ids.length);
    const dates = CHANGELOG.map((release) => release.date);
    assert.deepEqual([...dates].sort().reverse(), dates);
    for (const release of CHANGELOG) {
        assert.ok(release.items.length > 0, release.id);
        assert.match(release.date, /^\d{4}-\d{2}-\d{2}$/);
    }
});

test("bug report template carries the app version", () => {
    assert.match(bugReportTemplate("2.11.0"), /Vintrack version: 2\.11\.0/);
    assert.match(bugReportTemplate(undefined), /Vintrack version: unknown/);
});
