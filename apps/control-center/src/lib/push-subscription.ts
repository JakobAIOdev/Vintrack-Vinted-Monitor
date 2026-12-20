// Validation for browser push subscriptions. The worker repeats the endpoint
// allowlist before every send; checking here keeps bad rows out entirely.

export const MAX_PUSH_DEVICES = 5;

const MAX_ENDPOINT_LENGTH = 2048;

export type PushSubscriptionInput = {
    endpoint: string;
    p256dh: string;
    auth: string;
};

// Only the push services browsers actually use. The endpoint comes from the
// member's browser, so anything else could point the worker at internal hosts.
export function isAllowedPushEndpoint(raw: string) {
    let url: URL;
    try {
        url = new URL(raw);
    } catch {
        return false;
    }
    if (url.protocol !== "https:" || url.username || url.password) return false;
    if (url.port && url.port !== "443") return false;
    const host = url.hostname.toLowerCase();
    return (
        host === "fcm.googleapis.com" ||
        host === "updates.push.services.mozilla.com" ||
        host === "push.apple.com" ||
        host.endsWith(".push.apple.com") ||
        host.endsWith(".notify.windows.com")
    );
}

function base64UrlBytes(value: unknown) {
    if (typeof value !== "string" || !/^[A-Za-z0-9_-]+={0,2}$/.test(value)) {
        return null;
    }
    return Uint8Array.from(
        atob(value.replace(/=+$/, "").replace(/-/g, "+").replace(/_/g, "/")),
        (char) => char.charCodeAt(0),
    );
}

function isUncompressedP256Point(bytes: Uint8Array | null) {
    return bytes !== null && bytes.length === 65 && bytes[0] === 0x04;
}

// Accepts the JSON a PushSubscription serializes to.
export function parsePushSubscription(
    input: unknown,
): PushSubscriptionInput | null {
    if (!input || typeof input !== "object") return null;
    const { endpoint, keys } = input as {
        endpoint?: unknown;
        keys?: { p256dh?: unknown; auth?: unknown };
    };
    if (
        typeof endpoint !== "string" ||
        endpoint.length > MAX_ENDPOINT_LENGTH ||
        !isAllowedPushEndpoint(endpoint)
    ) {
        return null;
    }
    if (!keys || typeof keys !== "object") return null;
    const p256dh = base64UrlBytes(keys.p256dh);
    const auth = base64UrlBytes(keys.auth);
    if (!isUncompressedP256Point(p256dh) || auth?.length !== 16) return null;
    return {
        endpoint,
        p256dh: keys.p256dh as string,
        auth: keys.auth as string,
    };
}

export function isValidVapidPublicKey(value: string | undefined | null) {
    return Boolean(value) && isUncompressedP256Point(base64UrlBytes(value));
}

// A short name so members can tell their devices apart.
export function pushDeviceLabel(userAgent: string | null) {
    const agent = userAgent ?? "";
    if (/iPhone/i.test(agent)) return "iPhone";
    if (/iPad/i.test(agent)) return "iPad";
    if (/Android/i.test(agent)) return "Android";
    if (/Macintosh|Mac OS X/i.test(agent)) return "Mac";
    if (/Windows/i.test(agent)) return "Windows";
    if (/Linux/i.test(agent)) return "Linux";
    return "Browser";
}
