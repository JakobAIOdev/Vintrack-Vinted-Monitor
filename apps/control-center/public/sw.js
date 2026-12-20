// Vintrack service worker.
// It makes the dashboard installable as an app. It does not cache pages or
// API responses: listings are live data and must never be served stale.

self.addEventListener("install", () => {
    self.skipWaiting();
});

self.addEventListener("activate", (event) => {
    event.waitUntil(self.clients.claim());
});
