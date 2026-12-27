import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import { webcrypto } from "node:crypto";
import test from "node:test";
import vm from "node:vm";

// Runs the background script's relist flow for the Relist button on Vinted
// pages against a synthetic Vintrack API and a synthetic Vinted tab.

const backgroundSource = await readFile(
  new URL("../background.js", import.meta.url),
  "utf8",
);
const appOrigin = "https://vintrack.jakobaio.dev";
const domain = "www.vinted.de";
const sender = { url: `https://${domain}/member/42`, tab: { id: 5, url: `https://${domain}/member/42` } };
const job = (stage, extra = {}) => ({
  id: 7,
  source_item_id: 9001,
  stage,
  title: "Synthetic jacket",
  attempts: 1,
  running: false,
  ...extra,
});
const step = (name, extra = {}) => ({
  step: name,
  job: job(name === "delete" ? "snapshotted" : "deleted"),
  domain,
  account_id: 42,
  source_item_id: 9001,
  ...extra,
});
const plain = (value) => JSON.parse(JSON.stringify(value));

// api(method, path, body) returns [status, body]; tab(payload) answers a step.
function background({ api, tab, linked = true }) {
  const storage = linked
    ? { browserLinkToken: "a".repeat(32), vintrackAppOrigin: appOrigin }
    : {};
  const calls = [];
  const tabMessages = [];
  const event = { addListener() {}, removeListener() {} };
  const chrome = {
    storage: {
      local: {
        async get(keys) {
          return Object.fromEntries(
            (Array.isArray(keys) ? keys : [keys])
              .filter((key) => key in storage)
              .map((key) => [key, storage[key]]),
          );
        },
        async set(values) { Object.assign(storage, values); },
        async remove(keys) { for (const key of [keys].flat()) delete storage[key]; },
      },
    },
    runtime: {
      getManifest: () => ({ version: "synthetic", content_scripts: [{ matches: [`${appOrigin}/*`] }] }),
      onStartup: event,
      onInstalled: event,
      onMessage: event,
    },
    cookies: { onChanged: event },
    alarms: { onAlarm: event },
    tabs: {
      onActivated: event,
      onUpdated: event,
      async query() { return []; },
      async sendMessage(id, message) {
        tabMessages.push({ id, type: message.type, payload: message.payload });
        if (message.type === "VINTRACK_RUN_RELIST_STEP") return tab(message.payload);
        return undefined;
      },
    },
  };
  const context = vm.createContext({
    chrome,
    URL,
    AbortController,
    crypto: webcrypto,
    console,
    // The pause between the delete and the upload is not under test.
    setTimeout: (fn, ms) => setTimeout(fn, ms === 3000 ? 0 : ms),
    clearTimeout,
    fetch: async (url, init) => {
      const path = url.replace(appOrigin, "");
      const body = init.body ? JSON.parse(init.body) : undefined;
      calls.push([init.method, path, body].filter((part) => part !== undefined));
      assert.equal(init.headers.Authorization, `Bearer ${"a".repeat(32)}`);
      const [status, data] = api(init.method, path, body);
      return new Response(JSON.stringify(data), {
        status,
        headers: { "content-type": "application/json" },
      });
    },
  });
  vm.runInContext(backgroundSource, context);
  context.ensureVintedBuyTab = async () => ({ tabId: 99, created: false });
  return {
    calls,
    tabMessages,
    steps: () => tabMessages.filter((message) => message.type === "VINTRACK_RUN_RELIST_STEP"),
    phases: () =>
      tabMessages
        .filter((message) => message.type === "VINTRACK_INLINE_RELIST_PROGRESS")
        .map((message) => message.payload.phase),
    relist: (payload, from = sender) => context.handleInlineRelist(payload, from),
    jobs: () => context.inlineRelistJobs(),
    discard: (payload) => context.discardInlineRelist(payload),
    index: (data) => context.sanitizeInlineIndex(data),
  };
}

test("a confirmed relist saves, deletes and uploads in the tab that asked", async () => {
  const photos = [{ content_type: "image/jpeg", data: "c3ludGhldGlj" }];
  const claims = [
    step("delete"),
    step("create", { item: { title: "Synthetic jacket" }, photos }),
  ];
  const h = background({
    api: (method, path, body) => {
      if (path === "/api/extension/relist") return [200, { job: job("snapshotted") }];
      if (path.endsWith("/claim")) return [200, claims.shift()];
      return [200, { job: body.step === "delete" ? job("deleted") : job("completed", { new_item_id: 9002 }) }];
    },
    tab: (payload) => (payload.step === "delete" ? { ok: true } : { ok: true, newItemId: 9002 }),
  });

  const result = plain(await h.relist({ itemId: 9001, price: "8.50" }));
  assert.equal(result.ok, true);
  assert.equal(result.job.stage, "completed");
  assert.equal(result.job.newItemId, 9002);
  assert.deepEqual(plain(h.calls), [
    ["POST", "/api/extension/relist", { item_id: 9001, price: "8.50" }],
    ["POST", "/api/extension/relist/7/claim"],
    ["POST", "/api/extension/relist/7/report", { step: "delete", ok: true }],
    ["POST", "/api/extension/relist/7/claim"],
    ["POST", "/api/extension/relist/7/report", { step: "create", ok: true, new_item_id: 9002 }],
  ]);
  assert.deepEqual(h.phases(), ["saving", "deleting", "uploading"]);
  // Both steps ran in the member's own tab, with the photos of the snapshot.
  assert.deepEqual(h.steps().map((message) => [message.id, message.payload.step]), [
    [5, "delete"],
    [5, "create"],
  ]);
  assert.deepEqual(plain(h.steps()[1].payload.photos), photos);
});

test("a refused delete is reported and nothing is uploaded", async () => {
  const h = background({
    api: (method, path, body) => {
      if (path === "/api/extension/relist") return [200, { job: job("snapshotted") }];
      if (path.endsWith("/claim")) return [200, step("delete")];
      return [200, { job: job("snapshotted", { error_code: body.error_code }) }];
    },
    tab: () => ({ ok: false, code: "challenge" }),
  });
  const result = plain(await h.relist({ itemId: 9001 }));
  assert.equal(result.job.stage, "snapshotted");
  assert.equal(result.job.errorCode, "challenge");
  assert.deepEqual(plain(h.calls.at(-1)), [
    "POST",
    "/api/extension/relist/7/report",
    { step: "delete", ok: false, error_code: "challenge" },
  ]);
  assert.equal(h.calls.filter(([, path]) => path.endsWith("/claim")).length, 1);
  assert.equal(h.steps().length, 1);
});

test("an upload without an answer is reported as uncertain and can be retried", async () => {
  const photos = [{ content_type: "image/jpeg", data: "c3ludGhldGlj" }];
  const h = background({
    api: (method, path, body) => {
      if (path.endsWith("/claim")) return [200, step("create", { item: { title: "x" }, photos })];
      return [200, { job: job("deleted", { error_code: body.error_code }) }];
    },
    tab: () => undefined,
  });
  // Retrying a saved relist never saves the listing again.
  const result = plain(await h.relist({ jobId: 7 }));
  assert.equal(result.job.stage, "deleted");
  assert.deepEqual(plain(h.calls), [
    ["POST", "/api/extension/relist/7/claim"],
    ["POST", "/api/extension/relist/7/report", { step: "create", ok: false, error_code: "uncertain" }],
  ]);
});

test("a relist Vintrack refuses touches no Vinted tab", async () => {
  const refused = background({
    api: () => [403, { code: "FEATURE_UNAVAILABLE", error: "Relist Listings is not available for your account." }],
    tab: () => assert.fail("no step may run"),
  });
  assert.deepEqual(plain(await refused.relist({ itemId: 9001 })), {
    ok: false,
    status: 403,
    code: "FEATURE_UNAVAILABLE",
    error: "Relist Listings is not available for your account.",
  });
  assert.equal(refused.steps().length, 0);

  const unlinked = background({ api: () => assert.fail("no request without a link"), tab: () => ({}), linked: false });
  assert.equal((await unlinked.relist({ itemId: 9001 })).status, 401);

  const invalid = background({ api: () => assert.fail("invalid input is not sent"), tab: () => ({}) });
  for (const payload of [null, {}, { itemId: -1 }, { itemId: 1.5 }, { itemId: 9001, price: "9,99" }, { itemId: 9001, price: 9 }, { itemId: 9001, price: "0" }]) {
    assert.equal((await invalid.relist(payload)).ok, false, JSON.stringify(payload));
  }
});

test("a relist for another Vinted region runs in a tab of that region", async () => {
  const h = background({
    api: (method, path) => {
      if (path.endsWith("/claim")) return [200, step("delete")];
      return [200, { job: job("snapshotted", { error_code: "network" }) }];
    },
    tab: () => ({ ok: false, code: "network" }),
  });
  await h.relist({ jobId: 7 }, { url: "https://www.vinted.at/", tab: { id: 5, url: "https://www.vinted.at/" } });
  assert.deepEqual(h.steps().map((message) => message.id), [99]);
});

test("unfinished relists are listed, cached and can be discarded", async () => {
  const h = background({
    api: (method) =>
      method === "DELETE"
        ? [200, { ok: true }]
        : [200, { jobs: [job("completed"), job("deleted", { id: 8, error_code: "uncertain", title: "<b>x</b>" }), { id: "bad" }] }],
    tab: () => ({}),
  });
  const listed = plain(await h.jobs());
  assert.deepEqual(listed, {
    ok: true,
    jobs: [{ id: 8, sourceItemId: 9001, newItemId: 0, stage: "deleted", errorCode: "uncertain", title: "<b>x</b>", running: false }],
  });
  await h.jobs();
  assert.equal(h.calls.length, 1);
  assert.deepEqual(plain(await h.discard({ jobId: 8 })), { ok: true });
  assert.equal((await h.discard({ jobId: "x" })).ok, false);
  // A change drops the cached list.
  await h.jobs();
  assert.deepEqual(plain(h.calls.map(([method, path]) => `${method} ${path}`)), [
    "GET /api/extension/relist",
    "DELETE /api/extension/relist/8",
    "GET /api/extension/relist",
  ]);
});

test("the inline index only passes a well-formed relist account", async () => {
  const h = background({ api: () => [200, {}], tab: () => ({}) });
  assert.deepEqual(plain(h.index({ relist: { accountId: "42", domain: "WWW.VINTED.DE" } }).relist), {
    accountId: "42",
    domain: "www.vinted.de",
  });
  for (const relist of [null, {}, { accountId: "42", domain: "vinted.example" }, { accountId: "4x", domain: domain }, { accountId: "0", domain }]) {
    assert.equal(h.index({ relist }).relist, null, JSON.stringify(relist));
  }
});
