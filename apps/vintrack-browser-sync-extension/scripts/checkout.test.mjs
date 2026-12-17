import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import { webcrypto } from "node:crypto";
import test from "node:test";
import vm from "node:vm";

const bridgeSource = await readFile(
  new URL("../page-bridge.js", import.meta.url),
  "utf8",
);
const backgroundSource = await readFile(
  new URL("../background.js", import.meta.url),
  "utf8",
);
const contentSource = await readFile(new URL("../content-script.js", import.meta.url), "utf8");
const currencyUnits = JSON.parse(await readFile(new URL("../../../data/checkout-currencies.json", import.meta.url), "utf8")).minorUnits;
const domain = "www.vinted.de";
const target = { itemId: 123, sellerId: 456, expectedAccountId: 42, domain };
const checkoutUrl = `https://${domain}/checkout?purchase_id=synthetic&order_id=77&order_type=transaction`;

test("content bridge remembers readiness when Vinted replaces root attributes", () => {
  let receive;
  let injected;
  const root = { dataset: {} };
  const window = { location: { origin: `https://${domain}`, hostname: domain }, addEventListener() {} };
  const document = { documentElement: root, head: { appendChild(script) { injected = script; } }, createElement() { return { dataset: {}, remove() {} }; } };
  const context = vm.createContext({ window, document, MutationObserver: class { observe() {} }, chrome: { runtime: { getURL: path => `chrome-extension://synthetic/${path}`, sendMessage: () => new Promise(() => {}), onMessage: { addListener(listener) { receive = listener; } } } } });
  vm.runInContext(contentSource, context);
  let response;
  receive({ type: "VINTRACK_TAB_PING" }, {}, value => { response = value; });
  assert.equal(response.pageBridgeReady, false);
  injected.onload();
  root.dataset = {};
  receive({ type: "VINTRACK_TAB_PING" }, {}, value => { response = value; });
  assert.equal(response.pageBridgeReady, true);
});

test("content bridge preserves checkout request IDs on synchronous, asynchronous and empty runtime failures", async () => {
  for (const failure of [() => { throw new Error("synthetic private context"); }, () => Promise.reject(new Error("synthetic private context")), () => undefined, () => ({ ok: false, error: "Unauthorized extension sender" })]) {
    const listeners = {};
    const posts = [];
    const window = { location: { origin: "http://localhost:3000", hostname: "localhost" }, addEventListener(type, listener) { listeners[type] = listener; }, postMessage(message) { posts.push(message); } };
    const context = vm.createContext({ window, document: { documentElement: { dataset: { vintrackThemeBridge: "ready" } } }, chrome: { runtime: { sendMessage(message) { return message.type === "VINTRACK_EXTENSION_BUY" ? failure() : { installed: true }; }, onMessage: { addListener() {} } } }, crypto: webcrypto });
    vm.runInContext(contentSource, context);
    listeners.message({ source: window, data: { type: "VINTRACK_EXTENSION_BUY", payload: { requestId: "synthetic-request" } } });
    await new Promise(resolve => setImmediate(resolve));
    const result = posts.find(message => message.type === "VINTRACK_EXTENSION_BUY_RESULT").payload;
    assert.equal(result.requestId, "synthetic-request");
    assert.equal(result.ok, false);
    assert.ok(!result.error?.includes("synthetic private"));
  }
});

test("capability probes echo their own request ID without replacing runtime capabilities", async () => {
  let receive;
  const posts = [];
  const window = { location: { origin: "http://localhost:3000", hostname: "localhost" }, addEventListener(type, listener) { if (type === "message") receive = listener; }, postMessage(message) { posts.push(message); } };
  const context = vm.createContext({ window, document: { documentElement: { dataset: { vintrackThemeBridge: "ready" } } }, chrome: { runtime: { sendMessage() { return { configured: true, checkoutPrepareVersion: 8, checkoutCapabilities: { prepare: true, automaticPayment: false } }; }, onMessage: { addListener() {} } } } });
  vm.runInContext(contentSource, context);
  receive({ source: window, data: { type: "VINTRACK_EXTENSION_PING", requestId: "synthetic-probe" } });
  await new Promise(resolve => setImmediate(resolve));
  const response = posts.find(message => message.payload?.requestId === "synthetic-probe");
  assert.equal(response.type, "VINTRACK_EXTENSION_READY");
  assert.equal(response.payload.configured, true);
  assert.equal(response.payload.checkoutCapabilities.automaticPayment, false);
});

test("content bridge forwards the checkout-context revoke only from the Vintrack app page", async () => {
  const revokeType = "VINTRACK_EXTENSION_REVOKE_CHECKOUT_CONTEXT";
  for (const [origin, hostname, forwarded] of [["http://localhost:3000", "localhost", true], [`https://${domain}`, domain, false], ["https://evil.test", "evil.test", false]]) {
    const listeners = {};
    const posts = [];
    const sent = [];
    const window = { location: { origin, hostname }, addEventListener(type, listener) { listeners[type] = listener; }, postMessage(message) { posts.push(message); } };
    const document = { documentElement: { dataset: { vintrackThemeBridge: "ready" } }, head: { appendChild() {} }, createElement() { return { dataset: {}, remove() {} }; } };
    const context = vm.createContext({ window, document, MutationObserver: class { observe() {} }, chrome: { runtime: {
      getURL: path => `chrome-extension://synthetic/${path}`,
      sendMessage(message) { sent.push(message); return message.type === revokeType ? { ok: true, checkoutContextBackgroundSync: false } : new Promise(() => {}); },
      onMessage: { addListener() {} },
    } } });
    vm.runInContext(contentSource, context);
    listeners.message({ source: {}, data: { type: revokeType } });
    listeners.message({ source: window, data: { type: revokeType, payload: { unexpected: "synthetic" } } });
    await new Promise(resolve => setImmediate(resolve));
    const revokes = sent.filter(message => message.type === revokeType);
    const results = posts.filter(message => message.type === `${revokeType}_RESULT`);
    assert.equal(revokes.length, forwarded ? 1 : 0, origin);
    assert.equal(results.length, forwarded ? 1 : 0, origin);
    if (forwarded) {
      assert.deepEqual(Object.keys(revokes[0]), ["type"]);
      assert.equal(results[0].payload.ok, true);
      assert.equal(results[0].payload.checkoutContextBackgroundSync, false);
    }
  }
});

test("content navigation correlates the native response and sends no checkout or payment request", async () => {
  let receive;
  const listeners = new Set();
  const posts = [];
  const window = {
    location: { origin: `https://${domain}`, hostname: domain },
    setTimeout, clearTimeout,
    addEventListener(type, listener) { if (type === "message") listeners.add(listener); },
    removeEventListener(type, listener) { if (type === "message") listeners.delete(listener); },
    postMessage(message) {
      posts.push(message);
      if (message.type !== "VINTRACK_PAGE_CHECKOUT_NAVIGATE_REQUEST") return;
      queueMicrotask(() => {
        for (const requestId of ["unrelated", message.payload.requestId]) {
          for (const listener of [...listeners]) listener({ source: window, data: { type: "VINTRACK_PAGE_CHECKOUT_NAVIGATE_RESPONSE", payload: { requestId, ok: true, clientNavigation: true } } });
        }
      });
    },
  };
  const context = vm.createContext({ window, document: { documentElement: { dataset: { vintrackPageBridge: "ready" } } }, crypto: webcrypto, MutationObserver: class { observe() {} },
    chrome: { runtime: { sendMessage: () => new Promise(() => {}), onMessage: { addListener(listener) { receive = listener; } } } } });
  vm.runInContext(contentSource, context);
  const response = await new Promise(resolve => receive({ type: "VINTRACK_NAVIGATE_CHECKOUT", payload: { checkoutUrl } }, {}, resolve));
  assert.equal(response.clientNavigation, true);
  assert.equal(posts.length, 1);
  assert.equal(posts[0].payload.checkoutUrl, checkoutUrl);
});

function bridge(accountId = 42, checkoutResponses = [], buildResponse = {}, paymentResponse = {}, pageState = "complete", options = {}) {
  const domain = options.domain || "www.vinted.de";
  const requests = [];
  const documentListeners = {};
  const document = {
    readyState: pageState,
    cookie: "",
    scripts: [],
    querySelector: () => options.csrfToken ? {content:options.csrfToken} : null,
    documentElement: { innerHTML: "" },
    addEventListener(type, handler) { documentListeners[type] = handler; },
    removeEventListener(type) { delete documentListeners[type]; },
  };
  const window = {
    location: {
      origin: `https://${domain}`,
      hostname: domain,
      href: `https://${domain}/items/123`,
    },
    localStorage: { length: 0 },
    sessionStorage: { length: 0 },
    addEventListener(_type, receive) { options.onMessage?.(receive); },
    postMessage(message) { options.onPost?.(message); },
    setTimeout: (fn) => setTimeout(fn, 0),
    clearTimeout,
    next: options.router ? { appDir: true, router: options.router } : undefined,
  };
  const context = vm.createContext({
    window,
    document,
    navigator: { language: "de-DE" },
    Headers,
    URL,
    crypto: webcrypto,
    setTimeout,
    clearTimeout,
    Date: options.Date || Date,
    fetch: async (url, init) => {
      requests.push({ url, init });
      const data =
        init.method === "GET"
          ? { user: { id: accountId } }
          : url.endsWith("/payment")
            ? (typeof paymentResponse === "function" ? paymentResponse() : paymentResponse)
          : url.endsWith("/messaging/main/inquiries")
            ? (options.inquiryResponse ?? (options.legacyConversation || options.conversationResponse !== undefined ? null : { conversation_id: "synthetic-conversation", inquiry_id: "synthetic-inquiry", transaction_id: "77" }))
          : url.endsWith("/conversations")
            ? (options.conversationResponse ?? { conversation: { transaction: { id: 77 } } })
            : url.endsWith("/build")
              ? {
                  purchase: { id: "synthetic" },
                  checksum: "synthetic-checksum",
                  ...buildResponse,
                }
              : checkoutResponses.shift() || {};
      if (options.inquiryStatus && url.endsWith("/messaging/main/inquiries")) return new Response("{}", { status: options.inquiryStatus });
      // A region without the messaging route answers 404.
      if (data === null) return new Response("{}", { status: 404 });
      return new Response(JSON.stringify(data), { status: 200 });
    },
  });
  vm.runInContext(
    bridgeSource.replace(
      '  window.addEventListener("message",',
      '  window.testCheckout = runBrowserBuy; window.testNavigation = navigateCheckout;\n  window.addEventListener("message",',
    ),
    context,
  );
  return { requests, window, run: (payload) => window.testCheckout(payload), navigate: raw => window.testNavigation(raw), parsed() { document.readyState = "interactive"; documentListeners.DOMContentLoaded?.(); } };
}

test("normal checkout prefetch overlaps preparation without starting native navigation or payment", async () => {
  const calls = [];
  const router = { push: url => calls.push(["push", url]), prefetch: url => { calls.push(["prefetch", url]); return new Promise(() => {}); } };
  const h = bridge(42, [], {}, {}, "complete", { router });
  const result = await h.run(target);
  assert.equal(result.ok, true);
  assert.deepEqual(calls, [["prefetch", checkoutUrl]]);
  assert.deepEqual(h.requests.map(r => r.init.method), ["GET", "POST", "POST", "PUT"]);
  const auto = bridge(42, [autoQuote()], selectedCheckout(), {}, "complete", { router });
  await auto.run(autoTarget);
  assert.equal(calls.length, 1);
});

test("native routing only opens a same-origin prepared transaction checkout and preserves an already open review", async () => {
  const pushes = [];
  const h = bridge(42, [], {}, {}, "complete", { router: { push(url) { pushes.push(url); h.window.location.href = url; } } });
  assert.equal((await h.navigate(checkoutUrl)).clientNavigation, true);
  assert.deepEqual(pushes, [checkoutUrl]);
  assert.equal((await h.navigate(checkoutUrl)).ok, true);
  assert.equal(pushes.length, 1);
  for (const raw of [
    "https://evil.test/checkout?purchase_id=synthetic&order_id=77&order_type=transaction",
    "https://www.paypal.com/checkoutnow?token=synthetic",
    `${checkoutUrl}&after_payment_redirect=true`,
    `${checkoutUrl}#fragment`,
    `https://user:secret@${domain}/checkout?purchase_id=synthetic&order_id=77&order_type=transaction`,
    `https://${domain}/checkout?purchase_id=synthetic&order_id=77`,
  ]) assert.equal((await h.navigate(raw)).ok, false);
  assert.equal(pushes.length, 1);
  assert.equal(h.requests.length, 0);
});

test("missing, throwing or unresponsive native routers fail safely without checkout requests", async () => {
  assert.equal((await bridge().navigate(checkoutUrl)).ok, false);
  const throws = bridge(42, [], {}, {}, "complete", { router: { push() { throw new Error("synthetic private failure"); } } });
  assert.equal((await throws.navigate(checkoutUrl)).ok, false);
  let now = 0;
  const silent = bridge(42, [], {}, {}, "complete", { router: { push() {} }, Date: { now() { now += 1000; return now; } } });
  assert.equal((await silent.navigate(checkoutUrl)).ok, false);
  assert.equal(silent.requests.length, 0);
});

test("checkout starts after HTML parsing without waiting for the page load event", async () => {
  const h = bridge(42, [], {}, {}, "loading");
  const checkout = h.run(target);
  assert.equal(h.requests.length, 0);
  h.parsed();
  const result = await checkout;
  assert.equal(result.ok, true);
  assert.deepEqual(h.requests.map(({ init })=>init.method), ["GET", "POST", "POST", "PUT"]);
  assert.ok(Object.values(result.timings).every(value=>Number.isFinite(value) && value >= 0));
});

test("page checkout uses the linked account and stops before payment", async () => {
  const h = bridge();
  const result = await h.run(target);
  assert.equal(result.ok, true);
  assert.equal(result.checkoutUrl, checkoutUrl);
  assert.equal(result.incogniaRequestToken, undefined);
  assert.equal(result.checksum, undefined);
  assert.deepEqual(
    h.requests.map(({ init }) => init.method),
    ["GET", "POST", "POST", "PUT"],
  );
  assert.ok(h.requests.every(({ url }) => !url.includes("/payment")));
  const components = JSON.parse(h.requests[3].init.body).components;
  for (const field of [
    "payment_method",
    "shipping_address",
    "shipping_pickup_options",
    "shipping_pickup_details",
  ])
    assert.deepEqual(components[field], {});
});

test("conversation request uses numeric IDs and only an explicit transaction ID reaches checkout build", async () => {
  for (const conversationResponse of [{ conversation: { id: 999, transaction: { id: 77 } } }, { transaction: { id: "77" }, conversation: { id: 999 } }]) {
    const h = bridge(42, [], {}, {}, "complete", { conversationResponse });
    assert.equal((await h.run(target)).ok, true);
    // The messaging route answered 404 here, so the earlier endpoint is used.
    assert.ok(h.requests[1].url.endsWith("/messaging/main/inquiries"));
    assert.deepEqual(JSON.parse(h.requests[2].init.body), { initiator: "buy", item_id: 123, opposite_user_id: 456 });
    assert.deepEqual(JSON.parse(h.requests[3].init.body), { purchase_items: [{ id: 77, type: "transaction" }] });
  }
});

test("malformed conversation transaction IDs stop before build without guessing another ID", async () => {
  const responses = [
    { id: 77 }, { conversation: { id: 77 } }, { user: { id: 77 }, item: { id: 77 } },
    { conversation: { transaction: { id: -1 } }, transaction: { id: 77 } },
    ...[undefined, null, 0, -1, 1.5, Number.MAX_SAFE_INTEGER + 1, true, {}, [77], "1e2", "1.5", "077"].map(id => ({ conversation: { id: 77, transaction: { id } } })),
  ];
  for (const conversationResponse of responses) {
    const h = bridge(42, [], {}, {}, "complete", { conversationResponse });
    const result = await h.run(target);
    assert.equal(result.code, "missing_transaction_id", JSON.stringify(conversationResponse));
    assert.equal(h.requests.length, 3);
    assert.ok(h.requests.every(request => !request.url.includes("/checkout") && !request.url.includes("/payment")));
  }
});

function selectedCheckout(paypalAvailable = true, paymentSelected = false) {
  return { checkout: { components: {
    payment_method: {
      pay_in_methods: paypalAvailable ? [{ code: "MANGOPAY_PAYPAL" }] : [],
      selected_payment_method: paymentSelected ? { pay_in_method: { payment_method: "paypal" } } : null,
    },
    shipping_address: { address: { id: 55 } },
    shipping_pickup_options: { selected_pickup_option: 1 },
    shipping_pickup_details: { pickup_details: { selected_rate_uuid: "synthetic-rate" } },
    pay_button_v2: { payments_available: true },
  } } };
}

test("home delivery and available PayPal are selected without paying", async () => {
  const h = bridge(42, [selectedCheckout(), selectedCheckout(true, true)]);
  const result = await h.run({ ...target, preferences: { shipping: "home", payment: "paypal" } });
  assert.equal(result.status, "checkout_prepared");
  assert.equal(h.requests.length, 5);
  assert.deepEqual(JSON.parse(h.requests[3].init.body).components.shipping_pickup_options, { pickup_type: 1 });
  assert.deepEqual(JSON.parse(h.requests[4].init.body).components.payment_method, { card_id: null, payment_method: "paypal" });
  assert.ok(h.requests.every(({ url }) => !url.includes("/payment")));
});

test("PayPal offered by build is selected with delivery in one update", async () => {
  const h = bridge(42, [selectedCheckout(true, true)], selectedCheckout());
  const result = await h.run({ ...target, preferences: { shipping: "home", payment: "paypal" } });
  assert.equal(result.status, "checkout_prepared");
  assert.deepEqual(h.requests.map(({ init }) => init.method), ["GET", "POST", "POST", "PUT"]);
  const components = JSON.parse(h.requests[3].init.body).components;
  assert.deepEqual(components.payment_method, { card_id: null, payment_method: "paypal" });
  assert.deepEqual(components.shipping_pickup_options, { pickup_type: 1 });
});

test("already selected PayPal does not cause another checkout update", async () => {
  const h = bridge(42, [selectedCheckout(true, true)]);
  const result = await h.run({ ...target, preferences: { shipping: "home", payment: "paypal" } });
  assert.equal(result.status, "checkout_prepared");
  assert.equal(h.requests.length, 4);
});

test("a fresh complete build with matching home delivery and payment skips the redundant update", async () => {
  for (const payment of ["paypal", "card", "google_pay"]) {
    const data = payment === "card" ? cardAutoQuote() : autoQuote();
    if (payment === "google_pay") {
      const method = { payment_method: "google_pay", enabled: true };
      data.checkout.components.payment_method.pay_in_methods = [method];
      data.checkout.components.payment_method.selected_payment_method = { pay_in_method: method };
    }
    const h = bridge(42, [], data);
    const result = await h.run({ ...target, preferences: { shipping: "home", payment } });
    assert.equal(result.status, "checkout_prepared", payment);
    assert.deepEqual(h.requests.map(({ init }) => init.method), ["GET", "POST", "POST"]);
    assert.equal(result.timings.updateSkipped, 1);
    assert.equal(result.timings.updateMs, 0);
    assert.equal(result.checksum, undefined);
  }
});

test("incomplete, disabled or mismatched build selections keep the preference update", async () => {
  for (const change of [
    data => { data.checksum = ""; },
    data => { data.checkout.components.shipping_address.address = {}; },
    data => { data.checkout.components.shipping_address.address.id = 55.5; },
    data => { data.checkout.components.shipping_address.address.id = true; },
    data => { data.checkout.components.shipping_pickup_options.selected_pickup_option = 2; },
    data => { delete data.checkout.components.shipping_pickup_details.pickup_details.selected_rate_uuid; },
    data => { data.checkout.components.shipping_pickup_details.pickup_details.selected_rate_uuid = {}; },
    data => { data.checkout.components.pay_button_v2.payments_available = false; },
    data => { data.checkout.components.payment_method.selected_payment_method = null; },
    data => { data.checkout.components.payment_method.selected_payment_method.pay_in_method.payment_method = "google_pay"; },
    data => { data.checkout.components.payment_method.pay_in_methods = [{ payment_method: "paypal", enabled: false }]; },
    data => { data.checkout.components.payment_method.pay_in_methods = [{ payment_method: "paypal", read_only: true }]; },
  ]) {
    const data = autoQuote(); change(data);
    const h = bridge(42, [autoQuote()], data);
    const result = await h.run({ ...target, preferences: { shipping: "home", payment: "paypal" } });
    assert.equal(result.status, "checkout_prepared");
    assert.deepEqual(h.requests.map(({ init }) => init.method), ["GET", "POST", "POST", "PUT"]);
    assert.equal(result.timings.updateSkipped, 0);
  }
});

test("matching builds never replace the final quote update for automatic payment", async () => {
  for (const payload of [autoTarget, cardAutoTarget]) {
    const data = payload.preferences.payment === "card" ? cardAutoQuote() : autoQuote();
    const updated = structuredClone(data);
    updated.checksum = "synthetic-updated-quote";
    const h = bridge(42, [updated], data, { payment: { status: "pending" } });
    await h.run(payload);
    assert.deepEqual(h.requests.map(({ init }) => init.method), ["GET", "POST", "POST", "PUT", "POST"]);
    assert.equal(JSON.parse(h.requests.at(-1).init.body).checksum, "synthetic-updated-quote");
  }
});

test("wallet and unavailable PayPal never select a substitute payment method", async () => {
  for (const payment of ["wallet", "paypal"]) {
    const h = bridge(42, [selectedCheckout(false)]);
    const result = await h.run({ ...target, preferences: { shipping: "home", payment } });
    assert.equal(result.status, "checkout_review_required");
    assert.equal(h.requests.length, 4);
    assert.deepEqual(JSON.parse(h.requests[3].init.body).components.payment_method, {});
  }
});

test("invalid checkout preferences fail before any account request", async () => {
  const h = bridge();
  const result = await h.run({ ...target, preferences: { shipping: "home", payment: "arbitrary", token: "synthetic" } });
  assert.equal(result.code, "invalid_checkout_preferences");
  assert.equal(h.requests.length, 0);
});

test("regional provider preferences use the offered native method without paying", async () => {
  for (const provider of ["google_pay", "klarna", "tink", "bancontact", "ideal", "blik", "przelewy24", "card"]) {
    const offered = selectedCheckout(false);
    const native = provider === "card" ? "credit_card" : provider === "bancontact" ? "provider_bancontact" : provider;
    const method = { code: provider.toUpperCase(), payment_method: native };
    offered.checkout.components.payment_method.pay_in_methods = [method];
    if (provider === "card") offered.checkout.components.payment_method.cards = [{ id: 55 }];
    const selected = structuredClone(offered);
    selected.checkout.components.payment_method.selected_payment_method = { pay_in_method: method, ...(provider === "card" ? { card_id: 55 } : {}) };
    const h = bridge(42, [selected], offered);
    const result = await h.run({ ...target, preferences: { shipping: "home", payment: provider } });
    assert.equal(result.status, "checkout_prepared", provider);
    assert.equal(h.requests.length, 4);
    assert.deepEqual(JSON.parse(h.requests[3].init.body).components.payment_method, { card_id: provider === "card" ? 55 : null, payment_method: native });
    assert.ok(h.requests.every(({ url }) => !url.includes("/payment")));
  }
});

test("unavailable providers, disabled methods and ambiguous cards stay for review", async () => {
  for (const [provider, methods, cards] of [
    ["google_pay", [{ code: "MANGOPAY_PAYPAL" }], []],
    ["google_pay", [{ payment_method: "google_pay", read_only: true }], []],
    ["card", [{ payment_method: "card" }], []],
    ["card", [{ payment_method: "card" }], [{ id: 55 }, { id: 56 }]],
    ["klarna", [{ code: "KLARNA", payment_method: "klarna_now" }, { code: "KLARNA", payment_method: "klarna_later" }], []],
    ["ideal", [{ code: "IDEAL", payment_method: "https://evil.test" }], []],
  ]) {
    const response = selectedCheckout(false);
    response.checkout.components.payment_method.pay_in_methods = methods;
    response.checkout.components.payment_method.cards = cards;
    const h = bridge(42, [response], response);
    const result = await h.run({ ...target, preferences: { shipping: "home", payment: provider } });
    assert.equal(result.status, "checkout_review_required");
    assert.equal(h.requests.length, 4);
    assert.deepEqual(JSON.parse(h.requests[3].init.body).components.payment_method, {});
  }
});

test("page checkout rejects a different logged-in account before mutation", async () => {
  const h = bridge(99);
  const result = await h.run(target);
  assert.equal(result.code, "checkout_account_mismatch");
  assert.deepEqual(
    h.requests.map(({ init }) => init.method),
    ["GET"],
  );
});

const autoSetting = { warningVersion: 1, currency: "EUR", maxTotalMinor: 3000 };
const autoTarget = { ...target, preferences: { shipping: "home", payment: "paypal", autoCheckout: autoSetting } };
const syntheticPayPalUrl = "https://www.paypal.com/checkoutnow?token=synthetic";

function autoQuote() {
  const data = selectedCheckout(true, true);
  data.checksum = "synthetic-current-checksum";
  data.checkout.components.pay_button_v2.total = { price: { amount: "18.29", currency_code: "EUR" } };
  data.checkout.components.order_summary_v2 = { deductions: [] };
  return data;
}

test("opted-in PayPal starts once using the final quote and returns only a verified redirect", async () => {
  const h = bridge(42, [autoQuote()], selectedCheckout(), { action: { type: "redirect", parameters: { url: syntheticPayPalUrl } } });
  const result = await h.run(autoTarget);
  assert.equal(result.status, "paypal_redirect_ready");
  assert.equal(result.paymentUrl, syntheticPayPalUrl);
  assert.equal(h.requests.length, 5);
  const request = h.requests[4];
  assert.ok(request.url.endsWith("/checkout/payment"));
  assert.equal(request.init.redirect,"error");
  assert.equal(JSON.parse(request.init.body).checksum,"synthetic-current-checksum");
  assert.equal(result.checksum,undefined);
});

function savedPickupQuote() {
  const data = autoQuote();
  data.checkout.components.shipping_pickup_options.selected_pickup_option = 2;
  data.checkout.components.shipping_pickup_details.pickup_details = {
    selected_rate_uuid: "synthetic-rate",
    shipping_option: { rate_uuid: "synthetic-rate" },
    shipping_point: { uuid: "synthetic-point", code: "synthetic-code", rate_uuid: "synthetic-rate" },
  };
  return data;
}

test("saved pickup point is selected with its carrier rate and confirmed before payment", async () => {
  for (const revealAfterSwitch of [false, true]) {
    const responses = [savedPickupQuote(), ...(revealAfterSwitch ? [savedPickupQuote()] : [])];
    const h = bridge(42, responses, revealAfterSwitch ? selectedCheckout() : savedPickupQuote(),
      { action: { type: "redirect", parameters: { url: syntheticPayPalUrl } } });
    const preferences = { ...autoTarget.preferences, shipping: "pickup" };
    const result = await h.run({ ...target, preferences });
    assert.equal(result.status, "paypal_redirect_ready");
    const updates = h.requests.filter(r => r.init.method === "PUT");
    assert.equal(updates.length, revealAfterSwitch ? 2 : 1);
    const components = JSON.parse(updates.at(-1).init.body).components;
    assert.deepEqual(components.shipping_pickup_options, { pickup_type: 2 });
    assert.deepEqual(components.shipping_pickup_details, { point_uuid: "synthetic-point", point_code: "synthetic-code", rate_uuid: "synthetic-rate" });
    assert.equal(h.requests.filter(r => r.url.endsWith("/payment")).length, 1);
    assert.equal(JSON.parse(h.requests.at(-1).init.body).checksum, "synthetic-current-checksum");
  }
});

test("missing or changed pickup points, mismatched rates and required contact details stop payment", async () => {
  const changes = [
    q => { delete q.checkout.components.shipping_pickup_details.pickup_details.shipping_point; },
    q => { delete q.checkout.components.shipping_pickup_details.pickup_details.shipping_point.code; },
    q => { q.checkout.components.shipping_pickup_details.pickup_details.shipping_point.uuid = "different-point"; },
    q => { q.checkout.components.shipping_pickup_details.pickup_details.shipping_point.code = "different-code"; },
    q => { q.checkout.components.shipping_pickup_details.pickup_details.shipping_option.rate_uuid = "different-rate"; },
    q => { q.checkout.components.shipping_pickup_details.pickup_details.selected_rate_uuid = "different-rate"; },
    q => { q.checkout.components.shipping_pickup_options.selected_pickup_option = 1; },
    q => { q.checkout.components.shipping_contact = { is_receiver_phone_number_required: true, phone_number: " " }; },
    q => { q.checkout.components.shipping_address.address.is_complete = false; },
  ];
  for (const change of changes) {
    const quote = savedPickupQuote(); change(quote);
    const h = bridge(42, [quote], savedPickupQuote());
    const result = await h.run({ ...autoTarget, preferences: { ...autoTarget.preferences, shipping: "pickup" } });
    assert.equal(result.status, "checkout_review_required");
    assert.match(result.autoCheckoutReason, /No automatic payment was started/);
    assert.equal(h.requests.filter(r => r.url.endsWith("/payment")).length, 0);
    assert.equal(h.requests.filter(r => r.init.method === "PUT").length, 1);
  }
  const noSavedPoint = autoQuote();
  noSavedPoint.checkout.components.shipping_pickup_options.selected_pickup_option = 2;
  const h = bridge(42, [noSavedPoint], selectedCheckout());
  const result = await h.run({ ...autoTarget, preferences: { ...autoTarget.preferences, shipping: "pickup" } });
  assert.equal(result.status, "checkout_review_required");
  assert.equal(h.requests.filter(r => r.init.method === "PUT").length, 1);
  assert.equal(h.requests.filter(r => r.url.endsWith("/payment")).length, 0);
});

test("normal saved-point preparation never submits payment", async () => {
  const h = bridge(42, [savedPickupQuote(), savedPickupQuote()], selectedCheckout());
  const result = await h.run({ ...target, preferences: { shipping: "pickup", payment: "paypal" } });
  assert.equal(result.status, "checkout_prepared");
  assert.equal(h.requests.filter(r => r.init.method === "PUT").length, 2);
  assert.equal(h.requests.filter(r => r.url.endsWith("/payment")).length, 0);
});

test("UK saved-card checkout requires an exact GBP quote within its GBP limit", async () => {
  const ukDomain = "www.vinted.co.uk";
  const preferences = { shipping: "home", payment: "card", autoCheckout: { warningVersion: 2, currency: "GBP", maxTotalMinor: 1829 } };
  for (const [name, change, currency, expected] of [
    ["within limit", () => {}, "GBP", "card_payment_confirmed"],
    ["old EUR opt-in", () => {}, "EUR", "checkout_review_required"],
    ["EUR quote", q => { q.checkout.components.pay_button_v2.total.price.currency_code = "EUR"; }, "GBP", "checkout_review_required"],
    ["over limit", q => { q.checkout.components.pay_button_v2.total.price.amount = "18.30"; }, "GBP", "checkout_review_required"],
    ["mixed wallet currency", q => { q.checkout.components.order_summary_v2.deductions = [{ type: "order-summary-wallet-deduction", price: { currency_code: "EUR", amount: "0.00" } }]; }, "GBP", "checkout_review_required"],
    ["wallet applied", q => { q.checkout.components.order_summary_v2.deductions = [{ type: "order-summary-wallet-deduction", price: { currency_code: "GBP", amount: "0.01" } }]; }, "GBP", "checkout_review_required"],
    ["conversion", q => { q.checkout.components.order_summary_v2.currency_conversion = {}; }, "GBP", "checkout_review_required"],
    ["precision", q => { q.checkout.components.pay_button_v2.total.price.amount = "18.291"; }, "GBP", "checkout_review_required"],
  ]) {
    const quote = cardAutoQuote();
    quote.checkout.components.pay_button_v2.total.price.currency_code = "GBP";
    change(quote);
    const h = bridge(42, [quote], cardBuild(), { payment: { status: "success" } }, "complete", { domain: ukDomain });
    const result = await h.run({ ...target, domain: ukDomain, preferences: { ...preferences, autoCheckout: { ...preferences.autoCheckout, currency } } });
    assert.equal(result.status, expected, name);
    assert.equal(h.requests.filter(r => r.url.endsWith("/payment")).length, expected === "card_payment_confirmed" ? 1 : 0, name);
    assert.ok(h.requests.every(r => [ukDomain, "api.vinted.co.uk"].includes(new URL(r.url).hostname)));
    if (name === "old EUR opt-in") assert.match(result.autoCheckoutReason, /EUR spending limit/);
  }
});

test("every ISO currency uses its own exact minor units and limit before payment", async () => {
  for (const [currency, digits] of Object.entries(currencyUnits)) {
    const amount = digits === 0 ? "18" : `18.${"1".repeat(digits)}`;
    const minor = 18 * 10 ** digits + Number("1".repeat(digits));
    for (const overLimit of [false, true]) {
      const q = cardAutoQuote();
      q.checkout.components.pay_button_v2.total.price = { currency_code: currency, amount };
      q.checkout.components.order_summary_v2.deductions = [{ type: "order-summary-wallet-deduction", price: { currency_code: currency, amount: "0.00" } }];
      const p = { shipping: "home", payment: "card", autoCheckout: { warningVersion: 2, currency, maxTotalMinor: minor - (overLimit ? 1 : 0) } };
      const h = bridge(42, [q], cardBuild(), { payment: { status: "success" } });
      const result = await h.run({ ...target, preferences: p });
      assert.equal(result.status, overLimit ? "checkout_review_required" : "card_payment_confirmed", currency);
      assert.equal(h.requests.filter(r => r.url.endsWith("/payment")).length, overLimit ? 0 : 1, currency);
    }
    const p = { shipping: "home", payment: "card", autoCheckout: { warningVersion: 2, currency, maxTotalMinor: 10_000 * 10 ** digits + 1 } };
    const h = bridge();
    assert.equal((await h.run({ ...target, preferences: p })).code, "invalid_checkout_preferences", currency);
    assert.equal(h.requests.length, 0);
    const bg = background();
    assert.equal((await bg.run({ ...target, preferences: p })).code, "invalid_buy_payload", currency);
    assert.equal(bg.messages.length, 0);
  }
});

test("ISO minor units reject nonzero excess precision without rounding", async () => {
  for (const [currency, amount, maxTotalMinor, paid] of [
    ["JPY", "18.0000", 18, true], ["JPY", "18.01", 18, false],
    ["PLN", "18.2900", 1829, true], ["PLN", "18.291", 1829, false],
    ["KWD", "18.291", 18291, true], ["KWD", "18.2911", 18291, false],
    ["CLF", "18.2914", 182914, true],
  ]) {
    const q = cardAutoQuote();
    q.checkout.components.pay_button_v2.total.price = { currency_code: currency, amount };
    const h = bridge(42, [q], cardBuild(), { payment: { status: "success" } });
    const p = { shipping: "home", payment: "card", autoCheckout: { warningVersion: 2, currency, maxTotalMinor } };
    assert.equal((await h.run({ ...target, preferences: p })).status, paid ? "card_payment_confirmed" : "checkout_review_required");
  }
});

test("GBP saved pickup checkout keeps its durable claim across currency and delivery changes", async () => {
  const ukDomain = "www.vinted.co.uk";
  const q = cardAutoQuote();
  Object.assign(q.checkout.components, {
    shipping_pickup_options: savedPickupQuote().checkout.components.shipping_pickup_options,
    shipping_pickup_details: savedPickupQuote().checkout.components.shipping_pickup_details,
  });
  q.checkout.components.pay_button_v2.total.price.currency_code = "GBP";
  const p = { shipping: "pickup", payment: "card", autoCheckout: { warningVersion: 2, currency: "GBP", maxTotalMinor: 3000 } };
  const h = bridge(42, [q, q], cardBuild(), { payment: { status: "success" } }, "complete", { domain: ukDomain });
  const bg = background({ run: h.run });
  const t = { ...target, domain: ukDomain, preferences: p };
  assert.equal((await bg.run(t)).status, "card_payment_confirmed");
  for (const preferences of [p, { ...p, shipping: "home" }, { ...p, autoCheckout: { ...p.autoCheckout, currency: "EUR" } }]) {
    const restarted = background({ storage: bg.storage, run: h.run });
    assert.equal((await restarted.run({ ...t, preferences })).status, "checkout_review_required");
    assert.equal(h.requests.filter(r => r.url.endsWith("/payment")).length, 1);
    assert.equal(restarted.messages.filter(m => m.type === "VINTRACK_RUN_BROWSER_BUY").length, 0);
  }
});

test("auto-checkout stops for wallet deductions, unknown quotes and exceeded limits", async () => {
  const changes = [
    data => { data.checkout.components.order_summary_v2.deductions = [{ type: "order-summary-wallet-deduction", price: { amount: "1.00", currency_code: "EUR" } }]; },
    data => { delete data.checkout.components.order_summary_v2.deductions; },
    data => { delete data.checkout.components.pay_button_v2.total; },
    data => { data.checkout.components.pay_button_v2.total.price.amount = "0"; },
    data => { data.checkout.components.pay_button_v2.total.price.amount = "30.01"; },
    data => { data.checkout.components.pay_button_v2.total.price.amount = "18.291"; },
    data => { data.checkout.components.pay_button_v2.total.price.currency_code = "USD"; },
    data => { data.checkout.components.order_summary_v2.currency_conversion = {}; },
    data => { delete data.checksum; },
    data => { data.checkout.components.payment_method.selected_payment_method.pay_in_method.payment_method = "card"; },
    data => { data.checkout.components.payment_method.pay_in_methods = [{payment_method:"paypal",enabled:false}]; },
  ];
  for (const change of changes) {
    const data = autoQuote(); change(data);
    const h = bridge(42,[data],selectedCheckout());
    const result = await h.run(autoTarget);
    assert.equal(result.status,"checkout_review_required");
    assert.ok(h.requests.every(r=>!r.url.includes("/payment")));
    assert.equal(result.paymentUrl,undefined);
  }
});

test("unknown payment outcomes and hostile redirects never trigger retries or expose raw responses", async () => {
  for (const response of [
    () => { throw new Error("response lost"); },
    { payment: { status: "success" } },
    { action: { type: "redirect", parameters: { url: "https://www.paypal.com.evil.test/checkoutnow" } } },
    { action: { type: "sca_required", parameters: { url: syntheticPayPalUrl } } },
  ]) {
    const h = bridge(42,[autoQuote()],selectedCheckout(),response);
    const result = await h.run(autoTarget);
    assert.equal(result.status,"payment_outcome_unknown");
    assert.equal(result.paymentUrl,undefined);
    assert.equal(result.raw,undefined);
    assert.equal(h.requests.filter(r=>r.url.endsWith("/payment")).length,1);
  }
});

test("invalid auto-checkout consent and limits fail before account lookup", async () => {
  for(const setting of [null, {...autoSetting,warningVersion:0}, {...autoSetting,maxTotalMinor:0}, {...autoSetting,currency:"ZZZ"}, {...autoSetting,force:true}]) {
    const h=bridge();
    assert.equal((await h.run({...autoTarget,preferences:{...autoTarget.preferences,autoCheckout:setting}})).code,"invalid_checkout_preferences");
    assert.equal(h.requests.length,0);
  }
});

function background(options = {}) {
  const storage = options.storage || {};
  const mutations = [];
  const messages = [];
  const event = { addListener() {}, removeListener() {} };
  const chrome = {
    storage: {
      local: {
        async get(key) {
          if (key === "vintrackCheckoutLinks" && options.historyGate) await options.historyGate;
          return { [key]: structuredClone(storage[key]) };
        },
        async set(values) {
          Object.assign(storage, structuredClone(values));
        },
      },
    },
    runtime: {
      getManifest: () => ({ version: "synthetic", content_scripts: [] }),
      onStartup: event,
      onInstalled: event,
      onMessage: event,
    },
    cookies: { onChanged: event },
    alarms: { onAlarm: event },
    tabs: {
      onActivated: event,
      onUpdated: event,
      async query() { return options.tabs || []; },
      async create(changes) {
        if (options.createError) throw new Error("synthetic private tab error");
        mutations.push({ created: true, changes });
        return { id: 10, status: "loading" };
      },
      async get() { throw new Error("waiting for full page load is unnecessary"); },
      async update(id, changes) {
        if (options.updateError) throw new Error("synthetic private navigation error");
        mutations.push({ id, changes });
      },
      async sendMessage(_id, message) {
        messages.push(message);
        if (options.ping && message.type === "VINTRACK_TAB_PING") return options.ping(_id, message);
        if (message.type === "VINTRACK_TAB_PING") return { ok: true };
        if (message.type === "VINTRACK_GET_BROWSER_ACCOUNT")
          return { ok: true, accountId: options.accountId || 42 };
        if (message.type === "VINTRACK_NAVIGATE_CHECKOUT") return options.navigate ? options.navigate(message.payload) : { ok: false };
        if (options.run) return options.run(message.payload);
        if (options.accountId && options.accountId !== 42)
          return { ok: false, code: "checkout_account_mismatch" };
        return {
          ok: true,
          checkoutUrl,
          transactionId: 77,
          purchaseId: "synthetic",
        };
      },
    },
  };
  const context = vm.createContext({
    chrome,
    URL,
    crypto: webcrypto,
    console,
    setTimeout,
    clearTimeout,
  });
  vm.runInContext(backgroundSource, context);
  if (!options.tabs) context.ensureVintedBuyTab = async () => ({ tabId: 1, created: false });
  return {
    storage,
    mutations,
    messages,
    run: (payload = target) => context.handleBrowserBuy(payload),
  };
}

test("concurrent clicks and repeated clicks reuse a single browser checkout", async () => {
  const h = background();
  const [a, b] = await Promise.all([
    h.run({ ...target, requestId: "a" }),
    h.run({ ...target, requestId: "b" }),
  ]);
  assert.equal(a.requestId, "a");
  assert.equal(b.requestId, "b");
  assert.equal(a.checkoutUrl, checkoutUrl);
  assert.equal(h.messages.filter((msg) => msg.type === "VINTRACK_GET_BROWSER_ACCOUNT").length, 0);
  const c = await h.run();
  assert.equal(c.checkoutUrl, checkoutUrl);
  assert.equal(h.messages.filter((msg) => msg.type === "VINTRACK_GET_BROWSER_ACCOUNT").length, 1);
  assert.equal(
    h.messages.filter((msg) => msg.type === "VINTRACK_RUN_BROWSER_BUY").length,
    1,
  );
});

test("optional history cannot delay navigation but the replay checkpoint is already saved", async () => {
  let releaseHistory;
  const h = background({ historyGate: new Promise(resolve => { releaseHistory = resolve; }) });
  let finished = false;
  const checkout = h.run().then(result => { finished = true; return result; });
  try {
    await new Promise(resolve => setImmediate(resolve));
    assert.equal(h.storage.vintrackCheckoutAttempts[0].checkoutUrl, checkoutUrl);
    assert.equal(h.mutations.at(-1).changes.url, checkoutUrl);
    assert.equal(finished, true);
    assert.equal((await checkout).ok, true);
  } finally {
    releaseHistory();
    await checkout;
  }
});

test("normal native navigation focuses the prepared checkout without a full page reload or replay", async () => {
  const h = background({ navigate: () => ({ ok: true, clientNavigation: true }) });
  const result = await h.run();
  assert.equal(result.timings.clientNavigation, 1);
  assert.deepEqual(structuredClone(h.mutations.at(-1).changes), { active: true });
  assert.equal(h.storage.vintrackCheckoutAttempts[0].checkoutUrl, checkoutUrl);
  await h.run();
  assert.equal(h.messages.filter(m => m.type === "VINTRACK_RUN_BROWSER_BUY").length, 1);
  assert.equal(h.messages.filter(m => m.type === "VINTRACK_GET_BROWSER_ACCOUNT").length, 1);
});

test("failed native navigation falls back once to the same prepared URL without replay", async () => {
  for (const navigate of [() => ({ ok: false }), () => { throw new Error("synthetic navigation failure"); }]) {
    const h = background({ navigate });
    const result = await h.run();
    assert.equal(result.ok, true);
    assert.equal(result.timings.clientNavigation, 0);
    assert.equal(h.mutations.at(-1).changes.url, checkoutUrl);
    assert.equal(h.messages.filter(m => m.type === "VINTRACK_RUN_BROWSER_BUY").length, 1);
  }
});

test("automatic payment and previously started payments always use the full native handoff", async () => {
  const h = background({ navigate: () => { throw new Error("auto-checkout must not use client routing"); } });
  await h.run(autoTarget);
  await h.run(target);
  assert.equal(h.messages.filter(m => m.type === "VINTRACK_NAVIGATE_CHECKOUT").length, 0);
  assert.equal(h.mutations.at(-1).changes.url, checkoutUrl);
});

test("disconnected complete tabs fail immediately without a checkout checkpoint or replay", async () => {
  const h = background({ tabs: [{ id: 1, status: "complete" }], ping: () => { throw new Error("synthetic connection unavailable"); } });
  const result = await h.run(autoTarget);
  assert.equal(result.code, "checkout_tab_reload_required");
  assert.ok(!h.storage.vintrackCheckoutAttempts);
  assert.ok(h.messages.every(m => m.type === "VINTRACK_TAB_PING"));
  assert.equal(h.mutations.length, 0);
  assert.ok(!result.error.includes("synthetic"));
});

test("readiness checks are local and do not consume a checkout attempt", async () => {
  const h = background();
  const result = await h.run({ ...autoTarget, readinessOnly: true });
  assert.equal(result.ready, true);
  assert.equal(h.messages.length, 0);
  assert.equal(h.mutations.length, 0);
  assert.ok(!h.storage.vintrackCheckoutAttempts);
});

test("a cold checkout starts as soon as the bridge attaches, before page load completes", async () => {
  const h = background({ tabs: [] });
  assert.equal((await h.run()).ok, true);
  assert.equal(h.mutations[0].created, true);
  assert.equal(h.mutations.at(-1).changes.url, checkoutUrl);
  assert.equal(h.messages.filter(m=>m.type==="VINTRACK_RUN_BROWSER_BUY").length, 1);
});

test("a stale tab does not block a ready same-region receiver", async () => {
  const h = background({ tabs: [{ id: 2, status: "complete", active: true }, { id: 1, status: "complete" }], ping: id => {
    if (id === 2) throw new Error("receiver disconnected");
    return { ok: true };
  } });
  assert.equal((await h.run()).ok, true);
  assert.equal(h.mutations.at(-1).id, 1);
  assert.equal(h.messages.filter(m=>m.type==="VINTRACK_RUN_BROWSER_BUY").length, 1);
});

test("a content receiver without a page bridge cannot consume auto-checkout readiness", async () => {
  const h = background({ tabs: [{ id: 1, status: "complete" }], ping: () => ({ ok: true, pageBridgeReady: false }) });
  const result = await h.run({ ...autoTarget, readinessOnly: true });
  assert.equal(result.code, "checkout_tab_reload_required");
  assert.equal(h.messages.length, 1);
  assert.ok(!h.storage.vintrackCheckoutAttempts);
});

test("navigation failures identify the failed stage and retain the completed checkpoint", async () => {
  const reopened = background({ updateError: true });
  const opened = await reopened.run();
  assert.equal(opened.ok, true);
  assert.equal(JSON.stringify(reopened.mutations.at(-1)), JSON.stringify({ created: true, changes: { url: checkoutUrl, active: true } }));
  const h = background({ updateError: true, createError: true });
  const result = await h.run();
  assert.equal(result.code, "checkout_navigation_failed");
  assert.equal(h.storage.vintrackCheckoutAttempts[0].checkoutUrl, checkoutUrl);
  assert.ok(!result.error.includes("synthetic private"));
});

test("lost responses survive extension restart without replay or cross-region fallback", async () => {
  const h = background({
    run: () => {
      throw new Error("response lost");
    },
  });
  const first = await h.run({ ...target, requestId: "first" });
  assert.equal(first.ok, false);
  assert.equal(first.requestId, "first");
  const restarted = background({ storage: h.storage });
  const result = await restarted.run({
    ...target,
    itemUrl: "https://www.vinted.fr/items/123",
  });
  assert.equal(result.code, "checkout_uncertain");
  assert.equal(
    restarted.messages.filter((msg) => msg.type === "VINTRACK_RUN_BROWSER_BUY")
      .length,
    0,
  );
});

test("browser account mismatch and hostile URLs never open a checkout", async () => {
  const mismatch = background({ accountId: 99 });
  assert.equal((await mismatch.run()).code, "checkout_account_mismatch");
  assert.equal(
    mismatch.messages.filter((msg) => msg.type === "VINTRACK_RUN_BROWSER_BUY")
      .length,
    1,
  );
  assert.equal(mismatch.storage.vintrackCheckoutAttempts.length, 0);
  assert.ok(mismatch.mutations.every(({ changes }) => !changes.url));
  const hostile = background({
    run: () => ({ ok: true, checkoutUrl: "https://evil.test/checkout" }),
  });
  assert.equal((await hostile.run()).code, "invalid_checkout_url");
  assert.ok(hostile.mutations.every(({ changes }) => !changes.url));
});

test("an existing same-region page runs requests without loading the item", async () => {
  const h = background({ tabs: [
    { id: 2, status: "loading", url: `https://${domain}/catalog` },
    { id: 1, status: "complete", url: `https://${domain}/member/42` },
  ] });
  assert.equal((await h.run()).ok, true);
  assert.equal(h.mutations.length, 1);
  assert.equal(h.mutations[0].changes.url, checkoutUrl);
  assert.equal(h.mutations[0].id, 1);
});

test("cached checkout checks the browser account before navigating", async () => {
  const first = background();
  await first.run();
  const changed = background({ storage: first.storage, accountId: 99 });
  assert.equal((await changed.run()).code, "checkout_account_mismatch");
  assert.ok(changed.mutations.every(({ changes }) => !changes.url));
});

test("parallel preparations for different items preserve all intent checkpoints", async () => {
  const h = background();
  await Promise.all([h.run(target), h.run({ ...target, itemId: 124 })]);
  const attempts = h.storage.vintrackCheckoutAttempts;
  assert.equal(attempts.length, 2);
  assert.deepEqual(
    attempts.map((attempt) => attempt.itemId).sort(),
    [123, 124],
  );
});

test("auto-checkout navigates to PayPal without persisting redirect tokens or replaying after cache expiry", async () => {
  let starts=0;
  const h=background({run:()=>{starts++;return {ok:true,checkoutUrl,transactionId:77,purchaseId:"synthetic",status:"paypal_redirect_ready",paymentUrl:syntheticPayPalUrl};}});
  const result=await h.run(autoTarget);
  assert.equal(result.paymentUrl,syntheticPayPalUrl);
  assert.equal(h.mutations.at(-1).changes.url,syntheticPayPalUrl);
  assert.ok(!JSON.stringify(h.storage).includes("token=synthetic"));
  h.storage.vintrackCheckoutAttempts[0].startedAt=Date.now()-86400000;
  const restarted=background({storage:h.storage});
  const repeated=await restarted.run(autoTarget);
  assert.equal(repeated.status,"checkout_review_required");
  assert.equal(repeated.paymentUrl,undefined);
  assert.equal(restarted.mutations.at(-1).changes.url,checkoutUrl);
  assert.equal(restarted.messages.filter(m=>m.type==="VINTRACK_RUN_BROWSER_BUY").length,0);
  assert.equal(starts,1);
});

const cardAutoTarget = { ...target, preferences: { shipping: "home", payment: "card", autoCheckout: { ...autoSetting, warningVersion: 2 } } };
function cardAutoQuote() {
  const quote = autoQuote();
  const payment = quote.checkout.components.payment_method;
  const method = { payment_method: "credit_card", enabled: true };
  payment.pay_in_methods = [method];
  payment.cards = [{ id: "synthetic-card", expired: false }];
  payment.selected_payment_method = { pay_in_method: method, credit_card: { external_code: "synthetic-card", expired: false } };
  return quote;
}
function cardBuild() {
  const build = cardAutoQuote();
  build.checkout.components.payment_method.selected_payment_method = null;
  return build;
}

test("card auto-checkout submits once with native saved-card references and resumes Vinted payment", async () => {
  for (const [response, status] of [
    [{ payment: { status: "success" } }, "card_payment_confirmed"],
    [{ payment: { status: "pending" } }, "card_payment_pending"],
    [{ payment: { status: "failure" } }, "card_payment_failed"],
    [{ payment: { status: "success" }, action: { type: "native_adyen_payment_3ds", parameters: { token: "synthetic-private-bank-data" } } }, "card_authentication_required"],
    [{ action: { type: "payrails_cvv_resubmission" } }, "card_authentication_required"],
    [{ action: { type: "redirect", parameters: { url: "https://evil.test/secret" } } }, "card_authentication_required"],
    [{ payment: { status: "unrecognized" } }, "payment_outcome_unknown"],
    [{ payment: { status: "success" }, errors: [] }, "payment_outcome_unknown"],
    [{ payment: { status: "success" }, action: {} }, "payment_outcome_unknown"],
    [() => { throw new Error("response lost"); }, "payment_outcome_unknown"],
  ]) {
    const h = bridge(42, [cardAutoQuote()], cardBuild(), response);
    const result = await h.run(cardAutoTarget);
    assert.equal(result.status, status);
    assert.equal(h.requests.length, 5);
    assert.equal(JSON.parse(h.requests[3].init.body).components.payment_method.card_id, "synthetic-card");
    assert.equal(JSON.parse(h.requests[4].init.body).checksum, "synthetic-current-checksum");
    assert.equal(h.requests[4].init.redirect, "error");
    assert.equal(new URL(result.checkoutUrl).searchParams.get("after_payment_redirect"), "true");
    assert.equal(result.paymentUrl, undefined);
    assert.ok(!JSON.stringify(result).includes("synthetic-private-bank-data"));
    assert.ok(!JSON.stringify(result).includes("evil.test"));
  }
});

test("card auto-checkout rejects old PayPal consent before requests and unsafe card quotes before payment", async () => {
  for (const warningVersion of [0, 1, 3]) {
    const h = bridge();
    const preferences = { ...cardAutoTarget.preferences, autoCheckout: { ...autoSetting, warningVersion } };
    assert.equal((await h.run({ ...target, preferences })).code, "invalid_checkout_preferences");
    assert.equal(h.requests.length, 0);
    const bg = background();
    assert.equal((await bg.run({ ...target, preferences })).code, "invalid_buy_payload");
    assert.equal(bg.messages.length, 0);
  }
  for (const change of [
    data => { data.checkout.components.payment_method.selected_payment_method.credit_card.expired = true; },
    data => { data.checkout.components.payment_method.cards[0].expired = true; },
    data => { data.checkout.components.payment_method.selected_payment_method.credit_card.external_code = 55.5; },
    data => { delete data.checkout.components.payment_method.selected_payment_method.credit_card; },
    data => { data.checkout.components.payment_method.selected_payment_method.credit_card.external_code = "different-card"; },
    data => { data.checkout.components.payment_method.pay_in_methods[0].enabled = false; },
    data => { data.checkout.adyen_protect_signals_enabled = true; },
    data => { data.checkout.components.pay_button_v2.total.price.currency_code = "PLN"; },
    data => { data.checkout.components.pay_button_v2.total.price.amount = "30.01"; },
    data => { data.checkout.components.order_summary_v2.deductions = [{ type: "order-summary-wallet-deduction", price: { amount: "1.00", currency_code: "EUR" } }]; },
  ]) {
    const quote = cardAutoQuote(); change(quote);
    const h = bridge(42, [quote], cardBuild());
    const result = await h.run(cardAutoTarget);
    assert.equal(result.status, "checkout_review_required");
    assert.equal(h.requests.filter(r => r.url.endsWith("/payment")).length, 0);
  }
});

test("card payment stays on Vinted and changing to PayPal cannot replay after restart", async () => {
  let starts = 0;
  const resumeUrl = `${checkoutUrl}&after_payment_redirect=true`;
  const h = background({ run: () => { starts++; return { ok: true, checkoutUrl: resumeUrl, transactionId: 77, purchaseId: "synthetic", status: "card_authentication_required", paymentUrl: syntheticPayPalUrl }; } });
  const result = await h.run(cardAutoTarget);
  assert.equal(result.paymentUrl, undefined);
  assert.equal(h.mutations.at(-1).changes.url, resumeUrl);
  const restarted = background({ storage: h.storage });
  await restarted.run(autoTarget);
  assert.equal(restarted.messages.filter(m => m.type === "VINTRACK_RUN_BROWSER_BUY").length, 0);
  assert.equal(starts, 1);
});

test("a ready checkout receiver wins without waiting for a silent tab", async () => {
  let releaseSilent;
  const silent = new Promise(resolve => { releaseSilent = resolve; });
  const h = background({
    tabs: [{ id: 2, status: "complete", active: true }, { id: 1, status: "complete" }],
    ping: id => id === 2 ? silent : { ok: true, pageBridgeReady: true },
  });
  const checkout = h.run();
  try {
    await new Promise(resolve => setImmediate(resolve));
    assert.equal(h.messages.filter(message => message.type === "VINTRACK_RUN_BROWSER_BUY").length, 1);
    assert.equal(h.mutations.at(-1)?.id, 1);
    assert.equal((await checkout).ok, true);
  } finally {
    releaseSilent({ ok: false });
    await checkout;
  }
});

test("a fast unready tab cannot beat a slower ready receiver", async () => {
  let releaseReady;
  const ready = new Promise(resolve => { releaseReady = resolve; });
  const h = background({
    tabs: [{ id: 2, status: "complete", active: true }, { id: 1, status: "complete" }],
    ping: id => id === 2 ? { ok: true, pageBridgeReady: false } : ready,
  });
  const checkout = h.run({ ...autoTarget, readinessOnly: true });
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(h.mutations.length, 0);
  assert.equal(h.messages.filter(message => message.type === "VINTRACK_RUN_BROWSER_BUY").length, 0);
  releaseReady({ ok: true, pageBridgeReady: true });
  assert.equal((await checkout).ready, true);
  assert.ok(!h.storage.vintrackCheckoutAttempts);
});


test("checkout context returns only an authenticated account and CSRF without any checkout mutation", async () => {
 let receive; const posts=[];
 const h=bridge(42,[],{},{},"complete",{csrfToken:"synthetic-csrf",onMessage:fn=>{receive=fn},onPost:value=>posts.push(value)});
 const payload={requestId:"synthetic-context-request"};
 receive({source:h.window,origin:"https://evil.test",data:{type:"VINTRACK_PAGE_CHECKOUT_CONTEXT_REQUEST",payload}});
 assert.equal(h.requests.length,0);
 receive({source:h.window,origin:`https://${domain}`,data:{type:"VINTRACK_PAGE_CHECKOUT_CONTEXT_REQUEST",payload}});
 await new Promise(resolve=>setImmediate(resolve));
 const response=posts.find(message=>message.type==="VINTRACK_PAGE_CHECKOUT_CONTEXT_RESPONSE");
 assert.equal(response.payload.csrfToken,"synthetic-csrf");
 assert.equal(response.payload.accountId,42);
 assert.equal(h.requests.length,1);
 assert.equal(h.requests[0].init.method,"GET");
 assert.equal(response.payload.cookies,undefined);
});

test("a prepared checkout reports no review reasons and a review names every failed check", async () => {
  const ready = bridge(42, [selectedCheckout(true, true)]);
  const prepared = await ready.run({ ...target, preferences: { shipping: "home", payment: "paypal" } });
  assert.equal(prepared.status, "checkout_prepared");
  assert.equal(prepared.reviewReasons, undefined);

  const cases = [
    [{ shipping: "home", payment: "wallet" }, selectedCheckout(true, true), ["wallet_review"]],
    [{ shipping: "home", payment: "paypal" }, selectedCheckout(false), ["payment_not_selected", "payment_not_offered"]],
    [{ shipping: "home", payment: "paypal" }, (() => { const q = selectedCheckout(true, true); q.checkout.components.shipping_pickup_options.selected_pickup_option = 2; return q; })(), ["delivery_not_confirmed"]],
    [{ shipping: "home", payment: "paypal" }, (() => { const q = selectedCheckout(true, true); delete q.checkout.components.shipping_address.address; q.checkout.components.pay_button_v2.payments_available = false; return q; })(), ["address_missing", "payments_unavailable"]],
    [{ shipping: "home", payment: "paypal" }, (() => { const q = selectedCheckout(true, true); q.checkout.components.shipping_contact = { is_receiver_phone_number_required: true, phone_number: "" }; return q; })(), ["phone_required"]],
    [{ shipping: "pickup", payment: "paypal" }, selectedCheckout(true, true), ["pickup_point_not_confirmed"]],
    [{ shipping: "pickup", payment: "paypal" }, (() => { const q = savedPickupQuote(); q.checkout.components.shipping_address.address.is_complete = false; return q; })(), ["address_incomplete"]],
  ];
  for (const [preferences, quote, expected] of cases) {
    const h = bridge(42, [quote, structuredClone(quote)], preferences.shipping === "pickup" && expected[0] === "address_incomplete" ? savedPickupQuote() : {});
    const result = await h.run({ ...target, preferences });
    assert.equal(result.status, "checkout_review_required");
    assert.deepEqual([...result.reviewReasons], expected);
    assert.ok(h.requests.every(({ url }) => !url.includes("/payment")));
  }
});

test("automatic payment that stops for review names the quote check that failed", async () => {
  const cases = [
    [data => { data.checkout.components.pay_button_v2.total.price.amount = "30.01"; }, "over_spending_limit"],
    [data => { data.checkout.components.pay_button_v2.total.price.currency_code = "USD"; }, "currency_mismatch"],
    [data => { delete data.checkout.components.order_summary_v2.deductions; }, "total_not_verified"],
    [data => { delete data.checksum; }, "checksum_missing"],
    [data => { data.checkout.components.payment_method.selected_payment_method.pay_in_method.payment_method = "card"; }, "payment_not_applied"],
  ];
  for (const [change, expected] of cases) {
    const data = autoQuote(); change(data);
    const h = bridge(42, [data], selectedCheckout(), {});
    const result = await h.run(autoTarget);
    assert.equal(result.status, "checkout_review_required");
    assert.ok(result.reviewReasons.includes(expected), `${expected} in ${result.reviewReasons}`);
    assert.ok(h.requests.every(r => !r.url.includes("/payment")));
  }
});

test("background forwards only fixed review codes from the page", async () => {
  const h = background({ run: () => ({ ok: true, status: "checkout_review_required", checkoutUrl, transactionId: 77, purchaseId: "synthetic",
    reviewReasons: ["pickup_point_not_confirmed", "https://evil.test/?token=1", 7, "Bad Reason", "payment_not_offered"] }) });
  const result = await h.run();
  assert.deepEqual([...result.reviewReasons], ["pickup_point_not_confirmed", "payment_not_offered"]);
  const clean = background();
  assert.equal((await clean.run()).reviewReasons, undefined);
});

test("a refused Vinted request names its step, status and error enum without response text", async () => {
  const h = background({ run: () => ({ ok: false, code: "vinted_request_failed", step: "checkout build", statusCode: 403, messageCode: "outdated_terms_and_conditions", error: "synthetic private text", raw: "synthetic private body" }) });
  const result = await h.run();
  assert.equal(result.ok, false);
  assert.equal(result.failedStep, "build");
  assert.equal(result.upstreamStatus, 403);
  assert.equal(result.messageCode, "outdated_terms_and_conditions");
  assert.match(result.error, /refused the build request \(HTTP 403, outdated_terms_and_conditions\)/);
  assert.ok(!JSON.stringify(result).includes("synthetic private"));
  const unknown = background({ run: () => ({ ok: false, code: "vinted_request_failed", step: "https://evil.test", statusCode: "403", messageCode: "Bad Code!" }) });
  const plain = await unknown.run({ ...target, itemId: 124 });
  assert.equal(plain.failedStep, undefined);
  assert.equal(plain.upstreamStatus, undefined);
  assert.equal(plain.messageCode, undefined);
  assert.equal(plain.error, "Vinted could not prepare checkout. Continue in the Vinted tab.");
});

test("the purchase transaction comes from the regional messaging inquiry with only CORS-safe headers", async () => {
  const h = bridge(42, [selectedCheckout(true, true)], {}, {}, "complete", { csrfToken: "synthetic-csrf" });
  const result = await h.run({ ...target, preferences: { shipping: "home", payment: "paypal" } });
  assert.equal(result.status, "checkout_prepared");
  assert.equal(result.transactionId, 77);
  assert.deepEqual(h.requests.map(({ init }) => init.method), ["GET", "POST", "POST", "PUT"]);
  const inquiry = h.requests[1];
  assert.equal(inquiry.url, "https://api.vinted.de/messaging/main/inquiries");
  assert.deepEqual(JSON.parse(inquiry.init.body), { item_ids: ["123"], receiver_id: "456" });
  assert.equal(inquiry.init.credentials, "include");
  assert.deepEqual([...inquiry.init.headers.keys()].sort(), ["accept", "content-type", "locale", "x-csrf-token"]);
  assert.ok(h.requests.every(({ url }) => !url.endsWith("/api/v2/conversations")));
  assert.deepEqual(JSON.parse(h.requests[2].init.body), { purchase_items: [{ id: 77, type: "transaction" }] });
});

test("a refused or malformed inquiry stops before build and never falls back to another endpoint", async () => {
  for (const inquiryResponse of [{ transaction_id: "077" }, { transaction_id: "1e2" }, { transaction_id: null, conversation_id: "77" }, { inquiry_id: "77" }]) {
    const h = bridge(42, [], {}, {}, "complete", { inquiryResponse });
    const result = await h.run(target);
    assert.equal(result.code, "missing_transaction_id", JSON.stringify(inquiryResponse));
    assert.equal(h.requests.length, 2);
  }
  const refused = bridge(42, [], {}, {}, "complete", { inquiryStatus: 403 });
  const result = await refused.run(target);
  assert.equal(result.ok, false);
  assert.equal(result.step, "buy inquiry");
  assert.equal(result.statusCode, 403);
  assert.equal(refused.requests.length, 2);
});
