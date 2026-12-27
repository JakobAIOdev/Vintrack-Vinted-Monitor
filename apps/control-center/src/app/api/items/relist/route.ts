import { rejectForeignOrigin } from "@/lib/request-origin.server";
import { forwardRelist, parseRelistStart } from "@/lib/relist.server";
import { NextRequest, NextResponse } from "next/server";

export async function GET() {
    return forwardRelist("/api/items/relist", { method: "GET" });
}

export async function POST(req: NextRequest) {
    const foreignOrigin = await rejectForeignOrigin();
    if (foreignOrigin) return foreignOrigin;
    const body = (await req.json().catch(() => null)) as {
        executor?: unknown;
    } | null;
    const start = parseRelistStart(body);
    if ("error" in start) {
        return NextResponse.json({ error: start.error }, { status: 400 });
    }
    const executor = body?.executor ?? "server";
    if (executor !== "server" && executor !== "browser") {
        return NextResponse.json(
            { error: "executor must be server or browser" },
            { status: 400 },
        );
    }
    return forwardRelist("/api/items/relist", {
        method: "POST",
        body: { ...start, executor },
    });
}
