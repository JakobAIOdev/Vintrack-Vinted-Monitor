import "server-only";

import { auth } from "@/auth";
import { guardApiFeature } from "@/lib/features.server";
import { NextResponse } from "next/server";

const API_URL = process.env.VINTED_SERVICE_URL || "http://localhost:4000";
const RELIST_ID_PATTERN = /^[1-9][0-9]{0,17}$/;

export function isRelistId(value: string) {
    return RELIST_ID_PATTERN.test(value);
}

const RELIST_REPORT_CODES = new Set([
    "challenge",
    "session",
    "rate_limited",
    "rejected",
    "network",
    "uncertain",
    "account_changed",
    "upstream",
]);

export type RelistReport = {
    step: "delete" | "create";
    ok: boolean;
    new_item_id?: number;
    error_code?: string;
};

// Only fixed fields cross to vinted-service; anything a page adds is dropped.
export function parseRelistReport(value: unknown): RelistReport | null {
    if (!value || typeof value !== "object") return null;
    const input = value as Record<string, unknown>;
    if (input.step !== "delete" && input.step !== "create") return null;
    if (typeof input.ok !== "boolean") return null;
    if (input.ok) {
        if (input.step === "delete") return { step: "delete", ok: true };
        const newItemId = input.new_item_id;
        if (
            typeof newItemId !== "number" ||
            !Number.isSafeInteger(newItemId) ||
            newItemId <= 0
        )
            return null;
        return { step: "create", ok: true, new_item_id: newItemId };
    }
    const code =
        typeof input.error_code === "string" &&
        RELIST_REPORT_CODES.has(input.error_code)
            ? input.error_code
            : "upstream";
    return { step: input.step, ok: false, error_code: code };
}

// Forwards an authorized relist request to vinted-service. A relist that runs
// longer than this request keeps going there and is stored, so a timeout here
// never leaves a listing in an unknown state.
export async function forwardRelist(
    path: string,
    init: { method: "GET" | "POST" | "DELETE"; body?: unknown },
) {
    const session = await auth();
    if (!session?.user?.id) {
        return NextResponse.json({ error: "Unauthorized" }, { status: 401 });
    }

    const featureDenied = await guardApiFeature(
        session.user.id,
        "relist_listings",
    );
    if (featureDenied) return featureDenied;

    try {
        const res = await fetch(`${API_URL}${path}`, {
            method: init.method,
            headers: {
                "Content-Type": "application/json",
                "X-User-ID": session.user.id,
            },
            body:
                init.body === undefined ? undefined : JSON.stringify(init.body),
            cache: "no-store",
        });
        const data = await res.json().catch(() => ({
            error: "Invalid response from the Vinted service",
        }));
        return NextResponse.json(data, { status: res.status });
    } catch {
        return NextResponse.json(
            {
                error: "The relist did not answer in time. Reload to see its current state.",
                code: "RELIST_UNREACHABLE",
            },
            { status: 502 },
        );
    }
}
