"use client";

import { useEffect } from "react";
import { captureInstallPrompt } from "@/components/pwa/push-client";

export function ServiceWorkerRegistration() {
    useEffect(() => {
        captureInstallPrompt();
        if (!("serviceWorker" in navigator)) return;

        navigator.serviceWorker
            .register("/sw.js", { scope: "/", updateViaCache: "none" })
            .catch((error: unknown) => {
                console.warn("Service worker registration failed", error);
            });
    }, []);

    return null;
}
