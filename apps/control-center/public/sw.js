// Vintrack service worker.
// It makes the dashboard installable and shows push notifications. It does not
// cache pages or API responses: listings are live data and must never be
// served stale.

const VINTED_HOST =
    /^(www\.)?vinted\.(at|be|co\.uk|com|cz|de|dk|ee|es|fi|fr|gr|hr|hu|ie|it|lt|lu|lv|nl|pl|pt|ro|se|si|sk)$/;

self.addEventListener("install", () => {
    self.skipWaiting();
});

self.addEventListener("activate", (event) => {
    event.waitUntil(self.clients.claim());
});

function safeUrl(raw) {
    try {
        const url = new URL(raw || "/feed", self.location.origin);
        if (url.origin === self.location.origin) return url.href;
        if (url.protocol === "https:" && VINTED_HOST.test(url.hostname)) {
            return url.href;
        }
    } catch {
        // Fall through to the live feed.
    }
    return new URL("/feed", self.location.origin).href;
}

self.addEventListener("push", (event) => {
    let message = {};
    try {
        message = event.data ? event.data.json() : {};
    } catch {
        message = { body: event.data ? event.data.text() : "" };
    }

    const options = {
        body: message.body || "",
        icon: "/icons/icon-192.png",
        badge: "/icons/icon-192.png",
        data: { url: safeUrl(message.url) },
    };
    if (message.tag) options.tag = message.tag;
    if (typeof message.image === "string" && message.image.startsWith("https://")) {
        options.image = message.image;
    }
    event.waitUntil(
        self.registration.showNotification(message.title || "Vintrack", options),
    );
});

self.addEventListener("notificationclick", (event) => {
    event.notification.close();
    const url = safeUrl(event.notification.data && event.notification.data.url);
    const sameOrigin = new URL(url).origin === self.location.origin;

    event.waitUntil(
        (async () => {
            if (sameOrigin) {
                const windows = await self.clients.matchAll({
                    type: "window",
                    includeUncontrolled: true,
                });
                for (const client of windows) {
                    if ("focus" in client) {
                        await client.focus();
                        if ("navigate" in client) await client.navigate(url);
                        return;
                    }
                }
            }
            // Vinted links open outside the app, where the Vinted app or
            // browser can take over.
            await self.clients.openWindow(url);
        })(),
    );
});
