import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import { webcrypto } from "node:crypto";
import test from "node:test";
import vm from "node:vm";

const bridgeSource = await readFile(new URL("../page-bridge.js", import.meta.url), "utf8");
const domain = "www.vinted.de";
const photo = { content_type: "image/jpeg", data: Buffer.from("synthetic-jpeg").toString("base64") };
const deleteStep = { step: "delete", domain, accountId: 42, sourceItemId: 9001 };
const createStep = {
  step: "create",
  domain,
  accountId: 42,
  sourceItemId: 9001,
  item: { title: "Synthetic jacket", catalog_id: 1908, assigned_photos: [{ id: 1 }] },
  photos: [photo, photo],
};

// answer(url, init) returns [status, body] for each request after the account
// lookup, which always answers account 42 unless accountId says otherwise.
function bridge(answer, accountId = 42) {
  const requests = [];
  const document = {
    readyState: "complete",
    cookie: "",
    scripts: [],
    querySelector: () => ({ content: "synthetic-csrf" }),
    documentElement: { innerHTML: "" },
    addEventListener() {},
    removeEventListener() {},
  };
  const window = {
    location: { origin: `https://${domain}`, hostname: domain, href: `https://${domain}/` },
    localStorage: { length: 0 },
    sessionStorage: { length: 0 },
    addEventListener() {},
    postMessage() {},
    setTimeout: (fn) => setTimeout(fn, 0),
    clearTimeout,
  };
  const context = vm.createContext({
    window,
    document,
    navigator: { language: "de-DE" },
    Headers,
    URL,
    FormData,
    Blob,
    atob,
    crypto: webcrypto,
    setTimeout,
    clearTimeout,
    Date,
    fetch: async (url, init) => {
      if (url.endsWith("/api/v2/users/current")) {
        return new Response(JSON.stringify({ user: { id: accountId } }), { status: 200 });
      }
      requests.push({ url, init });
      const [status, body] = answer(url, init);
      if (status === 0) throw new TypeError("synthetic network failure");
      return new Response(typeof body === "string" ? body : JSON.stringify(body), { status });
    },
  });
  vm.runInContext(
    bridgeSource.replace(
      '  window.addEventListener("message",',
      '  window.testRelist = runRelistStep;\n  window.addEventListener("message",',
    ),
    context,
  );
  return { requests, run: (payload) => window.testRelist(payload) };
}

test("delete sends one request for the listing and treats a listing already gone as deleted", async () => {
  const h = bridge(() => [200, {}]);
  assert.deepEqual({ ...(await h.run(deleteStep)) }, { ok: true });
  assert.deepEqual(h.requests.map(({ url, init }) => `${init.method} ${url}`), [
    `POST https://${domain}/api/v2/items/9001/delete`,
  ]);

  const gone = bridge(() => [404, { code: 104, message_code: "not_found" }]);
  assert.equal((await gone.run(deleteStep)).ok, true);
  const html404 = bridge(() => [404, "<html>missing</html>"]);
  assert.equal((await html404.run(deleteStep)).ok, false);
});

test("nothing is sent for another account or another region", async () => {
  const other = bridge(() => [200, {}], 7);
  assert.equal((await other.run(deleteStep)).code, "account_changed");
  assert.equal(other.requests.length, 0);
  const region = bridge(() => [200, {}]);
  assert.equal((await region.run({ ...deleteStep, domain: "www.vinted.fr" })).code, "account_changed");
  assert.equal(region.requests.length, 0);
});

test("failures keep their classes apart and are never repeated", async () => {
  for (const [status, body, code] of [
    [403, '{"url":"https://geo.captcha-delivery.com/captcha/?initialCid=synthetic"}', "challenge"],
    [401, { code: 100, message_code: "invalid_authentication_token" }, "session"],
    [400, { code: 21, message_code: "user_login_required" }, "session"],
    [429, {}, "rate_limited"],
    [422, { code: 99, message_code: "validation_error" }, "rejected"],
    [503, "unavailable", "upstream"],
    [0, "", "network"],
  ]) {
    const h = bridge(() => [status, body]);
    const result = await h.run(deleteStep);
    assert.equal(result.ok, false);
    assert.equal(result.code, code, `HTTP ${status}`);
    assert.equal(h.requests.length, 1, `HTTP ${status} was repeated`);
  }
});

test("create uploads every photo, then creates the listing with the uploaded photos", async () => {
  let photoID = 500;
  const h = bridge((url) => url.endsWith("/api/v2/photos") ? [200, { id: ++photoID }] : [200, { item: { id: 777 } }]);
  const result = await h.run(createStep);
  assert.deepEqual({ ...result }, { ok: true, newItemId: 777 });
  assert.deepEqual(h.requests.map(({ url, init }) => `${init.method} ${url.replace(`https://${domain}`, "")}`), [
    "POST /api/v2/photos",
    "POST /api/v2/photos",
    "POST /api/v2/item_upload/items",
  ]);
  const upload = h.requests[0].init;
  assert.equal(upload.body.get("photo[type]"), "item");
  assert.equal(await upload.body.get("photo[file]").text(), "synthetic-jpeg");
  assert.equal(upload.body.get("photo[file]").type, "image/jpeg");
  assert.equal(upload.headers.get("X-Csrf-Token"), "synthetic-csrf");
  assert.equal(upload.redirect, "error");

  const create = h.requests[2].init;
  const sent = JSON.parse(create.body);
  assert.deepEqual(sent.item.assigned_photos, [{ id: 501, orientation: 0 }, { id: 502, orientation: 0 }]);
  assert.equal(sent.item.title, "Synthetic jacket");
  assert.equal(sent.push_up, false);
  assert.match(sent.upload_session_id, /^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/);
  assert.equal(create.headers.get("X-Upload-Form"), "true");
  assert.equal(create.headers.get("X-Csrf-Token"), "synthetic-csrf");
});

test("a failed photo upload stops before the listing is created", async () => {
  const h = bridge((url) => url.endsWith("/api/v2/photos")
    ? [403, '{"url":"https://geo.captcha-delivery.com/captcha/?initialCid=synthetic"}']
    : [200, { item: { id: 777 } }]);
  assert.equal((await h.run(createStep)).code, "challenge");
  assert.equal(h.requests.length, 1);
});

test("a create without a readable answer is uncertain, not failed", async () => {
  const photos = (url) => url.endsWith("/api/v2/photos") ? [200, { id: 501 }] : null;
  for (const answer of [
    (url) => photos(url) || [200, "<html>ok</html>"],
    (url) => photos(url) || [200, { item: {} }],
    (url) => photos(url) || [0, ""],
  ]) {
    assert.equal((await bridge(answer).run(createStep)).code, "uncertain");
  }
  const refused = bridge((url) => photos(url) || [422, { code: 99, message_code: "validation_error" }]);
  assert.equal((await refused.run(createStep)).code, "rejected");
});

test("invalid photos and payloads send nothing", async () => {
  for (const payload of [
    { ...createStep, photos: [] },
    { ...createStep, photos: Array(21).fill(photo) },
    { ...createStep, item: null },
    { ...createStep, step: "publish" },
  ]) {
    const h = bridge(() => [200, { id: 1 }]);
    assert.equal((await h.run(payload)).ok, false);
    assert.equal(h.requests.length, 0);
  }
  const gif = bridge(() => [200, { id: 1 }]);
  assert.equal((await gif.run({ ...createStep, photos: [{ content_type: "image/gif", data: "R0lG" }] })).code, "rejected");
  assert.equal(gif.requests.length, 0);
});
