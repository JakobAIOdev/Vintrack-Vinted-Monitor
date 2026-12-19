import { rejectForeignOrigin } from "@/lib/request-origin.server";
import { forwardRelist, isRelistId } from "@/lib/relist.server";
import { NextRequest, NextResponse } from "next/server";

export async function POST(
    _req: NextRequest,
    { params }: { params: Promise<{ id: string }> },
) {
    const foreignOrigin = await rejectForeignOrigin();
    if (foreignOrigin) return foreignOrigin;
    const { id } = await params;
    // The id becomes a path segment of an internal request.
    if (!isRelistId(id)) {
        return NextResponse.json(
            { error: "Invalid relist id" },
            { status: 400 },
        );
    }
    return forwardRelist(`/api/items/relist/${id}/retry`, { method: "POST" });
}
