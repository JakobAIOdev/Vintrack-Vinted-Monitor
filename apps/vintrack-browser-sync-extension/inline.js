// Vintrack features drawn directly into Vinted pages: listing badges, a local
// seen marker with price memory, keyword fading/highlighting, an insights
// panel on item pages and live find toasts.
//
// Nothing here sends a request to Vinted. Listings are matched in the page
// against a snapshot of the member's own Vintrack data, and the seen history
// never leaves the browser. The Relist button on the member's own listings
// only asks the background script to run a relist after it was confirmed.
(function () {
  const extensionApi = globalThis.browser || globalThis.chrome;
  const companion = globalThis.VintrackCompanion;
  const shared = companion?.inline;

  const SEEN_LIMIT = 2000;
  const INDEX_REFRESH_MS = 60 * 1000;
  const INDEX_RETRY_MS = 2 * 60 * 1000;
  const INDEX_UNLINKED_RETRY_MS = 5 * 60 * 1000;
  const TOAST_POLL_MS = 20 * 1000;
  const TOAST_MAX_BACKOFF_MS = 5 * 60 * 1000;
  const TOAST_MAX_AGE_MS = 10 * 60 * 1000;
  const TOAST_VISIBLE_MS = 9000;
  const TOAST_LIMIT = 3;
  // A reload or a quick back-and-forth is not worth a "you opened this" note.
  const REVISIT_NOTE_AFTER_SECONDS = 30 * 60;
  const TOAST_CURSOR_KEY = "vintrackInlineToastCursor";
  const MODE_KEY = "vintrackCompanionMode";

  // ---- Pure helpers (also exercised by scripts/inline.test.mjs) ----------

  // "15,00 €", "£1,234.56", "1 500 Kč" and "5 000 Ft" all become hundredths.
  function parsePriceMinor(text) {
    const match = String(text ?? "")
      .replace(/[\s  ]/g, "")
      .match(/\d[\d.,']*/);
    if (!match) return null;
    const digits = match[0].replace(/[.,']+$/, "");
    const decimal = digits.match(/[.,](\d{1,2})$/);
    const whole = (decimal ? digits.slice(0, decimal.index) : digits).replace(
      /[.,']/g,
      "",
    );
    const minor =
      Number(whole || "0") * 100 +
      Number(decimal ? decimal[1].padEnd(2, "0") : "0");
    return Number.isSafeInteger(minor) ? minor : null;
  }

  function formatMinor(minor, currency, locale) {
    const value = Number(minor) / 100;
    if (!Number.isFinite(value)) return "";
    for (const candidate of [locale, undefined]) {
      try {
        return currency
          ? new Intl.NumberFormat(candidate || undefined, {
              style: "currency",
              currency,
            }).format(value)
          : new Intl.NumberFormat(candidate || undefined, {
              minimumFractionDigits: 2,
              maximumFractionDigits: 2,
            }).format(value);
      } catch {
        // An unknown page locale or currency falls through to the next form.
      }
    }
    return `${value.toFixed(2)}${currency ? ` ${currency}` : ""}`;
  }

  function formatDate(epochSeconds, locale, withTime = false) {
    const date = new Date(Number(epochSeconds) * 1000);
    if (!epochSeconds || Number.isNaN(date.getTime())) return "";
    const options = withTime
      ? { day: "numeric", month: "short", hour: "2-digit", minute: "2-digit" }
      : { day: "numeric", month: "short" };
    try {
      return new Intl.DateTimeFormat(locale || undefined, options).format(date);
    } catch {
      return new Intl.DateTimeFormat(undefined, options).format(date);
    }
  }

  function normalizeText(value) {
    return String(value ?? "")
      .normalize("NFKD")
      .replace(/[̀-ͯ]/g, "")
      .toLowerCase();
  }

  // Vinted's card label is "<title>, <Brand label>: <brand>, <Condition
  // label>: ..., <price>". Keywords should only see the title and brand, so a
  // word like "good" does not match every listing in good condition.
  function listingText(cardLabel, brand) {
    const full = String(cardLabel ?? "").trim();
    const brandText = String(brand ?? "").trim();
    if (!full) return brandText;
    if (brandText) {
      const marker = full.lastIndexOf(`: ${brandText},`);
      const cut = marker > 0 ? full.lastIndexOf(", ", marker) : -1;
      if (cut > 0) return `${full.slice(0, cut)} ${brandText}`;
    }
    return full;
  }

  function findKeyword(text, keywords) {
    if (!Array.isArray(keywords) || keywords.length === 0) return "";
    const haystack = normalizeText(text);
    for (const keyword of keywords) {
      const needle = normalizeText(keyword).trim();
      if (needle && haystack.includes(needle)) return keyword;
    }
    return "";
  }

  // Seen entries are [firstSeenSec, lastSeenSec, priceMinor|null, currency].
  function normalizeSeen(raw) {
    const seen = {};
    if (!raw || typeof raw !== "object") return seen;
    for (const [id, entry] of Object.entries(raw)) {
      if (!/^[1-9]\d{0,19}$/.test(id) || !Array.isArray(entry)) continue;
      const first = Number(entry[0]) || 0;
      const last = Number(entry[1]) || first;
      if (!first) continue;
      seen[id] = [
        first,
        last,
        Number.isSafeInteger(entry[2]) && entry[2] > 0 ? entry[2] : null,
        /^[A-Z]{3}$/.test(String(entry[3] || "")) ? entry[3] : "",
      ];
    }
    return seen;
  }

  function rememberVisit(seen, id, nowSeconds, priceMinor, currency, limit) {
    const previous = seen[id];
    const next = { ...seen };
    next[id] = [
      previous?.[0] || nowSeconds,
      nowSeconds,
      priceMinor ?? previous?.[2] ?? null,
      priceMinor ? currency || "" : previous?.[3] || "",
    ];
    const ids = Object.keys(next);
    const max = limit || SEEN_LIMIT;
    if (ids.length > max) {
      ids.sort((left, right) => next[left][1] - next[right][1]);
      for (const stale of ids.slice(0, ids.length - max)) delete next[stale];
    }
    return next;
  }

  function buildIndexMaps(index) {
    const monitorNames = new Map(
      (index?.monitors || []).map((monitor) => [monitor.id, monitor.name]),
    );
    const finds = new Map();
    for (const find of index?.finds || []) {
      // The snapshot is newest first; keep the first entry per listing.
      if (finds.has(find[0])) continue;
      finds.set(find[0], {
        monitorId: find[1],
        monitorName: monitorNames.get(find[1]) || "Vintrack monitor",
        foundAt: find[2],
      });
    }
    const watches = new Map();
    for (const watch of index?.watches || []) {
      if (!watches.has(watch.itemId)) watches.set(watch.itemId, watch);
    }
    return { finds, watches };
  }

  function watchPrices(watch) {
    const initial = watch?.initialPriceMinor
      ? Number(watch.initialPriceMinor)
      : null;
    const current = watch?.currentPriceMinor
      ? Number(watch.currentPriceMinor)
      : null;
    return {
      initial,
      current,
      delta: initial !== null && current !== null ? current - initial : 0,
    };
  }

  // Vintrack reports what it tells the member about a watch ("Sold",
  // "Reserved", ...). Servers that predate this only send the status.
  const ENDED_WATCH_STATES = new Set([
    "sold",
    "removed",
    "unavailable",
    "stopped",
  ]);

  function watchState(watch) {
    const key =
      watch?.stateKey ||
      (watch?.status === "active"
        ? "watching"
        : watch?.status === "stopped"
          ? "stopped"
          : "paused");
    const fallbackLabels = {
      watching: "Watching",
      stopped: "Stopped",
      paused: "Paused",
    };
    return {
      key,
      label: watch?.stateLabel || fallbackLabels[key] || "Watching",
      ended: ENDED_WATCH_STATES.has(key),
      paused: key === "paused",
      // Reserved and hidden listings are still watched, with a caveat.
      caveat: key === "reserved" || key === "hidden",
    };
  }

  function shorten(text, max) {
    const value = String(text ?? "");
    return value.length > max ? `${value.slice(0, max - 1).trimEnd()}…` : value;
  }

  function percent(delta, base) {
    if (!base) return "";
    const value = Math.round((delta / base) * 100);
    return value === 0 ? "" : `${value > 0 ? "+" : "−"}${Math.abs(value)} %`;
  }

  // What a listing card should show. `context` carries the member's settings,
  // the index maps, the seen history and the page locale.
  function cardModel(card, context) {
    const { settings, maps, seen, locale } = context;
    const money = (minor, currency) => formatMinor(minor, currency, locale);
    const chips = [];
    const model = { chips, muted: "", highlight: "", seen: false };
    if (!settings) return model;

    if (settings.badges && maps) {
      const find = maps.finds.get(card.id);
      if (find) {
        chips.push({
          kind: "found",
          label: shorten(find.monitorName, 22),
          title: `Found by your Vintrack monitor “${find.monitorName}”${
            find.foundAt
              ? ` on ${formatDate(find.foundAt, locale, true)}`
              : ""
          }`,
        });
      }
      const watch = maps.watches.get(card.id);
      if (watch) {
        const prices = watchPrices(watch);
        const state = watchState(watch);
        const quiet = state.ended || state.paused || state.caveat;
        chips.push({
          kind: state.ended
            ? "ended"
            : !quiet && prices.delta < 0
              ? "drop"
              : "watch",
          label: state.ended
            ? state.label
            : state.paused
              ? "Watch paused"
              : state.caveat
                ? `Tracked · ${state.label}`
                : prices.delta < 0
                  ? `Tracked ↓ ${money(-prices.delta, watch.currencyCode)}`
                  : prices.delta > 0
                    ? `Tracked ↑ ${money(prices.delta, watch.currencyCode)}`
                    : "Tracked",
          title: [
            state.ended
              ? `Vintrack Price Watch ended: ${state.label.toLowerCase()}`
              : `Vintrack Price Watch (${state.label.toLowerCase()})`,
            prices.initial !== null
              ? `started at ${money(prices.initial, watch.currencyCode)}`
              : "",
            prices.current !== null
              ? `${state.ended ? "last seen at" : "now"} ${money(prices.current, watch.currencyCode)}`
              : "",
          ]
            .filter(Boolean)
            .join(" · "),
        });
      }
    }

    const entry = settings.seen ? seen?.[card.id] : null;
    if (entry) {
      model.seen = true;
      const dropped =
        entry[2] !== null &&
        card.priceMinor !== null &&
        card.priceMinor !== undefined &&
        card.priceMinor < entry[2];
      // A Price Watch chip already reports the drop; do not say it twice.
      const reported = chips.some((chip) => chip.kind === "drop");
      if (dropped && !reported) {
        chips.push({
          kind: "drop",
          label: `↓ was ${money(entry[2], entry[3])}`,
          title: `Cheaper than when you opened this listing on ${formatDate(entry[1], locale)}`,
        });
      } else if (!dropped) {
        chips.push({
          kind: "seen",
          label: "Seen",
          title: `You opened this listing on ${formatDate(entry[1], locale)}`,
        });
      }
    }

    const muted = findKeyword(card.text, settings.mutedKeywords);
    if (muted) {
      model.muted = muted;
      chips.push({
        kind: "muted",
        label: `Faded · ${shorten(muted, 18)}`,
        title: `Faded by your Vintrack keyword “${muted}”`,
      });
    } else {
      const highlight = findKeyword(card.text, settings.highlightKeywords);
      if (highlight) {
        model.highlight = highlight;
        chips.push({
          kind: "highlight",
          label: `★ ${shorten(highlight, 18)}`,
          title: `Matches your Vintrack keyword “${highlight}”`,
        });
      }
    }
    return model;
  }

  // Rows of the insights panel on an item page.
  function panelModel(page, context) {
    const { settings, maps, locale } = context;
    const money = (minor, currency) => formatMinor(minor, currency, locale);
    const rows = [];
    if (!settings?.itemPanel) return rows;

    const find = maps?.finds.get(page.id);
    if (find) {
      rows.push({
        kind: "found",
        label: "Found by your monitor",
        value: [find.monitorName, formatDate(find.foundAt, locale, true)]
          .filter(Boolean)
          .join(" · "),
        action: { label: "Open monitor", destination: "monitor", id: find.monitorId },
      });
    }

    const watch = maps?.watches.get(page.id);
    if (watch) {
      const prices = watchPrices(watch);
      const change = percent(prices.delta, prices.initial);
      const state = watchState(watch);
      rows.push({
        kind: state.ended ? "ended" : prices.delta < 0 ? "drop" : "watch",
        label: "Price Watch",
        value: [
          state.key === "watching" ? "Active" : state.label,
          prices.initial !== null
            ? `started at ${money(prices.initial, watch.currencyCode)}`
            : "",
          prices.current !== null && prices.delta !== 0
            ? `${state.ended ? "last seen at" : "now"} ${money(prices.current, watch.currencyCode)}${change ? ` (${change})` : ""}`
            : "",
        ]
          .filter(Boolean)
          .join(" · "),
        action: { label: "Open watch", destination: "priceWatch", id: watch.id },
      });
    }

    const previous = settings.seen ? page.previous : null;
    if (previous) {
      const price = page.priceMinor ?? null;
      const changed =
        previous[2] !== null && price !== null && price !== previous[2];
      if (changed) {
        const delta = price - previous[2];
        const currency = page.currency || previous[3];
        rows.push({
          kind: delta < 0 ? "drop" : "rise",
          label: `Since your last look on ${formatDate(previous[1], locale)}`,
          value: `${money(previous[2], previous[3] || currency)} → ${money(price, currency)} (${delta < 0 ? "−" : "+"}${money(Math.abs(delta), currency)})`,
        });
      } else if (
        (page.nowSeconds || 0) - previous[1] >=
        REVISIT_NOTE_AFTER_SECONDS
      ) {
        rows.push({
          kind: "seen",
          label: "You opened this before",
          value:
            previous[0] === previous[1]
              ? `On ${formatDate(previous[1], locale)}${previous[2] !== null && price !== null ? " · price unchanged" : ""}`
              : `First on ${formatDate(previous[0], locale)} · last on ${formatDate(previous[1], locale)}${previous[2] !== null && price !== null ? " · price unchanged" : ""}`,
        });
      }
    }
    return rows;
  }

  // Finds that deserve a toast: newer than the cursor, still fresh, oldest
  // first and bounded so a long pause cannot flood the page.
  function selectToasts(items, cursorMs, nowMs) {
    let newest = cursorMs || 0;
    const fresh = [];
    for (const item of Array.isArray(items) ? items : []) {
      const foundAt = Date.parse(item?.found_at || "");
      if (!Number.isFinite(foundAt)) continue;
      if (foundAt > newest) newest = foundAt;
      if (cursorMs && foundAt > cursorMs && nowMs - foundAt < TOAST_MAX_AGE_MS) {
        fresh.push({ ...item, foundAtMs: foundAt });
      }
    }
    fresh.sort((left, right) => left.foundAtMs - right.foundAtMs);
    return { cursor: newest || nowMs, toasts: fresh.slice(-TOAST_LIMIT) };
  }

  // ---- Relist helpers -----------------------------------------------------

  const RELIST_PRICE_STEPS = [5, 10, 15, 20];

  function sameVintedSite(left, right) {
    const site = (host) =>
      String(host || "")
        .toLowerCase()
        .replace(/^www\./, "");
    return Boolean(site(left)) && site(left) === site(right);
  }

  // "/member/123" and "/member/123-name" are the wardrobe of member 123.
  function wardrobeMemberId(pathname) {
    const match = /^\/member\/([1-9]\d*)(?:[-/]|$)/.exec(
      String(pathname ?? ""),
    );
    return match ? match[1] : "";
  }

  // The title part of Vinted's card label (see listingText).
  function listingTitle(cardLabel) {
    const full = String(cardLabel ?? "").trim();
    const cut = full.search(/, [^,:]{1,40}: /);
    return cut > 0 ? full.slice(0, cut) : full;
  }

  // An item page carries its seller in the data Vinted renders it from.
  function mentionsSeller(text, accountId) {
    if (!/^[1-9]\d{0,19}$/.test(String(accountId ?? ""))) return false;
    return new RegExp(
      `seller_id\\\\?"\\s*:\\s*\\\\?"?${accountId}(?!\\d)`,
    ).test(String(text ?? ""));
  }

  // Accepts "12,5" as well as "12.50"; returns the amount sent to Vintrack,
  // or null if it is not a positive price with at most two decimals.
  function parseRelistPrice(input) {
    const value = String(input ?? "")
      .trim()
      .replace(",", ".");
    if (!/^[0-9]{1,6}(\.[0-9]{1,2})?$/.test(value)) return null;
    const minor = Math.round(Number(value) * 100);
    return minor > 0 ? (minor / 100).toFixed(2) : null;
  }

  function relistPriceOptions(minor) {
    return [
      { label: "Same", minor },
      ...RELIST_PRICE_STEPS.map((step) => ({
        label: `−${step} %`,
        minor: Math.max(1, Math.round((minor * (100 - step)) / 100)),
      })),
    ];
  }

  function relistProblem(code) {
    switch (code) {
      case "challenge":
        return "Vinted asked for a security check. Complete it in this tab, then retry.";
      case "session":
        return "Sign in to Vinted in this browser with the linked account, then retry.";
      case "rate_limited":
        return "Vinted is rate limiting this account. Retry later.";
      case "denied":
        return "Vinted declined the request. Retry later.";
      case "rejected":
        return "Vinted rejected the listing data.";
      case "not_relistable":
        return "The listing can no longer be relisted. It may have sold, been reserved or changed.";
      case "network":
        return "Vinted did not answer. Keep this tab open, then retry.";
      case "uncertain":
        return "Vinted may already have created the listing. Retry checks your listings before uploading again.";
      case "account_changed":
        return "This relist belongs to a different linked Vinted account.";
      default:
        return "The relist did not finish. Retry.";
    }
  }

  // What the dialog shows once the background script answered.
  function relistOutcome(response) {
    const job = response?.ok ? response.job : null;
    if (job?.stage === "completed") {
      return {
        kind: "done",
        newItemId: job.newItemId ? String(job.newItemId) : "",
        text: "Relisted. The new listing is live on Vinted.",
      };
    }
    if (job?.stage === "snapshotted" || job?.stage === "deleted") {
      const deleted = job.stage === "deleted";
      return {
        kind: "open",
        jobId: job.id,
        deleted,
        text: `${
          deleted
            ? "The listing was deleted but not uploaded again yet. It stays saved in Vintrack."
            : "Nothing was deleted."
        } ${relistProblem(job.errorCode)}`,
      };
    }
    return {
      kind: "failed",
      text:
        (response && !response.ok && response.error) ||
        "The relist did not answer. Open Your Listings in Vintrack to see its state.",
    };
  }

  globalThis.VintrackInline = {
    sameVintedSite,
    wardrobeMemberId,
    listingTitle,
    mentionsSeller,
    parseRelistPrice,
    relistPriceOptions,
    relistOutcome,
    parsePriceMinor,
    formatMinor,
    listingText,
    findKeyword,
    normalizeSeen,
    rememberVisit,
    buildIndexMaps,
    cardModel,
    panelModel,
    selectToasts,
  };

  // ---- Page integration ---------------------------------------------------

  const storage = extensionApi?.storage?.local;
  if (
    typeof document === "undefined" ||
    !shared ||
    !storage ||
    !companion.isVintedHost(window.location.hostname)
  ) {
    return;
  }

  const state = {
    ready: false,
    mode: "inline",
    settings: shared.normalizeSettings(null),
    seen: {},
    maps: null,
    relist: null,
    visit: null,
  };
  let renderTimer = null;
  let indexRequest = null;
  let indexNextAt = 0;
  let toastHost = null;
  let toastBusy = false;
  let toastNextAt = 0;
  let toastDelay = TOAST_POLL_MS;
  let toastStopped = false;

  function pageLocale() {
    return document.documentElement.lang || undefined;
  }

  function node(tag, className, text) {
    const created = document.createElement(tag);
    if (className) created.className = className;
    if (text !== undefined) created.textContent = text;
    return created;
  }

  function send(message) {
    try {
      return Promise.resolve(extensionApi.runtime.sendMessage(message)).catch(
        () => null,
      );
    } catch {
      // The extension was reloaded; this page keeps its last state.
      return Promise.resolve(null);
    }
  }

  function setFlag(target, name, value) {
    if (value) {
      if (target.getAttribute(name) !== value) target.setAttribute(name, value);
    } else if (target.hasAttribute(name)) {
      target.removeAttribute(name);
    }
  }

  function currentItemId() {
    const match = window.location.pathname.match(
      /^\/items\/([1-9]\d*)(?:-|\/|$)/,
    );
    return match ? match[1] : "";
  }

  // Vinted publishes the listing as schema.org Product data in the document.
  function readProduct(id) {
    const urlPattern = new RegExp(`/items/${id}(?:[-/?#]|$)`);
    for (const script of document.querySelectorAll(
      'script[type="application/ld+json"]',
    )) {
      let data;
      try {
        data = JSON.parse(script.textContent || "");
      } catch {
        continue;
      }
      for (const entry of Array.isArray(data) ? data : [data]) {
        if (
          entry?.["@type"] !== "Product" ||
          !urlPattern.test(String(entry.offers?.url || ""))
        ) {
          continue;
        }
        const price = Math.round(Number(entry.offers.price) * 100);
        const currency = String(entry.offers.priceCurrency || "");
        const image = Array.isArray(entry.image) ? entry.image[0] : entry.image;
        return {
          priceMinor: Number.isSafeInteger(price) && price > 0 ? price : null,
          currency: /^[A-Z]{3}$/.test(currency) ? currency : "",
          name: typeof entry.name === "string" ? entry.name : "",
          image: typeof image === "string" ? image : "",
        };
      }
    }
    return null;
  }

  function context() {
    const active = state.mode === "inline";
    return {
      settings: active ? state.settings : null,
      maps: state.maps,
      seen: state.seen,
      locale: pageLocale(),
    };
  }

  // ---- Listing cards ------------------------------------------------------

  function chipNode(chip) {
    const created = node("span", "vtk-chip", chip.label);
    created.dataset.kind = chip.kind;
    created.title = chip.title;
    return created;
  }

  function decorateCard(link, id, pageContext) {
    const host = link.parentElement;
    if (!host) return;
    const card = link.closest(`[data-testid="product-item-id-${id}"]`) || host;
    const brand = card.querySelector(
      '[data-testid$="--description-title"]',
    )?.textContent;
    const model = cardModel(
      {
        id,
        text: listingText(link.title, brand),
        priceMinor: parsePriceMinor(
          card.querySelector('[data-testid$="--price-text"]')?.textContent,
        ),
      },
      pageContext,
    );
    const signature = JSON.stringify(model);
    let wrap = null;
    for (const child of host.children) {
      if (child.dataset?.vintrackInline === "badges") wrap = child;
    }
    if (
      card.dataset.vtkSignature === signature &&
      Boolean(wrap) === model.chips.length > 0
    ) {
      return;
    }

    card.dataset.vtkSignature = signature;
    setFlag(card, "data-vtk-muted", model.muted ? "true" : "");
    setFlag(card, "data-vtk-highlight", model.highlight ? "true" : "");
    setFlag(card, "data-vtk-seen", model.seen ? "true" : "");
    if (model.chips.length === 0) {
      wrap?.remove();
      return;
    }
    if (!wrap) {
      wrap = node("div", "vtk-badges");
      wrap.dataset.vintrackInline = "badges";
      // Chips sit above Vinted's overlay link; hand clicks back to it.
      wrap.addEventListener("click", (event) => {
        event.preventDefault();
        event.stopPropagation();
        if (event.metaKey || event.ctrlKey || event.shiftKey) {
          window.open(link.href, "_blank", "noopener");
        } else {
          link.click();
        }
      });
      if (window.getComputedStyle(host).position === "static") {
        host.style.position = "relative";
      }
      host.appendChild(wrap);
    }
    wrap.replaceChildren(...model.chips.map(chipNode));
  }

  function decorateCards(pageContext) {
    const links = document.querySelectorAll(
      'a[data-testid^="product-item-id-"][data-testid$="--overlay-link"]',
    );
    for (const link of links) {
      const match = /^product-item-id-([1-9]\d*)--overlay-link$/.exec(
        link.dataset.testid || "",
      );
      if (match) decorateCard(link, match[1], pageContext);
    }
    return links.length;
  }

  // ---- Item page ----------------------------------------------------------

  function recordVisit(id) {
    if (state.visit?.id !== id) {
      state.visit = {
        id,
        previous: state.seen[id] || null,
        openedAt: Math.floor(Date.now() / 1000),
        stored: false,
        priced: false,
        product: null,
      };
    }
    const visit = state.visit;
    if (!visit.product) visit.product = readProduct(id);
    const price = visit.product?.priceMinor ?? null;
    if (!state.settings.seen || (visit.stored && (visit.priced || !price))) {
      return visit;
    }
    visit.stored = true;
    visit.priced = Boolean(price);
    state.seen = rememberVisit(
      state.seen,
      id,
      Math.floor(Date.now() / 1000),
      price,
      visit.product?.currency,
    );
    // Best effort: a failed write only loses this visit.
    Promise.resolve(storage.set({ [shared.seenKey]: state.seen })).catch(
      () => {},
    );
    return visit;
  }

  function panelNode(rows, signature) {
    const panel = node("section", "vtk-panel");
    panel.dataset.vintrackInline = "item-panel";
    panel.dataset.vtkSignature = signature;
    panel.setAttribute("aria-label", "Vintrack insights");
    const header = node("header", "vtk-panel-header");
    header.append(node("span", "vtk-mark", "V"), node("strong", "", "Vintrack insights"));
    panel.appendChild(header);
    for (const row of rows) {
      const line = node("div", "vtk-row");
      line.dataset.kind = row.kind;
      const copy = node("div", "vtk-row-copy");
      copy.append(node("span", "", row.label), node("strong", "", row.value));
      line.appendChild(copy);
      if (row.action) {
        const button = node("button", "vtk-row-action", row.action.label);
        button.type = "button";
        button.addEventListener("click", (event) => {
          event.preventDefault();
          event.stopPropagation();
          void send({
            type: "VINTRACK_COMPANION_OPEN",
            payload: {
              destination: row.action.destination,
              id: String(row.action.id),
            },
          });
        });
        line.appendChild(button);
      }
      panel.appendChild(line);
    }
    return panel;
  }

  function placePanel(target, slot, rows, signature) {
    let panel = null;
    for (const child of target.children) {
      if (child.dataset?.vintrackInline === "item-panel") panel = child;
    }
    if (rows.length === 0) {
      panel?.remove();
      return;
    }
    if (!panel || panel.dataset.vtkSignature !== signature) {
      const next = panelNode(rows, signature);
      if (panel) panel.replaceWith(next);
      panel = next;
    }
    // Sit right below the Relist or "Track price" button when one is present.
    const button =
      target.querySelector(':scope > [data-vintrack-inline="relist-item"]') ||
      target.querySelector(
        `:scope > [data-vintrack-companion-button="${slot}"]`,
      );
    if (button) {
      if (button.nextElementSibling !== panel) button.after(panel);
    } else if (target.firstElementChild !== panel) {
      target.prepend(panel);
    }
  }

  function itemTargets() {
    return [
      [
        document.querySelector(
          '[data-testid="item-desktops-only-container"] #sidebar',
        ) || document.querySelector("main.item-information #sidebar"),
        "item-desktop",
      ],
      [
        document.querySelector('[data-testid="item-mobiles-only-container"]'),
        "item-mobile",
      ],
    ];
  }

  function renderItemPage(pageContext) {
    const id = currentItemId();
    const targets = itemTargets();
    if (!id || !pageContext.settings) {
      if (!id) state.visit = null;
      for (const stray of document.querySelectorAll(
        '[data-vintrack-inline="item-panel"]',
      )) {
        stray.remove();
      }
      return;
    }

    const visit = recordVisit(id);
    const rows = panelModel(
      {
        id,
        previous: visit.previous,
        nowSeconds: visit.openedAt,
        priceMinor: visit.product?.priceMinor ?? null,
        currency: visit.product?.currency || "",
      },
      pageContext,
    );
    const signature = JSON.stringify([id, rows]);
    for (const [target, slot] of targets) {
      if (target) placePanel(target, slot, rows, signature);
    }
  }

  // ---- Relist -------------------------------------------------------------

  const RELIST_JOBS_REFRESH_MS = 60 * 1000;
  const RELIST_PHASES = {
    saving: "Saving the listing and its photos in Vintrack…",
    deleting: "Deleting the listing on Vinted…",
    uploading: "Uploading the listing again…",
  };
  const RELIST_NOTES = [
    "Likes, views and chats do not carry over.",
    "Keep this tab open until the relist finishes.",
    "If the upload stops, the listing stays saved in Vintrack to retry.",
    "Up to 20 relists a day. Relisting often can get an account restricted.",
  ];
  const relistUi = {
    dialog: null,
    progress: null,
    // Listings relisted from this page: old listing id -> new listing id.
    relisted: new Map(),
    jobs: [],
    jobsAt: 0,
    jobsRequest: null,
  };
  // Listings seen in the member's own wardrobe on this page.
  const ownIds = new Set();
  // Vinted's page data describes the listing the document was loaded for.
  const loadedItemId = currentItemId();
  let sellerScan = { id: "", scripts: 0, own: false };

  // The linked account, while its listings on this site may get a button.
  function relistAccount() {
    if (
      state.mode !== "inline" ||
      !state.settings.relist ||
      !state.relist ||
      !sameVintedSite(window.location.hostname, state.relist.domain)
    ) {
      return null;
    }
    return state.relist;
  }

  function httpsUrl(raw) {
    try {
      const parsed = new URL(String(raw || ""), window.location.href);
      return parsed.protocol === "https:" ? parsed.href : "";
    } catch {
      return "";
    }
  }

  function relistMoney(minor, target) {
    if (target.currency) return formatMinor(minor, target.currency, pageLocale());
    // A card only shows the price as text; reuse its currency sign.
    const sign = String(target.priceText || "")
      .replace(/[\d.,'\s]/g, "")
      .slice(0, 4);
    return `${formatMinor(minor, "", pageLocale())}${sign ? ` ${sign}` : ""}`;
  }

  function warnBeforeLeaving(event) {
    event.preventDefault();
    event.returnValue = "";
  }

  function closeRelistDialog() {
    const dialog = relistUi.dialog;
    if (!dialog) return;
    relistUi.dialog = null;
    relistUi.progress = null;
    window.removeEventListener("beforeunload", warnBeforeLeaving);
    dialog.close?.();
    dialog.remove();
    scheduleRender(0);
  }

  // target: { id, title, meta, image, priceMinor, currency, priceText }.
  // With `job` the dialog continues that unfinished relist right away.
  function openRelistDialog(target, job) {
    if (relistUi.dialog) return;
    const dialog = node("dialog", "vtk-dialog");
    dialog.dataset.vintrackInline = "relist-dialog";
    dialog.setAttribute("aria-label", "Relist listing");
    relistUi.dialog = dialog;
    let running = false;
    let outcome = null;

    const header = node("header", "vtk-dialog-header");
    header.append(
      node("span", "vtk-mark", "V"),
      node("strong", "", "Relist listing"),
    );
    const intro = node(
      "p",
      "vtk-dialog-intro",
      "This tab deletes the listing and uploads it again, so it shows up among the newest listings.",
    );

    const summary = node("div", "vtk-dialog-listing");
    const image = httpsUrl(target.image);
    if (image) {
      const thumb = node("img", "vtk-dialog-thumb");
      thumb.alt = "";
      thumb.src = image;
      thumb.addEventListener("error", () => thumb.remove(), { once: true });
      summary.appendChild(thumb);
    }
    const summaryCopy = node("div", "vtk-dialog-listing-copy");
    summaryCopy.appendChild(
      node("strong", "", target.title || `Listing ${target.id}`),
    );
    if (target.meta) summaryCopy.appendChild(node("span", "", target.meta));
    const priceLine = node("span", "vtk-dialog-price");
    summaryCopy.appendChild(priceLine);
    summary.appendChild(summaryCopy);

    const hasPrice =
      !job && Number.isSafeInteger(target.priceMinor) && target.priceMinor > 0;
    const form = node("div", "vtk-dialog-form");
    const input = node("input", "vtk-dialog-input");
    const steps = node("div", "vtk-dialog-steps");
    const invalid = node(
      "p",
      "vtk-dialog-invalid",
      "Enter a price above zero with at most two decimals",
    );
    invalid.hidden = true;
    if (hasPrice) {
      const label = node("label", "vtk-dialog-label", "New price");
      input.type = "text";
      input.inputMode = "decimal";
      input.autocomplete = "off";
      input.value = (target.priceMinor / 100).toFixed(2);
      input.setAttribute("aria-label", "New price");
      steps.setAttribute("role", "group");
      steps.setAttribute("aria-label", "Price change");
      for (const option of relistPriceOptions(target.priceMinor)) {
        const step = node("button", "vtk-dialog-step", option.label);
        step.type = "button";
        step.dataset.minor = String(option.minor);
        step.addEventListener("click", () => {
          input.value = (option.minor / 100).toFixed(2);
          syncPrice();
        });
        steps.appendChild(step);
      }
      input.addEventListener("input", () => syncPrice());
      form.append(label, input, steps, invalid);
    }

    const notes = node("ul", "vtk-dialog-notes");
    for (const note of RELIST_NOTES) notes.appendChild(node("li", "", note));

    const status = node("p", "vtk-dialog-status");
    status.setAttribute("role", "status");
    status.hidden = true;

    const footer = node("footer", "vtk-dialog-footer");
    const cancel = node("button", "vtk-dialog-button", "Cancel");
    cancel.type = "button";
    const discard = node("button", "vtk-dialog-button", "Discard");
    discard.type = "button";
    discard.hidden = true;
    const confirm = node(
      "button",
      "vtk-dialog-button vtk-dialog-primary",
      "Delete and relist",
    );
    confirm.type = "button";
    footer.append(cancel, discard, confirm);

    // The price sent to Vintrack; undefined keeps the current one.
    function chosenPrice() {
      if (!hasPrice) return { valid: true, price: undefined, minor: 0 };
      const parsed = parseRelistPrice(input.value);
      if (parsed === null) return { valid: false };
      const minor = Math.round(Number(parsed) * 100);
      return {
        valid: true,
        minor,
        price: minor === target.priceMinor ? undefined : parsed,
      };
    }

    function syncPrice() {
      const choice = chosenPrice();
      const original = hasPrice
        ? relistMoney(target.priceMinor, target)
        : target.priceText || "";
      priceLine.textContent =
        choice.valid && choice.price
          ? `${original} → ${relistMoney(choice.minor, target)}`
          : original;
      priceLine.hidden = !priceLine.textContent;
      if (!hasPrice || running || outcome) return;
      invalid.hidden = choice.valid || input.value.trim() === "";
      setFlag(input, "aria-invalid", choice.valid ? "" : "true");
      confirm.disabled = !choice.valid;
      confirm.textContent =
        choice.valid && choice.price
          ? `Relist for ${relistMoney(choice.minor, target)}`
          : "Delete and relist";
      for (const step of steps.children) {
        step.setAttribute(
          "aria-pressed",
          String(choice.valid && String(choice.minor) === step.dataset.minor),
        );
      }
    }

    function showPhase(phase) {
      status.textContent = RELIST_PHASES[phase] || RELIST_PHASES.saving;
    }

    function showOutcome(next) {
      running = false;
      outcome = next;
      relistUi.progress = null;
      relistUi.jobsAt = 0;
      window.removeEventListener("beforeunload", warnBeforeLeaving);
      dialog.dataset.state = next.kind;
      status.textContent = next.text;
      cancel.disabled = false;
      cancel.textContent = "Close";
      discard.hidden = !(next.kind === "open" && !next.deleted);
      discard.disabled = false;
      confirm.disabled = false;
      confirm.hidden = next.kind === "failed" || (next.kind === "done" && !next.newItemId);
      confirm.textContent = next.kind === "done" ? "Open new listing" : "Retry";
      if (next.kind === "done" && next.newItemId) {
        relistUi.relisted.set(target.id, next.newItemId);
      }
      (confirm.hidden ? cancel : confirm).focus();
    }

    async function run(payload, firstPhase) {
      running = true;
      outcome = null;
      dialog.dataset.state = "running";
      form.hidden = true;
      notes.hidden = true;
      intro.hidden = true;
      status.hidden = false;
      discard.hidden = true;
      cancel.disabled = true;
      confirm.disabled = true;
      confirm.hidden = false;
      confirm.textContent = "Relisting…";
      showPhase(firstPhase);
      relistUi.progress = showPhase;
      // Leaving between the delete and the upload would stop the relist.
      window.addEventListener("beforeunload", warnBeforeLeaving);
      const response = await send({ type: "VINTRACK_INLINE_RELIST", payload });
      if (relistUi.dialog === dialog) showOutcome(relistOutcome(response));
    }

    function finish() {
      const newId = outcome?.kind === "done" ? outcome.newItemId : "";
      closeRelistDialog();
      // The page of a relisted listing shows a listing that is gone.
      if (newId && currentItemId() === target.id) {
        window.location.assign(`/items/${newId}`);
      }
    }

    // A relist acts on the account: only a real click may start or drop one.
    confirm.addEventListener("click", (event) => {
      if (running || !event.isTrusted) return;
      if (outcome?.kind === "done") {
        closeRelistDialog();
        window.location.assign(`/items/${outcome.newItemId}`);
      } else if (outcome?.kind === "open") {
        void run({ jobId: outcome.jobId }, outcome.deleted ? "uploading" : "deleting");
      } else {
        const choice = chosenPrice();
        if (!choice.valid) return;
        void run(
          {
            itemId: Number(target.id),
            ...(choice.price ? { price: choice.price } : {}),
          },
          "saving",
        );
      }
    });
    discard.addEventListener("click", async (event) => {
      if (running || !event.isTrusted || outcome?.kind !== "open") return;
      discard.disabled = true;
      confirm.disabled = true;
      const response = await send({
        type: "VINTRACK_INLINE_RELIST_DISCARD",
        payload: { jobId: outcome.jobId },
      });
      relistUi.jobsAt = 0;
      if (response?.ok) {
        closeRelistDialog();
      } else if (relistUi.dialog === dialog) {
        status.textContent =
          response?.error || "The relist could not be discarded.";
        discard.disabled = false;
        confirm.disabled = false;
      }
    });
    cancel.addEventListener("click", () => {
      if (!running) finish();
    });
    // Escape closes the dialog, except while a relist is running.
    dialog.addEventListener("cancel", (event) => {
      event.preventDefault();
      if (!running) finish();
    });

    // A second Escape closes a dialog without asking; a running relist keeps
    // its dialog, so its result is never lost.
    dialog.addEventListener("close", () => {
      if (relistUi.dialog !== dialog) return;
      if (running && typeof dialog.showModal === "function") dialog.showModal();
      else finish();
    });

    dialog.append(header, intro, summary, form, notes, status, footer);
    (document.body || document.documentElement).appendChild(dialog);
    syncPrice();
    if (typeof dialog.showModal === "function") dialog.showModal();
    else dialog.setAttribute("open", "");
    if (job) {
      void run({ jobId: job.id }, job.stage === "deleted" ? "uploading" : "deleting");
    } else {
      (hasPrice ? input : confirm).focus();
    }
  }

  function cardTarget(link, id) {
    const card =
      link.closest(`[data-testid="product-item-id-${id}"]`) ||
      link.parentElement;
    const priceText = (
      card?.querySelector('[data-testid$="--price-text"]')?.textContent || ""
    ).trim();
    const image = card?.querySelector("img");
    return {
      id,
      title: listingTitle(link.title),
      meta: [
        card?.querySelector('[data-testid$="--description-title"]')
          ?.textContent,
        card?.querySelector('[data-testid$="--description-subtitle"]')
          ?.textContent,
      ]
        .map((text) => String(text || "").trim())
        .filter(Boolean)
        .join(" · "),
      image: image?.currentSrc || image?.src || "",
      priceMinor: parsePriceMinor(priceText),
      currency: "",
      priceText,
    };
  }

  // Adds a Relist button to every card of the member's own wardrobe.
  function decorateRelistCards(account) {
    const own =
      Boolean(account) &&
      wardrobeMemberId(window.location.pathname) === account.accountId;
    if (!own) {
      for (const stray of document.querySelectorAll(
        '[data-vintrack-inline="relist-card"]',
      )) {
        stray.remove();
      }
      return false;
    }
    for (const link of document.querySelectorAll(
      'a[data-testid^="product-item-id-"][data-testid$="--overlay-link"]',
    )) {
      const match = /^product-item-id-([1-9]\d*)--overlay-link$/.exec(
        link.dataset.testid || "",
      );
      const host = link.parentElement;
      if (!match || !host) continue;
      const id = match[1];
      if (ownIds.size < 5000) ownIds.add(id);
      const newId = relistUi.relisted.get(id) || "";
      let control = null;
      for (const child of host.children) {
        if (child.dataset?.vintrackInline === "relist-card") control = child;
      }
      if (control && (control.dataset.vtkRelisted || "") === newId) continue;
      control?.remove();
      if (newId) {
        control = node("a", "vtk-relist-card", "Relisted · open new");
        control.href = `/items/${newId}`;
      } else {
        control = node("button", "vtk-relist-card", "Relist");
        control.type = "button";
        control.title = "Delete this listing and upload it again with Vintrack";
        control.addEventListener("click", (event) => {
          event.preventDefault();
          event.stopPropagation();
          if (event.isTrusted) openRelistDialog(cardTarget(link, id));
        });
      }
      control.dataset.vintrackInline = "relist-card";
      control.dataset.vtkRelisted = newId;
      if (window.getComputedStyle(host).position === "static") {
        host.style.position = "relative";
      }
      host.appendChild(control);
    }
    return true;
  }

  function ownsOpenItem(id, account) {
    if (ownIds.has(id)) return true;
    // Vinted offers "Edit listing" only to the seller.
    if (document.querySelector(`a[href*="/items/${id}/edit"]`)) return true;
    if (id !== loadedItemId) return false;
    const scripts = document.scripts;
    if (
      sellerScan.id !== id ||
      (!sellerScan.own && sellerScan.scripts !== scripts.length)
    ) {
      let own = false;
      for (const script of scripts) {
        if (!script.src && mentionsSeller(script.textContent, account.accountId)) {
          own = true;
          break;
        }
      }
      sellerScan = { id, scripts: scripts.length, own };
    }
    return sellerScan.own;
  }

  // Adds a Relist button to the page of one of the member's own listings.
  function renderRelistItem(account) {
    const id = currentItemId();
    const show =
      Boolean(account && id) &&
      !relistUi.relisted.has(id) &&
      ownsOpenItem(id, account);
    if (!show) {
      for (const stray of document.querySelectorAll(
        '[data-vintrack-inline="relist-item"]',
      )) {
        stray.remove();
      }
      return;
    }
    for (const [target, slot] of itemTargets()) {
      if (!target) continue;
      let button = null;
      for (const child of target.children) {
        if (child.dataset?.vintrackInline === "relist-item") button = child;
      }
      if (!button) {
        button = node("button", "vtk-relist-item", "↻ Relist with Vintrack");
        button.type = "button";
        button.dataset.vintrackInline = "relist-item";
        button.addEventListener("click", (event) => {
          event.preventDefault();
          event.stopPropagation();
          if (!event.isTrusted) return;
          const product = readProduct(id);
          openRelistDialog({
            id,
            title:
              product?.name ||
              (document.querySelector("h1")?.textContent || "").trim(),
            meta: "",
            image: product?.image || "",
            priceMinor: product?.priceMinor ?? null,
            currency: product?.currency || "",
            priceText: "",
          });
        });
      }
      const anchor = target.querySelector(
        `:scope > [data-vintrack-companion-button="${slot}"]`,
      );
      if (anchor) {
        if (anchor.nextElementSibling !== button) anchor.after(button);
      } else if (target.firstElementChild !== button) {
        target.prepend(button);
      }
    }
  }

  // Relists that stopped halfway, shown in the member's own wardrobe.
  function renderRelistJobs(ownWardrobe) {
    let card = document.querySelector('[data-vintrack-inline="relist-jobs"]');
    if (!ownWardrobe) {
      card?.remove();
      return;
    }
    if (
      !relistUi.jobsRequest &&
      !relistUi.dialog &&
      document.visibilityState === "visible" &&
      Date.now() - relistUi.jobsAt > RELIST_JOBS_REFRESH_MS
    ) {
      relistUi.jobsAt = Date.now();
      relistUi.jobsRequest = send({ type: "VINTRACK_INLINE_RELIST_JOBS" })
        .then((response) => {
          relistUi.jobs =
            response?.ok && Array.isArray(response.jobs) ? response.jobs : [];
          scheduleRender(0);
        })
        .finally(() => {
          relistUi.jobsRequest = null;
        });
    }
    const jobs = relistUi.dialog ? [] : relistUi.jobs;
    if (jobs.length === 0) {
      card?.remove();
      return;
    }
    const signature = JSON.stringify(jobs);
    if (card?.dataset.vtkSignature === signature) return;
    const next = node("section", "vtk-relist-jobs");
    next.dataset.vintrackInline = "relist-jobs";
    next.dataset.vtkSignature = signature;
    next.setAttribute("aria-label", "Unfinished relists");
    const header = node("header", "vtk-panel-header");
    header.append(
      node("span", "vtk-mark", "V"),
      node("strong", "", "Unfinished relists"),
    );
    next.appendChild(header);
    for (const job of jobs) {
      const deleted = job.stage === "deleted";
      const row = node("div", "vtk-relist-job");
      const copy = node("div", "vtk-row-copy");
      copy.append(
        node("strong", "", job.title || `Listing ${job.sourceItemId}`),
        node(
          "span",
          "",
          job.running
            ? "Running…"
            : `${
                deleted
                  ? "Deleted on Vinted, not uploaded again yet."
                  : "Still live on Vinted."
              } ${relistProblem(job.errorCode)}`,
        ),
      );
      const retry = node("button", "vtk-row-action", "Retry");
      retry.type = "button";
      retry.disabled = job.running;
      retry.addEventListener("click", (event) => {
        // Retrying continues right away, without another confirmation.
        if (!event.isTrusted) return;
        openRelistDialog(
          { id: String(job.sourceItemId), title: job.title },
          job,
        );
        scheduleRender(0);
      });
      row.append(copy, retry);
      next.appendChild(row);
    }
    if (card) card.replaceWith(next);
    else (document.body || document.documentElement).appendChild(next);
  }

  function renderRelist() {
    const account = relistAccount();
    renderRelistJobs(decorateRelistCards(account));
    renderRelistItem(account);
  }

  extensionApi.runtime.onMessage?.addListener((message) => {
    if (message?.type === "VINTRACK_INLINE_RELIST_PROGRESS") {
      relistUi.progress?.(message.payload?.phase);
    }
  });

  // ---- Vintrack index -----------------------------------------------------

  function refreshIndex() {
    if (
      indexRequest ||
      document.visibilityState !== "visible" ||
      Date.now() < indexNextAt
    ) {
      return;
    }
    indexNextAt = Date.now() + INDEX_REFRESH_MS;
    indexRequest = send({ type: "VINTRACK_INLINE_INDEX" })
      .then((response) => {
        if (response?.ok && response.index) {
          state.maps = buildIndexMaps(response.index);
          state.relist = response.index.relist || null;
          scheduleRender(0);
        } else if (response?.ok && response.configured === false) {
          state.maps = null;
          state.relist = null;
          indexNextAt = Date.now() + INDEX_UNLINKED_RETRY_MS;
          scheduleRender(0);
        } else {
          indexNextAt = Date.now() + INDEX_RETRY_MS;
        }
      })
      .finally(() => {
        indexRequest = null;
      });
  }

  // ---- Live find toasts ---------------------------------------------------

  function dismissToast(toast) {
    window.clearTimeout(toast.vtkTimer);
    toast.remove();
    if (toastHost && toastHost.childElementCount === 0) {
      toastHost.remove();
      toastHost = null;
    }
  }

  function armToast(toast, delay) {
    window.clearTimeout(toast.vtkTimer);
    toast.vtkTimer = window.setTimeout(() => dismissToast(toast), delay);
  }

  function showToast(item) {
    const href = companion.safeVintedUrl(item.url);
    if (!href) return;
    if (!toastHost || !toastHost.isConnected) {
      toastHost = node("div", "vtk-toasts");
      toastHost.dataset.vintrackInline = "toasts";
      toastHost.setAttribute("role", "status");
      (document.body || document.documentElement).appendChild(toastHost);
    }

    const toast = node("div", "vtk-toast");
    const link = node("a", "vtk-toast-link");
    link.href = href;
    link.target = "_blank";
    link.rel = "noopener noreferrer";
    let imageUrl = "";
    try {
      const parsed = new URL(String(item.image_url || ""));
      if (parsed.protocol === "https:") imageUrl = parsed.href;
    } catch {
      // No usable image; the placeholder below is shown instead.
    }
    if (imageUrl) {
      const image = node("img", "vtk-toast-thumb");
      image.alt = "";
      image.src = imageUrl;
      image.addEventListener("error", () => image.remove(), { once: true });
      link.appendChild(image);
    }
    const copy = node("span", "vtk-toast-copy");
    copy.append(
      node("small", "", `New find · ${item.monitor_name || "Vintrack"}`),
      node("strong", "", item.title || `Vinted item ${item.id}`),
      node("span", "", item.total_price || item.price || ""),
    );
    link.appendChild(copy);
    link.addEventListener("click", () => dismissToast(toast));

    const close = node("button", "vtk-toast-close", "×");
    close.type = "button";
    close.setAttribute("aria-label", "Dismiss");
    close.addEventListener("click", () => dismissToast(toast));

    toast.append(link, close);
    toast.addEventListener("mouseenter", () =>
      window.clearTimeout(toast.vtkTimer),
    );
    toast.addEventListener("mouseleave", () => armToast(toast, 4000));
    toastHost.appendChild(toast);
    armToast(toast, TOAST_VISIBLE_MS);
  }

  function clearToasts() {
    if (!toastHost) return;
    for (const toast of [...toastHost.children]) dismissToast(toast);
  }

  async function pollToasts() {
    if (
      toastBusy ||
      toastStopped ||
      state.mode !== "inline" ||
      !state.settings.toasts ||
      document.visibilityState !== "visible" ||
      Date.now() < toastNextAt
    ) {
      return;
    }
    toastBusy = true;
    try {
      const response = await send({ type: "VINTRACK_INLINE_FEED" });
      if (!response?.ok) {
        // An unlinked browser or a disabled feed will not recover on its own.
        if (response?.status === 401 || response?.status === 403) {
          toastStopped = true;
        }
        toastDelay = Math.min(toastDelay * 2, TOAST_MAX_BACKOFF_MS);
        return;
      }
      toastDelay = TOAST_POLL_MS;
      if (response.configured === false) {
        toastStopped = true;
        return;
      }
      const stored = await storage.get(TOAST_CURSOR_KEY);
      const cursor = Number(stored?.[TOAST_CURSOR_KEY]) || 0;
      const selection = selectToasts(response.items, cursor, Date.now());
      if (selection.cursor !== cursor) {
        await storage.set({ [TOAST_CURSOR_KEY]: selection.cursor });
      }
      const openItem = currentItemId();
      for (const item of selection.toasts) {
        if (String(item.id) !== openItem) showToast(item);
      }
    } catch {
      toastDelay = Math.min(toastDelay * 2, TOAST_MAX_BACKOFF_MS);
    } finally {
      toastBusy = false;
      toastNextAt = Date.now() + toastDelay;
    }
  }

  // ---- Lifecycle ----------------------------------------------------------

  function render() {
    if (!state.ready) return;
    const pageContext = context();
    const cards = decorateCards(pageContext);
    // Before the insights panel, which sits below the Relist button.
    renderRelist();
    renderItemPage(pageContext);
    const settings = pageContext.settings;
    if (
      settings &&
      (((settings.badges || settings.itemPanel) &&
        (cards > 0 || currentItemId())) ||
        // The index names the account whose listings get a Relist button.
        (settings.relist &&
          (currentItemId() || wardrobeMemberId(window.location.pathname))))
    ) {
      refreshIndex();
    }
    if (!pageContext.settings?.toasts) clearToasts();
  }

  function scheduleRender(delay = 200) {
    if (renderTimer) return;
    renderTimer = window.setTimeout(() => {
      renderTimer = null;
      render();
    }, delay);
  }

  function start() {
    if (state.ready) return;
    state.ready = true;
    new MutationObserver(() => scheduleRender()).observe(
      document.documentElement,
      { childList: true, subtree: true },
    );
    window.addEventListener("popstate", () => scheduleRender());
    document.addEventListener("visibilitychange", () => {
      scheduleRender();
      void pollToasts();
    });
    window.setInterval(() => scheduleRender(), INDEX_REFRESH_MS);
    window.setInterval(() => void pollToasts(), 5000);
    scheduleRender(0);
    void pollToasts();
  }

  extensionApi.storage.onChanged?.addListener((changes, areaName) => {
    if (areaName !== "local") return;
    if (changes[MODE_KEY]) {
      state.mode = changes[MODE_KEY].newValue === "popup" ? "popup" : "inline";
    }
    if (changes[shared.settingsKey]) {
      state.settings = shared.normalizeSettings(
        changes[shared.settingsKey].newValue,
      );
      toastStopped = false;
    }
    if (changes[shared.seenKey]) {
      state.seen = normalizeSeen(changes[shared.seenKey].newValue);
    }
    if (changes[MODE_KEY] || changes[shared.settingsKey] || changes[shared.seenKey]) {
      scheduleRender(0);
    }
  });

  Promise.resolve(
    storage.get([MODE_KEY, shared.settingsKey, shared.seenKey]),
  )
    .catch(() => ({}))
    .then((stored) => {
      state.mode = stored?.[MODE_KEY] === "popup" ? "popup" : "inline";
      state.settings = shared.normalizeSettings(stored?.[shared.settingsKey]);
      state.seen = normalizeSeen(stored?.[shared.seenKey]);

      // Vinted hydrates its server-rendered markup; wait for that to settle
      // before adding nodes, but do not hang on slow subresources.
      if (document.readyState === "complete") {
        window.setTimeout(start, 300);
        return;
      }
      window.addEventListener("load", () => window.setTimeout(start, 300), {
        once: true,
      });
      const afterParse = () => window.setTimeout(start, 1500);
      if (document.readyState === "loading") {
        document.addEventListener("DOMContentLoaded", afterParse, { once: true });
      } else {
        afterParse();
      }
    });
})();
