import { rejectForeignOrigin } from "@/lib/request-origin.server";
import { forwardRelist } from "@/lib/relist.server";
import { NextRequest, NextResponse } from "next/server";

export async function GET() {
    return forwardRelist("/api/items/relist", { method: "GET" });
}

export async function POST(req: NextRequest) {
    const foreignOrigin = await rejectForeignOrigin();
    if (foreignOrigin) return foreignOrigin;
    const body = (await req.json().catch(() => null)) as {
        item_id?: unknown;
        executor?: unknown;
        price?: unknown;
    } | null;
    const itemId = body?.item_id;
    if (
        typeof itemId !== "number" ||
        !Number.isSafeInteger(itemId) ||
        itemId <= 0
    ) {
        return NextResponse.json(
            { error: "item_id is required" },
            { status: 400 },
        );
    }
    const executor = body?.executor ?? "server";
    if (executor !== "server" && executor !== "browser") {
        return NextResponse.json(
            { error: "executor must be server or browser" },
            { status: 400 },
        );
    }
    const price = body?.price;
    if (
        price !== undefined &&
        (typeof price !== "string" ||
            !/^[0-9]{1,6}(\.[0-9]{1,2})?$/.test(price) ||
            Number(price) <= 0)
    ) {
        return NextResponse.json(
            {
                error: "price must be a positive amount with at most two decimals",
            },
            { status: 400 },
        );
    }
    return forwardRelist("/api/items/relist", {
        method: "POST",
        body: { item_id: itemId, executor, ...(price ? { price } : {}) },
    });
}
