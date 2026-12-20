"use client";

// Browser-side helpers for app installation and push subscriptions.

export type PushDevice = { endpoint: string; label: string; createdAt: string };

export type PushServerState = {
    configured: boolean;
    publicKey: string | null;
    devices: PushDevice[];
};

export type PushSupport = "supported" | "needs-install" | "unsupported";

type InstallPromptEvent = Event & {
    prompt: () => Promise<void>;
    userChoice: Promise<{ outcome: "accepted" | "dismissed" }>;
};

declare global {
    interface Window {
        __vintrackInstallPrompt?: InstallPromptEvent | null;
    }
}

export const INSTALL_PROMPT_EVENT = "vintrack:install-prompt";
export const PUSH_DEVICES_EVENT = "vintrack:push-devices";

export function isIOS() {
    if (typeof navigator === "undefined") return false;
    return (
        /iPhone|iPad|iPod/.test(navigator.userAgent) ||
        // iPadOS reports itself as a Mac with touch.
        (navigator.platform === "MacIntel" && navigator.maxTouchPoints > 1)
    );
}

export function isStandalone() {
    if (typeof window === "undefined") return false;
    return (
        window.matchMedia("(display-mode: standalone)").matches ||
        (navigator as Navigator & { standalone?: boolean }).standalone === true
    );
}

export function pushSupport(): PushSupport {
    if (typeof window === "undefined") return "unsupported";
    const supported =
        "serviceWorker" in navigator &&
        "PushManager" in window &&
        "Notification" in window;
    // iOS offers push only to apps added to the Home Screen.
    if (isIOS() && !isStandalone()) return "needs-install";
    return supported ? "supported" : "unsupported";
}

export function captureInstallPrompt() {
    window.addEventListener("beforeinstallprompt", (event) => {
        event.preventDefault();
        window.__vintrackInstallPrompt = event as InstallPromptEvent;
        window.dispatchEvent(new Event(INSTALL_PROMPT_EVENT));
    });
    window.addEventListener("appinstalled", () => {
        window.__vintrackInstallPrompt = null;
        window.dispatchEvent(new Event(INSTALL_PROMPT_EVENT));
    });
}

export async function promptInstall() {
    const event = window.__vintrackInstallPrompt;
    if (!event) return false;
    window.__vintrackInstallPrompt = null;
    await event.prompt();
    const choice = await event.userChoice;
    window.dispatchEvent(new Event(INSTALL_PROMPT_EVENT));
    return choice.outcome === "accepted";
}

function keyBytes(base64Url: string) {
    const base64 = base64Url.replace(/-/g, "+").replace(/_/g, "/");
    const padded = base64 + "=".repeat((4 - (base64.length % 4)) % 4);
    return Uint8Array.from(atob(padded), (char) => char.charCodeAt(0));
}

function sameKey(current: ArrayBuffer | null, expected: Uint8Array) {
    if (!current) return false;
    const bytes = new Uint8Array(current);
    return (
        bytes.length === expected.length &&
        bytes.every((value, index) => value === expected[index])
    );
}

async function readError(response: Response, fallback: string) {
    try {
        const data = (await response.json()) as { error?: string };
        return data.error || fallback;
    } catch {
        return fallback;
    }
}

export async function fetchPushState(): Promise<PushServerState> {
    const response = await fetch("/api/push/subscription", {
        cache: "no-store",
    });
    if (!response.ok) throw new Error("Could not load push settings");
    return (await response.json()) as PushServerState;
}

export async function currentSubscription() {
    if (pushSupport() !== "supported") return null;
    const registration = await navigator.serviceWorker.ready;
    return registration.pushManager.getSubscription();
}

function announce(devices: PushDevice[]) {
    window.dispatchEvent(
        new CustomEvent(PUSH_DEVICES_EVENT, { detail: devices.length }),
    );
}

async function saveSubscription(subscription: PushSubscription) {
    const response = await fetch("/api/push/subscription", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ subscription: subscription.toJSON() }),
    });
    if (!response.ok) {
        throw new Error(
            await readError(response, "Could not turn on push notifications"),
        );
    }
    const { devices } = (await response.json()) as { devices: PushDevice[] };
    announce(devices);
    return devices;
}

export async function subscribeThisDevice(publicKey: string) {
    const permission = await Notification.requestPermission();
    if (permission !== "granted") {
        throw new Error(
            permission === "denied"
                ? "Notifications are blocked. Allow them for Vintrack in your settings."
                : "Notifications were not allowed.",
        );
    }
    const registration = await navigator.serviceWorker.ready;
    const applicationServerKey = keyBytes(publicKey);
    let subscription = await registration.pushManager.getSubscription();
    if (
        subscription &&
        !sameKey(
            subscription.options.applicationServerKey,
            applicationServerKey,
        )
    ) {
        // Subscribed with an older server key: those pushes would be rejected.
        await subscription.unsubscribe();
        subscription = null;
    }
    subscription ??= await registration.pushManager.subscribe({
        userVisibleOnly: true,
        applicationServerKey,
    });
    return saveSubscription(subscription);
}

// Re-registers a subscription the browser still holds but the server lost,
// for example after the browser rotated the endpoint.
export async function resyncThisDevice(state: PushServerState) {
    if (!state.publicKey || Notification.permission !== "granted") return null;
    const subscription = await currentSubscription();
    if (!subscription) return null;
    if (
        !sameKey(
            subscription.options.applicationServerKey,
            keyBytes(state.publicKey),
        )
    ) {
        return null;
    }
    if (
        state.devices.some(
            (device) => device.endpoint === subscription.endpoint,
        )
    ) {
        return null;
    }
    return saveSubscription(subscription);
}

export async function unsubscribeThisDevice() {
    const subscription = await currentSubscription();
    if (!subscription) return null;
    const response = await fetch("/api/push/subscription", {
        method: "DELETE",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ endpoint: subscription.endpoint }),
    });
    if (!response.ok) {
        throw new Error(
            await readError(response, "Could not turn off push notifications"),
        );
    }
    await subscription.unsubscribe();
    const { devices } = (await response.json()) as { devices: PushDevice[] };
    announce(devices);
    return devices;
}

export async function removeDevice(endpoint: string) {
    const response = await fetch("/api/push/subscription", {
        method: "DELETE",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ endpoint }),
    });
    if (!response.ok) {
        throw new Error(await readError(response, "Could not remove device"));
    }
    const { devices } = (await response.json()) as { devices: PushDevice[] };
    announce(devices);
    return devices;
}

export async function sendTestPush() {
    const response = await fetch("/api/push/test", { method: "POST" });
    if (!response.ok) {
        throw new Error(await readError(response, "Could not send a test"));
    }
}
