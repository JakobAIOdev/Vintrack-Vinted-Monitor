import { guardApiFeature } from "@/lib/features.server";
import { auth } from "@/auth";
import { NextRequest, NextResponse } from "next/server";

const API_URL = process.env.VINTED_SERVICE_URL || "http://localhost:4000";
// Vinted's inbox cursor is opaque; only a bounded, conservative shape is
// forwarded. vinted-service applies the same rule.
const CURSOR_PATTERN = /^[A-Za-z0-9+/=._-]{1,512}$/;
const PER_PAGE_PATTERN = /^\d{1,3}$/;

export async function GET(req: NextRequest) {
    const session = await auth();
    if (!session?.user?.id) {
        return NextResponse.json({ error: "Unauthorized" }, { status: 401 });
    }

    const featureDenied = await guardApiFeature(session.user.id, "chats");
    if (featureDenied) return featureDenied;

    const params = new URLSearchParams();
    const perPage = req.nextUrl.searchParams.get("per_page");
    if (perPage && PER_PAGE_PATTERN.test(perPage)) {
        params.set("per_page", perPage);
    }
    const cursor = req.nextUrl.searchParams.get("cursor");
    if (cursor !== null) {
        if (!CURSOR_PATTERN.test(cursor)) {
            return NextResponse.json(
                { error: "Invalid cursor" },
                { status: 400 },
            );
        }
        params.set("cursor", cursor);
    }
    const search = params.toString();
    const url = `${API_URL}/api/messages/inbox${search ? `?${search}` : ""}`;

    try {
        const res = await fetch(url, {
            headers: {
                "Content-Type": "application/json",
                "X-User-ID": session.user.id,
            },
            cache: "no-store",
        });
        const data = await res.json();
        return NextResponse.json(data, { status: res.status });
    } catch {
        return NextResponse.json(
            { error: "Vinted service unreachable" },
            { status: 502 },
        );
    }
}
