import "server-only";

import { headers } from "next/headers";
import { NextResponse } from "next/server";

function originOf(value: string | undefined | null) {
    if (!value) return null;
    try {
        return new URL(value).origin;
    } catch {
        return null;
    }
}

// Decides whether a cookie-authenticated, state-changing request came from the
// dashboard itself. The session cookie is SameSite=Lax, which stops other sites
// but not a page on a sibling subdomain, so the browser's own statement of
// where the request started is checked as well. Clients that send neither
// header (not a browser) are let through: they cannot carry a victim's cookie.
export function isForeignOrigin(requestHeaders: Headers) {
    const site = requestHeaders.get("sec-fetch-site");
    if (site === "cross-site" || site === "same-site") return true;
    const origin = requestHeaders.get("origin");
    if (!origin) return false;
    const host =
        requestHeaders.get("x-forwarded-host")?.split(",")[0]?.trim() ||
        requestHeaders.get("host");
    const allowed = new Set(
        [
            originOf(process.env.AUTH_URL),
            host ? originOf(`https://${host}`) : null,
            host ? originOf(`http://${host}`) : null,
        ].filter(Boolean),
    );
    return !allowed.has(origin);
}

// Returns a 403 response for a request that another origin started, otherwise
// null. Call it in every non-GET route handler that trusts the session cookie.
export async function rejectForeignOrigin() {
    if (!isForeignOrigin(await headers())) return null;
    return NextResponse.json(
        { error: "Invalid request origin" },
        { status: 403 },
    );
}
