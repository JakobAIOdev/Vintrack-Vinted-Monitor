import { extensionJson, extensionOptions } from "@/lib/extension-auth.server";
import { forwardExtensionRelist } from "@/lib/relist-extension.server";
import { isRelistId, parseRelistReport } from "@/lib/relist.server";

export const dynamic = "force-dynamic";

export function OPTIONS() {
    return extensionOptions();
}

// Records the outcome of the step the member's browser ran.
export async function POST(
    request: Request,
    { params }: { params: Promise<{ id: string }> },
) {
    const { id } = await params;
    // The id becomes a path segment of an internal request.
    if (!isRelistId(id))
        return extensionJson({ error: "Invalid relist id" }, 400);
    const report = parseRelistReport(await request.json().catch(() => null));
    if (!report) return extensionJson({ error: "Invalid relist report" }, 400);
    return forwardExtensionRelist(
        request,
        `/api/items/relist/${id}/browser/report`,
        { method: "POST", body: report },
    );
}
