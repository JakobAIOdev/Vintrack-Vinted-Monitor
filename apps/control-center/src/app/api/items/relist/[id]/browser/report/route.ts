import { rejectForeignOrigin } from "@/lib/request-origin.server";
import {
    forwardRelist,
    isRelistId,
    parseRelistReport,
} from "@/lib/relist.server";
import { NextRequest, NextResponse } from "next/server";

// Records the outcome of the step the member's browser ran.
export async function POST(
    req: NextRequest,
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
    const report = parseRelistReport(await req.json().catch(() => null));
    if (!report) {
        return NextResponse.json(
            { error: "Invalid relist report" },
            { status: 400 },
        );
    }
    return forwardRelist(`/api/items/relist/${id}/browser/report`, {
        method: "POST",
        body: report,
    });
}
